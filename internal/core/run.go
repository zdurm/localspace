package core

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/samber/lo"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/env"
	"github.com/sanlilab/localspace/internal/core/state/db"
	"github.com/sanlilab/localspace/internal/core/template"
)

// loaded is a workspace's state together with its template, what every operation on a running workspace reads.
// A shared instance is loaded the same way, with its own ID as the owner of its units.
type loaded struct {
	row db.Workspace
	// base is the template as written; t is base with each service's run, command and setup as its unit records
	// them.
	base      template.Template
	t         template.Template
	units     map[string]db.Unit
	resources map[string]db.Resource
	sources   []db.Source
	overrides map[string]map[string]string
	// remotes are the services and resources that run elsewhere in the workspace, and its remotes that have no
	// local counterpart. What a unit that runs elsewhere kept in state is not in units or resources.
	remotes map[string]remoteUse
	// consumer is the workspace whose shared instances l reaches; shared holds their services and resources.
	consumer string
	shared   map[string]sharedPart
	// instance is set when l is a shared instance.
	instance *db.SharedInstance
}

// sharedPart is a service or resource that a shared instance runs for the workspaces using it.
type sharedPart struct {
	instance   db.SharedInstance
	unit       db.Unit
	hasUnit    bool
	resource   db.Resource
	isResource bool
}

// modeOf is how a workspace's template file is read.
func modeOf(row db.Workspace) template.Mode {
	if row.Mode == contract.ModeWorktree {
		return template.WorktreeMode
	}

	return template.TemplateMode
}

// loadWorkspace reads workspace name and its template.
func (c *Core) loadWorkspace(ctx context.Context, name string) (*loaded, error) {
	row, err := c.workspaceRow(ctx, name)
	if err != nil {
		return nil, err
	}

	return c.load(ctx, row)
}

// loadService reads workspace name and its template, and returns the template's service svc.
func (c *Core) loadService(ctx context.Context, name, svc string) (*loaded, template.Service, error) {
	l, err := c.loadWorkspace(ctx, name)
	if err != nil {
		return nil, template.Service{}, err
	}

	s, ok := l.t.Services[svc]
	if !ok {
		return nil, template.Service{}, contract.Errorf(contract.NotFound, "workspace %s has no service %s", name, svc)
	}

	if err = l.refuseAway(svc); err != nil {
		return nil, template.Service{}, err
	}

	return l, s, nil
}

// repoOf is the repository service s of l runs from: its own, or, in a worktree's workspace, the worktree's.
func (l *loaded) repoOf(s template.Service) string {
	if l.row.Mode == contract.ModeWorktree {
		return l.row.Template
	}

	return s.Repo
}

// load reads a workspace and its template, refusing a template that no longer validates.
func (c *Core) load(ctx context.Context, row db.Workspace) (*loaded, error) {
	t, err := c.loadTemplate(row.TemplateDir, row.TemplateFile, modeOf(row))
	if err != nil {
		return nil, err
	}

	l := &loaded{
		row: row, base: t, t: t, units: map[string]db.Unit{}, resources: map[string]db.Resource{},
		overrides: map[string]map[string]string{}, consumer: row.ID, shared: map[string]sharedPart{},
	}

	if err = c.refresh(ctx, l); err != nil {
		return nil, err
	}

	return l, nil
}

// refresh re-reads l's rows from state.
func (c *Core) refresh(ctx context.Context, l *loaded) error {
	q := c.store.Q()

	units, err := q.ListUnits(ctx, l.row.ID)
	if err != nil {
		return fmt.Errorf("read units: %w", err)
	}

	l.units = lo.KeyBy(units, func(u db.Unit) string { return u.Name })

	resources, err := q.ListResources(ctx, l.row.ID)
	if err != nil {
		return fmt.Errorf("read resources: %w", err)
	}

	l.resources = lo.KeyBy(resources, func(r db.Resource) string { return r.Name })

	if l.sources, err = q.ListSources(ctx, l.row.ID); err != nil {
		return fmt.Errorf("read sources: %w", err)
	}

	overrides, err := q.ListEnvOverrides(ctx, l.row.ID)
	if err != nil {
		return fmt.Errorf("read env overrides: %w", err)
	}

	clear(l.overrides)

	for _, o := range overrides {
		if l.overrides[o.Service] == nil {
			l.overrides[o.Service] = map[string]string{}
		}

		l.overrides[o.Service][o.Key] = o.Value
	}

	if l.remotes, err = readRemoteUses(ctx, q, l.row.ID, l.base); err != nil {
		return err
	}

	c.linkParts(ctx, l.row, l.sources, l.base, l.remotes)

	for name := range l.remotes {
		if l.away(name) {
			delete(l.units, name)
			delete(l.resources, name)
		}
	}

	if err = c.refreshShared(ctx, l); err != nil {
		return err
	}

	l.t = effective(l)

	return nil
}

