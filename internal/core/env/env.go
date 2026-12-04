// Package env assembles a service's environment: the template's env, the workspace's overrides and --env flags,
// with every reference resolved for this consumer.
package env

import (
	"maps"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/ref"
	"github.com/sanlilab/localspace/internal/core/template"
)

// Target kinds.
const (
	KindService  = "service"
	KindResource = "resource"
)

// CAFileVar names the built-in variable that holds the path of the proxy's local CA certificate.
const (
	CAFileVar = "LOCALSPACE_CA_FILE"
	nodeCAVar = "NODE_EXTRA_CA_CERTS"
)

const (
	loopback4 = "127.0.0.1"
	loopback6 = "::1"
)

// Input is what a service's env is built from.
type Input struct {
	Template template.Template
	Service  string
	// Consumer is how Service runs, which decides the addresses it gets.
	Consumer contract.RunKind
	// HostAlias is how the consumer's containers reach the host, such as host.docker.internal.
	HostAlias string
	Workspace Workspace
	// Targets are every service and resource references may name, Service included.
	Targets map[string]Target
	// Secret resolves ${secret:path}.
	Secret func(path string) (string, error)
	// Overrides are the workspace's recorded overrides; Flags are this run's --env flags.
	Overrides map[string]string
	Flags     map[string]string
	// PublicURL is a service's public URL; PublicPort is its public port: the proxy's in domain mode, the
	// service's own in ip mode.
	PublicURL  func(service string) string
	PublicPort func(service string) int
	// CAFile is the proxy's local CA certificate as the consumer sees it: a host path for a process, the mounted
	// path for a container; "" when there is none.
	CAFile string
}

// Workspace is what ${workspace.*} reads.
type Workspace struct {
	Name string
	Slug string
}

// Target is a service or resource a reference can name.
type Target struct {
	Connection          string
	ConnectionWorkspace string
	ConnectionService   string
	ConnectionRequired  bool
	ConnectionMode      contract.ConnectionMode
	ConnectionSource    string
	Fingerprint         string

	Values map[string]string

	URL       string
	PublicURL string
	Kind      string
	// Run is how the target runs; an instance resource is a container.
	Run contract.RunKind
	// Alias is the target's name on its network.
	Alias string
	// Port is the port the target listens on in its container, or on the host for a process.
	Port     int
	HostPort int
	// Loopback is the address the target answered on: 127.0.0.1 or ::1.
	Loopback string
	// Server is set for a database-isolation resource: the shared server it lives on.
	Server *Server
	// Refs are a resource's attributes as a consumer at an address sees them.
	Refs func(contract.Address) map[string]string
}

// Server is a shared resource server.
type Server struct {
	// Alias and Port are how containers reach a server localspace runs; Alias is "" for the user's own server.
	Alias string
	Port  int
	// Host and HostPort are how the host reaches the server.
	Host     string
	HostPort int
}

// Build returns the service's env sorted by name. Secret values are marked but not masked.
func Build(in Input) ([]contract.EnvVar, error) {
	b := builder{in: in, vars: map[string]contract.EnvVar{}}

	svc := in.Template.Services[in.Service]
	for _, layer := range []map[string]string{svc.Env, in.Overrides, in.Flags} {
		for _, key := range slices.Sorted(maps.Keys(layer)) {
			if err := b.set(key, layer[key]); err != nil {
				return nil, err
			}
		}
	}

	self := in.Targets[in.Service]

	port := self.Port
	if in.Consumer == contract.RunProcess {
		port = self.HostPort
	}

	if port > 0 {
		b.vars["PORT"] = contract.EnvVar{Name: "PORT", Value: strconv.Itoa(port)}
	}

	b.vars["LOCALSPACE_WORKSPACE"] = contract.EnvVar{Name: "LOCALSPACE_WORKSPACE", Value: in.Workspace.Name}
	b.vars["LOCALSPACE_SERVICE"] = contract.EnvVar{Name: "LOCALSPACE_SERVICE", Value: in.Service}

	if in.CAFile != "" {
		b.vars[CAFileVar] = contract.EnvVar{Name: CAFileVar, Value: in.CAFile}

		// Node adds this file to its built-in CAs; the variables other runtimes read replace their bundle, so
		// those are left to the service to set from LOCALSPACE_CA_FILE.
		if _, own := b.vars[nodeCAVar]; !own {
			b.vars[nodeCAVar] = contract.EnvVar{Name: nodeCAVar, Value: in.CAFile}
		}
	}

	out := lo.Map(slices.Sorted(maps.Keys(b.vars)), func(name string, _ int) contract.EnvVar { return b.vars[name] })

	return out, nil
}

type builder struct {
	in     Input
	vars   map[string]contract.EnvVar
	secret bool
}

func (b *builder) set(key, value string) error {
	b.secret = false
	secret := false

	expanded, err := ref.Expand(value, func(r ref.Ref) (string, error) {
		if r.Kind == ref.Secret {
			secret = true
		}

		return b.resolve(r)
	})
	if err != nil {
		return contract.Errorf(contract.Invalid, "%s %s: %w", b.in.Service, key, err)
	}

	b.vars[key] = contract.EnvVar{Name: key, Value: expanded, Secret: secret || b.secret}

	return nil
}

