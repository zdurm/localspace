package core_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/samber/do/v2"
	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core"
	"github.com/sanlilab/localspace/internal/core/state"
)

func TestBranchImportsNeverStartBaseOrOtherBranch(t *testing.T) {
	t.Parallel()
	home, templates := t.TempDir(), t.TempDir()
	repo := newRepo(t, t.TempDir(), "service")
	for group, body := range map[string]string{
		"api": `services:
  api: {repo: service, run: process, command: "true", port: 3000, ready: "true"}
`,
		"ui": `imports:
  upstream: {workspace: "api{scope}", service: api, auto_start: true}
services:
  client:
    repo: service
    run: process
    command: "true"
    env: {API: "${upstream.internal_url}"}
`,
	} {
		dir := filepath.Join(templates, group)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		text := fmt.Sprintf("group: %s\ndefaults: {ref: develop}\nrepos: {service: %s}\n%s", group, repo, body)
		if err := os.WriteFile(filepath.Join(dir, "localspace.yaml"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := state.Open(t.Context(), filepath.Join(home, "localspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	i := do.New()
	do.ProvideNamedValue[contract.Engine](i, "engine.native", &importedEngine{active: map[string]bool{}})
	c := core.New(config.Settings{Templates: []string{templates}}, home, store, i)
	t.Cleanup(func() { _ = c.Shutdown(t.Context()) })
	for _, name := range []string{"api", "api--one", "api--two", "ui--one"} {
		group := "api"
		if name == "ui--one" {
			group = "ui"
		}
		if _, err := c.New(t.Context(), contract.NewRequest{Name: name, Template: group}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Up(t.Context(), contract.UpRequest{Name: "ui--one"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"api", "api--one", "api--two"} {
		ws, err := c.Get(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		want := contract.UnitStopped
		if name == "api--one" {
			want = contract.UnitRunning
		}
		if ws.Services[0].Status != want {
			t.Errorf("%s: %s, want %s", name, ws.Services[0].Status, want)
		}
	}
	if _, err := c.Down(t.Context(), "api", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Down(t.Context(), "api--one", []string{"api"}); err == nil {
		t.Fatal("stopped scoped mandatory dependency")
	}
}
