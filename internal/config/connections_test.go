package config_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
)

func TestConnectionModeUpdatesAreAtomicAndKeepOtherSettings(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	dir := filepath.Join(root, "localspace")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw := `ports: 22000-22999
connections:
  services:
    api:
      local: {workspace: backend, service: api}
      remote: {url: https://remote.example.test}
    mcp:
      local: {workspace: tools, service: mcp}
      remote: {url: https://tools.example.test}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, name := range []string{"api", "mcp"} {
		name := name
		wg.Go(func() {
			for range 8 {
				if _, err := config.ChangeConnectionMode(contract.ConnectionModeChange{Name: name, Mode: contract.ConnectionRemote}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	s, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if s.Ports != "22000-22999" || s.Connections.Services["api"].Mode != contract.ConnectionRemote || s.Connections.Services["mcp"].Mode != contract.ConnectionRemote {
		t.Fatal(s.Connections)
	}
	before, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.ChangeConnectionMode(contract.ConnectionModeChange{Name: "api", Mode: "typo"}); err == nil {
		t.Fatal("accepted invalid mode")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if string(before) != string(after) {
		t.Fatal("invalid update changed config")
	}
}

func TestConnectionRemoteProfilesRejectEmbeddedCredentials(t *testing.T) {
	for _, endpoint := range []string{"https://user:password@example.test", "file:///tmp/a", "https://example.test:99999"} {
		c := config.Connections{Services: map[string]contract.ConnectionSpec{"api": {Local: contract.ConnectionLocalTarget{Workspace: "api", Service: "api"}, Remote: contract.ConnectionRemoteTarget{URL: endpoint}}}}
		if err := c.Validate(); err == nil {
			t.Errorf("accepted invalid remote profile URL")
		}
	}
}
