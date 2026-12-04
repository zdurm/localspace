package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sanlilab/localspace/internal/config"
)

// The settings page rewrites only the proxy section: the rest of config.yaml, comments included, is the user's.
func TestSaveProxyKeepsTheRestOfTheFile(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)

	file := filepath.Join(cfg, "localspace", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}

	before := "# my machine\nengines:\n  container: docker # keep\nproxy:\n  http_port: 9000\nports: 21000-21999\n"
	if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}

	want := config.ProxySettings{Domain: "test", HTTPS: true}.WithDefaults()
	if err := config.SaveProxy(want); err != nil {
		t.Fatal(err)
	}

	got, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}

	if got.Proxy != want || got.Ports != "21000-21999" || got.Engines.Container != "docker" {
		t.Fatalf("loaded %+v", got)
	}

	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(text), "# my machine") || !strings.Contains(string(text), "# keep") {
		t.Fatalf("comments lost:\n%s", text)
	}
}

// Saving one section must not undo another saved meanwhile: a proxy save that read mcp.enabled before the MCP
// switch turned it on would otherwise write the old value back, and the switch would silently not hold.
func TestConcurrentSavesKeepEachOthersSections(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	proxy := config.ProxySettings{Domain: "test", HTTPS: true}.WithDefaults()

	var wg sync.WaitGroup

	for range 20 {
		wg.Go(func() {
			if err := config.SaveProxy(proxy); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if err := config.SaveMCP(config.MCPSettings{Enabled: true}); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	got, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}

	if !got.MCP.Enabled || got.Proxy != proxy {
		t.Fatalf("after concurrent saves: mcp %+v, proxy %+v", got.MCP, got.Proxy)
	}
}

// HTTPS is the default only when config.yaml does not mention it: a file that says https: false keeps HTTP.
func TestHTTPSDefaultsOnUnlessTheFileSaysOff(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)

	if s, err := config.Load(); err != nil || !s.Proxy.HTTPS {
		t.Fatalf("no config.yaml: https=%v err=%v, want true", s.Proxy.HTTPS, err)
	}

	file := filepath.Join(cfg, "localspace", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(file, []byte("proxy:\n  https: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if s, err := config.Load(); err != nil || s.Proxy.HTTPS {
		t.Fatalf("https: false: https=%v err=%v, want false", s.Proxy.HTTPS, err)
	}
}

func TestDomainSuffixValidation(t *testing.T) {
	for _, domain := range []string{"lo", "dev.example.com", "a-b.localhost"} {
		p := config.ProxySettings{Domain: domain}.WithDefaults()
		if err := p.Validate(); err != nil {
			t.Errorf("%s: %v", domain, err)
		}
	}
	for _, domain := range []string{"bad..example", "https://example.com", "example.com/path", "*.example.com", "-bad.example", "example.com.", strings.Repeat("a", 64) + ".example"} {
		p := config.ProxySettings{Domain: domain}.WithDefaults()
		if err := p.Validate(); err == nil {
			t.Errorf("accepted %s", domain)
		}
	}
}
