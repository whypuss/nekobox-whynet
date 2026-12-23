package ynet2

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	utls "github.com/metacubex/utls"
	"github.com/sagernet/quic-go"
	"github.com/sagernet/quic-go/congestion"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/dialer"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	bbr2 "github.com/sagernet/sing-quic/congestion_meta2"
	hycong "github.com/sagernet/sing-quic/hysteria/congestion"
	singbufio "github.com/sagernet/sing/common/bufio"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"golang.org/x/crypto/blake2b"
)

const (
	Type                     = "ynet2"
	version3                 = byte(0x03)
	opVisionOpenTCP          = byte(0x11)
	opNativeOpenTCP          = byte(0x21)
	visionStopFrames         = 6
	visionMaxChunk           = 15800
	visionMarkerEOF          = uint16(0xFFFE)
	visionMarkerDirectSplice = uint16(0xFEFE)
	envelopeHeaderSize       = 20
	maxInitialWireSize       = 1350
	authBucketSeconds        = 30
)

type Options struct {
	option.DialerOptions
	option.ServerOptions
	UDPPort   uint16 `json:"udp_port,omitempty"`
	Token     string `json:"token"`
	Mode      string `json:"mode,omitempty"`
	SNI       string `json:"sni,omitempty"`
	Insecure  bool   `json:"insecure,omitempty"`
	PinSHA256 string `json:"pin_sha256,omitempty"`
	UpMbps    uint32 `json:"up_mbps,omitempty"`
	DownMbps  uint32 `json:"down_mbps,omitempty"`
}

func RegisterOutbound(registry *outbound.Registry) {
	outbound.Register[Options](registry, Type, NewOutbound)
}

var _ adapter.InterfaceUpdateListener = (*Outbound)(nil)

type Outbound struct {
	outbound.Adapter
	dialer     N.Dialer
	opts       Options
	baseCtx    context.Context
	baseCancel context.CancelFunc

	connectMu sync.Mutex
	mu        sync.Mutex
	client    *ynet2Client
	closed    bool
}

func NewOutbound(ctx context.Context, _ adapter.Router, _ log.ContextLogger, tag string, opts Options) (adapter.Outbound, error) {
	if opts.Server == "" || opts.ServerPort == 0 {
		return nil, errors.New("ynet2 outbound requires server and server_port")
	}
	if opts.Token == "" {
		return nil, errors.New("ynet2 outbound requires token")
	}
	outboundDialer, err := dialer.New(ctx, opts.DialerOptions, opts.ServerIsDomain())
	if err != nil {
		return nil, err
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Outbound{
		Adapter:    outbound.NewAdapterWithDialerOptions(Type, tag, []string{N.NetworkTCP, N.NetworkUDP}, opts.DialerOptions),
		dialer:     outboundDialer,
		opts:       opts,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
	}, nil
}

func (o *Outbound) ensureClient(ctx context.Context) (*ynet2Client, error) {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil, net.ErrClosed
	}
	if o.client != nil {
		c := o.client
		o.mu.Unlock()
		return c, nil
	}
	o.mu.Unlock()

	o.connectMu.Lock()
	defer o.connectMu.Unlock()

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil, net.ErrClosed
	}
	if o.client != nil {
		c := o.client
		o.mu.Unlock()
		return c, nil
	}
	o.mu.Unlock()

	cli := newYNet2Client(o.baseCtx, o.dialer, o.opts)
	dctx, cancel := context.WithTimeout(o.baseCtx, 8*time.Second)
	defer cancel()
	stopWatch := context.AfterFunc(ctx, cancel)
	defer stopWatch()
	if err := cli.connect(dctx); err != nil {
		_ = cli.close()
		return nil, err
	}
	o.mu.Lock()
	o.client = cli
	o.mu.Unlock()
	return cli, nil
}

func (o *Outbound) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	switch N.NetworkName(network) {
	case N.NetworkTCP:
		cli, err := o.ensureClient(ctx)
		if err != nil {
			return nil, err
		}
		return cli.dialTCP(ctx, destination.String())
	case N.NetworkUDP:
		pc, err := o.ListenPacket(ctx, destination)
		if err != nil {
			return nil, err
		}
		return singbufio.NewBindPacketConn(pc, destination), nil
	default:
		return nil, fmt.Errorf("ynet2 unsupported network: %s", network)
	}
}

