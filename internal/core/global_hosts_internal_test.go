package core

import (
	"slices"
	"testing"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/state/db"
	"github.com/sanlilab/localspace/internal/core/template"
)

func TestRootSwitchReleasesRecordedRootButKeepsUniqueHost(t *testing.T) {
	set := config.ProxySettings{Domain: "dev.example.com", Host: config.HostServiceFirst, Root: &contract.ProxyRoot{Workspace: "ui--two", Service: "web"}}
	makeLoaded := func(name string) *loaded {
		return &loaded{row: db.Workspace{Name: name, Slug: name}, t: template.Template{Services: map[string]template.Service{"web": {Expose: true}}}}
	}
	old := makeLoaded("ui--one")
	unit := db.Unit{Status: contract.UnitRunning, PublicUrl: "https://dev.example.com"}
	got := routeHosts(set, old, "web", unit)
	if len(got) != 1 || got[0].host != "web.ui--one.dev.example.com" {
		t.Fatalf("old workspace kept root: %+v", got)
	}
	current := makeLoaded("ui--two")
	got = routeHosts(set, current, "web", db.Unit{})
	var hosts []string
	for _, h := range got {
		hosts = append(hosts, h.host)
	}
	if !slices.Contains(hosts, "dev.example.com") || !slices.Contains(hosts, "web.ui--two.dev.example.com") {
		t.Fatalf("missing routes: %v", hosts)
	}
}
func TestWorkspaceScope(t *testing.T) {
	for _, name := range []string{"api", "api--feature-x"} {
		scope, err := workspaceScope("api", name)
		if err != nil {
			t.Fatal(err)
		}
		l := &loaded{row: db.Workspace{Name: name, Slug: name}, t: template.Template{Group: "api"}}
		if got := importWorkspace(l, "db{scope}"); got != "db"+scope {
			t.Fatal(got)
		}
	}
	if _, err := workspaceScope("api", "wrong"); err == nil {
		t.Fatal("accepted ambiguous group name")
	}
}

func TestConnectionOrderOnlyOrdersExplicitlySelectedLocalSiblings(t *testing.T) {
	settings := config.Settings{Connections: config.Connections{Services: map[string]contract.ConnectionSpec{"socket": {Mode: contract.ConnectionAuto, Local: contract.ConnectionLocalTarget{Workspace: "bundle{scope}", Service: "z-server"}, Remote: contract.ConnectionRemoteTarget{URL: "wss://remote.example.test"}}}}}
	c := New(settings, t.TempDir(), nil, nil)
	l := &loaded{row: db.Workspace{Name: "bundle--one", Slug: "bundle--one"}, t: template.Template{Group: "bundle", Imports: map[string]template.Import{"socket": {Connection: "socket"}}, Services: map[string]template.Service{"a-client": {Env: map[string]string{"SOCKET": "${socket.websocket_url}"}}, "z-server": {}}}}
	if got := c.connectionOrder(l, []string{"a-client", "z-server"}); !slices.Equal(got, []string{"z-server", "a-client"}) {
		t.Fatal(got)
	}
	if got := c.connectionOrder(l, []string{"a-client"}); !slices.Equal(got, []string{"a-client"}) {
		t.Fatal("implicitly started sibling", got)
	}
	spec := c.settings.Connections.Services["socket"]
	spec.Mode = contract.ConnectionRemote
	c.settings.Connections.Services["socket"] = spec
	if got := c.connectionOrder(l, []string{"a-client", "z-server"}); !slices.Equal(got, []string{"a-client", "z-server"}) {
		t.Fatal(got)
	}
}
