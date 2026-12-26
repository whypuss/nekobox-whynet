package masque

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/dialer"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	singbufio "github.com/sagernet/sing/common/bufio"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

const Type = "masque"

type Options struct {
	option.DialerOptions
	option.ServerOptions
	PrivateKey           string   `json:"private_key"`
	PublicKey            string   `json:"public_key,omitempty"`
	IP                   string   `json:"ip,omitempty"`
	IPv6                 string   `json:"ipv6,omitempty"`
	URI                  string   `json:"uri,omitempty"`
	SNI                  string   `json:"sni,omitempty"`
	MTU                  uint32   `json:"mtu,omitempty"`
	UDP                  bool     `json:"udp,omitempty"`
	RemoteDNSResolve     bool     `json:"remote_dns_resolve,omitempty"`
	DNS                  []string `json:"dns,omitempty"`
	CongestionController string   `json:"congestion_controller,omitempty"`
}

func RegisterOutbound(registry *outbound.Registry) {
	outbound.Register[Options](registry, Type, NewOutbound)
}

var _ adapter.InterfaceUpdateListener = (*Outbound)(nil)

type Outbound struct {
	outbound.Adapter
	dialer N.Dialer
	opts   Options

	baseCtx    context.Context
	baseCancel context.CancelFunc

	connectMu sync.Mutex
	mu        sync.Mutex
	tunnel    *masqueTunnel
	closed    bool
}

func NewOutbound(ctx context.Context, _ adapter.Router, _ log.ContextLogger, tag string, opts Options) (adapter.Outbound, error) {
	if opts.Server == "" || opts.ServerPort == 0 {
		return nil, errors.New("masque outbound requires server and server_port")
	}
	if opts.PrivateKey == "" {
		return nil, errors.New("masque outbound requires private_key")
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

func (o *Outbound) ensureTunnel(ctx context.Context) (*masqueTunnel, error) {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil, net.ErrClosed
	}
	if o.tunnel != nil && o.tunnel.isHealthy() {
		t := o.tunnel
		o.mu.Unlock()
		return t, nil
	}
	o.mu.Unlock()

	o.connectMu.Lock()
	defer o.connectMu.Unlock()

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil, net.ErrClosed
	}
	if o.tunnel != nil && o.tunnel.isHealthy() {
		t := o.tunnel
		o.mu.Unlock()
		return t, nil
	}
	old := o.tunnel
	o.tunnel = nil
	o.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}

	dialCtx, cancel := context.WithTimeout(o.baseCtx, 12*time.Second)
	defer cancel()
	stopWatch := context.AfterFunc(ctx, cancel)
	defer stopWatch()

	tun, err := dialMasqueTunnel(dialCtx, o.dialer, o.opts)
	if err != nil {
		return nil, err
	}

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		_ = tun.Close()
		return nil, net.ErrClosed
	}
	o.tunnel = tun
	o.mu.Unlock()
	return tun, nil
}

func (o *Outbound) invalidateTunnel(t *masqueTunnel) {
	o.mu.Lock()
	if o.tunnel == t {
		o.tunnel = nil
	}
	o.mu.Unlock()
	if t != nil {
		_ = t.Close()
	}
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
	t := o.tunnel
	o.tunnel = nil
	o.mu.Unlock()
	if t != nil {
		_ = t.Close()
	}
}

func (o *Outbound) resolveDest(ctx context.Context, tun *masqueTunnel, destination M.Socksaddr) ([]netip.Addr, error) {
	if !destination.IsFqdn() {
		return []netip.Addr{destination.Addr.Unmap()}, nil
	}
	return tun.resolveDomain(ctx, destination.Fqdn)
}

func (o *Outbound) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	switch N.NetworkName(network) {
	case N.NetworkTCP:
		tun, err := o.ensureTunnel(ctx)
		if err != nil {
			return nil, err
		}
		addrs, err := o.resolveDest(ctx, tun, destination)
		if err != nil {
			if !tun.isHealthy() && ctx.Err() == nil {
				o.invalidateTunnel(tun)
				tun, err = o.ensureTunnel(ctx)
				if err != nil {
					return nil, err
				}
				addrs, err = o.resolveDest(ctx, tun, destination)
			}
			if err != nil {
				return nil, err
			}
		}
		var lastErr error
		for _, ip := range addrs {
			conn, derr := tun.stack.DialTCP(ctx, ip, destination.Port)
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
			if !tun.isHealthy() {
				break
			}
		}
		if !tun.isHealthy() && ctx.Err() == nil {
			o.invalidateTunnel(tun)
			tun, err = o.ensureTunnel(ctx)
			if err != nil {
				return nil, err
			}
			for _, ip := range addrs {
				conn, derr := tun.stack.DialTCP(ctx, ip, destination.Port)
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
		}
		return nil, lastErr
	case N.NetworkUDP:
		pc, err := o.ListenPacket(ctx, destination)
		if err != nil {
			return nil, err
		}
		if destination.IsFqdn() {
			tun, err := o.ensureTunnel(ctx)
			if err != nil {
				_ = pc.Close()
				return nil, err
			}
			addrs, err := o.resolveDest(ctx, tun, destination)
			if err != nil || len(addrs) == 0 {
				_ = pc.Close()
				return nil, err
			}
			destination = M.SocksaddrFrom(addrs[0], destination.Port)
		}
		return singbufio.NewBindPacketConn(pc, destination), nil
	default:
		return nil, fmt.Errorf("masque unsupported network: %s", network)
	}
}

func (o *Outbound) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	tun, err := o.ensureTunnel(ctx)
	if err != nil {
		return nil, err
	}
	isV6 := !destination.IsFqdn() && destination.Addr.IsValid() && destination.Addr.Unmap().Is6()
	return tun.stack.ListenUDP(isV6)
}

func (o *Outbound) Close() error {
	if o.baseCancel != nil {
		o.baseCancel()
	}
	o.mu.Lock()
	o.closed = true
	t := o.tunnel
	o.tunnel = nil
	o.mu.Unlock()
	if t != nil {
		return t.Close()
	}
	return nil
}
