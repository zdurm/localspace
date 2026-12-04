package core_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samber/do/v2"
	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core"
	"github.com/sanlilab/localspace/internal/core/state"
	"go.yaml.in/yaml/v3"
)

func TestConnectionModesProfilesAndPersistentRestartState(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	home, templates := t.TempDir(), t.TempDir()
	repo := newRepo(t, t.TempDir(), "service")
	for group, body := range map[string]string{
		"backend": `services:
  api: {repo: service, run: process, command: "true", port: 3000, ready: "true"}
`, "ui": `imports:
  api: {connection: api}
services:
  web:
    repo: service
    run: process
    command: "true"
    env:
      API_URL: "${api.internal_url}"
      PROFILE: "${api.value.marker}"
`} {
		dir := filepath.Join(templates, group)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		raw := "group: " + group + "\ndefaults: {ref: develop}\nrepos: {service: " + repo + "}\n" + body
		if err := os.WriteFile(filepath.Join(dir, "localspace.yaml"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	settings := config.Settings{Templates: []string{templates}, Connections: config.Connections{Services: map[string]contract.ConnectionSpec{
		"api": {Mode: contract.ConnectionAuto, Local: contract.ConnectionLocalTarget{Workspace: "backend{scope}", Service: "api", Start: true, Values: map[string]string{"marker": "LOCAL"}}, Remote: contract.ConnectionRemoteTarget{URL: "https://remote.example.test/base", Values: map[string]string{"marker": "REMOTE"}}},
	}}}
	raw, err := yaml.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, "localspace")
	if err := os.MkdirAll(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.yaml"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(t.Context(), filepath.Join(home, "localspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	i := do.New()
	do.ProvideNamedValue[contract.Engine](i, "engine.native", &importedEngine{active: map[string]bool{}})
	c := core.New(settings, home, store, i)
	t.Cleanup(func() { _ = c.Shutdown(t.Context()) })
	for _, name := range []string{"backend", "backend--one", "backend--two", "ui--one"} {
		group := "backend"
		if name == "ui--one" {
			group = "ui"
		}
		if _, err := c.New(t.Context(), contract.NewRequest{Name: name, Template: group}); err != nil {
			t.Fatal(err)
		}
	}
	up := func(name string) {
		t.Helper()
		if _, err := c.Up(t.Context(), contract.UpRequest{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	restart := func() {
		t.Helper()
		if _, err := c.Restart(t.Context(), contract.UpRequest{Name: "ui--one"}); err != nil {
			t.Fatal(err)
		}
	}
	stateOf := func() contract.ConnectionState {
		t.Helper()
		states, err := c.Connections(t.Context(), "ui--one")
		if err != nil {
			t.Fatal(err)
		}
		return states[0]
	}
	check := func(source, marker string, needsRestart bool) {
		t.Helper()
		s := stateOf()
		if s.Source != source || len(s.Consumers) != 1 || s.Consumers[0].Restart != needsRestart {
			t.Fatalf("state: %+v", s)
		}
		values, err := c.Env(t.Context(), "ui--one", "web", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range values {
			if v.Name == "PROFILE" && v.Value != marker {
				t.Fatalf("profile value %s, want %s", v.Value, marker)
			}
		}
	}
	if _, e := c.New(t.Context(), contract.NewRequest{Name: "ui--bad", Template: "ui", Env: map[string]map[string]string{"web": {"API_URL": "https://wrong.example.test"}}}); e == nil {
		t.Fatal("accepted an override of a connection-managed endpoint")
	}
	up("ui--one")
	check("remote", "REMOTE", false)
	ws, err := c.Get(t.Context(), "backend--one")
	if err != nil {
		t.Fatal(err)
	}
	if ws.Services[0].Status == contract.UnitRunning {
		t.Fatal("auto started local target despite configured remote")
	}
	up("backend--one")
	check("local", "LOCAL", true)
	restart()
	check("local", "LOCAL", false)
	set := func(mode contract.ConnectionMode, workspace string) contract.ConnectionChangeResult {
		t.Helper()
		r, err := c.SetConnectionMode(t.Context(), contract.ConnectionModeChange{Name: "api", Mode: mode, Workspace: workspace})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	set(contract.ConnectionLocal, "ui--one")
	restart()
	check("local", "LOCAL", false)
	result := set(contract.ConnectionRemote, "ui--one")
	if len(result.Restart) != 1 {
		t.Fatal("missing restart consumer")
	}
	check("remote", "REMOTE", true)
	if _, err := c.Down(t.Context(), "backend--one", []string{"api"}); err == nil {
		t.Fatal("released applied local dependency before consumer restarted")
	}
	restart()
	check("remote", "REMOTE", false)
	if _, err := c.Down(t.Context(), "backend--one", nil); err != nil {
		t.Fatal(err)
	}
	set(contract.ConnectionLocal, "")
	check("remote", "REMOTE", false)
	set("", "ui--one")
	s := stateOf()
	if !s.Inherited || s.Mode != contract.ConnectionLocal || s.Source != "local" || !s.StartOnDemand {
		t.Fatal(s)
	}
	restart()
	check("local", "LOCAL", false)
	for _, name := range []string{"backend", "backend--two"} {
		w, err := c.Get(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		if w.Services[0].Status == contract.UnitRunning {
			t.Fatalf("started wrong scope %s", name)
		}
	}
	saved, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Connections.Services["api"].Mode != contract.ConnectionLocal {
		t.Fatal("global mode not persisted")
	}
	if strings.Contains(stateOf().URL, "REMOTE") {
		t.Fatal("profile value leaked into state")
	}
	// A profile edit must not release the target still used by the running consumer.
	saved.Connections.Services["api"] = contract.ConnectionSpec{Mode: contract.ConnectionLocal, Local: contract.ConnectionLocalTarget{Workspace: "backend--two", Service: "api", Start: true, Values: map[string]string{"marker": "LOCAL"}}, Remote: saved.Connections.Services["api"].Remote}
	updated, e := yaml.Marshal(saved)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(cfg, "config.yaml"), updated, 0600); e != nil {
		t.Fatal(e)
	}
	set(contract.ConnectionLocal, "ui--one")
	if _, e = c.Down(t.Context(), "backend--one", []string{"api"}); e == nil {
		t.Fatal("profile edit released the previous applied target")
	}
	restart()
	if _, e = c.Down(t.Context(), "backend--one", nil); e != nil {
		t.Fatal(e)
	}

	// An incomplete remote credential profile must not take down a healthy local consumer.
	saved, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	broken := saved.Connections.Services["api"]
	broken.Remote.Values["marker"] = "${secret:missing/profile/token}"
	saved.Connections.Services["api"] = broken
	updated, err = yaml.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(cfg, "config.yaml"), updated, 0600); err != nil {
		t.Fatal(err)
	}
	set(contract.ConnectionRemote, "ui--one")
	if _, err = c.Restart(t.Context(), contract.UpRequest{Name: "ui--one"}); err == nil {
		t.Fatal("accepted incomplete profile")
	}
	stillRunning, err := c.Get(t.Context(), "ui--one")
	if err != nil || stillRunning.Services[0].Status != contract.UnitRunning {
		t.Fatal("profile preflight stopped healthy consumer", err)
	}

}