// refreshShared re-reads the shared instances l's consumer uses, other than l itself.
func (c *Core) refreshShared(ctx context.Context, l *loaded) error {
	clear(l.shared)

	if l.consumer == "" {
		return nil
	}

	q := c.store.Q()

	instances, err := q.ListSharedOf(ctx, l.consumer)
	if err != nil {
		return fmt.Errorf("read shared instances: %w", err)
	}

	for _, inst := range instances {
		if inst.ID == l.row.ID {
			continue
		}

		units, unitErr := q.ListUnits(ctx, inst.ID)
		if unitErr != nil {
			return fmt.Errorf("read units of %s: %w", inst.ID, unitErr)
		}

		for _, u := range units {
			l.shared[u.Name] = sharedPart{instance: inst, unit: u, hasUnit: true}
		}

		resources, resErr := q.ListResources(ctx, inst.ID)
		if resErr != nil {
			return fmt.Errorf("read resources of %s: %w", inst.ID, resErr)
		}

		for _, r := range resources {
			p := l.shared[r.Name]
			p.instance, p.resource, p.isResource = inst, r, true
			l.shared[r.Name] = p
		}
	}

	return nil
}

// spec describes resource name of l for its provider.
func (l *loaded) spec(name string) contract.ResourceSpec {
	return l.specOf(l.row.ID, name, l.resources[name])
}

// specOf describes resource name, recorded as r for owner, for its provider.
func (l *loaded) specOf(owner, name string, r db.Resource) contract.ResourceSpec {
	tr := l.t.Resources[name]

	// Providers load a seed file themselves; a seed command runs in its service when that starts (seeds.go).
	seed := ""
	if tr.Seed.File != "" {
		seed = template.Path(l.row.TemplateDir, tr.Seed.File)
	}

	return contract.ResourceSpec{
		Owner: owner, Name: name, Kind: tr.Kind, Version: tr.Version, Image: tr.Image, Seed: seed, ReadonlyRole: tr.ReadonlyRole,
		Isolation: contract.Isolation(r.Isolation), Template: l.row.Template,
	}
}

func details(r db.Resource) map[string]string {
	d := map[string]string{}
	_ = json.Unmarshal([]byte(r.Details), &d)

	return d
}

// checkouts maps each repository of l to the checkout it runs from; false while a source has none, that is, before
// the workspace was first up.
func (l *loaded) checkouts() (map[string]string, bool) {
	paths := make(map[string]string, len(l.sources))

	for _, s := range l.sources {
		if s.Path == "" {
			return nil, false
		}

		paths[s.Repo] = s.Path
	}

	return paths, true
}

// serviceUnit is the unit that runs service name for l: its own, or a shared instance's.
func (l *loaded) serviceUnit(name string) (db.Unit, bool) {
	if u, ok := l.units[name]; ok {
		return u, true
	}

	p, ok := l.shared[name]

	return p.unit, ok && p.hasUnit
}

// resourceOf is resource name as l reaches it: its owner, record and server unit, its own or a shared instance's.
func (l *loaded) resourceOf(name string) (string, db.Resource, db.Unit, bool) {
	if r, ok := l.resources[name]; ok {
		return l.row.ID, r, l.units[name], true
	}

	p, ok := l.shared[name]

	return p.instance.ID, p.resource, p.unit, ok && p.isResource
}

