package core

import (
	"slices"
	"testing"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/state/db"
	"github.com/sanlilab/localspace/internal/core/template"
)

// A container resolves a public host only when it is pointed at the host: the workspace's own exposed services and
// the shared instances' it uses, under localhost too (otherwise the container's own loopback), but nothing in ip
// mode, where there are no names; a missing entry shows as a connection error to the service's own callback.
func TestContainerHostsCoverOwnAndSharedExposedServices(t *testing.T) {
	t.Parallel()

	l := &loaded{
		row: db.Workspace{Slug: "shop-a"},
		t: template.Template{Services: map[string]template.Service{
			"booking":  {Expose: true},
			"customer": {Expose: true},
			"payment":  {},
		}},
		units:  map[string]db.Unit{"booking": {}, "payment": {}},
		shared: map[string]sharedPart{"customer": {instance: db.SharedInstance{Ref: "develop"}}},
	}

	for _, tc := range []struct {
		name string
		set  config.ProxySettings
		want []string
	}{
		{
			"domain",
			config.ProxySettings{Address: config.AddressDomain, Domain: "lo", Host: config.HostServiceFirst},
			[]string{"booking.shop-a.lo", "customer-develop.shared.lo"},
		},
		{
			"localhost domain",
			config.ProxySettings{
				Address: config.AddressDomain, Domain: config.DomainLocalhost, Host: config.HostServiceFirst,
			},
			[]string{"booking.shop-a.localhost", "customer-develop.shared.localhost"},
		},
		{"ip mode", config.ProxySettings{Address: config.AddressIP, Domain: "lo"}, nil},
	} {
		if got := containerHosts(tc.set, l); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestContainerCanReachImportedPublicHost(t *testing.T) {
	set := config.ProxySettings{Address: config.AddressDomain, Domain: "dev.example.com", Host: config.HostServiceFirst}
	c := New(config.Settings{Proxy: set}, t.TempDir(), nil, nil)
	l := &loaded{row: db.Workspace{Name: "worker", Slug: "worker"}, t: template.Template{Services: map[string]template.Service{}}}
	u := contract.Unit{Env: map[string]string{"SOCKET": "wss://socket.api--one.dev.example.com", "EXTERNAL": "https://outside.example.org"}}
	c.reachPublic(&u, l)
	if !slices.Equal(u.HostNames, []string{"socket.api--one.dev.example.com"}) {
		t.Fatal(u.HostNames)
	}
}