func (o *Outbound) ListenPacket(ctx context.Context, _ M.Socksaddr) (net.PacketConn, error) {
	cli, err := o.ensureClient(ctx)
	if err != nil {
		return nil, err
	}
	return cli.listenPacket(), nil
}

func (o *Outbound) InterfaceUpdated() {
	o.mu.Lock()
	cli := o.client
	o.client = nil
	o.mu.Unlock()
	if cli != nil {
		_ = cli.close()
	}
}

func (o *Outbound) Close() error {
	o.baseCancel()
	o.mu.Lock()
	o.closed = true
	cli := o.client
	o.client = nil
	o.mu.Unlock()
	if cli != nil {
		return cli.close()
	}
	return nil
}

// --- Zero-Alloc Ghost Gate ---

type tcpGate struct {
	ipad [64]byte
	opad [64]byte
}

func newTCPGate(token string) *tcpGate {
	key := sha256.Sum256([]byte("ynet2-tcp-gate:" + token))
	g := &tcpGate{}
	for i := 0; i < 64; i++ {
		var kb byte
		if i < 32 {
			kb = key[i]
		}
		g.ipad[i] = kb ^ 0x36
		g.opad[i] = kb ^ 0x5c
	}
	return g
}

func (g *tcpGate) makeSessionID(now time.Time) ([32]byte, error) {
	var sid [32]byte
	if _, err := io.ReadFull(rand.Reader, sid[:16]); err != nil {
		return sid, err
	}
	var inner [64 + 16 + 8]byte
	copy(inner[0:64], g.ipad[:])
	copy(inner[64:80], sid[:16])
	binary.BigEndian.PutUint64(inner[80:88], uint64(now.Unix()/authBucketSeconds))
	inSum := sha256.Sum256(inner[:])

	var outer [64 + 32]byte
	copy(outer[0:64], g.opad[:])
	copy(outer[64:96], inSum[:])
	outSum := sha256.Sum256(outer[:])
	copy(sid[16:32], outSum[:16])
	return sid, nil
}

// --- Zero-Header AES-NI UDP PacketConn (quic-go v0.52 compatible) ---

type ynet2CIDGen struct{}

func (g *ynet2CIDGen) GenerateConnectionID() (quic.ConnectionID, error) {
	var b [8]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return quic.ConnectionID{}, err
	}
	b[0] &= 0x7F
	return quic.ConnectionIDFromBytes(b[:]), nil
}
func (g *ynet2CIDGen) ConnectionIDLen() int { return 8 }

var udpBufPool = sync.Pool{New: func() any { b := make([]byte, 1600); return &b }}

type stealthPacketConn struct {
	net.PacketConn
	aesBlk     cipher.Block
	envKey     [32]byte
	bootPrefix [4]byte
	bootMask   [8]byte
	saltSeq    atomic.Uint32
}

func newStealthPacketConn(base net.PacketConn, token string) *stealthPacketConn {
	k1 := blake2b.Sum256([]byte("ynet2-udp-1rtt:" + token))
	blk, _ := aes.NewCipher(k1[:16])
	s := &stealthPacketConn{
		PacketConn: base,
		aesBlk:     blk,
		envKey:     blake2b.Sum256([]byte("ynet2-udp-env:" + token)),
	}
	_, _ = io.ReadFull(rand.Reader, s.bootPrefix[:])
	_, _ = io.ReadFull(rand.Reader, s.bootMask[:])
	return s
}

func (s *stealthPacketConn) nextSalt() [8]byte {
	var salt [8]byte
	copy(salt[0:4], s.bootPrefix[:])
	binary.BigEndian.PutUint32(salt[4:8], s.saltSeq.Add(1))
	for i := 0; i < 8; i++ {
		salt[i] ^= s.bootMask[i]
	}
	return salt
}

func (s *stealthPacketConn) envKS(salt [8]byte, totalLen int, blk uint32) [32]byte {
	var in [46]byte
	copy(in[0:32], s.envKey[:])
	copy(in[32:40], salt[:])
	binary.BigEndian.PutUint16(in[40:42], uint16(totalLen))
	binary.BigEndian.PutUint32(in[42:46], blk)
	return blake2b.Sum256(in[:])
}