// targets are every service and resource l runs or reaches through a shared instance, as references see them.
func (c *Core) targets(ctx context.Context, l *loaded) (map[string]env.Target, error) {
	out := map[string]env.Target{}

	for name, u := range l.remotes {
		if u.own {
			out[name] = linkTarget(name, u)

			continue
		}

		out[name] = env.Target{Kind: env.KindService, Remote: u.env()}
	}

	for name, s := range l.t.Services {
		u, ok := l.serviceUnit(name)
		if !ok || l.away(name) {
			continue
		}

		out[name] = c.serviceTarget(ctx, name, s, u)
	}

	for _, name := range slices.Sorted(maps.Keys(l.t.Resources)) {
		if l.away(name) {
			out[name] = env.Target{Kind: env.KindResource, Remote: l.remotes[name].env()}

			continue
		}

		owner, r, u, ok := l.resourceOf(name)
		if !ok {
			continue
		}

		provider, err := c.resource(r.Kind)
		if err != nil {
			return nil, err
		}

		spec, d := l.specOf(owner, name, r), details(r)
		t := env.Target{
			Kind: env.KindResource, Run: contract.RunContainer, Alias: name, Port: provider.DefaultPort(),
			HostPort: int(u.HostPort.Int64), Loopback: u.Loopback.String,
			Refs: func(a contract.Address) map[string]string { return provider.References(spec, d, a) },
		}

		if spec.Isolation == contract.Database {
			if t.Server, err = c.serverTarget(ctx, r, provider); err != nil {
				return nil, err
			}
		}

		out[name] = t
	}

	return out, nil
}

// serviceTarget is service name, which unit u runs as s says, as references see it.
func (c *Core) serviceTarget(ctx context.Context, name string, s template.Service, u db.Unit) env.Target {
	ports := map[int]int{}
	for _, pm := range c.publishedPorts(ctx, u.Owner, name, s) {
		ports[pm.Container] = pm.Host
	}

	return env.Target{
		Kind: env.KindService, Run: s.RunKind(), Alias: name, Port: s.Port, HostPort: int(u.HostPort.Int64),
		Loopback: u.Loopback.String, Attrs: s.Attrs, Ports: ports,
	}
}

// buildEnv resolves the env of service svc of l, with flags from this run's --env.
func (c *Core) buildEnv(
	ctx context.Context,
	l *loaded,
	svc string,
	flags map[string]string,
) ([]contract.EnvVar, error) {
	targets, err := c.targets(ctx, l)
	if err != nil {
		return nil, err
	}

	consumer := l.t.Services[svc].RunKind()

	hostAlias := ""
	if consumer == contract.RunContainer {
		engine, engErr := c.engine(l.units[svc].Engine)
		if engErr != nil {
			return nil, engErr
		}

		hostAlias = engine.HostAlias()
	}

	return env.Build(env.Input{
		Template: l.t, Service: svc, Consumer: consumer, HostAlias: hostAlias,
		Workspace: env.Workspace{Name: l.row.Name, Slug: l.row.Slug}, Targets: targets,
		Secret:    func(path string) (string, error) { return c.resolveSecret(ctx, path) },
		Overrides: l.overrides[svc], Flags: flags, CAFile: c.caFor(consumer),
		PublicURL:  func(name string) string { return c.publicURL(ctx, l, name) },
		PublicPort: func(name string) int { return c.publicPort(ctx, l, name) },
	})
}

// resolveSecret reads a secret from the store the machine settings name.
func (c *Core) resolveSecret(ctx context.Context, path string) (string, error) {
	store, err := c.secrets()
	if err != nil {
		return "", err
	}

	return store.Resolve(ctx, path)
}

// secrets returns the secret store the machine settings name.
func (c *Core) secrets() (contract.Secret, error) {
	name := c.settings.Secrets
	if name == "" {
		name = defaultSecrets
	}

	return provided[contract.Secret](c, "secret.", name, "secret store")
}

// Env implements [contract.Core].
func (c *Core) Env(ctx context.Context, name, svc string, reveal bool) ([]contract.EnvVar, error) {
	l, _, err := c.loadService(ctx, name, svc)
	if err != nil {
		return nil, err
	}

	vars, err := c.buildEnv(ctx, l, svc, nil)
	if err != nil {
		return nil, err
	}

	return env.Mask(vars, reveal), nil
}

// SetSecret implements [contract.Core].
func (c *Core) SetSecret(ctx context.Context, path, value string) error {
	if value == "" {
		return contract.Errorf(contract.Invalid, "secret %s: the value on stdin is empty", path)
	}

	store, err := c.secrets()
	if err != nil {
		return err
	}

	return store.Set(ctx, path, value)
}

// Secrets implements [contract.Core].
func (c *Core) Secrets(ctx context.Context) ([]string, error) {
	store, err := c.secrets()
	if err != nil {
		return nil, err
	}

	return store.List(ctx)
}
