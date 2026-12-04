// Package caddy is the built-in proxy: Caddy in a container that localspace starts itself. It serves each exposed
// service at <service>.<workspace>.<domain> (proxy.domain, lo by default) or, in ip mode, at an address and the
// service's own host port, over HTTPS from Caddy's local CA unless proxy.https or the template's https: says false.
// localspace owns the whole configuration file; Caddy only realizes its routes.
package caddy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"

	"github.com/samber/do/v2"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/kernel"
)

// ServiceName is the name the proxy is provided under.
const ServiceName = "proxy.caddy"

const (
	owner      = "proxy"
	unitName   = "caddy"
	configName = "caddy.json"
	dirMode    = 0o700
	// fileMode lets the container's caddy user read the bind-mounted configuration; it holds no secrets.
	fileMode = 0o644
	// adminAddr is a socket inside the container: a TCP admin port would be shared by every proxy on a Linux host,
	// where the container uses the host's network.
	adminAddr  = "unix//run/caddy-admin.sock"
	dataVolume = "localspace-proxy-data"
	caPath     = "/data/caddy/pki/authorities/local/root.crt"
	notFound   = 404
	linux      = "linux"
	httpScheme = "http"
	// keyHTTP and keyHTTPS record in the handle the ports the container was started with.
	keyHTTP  = "httpPort"
	keyHTTPS = "httpsPort"
)

// Module plugs the proxy, which runs on the docker engine, into the kernel.
func Module() kernel.Module {
	return kernel.ProvideLazy(ServiceName, func(i do.Injector) (contract.Proxy, error) {
		home, err := config.Home()
		if err != nil {
			return nil, err
		}

		engine, err := do.InvokeNamed[contract.Engine](i, contract.DockerEngineService)
		if err != nil {
			return nil, contract.Errorf(contract.Unavailable, "the caddy proxy runs on engine.docker: %w", err)
		}

		return &Proxy{engine: engine, dir: filepath.Join(home, "proxy"), home: home}, nil
	})
}

// Proxy implements [contract.Proxy] with a Caddy container.
type Proxy struct {
	engine contract.Engine
	dir    string
	home   string

	// mu guards ca.
	mu sync.Mutex
	// ca is the CA TrustCA last exported, from the container of handle; reading it again takes an exec into the
	// container, about 80 ms.
	ca *exportedCA
}

// exportedCA is the CA TrustCA exported from the container of handle.
type exportedCA struct {
	handle contract.Handle
	trust  contract.CATrust
}

// URL implements [contract.Proxy].
func (p *Proxy) URL(host string, tls bool, ports contract.ProxyPorts) string {
	if tls && ports.HTTPS == 443 {
		return "https://" + host
	}
	if !tls && ports.HTTP == 80 {
		return "http://" + host
	}
	if tls {
		return "https://" + net.JoinHostPort(host, strconv.Itoa(ports.HTTPS))
	}

	return "http://" + net.JoinHostPort(host, strconv.Itoa(ports.HTTP))
}

// Upstream implements [contract.Proxy]: on Linux Caddy shares the host's network and dials the loopback address
// that answered; elsewhere it reaches the host through the engine's host alias.
func (p *Proxy) Upstream(loopback string, hostPort int) contract.Address {
	if runtime.GOOS == linux {
		return contract.Address{Host: loopback, Port: hostPort}
	}

	return contract.Address{Host: p.engine.HostAlias(), Port: hostPort}
}

func (p *Proxy) unit(ctx context.Context, ports contract.ProxyPorts) (contract.Unit, error) {
	endpoint, err := p.engine.Endpoint(ctx)
	if err != nil {
		return contract.Unit{}, err
	}

	u := contract.Unit{
		Owner: config.Scope(p.home, owner), Name: unitName, Endpoint: endpoint, Image: "caddy:2",
		Command: "caddy run --config /etc/caddy/" + configName,
		Mounts: []contract.Mount{
			{Source: p.dir, Target: "/etc/caddy", Bind: true, ReadOnly: true},
			{Source: config.Scope(p.home, dataVolume), Target: "/data"},
		},
	}

	if runtime.GOOS == linux {
		u.HostNetwork = true
	} else {
		u.Publish = []int{ports.HTTP, ports.HTTPS}
	}

	return u, nil
}

