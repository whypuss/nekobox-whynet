package tsubasa

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AFK-in-RL/tsubasa/crypto"
	"github.com/AFK-in-RL/tsubasa/relay"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/dialer"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common/control"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/service"
)

const Type = "tsubasa"

type Options struct {
	option.DialerOptions
	option.ServerOptions
	Password      string `json:"password"`
	Transport     string `json:"transport,omitempty"`
	WireTransport string `json:"wire_transport,omitempty"`
	Obfs          bool   `json:"obfs,omitempty"`
	ObfsPrefix    string `json:"obfs_prefix,omitempty"`
	Look       string `json:"look,omitempty"`
	SNI        string `json:"sni,omitempty"`
	Also       string `json:"also,omitempty"`
	Via        string `json:"via,omitempty"`
	FEC        bool   `json:"fec,omitempty"`
	MTU        int    `json:"mtu,omitempty"`
	Paths      int    `json:"paths,omitempty"`
	Keepalive  int    `json:"keepalive,omitempty"`
}

func RegisterOutbound(registry *outbound.Registry) {
	outbound.Register[Options](registry, Type, NewOutbound)
}

var _ adapter.InterfaceUpdateListener = (*Outbound)(nil)

// noopPacketIO satisfies relay.PacketIO and relay.ReadWaker for streams-only mode (no TUN).
type noopPacketIO struct {
	wake chan struct{}
	once sync.Once
}

func newNoopPacketIO() *noopPacketIO {
	return &noopPacketIO{wake: make(chan struct{})}
}

func (n *noopPacketIO) ReadPacket() ([]byte, error) {
	<-n.wake
	return nil, relay.ErrNoPacket
}

func (n *noopPacketIO) WritePacket(_ []byte) error { return nil }
func (n *noopPacketIO) WakeRead()                  { n.once.Do(func() { close(n.wake) }) }
func (n *noopPacketIO) Close() error               { n.WakeRead(); return nil }

type session struct {
	client *relay.Client
	app    *noopPacketIO
	cancel context.CancelFunc
}

func (s *session) close() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.app != nil {
		_ = s.app.Close()
	}
}

type Outbound struct {
	outbound.Adapter
	dialer      N.Dialer
	controlFunc control.Func
	opts        Options

	baseCtx    context.Context
	baseCancel context.CancelFunc

	connectMu sync.Mutex
	mu        sync.Mutex
	sess      *session
	closed    bool
}

func NewOutbound(ctx context.Context, _ adapter.Router, _ log.ContextLogger, tag string, opts Options) (adapter.Outbound, error) {
	if opts.Server == "" || opts.ServerPort == 0 {
		return nil, errors.New("tsubasa outbound requires server and server_port")
	}
	if opts.Password == "" {
		return nil, errors.New("tsubasa outbound requires password")
	}
	outboundDialer, err := dialer.New(ctx, opts.DialerOptions, opts.ServerIsDomain())
	if err != nil {
		return nil, err
	}
	ctrl := buildSocketControl(ctx, opts.DialerOptions)
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Outbound{
		Adapter:     outbound.NewAdapterWithDialerOptions(Type, tag, []string{N.NetworkTCP, N.NetworkUDP}, opts.DialerOptions),
		dialer:      outboundDialer,
		controlFunc: ctrl,
		opts:        opts,
		baseCtx:     baseCtx,
		baseCancel:  baseCancel,
	}, nil
}