func (s *stealthPacketConn) envMAC(salt [8]byte, totalLen int, encLen uint16, masked []byte) [8]byte {
	h, _ := blake2b.New256(s.envKey[:])
	var hdr [12]byte
	copy(hdr[0:8], salt[:])
	binary.BigEndian.PutUint16(hdr[8:10], uint16(totalLen))
	binary.BigEndian.PutUint16(hdr[10:12], encLen)
	_, _ = h.Write(hdr[:])
	_, _ = h.Write(masked)
	var sum [32]byte
	h.Sum(sum[:0])
	var tag [8]byte
	copy(tag[:], sum[:8])
	return tag
}

func (s *stealthPacketConn) mask1RTT(pkt []byte) {
	n := len(pkt)
	var mask [16]byte
	s.aesBlk.Encrypt(mask[:], pkt[n-16:])
	pkt[0] = 0x40 | ((pkt[0] ^ mask[0]) & 0x3F)
	lim := n - 16
	if lim > 16 {
		lim = 16
	}
	for i := 1; i < lim; i++ {
		pkt[i] ^= mask[i]
	}
}

func (s *stealthPacketConn) SetReadBuffer(bytes int) error {
	if c, ok := s.PacketConn.(interface{ SetReadBuffer(int) error }); ok {
		return c.SetReadBuffer(bytes)
	}
	return nil
}

func (s *stealthPacketConn) SetWriteBuffer(bytes int) error {
	if c, ok := s.PacketConn.(interface{ SetWriteBuffer(int) error }); ok {
		return c.SetWriteBuffer(bytes)
	}
	return nil
}

func (s *stealthPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	bp := udpBufPool.Get().(*[]byte)
	defer udpBufPool.Put(bp)
	buf := *bp

	// 99.99% Fast Path: 0-Header 1-RTT
	if len(p) >= 24 && (p[0]&0xC0) == 0x40 && (p[1]&0x80) == 0 && len(p) <= len(buf) {
		dst := buf[:len(p)]
		copy(dst, p)
		s.mask1RTT(dst)
		if _, err := s.PacketConn.WriteTo(dst, addr); err != nil {
			return 0, err
		}
		return len(p), nil
	}

	// <0.01% Envelope Path: Long-Header Initial/Handshake
	salt := s.nextSalt()
	padLen := 0
	if (p[0] & 0x80) != 0 {
		maxPad := maxInitialWireSize - envelopeHeaderSize - len(p)
		if maxPad > 48 {
			maxPad = 48
		}
		if maxPad >= 16 {
			padLen = 16 + int(salt[1])%(maxPad-15)
		} else if maxPad > 0 {
			padLen = maxPad
		}
	}
	totalLen := envelopeHeaderSize + len(p) + padLen
	dst := buf[:totalLen]
	dst[0] = byte(0x40 | (salt[0] & 0x3F))
	dst[1] = byte(0x80 | (salt[1] & 0x7F))
	copy(dst[2:10], salt[:])
	ks0 := s.envKS(salt, totalLen, 0)
	encLen := uint16(len(p)) ^ binary.BigEndian.Uint16(ks0[0:2])
	binary.BigEndian.PutUint16(dst[18:20], encLen)
	pdst := dst[envelopeHeaderSize : envelopeHeaderSize+len(p)]
	copy(pdst, p)
	off := 0
	for blk := uint32(1); off < len(pdst); blk++ {
		ks := s.envKS(salt, totalLen, blk)
		lim := off + 32
		if lim > len(pdst) {
			lim = len(pdst)
		}
		for i := off; i < lim; i++ {
			pdst[i] ^= ks[i-off]
		}
		off = lim
	}
	if padLen > 0 {
		clear(dst[envelopeHeaderSize+len(p):])
	}
	tag := s.envMAC(salt, totalLen, encLen, pdst)
	copy(dst[10:18], tag[:])
	var mask [16]byte
	s.aesBlk.Encrypt(mask[:], dst[len(dst)-16:])
	dst[1] ^= mask[1]
	if _, err := s.PacketConn.WriteTo(dst, addr); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *stealthPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, addr, err := s.PacketConn.ReadFrom(p)
		if err != nil {
			return 0, addr, err
		}
		if n < 24 {
			continue
		}
		b := p[:n]
		var mask [16]byte
		s.aesBlk.Encrypt(mask[:], b[n-16:])
		if ((b[1] ^ mask[1]) & 0x80) == 0 {
			b[0] = 0x40 | ((b[0] ^ mask[0]) & 0x3F)
			lim := n - 16
			if lim > 16 {
				lim = 16
			}
			for i := 1; i < lim; i++ {
				b[i] ^= mask[i]
			}
			return n, addr, nil
		}
		if n < envelopeHeaderSize+1 {
			continue
		}
		var salt [8]byte
		copy(salt[:], b[2:10])
		encLen := binary.BigEndian.Uint16(b[18:20])
		ks0 := s.envKS(salt, n, 0)
		origLen := int(encLen ^ binary.BigEndian.Uint16(ks0[0:2]))
		if origLen <= 0 || envelopeHeaderSize+origLen > n {
			continue
		}
		mp := b[envelopeHeaderSize : envelopeHeaderSize+origLen]
		exp := s.envMAC(salt, n, encLen, mp)
		if subtle.ConstantTimeCompare(b[10:18], exp[:]) != 1 {
			continue
		}
		off := 0
		for blk := uint32(1); off < origLen; blk++ {
			ks := s.envKS(salt, n, blk)
			lim := off + 32
			if lim > origLen {
				lim = origLen
			}
			for i := off; i < lim; i++ {
				mp[i] ^= ks[i-off]
			}
			off = lim
		}
		copy(p[:origLen], mp)
		return origLen, addr, nil
	}
}

