package core_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core"
)

// The settings page can send anything: a refused value must name its field and leave config.yaml untouched, or the
// next lo would fail to start on a file the dashboard broke.
func TestSetProxyRefusesBadValuesWithoutWriting(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)

	valid := contract.ProxyConfig{
		Provider: "caddy", HTTPPort: 7080, HTTPSPort: 7443, Address: "domain", Domain: "lo",
		Host: "{service}.{workspace}", IP: "loopback", DNSPort: 7053,
	}

	c := core.New(config.Settings{Proxy: config.ProxySettings{}}, t.TempDir(), nil, nil)

	for _, tc := range []struct {
		field  string
		mutate func(*contract.ProxyConfig)
	}{
		{"address", func(p *contract.ProxyConfig) { p.Address = "hostname" }},
		{"ip", func(p *contract.ProxyConfig) { p.IP = "wifi" }},
		{"domain", func(p *contract.ProxyConfig) { p.Domain = "my..lo" }},
		{"domain", func(p *contract.ProxyConfig) { p.Domain = "Lo" }},
		{"host", func(p *contract.ProxyConfig) { p.Host = "{service}-{workspace}" }},
		{"httpPort", func(p *contract.ProxyConfig) { p.HTTPPort = 0 }},
		{"httpsPort", func(p *contract.ProxyConfig) { p.HTTPSPort = 70000 }},
		{"dnsPort", func(p *contract.ProxyConfig) { p.DNSPort = 7080 }},
	} {
		p := valid
		tc.mutate(&p)

		_, err := c.SetProxy(t.Context(), p)

		var e *contract.Error
		if !errors.As(err, &e) || e.Code != contract.Invalid || !strings.Contains(e.Message, tc.field) {
			t.Errorf("%s: got %v", tc.field, err)
		}
	}

	if _, err := os.Stat(filepath.Join(cfg, "localspace", "config.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config.yaml was written: %v", err)
	}
}