func (p *Proxy) handleFile() string { return filepath.Join(p.dir, "handle.json") }

func (p *Proxy) handle() contract.Handle {
	b, err := os.ReadFile(p.handleFile())
	if err != nil {
		return nil
	}

	var h contract.Handle
	if json.Unmarshal(b, &h) != nil {
		return nil
	}

	return h
}

// portsOf are the ports the container of handle h was started with.
func portsOf(h contract.Handle) contract.ProxyPorts {
	httpPort, _ := strconv.Atoi(h[keyHTTP])
	httpsPort, _ := strconv.Atoi(h[keyHTTPS])

	return contract.ProxyPorts{HTTP: httpPort, HTTPS: httpsPort}
}

// Status implements [contract.Proxy].
func (p *Proxy) Status(ctx context.Context) (contract.ProxyStatus, error) {
	h := p.handle()
	if h == nil {
		return contract.ProxyStatus{State: contract.UnitMissing}, nil
	}

	ports := portsOf(h)

	u, err := p.unit(ctx, ports)
	if err != nil {
		return contract.ProxyStatus{}, err
	}

	state, err := p.engine.Status(ctx, u, h)
	if err != nil {
		return contract.ProxyStatus{}, err
	}

	switch state {
	case contract.UnitRunning:
		return contract.ProxyStatus{State: contract.UnitRunning, Ports: ports}, nil
	case contract.UnitMissing:
		return contract.ProxyStatus{State: contract.UnitMissing}, nil
	default:
		return contract.ProxyStatus{State: contract.UnitStopped}, nil
	}
}

// Remove implements [contract.ProxyRemover]: the container goes, the volume with the CA stays, and the next Apply
// starts a new container on the ports the core hands it.
func (p *Proxy) Remove(ctx context.Context) error {
	h := p.handle()
	if h == nil {
		return nil
	}

	u, err := p.unit(ctx, portsOf(h))
	if err != nil {
		return err
	}

	state, err := p.engine.Status(ctx, u, h)
	if err != nil || state == contract.UnitMissing {
		return err
	}

	return p.engine.Remove(ctx, u, h)
}

// Apply implements [contract.Proxy]. A running proxy keeps its ports: the core hands it the ones it reported.
func (p *Proxy) Apply(ctx context.Context, routes []contract.Route, ports contract.ProxyPorts) error {
	if err := os.MkdirAll(p.dir, dirMode); err != nil {
		return fmt.Errorf("create %s: %w", p.dir, err)
	}

	cfg, err := json.MarshalIndent(serverConfig(routes, ports), "", "  ")
	if err != nil {
		return fmt.Errorf("encode the caddy configuration: %w", err)
	}

	if err = os.WriteFile(filepath.Join(p.dir, configName), cfg, fileMode); err != nil {
		return fmt.Errorf("write the caddy configuration: %w", err)
	}

	status, err := p.Status(ctx)
	if err != nil {
		return err
	}

	u, err := p.unit(ctx, ports)
	if err != nil {
		return err
	}

	if status.State == contract.UnitRunning {
		h := p.handle()
		if h[keyHTTP] == strconv.Itoa(ports.HTTP) && h[keyHTTPS] == strconv.Itoa(ports.HTTPS) {
			return p.reload(ctx, u, h)
		}

		// Started on other ports: replace it; routes come back with the new configuration.
		if err = p.engine.Remove(ctx, u, h); err != nil {
			return fmt.Errorf("replace the proxy: %w", err)
		}
	}

	if len(routes) == 0 {
		return nil // not running and nothing to serve
	}

	h, err := p.engine.Start(ctx, u)
	if err != nil {
		return fmt.Errorf("start the proxy: %w", err)
	}

	h[keyHTTP], h[keyHTTPS] = strconv.Itoa(ports.HTTP), strconv.Itoa(ports.HTTPS)

	b, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("encode the proxy's handle: %w", err)
	}

	if err = os.WriteFile(p.handleFile(), b, fileMode); err != nil {
		return fmt.Errorf("record the proxy's handle: %w", err)
	}

	return nil
}

