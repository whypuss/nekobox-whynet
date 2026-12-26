package masque

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
	"github.com/sagernet/quic-go"
	"github.com/sagernet/quic-go/congestion"
	"github.com/sagernet/quic-go/http3"
	"github.com/sagernet/quic-go/quicvarint"
	bbr2 "github.com/sagernet/sing-quic/congestion_meta2"
	"github.com/sagernet/sing/common"
	singbufio "github.com/sagernet/sing/common/bufio"
	N "github.com/sagernet/sing/common/network"
)

type masqueTunnel struct {
	opts     Options
	dialer   N.Dialer
	ctx      context.Context
	cancel   context.CancelFunc
	qtr      *quic.Transport
	qconn    *quic.Conn
	pktConn  net.PacketConn
	h3Stream *http3.RequestStream
	stack    *masqueStack

	broken    atomic.Bool
	closeOnce sync.Once

	dnsMu    sync.RWMutex
	dnsCache map[string]dnsCacheEntry
}

type dnsCacheEntry struct {
	addrs  []netip.Addr
	expiry time.Time
}

func decodeBase64OrPEM(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty key")
	}
	if strings.Contains(s, "-----BEGIN") {
		block, _ := pem.Decode([]byte(s))
		if block != nil {
			return block.Bytes, nil
		}
	}
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, " ", "")
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(s)
}

func parseECPrivateKey(raw string) (*ecdsa.PrivateKey, error) {
	der, err := decodeBase64OrPEM(raw)
	if err != nil {
		return nil, fmt.Errorf("decode private-key: %w", err)
	}
	if k, err := x509.ParseECPrivateKey(der); err == nil {
		return k, nil
	}
	if pk, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		if eck, ok := pk.(*ecdsa.PrivateKey); ok {
			return eck, nil
		}
		return nil, fmt.Errorf("pkcs8 key is not ECDSA (%T)", pk)
	}
	return nil, errors.New("unsupported ECDSA private-key format")
}

func parsePublicKey(raw string) (crypto.PublicKey, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	der, err := decodeBase64OrPEM(raw)
	if err != nil {
		return nil, fmt.Errorf("decode public-key: %w", err)
	}
	return x509.ParsePKIXPublicKey(der)
}

func makeSelfSignedClientCert(priv *ecdsa.PrivateKey) (tls.Certificate, error) {
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(0),
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, &x509.Certificate{}, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}, nil
}

func publicKeysEqual(a, b crypto.PublicKey) bool {
	if eq, ok := a.(interface{ Equal(crypto.PublicKey) bool }); ok {
		return eq.Equal(b)
	}
	ab, err1 := x509.MarshalPKIXPublicKey(a)
	bb, err2 := x509.MarshalPKIXPublicKey(b)
	return err1 == nil && err2 == nil && bytes.Equal(ab, bb)
}

