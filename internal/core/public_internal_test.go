package core

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/state/db"
	"github.com/sanlilab/localspace/internal/core/template"
)

// Host names are what browsers and the proxy's routes must agree on: the pattern and the domain decide the order and
// the suffix, and a shared instance takes the same shape with "shared" as its workspace.
func TestHostNamesFollowPatternAndDomain(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, pattern, domain, got, want string
	}{
		{
			name: "service first", pattern: config.HostServiceFirst, domain: "lo",
			got:  hostName(config.ProxySettings{Host: config.HostServiceFirst, Domain: "lo"}, "booking", "shop-a"),
			want: "booking.shop-a.lo",
		},
		{
			name: "workspace first", pattern: config.HostWorkspaceFirst, domain: "test",
			got:  hostName(config.ProxySettings{Host: config.HostWorkspaceFirst, Domain: "test"}, "booking", "shop-a"),
			want: "shop-a.booking.test",
		},
		{
			name: "shared service first",
			got:  sharedHost(config.ProxySettings{Host: config.HostServiceFirst, Domain: "lo"}, "customer", "Feature/X"),
			want: "customer-feature-x.shared.lo",
		},
		{
			name: "shared workspace first",
			got:  sharedHost(config.ProxySettings{Host: config.HostWorkspaceFirst, Domain: "localhost"}, "customer", "develop"),
			want: "shared.customer-develop.localhost",
		},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

// The resolver file is how this machine finds localspace's DNS server; one that points at another port, or at
// another server, must not count as set up, or the dashboard would report working DNS while lookups fail.
func TestResolverFileMustPointAtTheDNSServer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, goos, content string
		port                int
		want                bool
	}{
		{"macOS exact", "darwin", "nameserver 127.0.0.1\nport 7053\n", 7053, true},
		{"macOS comments and spacing", "darwin", "# localspace\nnameserver   127.0.0.1\n\tport 7053\n", 7053, true},
		{"macOS other port", "darwin", "nameserver 127.0.0.1\nport 7054\n", 7053, false},
		{"macOS other server", "darwin", "nameserver 10.0.0.1\nport 7053\n", 7053, false},
		{"macOS no port is 53", "darwin", "nameserver 127.0.0.1\n", 7053, false},
		{"linux exact", "linux", "[Resolve]\nDNS=127.0.0.1:7053\nDomains=~lo\n", 7053, true},
		{"linux other port", "linux", "[Resolve]\nDNS=127.0.0.1:7000\nDomains=~lo\n", 7053, false},
	} {
		if got := resolverMatches(tc.goos, "lo", tc.port, tc.content); got != tc.want {
			t.Errorf("%s: got %t, want %t", tc.name, got, tc.want)
		}
	}
}

// A running service was started with the public URL in its env, so changing the domain must not move it under its
// feet: it keeps its recorded URL and learns the new one as nextUrl, and the proxy answers on both hosts until it
// restarts, or the callbacks configured with the old URL break.
func TestRunningServiceKeepsRecordedURLAndRoutesBothHosts(t *testing.T) {
	t.Parallel()

	set := config.ProxySettings{Host: config.HostServiceFirst, Domain: "test"}
	l := &loaded{
		row: db.Workspace{Slug: "shop-a"},
		t:   template.Template{Services: map[string]template.Service{"booking": {Expose: true}}},
		units: map[string]db.Unit{"booking": {
			Name: "booking", Status: contract.UnitRunning, HostPort: sql.NullInt64{Int64: 20000, Valid: true},
			PublicUrl: "http://booking.shop-a.lo:7080",
		}},
	}

	got := served(l.units["booking"], "http://booking.shop-a.test:7080")
	if got.Public != "http://booking.shop-a.lo:7080" || got.Next != "http://booking.shop-a.test:7080" {
		t.Errorf("running: got %+v", got)
	}

	var hosts []string
	for _, r := range routesOf(set, l, nil, map[string]bool{}, false) {
		hosts = append(hosts, r.Host)
	}

	if !slices.Equal(hosts, []string{"booking.shop-a.test", "booking.shop-a.lo"}) {
		t.Errorf("routes of a running service: got %v", hosts)
	}

	stopped := l.units["booking"]
	stopped.Status = contract.UnitStopped
	l.units["booking"] = stopped

	if got = served(
		stopped,
		"http://booking.shop-a.test:7080",
	); got.Public != "http://booking.shop-a.test:7080" ||
		got.Next != "" {
		t.Errorf("stopped: got %+v", got)
	}
}

func TestExplicitHostnameOverridesGeneratedName(t *testing.T) {
	t.Parallel()
	l := &loaded{t: template.Template{Services: map[string]template.Service{"frontend": {Hostname: "login.example.test"}}}}
	if got := hostOf(config.ProxySettings{}.WithDefaults(), l, "frontend"); got != "login.example.test" {
		t.Fatal(got)
	}
}
