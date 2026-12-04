package contract

import (
	"context"
	"strings"
)

// CoreService is the injector name of the [Core] the core module provides.
const CoreService = "core"

// Core is the orchestration service. The CLI's commands and the ui module's API both call it and get the same
// values back.
type Core interface {
	// ValidateTemplate checks the named template statically, without starting anything. Problems in the template
	// are data in the report; the error is for a template that cannot be found or read.
	ValidateTemplate(ctx context.Context, name string) (TemplateReport, error)
	// TemplateBranches lists each repository's branches for the named template and what an empty choice takes with
	// match; it reads git as it is, without fetching.
	TemplateBranches(ctx context.Context, name, match string) ([]RepoBranches, error)
	// New resolves a workspace's sources and resources and records it, starting nothing.
	New(ctx context.Context, r NewRequest) (Workspace, error)
	// List returns every workspace.
	List(ctx context.Context) ([]Workspace, error)
	// Get returns the workspace called name.
	Get(ctx context.Context, name string) (Workspace, error)
	// Remove stops a workspace, drops its resources, removes its owned worktrees and forgets it. Without force it
	// refuses, removing nothing, while an owned worktree holds unsaved work.
	Remove(ctx context.Context, name string, force bool) (Removal, error)
	// Env is a service's resolved env, secret values masked unless reveal is set.
	Env(ctx context.Context, name, service string, reveal bool) ([]EnvVar, error)
	// SetSecret stores a secret in the store the machine settings name.
	SetSecret(ctx context.Context, path, value string) error
	// Secrets lists the paths of the stored secrets.
	Secrets(ctx context.Context) ([]string, error)
	// Up materializes sources, allocates ports, provisions resources and starts services until they are ready.
	// Units that fail are listed in the result; the others keep running. Unless r.Anyway is set, it refuses with a
	// [ShortError], starting nothing, when StartNeed says the machine is short.
	Up(ctx context.Context, r UpRequest) (UpResult, error)
	// StartNeed is what Up of r would take on average and what the machine has free, changing nothing, for the user
	// to confirm a start the machine looks short for.
	StartNeed(ctx context.Context, r UpRequest) (StartNeed, error)
	// Down stops a workspace's units, all or the named services, and removes nothing.
	Down(ctx context.Context, name string, services []string) (Workspace, error)
	// Restart stops and starts again r.Services of workspace r.Name, every unit when none are named, holding the
	// workspace throughout; the units it stops read restarting until they are ready again or fail.
	Restart(ctx context.Context, r UpRequest) (UpResult, error)
	// Logs sends the lines of units' logs to emit, all units when none are named; follow keeps reading.
	Logs(ctx context.Context, name string, units []string, follow bool, emit func(LogLine) error) error
	// WorkspaceAt is the worktree-mode workspace of the git worktree that dir is in, recorded first when create
	// is set and it does not exist yet.
	WorkspaceAt(ctx context.Context, dir string, create bool) (string, error)
	// DBReset re-creates a resource from its seed, losing its data.
	DBReset(ctx context.Context, name, resource string) (ResourceState, error)
	// DataSizes is how much data each resource of a workspace holds in its volumes; a resource whose data lives
	// elsewhere (a database on a server, a shared instance's) is left out.
	DataSizes(ctx context.Context, name string) ([]DataSize, error)
	// Exec runs argv in a service's directory with its env, or inside its container, and returns its exit code.
	Exec(ctx context.Context, name, service string, argv []string, stdio Stdio) (int, error)
	// Editors lists the apps on this machine that can open a service's directory, with the JetBrains IDE for its
	// framework suggested.
	Editors(ctx context.Context, name, service string) ([]Editor, error)
	// OpenIn opens a service's directory in the app called editor; an empty editor takes the suggested IDE.
	OpenIn(ctx context.Context, name, service, editor string) (OpenedIn, error)
	// OpenURL is the public URL of a workspace's service; an empty service means its only exposed one.
	OpenURL(ctx context.Context, name, service string) (string, error)
	// TrustCA exports the proxy's local CA and the command that trusts it.
	TrustCA(ctx context.Context) (CATrust, error)
	// CA is the proxy's local CA and whether this machine trusts it; nil before the proxy has made one.
	CA(ctx context.Context) (*CAStatus, error)
	// SharedList returns every shared instance and the workspaces using it.
	SharedList(ctx context.Context) ([]SharedInstance, error)
	// Graph is every workspace and shared instance with its services, resources and the references between them.
	Graph(ctx context.Context) (Graph, error)
	// Settings is the machine settings the settings page edits, with whether the domain's names reach this machine.
	Settings(ctx context.Context) (Settings, error)
	Connections(ctx context.Context, workspace string) ([]ConnectionState, error)
	SetConnectionMode(ctx context.Context, change ConnectionModeChange) (ConnectionChangeResult, error)
	// SetProxy validates and saves the proxy settings, applies them (routes, the DNS server) and reports the
	// workspaces that must restart to get the new public URLs in their env.
	SetProxy(ctx context.Context, p ProxyConfig) (Settings, error)
	// RestartProxy removes the proxy's and the DNS server's containers and starts them again on the same ports, with
	// the routes of everything running now; with nothing exposed and no DNS server wanted, neither starts again.
	RestartProxy(ctx context.Context) (ProxyRestart, error)
	// DNS says whether names under the domain reach this machine, and the command that makes them.
	DNS(ctx context.Context) (DNSStatus, error)
	// About is this binary's version and where localspace keeps things; with check, it also asks for the newest
	// published release.
	About(ctx context.Context, check bool) (About, error)
	// SharedRemove stops a shared instance named <service>@<ref>, drops its resources and removes its owned
	// worktrees; it refuses while any workspace uses it.
	SharedRemove(ctx context.Context, name string, force bool) (Removal, error)
	// Set changes the sources of repos of a workspace, keeping its data, and restarts or rebuilds the services that
	// were running from them as each one's on_switch and rebuild_on say.
	Set(ctx context.Context, r SetRequest) (SetResult, error)
	// Checkout forwards the template's own ports to a workspace, taking them from the workspace that had them: one
	// workspace holds the checkout at a time. A port that several of its units listen on is skipped and reported.
	Checkout(ctx context.Context, name string) (CheckoutResult, error)
	// CheckoutPlan is what Checkout of workspace name would do, changing nothing, for the user to confirm first.
	CheckoutPlan(ctx context.Context, name string) (CheckoutPlan, error)
	// Checkouts are the canonical ports forwarded now and where each goes.
	Checkouts(ctx context.Context) ([]HeldPort, error)
	// ReleaseCheckout stops forwarding the canonical ports, whichever workspace holds them, and returns what it
	// released.
	ReleaseCheckout(ctx context.Context) ([]HeldPort, error)
	// Events returns up to limit events recorded after seq after, oldest first; a negative after means the newest
	// limit events.
	Events(ctx context.Context, after int64, limit int) ([]Event, error)
	// Templates lists every template in every template directory.
	Templates(ctx context.Context) ([]TemplateSummary, error)
	// Usage measures what every running unit, each engine and the machine use now; it takes about a second.
	Usage(ctx context.Context) (Usage, error)
	// RecordUsage records what the running workspaces use now, for their templates' averages: memory each time,
	// worktrees and volumes now and then. Long-running commands call it periodically; with recording off it does
	// nothing.
	RecordUsage(ctx context.Context) error
	// SetUsage saves whether usage is recorded and returns the settings.
	SetUsage(ctx context.Context, u UsageConfig) (Settings, error)
	// LogRuns lists the kept logs of a unit's earlier runs, newest first.
	LogRuns(ctx context.Context, name, unit string) ([]LogRun, error)
	// LogRun sends the lines of one kept run.
	LogRun(ctx context.Context, name, unit, id string, emit func(LogLine) error) error
	// RemoveLogRuns deletes kept runs of a unit, every one when ids is empty, and returns how many it deleted.
	RemoveLogRuns(ctx context.Context, name, unit string, ids []string) (int, error)
	// ServiceSource is where a service's code comes from, the work there not saved elsewhere, and its last limit
	// commits.
	ServiceSource(ctx context.Context, name, service string, limit int) (SourceHistory, error)
	// ServiceCommit is one commit of a service's source: its message, the files it changed and its patch.
	ServiceCommit(ctx context.Context, name, service, sha string) (CommitDetail, error)
}