// --- YNet2 Client (Zero-Header WhyUDP + Recycled WhyTLS-Vision) ---

type ynet2Client struct {
	ctx    context.Context
	cancel context.CancelFunc
	dialer N.Dialer
	opts   Options
	gate   *tcpGate

	udpMu      sync.RWMutex
	udpTr      *quic.Transport
	udpConn    quic.Connection
	udpPC      net.PacketConn
	udpRTTNs   atomic.Int64
	udpHealthy atomic.Bool

	poolMu sync.Mutex
	pool   []net.Conn

	pktMu    sync.RWMutex
	pktConns map[uint32]*virtPktConn
	nextID   atomic.Uint32
}

func newYNet2Client(parent context.Context, d N.Dialer, opts Options) *ynet2Client {
	ctx, cancel := context.WithCancel(parent)
	if opts.Mode == "" {
		opts.Mode = "hybrid"
	}
	return &ynet2Client{
		ctx:      ctx,
		cancel:   cancel,
		dialer:   d,
		opts:     opts,
		gate:     newTCPGate(opts.Token),
		pktConns: make(map[uint32]*virtPktConn),
	}
}

func (c *ynet2Client) connect(ctx context.Context) error {
	if c.opts.Mode != "tls" {
		if err := c.dialUDP(ctx); err != nil && c.opts.Mode == "udp" {
			return err
		}
	}
	return nil
}

func (c *ynet2Client) dialUDP(ctx context.Context) error {
	port := c.opts.UDPPort
	if port == 0 {
		port = c.opts.ServerPort
	}
	dest := M.ParseSocksaddrHostPort(c.opts.Server, port)
	rawPC, err := c.dialer.ListenPacket(ctx, dest)
	if err != nil {
		return err
	}
	// Expand Android kernel UDP SO_RCVBUF/SO_SNDBUF (default ~208KB drops 5G download bursts!).
	const sockBuf = 16 << 20
	if sb, ok := rawPC.(interface {
		SetReadBuffer(int) error
		SetWriteBuffer(int) error
	}); ok {
		_ = sb.SetReadBuffer(sockBuf)
		_ = sb.SetWriteBuffer(sockBuf)
	}
	raddr, err := net.ResolveUDPAddr("udp", dest.String())
	if err != nil {
		_ = rawPC.Close()
		return err
	}
	spc := newStealthPacketConn(rawPC, c.opts.Token)
	sni := c.opts.SNI
	if sni == "" {
		sni = "localhost"
	}
	tlsCfg := buildClientTLS(sni, c.opts.Insecure || c.opts.SNI == "", c.opts.PinSHA256, []string{"h3"})
	tr := &quic.Transport{
		Conn:                             spc,
		ConnectionIDGenerator:            &ynet2CIDGen{},
		StatelessResetKey:                nil,
		DisableVersionNegotiationPackets: true,
	}
	qCfg := &quic.Config{
		HandshakeIdleTimeout:           10 * time.Second,
		MaxIdleTimeout:                 45 * time.Second,
		KeepAlivePeriod:                15 * time.Second,
		InitialPacketSize:              1252,
		DisablePathMTUDiscovery:        false,
		MaxIncomingStreams:             1024,
		InitialStreamReceiveWindow:     8 << 20,
		MaxStreamReceiveWindow:         32 << 20,
		InitialConnectionReceiveWindow: 16 << 20,
		MaxConnectionReceiveWindow:     64 << 20,
		EnableDatagrams:                true,
	}
	t0 := time.Now()
	qconn, err := tr.Dial(ctx, raddr, tlsCfg, qCfg)
	if err != nil {
		_ = tr.Close()
		_ = rawPC.Close()
		return err
	}
	if c.opts.UpMbps > 0 {
		qconn.SetCongestionControl(hycong.NewBrutalSender(uint64(c.opts.UpMbps)*125_000, false, nil))
	} else {
		qconn.SetCongestionControl(bbr2.NewBbrSender(bbr2.DefaultClock{TimeFunc: time.Now}, congestion.ByteCount(1252), 32))
	}
	c.udpMu.Lock()
	c.udpTr = tr
	c.udpConn = qconn
	c.udpPC = rawPC
	c.udpRTTNs.Store(int64(time.Since(t0)))
	c.udpHealthy.Store(true)
	c.udpMu.Unlock()

	go c.dgramLoop(qconn)
	return nil
}