func dialMasqueTunnel(ctx context.Context, dialer N.Dialer, opts Options) (*masqueTunnel, error) {
	privKey, err := parseECPrivateKey(opts.PrivateKey)
	if err != nil {
		return nil, err
	}
	clientCert, err := makeSelfSignedClientCert(privKey)
	if err != nil {
		return nil, fmt.Errorf("masque generate client cert: %w", err)
	}
	peerPubKey, err := parsePublicKey(opts.PublicKey)
	if err != nil {
		return nil, err
	}

	sni := strings.TrimSpace(opts.SNI)
	if sni == "" {
		sni = "consumer-masque.cloudflareclient.com"
	}

	tlsConf := &tls.Config{
		Certificates:       []tls.Certificate{clientCert},
		ServerName:         sni,
		NextProtos:         []string{http3.NextProtoH3},
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
	}
	if peerPubKey != nil {
		tlsConf.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("masque: server sent no certificate")
			}
			cert, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return fmt.Errorf("masque: parse server cert: %w", err)
			}
			if !publicKeysEqual(cert.PublicKey, peerPubKey) {
				return errors.New("masque: server public-key mismatch")
			}
			return nil
		}
	}

	srv := opts.ServerOptions.Build()
	udpConn, err := dialer.DialContext(ctx, N.NetworkUDP, srv)
	if err != nil {
		return nil, fmt.Errorf("masque dial udp %s: %w", srv, err)
	}
	if rc, ok := common.Cast[interface{ SetReadBuffer(int) error }](udpConn); ok {
		_ = rc.SetReadBuffer(7 * 1024 * 1024)
	}
	if wc, ok := common.Cast[interface{ SetWriteBuffer(int) error }](udpConn); ok {
		_ = wc.SetWriteBuffer(7 * 1024 * 1024)
	}
	pktConn := singbufio.NewUnbindPacketConn(udpConn)

	mtu := opts.MTU
	if mtu < 576 || mtu > 1500 {
		mtu = 1280
	}
	initPkt := uint16(1242)
	if mtu > 1280 {
		initPkt = 1280
	}
	qcfg := &quic.Config{
		HandshakeIdleTimeout:           10 * time.Second,
		MaxIdleTimeout:                 45 * time.Second,
		KeepAlivePeriod:                15 * time.Second,
		InitialPacketSize:              initPkt,
		DisablePathMTUDiscovery:        true,
		EnableDatagrams:                true,
		InitialStreamReceiveWindow:     8 * 1024 * 1024,
		MaxStreamReceiveWindow:         32 * 1024 * 1024,
		InitialConnectionReceiveWindow: 16 * 1024 * 1024,
		MaxConnectionReceiveWindow:     64 * 1024 * 1024,
	}

	qtr := &quic.Transport{
		Conn:               pktConn,
		ConnectionIDLength: 20,
	}
	qconn, err := qtr.Dial(ctx, udpConn.RemoteAddr(), tlsConf, qcfg)
	if err != nil {
		_ = qtr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("masque quic dial %s: %w", srv, err)
	}

	cc := strings.ToLower(strings.TrimSpace(opts.CongestionController))
	if cc == "" || cc == "bbr" || cc == "bbr2" {
		prof, _ := bbr2.ParseProfile("standard")
		qconn.SetCongestionControl(bbr2.NewBbrSenderWithProfile(
			congestion.ByteCount(initPkt),
			prof,
		))
	}

	h3Tr := &http3.Transport{
		EnableDatagrams: true,
		AdditionalSettings: map[uint64]uint64{
			0x276: 1, // SETTINGS_H3_DATAGRAM_00 required by Cloudflare quiche
		},
		DisableCompression: true,
	}
	h3Conn := h3Tr.NewClientConn(qconn)

	select {
	case <-h3Conn.ReceivedSettings():
	case <-ctx.Done():
		_ = qconn.CloseWithError(0, "settings timeout")
		_ = qtr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("masque wait h3 settings: %w", ctx.Err())
	case <-qconn.Context().Done():
		_ = qtr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("masque quic closed before settings: %w", context.Cause(qconn.Context()))
	}

	reqStr, err := h3Conn.OpenRequestStream(ctx)
	if err != nil {
		_ = qconn.CloseWithError(0, "open stream failed")
		_ = qtr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("masque open h3 stream: %w", err)
	}

	rawURI := strings.TrimSpace(opts.URI)
	if rawURI == "" {
		rawURI = "https://cloudflareaccess.com"
	}
	parsedURI, err := url.Parse(rawURI)
	if err != nil || parsedURI.Host == "" {
		parsedURI, _ = url.Parse("https://cloudflareaccess.com")
	}
	if parsedURI.Path == "" {
		parsedURI.Path = "/"
	}

	req := &http.Request{
		Method: http.MethodConnect,
		Proto:  "cf-connect-ip",
		Host:   parsedURI.Host,
		URL:    parsedURI,
		Header: http.Header{
			http3.CapsuleProtocolHeader: []string{"?1"},
			"User-Agent":                []string{""},
		},
	}
	if err := reqStr.SendRequestHeader(req); err != nil {
		_ = qconn.CloseWithError(0, "send connect-ip failed")
		_ = qtr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("masque send connect-ip: %w", err)
	}

	resp, err := reqStr.ReadResponse()
	if err != nil {
		_ = qconn.CloseWithError(0, "read connect-ip resp failed")
		_ = qtr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("masque read connect-ip response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = qconn.CloseWithError(0, "connect-ip rejected")
		_ = qtr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("masque connect-ip rejected: HTTP %d", resp.StatusCode)
	}

	// Send RFC 9484 ROUTE_ADVERTISEMENT capsule (type 0x03): full IPv4 + IPv6 routes.
	routeBuf := make([]byte, 0, 1+4+4+1+1+16+16+1)
	routeBuf = append(routeBuf, 4, 0, 0, 0, 0, 255, 255, 255, 255, 0)
	routeBuf = append(routeBuf, 6)
	routeBuf = append(routeBuf, make([]byte, 16)...)
	routeBuf = append(routeBuf, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 0)
	var capBuf bytes.Buffer
	_ = http3.WriteCapsule(&capBuf, http3.CapsuleType(0x03), routeBuf)
	if _, err := reqStr.Write(capBuf.Bytes()); err != nil {
		_ = qconn.CloseWithError(0, "route advertise failed")
		_ = qtr.Close()
		_ = pktConn.Close()
		return nil, fmt.Errorf("masque route advertise: %w", err)
	}

	ms, err := newMasqueStack(opts.IP, opts.IPv6, mtu)
	if err != nil {
		_ = qconn.CloseWithError(0, "stack init failed")
		_ = qtr.Close()
		_ = pktConn.Close()
		return nil, err
	}

	tCtx, tCancel := context.WithCancel(context.Background())
	t := &masqueTunnel{
		opts:     opts,
		dialer:   dialer,
		ctx:      tCtx,
		cancel:   tCancel,
		qtr:      qtr,
		qconn:    qconn,
		pktConn:  pktConn,
		h3Stream: reqStr,
		stack:    ms,
		dnsCache: make(map[string]dnsCacheEntry),
	}

	go t.outboundLoop()
	go t.inboundLoop()
	go t.capsuleLoop()
	return t, nil
}

