package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/ref"
	"github.com/sanlilab/localspace/internal/core/state"
	"github.com/sanlilab/localspace/internal/core/state/db"
	"github.com/sanlilab/localspace/internal/core/template"
)

const (
	sharedPrefix = "s-"
	refSlugMax   = 40
)

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// refSlug turns a ref into a host label: lowercase, runs of anything else as one dash, at most 40 characters.
func refSlug(ref string) string {
	s := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(ref), "-"), "-")
	if len(s) > refSlugMax {
		s = strings.TrimRight(s[:refSlugMax], "-")
	}

	return s
}

// sharedHost is the proxy host of a shared instance's service: the service and ref as the service part, shared as
// the workspace part.
func sharedHost(set config.ProxySettings, service, ref string) string {
	return hostName(set, service+"-"+refSlug(ref), reservedSlug)
}

// hostOf is the proxy host of service name as l sees it: the service's own host when its template gives one.
func hostOf(set config.ProxySettings, l *loaded, name string) string {
	if rootService(set, l, name) {
		return set.Domain
	}
	if p, ok := l.shared[name]; ok {
		return sharedHost(set, name, p.instance.Ref)
	}

	if l.instance != nil {
		return sharedHost(set, name, l.instance.Ref)
	}

	if h := l.t.Services[name].HostFor(name, l.row.Slug); h != "" {
		return h
	}

	return hostName(set, name, l.row.Slug)
}

// sharingSet is the services a new workspace shares: those named by --share, which the template must mark
// shareable, and those it marks shared that the workspace neither owns with --own nor gives a ref of its own.
func sharingSet(t template.Template, r contract.NewRequest) ([]string, error) {
	set := map[string]bool{}

	for _, s := range r.Share {
		svc, ok := t.Services[s]
		if !ok {
			return nil, contract.Errorf(contract.Invalid, "--share %s: the template has no service %s", s, s)
		}

		if !svc.CanShare() {
			return nil, contract.Errorf(contract.Invalid,
				"--share %s: the template does not mark %s shareable; its author sets shareable: true once it "+
					"depends on nothing a workspace owns", s, s)
		}

		set[s] = true
	}

	for _, s := range r.Own {
		if _, ok := t.Services[s]; !ok {
			return nil, contract.Errorf(contract.Invalid, "--own %s: the template has no service %s", s, s)
		}

		if set[s] {
			return nil, contract.Errorf(contract.Invalid, "%s is in both --share and --own", s)
		}
	}

	for name, s := range t.Services {
		_, pickedService := r.Picks[name]
		_, pickedRepo := r.Picks[s.Repo]

		if s.Shared && !slices.Contains(r.Own, name) && !pickedService && !pickedRepo {
			set[name] = true
		}
	}

	shared := slices.Sorted(maps.Keys(set))

	return shared, checkShareable(t, shared)
}

// usesOf maps every resource to the services that reference or mount it.
func usesOf(t template.Template) map[string][]string {
	uses := map[string][]string{}

	for _, name := range slices.Sorted(maps.Keys(t.Services)) {
		for _, res := range t.ResourcesOf(name) {
			uses[res] = append(uses[res], name)
		}
	}

	return uses
}

// checkShareable refuses a shared service that refers to anything per workspace.
func checkShareable(t template.Template, shared []string) error {
	uses := usesOf(t)

	for _, name := range shared {
		s := t.Services[name]

		if s.Host != "" {
			return contract.Errorf(contract.Invalid,
				"%s cannot be shared: it has its own host, and a shared instance has one name for all workspaces", name)
		}

		for _, key := range slices.Sorted(maps.Keys(s.Env)) {
			refs, _ := ref.Scan(s.Env[key])

			for _, r := range refs {
				if msg := shareProblem(t, shared, uses, name, r); msg != "" {
					return contract.Errorf(contract.Invalid, "%s cannot be shared: %s %s %s", name, key, r.Raw, msg)
				}
			}
		}

		for res := range s.Mounts {
			if msg := resourceShareProblem(shared, uses, name, res); msg != "" {
				return contract.Errorf(contract.Invalid, "%s cannot be shared: mount %s %s", name, res, msg)
			}
		}
	}

	return nil
}

