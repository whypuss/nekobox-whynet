package masque

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/sagernet/gvisor/pkg/buffer"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv6"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/icmp"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/tcp"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/udp"
	"github.com/sagernet/gvisor/pkg/waiter"
)

const masqueNIC tcpip.NICID = 1

type masqueStack struct {
	s          *stack.Stack
	mtu        uint32
	addr4      tcpip.Address
	addr6      tcpip.Address
	hasV4      bool
	hasV6      bool
	outbound   chan []byte
	done       chan struct{}
	closeOnce  sync.Once
	dispatcher stack.NetworkDispatcher
	dispMu     sync.RWMutex
}

func newMasqueStack(ip4Str, ip6Str string, mtu uint32) (*masqueStack, error) {
	if mtu < 576 || mtu > 1500 {
		mtu = 1280
	}
	ms := &masqueStack{
		mtu:      mtu,
		outbound: make(chan []byte, 512),
		done:     make(chan struct{}),
	}

	s := stack.New(stack.Options{
		NetworkProtocols: []stack.NetworkProtocolFactory{
			ipv4.NewProtocol,
			ipv6.NewProtocol,
		},
		TransportProtocols: []stack.TransportProtocolFactory{
			tcp.NewProtocol,
			udp.NewProtocol,
			icmp.NewProtocol4,
			icmp.NewProtocol6,
		},
	})

	if gErr := s.CreateNIC(masqueNIC, (*masqueEndpoint)(ms)); gErr != nil {
		s.Close()
		return nil, fmt.Errorf("masque gvisor create nic: %s", gErr.String())
	}

	if ip4Str != "" {
		a4, err := parseHostIP(ip4Str)
		if err != nil || !a4.Is4() {
			s.Close()
			return nil, fmt.Errorf("masque invalid ipv4 %q", ip4Str)
		}
		ms.addr4 = tcpip.AddrFrom4(a4.As4())
		ms.hasV4 = true
		if gErr := s.AddProtocolAddress(masqueNIC, tcpip.ProtocolAddress{
			Protocol: ipv4.ProtocolNumber,
			AddressWithPrefix: tcpip.AddressWithPrefix{
				Address:   ms.addr4,
				PrefixLen: 32,
			},
		}, stack.AddressProperties{}); gErr != nil {
			s.Close()
			return nil, fmt.Errorf("masque add ipv4: %s", gErr.String())
		}
	}

	if ip6Str != "" {
		a6, err := parseHostIP(ip6Str)
		if err != nil || !a6.Is6() {
			s.Close()
			return nil, fmt.Errorf("masque invalid ipv6 %q", ip6Str)
		}
		ms.addr6 = tcpip.AddrFrom16(a6.As16())
		ms.hasV6 = true
		if gErr := s.AddProtocolAddress(masqueNIC, tcpip.ProtocolAddress{
			Protocol: ipv6.ProtocolNumber,
			AddressWithPrefix: tcpip.AddressWithPrefix{
				Address:   ms.addr6,
				PrefixLen: 128,
			},
		}, stack.AddressProperties{}); gErr != nil {
			s.Close()
			return nil, fmt.Errorf("masque add ipv6: %s", gErr.String())
		}
	}

	if !ms.hasV4 && !ms.hasV6 {
		ms.addr4 = tcpip.AddrFrom4([4]byte{172, 16, 0, 2})
		ms.hasV4 = true
		_ = s.AddProtocolAddress(masqueNIC, tcpip.ProtocolAddress{
			Protocol: ipv4.ProtocolNumber,
			AddressWithPrefix: tcpip.AddressWithPrefix{
				Address:   ms.addr4,
				PrefixLen: 32,
			},
		}, stack.AddressProperties{})
	}

	s.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: masqueNIC},
		{Destination: header.IPv6EmptySubnet, NIC: masqueNIC},
	})
	_ = s.SetSpoofing(masqueNIC, true)
	_ = s.SetPromiscuousMode(masqueNIC, true)

	sackOpt := tcpip.TCPSACKEnabled(true)
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &sackOpt)
	modOpt := tcpip.TCPModerateReceiveBufferOption(true)
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &modOpt)
	rxOpt := tcpip.TCPReceiveBufferSizeRangeOption{
		Min:     4 * 1024,
		Default: 512 * 1024,
		Max:     8 * 1024 * 1024,
	}
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &rxOpt)
	txOpt := tcpip.TCPSendBufferSizeRangeOption{
		Min:     4 * 1024,
		Default: 512 * 1024,
		Max:     8 * 1024 * 1024,
	}
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &txOpt)

	ms.s = s
	return ms, nil
}