// CheckoutResult is the canonical ports that reach a workspace after a checkout.
type CheckoutResult struct {
	Workspace string         `json:"workspace"`
	Ports     []CheckoutPort `json:"ports"`
	// Skipped are the ports several units of the workspace listen on, which forward to none of them.
	Skipped []CheckoutConflict `json:"skipped,omitempty"`
}

// CheckoutPort is one canonical port and the unit it reaches.
type CheckoutPort struct {
	Port int    `json:"port"`
	Unit string `json:"unit"`
}

// CheckoutConflict is a canonical port that several units listen on; a port forwards to one unit, so it forwards to
// none of them until the template gives them different ports.
type CheckoutConflict struct {
	Port  int      `json:"port"`
	Units []string `json:"units"`
}

// HeldPort is a canonical port a checkout forwards, and the unit of the workspace it reaches.
type HeldPort struct {
	Port      int    `json:"port"`
	Workspace string `json:"workspace"`
	Unit      string `json:"unit"`
}

// CheckoutPlan is what a checkout would do: it takes ports on this machine, which may break what reaches them now.
type CheckoutPlan struct {
	Workspace string        `json:"workspace"`
	Ports     []PlannedPort `json:"ports"`
	// Skipped are the ports several units of the workspace listen on, which forward to none of them.
	Skipped []CheckoutConflict `json:"skipped,omitempty"`
	// Released are the ports an earlier checkout forwards that this one does not take, which it frees.
	Released []HeldPort `json:"released,omitempty"`
}