func shareProblem(t template.Template, shared []string, uses map[string][]string, name string, r ref.Ref) string {
	switch r.Kind {
	case ref.Workspace:
		return "differs per workspace"
	case ref.Attr:
		if _, isService := t.Services[r.Name]; isService && !slices.Contains(shared, r.Name) {
			return "names " + r.Name + ", which is not shared"
		}

		if _, isResource := t.Resources[r.Name]; isResource {
			return resourceShareProblem(shared, uses, name, r.Name)
		}
	}

	return ""
}

func resourceShareProblem(shared []string, uses map[string][]string, name, res string) string {
	for _, user := range uses[res] {
		if user == name {
			continue
		}

		if slices.Contains(shared, user) {
			return "uses " + res + ", which shared service " + user + " uses too"
		}

		return "uses " + res + ", which " + user + " uses in each workspace"
	}

	return ""
}

// subset is t restricted to services and the resources they own.
func subset(t template.Template, services []string, resources []string) template.Template {
	out := t
	out.Services = lo.SliceToMap(services, func(s string) (string, template.Service) { return s, t.Services[s] })
	out.Resources = lo.SliceToMap(resources, func(r string) (string, template.Resource) { return r, t.Resources[r] })

	return out
}

// split divides a template between the workspace and its shared services: the services and resources the workspace
// runs itself, and the resources each shared service owns.
func split(t template.Template, shared []string) ([]string, []string, map[string][]string) {
	uses := usesOf(t)
	owned := map[string][]string{}
	sharedRes := map[string]bool{}

	for res, users := range uses {
		if len(users) == 1 && slices.Contains(shared, users[0]) {
			owned[users[0]] = append(owned[users[0]], res)
			sharedRes[res] = true
		}
	}

	var services, resources []string

	for name := range t.Services {
		if !slices.Contains(shared, name) {
			services = append(services, name)
		}
	}

	for name := range t.Resources {
		if !sharedRes[name] {
			resources = append(resources, name)
		}
	}

	slices.Sort(services)
	slices.Sort(resources)

	return services, resources, owned
}

// ensureShared returns the shared instance of service at the source s resolved, recording it with its source,
// units and resources when it is new.
func (c *Core) ensureShared(
	ctx context.Context,
	cr creation,
	service string,
	resources []string,
	s contract.Source,
) (string, error) {
	q := c.store.Q()

	inst, err := q.GetSharedInstance(
		ctx,
		db.GetSharedInstanceParams{Template: cr.template, Service: service, Ref: s.Ref},
	)
	if err == nil {
		return inst.ID, nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read shared instances: %w", err)
	}

	plan, err := c.planUnits(ctx, subset(cr.t, []string{service}, resources),
		sourceFiles(ctx, cr.t, []contract.Source{s}), cr.isolation)
	if err != nil {
		return "", err
	}

	id, err := newID()
	if err != nil {
		return "", err
	}

	id = sharedPrefix + id
	s.Services = []string{service}

	err = c.store.Tx(ctx, func(q *db.Queries) error {
		if insertErr := q.InsertSharedInstance(ctx, db.InsertSharedInstanceParams{
			ID: id, Template: cr.template, Service: service, Ref: s.Ref, Status: contract.StatusCreated,
		}); insertErr != nil {
			return fmt.Errorf("record shared instance %s@%s: %w", service, s.Ref, insertErr)
		}

		if s.Repo == "" {
			return plan.insert(ctx, q, id) // an image service has no source
		}

		if insertErr := insertSources(ctx, q, id, creation{
			t: cr.t, mode: cr.mode,
			sources: []contract.Source{s},
		}); insertErr != nil {
			return insertErr
		}

		return plan.insert(ctx, q, id)
	})

	return id, err
}

// sharedRow is a shared instance seen as a workspace row, so the code that runs workspaces runs it too.
func sharedRow(inst db.SharedInstance, consumer db.Workspace) db.Workspace {
	return db.Workspace{
		ID: inst.ID, Name: inst.Service + "@" + inst.Ref, Slug: "shared-" + strings.TrimPrefix(inst.ID, sharedPrefix),
		Template: inst.Template, TemplateDir: consumer.TemplateDir, TemplateFile: consumer.TemplateFile,
		Mode: consumer.Mode, Status: inst.Status,
	}
}

