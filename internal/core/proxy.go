package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/port"
	"github.com/sanlilab/localspace/internal/core/state"
	"github.com/sanlilab/localspace/internal/core/state/db"
)

// proxySettings are the proxy part of the machine settings as they are now: SetProxy replaces them while the ui
// module's core runs, and a core that watches config.yaml reads them again when the file changes.
func (c *Core) proxySettings() config.ProxySettings {
	c.reloadProxySettings()

	c.proxyMu.RLock()
	defer c.proxyMu.RUnlock()

	return c.settings.Proxy.WithDefaults()
}

// fileStamp tells one version of a file from another.
type fileStamp struct {
	modNanos, size int64
}

func stampOf(path string) fileStamp {
	info, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}

	return fileStamp{modNanos: info.ModTime().UnixNano(), size: info.Size()}
}

// watchConfig makes the core read the proxy and DNS settings from file again whenever it changes: a long-running core (lo ui
// serve, lo mcp) then shows settings edited by hand or by another lo without a restart.
func (c *Core) watchConfig(file string) {
	c.proxyMu.Lock()
	defer c.proxyMu.Unlock()

	c.configFile, c.configStamp = file, stampOf(file)
}

// reloadProxySettings reads the proxy and DNS settings again when the watched config.yaml changed. A file that does not load,
// such as one saved halfway through an edit, keeps the settings in force.
func (c *Core) reloadProxySettings() {
	c.proxyMu.RLock()
	file, last := c.configFile, c.configStamp
	c.proxyMu.RUnlock()

	if file == "" {
		return
	}

	now := stampOf(file)
	if now == last {
		return
	}

	s, err := config.LoadFile(file)

	c.proxyMu.Lock()
	defer c.proxyMu.Unlock()

	c.configStamp = now
	if err == nil {
		c.settings.Proxy, c.settings.DNS = s.Proxy, s.DNS
	}
}

func (c *Core) setProxySettings(p config.ProxySettings) {
	c.proxyMu.Lock()
	defer c.proxyMu.Unlock()

	c.settings.Proxy = p
}

// dnsSettings are the DNS part of the machine settings as they are now, read again like the proxy's.
func (c *Core) dnsSettings() config.DNSSettings {
	c.reloadProxySettings()

	c.proxyMu.RLock()
	defer c.proxyMu.RUnlock()

	return config.DNSSettings{Domains: slices.Clone(c.settings.DNS.Domains)}
}

func (c *Core) setDNSSettings(d config.DNSSettings) {
	c.proxyMu.Lock()
	defer c.proxyMu.Unlock()

	c.settings.DNS = d
}

// proxy returns the proxy the machine settings name.
func (c *Core) proxy() (contract.Proxy, error) {
	return provided[contract.Proxy](c, "proxy.", c.proxySettings().Provider, "proxy")
}

// RestartProxy implements [contract.Core]. The DNS server starts again when it ran before, even with nothing to
// route, as the settings page may have started it.
func (c *Core) RestartProxy(ctx context.Context) (contract.ProxyRestart, error) {
	p, err := c.proxy()
	if err != nil {
		return contract.ProxyRestart{}, err
	}

	remover, ok := p.(contract.ProxyRemover)
	if !ok {
		return contract.ProxyRestart{}, contract.Errorf(contract.Invalid,
			"the %s proxy cannot be restarted from lo; restart it the way its plugin says",
			c.proxySettings().Provider)
	}

	dnsRan, err := c.removeDNSContainer(ctx)
	if err != nil {
		return contract.ProxyRestart{}, contract.Errorf(contract.Unavailable, "dns: %w", err)
	}

	if err = c.removeProxy(ctx, remover); err != nil {
		return contract.ProxyRestart{}, err
	}

	moved, err := c.forgetFallbackPorts(ctx)
	if err != nil {
		return contract.ProxyRestart{}, err
	}

	if err = c.apply(ctx, applyOpts{startDNS: dnsRan, movePorts: moved}); err != nil {
		return contract.ProxyRestart{}, err
	}

	status, err := p.Status(ctx)
	if err != nil {
		return contract.ProxyRestart{}, contract.Errorf(contract.Unavailable, "proxy: %w", err)
	}

	r := contract.ProxyRestart{
		Proxy: status.State == contract.UnitRunning, Ports: status.Ports, Notes: c.portNotes(ctx, status.Ports),
	}
	if rec := c.readDNS(); rec != nil {
		r.DNS, _ = c.dnsRunning(ctx, rec)
	}

	return r, nil
}