// PlannedPort is one canonical port a checkout would forward to a unit of the workspace.
type PlannedPort struct {
	Port int    `json:"port"`
	Unit string `json:"unit"`
	// From is where the port goes now, through an earlier checkout, which stops reaching it; nil when unforwarded.
	From *HeldPort `json:"from,omitempty"`
	// BusyBy names the program localspace did not start that listens on the port, such as "postgres (pid 812)";
	// checkout refuses while one does, and never stops it.
	BusyBy string `json:"busyBy,omitempty"`
}

// ProxyRestart is what `lo proxy restart` left running.
type ProxyRestart struct {
	// Proxy is whether the proxy runs again; it does not when no running service is exposed.
	Proxy bool       `json:"proxy"`
	Ports ProxyPorts `json:"ports"`
	DNS   bool       `json:"dns"`
}

// SetRequest is `lo set`.
type SetRequest struct {
	Name string `json:"name"`
	// Picks map a service or repo to a branch or a checkout path, as in NewRequest.
	Picks map[string]string `json:"picks"`
	// Force replaces an owned worktree even when it holds unsaved work.
	Force bool `json:"force"`
}

// SetResult is the workspace after `lo set`, with warnings such as migrations that differ between the sources.
type SetResult struct {
	Workspace Workspace `json:"workspace"`
	Warnings  []string  `json:"warnings"`
}

// NewRequest is `lo new`.
type NewRequest struct {
	Name     string `json:"name"`
	Template string `json:"template"`
	// Picks map a service or repo to a branch or a checkout path.
	Picks map[string]string `json:"picks"`
	// Match is the --match text.
	Match string `json:"match"`
	// Isolation overrides the machine settings' isolation per resource.
	Isolation map[string]Isolation `json:"isolation"`
	Share     []string             `json:"share"`
	Own       []string             `json:"own"`
	// Env maps a service to variables that override the template's.
	Env map[string]map[string]string `json:"env"`
}

// UpRequest is `lo up`.
type UpRequest struct {
	Name string `json:"name"`
	// Services restricts the start to these services and what they reference; empty means all.
	Services []string `json:"services"`
	// Env maps a service to variables that override its env for this run.
	Env map[string]map[string]string `json:"env"`
	// Progress receives every event as it is recorded.
	Progress func(Event) `json:"-"`
	// Anyway starts even when the machine has less memory or disk free than the start takes on average.
	Anyway bool `json:"anyway"`
}

// UpResult is the workspace after `lo up` and the units that failed to start.
type UpResult struct {
	Workspace Workspace `json:"workspace"`
	Failed    []string  `json:"failed"`
}

// Failure reports failed units, so `lo up` exits non-zero after printing the workspace.
func (r UpResult) Failure() error {
	if len(r.Failed) == 0 {
		return nil
	}

	return Errorf(Unavailable, "%d units failed: %s", len(r.Failed), strings.Join(r.Failed, ", "))
}
