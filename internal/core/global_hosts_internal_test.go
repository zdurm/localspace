package core

import (
	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/state/db"
	"github.com/sanlilab/localspace/internal/core/template"
	"slices"
	"testing"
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