// forgetFallbackPorts drops a recorded proxy port that is not the configured one when the configured one is free
// now, so the next start of the proxy takes the configured port; it reports whether it dropped one.
func (c *Core) forgetFallbackPorts(ctx context.Context) (bool, error) {
	set := c.proxySettings()
	forgot := false

	for name, want := range map[string]int{httpName: set.HTTPPort, httpsName: set.HTTPSPort} {
		got, err := c.store.Q().GetPort(ctx, db.GetPortParams{Owner: proxyOwner, Name: name})
		if err != nil || int(got) == want || !port.Free(ctx, want) {
			continue
		}

		if err = c.store.Q().DeletePort(ctx, db.DeletePortParams{Owner: proxyOwner, Name: name}); err != nil {
			return forgot, fmt.Errorf("forget the proxy's %s port: %w", name, err)
		}

		forgot = true
	}

	return forgot, nil
}

// portNotes say why the proxy listens on other ports than the settings name: another program holds the configured
// port, or the port is free now and `lo proxy restart` takes it. In ip mode there is no proxy.
func (c *Core) portNotes(ctx context.Context, ports contract.ProxyPorts) []string {
	set := c.proxySettings()
	if set.Address == config.AddressIP {
		return nil
	}

	var notes []string

	for _, p := range []struct {
		name      string
		want, got int
	}{{httpName, set.HTTPPort, ports.HTTP}, {httpsName, set.HTTPSPort, ports.HTTPS}} {
		if p.got == 0 || p.got == p.want {
			continue
		}

		reason := fmt.Sprintf("%d is free now; lo proxy restart takes it", p.want)
		if !port.Free(ctx, p.want) {
			reason = fmt.Sprintf("%s uses %d", listener(ctx, p.want), p.want)
		}

		notes = append(notes, fmt.Sprintf("the proxy's %s port is %d, not %d: %s", p.name, p.got, p.want, reason))
	}

	return notes
}

// removeProxy removes the proxy's container while no other lo writes the proxy's configuration.
func (c *Core) removeProxy(ctx context.Context, remover contract.ProxyRemover) error {
	unlock, err := state.Lock(ctx, c.home, proxyOwner)
	if err != nil {
		return err
	}
	defer unlock()

	if err = remover.Remove(ctx); err != nil {
		return contract.Errorf(contract.Unavailable, "proxy: %w", err)
	}

	return nil
}

// httpName and httpsName name the proxy's ports in state; httpsName is also the https scheme.
const (
	httpName  = "http"
	httpsName = "https"
)

// proxyOwner owns the proxy's ports in state, and the proxy's scope in Docker.
const proxyOwner = "proxy"

// proxyPorts are the ports the proxy listens on, or will: the ones reserved for it, else the configured ones, which
// are what it gets when they are free. Public URLs are built from them.
func (c *Core) proxyPorts(ctx context.Context) contract.ProxyPorts {
	set := c.proxySettings()
	ports := contract.ProxyPorts{HTTP: set.HTTPPort, HTTPS: set.HTTPSPort}

	if p, err := c.store.Q().GetPort(ctx, db.GetPortParams{Owner: proxyOwner, Name: httpName}); err == nil {
		ports.HTTP = int(p)
	}

	if p, err := c.store.Q().GetPort(ctx, db.GetPortParams{Owner: proxyOwner, Name: httpsName}); err == nil {
		ports.HTTPS = int(p)
	}

	return ports
}

// reserveProxyPorts settles the proxy's ports: the ports a running proxy listens on, unless move says the
// settings changed them; else the recorded ones while nothing else took them; else the configured ones when free;
// else the first free ports of the range. What it picks is recorded, so public URLs stay the same from run to run.
func (c *Core) reserveProxyPorts(ctx context.Context, p contract.Proxy, move bool) (contract.ProxyPorts, error) {
	status, err := p.Status(ctx)
	if err != nil {
		return contract.ProxyPorts{}, err
	}

	if status.State == contract.UnitRunning && !move {
		return status.Ports, nil
	}

	lo, hi, err := port.ParseRange(c.settings.Ports)
	if err != nil {
		return contract.ProxyPorts{}, err
	}

	set := c.proxySettings()

	reserve := func(name string, prefer int) (int, error) {
		got, reserveErr := port.Reserve(ctx, c.store,
			port.Want{Owner: proxyOwner, Name: name, Prefer: prefer, Recheck: true}, lo, hi)
		if reserveErr != nil {
			return 0, fmt.Errorf("proxy %s port: %w", name, reserveErr)
		}

		return got, nil
	}

	var ports contract.ProxyPorts

	if ports.HTTP, err = reserve(httpName, set.HTTPPort); err != nil {
		return contract.ProxyPorts{}, err
	}

	if ports.HTTPS, err = reserve("https", set.HTTPSPort); err != nil {
		return contract.ProxyPorts{}, err
	}

	return ports, nil
}

