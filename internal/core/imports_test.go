package core_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/samber/do/v2"
	"github.com/sanlilab/localspace/internal/contract"
)

type importedEngine struct {
	processEngine
	mu     sync.Mutex
	active map[string]bool
}

func (e *importedEngine) Start(_ context.Context, u contract.Unit) (contract.Handle, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.active[u.Owner+"/"+u.Name] = true
	return contract.Handle{}, nil
}
func (e *importedEngine) Stop(_ context.Context, u contract.Unit, _ contract.Handle) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.active, u.Owner+"/"+u.Name)
	return nil
}
func (e *importedEngine) Status(_ context.Context, u contract.Unit, _ contract.Handle) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active[u.Owner+"/"+u.Name] {
		return contract.UnitRunning, nil
	}
	return contract.UnitStopped, nil
}

func TestWorkspaceImportsStartAndProtectDependencyClosure(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, t.TempDir(), "service")
	i := do.New()
	do.ProvideNamedValue[contract.Engine](i, "engine.native", &importedEngine{active: map[string]bool{}})
	c := newCore(t, i, "group", fmt.Sprintf(`
defaults: {ref: develop}
repos: {service: %s}
imports:
  upstream: {workspace: backend, service: api, auto_start: true}
services:
  db: {repo: service, run: process, command: "true", port: 5432, ready: "true"}
  api:
    repo: service
    run: process
    command: "true"
    ready: "true"
    port: 3000
    env: {DATABASE_HOST: "${db.internal_host}"}
  client:
    repo: service
    run: process
    command: "true"
    env: {API: "${upstream.internal_url}"}
`, repo))
	for _, name := range []string{"backend", "consumer"} {
		if _, err := c.New(t.Context(), contract.NewRequest{Name: name, Template: "group"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Up(t.Context(), contract.UpRequest{Name: "consumer", Services: []string{"client"}}); err != nil {
		t.Fatal(err)
	}
	check := func(name string, want map[string]string) {
		t.Helper()
		ws, err := c.Get(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range ws.Services {
			if status, ok := want[s.Name]; ok && status != s.Status {
				t.Errorf("%s/%s=%s, want %s", name, s.Name, s.Status, status)
			}
		}
	}
	check("backend", map[string]string{"api": contract.UnitRunning, "db": contract.UnitRunning, "client": contract.UnitStopped})
	if _, err := c.Down(t.Context(), "backend", nil); err != nil {
		t.Fatal(err)
	}
	check("backend", map[string]string{"api": contract.UnitRunning, "db": contract.UnitRunning})
	if _, err := c.Down(t.Context(), "backend", []string{"db"}); err == nil {
		t.Fatal("stopped required database")
	}
	if _, err := c.Remove(t.Context(), "backend", true); err == nil {
		t.Fatal("removed required workspace")
	}
	if _, err := c.Down(t.Context(), "consumer", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Down(t.Context(), "backend", nil); err != nil {
		t.Fatal(err)
	}
	check("backend", map[string]string{"api": contract.UnitStopped, "db": contract.UnitStopped})
	if _, err := c.Restart(t.Context(), contract.UpRequest{Name: "consumer", Services: []string{"client"}}); err != nil {
		t.Fatal(err)
	}
	check("backend", map[string]string{"api": contract.UnitRunning, "db": contract.UnitRunning, "client": contract.UnitStopped})

}