func parseHostIP(raw string) (netip.Addr, error) {
	if p, err := netip.ParsePrefix(raw); err == nil {
		return p.Addr().Unmap(), nil
	}
	a, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}, err
	}
	return a.Unmap(), nil
}

func (ms *masqueStack) InjectInbound(pkt []byte) {
	if len(pkt) < 20 {
		return
	}
	ms.dispMu.RLock()
	disp := ms.dispatcher
	ms.dispMu.RUnlock()
	if disp == nil {
		return
	}
	var proto tcpip.NetworkProtocolNumber
	switch header.IPVersion(pkt) {
	case header.IPv4Version:
		proto = header.IPv4ProtocolNumber
	case header.IPv6Version:
		proto = header.IPv6ProtocolNumber
	default:
		return
	}
	pb := stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload: buffer.MakeWithData(pkt),
	})
	disp.DeliverNetworkPacket(proto, pb)
	pb.DecRef()
}

func (ms *masqueStack) DialTCP(ctx context.Context, ip netip.Addr, port uint16) (net.Conn, error) {
	ip = ip.Unmap()
	var proto tcpip.NetworkProtocolNumber
	var bind tcpip.FullAddress
	var remote tcpip.FullAddress
	if ip.Is4() {
		if !ms.hasV4 {
			return nil, errors.New("masque: no ipv4 address configured")
		}
		proto = header.IPv4ProtocolNumber
		bind = tcpip.FullAddress{NIC: masqueNIC, Addr: ms.addr4}
		remote = tcpip.FullAddress{NIC: masqueNIC, Addr: tcpip.AddrFrom4(ip.As4()), Port: port}
	} else {
		if !ms.hasV6 {
			return nil, errors.New("masque: no ipv6 address configured")
		}
		proto = header.IPv6ProtocolNumber
		bind = tcpip.FullAddress{NIC: masqueNIC, Addr: ms.addr6}
		remote = tcpip.FullAddress{NIC: masqueNIC, Addr: tcpip.AddrFrom16(ip.As16()), Port: port}
	}

	var wq waiter.Queue
	ep, gErr := ms.s.NewEndpoint(tcp.ProtocolNumber, proto, &wq)
	if gErr != nil {
		return nil, errors.New(gErr.String())
	}

	waitEntry, notifyCh := waiter.NewChannelEntry(waiter.WritableEvents)
	wq.EventRegister(&waitEntry)
	defer wq.EventUnregister(&waitEntry)

	if err := ctx.Err(); err != nil {
		ep.Close()
		return nil, err
	}
	if gErr = ep.Bind(bind); gErr != nil {
		ep.Close()
		return nil, fmt.Errorf("masque tcp bind: %s", gErr.String())
	}
	gErr = ep.Connect(remote)
	if _, ok := gErr.(*tcpip.ErrConnectStarted); ok {
		select {
		case <-ctx.Done():
			ep.Close()
			return nil, ctx.Err()
		case <-ms.done:
			ep.Close()
			return nil, net.ErrClosed
		case <-notifyCh:
		}
		gErr = ep.LastError()
	}
	if gErr != nil {
		ep.Close()
		return nil, fmt.Errorf("masque tcp connect %s:%d: %s", ip, port, gErr.String())
	}
	ep.SocketOptions().SetKeepAlive(true)
	idle := tcpip.KeepaliveIdleOption(15 * time.Second)
	_ = ep.SetSockOpt(&idle)
	interval := tcpip.KeepaliveIntervalOption(15 * time.Second)
	_ = ep.SetSockOpt(&interval)
	return gonet.NewTCPConn(&wq, ep), nil
}