func (b *builder) resolve(r ref.Ref) (string, error) {
	switch r.Kind {
	case ref.Secret:
		b.secret = true
		if b.in.Secret == nil {
			return "", contract.Errorf(contract.Unavailable, "no secret store to resolve %s", r.Raw)
		}

		return b.in.Secret(r.Path)
	case ref.Env:
		v, ok := os.LookupEnv(r.Name)
		if !ok {
			return "", contract.Errorf(contract.Invalid, "env %s is not set", r.Name)
		}

		return v, nil
	case ref.Workspace:
		if r.Attr == "slug" {
			return b.in.Workspace.Slug, nil
		}

		return b.in.Workspace.Name, nil
	}

	t, ok := b.in.Targets[r.Name]
	if !ok {
		return "", contract.Errorf(contract.Invalid, "%s: unknown service or resource %s", r.Raw, r.Name)
	}

	addr := Address(b.in.Consumer, b.in.HostAlias, t)

	if t.Kind == KindResource {
		v, found := t.Refs(addr)[r.Attr]
		if !found {
			return "", contract.Errorf(contract.Invalid, "%s: resource %s has no %s", r.Raw, r.Name, r.Attr)
		}

		return v, nil
	}

	if key, ok := strings.CutPrefix(r.Attr, "value."); ok {
		raw, found := t.Values[key]
		if !found {
			return "", contract.Errorf(contract.Invalid, "%s: selected profile has no value %s", r.Name, key)
		}
		if _, err := ref.Scan(raw); err != nil {
			return "", contract.Errorf(contract.Invalid, "invalid references in connection %s profile value %s", r.Name, key)
		}
		return ref.Expand(raw, func(nested ref.Ref) (string, error) {
			if nested.Kind == ref.Attr && nested.Name == "endpoint" && slices.Contains([]string{"internal_url", "internal_host", "port", "public_url", "public_port", "websocket_url"}, nested.Attr) {
				nested.Name = r.Name
				return b.resolve(nested)
			}
			if nested.Kind != ref.Secret && nested.Kind != ref.Env {
				return "", contract.Errorf(contract.Invalid, "connection values support secret, env and endpoint references only")
			}
			return b.resolve(nested)
		})
	}
	switch r.Attr {
	case "internal_url":
		if t.URL != "" {
			u, err := url.Parse(t.URL)
			if err != nil {
				return "", err
			}
			u.Host = net.JoinHostPort(addr.Host, strconv.Itoa(addr.Port))
			return u.String(), nil
		}
		return "http://" + net.JoinHostPort(addr.Host, strconv.Itoa(addr.Port)), nil
	case "internal_host":
		return addr.Host, nil
	case "port":
		return strconv.Itoa(addr.Port), nil
	case "websocket_url":
		raw := t.PublicURL
		if raw == "" && b.in.PublicURL != nil {
			raw = b.in.PublicURL(r.Name)
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return "", contract.Errorf(contract.Unavailable, "%s: no public URL", r.Raw)
		}
		if u.Scheme == "https" || u.Scheme == "wss" {
			u.Scheme = "wss"
		} else {
			u.Scheme = "ws"
		}
		return u.String(), nil
	case "public_url":
		if t.PublicURL != "" {
			return t.PublicURL, nil
		}
		if b.in.PublicURL == nil {
			return "", contract.Errorf(contract.Unavailable, "%s: no proxy gives public URLs", r.Raw)
		}

		return b.in.PublicURL(r.Name), nil
	case "public_port":
		if t.PublicURL != "" {
			u, err := url.Parse(t.PublicURL)
			if err != nil {
				return "", err
			}
			if u.Port() != "" {
				return u.Port(), nil
			}
			if u.Scheme == "https" || u.Scheme == "wss" {
				return "443", nil
			}
			return "80", nil
		}
		if b.in.PublicPort == nil {
			return "", contract.Errorf(contract.Unavailable, "%s: no proxy gives public ports", r.Raw)
		}

		return strconv.Itoa(b.in.PublicPort(r.Name)), nil
	default:
		return "", contract.Errorf(contract.Invalid, "%s: service %s has no %s", r.Raw, r.Name, r.Attr)
	}
}

// Address is how a consumer that runs as consumer reaches t; hostAlias is how the consumer's containers
// reach the host.
func Address(consumer contract.RunKind, hostAlias string, t Target) contract.Address {
	if s := t.Server; s != nil {
		switch {
		case consumer == contract.RunProcess:
			return contract.Address{Host: s.Host, Port: s.HostPort}
		case s.Alias != "":
			return contract.Address{Host: s.Alias, Port: s.Port}
		default:
			return contract.Address{Host: hostFromContainer(s.Host, hostAlias), Port: s.HostPort}
		}
	}

	if consumer == contract.RunProcess {
		host := loopback4
		if t.Loopback == loopback6 {
			host = loopback6
		}

		return contract.Address{Host: host, Port: t.HostPort}
	}

	if t.Run == contract.RunProcess {
		return contract.Address{Host: hostAlias, Port: t.HostPort}
	}

	return contract.Address{Host: t.Alias, Port: t.Port}
}

// hostFromContainer rewrites a host's loopback name to the alias containers reach the host by.
func hostFromContainer(host, hostAlias string) string {
	switch strings.ToLower(host) {
	case "localhost", loopback4, loopback6:
		return hostAlias
	default:
		return host
	}
}

// Mask hides the values of secret variables unless reveal is set.
func Mask(vars []contract.EnvVar, reveal bool) []contract.EnvVar {
	if reveal {
		return vars
	}

	out := make([]contract.EnvVar, len(vars))
	for i, v := range vars {
		if v.Secret {
			v.Value = contract.Masked
		}

		out[i] = v
	}

	return out
}

// Map turns vars into a name → value map, as engines take env.
func Map(vars []contract.EnvVar) map[string]string {
	return lo.SliceToMap(vars, func(v contract.EnvVar) (string, string) { return v.Name, v.Value })
}
