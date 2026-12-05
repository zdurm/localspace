package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/samber/do/v2"
	"github.com/samber/lo"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/ref"
	"github.com/sanlilab/localspace/internal/core/source"
	"github.com/sanlilab/localspace/internal/core/state"
	"github.com/sanlilab/localspace/internal/core/state/db"
	"github.com/sanlilab/localspace/internal/core/template"
)

const (
	idBytes         = 4
	reservedSlug    = "shared"
	kindService     = "service"
	kindResource    = "resource"
	kindRemote      = "remote"
	defaultEngineC  = "docker"
	defaultEngineP  = "native"
	defaultSecrets  = "file"
	servicesJoinSep = ","
)

var (
	namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	slugPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// checkName validates a workspace name and returns its slug.
func checkName(name string) (string, error) {
	if !namePattern.MatchString(name) {
		return "", contract.Errorf(contract.Invalid,
			"%q is not a workspace name: use letters, digits, '.', '_' and '-', starting with a letter or digit", name)
	}

	slug := strings.NewReplacer(".", "-", "_", "-").Replace(strings.ToLower(name))
	if !slugPattern.MatchString(slug) {
		return "", contract.Errorf(contract.Invalid,
			"workspace name %q becomes %q in host names, which must start and end with a letter or digit", name, slug)
	}

	if slug == reservedSlug {
		return "", contract.Errorf(contract.Invalid, "%q is reserved for shared instances", name)
	}

	return slug, nil
}

func newID() (string, error) {
	b := make([]byte, idBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate an ID: %w", err)
	}

	return hex.EncodeToString(b), nil
}

func now() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// templateError turns a template's problems into one error that lists them, as `lo template validate` would.
func templateError(r contract.TemplateReport) error {
	lines := lo.Map(r.Problems, func(p contract.Problem, _ int) string { return p.At(r.File) + ": " + p.Message })

	return contract.Errorf(contract.Invalid, "%w:\n%s", r.Failure(), strings.Join(lines, "\n"))
}

// loadTemplate reads a template and refuses one with problems.
func (c *Core) loadTemplate(dir, file string, mode template.Mode) (template.Template, error) {
	t, report, err := template.Load(dir, file, mode, c.kinds())
	if err != nil {
		return t, err
	}

	if len(report.Problems) > 0 {
		return t, templateError(report)
	}

	return t, nil
}

// New implements [contract.Core].
func (c *Core) New(ctx context.Context, r contract.NewRequest) (contract.Workspace, error) {
	slug, err := checkName(r.Name)
	if err != nil {
		return contract.Workspace{}, err
	}

	if err = c.checkFree(ctx, c.store.Q(), r.Name, slug); err != nil {
		return contract.Workspace{}, err
	}

	dir, err := c.findTemplate(r.Template)
	if err != nil {
		return contract.Workspace{}, err
	}

	file := filepath.Join(dir, template.FileName)

	t, err := c.loadTemplate(dir, file, template.TemplateMode)
	if err != nil {
		return contract.Workspace{}, err
	}

	if err = c.approveDomains(r.Template, t, r.AllowDomains); err != nil {
		return contract.Workspace{}, err
	}

	if err = checkOverrides(t, r.Isolation, r.Env); err != nil {
		return contract.Workspace{}, err
	}

	placed, err := placeRequest(t, r.Picks, r.Own)
	if err != nil {
		return contract.Workspace{}, err
	}

	shared, err := sharingSet(t, r)
	if err != nil {
		return contract.Workspace{}, err
	}

	if err = checkPlacement(t, placed, r.Attrs, shared); err != nil {
		return contract.Workspace{}, err
	}

	if err = c.checkPins(ctx, r.Name, placed); err != nil {
		return contract.Workspace{}, err
	}

	if err = checkIgnored(placed, r.Env, r.Isolation); err != nil {
		return contract.Workspace{}, err
	}

	sources, err := source.Resolve(ctx, subset(t, runningHere(t, placed), nil), placed.refs, r.Match)
	if err != nil {
		return contract.Workspace{}, err
	}

	ws, err := c.create(ctx, creation{
		name: r.Name, slug: slug, template: r.Template, dir: dir, file: file, mode: contract.ModeTemplate,
		t: t, sources: sources, isolation: r.Isolation, env: r.Env, shared: shared,
		remote: placed.remote, attrs: r.Attrs,
	})
	if err != nil {
		return ws, err
	}

	// A running DNS server learns the workspace's host names now, not at its first start.
	if err = c.refreshDNSNames(ctx); err != nil {
		return ws, contract.Errorf(
			contract.Unavailable,
			"workspace %s is created, but its DNS names are not: %w",
			ws.Name,
			err,
		)
	}

	return ws, nil
}

func checkOverrides(
	t template.Template,
	isolation map[string]contract.Isolation,
	env map[string]map[string]string,
) error {
	for res, iso := range isolation {
		if _, ok := t.Resources[res]; !ok {
			return contract.Errorf(contract.Invalid, "--isolation %s: the template has no resource %s", res, res)
		}

		if iso != contract.Instance && iso != contract.Database {
			return contract.Errorf(contract.Invalid, "--isolation %s=%s: use instance or database", res, iso)
		}
	}

	for svc := range env {
		if _, ok := t.Services[svc]; !ok {
			return contract.Errorf(contract.Invalid, "--env %s: the template has no service %s", svc, svc)
		}
	}

	return nil
}

// checkFree refuses a name or slug another workspace has.
func (c *Core) checkFree(ctx context.Context, q *db.Queries, name, slug string) error {
	if _, err := q.GetWorkspaceByName(ctx, name); err == nil {
		return contract.Errorf(contract.Conflict, "workspace %s exists", name)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read workspaces: %w", err)
	}

	other, err := q.GetWorkspaceBySlug(ctx, slug)
	if err == nil {
		return contract.Errorf(contract.Conflict, "workspace %s has the same slug %s", other.Name, slug)
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read workspaces: %w", err)
	}

	return nil
}

// creation is everything a new workspace records.
type creation struct {
	name, slug, template, dir, file, mode string
	t                                     template.Template
	sources                               []contract.Source
	isolation                             map[string]contract.Isolation
	env                                   map[string]map[string]string
	// shared are the services the workspace uses shared instances of; sharedIDs are those instances.
	shared    []string
	sharedIDs []string
	// remote are the services and resources that run elsewhere, and attrs the attributes the workspace gives their
	// remotes.
	remote map[string]remoteChoice
	attrs  map[string]map[string]string
}

func (c *Core) create(ctx context.Context, cr creation) (contract.Workspace, error) {
	own := cr.t

	if len(cr.shared) > 0 || len(cr.remote) > 0 {
		services, resources, owned := split(cr.t, cr.shared)
		own = subset(cr.t, withoutRemote(services, cr.remote), withoutRemote(resources, cr.remote))

		for _, svc := range cr.shared {
			src, _ := sourceFor(cr.sources, cr.t, svc)

			id, err := c.ensureShared(ctx, cr, svc, owned[svc], src)
			if err != nil {
				return contract.Workspace{}, err
			}

			cr.sharedIDs = append(cr.sharedIDs, id)
		}

		cr.sources = withoutServices(cr.sources, cr.shared)
	}

	plan, err := c.planUnits(ctx, own, sourceFiles(ctx, cr.t, cr.sources), cr.isolation)
	if err != nil {
		return contract.Workspace{}, err
	}

	if err = c.store.Tx(ctx, func(q *db.Queries) error { return c.record(ctx, q, cr, plan) }); err != nil {
		return contract.Workspace{}, err
	}

	return c.Get(ctx, cr.name)
}

// withoutServices drops services from sources, and sources left without any.
func withoutServices(sources []contract.Source, services []string) []contract.Source {
	var out []contract.Source

	for _, s := range sources {
		s.Services = slices.DeleteFunc(slices.Clone(s.Services), func(svc string) bool {
			return slices.Contains(services, svc)
		})

		if len(s.Services) > 0 {
			out = append(out, s)
		}
	}

	return out
}

// record inserts every row of a new workspace.
func (c *Core) record(ctx context.Context, q *db.Queries, cr creation, plan unitPlan) error {
	if err := c.checkFree(ctx, q, cr.name, cr.slug); err != nil {
		return err
	}

	id, err := c.freeID(ctx, q)
	if err != nil {
		return err
	}

	ts := now()
	if err = q.InsertWorkspace(ctx, db.InsertWorkspaceParams{
		ID: id, Name: cr.name, Slug: cr.slug, Template: cr.template, TemplateDir: cr.dir,
		TemplateFile: cr.file, Mode: cr.mode, Status: contract.StatusCreated, CreatedAt: ts, UpdatedAt: ts,
	}); err != nil {
		return fmt.Errorf("record workspace %s: %w", cr.name, err)
	}

	if err = insertSources(ctx, q, id, cr); err != nil {
		return err
	}

	if err = plan.insert(ctx, q, id); err != nil {
		return err
	}

	if err = insertOverrides(ctx, q, id, cr.env); err != nil {
		return err
	}

	if err = recordRemotes(ctx, q, id, cr.remote, cr.attrs); err != nil {
		return err
	}

	for _, sharedID := range cr.sharedIDs {
		if err = q.InsertSharedUser(ctx, db.InsertSharedUserParams{SharedID: sharedID, WorkspaceID: id}); err != nil {
			return fmt.Errorf("record use of %s: %w", sharedID, err)
		}
	}

	_, err = insertEvent(ctx, q, id, contract.EventWorkspaceCreated, "", "workspace "+cr.name+" created")

	return err
}

func insertOverrides(ctx context.Context, q *db.Queries, id string, env map[string]map[string]string) error {
	for _, svc := range slices.Sorted(maps.Keys(env)) {
		for _, key := range slices.Sorted(maps.Keys(env[svc])) {
			if err := q.InsertEnvOverride(ctx, db.InsertEnvOverrideParams{
				WorkspaceID: id, Service: svc, Key: key, Value: env[svc][key],
			}); err != nil {
				return fmt.Errorf("record env override: %w", err)
			}
		}
	}

	return nil
}

func (c *Core) freeID(ctx context.Context, q *db.Queries) (string, error) {
	for {
		id, err := newID()
		if err != nil {
			return "", err
		}

		if _, err = q.GetWorkspaceByID(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return id, nil
		} else if err != nil {
			return "", fmt.Errorf("read workspaces: %w", err)
		}
	}
}

func insertSources(ctx context.Context, q *db.Queries, owner string, cr creation) error {
	for _, s := range cr.sources {
		repoDir := cr.t.RepoDir(s.Repo)
		if cr.mode == contract.ModeWorktree {
			repoDir = s.Worktree
		}

		if err := q.InsertSource(ctx, db.InsertSourceParams{
			Owner: owner, Repo: s.Repo, Services: strings.Join(s.Services, servicesJoinSep), Ref: s.Ref,
			ChosenBy: string(s.ChosenBy), Location: string(s.Location), Worktree: s.Worktree, CommitSha: s.Commit,
			RepoDir: repoDir,
		}); err != nil {
			return fmt.Errorf("record source %s: %w", s.Repo, err)
		}
	}

	return nil
}

// unitPlan is the units and resources a template gives an owner, with their engines and isolation pinned.
type unitPlan struct {
	units     []db.InsertUnitParams
	resources []db.InsertResourceParams
	pins      map[contract.RunKind][2]string // engine and endpoint per run kind, asked once
}

func (p unitPlan) insert(ctx context.Context, q *db.Queries, owner string) error {
	for _, u := range p.units {
		u.Owner = owner
		if err := q.InsertUnit(ctx, u); err != nil {
			return fmt.Errorf("record unit %s: %w", u.Name, err)
		}
	}

	for _, r := range p.resources {
		r.Owner = owner
		if err := q.InsertResource(ctx, r); err != nil {
			return fmt.Errorf("record resource %s: %w", r.Name, err)
		}
	}

	return nil
}

// planUnits pins the engine of every service and container-backed resource, and the isolation and server of every
// resource, from the machine settings and the workspace's --isolation choices, and fixes how each
// service runs from what files finds in its source. A resource gets a unit unless it is a database
// on the user's own server, which needs no engine.
func (c *Core) planUnits(
	ctx context.Context,
	t template.Template,
	files filesFn,
	isolation map[string]contract.Isolation,
) (unitPlan, error) {
	plan := unitPlan{pins: make(map[contract.RunKind][2]string)}

	for _, name := range slices.Sorted(maps.Keys(t.Services)) {
		u, err := c.planService(ctx, plan.pins, name, t.Services[name], files(name))
		if err != nil {
			return plan, err
		}

		plan.units = append(plan.units, u)
	}

	for _, name := range slices.Sorted(maps.Keys(t.Resources)) {
		if err := c.planResource(ctx, &plan, name, t.Resources[name], isolation[name]); err != nil {
			return plan, err
		}
	}

	return plan, nil
}

// pin is pinEngine, asked once per run kind.
func (c *Core) pin(ctx context.Context, pins map[contract.RunKind][2]string, kind contract.RunKind) (
	string, string, error,
) {
	if p, ok := pins[kind]; ok {
		return p[0], p[1], nil
	}

	pe, err := c.pinEngine(ctx, kind)
	if err != nil {
		return "", "", err
	}

	pins[kind] = [2]string{pe.name, pe.endpoint}

	return pe.name, pe.endpoint, nil
}

// planResource pins a resource's isolation and server, and the engine of its unit.
func (c *Core) planResource(
	ctx context.Context,
	plan *unitPlan,
	name string,
	r template.Resource,
	iso contract.Isolation,
) error {
	provider, err := c.resource(r.Kind)
	if err != nil {
		return err
	}

	if iso == "" {
		iso = c.defaultIsolation(r.Kind)
	}

	if !slices.Contains(provider.Isolations(), iso) {
		return contract.Errorf(contract.Invalid, "resource %s: %s does not support %s isolation", name, r.Kind, iso)
	}
	if r.Image != "" && iso != contract.Instance {
		return contract.Errorf(contract.Invalid, "resource %s: image requires instance isolation", name)
	}

	server := ""
	if iso == contract.Database {
		server = c.settings.Resources[r.Kind].Server
	}

	plan.resources = append(plan.resources, db.InsertResourceParams{
		Name: name, Kind: r.Kind, Version: int64(r.Version), Isolation: string(iso), Server: server,
		Provider: "resource." + r.Kind, Status: contract.UnitStopped,
	})

	if iso == contract.Database && server != "" {
		return nil
	}

	engine, endpoint, err := c.pin(ctx, plan.pins, contract.RunContainer)
	if err != nil {
		return err
	}

	plan.units = append(plan.units, db.InsertUnitParams{
		Name: name, Kind: kindResource, Run: string(contract.RunContainer), Engine: engine,
		Endpoint: endpoint, Status: contract.UnitStopped,
	})

	return nil
}

// pinnedEngine is an engine the machine settings chose, with the name and endpoint that state records for it.
type pinnedEngine struct {
	engine         contract.Engine
	name, endpoint string
}

// pinEngine returns the engine the machine settings choose for kind, with its current endpoint, refusing an engine
// that is not installed or does not run kind.
func (c *Core) pinEngine(ctx context.Context, kind contract.RunKind) (pinnedEngine, error) {
	name := c.settings.Engines.Container
	if kind == contract.RunProcess {
		name = c.settings.Engines.Process
	}

	if name == "" {
		name = defaultEngineC
		if kind == contract.RunProcess {
			name = defaultEngineP
		}
	}

	engine, err := c.engine(name)
	if err != nil {
		return pinnedEngine{}, err
	}

	if !slices.Contains(engine.Runs(), kind) {
		return pinnedEngine{}, contract.Errorf(contract.Invalid, "engine %s does not run %s services", name, kind)
	}

	endpoint, err := engine.Endpoint(ctx)
	if err != nil {
		return pinnedEngine{}, contract.Errorf(contract.Unavailable, "engine %s: %w", name, err)
	}

	return pinnedEngine{engine: engine, name: name, endpoint: endpoint}, nil
}

// engine returns the engine called name.
func (c *Core) engine(name string) (contract.Engine, error) {
	return provided[contract.Engine](c, "engine.", name, "engine")
}

// resource returns the provider of a resource kind.
func (c *Core) resource(kind string) (contract.Resource, error) {
	return provided[contract.Resource](c, "resource.", kind, "resource provider for")
}

// provided returns the service the kernel provides as prefix+name, such as engine.docker; what names it in the
// error that lists the installed ones when there is none.
func provided[T any](c *Core, prefix, name, what string) (T, error) {
	v, err := do.InvokeNamed[T](c.i, prefix+name)
	if err != nil {
		var none T

		return none, contract.Errorf(contract.Invalid, "no %s %s; installed: %s",
			what, name, strings.Join(c.installed(prefix), ", "))
	}

	return v, nil
}

// installed lists the provided services whose names start with prefix, without it.
func (c *Core) installed(prefix string) []string {
	var names []string

	for _, s := range c.i.ListProvidedServices() {
		if name, ok := strings.CutPrefix(s.Service, prefix); ok {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	if len(names) == 0 {
		return []string{"none"}
	}

	return names
}

// kinds are the installed resource providers, built in or from plugins, as the template checker sees them.
func (c *Core) kinds() template.Kinds { return resourceKinds{c: c} }

type resourceKinds struct{ c *Core }

// Attributes implements [template.Kinds]. Only a kind a template names is asked, so a plugin's process starts only
// for a template that uses its kind.
func (k resourceKinds) Attributes(kind string) ([]string, bool) {
	if kind == "" {
		return nil, false
	}

	r, err := k.c.resource(kind)
	if err != nil {
		return nil, false
	}

	return r.Attributes(), true
}

// Names implements [template.Kinds].
func (k resourceKinds) Names() []string { return k.c.installed("resource.") }

// insertEvent appends an event in the transaction of the change it describes.
func insertEvent(ctx context.Context, q *db.Queries, owner, typ, unit, msg string) (contract.Event, error) {
	at := time.Now().UTC()

	seq, err := q.InsertEvent(ctx, db.InsertEventParams{
		At: at.Format(time.RFC3339Nano), Owner: owner, Type: typ, Unit: unit, Message: msg,
	})
	if err != nil {
		return contract.Event{}, fmt.Errorf("record event %s: %w", typ, err)
	}

	return contract.Event{Seq: seq, At: at, Owner: owner, Type: typ, Unit: unit, Message: msg}, nil
}

// List implements [contract.Core].
func (c *Core) List(ctx context.Context) ([]contract.Workspace, error) {
	rows, err := c.store.Q().ListWorkspaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("read workspaces: %w", err)
	}

	out := make([]contract.Workspace, 0, len(rows))

	for _, listed := range rows {
		row, viewErr := c.reconcile(ctx, listed)
		if viewErr != nil {
			return nil, viewErr
		}

		ws, viewErr := c.view(ctx, row)
		if viewErr != nil {
			return nil, viewErr
		}

		out = append(out, ws)
	}

	return out, nil
}

// Get implements [contract.Core].
func (c *Core) Get(ctx context.Context, name string) (contract.Workspace, error) {
	row, err := c.workspaceRow(ctx, name)
	if err != nil {
		return contract.Workspace{}, err
	}

	if row, err = c.reconcile(ctx, row); err != nil {
		return contract.Workspace{}, err
	}

	return c.view(ctx, row)
}

func (c *Core) workspaceRow(ctx context.Context, name string) (db.Workspace, error) {
	row, err := c.store.Q().GetWorkspaceByName(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return row, contract.Errorf(contract.NotFound, "no workspace %s", name)
	}

	if err != nil {
		return row, fmt.Errorf("read workspace %s: %w", name, err)
	}

	return row, nil
}

// view builds the contract value of a workspace from state.
func (c *Core) view(ctx context.Context, row db.Workspace) (contract.Workspace, error) {
	q := c.store.Q()
	ws := contract.Workspace{
		ID: row.ID, Name: row.Name, Slug: row.Slug, Template: row.Template, Mode: row.Mode, Status: row.Status,
		Sources: []contract.Source{}, Services: []contract.ServiceState{}, Resources: []contract.ResourceState{},
		External: []contract.RemoteUnit{},
	}

	sources, err := q.ListSources(ctx, row.ID)
	if err != nil {
		return ws, fmt.Errorf("read sources of %s: %w", row.Name, err)
	}

	repoOf := map[string]string{}

	for _, s := range sources {
		cs := sourceOf(s)
		cs.Remote = c.remote(ctx, s.RepoDir)
		for _, svc := range cs.Services {
			repoOf[svc] = s.Repo
		}

		ws.Sources = append(ws.Sources, cs)
	}

	units, err := q.ListUnits(ctx, row.ID)
	if err != nil {
		return ws, fmt.Errorf("read units of %s: %w", row.Name, err)
	}

	unitByName := map[string]db.Unit{}
	// The template as it is now names each service's image and public URL; a template that no longer loads names
	// none, and the workspace still lists what its state holds.
	var (
		urls map[string]publicAddr
		uses map[string]remoteUse
	)

	t, terr := c.loadTemplate(row.TemplateDir, row.TemplateFile, modeOf(row))
	if terr == nil {
		urls = c.rowAddresses(ctx, row, t, units)
		// A workspace on a remote its template no longer lists shows without it; lo up says why it cannot run.
		uses, _ = readRemoteUses(ctx, q, row.ID, t)
		c.linkParts(ctx, row, sources, t, uses)
	}

	// What a unit that runs elsewhere kept in state is not shown; the remote is, below.
	units = slices.DeleteFunc(units, func(u db.Unit) bool { return isAway(uses, u.Name) })

	for _, u := range units {
		unitByName[u.Name] = u
		if u.Kind != kindService {
			continue
		}

		s := serviceState(t, u)
		s.Repo = repoOf[u.Name]
		s.PublicURL, s.NextURL = urls[u.Name].Public, urls[u.Name].Next
		ws.Services = append(ws.Services, s)
	}

	resources, err := q.ListResources(ctx, row.ID)
	if err != nil {
		return ws, fmt.Errorf("read resources of %s: %w", row.Name, err)
	}

	resources = slices.DeleteFunc(resources, func(r db.Resource) bool { return isAway(uses, r.Name) })

	for _, r := range resources {
		ws.Resources = append(ws.Resources, resourceViewOf(t, r, unitByName))
	}

	awayServices, awayResources, topRemotes := c.remoteViews(ctx, row, t, uses)

	ws.Services = sortedByName(
		append(ws.Services, awayServices...),
		func(s contract.ServiceState) string { return s.Name },
	)
	ws.Resources = sortedByName(append(ws.Resources, awayResources...),
		func(r contract.ResourceState) string { return r.Name })
	ws.External = append([]contract.RemoteUnit{}, topRemotes...)
	c.markRestarts(ctx, row, uses, &ws)
	c.addUsers(ctx, row, &ws)

	shared, sharedRes, err := c.sharedStates(ctx, row)
	if err != nil {
		return ws, err
	}

	ws.Services = append(ws.Services, shared...)
	ws.Resources = append(ws.Resources, sharedRes...)

	return ws, nil
}

// resourceViewOf is resource r as a view shows it: as recorded, with what its server unit, when it has one, says.
func resourceViewOf(t template.Template, r db.Resource, units map[string]db.Unit) contract.ResourceState {
	rs := resourceState(t, r)

	if u, ok := units[r.Name]; ok {
		rs.HostPort, rs.StartedAt = int(u.HostPort.Int64), startedAt(u)

		// A resource whose server lo is stopping or restarting reads so, not the state it was provisioned in.
		if u.Status == contract.UnitStopping || u.Status == contract.UnitRestarting {
			rs.Status = u.Status
		}
	}

	return rs
}

// serviceState is the state of the service unit u runs; the caller adds its repository and URLs.
func serviceState(t template.Template, u db.Unit) contract.ServiceState {
	return contract.ServiceState{
		Name: u.Name, Image: t.Services[u.Name].Image, Run: contract.RunKind(u.Run), Engine: u.Engine,
		Status: u.Status, HostPort: int(u.HostPort.Int64), Framework: u.Framework, Command: u.Command, Setup: u.Setup,
		StartedAt: startedAt(u), Uses: resourceUses(t, u.Name), Refers: serviceRefers(t, u.Name),
	}
}

// resourceState is the state of resource r as recorded; the caller adds what its unit says.
func resourceState(t template.Template, r db.Resource) contract.ResourceState {
	return contract.ResourceState{
		Name: r.Name, Kind: r.Kind, Isolation: contract.Isolation(r.Isolation), Status: r.Status,
		Version: int(r.Version), Server: r.Server, MountedBy: mountsOf(t, r.Name),
	}
}

// servicesOf lists the services that run from the repository source s records.
func servicesOf(s db.Source) []string {
	return strings.Split(s.Services, servicesJoinSep)
}

func sourceOf(s db.Source) contract.Source {
	return contract.Source{
		Repo: s.Repo, Services: servicesOf(s), Ref: s.Ref,
		ChosenBy: contract.ChosenBy(s.ChosenBy), Location: contract.Location(s.Location), Worktree: s.Worktree,
		Commit: s.CommitSha, Path: s.Path, Owned: s.Owned != 0,
	}
}

// Remove implements [contract.Core].
func (c *Core) Remove(ctx context.Context, name string, force bool) (contract.Removal, error) {
	row, err := c.workspaceRow(ctx, name)
	if err != nil {
		return contract.Removal{}, err
	}

	unlock, err := state.Lock(ctx, c.home, row.ID)
	if err != nil {
		return contract.Removal{}, err
	}
	defer unlock()

	if !force {
		if err = c.checkUnsaved(ctx, row.ID, "workspace "+name); err != nil {
			return contract.Removal{}, err
		}

		if err = c.checkUsers(ctx, row, nil); err != nil {
			return contract.Removal{}, err
		}
	}

	c.recordBeforeRemove(ctx, row)

	removal := contract.Removal{Workspace: name, RemovedWorktrees: []string{}, DroppedResources: []string{}}

	if err = c.dropCheckouts(ctx, row.ID); err != nil {
		return removal, err
	}

	if removal.DroppedResources, err = c.removeUnits(ctx, row); err != nil {
		return removal, err
	}

	if err = c.stopUnusedShared(ctx, row); err != nil {
		return removal, err
	}

	if removal.RemovedWorktrees, err = c.removeWorktrees(ctx, row.ID, force); err != nil {
		return removal, err
	}

	if err = c.store.Tx(ctx, func(q *db.Queries) error { return forget(ctx, q, row) }); err != nil {
		return removal, err
	}

	return removal, c.applyRoutes(ctx)
}

// forget deletes every row of a workspace; its events stay as the audit log.
func forget(ctx context.Context, q *db.Queries, row db.Workspace) error {
	for _, del := range []func(context.Context, string) error{
		q.DeleteUnits, q.DeleteResources, q.DeleteSources, q.DeletePortsByOwner, q.DeleteWorkspace,
	} {
		if err := del(ctx, row.ID); err != nil {
			return fmt.Errorf("forget workspace %s: %w", row.Name, err)
		}
	}

	_, err := insertEvent(ctx, q, row.ID, contract.EventWorkspaceRemoved, "", "workspace "+row.Name+" removed")

	return err
}

// mountsOf lists the services of t that mount resource res, sorted by service; nil for anything but a volume.
func mountsOf(t template.Template, res string) []contract.VolumeMount {
	var out []contract.VolumeMount

	for _, name := range slices.Sorted(maps.Keys(t.Services)) {
		if p, ok := t.Services[name].Mounts[res]; ok {
			out = append(out, contract.VolumeMount{Service: name, Path: p})
		}
	}

	return out
}

// envReads lists, by the name each refers to, the attributes that the env of service s reads and the variables that
// read them. A value that does not scan was reported when the template loaded.
func envReads(s template.Service) map[string][]contract.UsedVar {
	reads := map[string][]contract.UsedVar{}

	for _, key := range slices.Sorted(maps.Keys(s.Env)) {
		refs, _ := ref.Scan(s.Env[key])
		for _, r := range refs {
			if r.Kind == ref.Attr {
				reads[r.Name] = append(reads[r.Name], contract.UsedVar{Name: key, Attr: r.Attr})
			}
		}
	}

	return reads
}

// resourceUses lists the resources of t that service name reaches, by resource: the env variables whose values
// refer to each, and where it mounts a volume.
func resourceUses(t template.Template, name string) []contract.ResourceUse {
	s := t.Services[name]
	byRes := map[string]*contract.ResourceUse{}
	use := func(res string) *contract.ResourceUse {
		if byRes[res] == nil {
			byRes[res] = &contract.ResourceUse{Resource: res}
		}

		return byRes[res]
	}

	for target, vars := range envReads(s) {
		if _, isResource := t.Resources[target]; isResource {
			use(target).Vars = vars
		}
	}

	for res, p := range s.Mounts {
		use(res).Mount = p
	}

	return lo.Map(slices.Sorted(maps.Keys(byRes)), func(res string, _ int) contract.ResourceUse { return *byRes[res] })
}

// serviceRefers lists the other services of t, and its remotes that have no local counterpart, that service name
// refers to, by name: the env variables whose values refer to each, and whether the template says it depends on it.
func serviceRefers(t template.Template, name string) []contract.ServiceUse {
	s := t.Services[name]
	byService := map[string]*contract.ServiceUse{}
	refer := func(target string) *contract.ServiceUse {
		if byService[target] == nil {
			byService[target] = &contract.ServiceUse{Service: target}
		}

		return byService[target]
	}

	for target, vars := range envReads(s) {
		if refers(t, name, target) {
			refer(target).Vars = vars
		}
	}

	for _, target := range s.DependsOn {
		if refers(t, name, target) {
			refer(target).DependsOn = true
		}
	}

	return lo.Map(slices.Sorted(maps.Keys(byService)), func(target string, _ int) contract.ServiceUse {
		return *byService[target]
	})
}

// refers reports whether target is something service name may refer to besides a resource: another service, or a
// remote that has no local counterpart.
func refers(t template.Template, name, target string) bool {
	_, isService := t.Services[target]
	_, isRemote := t.External[target]

	return (isService || isRemote) && target != name
}
