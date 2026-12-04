package env_test

import (
	"strings"
	"testing"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/env"
	"github.com/sanlilab/localspace/internal/core/template"
)

// One reference is a different address for each consumer: a container reaches another container by its alias on
// the workspace's network, a host process reaches it on the published port, and a dev server that only answered on
// ::1 must be dialled there, or the proxy answers 502.
func TestInternalURLDependsOnTheConsumer(t *testing.T) {
	t.Parallel()

	tmpl := template.Template{Services: map[string]template.Service{
		"booking": {Port: 8080, Env: map[string]string{"PAYMENT_URL": "${payment.internal_url}"}},
		"payment": {Port: 8080},
	}}

	cases := []struct {
		name     string
		consumer contract.RunKind
		loopback string
		want     string
	}{
		{"container consumer", contract.RunContainer, "127.0.0.1", "http://payment:8080"},
		{"process consumer", contract.RunProcess, "127.0.0.1", "http://127.0.0.1:20002"},
		{"process consumer, payment on ::1", contract.RunProcess, "::1", "http://[::1]:20002"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			vars, err := env.Build(env.Input{
				Template: tmpl, Service: "booking", Consumer: tc.consumer, HostAlias: "host.docker.internal",
				Targets: map[string]env.Target{
					"booking": {Kind: env.KindService, Run: tc.consumer, Alias: "booking", Port: 8080, HostPort: 20001},
					"payment": {
						Kind: env.KindService, Run: contract.RunContainer, Alias: "payment", Port: 8080,
						HostPort: 20002, Loopback: tc.loopback,
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			for _, v := range vars {
				if v.Name == "PAYMENT_URL" && v.Value != tc.want {
					t.Errorf("got %s, want %s", v.Value, tc.want)
				}
			}
		})
	}
}

// The CA is added to Node's own list and offered to other runtimes as a path; setting SSL_CERT_FILE or
// REQUESTS_CA_BUNDLE would replace the system bundle and break every other HTTPS call, and a service's own
// NODE_EXTRA_CA_CERTS (a corporate CA) must not be overwritten.
func TestCABuiltinsAreAdditive(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, own, wantNode string
	}{
		{"default", "", "/ca.crt"},
		{"service's own wins", "/corp.pem", "/corp.pem"},
	} {
		tmpl := template.Template{Services: map[string]template.Service{"web": {}}}
		if tc.own != "" {
			tmpl.Services["web"] = template.Service{Env: map[string]string{"NODE_EXTRA_CA_CERTS": tc.own}}
		}

		vars, err := env.Build(env.Input{
			Template: tmpl, Service: "web", Consumer: contract.RunProcess, CAFile: "/ca.crt",
			Targets: map[string]env.Target{"web": {Kind: env.KindService}},
		})
		if err != nil {
			t.Fatal(err)
		}

		got := map[string]string{}
		for _, v := range vars {
			got[v.Name] = v.Value
		}

		if got["NODE_EXTRA_CA_CERTS"] != tc.wantNode || got["LOCALSPACE_CA_FILE"] != "/ca.crt" {
			t.Errorf("%s: NODE_EXTRA_CA_CERTS=%q LOCALSPACE_CA_FILE=%q", tc.name, got["NODE_EXTRA_CA_CERTS"],
				got["LOCALSPACE_CA_FILE"])
		}

		if _, replaced := got["SSL_CERT_FILE"]; replaced {
			t.Errorf("%s: SSL_CERT_FILE is set; it replaces the system bundle", tc.name)
		}
	}
}

func TestImportedEndpointsPreserveTLSAndReachHostFromContainer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		target env.Target
		want   string
	}{
		{"remote TLS", env.Target{Kind: env.KindService, URL: "https://api.example.test/base", Server: &env.Server{Host: "api.example.test", HostPort: 443}}, "https://api.example.test:443/base"},
		{"loopback fallback", env.Target{Kind: env.KindService, URL: "https://127.0.0.1:8443/base", Server: &env.Server{Host: "127.0.0.1", HostPort: 8443}}, "https://host.docker.internal:8443/base"},
		{"another workspace", env.Target{Kind: env.KindService, Run: contract.RunProcess, HostPort: 24567}, "http://host.docker.internal:24567"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values, err := env.Build(env.Input{Service: "web", Consumer: contract.RunContainer, HostAlias: "host.docker.internal", Template: template.Template{Services: map[string]template.Service{"web": {Env: map[string]string{"API": "${api.internal_url}"}}}}, Targets: map[string]env.Target{"api": tc.target}})
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range values {
				if v.Name == "API" {
					if v.Value != tc.want {
						t.Fatalf("got %s, want %s", v.Value, tc.want)
					}
					return
				}
			}
			t.Fatal("API endpoint missing")
		})
	}
}

func TestPublicWebSocketReference(t *testing.T) {
	for _, scheme := range []struct{ http, ws string }{{"https", "wss"}, {"http", "ws"}} {
		values, err := env.Build(env.Input{Service: "web", Template: template.Template{Services: map[string]template.Service{"web": {Env: map[string]string{"SOCKET": "${socket.websocket_url}"}}}}, Targets: map[string]env.Target{"socket": {Kind: env.KindService, PublicURL: scheme.http + "://socket.api--one.dev.example.com"}}})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, v := range values {
			if v.Name == "SOCKET" {
				found = true
				if v.Value != scheme.ws+"://socket.api--one.dev.example.com" {
					t.Fatal(v.Value)
				}
			}
		}
		if !found {
			t.Fatal("missing SOCKET")
		}
	}
}

func TestConnectionProfileValuesPropagateSecretMasking(t *testing.T) {
	calls := 0
	input := env.Input{Service: "web", Template: template.Template{Services: map[string]template.Service{"web": {Env: map[string]string{"TOKEN": "Bearer ${api.value.token}", "COLLECTION": "${api.value.collection}"}}}}, Targets: map[string]env.Target{"api": {Kind: env.KindService, Values: map[string]string{"token": "${secret:profiles/remote/token}", "collection": "remote-collection"}}}, Secret: func(path string) (string, error) {
		calls++
		if path != "profiles/remote/token" {
			t.Fatal(path)
		}
		return "private-test-token", nil
	}}
	vars, err := env.Build(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vars {
		if v.Name == "TOKEN" && (v.Value != "Bearer private-test-token" || !v.Secret) {
			t.Fatalf("token was not marked secret")
		}
		if v.Name == "COLLECTION" && (v.Value != "remote-collection" || v.Secret) {
			t.Fatal(v)
		}
	}
	for _, v := range env.Mask(vars, false) {
		if strings.Contains(v.Value, "private-test-token") {
			t.Fatal("indirect secret leaked")
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestProfileEndpointReferenceUsesSameSelectedTarget(t *testing.T) {
	input := env.Input{Service: "web", Consumer: contract.RunContainer, HostAlias: "host.docker.internal", Template: template.Template{Services: map[string]template.Service{"web": {Env: map[string]string{"APP": "${api.value.app_url}"}}}}, Targets: map[string]env.Target{"api": {Kind: env.KindService, Run: contract.RunProcess, HostPort: 23456, Values: map[string]string{"app_url": "${endpoint.internal_url}"}}}}
	values, err := env.Build(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range values {
		if v.Name == "APP" && v.Value != "http://host.docker.internal:23456" {
			t.Fatal(v.Value)
		}
	}
}