func buildSocketControl(ctx context.Context, opts option.DialerOptions) control.Func {
	networkManager := service.FromContext[adapter.NetworkManager](ctx)
	platformInterface := service.FromContext[adapter.PlatformInterface](ctx)
	var ctrl control.Func
	var interfaceFinder control.InterfaceFinder
	if networkManager != nil {
		interfaceFinder = networkManager.InterfaceFinder()
	} else {
		interfaceFinder = control.NewDefaultInterfaceFinder()
	}
	if opts.BindInterface != "" {
		ctrl = control.Append(ctrl, control.BindToInterface(interfaceFinder, opts.BindInterface, -1))
	}
	if opts.RoutingMark > 0 {
		ctrl = control.Append(ctrl, control.RoutingMark(uint32(opts.RoutingMark)))
	}
	disableDefaultBind := opts.BindInterface != "" || opts.Inet4BindAddress != nil || opts.Inet6BindAddress != nil
	if networkManager != nil {
		defaultOptions := networkManager.DefaultOptions()
		if defaultOptions.BindInterface != "" && !disableDefaultBind {
			ctrl = control.Append(ctrl, control.BindToInterface(interfaceFinder, defaultOptions.BindInterface, -1))
		} else if networkManager.AutoDetectInterface() && !disableDefaultBind {
			if platformInterface != nil && platformInterface.UsePlatformNetworkInterfaces() {
				ctrl = control.Append(ctrl, networkManager.ProtectFunc())
			} else {
				ctrl = control.Append(ctrl, networkManager.AutoDetectInterfaceFunc())
			}
		}
		if opts.RoutingMark == 0 && defaultOptions.RoutingMark != 0 {
			ctrl = control.Append(ctrl, control.RoutingMark(defaultOptions.RoutingMark))
		}
		ctrl = control.Append(ctrl, networkManager.AutoRedirectOutputMarkFunc())
	}
	if opts.ProtectPath != "" {
		ctrl = control.Append(ctrl, control.ProtectPath(opts.ProtectPath))
	}
	return ctrl
}

func (o *Outbound) Start(stage adapter.StartStage, scope *adapter.Scope) error {
	if stage != adapter.StartStateInitialize {
		return nil
	}
	scope.Add(o.Close)
	return nil
}

func (o *Outbound) InterfaceUpdated(_ context.Context) {
	o.mu.Lock()
	s := o.sess
	o.sess = nil
	o.mu.Unlock()
	if s != nil {
		s.close()
	}
}

func (o *Outbound) buildRelayConfig() (relay.Config, time.Duration, error) {
	transport := strings.ToLower(strings.TrimSpace(o.opts.Transport))
	if transport == "" {
		transport = strings.ToLower(strings.TrimSpace(o.opts.WireTransport))
	}
	if transport == "" || transport == "tcp" {
		transport = "udp"
	}
	if transport == "faketcp-auto" {
		transport = "auto"
	}
	obfsPrefix := strings.ToLower(strings.TrimSpace(o.opts.ObfsPrefix))
	obfsOn := o.opts.Obfs || (obfsPrefix != "" && obfsPrefix != "none")
	if obfsOn && obfsPrefix == "" {
		obfsPrefix = "tls"
	}
	look := strings.ToLower(strings.TrimSpace(o.opts.Look))
	if look != "" {
		obfsOn = false
		obfsPrefix = "none"
	}
	mtu := o.opts.MTU
	if mtu <= 0 {
		mtu = 1452
	}
	paths := o.opts.Paths
	if paths <= 0 {
		paths = 1
	}
	ka := 15 * time.Second
	if o.opts.Keepalive > 0 {
		ka = time.Duration(o.opts.Keepalive) * time.Second
	}

	win, _ := relay.ParseWindowIPTotal("auto")
	pol, _ := relay.ParsePolicy("auto")

	cfg := relay.Config{
		PSK:        crypto.DerivePSK(o.opts.Password),
		Win:        win,
		MaxWire:    mtu,
		Policy:     pol,
		Calibrate:  true,
		FEC:        relay.FECConfig{Enabled: o.opts.FEC, MaxGen: 16, ResidualTarget: 0.001, HARQ: true},
		Obfs:       obfsOn,
		ObfsPrefix: obfsPrefix,
		Look:       look,
		LookName:   strings.TrimSpace(o.opts.SNI),
		Transport:  transport,
		Control:    o.controlFunc,
		Reorder:    true,
		Paths:      paths,
	}
	cfg.Calib.DiscoverMTU = true
	if err := cfg.Validate(); err != nil {
		return relay.Config{}, 0, err
	}
	return cfg, ka, nil
}

func (o *Outbound) resolveServers() ([]*net.UDPAddr, error) {
	primary := net.JoinHostPort(o.opts.Server, strconv.Itoa(int(o.opts.ServerPort)))
	addr, err := net.ResolveUDPAddr("udp", primary)
	if err != nil {
		return nil, fmt.Errorf("tsubasa resolve %s: %w", primary, err)
	}
	servers := []*net.UDPAddr{addr}
	if also := strings.TrimSpace(o.opts.Also); also != "" {
		for _, part := range strings.Split(also, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if _, _, err := net.SplitHostPort(part); err != nil {
				part = net.JoinHostPort(part, strconv.Itoa(int(o.opts.ServerPort)))
			}
			if a, err := net.ResolveUDPAddr("udp", part); err == nil {
				servers = append(servers, a)
			}
		}
	}
	return servers, nil
}