func (c *ynet2Client) dgramLoop(qconn quic.Connection) {
	defer c.udpHealthy.Store(false)
	for {
		raw, err := qconn.ReceiveDatagram(c.ctx)
		if err != nil {
			return
		}
		if len(raw) < 8 {
			continue
		}
		id := binary.BigEndian.Uint32(raw[0:4])
		addr, n, err := decodeAddr(raw[4:])
		if err != nil {
			continue
		}
		c.pktMu.RLock()
		pc := c.pktConns[id]
		c.pktMu.RUnlock()
		if pc != nil {
			cp := append([]byte(nil), raw[4+n:]...)
			select {
			case pc.rxCh <- dgramMsg{addr: addr, data: cp}:
			default:
			}
		}
	}
}

func (c *ynet2Client) dialRawTLS(ctx context.Context) (net.Conn, error) {
	dest := M.ParseSocksaddrHostPort(c.opts.Server, c.opts.ServerPort)
	raw, err := c.dialer.DialContext(ctx, N.NetworkTCP, dest)
	if err != nil {
		return nil, err
	}
	cleanSNI := strings.TrimSpace(c.opts.SNI)
	if cleanSNI == "" || strings.EqualFold(cleanSNI, "localhost") || net.ParseIP(cleanSNI) != nil {
		cleanSNI = ""
	}
	cleanPin := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(c.opts.PinSHA256), ":", ""))
	uCfg := &utls.Config{ServerName: cleanSNI, MinVersion: utls.VersionTLS13}
	if cleanPin != "" {
		uCfg.InsecureSkipVerify = true
		uCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("no cert")
			}
			sum := sha256.Sum256(rawCerts[0])
			if hex.EncodeToString(sum[:]) != cleanPin {
				return errors.New("pinSHA256 mismatch")
			}
			return nil
		}
	} else if c.opts.Insecure || cleanSNI == "" {
		uCfg.InsecureSkipVerify = true
	}
	uconn := utls.UClient(raw, uCfg, utls.HelloChrome_Auto)
	if err := uconn.BuildHandshakeState(); err != nil {
		_ = raw.Close()
		return nil, err
	}
	sid, err := c.gate.makeSessionID(time.Now())
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	uconn.HandshakeState.Hello.SessionId = sid[:]
	if err := uconn.MarshalClientHello(); err != nil {
		_ = raw.Close()
		return nil, err
	}
	if err := uconn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return uconn, nil
}

func (c *ynet2Client) dialTCP(ctx context.Context, target string) (net.Conn, error) {
	if c.opts.Mode == "tls" || !c.udpHealthy.Load() || (c.opts.Mode == "hybrid" && time.Duration(c.udpRTTNs.Load()) < 65*time.Millisecond) {
		if conn, err := c.openVision(ctx, target); err == nil {
			return conn, nil
		}
	}
	c.udpMu.RLock()
	qconn := c.udpConn
	ok := c.udpHealthy.Load()
	c.udpMu.RUnlock()
	if ok && qconn != nil {
		if st, err := qconn.OpenStreamSync(ctx); err == nil {
			return &nativeStreamConn{stream: st, target: target}, nil
		}
	}
	return c.openVision(ctx, target)
}