// reservePublicPorts settles the proxy's ports before a workspace with exposed services starts, so the public URLs
// in its env already carry the port the proxy will listen on. Ip mode has no proxy.
func (c *Core) reservePublicPorts(ctx context.Context, l *loaded) error {
	if c.proxySettings().Address == config.AddressIP {
		return nil
	}

	exposed := false

	for _, s := range l.t.Services {
		exposed = exposed || s.Expose
	}

	p, err := c.proxy()
	if !exposed || err != nil {
		return nil //nolint:nilerr // without a proxy there are no public URLs to settle
	}

	_, err = c.reserveProxyPorts(ctx, p, false)

	return err
}

// routes are the proxy routes of every running exposed service; p may be nil to only count them. In ip mode there
// are none: services are reached at their own host ports.
func (c *Core) routes(ctx context.Context, p contract.Proxy) ([]contract.Route, error) {
	set := c.proxySettings()
	if set.Address == config.AddressIP {
		return nil, nil
	}

	rows, err := c.store.Q().ListWorkspaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("read workspaces: %w", err)
	}

	var routes []contract.Route

	seen := map[string]bool{}

	for _, row := range rows {
		l, loadErr := c.load(ctx, row)
		if loadErr != nil {
			continue // a template that no longer loads has nothing running from this lo
		}

		routes = append(routes, routesOf(set, l, p, seen, false)...)
	}

	return routes, nil
}

// routesOf are the routes of l's exposed services whose host is not in seen yet, and adds them to seen: the running
// ones, or with planned every one that has a host port, for services about to start. A running service whose
// recorded host is not the current one is routed from both, so the address it started with keeps working until it
// restarts.
func routesOf(
	set config.ProxySettings,
	l *loaded,
	p contract.Proxy,
	seen map[string]bool,
	planned bool,
) []contract.Route {
	var routes []contract.Route

	for _, name := range slices.Sorted(maps.Keys(l.t.Services)) {
		u := unitOfService(l, name)
		live := u.Status == contract.UnitRunning || planned

		if !l.t.Services[name].Expose || !live || !u.HostPort.Valid {
			continue
		}

		loopback := cmp.Or(u.Loopback.String, loopback4)

		for _, h := range routeHosts(set, l, name, u) {
			if seen[h.host] {
				continue
			}

			seen[h.host] = true

			r := contract.Route{Host: h.host, TLS: h.tls}
			if p != nil {
				r.Upstream = p.Upstream(loopback, int(u.HostPort.Int64))
			}

			routes = append(routes, r)
		}
	}

	return routes
}

// routeHosts are the hosts that route to service name of l, run by unit u: the current one and, for a running unit
// that started with another, that one too.
func routeHosts(set config.ProxySettings, l *loaded, name string, u db.Unit) []routeHost {
	hosts := []routeHost{{host: hostOf(set, l, name), tls: l.t.TLS(set.HTTPS)}}
	if rootService(set, l, name) {
		own := l.t.Services[name].HostFor(name, l.row.Slug)
		if own == "" {
			own = hostName(set, name, l.row.Slug)
		}
		hosts = append(hosts, routeHost{host: own, tls: l.t.TLS(set.HTTPS)})
	}

	old, ok := recordedHost(u)
	if ok && old.host == set.Domain && !rootService(set, l, name) {
		return hosts
	}
	if !ok || u.Status != contract.UnitRunning {
		return hosts
	}

	if old.host == hosts[0].host {
		hosts[0].tls = hosts[0].tls || old.tls // the scheme changed: the host answers both

		return hosts
	}

	return append(hosts, old)
}

// routeHost is a proxy host and whether it is served over TLS.
type routeHost struct {
	host string
	tls  bool
}

// recordedHost is the proxy host the URL u was started with names; false when it has none or it is an address, as
// ip mode makes, which the proxy does not route.
func recordedHost(u db.Unit) (routeHost, bool) {
	parsed, err := url.Parse(u.PublicUrl)
	if err != nil || parsed.Hostname() == "" || net.ParseIP(parsed.Hostname()) != nil {
		return routeHost{}, false
	}

	return routeHost{host: parsed.Hostname(), tls: parsed.Scheme == httpsName}, true
}

// applyOpts tell [Core.apply] what changed: movePorts that the settings moved the proxy's or the DNS server's
// ports, so a running one is replaced; startDNS that the DNS server must run even with no route to serve.
type applyOpts struct {
	movePorts bool
	startDNS  bool
}