func (o *Outbound) ensureSession(ctx context.Context) (*session, error) {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil, net.ErrClosed
	}
	if o.sess != nil && o.sess.client.StreamsAvailable() {
		s := o.sess
		o.mu.Unlock()
		return s, nil
	}
	o.mu.Unlock()

	o.connectMu.Lock()
	defer o.connectMu.Unlock()

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil, net.ErrClosed
	}
	if o.sess != nil && o.sess.client.StreamsAvailable() {
		s := o.sess
		o.mu.Unlock()
		return s, nil
	}
	old := o.sess
	o.sess = nil
	o.mu.Unlock()
	if old != nil {
		old.close()
	}

	cfg, ka, err := o.buildRelayConfig()
	if err != nil {
		return nil, err
	}
	servers, err := o.resolveServers()
	if err != nil {
		return nil, err
	}

	app := newNoopPacketIO()
	sessCtx, sessCancel := context.WithCancel(o.baseCtx)
	var cli *relay.Client
	if via := strings.TrimSpace(o.opts.Via); via != "" {
		hopCfg := cfg
		hopCfg.PSK = crypto.DerivePSK(via)
		innerCfg := cfg
		innerCfg.Obfs = false
		innerCfg.Look = ""
		innerCfg.Transport = "udp"
		cli = relay.NewCarriedClientVia(app, servers, hopCfg, innerCfg, ka)
	} else {
		cli = relay.NewPacketClient(app, servers, cfg, ka)
	}

	startErrCh := make(chan error, 1)
	go func() {
		startErrCh <- cli.Start(sessCtx)
	}()

	waitCtx, waitCancel := context.WithTimeout(ctx, 12*time.Second)
	defer waitCancel()

	select {
	case err := <-startErrCh:
		if err != nil {
			sessCancel()
			_ = app.Close()
			return nil, fmt.Errorf("tsubasa start: %w", err)
		}
	case <-waitCtx.Done():
		sessCancel()
		_ = app.Close()
		return nil, fmt.Errorf("tsubasa handshake timeout: %w", waitCtx.Err())
	}

	s := &session{client: cli, app: app, cancel: sessCancel}
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		s.close()
		return nil, net.ErrClosed
	}
	o.sess = s
	o.mu.Unlock()
	return s, nil
}

func (o *Outbound) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	sess, err := o.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	switch N.NetworkName(network) {
	case N.NetworkTCP:
		conn, err := sess.client.OpenStream(destination.String())
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		// Retry once on fresh session if streams dropped
		o.mu.Lock()
		if o.sess == sess {
			o.sess = nil
		}
		o.mu.Unlock()
		sess.close()
		sess, err = o.ensureSession(ctx)
		if err != nil {
			return nil, err
		}
		return sess.client.OpenStream(destination.String())
	case N.NetworkUDP:
		flow, err := sess.client.OpenUDP(destination.String())
		if err != nil {
			return nil, err
		}
		return &udpFlowConn{flow: flow, remote: destination.UDPAddr()}, nil
	default:
		return nil, fmt.Errorf("tsubasa unsupported network: %s", network)
	}
}

func (o *Outbound) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	sess, err := o.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	if destination.Port != 0 {
		flow, err := sess.client.OpenUDP(destination.String())
		if err != nil {
			return nil, err
		}
		var remote net.Addr = destination
		if !destination.IsFqdn() {
			remote = destination.UDPAddr()
		}
		return &udpFlowPacketConn{flow: flow, remote: remote}, nil
	}
	return &udpLazyFlowPacketConn{client: sess.client}, nil
}

func (o *Outbound) Close() error {
	if o.baseCancel != nil {
		o.baseCancel()
	}
	o.mu.Lock()
	o.closed = true
	s := o.sess
	o.sess = nil
	o.mu.Unlock()
	if s != nil {
		s.close()
	}
	return nil
}

// udpFlowConn wraps relay.DatagramFlow as net.Conn.
type udpFlowConn struct {
	flow   relay.DatagramFlow
	remote net.Addr
}