func (c *ynet2Client) openVision(ctx context.Context, target string) (net.Conn, error) {
	c.poolMu.Lock()
	var tc net.Conn
	if len(c.pool) > 0 {
		tc = c.pool[len(c.pool)-1]
		c.pool = c.pool[:len(c.pool)-1]
	}
	c.poolMu.Unlock()
	if tc == nil {
		var err error
		tc, err = c.dialRawTLS(ctx)
		if err != nil {
			return nil, err
		}
	}
	return &visionStream{
		tlsConn: tc,
		target:  target,
		onRecycle: func(conn net.Conn) {
			c.poolMu.Lock()
			if len(c.pool) < 6 {
				c.pool = append(c.pool, conn)
				c.poolMu.Unlock()
				return
			}
			c.poolMu.Unlock()
			_ = conn.Close()
		},
	}, nil
}

func (c *ynet2Client) listenPacket() net.PacketConn {
	id := c.nextID.Add(1)
	pc := &virtPktConn{id: id, c: c, rxCh: make(chan dgramMsg, 128), done: make(chan struct{})}
	c.pktMu.Lock()
	c.pktConns[id] = pc
	c.pktMu.Unlock()
	return pc
}

func (c *ynet2Client) close() error {
	c.cancel()
	c.poolMu.Lock()
	for _, tc := range c.pool {
		_ = tc.Close()
	}
	c.pool = nil
	c.poolMu.Unlock()
	c.udpMu.Lock()
	if c.udpConn != nil {
		_ = c.udpConn.CloseWithError(0, "closed")
	}
	if c.udpTr != nil {
		_ = c.udpTr.Close()
	}
	if c.udpPC != nil {
		_ = c.udpPC.Close()
	}
	c.udpMu.Unlock()
	return nil
}

// --- Stream & Address Helpers ---

type visionStream struct {
	tlsConn   net.Conn
	target    string
	openSent  atomic.Bool
	writeMu   sync.Mutex
	writes    int
	txEOF     atomic.Bool
	readMu    sync.Mutex
	rxEOF     atomic.Bool
	rxRem     int
	rxPad     int
	onRecycle func(net.Conn)
	closed    atomic.Bool
}

func (v *visionStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	var prefix []byte
	if !v.openSent.Load() {
		ab, err := appendAddr(nil, v.target)
		if err != nil {
			return 0, err
		}
		pad := 24 + mrand.IntN(73)
		prefix = make([]byte, 6+len(ab)+pad)
		prefix[0] = version3
		prefix[1] = opVisionOpenTCP
		binary.BigEndian.PutUint16(prefix[2:4], uint16(len(ab)))
		copy(prefix[4:4+len(ab)], ab)
		binary.BigEndian.PutUint16(prefix[4+len(ab):6+len(ab)], uint16(pad))
	}
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > visionMaxChunk {
			n = visionMaxChunk
		}
		pad := 0
		if v.writes < visionStopFrames && n >= 32 && n <= 6144 {
			pad = 32 + mrand.IntN(161)
		}
		v.writes++
		buf := make([]byte, len(prefix)+4+n+pad)
		off := copy(buf, prefix)
		prefix = nil
		binary.BigEndian.PutUint16(buf[off:off+2], uint16(n))
		binary.BigEndian.PutUint16(buf[off+2:off+4], uint16(pad))
		copy(buf[off+4:off+4+n], p[:n])
		if _, err := v.tlsConn.Write(buf); err != nil {
			return total, err
		}
		v.openSent.Store(true)
		total += n
		p = p[n:]
	}
	return total, nil
}

func (v *visionStream) Read(p []byte) (int, error) {
	v.readMu.Lock()
	defer v.readMu.Unlock()
	for {
		if v.rxEOF.Load() {
			return 0, io.EOF
		}
		if v.rxRem > 0 {
			lim := len(p)
			if lim > v.rxRem {
				lim = v.rxRem
			}
			n, err := v.tlsConn.Read(p[:lim])
			v.rxRem -= n
			if v.rxRem == 0 && v.rxPad > 0 {
				var d [512]byte
				for v.rxPad > 0 {
					k := v.rxPad
					if k > len(d) {
						k = len(d)
					}
					if _, derr := io.ReadFull(v.tlsConn, d[:k]); derr != nil {
						if n > 0 {
							return n, nil
						}
						return 0, derr
					}
					v.rxPad -= k
				}
			}
			return n, err
		}
		var hdr [4]byte
		if _, err := io.ReadFull(v.tlsConn, hdr[:]); err != nil {
			return 0, err
		}
		dl := int(binary.BigEndian.Uint16(hdr[0:2]))
		pl := binary.BigEndian.Uint16(hdr[2:4])
		if dl == 0 {
			if pl == visionMarkerEOF {
				v.rxEOF.Store(true)
				return 0, io.EOF
			}
			continue
		}
		v.rxRem = dl
		v.rxPad = int(pl)
	}
}

