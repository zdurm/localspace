package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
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
		effective, e := effectiveService(l, name, r.Env[name])
		if e != nil {
			return ctx, e
		}
		for alias := range effective.References() {
			target, ok := l.t.Imports[alias]
			if !ok {
				continue
			}
			spec, err := c.importPolicy(l, target)
			if err != nil {
				return ctx, err
			}
			if spec.Mode == contract.ConnectionLocal && !spec.Local.Start {
				ownSelected := importWorkspace(l, spec.Local.Workspace) == r.Name && slices.Contains(services, spec.Local.Service)
				if !ownSelected {
					if _, _, e := c.chooseConnection(ctx, l, spec, target.Connection == "" && publicImportOnly(l, name, alias)); e != nil {
						return ctx, e
					}
				}
			}
			if !startsConnection(spec) {
				continue
			}
			key := importWorkspace(l, spec.Local.Workspace) + "/" + spec.Local.Service
			if started[key] {
				continue
			}
			started[key] = true
			remote, loadErr := c.loadWorkspace(ctx, importWorkspace(l, spec.Local.Workspace))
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
			if _, exists := remote.t.Services[spec.Local.Service]; !exists {
				return ctx, contract.Errorf(contract.Invalid, "import service %s is missing", key)
			}
			visit(spec.Local.Service)
			selected := make([]string, 0, len(needed))
			for name := range needed {
				selected = append(selected, name)
			}
			if _, err = c.Up(ctx, contract.UpRequest{Name: importWorkspace(l, spec.Local.Workspace), Services: selected, Anyway: r.Anyway, Progress: r.Progress}); err != nil {
				return ctx, fmt.Errorf("dependency %s: %w", key, err)
			}
		}
	}
	return ctx, nil
}

// importTargets resolves current registered ports without joining workspace networks or starting optional groups.
func (c *Core) importTargets(ctx context.Context, l *loaded, service string, out map[string]env.Target) error {
	settings := c.connectionSettings()
	selected := map[string]env.Target{}
	for alias := range l.t.Services[service].References() {
		imp, ok := l.t.Imports[alias]
		if !ok {
			continue
		}
		if cached, ok := selected[imp.Connection]; imp.Connection != "" && ok {
			out[alias] = cached
			continue
		}
		spec, err := policyFor(settings, l, imp)
		if err != nil {
			return err
		}
		target, source, err := c.chooseConnection(ctx, l, spec, imp.Connection == "" && publicImportOnly(l, service, alias))
		if err != nil {
			return fmt.Errorf("%s import %s: %w", service, alias, err)
		}
		if imp.Connection != "" {
			target.Connection = imp.Connection
			target.ConnectionSource = source
			target.ConnectionMode = spec.Mode
			target.ConnectionWorkspace = importWorkspace(l, spec.Local.Workspace)
			target.ConnectionService = spec.Local.Service
			target.ConnectionRequired = requiresLocalConnection(spec, source)
			target.Fingerprint = connectionFingerprint(spec, source, importWorkspace(l, spec.Local.Workspace), target)
			selected[imp.Connection] = target
		}
		out[alias] = target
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
	var target *loaded
	var protectErr error
	var protect func(string, string)
	protect = func(service, consumer string) {
		if protectErr != nil {
			return
		}
		if target == nil {
			target, protectErr = c.loadWorkspace(ctx, workspace)
			if protectErr != nil {
				return
			}
		}
		if _, seen := out[service]; seen {
			return
		}
		out[service] = consumer
		for dep := range target.t.Services[service].References() {
			if _, own := target.t.Services[dep]; own {
				protect(dep, consumer)
			}
		}
	}
	for _, row := range rows {
		if row.Name == workspace {
			continue
		}
		l, e := c.load(ctx, row)
		if e != nil {
			continue
		}
		for name, s := range l.t.Services {
			unit, ok := l.serviceUnit(name)
			if !ok || !c.connectionUnitRunning(ctx, l, unit) {
				continue
			}
			consumer := row.Name + "/" + name
			applied := map[string]connectionBinding{}
			_ = json.Unmarshal([]byte(handleOf(unit)[connectionBindingsKey]), &applied)
			for _, binding := range applied {
				if binding.Required && binding.Source == "local" && binding.Workspace == workspace {
					protect(binding.Service, consumer)
				}
			}
			for alias := range s.References() {
				imp, ok := l.t.Imports[alias]
				if !ok || imp.Connection != "" || !imp.AutoStart {
					continue
				}
				if importWorkspace(l, imp.Workspace) == workspace {
					protect(imp.Service, consumer)
				}
			}
		}
	}
	return out, protectErr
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
