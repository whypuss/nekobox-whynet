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
      "tag": "proxy",
      "server": "1.2.3.4",
      "server_port": 28443,
      "token": "0123456789abcdef0123456789abcdef",
      "mode": "hybrid",
      "pin_sha256": "60bf23bec4f9e4e7478ef83b9527c749043243fff8edf84a2fda7fe984fb7435",
      "up_mbps": 100,
      "down_mbps": 200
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
		t.Fatalf("runCheck failed for whynet outbound: %v", err)
	}
}
