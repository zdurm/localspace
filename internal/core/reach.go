package core

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/samber/lo"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/state"
)

// containerCAPath is where a container finds the proxy's local CA certificate.
const containerCAPath = "/etc/localspace/ca.crt"

const (
	caWait     = 15 * time.Second
	caInterval = 500 * time.Millisecond
)

// caFile is where the proxy's local CA certificate is exported on the host.
func (c *Core) caFile() string { return filepath.Join(c.home, "ca", "root.crt") }

// caFor is the path of the proxy's CA certificate as a consumer that runs as kind sees it, or "" when the proxy has
// no CA to trust: it has not made one yet, or ip mode uses no proxy.
func (c *Core) caFor(kind contract.RunKind) string {
	if c.proxySettings().Address != config.AddressDomain {
		return ""
	}

	if _, err := os.Stat(c.caFile()); err != nil {
		return ""
	}

	if kind == contract.RunContainer {
		return containerCAPath
	}

	return c.caFile()
}

// containerHosts are the public hosts a container of l may call: those of l's exposed services, its own and the
// shared instances' it uses. A container cannot resolve them through the system resolver, which the host uses, and
// localhost inside a container is the container, so each is pointed at the host, where the proxy answers (decision
// 0016); under the localhost domain too, whose names would otherwise reach the container itself. Ip mode has no
// names.
func containerHosts(set config.ProxySettings, l *loaded) []string {
	if set.Address != config.AddressDomain {
		return nil
	}

	hosts := map[string]bool{}

	for name, s := range l.t.Services {
		if _, own := l.units[name]; !s.Expose || (l.instance != nil && !own) {
			continue
		}

		hosts[hostOf(set, l, name)] = true
	}

	return slices.Sorted(maps.Keys(hosts))
}

// reachPublic makes u, a container of l, able to call public URLs: the names of the public hosts and the CA that
// signs them.
func (c *Core) reachPublic(u *contract.Unit, l *loaded) {
	set := c.proxySettings()
	u.HostNames = containerHosts(set, l)
	if set.Address == config.AddressDomain {
		for _, value := range u.Env {
			parsed, err := url.Parse(value)
			if err != nil {
				continue
			}
			host := parsed.Hostname()
			if host == set.Domain || strings.HasSuffix(host, "."+set.Domain) {
				if !slices.Contains(u.HostNames, host) {
					u.HostNames = append(u.HostNames, host)
				}
			}
		}
		slices.Sort(u.HostNames)
	}

	if c.caFor(contract.RunContainer) != "" {
		u.Mounts = append(
			u.Mounts,
			contract.Mount{Source: c.caFile(), Target: containerCAPath, Bind: true, ReadOnly: true},
		)
	}
}

// ensureCA exports the proxy's local CA before l's services start, so their first run already trusts it. Caddy makes
// the CA when it first serves HTTPS, so the proxy starts here with l's routes, which are announced before their
// services run and answer 502 until then. It does nothing when the CA is exported, l has no HTTPS or there is
// no proxy; a failure leaves the services without the CA, and the proxy's own error is reported by the routes
// applied after the start.
func (c *Core) ensureCA(ctx context.Context, l *loaded) {
	set := c.proxySettings()
	if set.Address != config.AddressDomain || !l.t.TLS(set.HTTPS) || c.caFor(contract.RunProcess) != "" {
		return
	}

	p, err := c.proxy()
	if err != nil {
		return
	}

	planned := routesOf(set, l, p, map[string]bool{}, true)
	if len(planned) == 0 {
		return
	}

	if c.startProxyWith(ctx, p, planned) != nil {
		return
	}

	deadline := time.Now().Add(caWait)

	for {
		_, err = p.TrustCA(ctx)
		if err == nil || time.Now().After(deadline) {
			return
		}

		if e, ok := errors.AsType[*contract.Error](err); !ok || e.Code != contract.Conflict {
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(caInterval):
		}
	}
}

// startProxyWith applies the routes of everything running now plus the planned ones.
func (c *Core) startProxyWith(ctx context.Context, p contract.Proxy, planned []contract.Route) error {
	unlock, err := state.Lock(ctx, c.home, proxyOwner)
	if err != nil {
		return err
	}
	defer unlock()

	routes, err := c.routes(ctx, p)
	if err != nil {
		return err
	}

	have := lo.SliceToMap(routes, func(r contract.Route) (string, bool) { return r.Host, true })
	routes = append(routes, lo.Filter(planned, func(r contract.Route, _ int) bool { return !have[r.Host] })...)

	ports, err := c.reserveProxyPorts(ctx, p, false)
	if err != nil {
		return err
	}

	return p.Apply(ctx, routes, ports)
}
