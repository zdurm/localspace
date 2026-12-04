package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/env"
	"github.com/sanlilab/localspace/internal/core/ref"
	"github.com/sanlilab/localspace/internal/core/state/db"
	"github.com/sanlilab/localspace/internal/core/template"
)

const connectionBindingsEnv = "LOCALSPACE_CONNECTION_BINDINGS"
const connectionBindingsKey = "localspace.connections"

type connectionBinding struct {
	Workspace   string                  `json:"workspace"`
	Service     string                  `json:"service"`
	Source      string                  `json:"source"`
	Mode        contract.ConnectionMode `json:"mode"`
	Required    bool                    `json:"required"`
	Fingerprint string                  `json:"fingerprint"`
}

func requiresLocalConnection(spec contract.ConnectionSpec, source string) bool {
	return source == "local" && (spec.Mode == contract.ConnectionLocal || spec.Remote.URL == "")
}

func connectionFingerprint(spec contract.ConnectionSpec, source, workspace string, target env.Target) string {
	snapshot := struct {
		Source, Workspace, Service, URL, Public string
		Port                                    int
		Required                                bool
		Values                                  map[string]string
	}{
		Source: source, Workspace: workspace, Service: spec.Local.Service,
		URL: target.URL, Public: target.PublicURL, Port: target.HostPort,
		Required: requiresLocalConnection(spec, source), Values: target.Values,
	}
	raw, _ := json.Marshal(snapshot)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (c *Core) connectionSettings() config.Connections {
	c.reloadProxySettings()
	c.proxyMu.RLock()
	defer c.proxyMu.RUnlock()
	return c.settings.Connections
}

func selectedMode(settings config.Connections, name, workspace string) (contract.ConnectionMode, bool) {
	mode := settings.Services[name].Mode
	if mode == "" {
		mode = contract.ConnectionAuto
	}
	if override, ok := settings.Workspaces[workspace][name]; ok && override != "" {
		return override, false
	}
	return mode, workspace != ""
}

func (c *Core) importPolicy(l *loaded, imp template.Import) (contract.ConnectionSpec, error) {
	return policyFor(c.connectionSettings(), l, imp)
}

func policyFor(settings config.Connections, l *loaded, imp template.Import) (contract.ConnectionSpec, error) {
	if imp.Connection != "" {
		spec, ok := settings.Services[imp.Connection]
		if !ok {
			return spec, contract.Errorf(contract.Invalid, "connection %s is not configured", imp.Connection)
		}
		spec.Mode, _ = selectedMode(settings, imp.Connection, l.row.Name)
		return spec, nil
	}
	mode := contract.ConnectionAuto
	if imp.Fallback == "" || imp.AutoStart {
		mode = contract.ConnectionLocal
	}
	return contract.ConnectionSpec{Mode: mode, Local: contract.ConnectionLocalTarget{Workspace: imp.Workspace, Service: imp.Service, Start: imp.AutoStart}, Remote: contract.ConnectionRemoteTarget{URL: imp.Fallback}}, nil
}

func startsConnection(spec contract.ConnectionSpec) bool {
	return spec.Local.Start && (spec.Mode == contract.ConnectionLocal || (spec.Mode == contract.ConnectionAuto && spec.Remote.URL == ""))
}

func (c *Core) connectionUnitRunning(ctx context.Context, l *loaded, unit db.Unit) bool {
	if unit.Status != contract.UnitRunning {
		return false
	}
	engine, err := c.engine(unit.Engine)
	return err == nil && running(ctx, engine, c.engineUnit(l.row, unit), handleOf(unit))
}

// chooseConnection returns endpoint and values from one profile. Remote access is never probed or started here.
func (c *Core) chooseConnection(ctx context.Context, l *loaded, spec contract.ConnectionSpec, allowStoppedPublic bool) (env.Target, string, error) {
	workspace := importWorkspace(l, spec.Local.Workspace)
	if spec.Mode != contract.ConnectionRemote {
		remote, err := c.loadWorkspace(ctx, workspace)
		if err == nil {
			unit, found := remote.serviceUnit(spec.Local.Service)
			available := false
			if found && unit.HostPort.Int64 > 0 {
				available = c.connectionUnitRunning(ctx, remote, unit)
			}
			if found && (available || allowStoppedPublic) {
				public := ""
				if remote.t.Services[spec.Local.Service].Expose {
					public = c.publicURL(ctx, remote, spec.Local.Service)
				}
				localURL := ""
				if spec.Local.Scheme != "" {
					localURL = spec.Local.Scheme + "://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(int(unit.HostPort.Int64)))
				}
				return env.Target{URL: localURL, Kind: env.KindService, Run: contract.RunProcess, HostPort: int(unit.HostPort.Int64), Port: int(unit.HostPort.Int64), Loopback: unit.Loopback.String, PublicURL: public, Values: spec.Local.Values}, "local", nil
			}
		}
	}
	if spec.Mode == contract.ConnectionLocal || spec.Remote.URL == "" {
		return env.Target{}, "unavailable", contract.Errorf(contract.Unavailable, "local connection needs %s/%s; run lo up %s or configure a remote profile", workspace, spec.Local.Service, workspace)
	}
	target, err := remoteConnectionTarget(spec.Remote)
	return target, "remote", err
}

func remoteConnectionTarget(profile contract.ConnectionRemoteTarget) (env.Target, error) {
	u, err := url.Parse(profile.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ws" && u.Scheme != "wss") {
		return env.Target{}, contract.Errorf(contract.Invalid, "remote profile requires a valid HTTP or WebSocket URL without embedded credentials")
	}
	port := 80
	if u.Scheme == "https" || u.Scheme == "wss" {
		port = 443
	}
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return env.Target{}, contract.Errorf(contract.Invalid, "invalid remote connection port")
		}
	}
	return env.Target{Kind: env.KindService, Run: contract.RunProcess, URL: profile.URL, PublicURL: profile.URL, Server: &env.Server{Host: u.Hostname(), HostPort: port}, Values: profile.Values}, nil
}

