package masque

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/option"
)

func TestKeyParsingAndCertGeneration(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	b64Priv := base64.StdEncoding.EncodeToString(ecDER)
	parsedPriv, err := parseECPrivateKey(b64Priv)
	if err != nil {
		t.Fatalf("parseECPrivateKey: %v", err)
	}
	cert, err := makeSelfSignedClientCert(parsedPriv)
	if err != nil || len(cert.Certificate) == 0 {
		t.Fatalf("makeSelfSignedClientCert: %v", err)
	}

	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	parsedPub, err := parsePublicKey(base64.StdEncoding.EncodeToString(pubDER))
	if err != nil {
		t.Fatalf("parsePublicKey: %v", err)
	}
	if !publicKeysEqual(parsedPub, &priv.PublicKey) {
		t.Fatal("publicKeysEqual mismatch")
	}
}

func TestMasqueStackCreateAndCloseNoDeadlock(t *testing.T) {
	ms, err := newMasqueStack("172.16.0.2", "2606:4700:110:8be3:8b39:a0e2:ddfc:def3", 1280)
	if err != nil {
		t.Fatalf("newMasqueStack: %v", err)
	}
	pc, err := ms.ListenUDP(false)
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer pc.Close()

	done := make(chan struct{})
	go func() {
		_ = ms.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("masqueStack.Close() timed out")
	}
}

func TestMasqueOutboundRegistration(t *testing.T) {
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecDER, _ := x509.MarshalECPrivateKey(priv)

	reg := outbound.NewRegistry()
	RegisterOutbound(reg)

	rawOpts, ok := reg.CreateOptions(Type)
	if !ok {
		t.Fatal("masque outbound type not registered")
	}
	opts, ok := rawOpts.(*Options)
	if !ok {
		t.Fatalf("unexpected options type: %T", rawOpts)
	}
	opts.ServerOptions = option.ServerOptions{Server: "162.159.198.2", ServerPort: 443}
	opts.PrivateKey = base64.StdEncoding.EncodeToString(ecDER)
	opts.IP = "172.16.0.2"
	opts.URI = "https://cloudflareaccess.com"
	opts.SNI = "www.cloudflareaccess.com"
	opts.MTU = 1280

	ob, err := reg.CreateOutbound(context.Background(), nil, nil, "masque-out", Type, opts)
	if err != nil {
		t.Fatalf("CreateOutbound: %v", err)
	}
	if ob.Type() != Type || ob.Tag() != "masque-out" {
		t.Fatalf("unexpected metadata: type=%s tag=%s", ob.Type(), ob.Tag())
	}
	if err := ob.(*Outbound).Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