func (ms *masqueStack) DialUDP(ip netip.Addr, port uint16) (*gonet.UDPConn, error) {
	ip = ip.Unmap()
	var proto tcpip.NetworkProtocolNumber
	var bind tcpip.FullAddress
	var remote tcpip.FullAddress
	if ip.Is4() {
		if !ms.hasV4 {
			return nil, errors.New("masque: no ipv4 address configured")
		}
		proto = header.IPv4ProtocolNumber
		bind = tcpip.FullAddress{NIC: masqueNIC, Addr: ms.addr4}
		remote = tcpip.FullAddress{NIC: masqueNIC, Addr: tcpip.AddrFrom4(ip.As4()), Port: port}
	} else {
		if !ms.hasV6 {
			return nil, errors.New("masque: no ipv6 address configured")
		}
		proto = header.IPv6ProtocolNumber
		bind = tcpip.FullAddress{NIC: masqueNIC, Addr: ms.addr6}
		remote = tcpip.FullAddress{NIC: masqueNIC, Addr: tcpip.AddrFrom16(ip.As16()), Port: port}
	}
	return gonet.DialUDP(ms.s, &bind, &remote, proto)
}

func (ms *masqueStack) ListenUDP(isV6 bool) (*gonet.UDPConn, error) {
	var proto tcpip.NetworkProtocolNumber
	var bind tcpip.FullAddress
	if isV6 && ms.hasV6 {
		proto = header.IPv6ProtocolNumber
		bind = tcpip.FullAddress{NIC: masqueNIC, Addr: ms.addr6}
	} else if ms.hasV4 {
		proto = header.IPv4ProtocolNumber
		bind = tcpip.FullAddress{NIC: masqueNIC, Addr: ms.addr4}
	} else if ms.hasV6 {
		proto = header.IPv6ProtocolNumber
		bind = tcpip.FullAddress{NIC: masqueNIC, Addr: ms.addr6}
	} else {
		return nil, errors.New("masque: no local ip configured")
	}
	return gonet.DialUDP(ms.s, &bind, nil, proto)
}

func (ms *masqueStack) Close() error {
	ms.closeOnce.Do(func() {
		close(ms.done)
		if ms.s != nil {
			ms.s.Close()
			for _, ep := range ms.s.CleanupEndpoints() {
				ep.Abort()
			}
		}
	})
	return nil
}

// masqueEndpoint implements gVisor stack.LinkEndpoint.
type masqueEndpoint masqueStack

var _ stack.LinkEndpoint = (*masqueEndpoint)(nil)

func (ep *masqueEndpoint) MTU() uint32                                  { return ep.mtu }
func (ep *masqueEndpoint) SetMTU(uint32)                                {}
func (ep *masqueEndpoint) MaxHeaderLength() uint16                      { return 0 }
func (ep *masqueEndpoint) LinkAddress() tcpip.LinkAddress               { return "" }
func (ep *masqueEndpoint) SetLinkAddress(tcpip.LinkAddress)             {}
func (ep *masqueEndpoint) Capabilities() stack.LinkEndpointCapabilities { return stack.CapabilityRXChecksumOffload }
func (ep *masqueEndpoint) Wait()                                        {}
func (ep *masqueEndpoint) ARPHardwareType() header.ARPHardwareType      { return header.ARPHardwareNone }
func (ep *masqueEndpoint) AddHeader(*stack.PacketBuffer)                {}
func (ep *masqueEndpoint) ParseHeader(*stack.PacketBuffer) bool         { return true }
func (ep *masqueEndpoint) Close()                                       {}
func (ep *masqueEndpoint) SetOnCloseAction(func())                      {}

func (ep *masqueEndpoint) Attach(dispatcher stack.NetworkDispatcher) {
	ep.dispMu.Lock()
	ep.dispatcher = dispatcher
	ep.dispMu.Unlock()
}

func (ep *masqueEndpoint) IsAttached() bool {
	ep.dispMu.RLock()
	ok := ep.dispatcher != nil
	ep.dispMu.RUnlock()
	return ok
}

func (ep *masqueEndpoint) WritePackets(list stack.PacketBufferList) (int, tcpip.Error) {
	sent := 0
	for _, pb := range list.AsSlice() {
		total := pb.Size()
		if total <= 0 {
			continue
		}
		// Prepend RFC 9484 Context ID 0x00 (1 byte) so the datagram pump is zero-copy!
		pkt := make([]byte, 1+total)
		pkt[0] = 0x00
		off := 1
		for _, sl := range pb.AsSlices() {
			off += copy(pkt[off:], sl)
		}
		select {
		case <-ep.done:
			return sent, &tcpip.ErrClosedForSend{}
		case ep.outbound <- pkt:
			sent++
		default:
			// Drop oldest tail packet under severe backpressure rather than blocking gVisor.
			sent++
		}
	}
	return sent, nil
}