func connectionURL(target env.Target) string {
	raw := target.URL
	if raw == "" {
		raw = target.PublicURL
	}
	if raw != "" {
		u, err := url.Parse(raw)
		if err == nil {
			u.RawQuery = ""
			u.Fragment = ""
			u.User = nil
			return u.String()
		}
	}
	if target.HostPort > 0 {
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(target.HostPort))
	}
	return ""
}

func (c *Core) connectionConsumers(ctx context.Context, name, workspace string) ([]contract.ConnectionConsumer, error) {
	rows, err := c.store.Q().ListWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	out := []contract.ConnectionConsumer{}
	for _, row := range rows {
		if workspace != "" && row.Name != workspace {
			continue
		}
		l, err := c.load(ctx, row)
		if err != nil {
			return nil, err
		}
		for _, service := range slices.Sorted(maps.Keys(l.t.Services)) {
			unit, ok := l.serviceUnit(service)
			applied := map[string]connectionBinding{}
			_ = json.Unmarshal([]byte(handleOf(unit)[connectionBindingsKey]), &applied)
			_, used := applied[name]
			effective, e := effectiveService(l, service, nil)
			if e != nil {
				return nil, e
			}
			for alias := range effective.References() {
				if l.t.Imports[alias].Connection == name {
					used = true
				}
			}
			if !used {
				continue
			}
			consumer := contract.ConnectionConsumer{Workspace: row.Name, Service: service, Running: ok && c.connectionUnitRunning(ctx, l, unit)}
			if consumer.Running {
				consumer.AppliedSource = applied[name].Source
				spec, e := c.importPolicy(l, template.Import{Connection: name})
				if e != nil {
					consumer.Restart = true
				} else {
					target, source, e := c.chooseConnection(ctx, l, spec, false)
					consumer.Restart = e != nil || applied[name].Fingerprint != connectionFingerprint(spec, source, importWorkspace(l, spec.Local.Workspace), target)
				}
			}
			out = append(out, consumer)
		}
	}
	return out, nil
}