func (v *visionStream) CloseWrite() error {
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	if v.txEOF.Load() {
		return nil
	}
	var eof [4]byte
	binary.BigEndian.PutUint16(eof[2:4], visionMarkerEOF)
	_, err := v.tlsConn.Write(eof[:])
	if err == nil {
		v.txEOF.Store(true)
	}
	return err
}

func (v *visionStream) Close() error {
	if !v.closed.CompareAndSwap(false, true) {
		return nil
	}
	if v.onRecycle != nil {
		if !v.txEOF.Load() {
			_ = v.CloseWrite()
		}
		if v.txEOF.Load() && v.rxEOF.Load() {
			v.onRecycle(v.tlsConn)
			return nil
		}
	}
	return v.tlsConn.Close()
}
func (v *visionStream) LocalAddr() net.Addr                { return v.tlsConn.LocalAddr() }
func (v *visionStream) RemoteAddr() net.Addr               { return v.tlsConn.RemoteAddr() }
func (v *visionStream) SetDeadline(t time.Time) error      { return v.tlsConn.SetDeadline(t) }
func (v *visionStream) SetReadDeadline(t time.Time) error  { return v.tlsConn.SetReadDeadline(t) }
func (v *visionStream) SetWriteDeadline(t time.Time) error { return v.tlsConn.SetWriteDeadline(t) }

type nativeStreamConn struct {
	stream  quic.Stream
	target  string
	writeMu sync.Mutex
	reqSent atomic.Bool
	readMu  sync.Mutex
	ackRead bool
}

func (n *nativeStreamConn) Write(p []byte) (int, error) {
	if !n.reqSent.Load() {
		n.writeMu.Lock()
		if !n.reqSent.Load() {
			ab, err := appendAddr(nil, n.target)
			if err != nil {
				n.writeMu.Unlock()
				return 0, err
			}
			pad := 24 + mrand.IntN(49)
			buf := make([]byte, 6+len(ab)+pad+len(p))
			buf[0] = version3
			buf[1] = opNativeOpenTCP
			binary.BigEndian.PutUint16(buf[2:4], uint16(len(ab)))
			copy(buf[4:4+len(ab)], ab)
			binary.BigEndian.PutUint16(buf[4+len(ab):6+len(ab)], uint16(pad))
			copy(buf[6+len(ab)+pad:], p)
			_, err = n.stream.Write(buf)
			if err == nil {
				n.reqSent.Store(true)
			}
			n.writeMu.Unlock()
			if err != nil {
				return 0, err
			}
			return len(p), nil
		}
		n.writeMu.Unlock()
	}
	return n.stream.Write(p)
}