// applyRoutes gives the proxy the routes of everything running now, and keeps the DNS server in step with the
// settings.
func (c *Core) applyRoutes(ctx context.Context) error {
	return c.apply(ctx, applyOpts{})
}

func (c *Core) apply(ctx context.Context, o applyOpts) error {
	routes, proxyErr := c.applyProxy(ctx, o.movePorts)

	dnsErr := c.reconcileDNS(ctx, o.startDNS || routes > 0)
	if dnsErr != nil {
		dnsErr = contract.Errorf(contract.Unavailable, "dns: %w", dnsErr)
	}

	return errors.Join(proxyErr, dnsErr)
}

// applyProxy writes the proxy's routes and returns how many there are; with nothing exposed, no proxy is needed.
// One lo at a time writes the proxy's configuration, so the last writer's routes are complete.
func (c *Core) applyProxy(ctx context.Context, move bool) (int, error) {
	p, proxyErr := c.proxy()

	unlock, err := state.Lock(ctx, c.home, proxyOwner)
	if err != nil {
		return 0, err
	}
	defer unlock()

	routes, err := c.routes(ctx, p)
	if err != nil {
		return 0, err
	}

	if proxyErr != nil {
		if len(routes) == 0 {
			return 0, nil
		}

		return len(routes), proxyErr
	}

	ports, err := c.portsForApply(ctx, p, len(routes) > 0, move)
	if err != nil {
		return len(routes), contract.Errorf(contract.Unavailable, "proxy: %w", err)
	}

	if ports == (contract.ProxyPorts{}) {
		return len(routes), nil // not running and nothing to serve
	}

	if err = p.Apply(ctx, routes, ports); err != nil {
		return len(routes), contract.Errorf(contract.Unavailable, "proxy: %w%s", err, privilegedHint(ports))
	}

	return len(routes), nil
}

// lowestPort is the first port a process that is not root may bind on Linux by default.
const lowestPort = 1024

// privilegedHint is what to do when the proxy could not start on ports below 1024: an engine that cannot publish
// them, such as rootless Docker, needs higher ports or a lower unprivileged start on Linux. Empty for higher ports.
func privilegedHint(ports contract.ProxyPorts) string {
	var low []string

	for _, p := range []int{ports.HTTP, ports.HTTPS} {
		if p > 0 && p < lowestPort {
			low = append(low, strconv.Itoa(p))
		}
	}

	if len(low) == 0 {
		return ""
	}

	return fmt.Sprintf(". Port %s is below 1024, which the container engine must publish with privileges "+
		"(Docker Desktop, OrbStack, colima and rootful Docker can; rootless Docker cannot). Set proxy.http_port "+
		"and proxy.https_port above 1024, or on Linux lower net.ipv4.ip_unprivileged_port_start",
		strings.Join(low, " and "))
}

// portsForApply are the ports to give the proxy's Apply: reserved ones when there are routes to serve or the
// settings moved the ports, else those of a running proxy, else zero, which means there is nothing to apply.
func (c *Core) portsForApply(ctx context.Context, p contract.Proxy, routes, move bool) (contract.ProxyPorts, error) {
	if routes || move {
		return c.reserveProxyPorts(ctx, p, move)
	}

	status, err := p.Status(ctx)
	if err != nil {
		return contract.ProxyPorts{}, err
	}

	return status.Ports, nil
}

// OpenURL implements [contract.Core]: the public URL of a workspace's service, or of its only exposed service: the
// one a running service started with.
func (c *Core) OpenURL(ctx context.Context, name, svc string) (string, error) {
	l, err := c.loadWorkspace(ctx, name)
	if err != nil {
		return "", err
	}

	if svc == "" {
		exposed := lo.Filter(slices.Sorted(maps.Keys(l.t.Services)), func(s string, _ int) bool {
			return l.t.Services[s].Expose
		})

		switch len(exposed) {
		case 0:
			return "", contract.Errorf(contract.NotFound, "workspace %s exposes no service", name)
		case 1:
		default:
			return "", contract.Errorf(contract.Invalid, "name one of the exposed services: %s",
				strings.Join(exposed, ", "))
		}

		svc = exposed[0]
	}

	s, ok := l.t.Services[svc]
	if !ok || !s.Expose {
		return "", contract.Errorf(contract.NotFound, "workspace %s has no exposed service %s", name, svc)
	}

	return served(unitOfService(l, svc), c.publicURL(ctx, l, svc)).Public, nil
}

// TrustCA implements [contract.Core].
func (c *Core) TrustCA(ctx context.Context) (contract.CATrust, error) {
	p, err := c.proxy()
	if err != nil {
		return contract.CATrust{}, err
	}

	return p.TrustCA(ctx)
}