func (p *Proxy) reload(ctx context.Context, u contract.Unit, h contract.Handle) error {
	var out bytes.Buffer

	code, err := p.engine.Exec(ctx, u, h, []string{"caddy", "reload", "--config", "/etc/caddy/" + configName},
		contract.Stdio{Out: &out, Err: &out})
	if err != nil {
		return err
	}

	if code != 0 {
		return fmt.Errorf("reload the proxy: %s", out.String())
	}

	return nil
}

type object = map[string]any

// serverConfig is Caddy's JSON configuration for routes: an http server with every route, an https server with the
// TLS ones, certificates from Caddy's local CA, and a 404 for any other host.
func serverConfig(routes []contract.Route, ports contract.ProxyPorts) object {
	var plain, secure []any

	var tlsHosts []string

	for _, r := range routes {
		route := object{
			"match":    []any{object{"host": []string{r.Host}}},
			"handle":   []any{object{"handler": "reverse_proxy", "upstreams": []any{object{"dial": dial(r.Upstream)}}}},
			"terminal": true,
		}

		plain = append(plain, route)

		if r.TLS {
			secure = append(secure, route)
			tlsHosts = append(tlsHosts, r.Host)
		}
	}

	const listenKey = "listen"

	fallback := object{"handle": []any{object{
		"handler": "static_response", "status_code": notFound, "body": "no localspace service at this address\n",
	}}}

	servers := object{
		httpScheme: object{
			listenKey: []string{":" + strconv.Itoa(ports.HTTP)}, "routes": append(plain, fallback),
			"automatic_https": object{"disable": true},
		},
	}

	cfg := object{"admin": object{listenKey: adminAddr}}
	apps := object{"http": object{"http_port": ports.HTTP, "https_port": ports.HTTPS, "servers": servers}}

	if len(secure) > 0 {
		servers["https"] = object{
			listenKey: []string{":" + strconv.Itoa(ports.HTTPS)}, "routes": append(secure, fallback),
			"automatic_https": object{"disable_redirects": true},
		}
		apps["tls"] = object{"automation": object{"policies": []any{
			object{"subjects": tlsHosts, "issuers": []any{object{"module": "internal"}}},
		}}}
	}

	cfg["apps"] = apps

	return cfg
}

func dial(a contract.Address) string {
	return net.JoinHostPort(a.Host, strconv.Itoa(a.Port))
}

// TrustCA implements [contract.Proxy].
func (p *Proxy) TrustCA(ctx context.Context) (contract.CATrust, error) {
	h := p.handle()
	if h == nil {
		return contract.CATrust{}, contract.Errorf(contract.Conflict,
			"the proxy has not run yet; lo up a workspace with an HTTPS public URL first")
	}

	// The CA lives in the data volume, which outlives containers but not the one using it: while the same container
	// runs and the exported copy is there, the CA is the one already exported.
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.ca != nil && maps.Equal(p.ca.handle, h) {
		if _, err := os.Stat(p.ca.trust.Path); err == nil {
			return p.ca.trust, nil
		}
	}

	u, err := p.unit(ctx, portsOf(h))
	if err != nil {
		return contract.CATrust{}, err
	}

	var cert, errOut bytes.Buffer

	code, err := p.engine.Exec(ctx, u, h, []string{"cat", caPath}, contract.Stdio{Out: &cert, Err: &errOut})
	if err != nil {
		return contract.CATrust{}, err
	}

	if code != 0 {
		return contract.CATrust{}, contract.Errorf(contract.Conflict,
			"the proxy has no local CA yet; lo up a workspace with an HTTPS public URL first: %s",
			errOut.String())
	}

	dir := filepath.Join(p.home, "ca")
	if err = os.MkdirAll(dir, dirMode); err != nil {
		return contract.CATrust{}, fmt.Errorf("create %s: %w", dir, err)
	}

	path := filepath.Join(dir, "root.crt")
	if err = os.WriteFile(path, cert.Bytes(), fileMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return contract.CATrust{}, fmt.Errorf("write %s: %w", path, err)
	}

	command := "sudo cp " + path + " /usr/local/share/ca-certificates/localspace.crt && sudo update-ca-certificates"
	if runtime.GOOS == "darwin" {
		command = "sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain " + path
	}

	p.ca = &exportedCA{handle: h, trust: contract.CATrust{Path: path, Command: command}}

	return p.ca.trust, nil
}
