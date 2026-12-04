package core

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/env"
	"github.com/sanlilab/localspace/internal/core/ref"
)

type importPathKey struct{}

// startImports runs only explicitly selected dependency services, before taking the caller's lock.
func (c *Core) startImports(ctx context.Context, r contract.UpRequest) (context.Context, error) {
	path, _ := ctx.Value(importPathKey{}).([]string)
	for _, name := range path {
		if name == r.Name {
			return ctx, contract.Errorf(contract.Invalid, "cyclic workspace dependency at %s", r.Name)
		}
	}
	ctx = context.WithValue(ctx, importPathKey{}, append(append([]string(nil), path...), r.Name))
	l, err := c.loadWorkspace(ctx, r.Name)
	if err != nil {
		return ctx, err
	}
	services, _, err := selection(l.t, r.Services)
	if err != nil {
		return ctx, err
	}
	started := map[string]bool{}
	for _, name := range services {
		for alias := range l.t.Services[name].References() {
			target, ok := l.t.Imports[alias]
			if !ok || !target.AutoStart {
				continue
			}
			key := importWorkspace(l, target.Workspace) + "/" + target.Service
			if started[key] {
				continue
			}
			started[key] = true
			remote, loadErr := c.loadWorkspace(ctx, importWorkspace(l, target.Workspace))
			if loadErr != nil {
				return ctx, loadErr
			}
			needed := map[string]bool{}
			var visit func(string)
			visit = func(name string) {
				if needed[name] {
					return
				}
				needed[name] = true
				for dep := range remote.t.Services[name].References() {
					if _, own := remote.t.Services[dep]; own {
						visit(dep)
					}
				}
			}
			if _, exists := remote.t.Services[target.Service]; !exists {
				return ctx, contract.Errorf(contract.Invalid, "import service %s is missing", key)
			}
			visit(target.Service)
			selected := make([]string, 0, len(needed))
			for name := range needed {
				selected = append(selected, name)
			}
			if _, err = c.Up(ctx, contract.UpRequest{Name: importWorkspace(l, target.Workspace), Services: selected, Anyway: r.Anyway, Progress: r.Progress}); err != nil {
				return ctx, fmt.Errorf("dependency %s: %w", key, err)
			}
		}
	}
	return ctx, nil
}

// importTargets resolves current registered ports without joining workspace networks or starting optional groups.
func (c *Core) importTargets(ctx context.Context, l *loaded, service string, out map[string]env.Target) error {
	for alias := range l.t.Services[service].References() {
		target, ok := l.t.Imports[alias]
		if !ok {
			continue
		}
		remote, loadErr := c.loadWorkspace(ctx, importWorkspace(l, target.Workspace))
		if loadErr == nil {
			unit, found := remote.serviceUnit(target.Service)
			if found && ((unit.Status == contract.UnitRunning && unit.HostPort.Int64 > 0) || publicImportOnly(l, service, alias)) {
				out[alias] = env.Target{Kind: env.KindService, Run: contract.RunProcess, HostPort: int(unit.HostPort.Int64), Port: int(unit.HostPort.Int64), Loopback: unit.Loopback.String, PublicURL: c.publicURL(ctx, remote, target.Service)}
				continue
			}
		}
		if target.Fallback == "" {
			return contract.Errorf(contract.Unavailable, "%s needs %s/%s; run lo up %s", service, importWorkspace(l, target.Workspace), target.Service, importWorkspace(l, target.Workspace))
		}
		u, err := url.Parse(target.Fallback)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return contract.Errorf(contract.Invalid, "invalid fallback URL for import %s", alias)
		}
		port := 80
		if u.Scheme == "https" {
			port = 443
		}
		if u.Port() != "" {
			port, err = strconv.Atoi(u.Port())
			if err != nil {
				return err
			}
		}
		out[alias] = env.Target{Kind: env.KindService, Run: contract.RunProcess, URL: target.Fallback, PublicURL: target.Fallback, Server: &env.Server{Host: u.Hostname(), HostPort: port}}
	}
	return nil
}

// importedUsers protects mandatory dependencies while another workspace still runs its consumer.
func (c *Core) importedUsers(ctx context.Context, workspace string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := c.store.Q().ListWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Name == workspace {
			continue
		}
		l, loadErr := c.load(ctx, row)
		if loadErr != nil {
			continue
		}
		for name, s := range l.t.Services {
			unit, ok := l.serviceUnit(name)
			if !ok || unit.Status != contract.UnitRunning {
				continue
			}
			for alias := range s.References() {
				target, found := l.t.Imports[alias]
				if found && target.AutoStart && importWorkspace(l, target.Workspace) == workspace {
					remote, err := c.loadWorkspace(ctx, workspace)
					if err != nil {
						return nil, err
					}
					var protect func(string)
					protect = func(service string) {
						if _, seen := out[service]; seen {
							return
						}
						out[service] = row.Name + "/" + name
						for dep := range remote.t.Services[service].References() {
							if _, own := remote.t.Services[dep]; own {
								protect(dep)
							}
						}
					}
					protect(target.Service)
				}
			}
		}
	}
	return out, nil
}

func workspaceScope(group, name string) (string, error) {
	if group == "" || name == group {
		return "", nil
	}
	if strings.HasPrefix(name, group+"--") && len(name) > len(group)+2 {
		return strings.TrimPrefix(name, group), nil
	}
	return "", contract.Errorf(contract.Invalid, "workspace for group %s must be %s or %s--<branch>", group, group, group)
}

func importWorkspace(l *loaded, pattern string) string {
	scope, _ := workspaceScope(l.t.Group, l.row.Name)
	return strings.NewReplacer("{scope}", scope, "{workspace}", l.row.Slug).Replace(pattern)
}

func publicImportOnly(l *loaded, service, alias string) bool {
	s := l.t.Services[service]
	for _, dep := range s.DependsOn {
		if dep == alias {
			return false
		}
	}
	for _, value := range s.Env {
		refs, _ := ref.Scan(value)
		for _, r := range refs {
			if r.Kind == ref.Attr && r.Name == alias && r.Attr != "public_url" && r.Attr != "public_port" && r.Attr != "websocket_url" {
				return false
			}
		}
	}
	return true
}
