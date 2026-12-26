package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSingBoxWhyNetCheckConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := `{
  "log": { "level": "warn" },
  "inbounds": [
    { "type": "mixed", "tag": "mixed-in", "listen": "127.0.0.1", "listen_port": 10808 }
  ],
  "outbounds": [
    {
      "type": "whynet",
      "tag": "proxy-whynet",
      "server": "1.2.3.4",
      "server_port": 28443,
      "token": "0123456789abcdef0123456789abcdef",
      "mode": "hybrid",
      "pin_sha256": "60bf23bec4f9e4e7478ef83b9527c749043243fff8edf84a2fda7fe984fb7435",
      "up_mbps": 100,
      "down_mbps": 200
    },
    {
      "type": "masque",
      "tag": "proxy-masque",
      "server": "162.159.198.2",
      "server_port": 443,
      "private_key": "MHcCAQEEIL17YE7qaNo1RjUqQ3UT1B4hVhgOVh/0SlISBZIH49VEoAoGCCqGSM49AwEHoUQDQgAEvEjuWzLkMvYslAFnSS9xKpGs+LC5QMZ2ZJGZ/WL/FvNb67BCzHo6EuVYjjHtpT4AkbjmOGJly9qqCbcBffHdRg==",
      "public_key": "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEIaU7MToJm9NKp8YfGxR6r+/h4mcG7SxI8tsW8OR1A5tv/zCzVbCRRh2t87/kxnP6lAy0lkr7qYwu+ox+k3dr6w==",
      "ip": "172.16.0.2",
      "ipv6": "2606:4700:110:8f50:5b8f:8cd9:5426:2098",
      "uri": "https://cloudflareaccess.com",
      "sni": "www.cloudflareaccess.com",
      "mtu": 1280,
      "udp": true,
      "remote_dns_resolve": true,
      "congestion_controller": "bbr",
      "dns": ["1.1.1.1", "8.8.8.8"]
    },
    {
      "type": "tsubasa",
      "tag": "proxy-tsubasa",
      "server": "1.2.3.4",
      "server_port": 15300,
      "password": "test-tsubasa-password",
      "transport": "udp",
      "obfs": true,
      "obfs_prefix": "tls",
      "fec": true
    },
    { "type": "direct", "tag": "direct" }
  ]
}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := parseArgs([]string{"check", "-c", cfgPath, "--disable-color"})
	if err != nil {
		t.Fatalf("parseArgs failed: %v", err)
	}
	ctx := newBaseContext(true)
	if err := runCheck(ctx, f); err != nil {
		t.Fatalf("runCheck failed for whynet/masque/tsubasa outbounds: %v", err)
	}
}