func (c *udpFlowConn) Read(b []byte) (int, error) {
	p, err := c.flow.ReadDatagram()
	if err != nil {
		return 0, err
	}
	return copy(b, p), nil
}

func (c *udpFlowConn) Write(b []byte) (int, error) {
	if err := c.flow.SendDatagram(b); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (c *udpFlowConn) Close() error                       { return c.flow.Close() }
func (c *udpFlowConn) LocalAddr() net.Addr                { return &net.UDPAddr{IP: net.IPv4zero} }
func (c *udpFlowConn) RemoteAddr() net.Addr               { return c.remote }
func (c *udpFlowConn) SetDeadline(t time.Time) error      { return c.flow.SetReadDeadline(t) }
func (c *udpFlowConn) SetReadDeadline(t time.Time) error  { return c.flow.SetReadDeadline(t) }
func (c *udpFlowConn) SetWriteDeadline(_ time.Time) error { return nil }

// udpFlowPacketConn wraps relay.DatagramFlow as net.PacketConn.
type udpFlowPacketConn struct {
	flow   relay.DatagramFlow
	remote net.Addr
}

func (c *udpFlowPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	b, err := c.flow.ReadDatagram()
	if err != nil {
		return 0, nil, err
	}
	return copy(p, b), c.remote, nil
}

func (c *udpFlowPacketConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	if err := c.flow.SendDatagram(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *udpFlowPacketConn) Close() error                       { return c.flow.Close() }
func (c *udpFlowPacketConn) LocalAddr() net.Addr                { return &net.UDPAddr{IP: net.IPv4zero} }
func (c *udpFlowPacketConn) SetDeadline(t time.Time) error      { return c.flow.SetReadDeadline(t) }
func (c *udpFlowPacketConn) SetReadDeadline(t time.Time) error  { return c.flow.SetReadDeadline(t) }
func (c *udpFlowPacketConn) SetWriteDeadline(_ time.Time) error { return nil }

type udpLazyFlowPacketConn struct {
	client *relay.Client
	mu     sync.Mutex
	flow   relay.DatagramFlow
	remote net.Addr
	ready  chan struct{}
	closed bool
}

func (c *udpLazyFlowPacketConn) ensureReadyChan() chan struct{} {
	if c.ready == nil {
		c.ready = make(chan struct{})
	}
	return c.ready
}

func (c *udpLazyFlowPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	flow := c.flow
	if flow == nil {
		if addr == nil {
			c.mu.Unlock()
			return 0, errors.New("tsubasa WriteTo requires destination address")
		}
		var err error
		flow, err = c.client.OpenUDP(addr.String())
		if err != nil {
			c.mu.Unlock()
			return 0, err
		}
		c.flow = flow
		c.remote = addr
		ch := c.ensureReadyChan()
		close(ch)
	}
	c.mu.Unlock()
	if err := flow.SendDatagram(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *udpLazyFlowPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, nil, net.ErrClosed
	}
	flow := c.flow
	remote := c.remote
	var ch chan struct{}
	if flow == nil {
		ch = c.ensureReadyChan()
	}
	c.mu.Unlock()
	if flow == nil {
		<-ch
		c.mu.Lock()
		if c.closed || c.flow == nil {
			c.mu.Unlock()
			return 0, nil, net.ErrClosed
		}
		flow = c.flow
		remote = c.remote
		c.mu.Unlock()
	}
	b, err := flow.ReadDatagram()
	if err != nil {
		return 0, nil, err
	}
	return copy(p, b), remote, nil
}

func (c *udpLazyFlowPacketConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	flow := c.flow
	if flow == nil && c.ready != nil {
		close(c.ready)
	}
	c.mu.Unlock()
	if flow != nil {
		return flow.Close()
	}
	return nil
}

func (c *udpLazyFlowPacketConn) LocalAddr() net.Addr { return &net.UDPAddr{IP: net.IPv4zero} }
func (c *udpLazyFlowPacketConn) SetDeadline(t time.Time) error {
	return c.SetReadDeadline(t)
}
func (c *udpLazyFlowPacketConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	flow := c.flow
	c.mu.Unlock()
	if flow != nil {
		return flow.SetReadDeadline(t)
	}
	return nil
}
func (c *udpLazyFlowPacketConn) SetWriteDeadline(_ time.Time) error { return nil }