func (n *nativeStreamConn) Read(p []byte) (int, error) {
	if !n.ackRead {
		n.readMu.Lock()
		if !n.ackRead {
			var hdr [3]byte
			if _, err := io.ReadFull(n.stream, hdr[:]); err != nil {
				n.readMu.Unlock()
				return 0, err
			}
			sz := int(binary.BigEndian.Uint16(hdr[1:3]))
			if hdr[0] != 0 {
				msg := make([]byte, sz)
				_, _ = io.ReadFull(n.stream, msg)
				n.readMu.Unlock()
				return 0, errors.New(string(msg))
			}
			if sz > 0 && sz <= 512 {
				var d [512]byte
				if _, err := io.ReadFull(n.stream, d[:sz]); err != nil {
					n.readMu.Unlock()
					return 0, err
				}
			}
			n.ackRead = true
		}
		n.readMu.Unlock()
	}
	return n.stream.Read(p)
}
func (n *nativeStreamConn) CloseWrite() error                  { return n.stream.Close() }
func (n *nativeStreamConn) Close() error                       { n.stream.CancelRead(0); return n.stream.Close() }
func (n *nativeStreamConn) LocalAddr() net.Addr                { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (n *nativeStreamConn) RemoteAddr() net.Addr               { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (n *nativeStreamConn) SetDeadline(t time.Time) error      { return n.stream.SetDeadline(t) }
func (n *nativeStreamConn) SetReadDeadline(t time.Time) error  { return n.stream.SetReadDeadline(t) }
func (n *nativeStreamConn) SetWriteDeadline(t time.Time) error { return n.stream.SetWriteDeadline(t) }

type dgramMsg struct {
	addr string
	data []byte
}
type virtPktConn struct {
	id   uint32
	c    *ynet2Client
	rxCh chan dgramMsg
	done chan struct{}
	once sync.Once
}

func (v *virtPktConn) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case m := <-v.rxCh:
		n := copy(p, m.data)
		a, _ := net.ResolveUDPAddr("udp", m.addr)
		if a == nil {
			a = &net.UDPAddr{}
		}
		return n, a, nil
	case <-v.done:
		return 0, nil, net.ErrClosed
	}
}
func (v *virtPktConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	v.c.udpMu.RLock()
	qconn := v.c.udpConn
	ok := v.c.udpHealthy.Load()
	v.c.udpMu.RUnlock()
	if !ok || qconn == nil {
		return 0, errors.New("ynet2 udp unavailable")
	}
	var stack [2048]byte
	dst := binary.BigEndian.AppendUint32(stack[:0], v.id)
	dst, err := appendAddr(dst, addr.String())
	if err != nil {
		return 0, err
	}
	dst = append(dst, p...)
	if err := qconn.SendDatagram(dst); err != nil {
		return 0, err
	}
	return len(p), nil
}
func (v *virtPktConn) Close() error {
	v.once.Do(func() {
		close(v.done)
		v.c.pktMu.Lock()
		delete(v.c.pktConns, v.id)
		v.c.pktMu.Unlock()
	})
	return nil
}
func (v *virtPktConn) LocalAddr() net.Addr                { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (v *virtPktConn) SetDeadline(t time.Time) error      { return nil }
func (v *virtPktConn) SetReadDeadline(t time.Time) error  { return nil }
func (v *virtPktConn) SetWriteDeadline(t time.Time) error { return nil }

func buildClientTLS(sni string, insecure bool, pin string, nextProtos []string) *tls.Config {
	cleanPin := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(pin), ":", ""))
	cfg := &tls.Config{ServerName: strings.TrimSpace(sni), MinVersion: tls.VersionTLS13, NextProtos: nextProtos}
	if cleanPin != "" {
		cfg.InsecureSkipVerify = true
		cfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("no cert")
			}
			sum := sha256.Sum256(rawCerts[0])
			if hex.EncodeToString(sum[:]) != cleanPin {
				return errors.New("pinSHA256 mismatch")
			}
			return nil
		}
	} else if insecure || sni == "" {
		cfg.InsecureSkipVerify = true
	}
	return cfg
}

func appendAddr(dst []byte, addr string) ([]byte, error) {
	if ap, err := netip.ParseAddrPort(addr); err == nil {
		ip := ap.Addr()
		if ip.Is4() {
			a4 := ip.As4()
			dst = append(dst, 0x01, a4[0], a4[1], a4[2], a4[3])
		} else {
			a16 := ip.As16()
			dst = append(dst, 0x04)
			dst = append(dst, a16[:]...)
		}
		return binary.BigEndian.AppendUint16(dst, ap.Port()), nil
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, err
	}
	dst = append(dst, 0x03, byte(len(host)))
	dst = append(dst, host...)
	return binary.BigEndian.AppendUint16(dst, uint16(port)), nil
}

func decodeAddr(b []byte) (string, int, error) {
	if len(b) < 4 {
		return "", 0, errors.New("short addr")
	}
	switch b[0] {
	case 0x01:
		var a4 [4]byte
		copy(a4[:], b[1:5])
		return netip.AddrPortFrom(netip.AddrFrom4(a4), binary.BigEndian.Uint16(b[5:7])).String(), 7, nil
	case 0x04:
		var a16 [16]byte
		copy(a16[:], b[1:17])
		return netip.AddrPortFrom(netip.AddrFrom16(a16), binary.BigEndian.Uint16(b[17:19])).String(), 19, nil
	case 0x03:
		dl := int(b[1])
		return net.JoinHostPort(string(b[2:2+dl]), strconv.Itoa(int(binary.BigEndian.Uint16(b[2+dl:4+dl])))), 4 + dl, nil
	default:
		return "", 0, errors.New("unknown addr type")
	}
}