// loadShared loads a shared instance as the consumer workspace's template describes it.
func (c *Core) loadShared(ctx context.Context, inst db.SharedInstance, consumer *loaded) (*loaded, error) {
	l := &loaded{
		row: sharedRow(inst, consumer.row), base: consumer.base, units: map[string]db.Unit{},
		resources: map[string]db.Resource{}, overrides: map[string]map[string]string{},
		consumer: consumer.row.ID, shared: map[string]sharedPart{}, instance: &inst,
	}

	return l, c.refresh(ctx, l)
}

// upShared starts the shared instances that a start of services needs, in dependency order, each under its own lock.
func (c *Core) upShared(ctx context.Context, consumer *loaded, ru *run, services []string) error {
	instances, err := c.store.Q().ListSharedOf(ctx, consumer.row.ID)
	if err != nil {
		return fmt.Errorf("read shared instances: %w", err)
	}

	byService := lo.KeyBy(instances, func(inst db.SharedInstance) string { return inst.Service })
	wanted := sharedWanted(consumer.t, services)

	needed := slices.DeleteFunc(slices.Collect(maps.Keys(byService)), func(svc string) bool { return !wanted[svc] })
	for _, svc := range order(consumer.t, needed) {
		if err = c.upOneShared(ctx, byService[svc], consumer, ru); err != nil {
			return err
		}
	}

	return c.refresh(ctx, consumer)
}

// sharedWanted are the services whose shared instances a start of services needs: those among them, and those that
// a service without depends_on references, as it names what it needs no other way.
func sharedWanted(t template.Template, services []string) map[string]bool {
	wanted := map[string]bool{}

	for _, name := range services {
		wanted[name] = true

		if s := t.Services[name]; len(s.DependsOn) == 0 {
			maps.Copy(wanted, s.References())
		}
	}

	return wanted
}

func (c *Core) upOneShared(ctx context.Context, inst db.SharedInstance, consumer *loaded, ru *run) error {
	unlock, err := state.Lock(ctx, c.home, inst.ID)
	if err != nil {
		return err
	}
	defer unlock()

	l, err := c.loadShared(ctx, inst, consumer)
	if err != nil {
		return err
	}

	if err = c.allocatePorts(ctx, l); err != nil {
		return err
	}

	shared := &run{l: l, emit: ru.emit, causes: map[string]error{}}

	if shared.paths, err = c.materialize(ctx, inst.ID, "shared/"+inst.ID, ru.emit); err != nil {
		return err
	}

	if err = c.refresh(ctx, l); err != nil {
		return err
	}

	if err = c.backfillFrameworks(ctx, l); err != nil {
		return err
	}

	if err = c.syncPlans(ctx, shared, ownServices(l, nil)); err != nil {
		return err
	}

	ru.warnings = append(ru.warnings, shared.warnings...)

	c.ensureCA(ctx, l)

	c.runUnits(ctx, shared, ownServices(l, nil), ownResources(l))

	for _, f := range shared.failed {
		ru.failed = append(ru.failed, l.row.Name+"/"+f)
	}

	return c.setSharedStatus(ctx, l)
}

// setSharedStatus records a shared instance up when all its units run, partial otherwise.
func (c *Core) setSharedStatus(ctx context.Context, l *loaded) error {
	if err := c.refresh(ctx, l); err != nil {
		return err
	}

	status := contract.StatusUp

	for _, u := range l.units {
		if u.Kind == kindService && u.Status != contract.UnitRunning {
			status = contract.StatusPartial
		}
	}

	for _, r := range l.resources {
		if r.Status != resourceReady {
			status = contract.StatusPartial
		}
	}

	return c.recordSharedStatus(ctx, l.row.ID, status)
}

// stopUnusedShared stops the shared instances of a workspace that no other running workspace uses.
func (c *Core) stopUnusedShared(ctx context.Context, ws db.Workspace) error {
	instances, err := c.store.Q().ListSharedOf(ctx, ws.ID)
	if err != nil {
		return fmt.Errorf("read shared instances: %w", err)
	}

	for _, inst := range instances {
		busy, usersErr := c.otherRunningUsers(ctx, inst.ID, ws.ID)
		if usersErr != nil {
			return usersErr
		}

		if len(busy) > 0 {
			continue
		}

		if err = c.stopShared(ctx, inst, ws); err != nil {
			return err
		}
	}

	return nil
}