func (t *masqueTunnel) isHealthy() bool {
	if t == nil || t.broken.Load() || t.ctx.Err() != nil {
		return false
	}
	select {
	case <-t.qconn.Context().Done():
		t.broken.Store(true)
		return false
	default:
		return true
	}
}

func (t *masqueTunnel) outboundLoop() {
	for {
		select {
		case <-t.ctx.Done():
			return
		case pkt, ok := <-t.stack.outbound:
			if !ok {
				return
			}
			if err := t.h3Stream.SendDatagram(pkt); err != nil {
				var tooLarge *quic.DatagramTooLargeError
				if errors.As(err, &tooLarge) {
					continue
				}
				t.broken.Store(true)
				_ = t.Close()
				return
			}
		}
	}
}

func (t *masqueTunnel) inboundLoop() {
	for {
		dgram, err := t.h3Stream.ReceiveDatagram(t.ctx)
		if err != nil {
			t.broken.Store(true)
			_ = t.Close()
			return
		}
		if len(dgram) < 2 {
			continue
		}
		// RFC 9484 Section 4: Quarter Stream ID already stripped by http3.Stream.ReceiveDatagram;
		// datagram payload begins with Context ID varint (0x00 = raw IP packet).
		if dgram[0] == 0x00 {
			t.stack.InjectInbound(dgram[1:])
			continue
		}
		ctxID, n, err := quicvarint.Parse(dgram)
		if err == nil && ctxID == 0 && n < len(dgram) {
			t.stack.InjectInbound(dgram[n:])
		}
	}
}

func (t *masqueTunnel) capsuleLoop() {
	br := bufio.NewReaderSize(t.h3Stream, 4096)
	for {
		ct, err := quicvarint.Read(br)
		if err != nil {
			if t.ctx.Err() == nil {
				t.broken.Store(true)
				_ = t.Close()
			}
			return
		}
		length, err := quicvarint.Read(br)
		if err != nil {
			if t.ctx.Err() == nil {
				t.broken.Store(true)
				_ = t.Close()
			}
			return
		}
		r := io.LimitReader(br, int64(length))
		// Drain capsule payload (ADDRESS_ASSIGN / ROUTE_ADVERTISEMENT / DATAGRAM fallback)
		if ct == 0 && length <= 65536 {
			// RFC 9297 DATAGRAM capsule fallback (if server ever encapsulates IP inside capsule)
			if payload, rerr := io.ReadAll(r); rerr == nil && len(payload) > 1 && payload[0] == 0x00 {
				t.stack.InjectInbound(payload[1:])
			}
		} else {
			_, _ = io.Copy(io.Discard, r)
		}
	}
}