func (c *Core) Connections(ctx context.Context, workspace string) ([]contract.ConnectionState, error) {
	l := &loaded{row: db.Workspace{}}
	if workspace != "" {
		var err error
		l, err = c.loadWorkspace(ctx, workspace)
		if err != nil {
			return nil, err
		}
	}
	settings := c.connectionSettings()
	out := []contract.ConnectionState{}
	for _, name := range slices.Sorted(maps.Keys(settings.Services)) {
		consumers, e := c.connectionConsumers(ctx, name, workspace)
		if e != nil {
			return nil, e
		}
		if workspace != "" && len(consumers) == 0 {
			continue
		}
		spec := settings.Services[name]
		mode, inherited := selectedMode(settings, name, workspace)
		spec.Mode = mode
		target, source, err := c.chooseConnection(ctx, l, spec, false)
		state := contract.ConnectionState{Name: name, Mode: mode, Inherited: inherited, Source: source, URL: connectionURL(target), LocalWorkspace: importWorkspace(l, spec.Local.Workspace), LocalService: spec.Local.Service, RemoteConfigured: spec.Remote.URL != ""}
		if err != nil && startsConnection(spec) {
			if targetWorkspace, e := c.loadWorkspace(ctx, state.LocalWorkspace); e == nil {
				if _, ok := targetWorkspace.t.Services[state.LocalService]; ok {
					state.Source = "local"
					state.StartOnDemand = true
					err = nil
				}
			}
		}
		if err != nil {
			state.Problem = err.Error()
		}
		state.Consumers = consumers
		out = append(out, state)
	}
	return out, nil
}

func (c *Core) SetConnectionMode(ctx context.Context, change contract.ConnectionModeChange) (contract.ConnectionChangeResult, error) {
	c.connectionsMu.Lock()
	defer c.connectionsMu.Unlock()
	if err := config.ValidateConnectionMode(change.Mode); err != nil {
		return contract.ConnectionChangeResult{}, err
	}
	if change.Mode == "" && change.Workspace == "" {
		return contract.ConnectionChangeResult{}, contract.Errorf(contract.Invalid, "reset requires a workspace")
	}
	if change.Workspace != "" {
		if _, err := c.workspaceRow(ctx, change.Workspace); err != nil {
			return contract.ConnectionChangeResult{}, err
		}
	}
	c.connectionSettings()
	next, err := config.ChangeConnectionMode(change)
	if err != nil {
		return contract.ConnectionChangeResult{}, err
	}
	c.proxyMu.Lock()
	if c.configFile != "" {
		c.configStamp = fileStamp{}
	} else {
		c.settings.Connections = next
	}
	c.proxyMu.Unlock()
	consumers, err := c.connectionConsumers(ctx, change.Name, change.Workspace)
	if err != nil {
		return contract.ConnectionChangeResult{}, err
	}
	restart := []contract.ConnectionConsumer{}
	for _, consumer := range consumers {
		if consumer.Restart {
			restart = append(restart, consumer)
		}
	}

	states, err := c.Connections(ctx, change.Workspace)
	if err != nil {
		return contract.ConnectionChangeResult{}, fmt.Errorf("mode saved, but reading connections failed: %w", err)
	}
	return contract.ConnectionChangeResult{Connections: states, Restart: restart}, nil
}

// connectionOrder orders only explicitly selected siblings; it never adds services to the request.
func (c *Core) connectionOrder(l *loaded, services []string) []string {
	t := l.t
	t.Services = maps.Clone(t.Services)
	for _, name := range services {
		s := t.Services[name]
		for alias := range s.References() {
			imp, ok := t.Imports[alias]
			if !ok || imp.Connection == "" {
				continue
			}
			spec, err := c.importPolicy(l, imp)
			if err != nil || spec.Mode == contract.ConnectionRemote {
				continue
			}
			if importWorkspace(l, spec.Local.Workspace) == l.row.Name && spec.Local.Service != name && slices.Contains(services, spec.Local.Service) {
				s.DependsOn = append(slices.Clone(s.DependsOn), spec.Local.Service)
			}
		}
		t.Services[name] = s
	}
	return order(t, services)
}

func validateConnectionOverrides(t template.Template, service string, layers ...map[string]string) error {
	for _, layer := range layers {
		for key, value := range layer {
			original := t.Services[service].Env[key]
			if value == original {
				continue
			}
			refs, _ := ref.Scan(original)
			for _, r := range refs {
				if r.Kind == ref.Attr && t.Imports[r.Name].Connection != "" {
					return contract.Errorf(contract.Invalid, "%s.%s is managed by connection %s; change its profile or mode instead of overriding this env value", service, key, t.Imports[r.Name].Connection)
				}
			}
		}
	}
	return nil
}

func effectiveService(l *loaded, service string, flags map[string]string) (template.Service, error) {
	if err := validateConnectionOverrides(l.t, service, l.overrides[service], flags); err != nil {
		return template.Service{}, err
	}
	s := l.t.Services[service]
	s.Env = maps.Clone(s.Env)
	if s.Env == nil {
		s.Env = map[string]string{}
	}
	maps.Copy(s.Env, l.overrides[service])
	maps.Copy(s.Env, flags)
	return s, nil
}