func (c *Core) otherRunningUsers(ctx context.Context, sharedID, except string) ([]string, error) {
	users, err := c.store.Q().ListSharedUsers(ctx, sharedID)
	if err != nil {
		return nil, fmt.Errorf("read users of %s: %w", sharedID, err)
	}

	var busy []string

	for _, u := range users {
		switch u.Status {
		case contract.StatusStarting, contract.StatusUp, contract.StatusPartial:
			if u.ID != except {
				busy = append(busy, u.Name)
			}
		}
	}

	return busy, nil
}

func (c *Core) stopShared(ctx context.Context, inst db.SharedInstance, consumer db.Workspace) error {
	unlock, err := state.Lock(ctx, c.home, inst.ID)
	if err != nil {
		return err
	}
	defer unlock()

	units, err := c.store.Q().ListUnits(ctx, inst.ID)
	if err != nil {
		return fmt.Errorf("read units of %s: %w", inst.ID, err)
	}

	row := sharedRow(inst, consumer)
	for _, u := range units {
		if err = c.stopUnit(ctx, row, u); err != nil {
			return err
		}
	}

	return c.recordSharedStatus(ctx, inst.ID, contract.StatusDown)
}

// sharedStates are the services and resources a workspace reaches through shared instances.
func (c *Core) sharedStates(
	ctx context.Context,
	row db.Workspace,
) ([]contract.ServiceState, []contract.ResourceState, error) {
	q := c.store.Q()

	instances, err := q.ListSharedOf(ctx, row.ID)
	if err != nil || len(instances) == 0 {
		return nil, nil, err
	}

	t, _ := c.loadTemplate(row.TemplateDir, row.TemplateFile, modeOf(row))
	set := c.proxySettings()

	var (
		services  []contract.ServiceState
		resources []contract.ResourceState
	)

	for _, inst := range instances {
		name := inst.Service + "@" + inst.Ref

		units, unitErr := q.ListUnits(ctx, inst.ID)
		if unitErr != nil {
			return nil, nil, fmt.Errorf("read units of %s: %w", inst.ID, unitErr)
		}

		res, resErr := q.ListResources(ctx, inst.ID)
		if resErr != nil {
			return nil, nil, fmt.Errorf("read resources of %s: %w", inst.ID, resErr)
		}

		hostPorts := map[string]int{}

		for _, u := range units {
			hostPorts[u.Name] = int(u.HostPort.Int64)
			if u.Kind != kindService {
				continue
			}

			s := serviceState(t, u)
			s.Repo, s.Shared = t.Services[u.Name].Repo, name
			if t.Services[u.Name].Expose {
				a := served(u, c.urlOf(ctx, set, sharedHost(set, u.Name, inst.Ref), t.TLS(set.HTTPS),
					int(u.HostPort.Int64)))
				s.PublicURL, s.NextURL = a.Public, a.Next
			}

			services = append(services, s)
		}

		for _, r := range res {
			rs := resourceState(t, r)
			rs.HostPort, rs.Shared = hostPorts[r.Name], name
			resources = append(resources, rs)
		}
	}

	return services, resources, nil
}

// SharedList implements [contract.Core].
func (c *Core) SharedList(ctx context.Context) ([]contract.SharedInstance, error) {
	q := c.store.Q()

	instances, err := q.ListSharedInstances(ctx)
	if err != nil {
		return nil, fmt.Errorf("read shared instances: %w", err)
	}

	out := make([]contract.SharedInstance, 0, len(instances))

	for _, inst := range instances {
		users, usersErr := q.ListSharedUsers(ctx, inst.ID)
		if usersErr != nil {
			return nil, fmt.Errorf("read users of %s: %w", inst.ID, usersErr)
		}

		si := contract.SharedInstance{
			ID: inst.ID, Template: inst.Template, Service: inst.Service, Ref: inst.Ref, Status: inst.Status,
			Users: []string{},
		}

		for _, u := range users {
			si.Users = append(si.Users, u.Name)
		}

		if u, unitErr := q.GetUnit(ctx, db.GetUnitParams{Owner: inst.ID, Name: inst.Service}); unitErr == nil {
			si.HostPort = int(u.HostPort.Int64)
			si.Run, si.Framework = contract.RunKind(u.Run), u.Framework
		}

		if len(users) > 0 {
			si.PublicURL, si.NextURL = c.sharedAddress(ctx, users[0].Name, inst)
		}

		out = append(out, si)
	}

	return out, nil
}