func (t *masqueTunnel) resolveDomain(ctx context.Context, fqdn string) ([]netip.Addr, error) {
	key := strings.ToLower(strings.TrimSuffix(fqdn, "."))
	now := time.Now()
	t.dnsMu.RLock()
	if ent, ok := t.dnsCache[key]; ok && now.Before(ent.expiry) && len(ent.addrs) > 0 {
		res := ent.addrs
		t.dnsMu.RUnlock()
		return res, nil
	}
	t.dnsMu.RUnlock()

	servers := t.opts.DNS
	if len(servers) == 0 {
		servers = []string{"1.1.1.1", "8.8.8.8"}
	}

	var resolved []netip.Addr
	qtypes := []uint16{dns.TypeA}
	if t.stack.hasV6 {
		qtypes = append(qtypes, dns.TypeAAAA)
	}

	for _, srvStr := range servers {
		srvIP, srvPort := parseDNSServer(srvStr)
		if !srvIP.IsValid() {
			continue
		}
		for _, qt := range qtypes {
			ips, err := t.queryDNSOnce(ctx, srvIP, srvPort, key, qt)
			if err == nil && len(ips) > 0 {
				resolved = append(resolved, ips...)
			}
		}
		if len(resolved) > 0 {
			break
		}
	}

	if len(resolved) == 0 {
		return nil, fmt.Errorf("masque dns resolve %q failed", fqdn)
	}

	t.dnsMu.Lock()
	t.dnsCache[key] = dnsCacheEntry{
		addrs:  resolved,
		expiry: time.Now().Add(60 * time.Second),
	}
	t.dnsMu.Unlock()
	return resolved, nil
}

func parseDNSServer(s string) (netip.Addr, uint16) {
	s = strings.TrimSpace(s)
	if host, portStr, err := net.SplitHostPort(s); err == nil {
		if a, err := netip.ParseAddr(host); err == nil {
			var p uint16 = 53
			_, _ = fmt.Sscanf(portStr, "%d", &p)
			return a.Unmap(), p
		}
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap(), 53
	}
	return netip.Addr{}, 53
}

func (t *masqueTunnel) queryDNSOnce(ctx context.Context, srvIP netip.Addr, srvPort uint16, name string, qtype uint16) ([]netip.Addr, error) {
	conn, err := t.stack.DialUDP(srvIP, srvPort)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	dl := time.Now().Add(3 * time.Second)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		dl = cdl
	}
	_ = conn.SetDeadline(dl)

	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), qtype)
	m.RecursionDesired = true
	wire, err := m.Pack()
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(wire); err != nil {
		return nil, err
	}
	buf := make([]byte, 2048)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	var resp dns.Msg
	if err := resp.Unpack(buf[:n]); err != nil {
		return nil, err
	}
	var addrs []netip.Addr
	for _, ans := range resp.Answer {
		switch rr := ans.(type) {
		case *dns.A:
			if a, ok := netip.AddrFromSlice(rr.A.To4()); ok {
				addrs = append(addrs, a)
			}
		case *dns.AAAA:
			if a, ok := netip.AddrFromSlice(rr.AAAA.To16()); ok {
				addrs = append(addrs, a.Unmap())
			}
		}
	}
	return addrs, nil
}

func (t *masqueTunnel) Close() error {
	t.closeOnce.Do(func() {
		t.broken.Store(true)
		t.cancel()
		if t.stack != nil {
			_ = t.stack.Close()
		}
		if t.qconn != nil {
			_ = t.qconn.CloseWithError(0, "masque closed")
		}
		if t.qtr != nil {
			_ = t.qtr.Close()
		}
		if t.pktConn != nil {
			_ = t.pktConn.Close()
		}
	})
	return nil
}
