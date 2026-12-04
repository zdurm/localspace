package contract

import (
	"context"
	"io"
)

// RunKind is how a service runs: built from a Dockerfile into a container, or as a command on the host.
type RunKind string

const (
	// RunContainer builds the service's directory into an image and runs it as a container.
	RunContainer RunKind = "container"
	// RunProcess runs the service's command as a host process.
	RunProcess RunKind = "process"
)

// Mount is a volume or host path mounted into a container.
type Mount struct {
	// Source is a volume name, or an absolute host path when Bind is set.
	Source   string `json:"source"`
	Target   string `json:"target"`
	Bind     bool   `json:"bind"`
	ReadOnly bool   `json:"readOnly"`
	External bool   `json:"external"`
}

// Unit is one thing an engine runs: a service, an instance resource, the proxy, a checkout forwarder.
type Unit struct {
	Platform string   `json:"platform"`
	WorkDir  string   `json:"workDir"`
	CapAdd   []string `json:"capAdd"`
	OneShot  bool     `json:"oneShot"`
	// Owner is a workspace ID, "s-<id>" for a shared instance, or "proxy", "server", "checkout".
	Owner string `json:"owner"`
	// Name is the service or resource key.
	Name string `json:"name"`
	// Group is the project container UIs (OrbStack, Docker Desktop) list the unit under, such as its workspace's;
	// "" puts it with localspace's own units.
	Group string `json:"group"`
	// Endpoint is the engine's endpoint, such as a Docker context; "" for native.
	Endpoint string `json:"endpoint"`
	// Dir is the build context of a container, or the working directory of a process.
	Dir string `json:"dir"`
	// Network is the primary network, joined with alias Name; "" means ls-<Owner>.
	Network string `json:"network"`
	// Image is a prebuilt image; empty means build Dir/Dockerfile.
	Image string `json:"image"`
	// Command is a process's shell command; a container runs it with sh -c when set.
	Command string `json:"command"`
	// Args override a container's CMD when Command is empty.
	Entrypoint string            `json:"entrypoint"`
	Args       []string          `json:"args"`
	Env        map[string]string `json:"env"`
	// Port is the port the unit listens on inside a container.
	Port int `json:"port"`
	// HostPort is published on 127.0.0.1 for a container, and is $PORT for a process.
	HostPort int `json:"hostPort"`
	// BindHost, when set, publishes HostPort on that address too (the machine's LAN address).
	BindHost string `json:"bindHost"`
	// HostNames are names a container resolves to the host, as it does host.docker.internal: the public hosts it may
	// call, which the proxy answers for.
	HostNames []string `json:"hostNames"`
	// Publish lists extra ports published 1:1 on 127.0.0.1.
	Publish []int `json:"publish"`
	// PublishUDP lists extra UDP ports published 1:1 on 127.0.0.1.
	PublishUDP []int   `json:"publishUdp"`
	Mounts     []Mount `json:"mounts"`
	// Networks are extra networks joined without aliases.
	Networks    []string `json:"networks"`
	HostNetwork bool     `json:"hostNetwork"`
	NoCache     bool     `json:"noCache"`
	// LogFile receives a process's output.
	LogFile string `json:"logFile"`
}

// Handle is what an engine returned when it started a unit; it identifies the live entry for later checks.
type Handle map[string]string

// Stdio connects a command run with [Engine.Exec].
type Stdio struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

// Unit statuses an engine reports.
const (
	UnitRunning = "running"
	UnitExited  = "exited"
	UnitMissing = "missing"
)

// DockerEngineService is the injector name of the docker [Engine], which the caddy proxy runs on.
const DockerEngineService = "engine.docker"

// Engine runs units. Stop, Remove and Status verify that the live entry still matches the handle and carries
// localspace's owner marker; a mismatch is a Conflict error, except that the native engine's Stop sends no signal
// and returns nil.
type Engine interface {
	// Runs lists the run kinds the engine supports.
	Runs() []RunKind
	// Endpoint is the endpoint new units are pinned to.
	Endpoint(ctx context.Context) (string, error)
	// HostAlias is how a container reaches the host ("host.docker.internal"); "" for an engine without containers.
	HostAlias() string
	// Start starts u and returns its handle. The core calls it only when the unit's recorded handle does not run;
	// an engine replaces a stopped entry of its own with the same name, never one it did not start.
	Start(ctx context.Context, u Unit) (Handle, error)
	// Status is UnitRunning, UnitExited or UnitMissing.
	Status(ctx context.Context, u Unit, h Handle) (string, error)
	Stop(ctx context.Context, u Unit, h Handle) error
	Remove(ctx context.Context, u Unit, h Handle) error
	Logs(ctx context.Context, u Unit, h Handle, follow bool, w io.Writer) error
	// Exec runs argv in the unit and returns its exit code. When ctx ends, as when an agent gives up on a call, Exec
	// ends argv and every process argv started before it returns: a test runner's workers or a server it launched
	// must not outlive the call that asked for them. On a terminal (stdio.In a terminal), it may leave that to the
	// terminal, whose interrupt reaches the whole foreground group.
	Exec(ctx context.Context, u Unit, h Handle, argv []string, stdio Stdio) (int, error)
	// RunOnce runs argv in a throwaway container built from u, removed afterwards, and returns its output.
	RunOnce(ctx context.Context, u Unit, argv []string, stdin io.Reader) (string, error)
	// EnsureVolume creates the volume name labelled with owner unless it exists.
	EnsureVolume(ctx context.Context, endpoint, owner, name string) (bool, error)
	// RemoveVolume removes the volume name when it carries owner's label; a missing volume is not an error.
	RemoveVolume(ctx context.Context, endpoint, owner, name string) error
	// RemoveOwner removes the networks and volumes labelled with owner.
	RemoveOwner(ctx context.Context, endpoint, owner string) error
}

// VolumeSizer is an engine that can tell how much its volumes hold. It is optional: an engine without volumes, or
// that cannot measure them, leaves resource data sizes unknown.
type VolumeSizer interface {
	// VolumeSizes returns the bytes each volume of endpoint holds, by volume name.
	VolumeSizes(ctx context.Context, endpoint string) (map[string]int64, error)
}