// sharedAddress is the public URL and next URL of the service of shared instance inst, as user, a workspace that
// uses it, shows them.
func (c *Core) sharedAddress(ctx context.Context, user string, inst db.SharedInstance) (string, string) {
	row, err := c.workspaceRow(ctx, user)
	if err != nil {
		return "", ""
	}

	services, _, err := c.sharedStates(ctx, row)
	if err != nil {
		return "", ""
	}

	for _, s := range services {
		if s.Shared == inst.Service+"@"+inst.Ref && s.Name == inst.Service {
			return s.PublicURL, s.NextURL
		}
	}

	return "", ""
}

// SharedRemove implements [contract.Core].
func (c *Core) SharedRemove(ctx context.Context, name string, force bool) (contract.Removal, error) {
	service, refName, found := strings.Cut(name, "@")
	if !found || service == "" || refName == "" {
		return contract.Removal{}, contract.Errorf(contract.Invalid, "%q is not <service>@<ref>", name)
	}

	matches, err := c.store.Q().FindSharedInstances(ctx, db.FindSharedInstancesParams{Service: service, Ref: refName})
	if err != nil {
		return contract.Removal{}, fmt.Errorf("read shared instances: %w", err)
	}

	switch len(matches) {
	case 0:
		return contract.Removal{}, contract.Errorf(contract.NotFound, "no shared instance %s", name)
	case 1:
	default:
		return contract.Removal{}, contract.Errorf(contract.Conflict,
			"%s is shared in %d templates; remove the workspaces of all but one first", name, len(matches))
	}

	inst := matches[0]

	unlock, err := state.Lock(ctx, c.home, inst.ID)
	if err != nil {
		return contract.Removal{}, err
	}
	defer unlock()

	users, err := c.store.Q().ListSharedUsers(ctx, inst.ID)
	if err != nil {
		return contract.Removal{}, fmt.Errorf("read users of %s: %w", inst.ID, err)
	}

	if len(users) > 0 {
		names := lo.Map(users, func(u db.ListSharedUsersRow, _ int) string { return u.Name })

		return contract.Removal{}, contract.Errorf(contract.Conflict, "%s is used by %s; remove them first",
			name, strings.Join(names, ", "))
	}

	return c.removeShared(ctx, inst, force)
}

func (c *Core) removeShared(ctx context.Context, inst db.SharedInstance, force bool) (contract.Removal, error) {
	name := inst.Service + "@" + inst.Ref
	row := sharedRow(inst, db.Workspace{})

	if !force {
		if err := c.checkUnsaved(ctx, inst.ID, "shared instance "+name); err != nil {
			return contract.Removal{}, err
		}
	}

	removal := contract.Removal{Workspace: name, RemovedWorktrees: []string{}, DroppedResources: []string{}}

	var err error
	if removal.DroppedResources, err = c.removeUnits(ctx, row); err != nil {
		return removal, err
	}

	if removal.RemovedWorktrees, err = c.removeWorktrees(ctx, inst.ID, force); err != nil {
		return removal, err
	}

	err = c.store.Tx(ctx, func(q *db.Queries) error {
		for _, del := range []func(context.Context, string) error{
			q.DeleteUnits, q.DeleteResources, q.DeleteSources, q.DeletePortsByOwner, q.DeleteSharedInstance,
		} {
			if delErr := del(ctx, inst.ID); delErr != nil {
				return fmt.Errorf("forget shared instance %s: %w", name, delErr)
			}
		}

		return nil
	})
	if err != nil {
		return removal, err
	}

	return removal, c.applyRoutes(ctx)
}

// sourceFor returns the resolved source of a service's repository. An image service has none: its image stands
// in for the ref, so workspaces share one instance per image (s3@chrislusf/seaweedfs:4.55).
func sourceFor(sources []contract.Source, t template.Template, service string) (contract.Source, bool) {
	if s := t.Services[service]; !s.FromSource() {
		return contract.Source{Ref: s.Image}, true
	}

	for _, s := range sources {
		if s.Repo == t.Services[service].Repo {
			return s, true
		}
	}

	return contract.Source{}, false
}

func rootService(set config.ProxySettings, l *loaded, name string) bool {
	return set.Root != nil && set.Root.Workspace == l.row.Name && set.Root.Service == name
}
