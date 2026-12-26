package tsubasa

import (
	"context"
	"testing"

	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/option"
)

func TestTsubasaOutboundRegistration(t *testing.T) {
	reg := outbound.NewRegistry()
	RegisterOutbound(reg)
	if _, ok := reg.CreateOptions(Type); !ok {
		t.Fatalf("tsubasa outbound type not registered")
	}
	ob, err := NewOutbound(context.Background(), nil, nil, "tsubasa-test", Options{
		ServerOptions: option.ServerOptions{
			Server:     "1.2.3.4",
			ServerPort: 15300,
		},
		Password:   "test-secret",
		Transport:  "udp",
		Obfs:       true,
		ObfsPrefix: "tls",
		FEC:        true,
	})
	if err != nil {
		t.Fatalf("NewOutbound failed: %v", err)
	}
	defer ob.(*Outbound).Close()
	cfg, _, err := ob.(*Outbound).buildRelayConfig()
	if err != nil {
		t.Fatalf("buildRelayConfig failed: %v", err)
	}
	if !cfg.FEC.Enabled || !cfg.Obfs {
		t.Fatalf("expected FEC=true, Obfs=true, got %+v", cfg)
	}
}
