// Package docker is the built-in engine for run: container services. It drives the user's own docker CLI, so the
// Docker context they chose (OrbStack, Docker Desktop, colima) and Podman-compatible CLIs work as they do for them;
// only container reads go to the context's Engine API socket (api.go). Every container, network and volume it
// creates carries localspace.owner and localspace.unit labels, checked before anything is stopped or removed.
package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/docker/go-units"
	"github.com/samber/do/v2"
	"golang.org/x/term"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/hostproc"
	"github.com/sanlilab/localspace/internal/kernel"
)

// ServiceName is the name the engine is provided under.
const ServiceName = contract.DockerEngineService

const (
	labelOwner = "localspace.owner"
	labelUnit  = "localspace.unit"
	// Container UIs group containers by docker compose's project label; nothing else reads these.
	labelProject = "com.docker.compose.project"
	labelService = "com.docker.compose.service"
	ownGroup     = "localspace"
	labelFlag    = "--label"
	formatFlag   = "--format"
	hostAlias    = "host.docker.internal"
	keyID        = "id"
	stopWait     = "10"
)

// Module plugs the engine and its doctor check into the kernel.
func Module() kernel.Module {
	e := New()

	return kernel.Provide[contract.Engine](ServiceName, e, kernel.WithCheck("daemon",
		func(ctx context.Context, _ do.Injector) error {
			_, err := e.run(ctx, "", nil, nil, "version", formatFlag, "{{.Server.Version}}")

			return err
		}))
}

// Engine implements [contract.Engine] with the docker CLI, reading containers through the Engine API where the
// context allows it. Make one with [New].
type Engine struct {
	api *apiClients
}

// New returns an Engine.
func New() Engine {
	return Engine{api: &apiClients{byEndpoint: map[string]*http.Client{}}}
}

// Runs implements [contract.Engine].
func (Engine) Runs() []contract.RunKind { return []contract.RunKind{contract.RunContainer} }

// Endpoint implements [contract.Engine]: the current Docker context.
func (e Engine) Endpoint(ctx context.Context) (string, error) {
	return e.run(ctx, "", nil, nil, "context", "show")
}

// HostAlias implements [contract.Engine].
func (Engine) HostAlias() string { return hostAlias }

// run runs docker against endpoint and returns its trimmed standard output. env is passed in the CLI's own
// environment, so that -e KEY arguments carry values without putting them on the command line.
func (Engine) run(
	ctx context.Context,
	endpoint string,
	env map[string]string,
	stdin io.Reader,
	args ...string,
) (string, error) {
	cmd := dockerCmd(ctx, endpoint, args...)
	cmd.Env = hostproc.Environ(env)

	var stdout, stderr bytes.Buffer

	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &stdout, &stderr

	if err := cmd.Run(); err != nil {
		return stdout.String(), cliError(args, stderr.String(), err)
	}

	return strings.TrimSpace(stdout.String()), nil
}

// dockerCmd is docker with args, against endpoint when it is set.
func dockerCmd(ctx context.Context, endpoint string, args ...string) *exec.Cmd {
	if endpoint != "" {
		args = append([]string{"--context", endpoint}, args...)
	}

	return exec.CommandContext(ctx, "docker", args...)
}

func cliError(args []string, stderr string, err error) error {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = err.Error()
	}

	if errors.Is(err, exec.ErrNotFound) || strings.Contains(msg, "Cannot connect to the Docker daemon") ||
		strings.Contains(msg, "error during connect") {
		return contract.Errorf(contract.Unavailable, "docker is not available: %s", msg)
	}

	return fmt.Errorf("docker %s: %s", args[0], lastLines(msg))
}

// lastLines keeps the end of a long build log.
func lastLines(s string) string {
	const keep = 20

	lines := strings.Split(s, "\n")
	if len(lines) > keep {
		lines = lines[len(lines)-keep:]
	}

	return strings.Join(lines, "\n")
}

type container struct {
	ID    string `json:"Id"`
	State struct {
		Running  bool `json:"Running"`
		ExitCode int  `json:"ExitCode"`
	} `json:"State"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
}

// inspect returns the container called ref (a name or an ID), or nil when there is none.
func (e Engine) inspect(ctx context.Context, endpoint, ref string) (*container, error) {
	if c := e.apiClient(ctx, endpoint); c != nil {
		return e.inspectAPI(ctx, c, endpoint, ref)
	}

	out, err := e.run(ctx, endpoint, nil, nil, "container", "inspect", formatFlag, "{{json .}}", ref)
	if err != nil {
		if strings.Contains(err.Error(), "No such") {
			return nil, nil //nolint:nilnil // no container is an answer, not a failure
		}

		return nil, err
	}

	var c container
	if err = json.Unmarshal([]byte(out), &c); err != nil {
		return nil, fmt.Errorf("read docker inspect of %s: %w", ref, err)
	}

	return &c, nil
}

// verify returns the live container of h when it is still the one localspace started for u: nil when it is gone,
// a Conflict when it is someone else's.
func (e Engine) verify(ctx context.Context, u contract.Unit, h contract.Handle) (*container, error) {
	if h[keyID] == "" {
		return nil, nil //nolint:nilnil // never started
	}

	c, err := e.inspect(ctx, u.Endpoint, h[keyID])
	if err != nil || c == nil {
		return nil, err
	}

	if !owns(c, u) {
		return nil, notOurs(u, c)
	}

	return c, nil
}

func owns(c *container, u contract.Unit) bool {
	return c.Config.Labels[labelOwner] == u.Owner && c.Config.Labels[labelUnit] == u.Name
}

func notOurs(u contract.Unit, c *container) error {
	return contract.Errorf(contract.Conflict,
		"%s is not the unit localspace started (container %.12s lacks labels %s=%s, %s=%s); left untouched",
		contract.UnitName(u.Owner, u.Name), c.ID, labelOwner, u.Owner, labelUnit, u.Name)
}

// Start implements [contract.Engine].
func (e Engine) Start(ctx context.Context, u contract.Unit) (contract.Handle, error) {
	name := contract.UnitName(u.Owner, u.Name)

	image, err := e.image(ctx, u)
	if err != nil {
		return nil, err
	}

	if err = e.prepare(ctx, u); err != nil {
		return nil, err
	}

	if err = e.replace(ctx, u, name); err != nil {
		return nil, err
	}

	// A TTY makes the unit's tools write colors, as under docker compose up; its logs keep them.
	args := append([]string{"create", "--tty"}, runFlags(u, name)...)
	args = append(append(args, image), command(u)...)

	id, err := e.run(ctx, u.Endpoint, u.Env, nil, args...)
	if err != nil {
		return nil, err
	}

	for _, n := range u.Networks {
		if _, err = e.run(ctx, u.Endpoint, nil, nil, "network", "connect", n, id); err != nil {
			return nil, err
		}
	}

	if _, err = e.run(ctx, u.Endpoint, nil, nil, "start", id); err != nil {
		return nil, err
	}

	h := contract.Handle{keyID: id}
	if u.OneShot {
		code, waitErr := e.run(ctx, u.Endpoint, nil, nil, "wait", id)
		if waitErr != nil || strings.TrimSpace(code) != "0" {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_, _ = e.run(cleanup, u.Endpoint, nil, nil, "rm", "-f", id)
			if waitErr != nil {
				return nil, waitErr
			}
			return nil, fmt.Errorf("job %s exited with status %s", u.Name, code)
		}
		h["completed"] = "true"
	}
	return h, nil
}

// prepare creates u's network and volumes.
func (e Engine) prepare(ctx context.Context, u contract.Unit) error {
	if !u.HostNetwork {
		if err := e.ensureNetwork(ctx, u.Endpoint, u.Owner, network(u)); err != nil {
			return err
		}
	}

	for _, m := range u.Mounts {
		if m.External {
			if _, err := e.volumeLabels(ctx, u.Endpoint, m.Source); err != nil {
				return fmt.Errorf("external volume %s is unavailable: %w", m.Source, err)
			}
			continue
		}
		if m.Bind {
			continue
		}

		if _, err := e.EnsureVolume(ctx, u.Endpoint, u.Owner, m.Source); err != nil {
			return err
		}
	}

	return nil
}

// replace removes the stopped container a previous start of u left under name, refusing one localspace did not
// create.
func (e Engine) replace(ctx context.Context, u contract.Unit, name string) error {
	existing, err := e.inspect(ctx, u.Endpoint, name)
	if err != nil || existing == nil {
		return err
	}

	if !owns(existing, u) {
		return notOurs(u, existing)
	}

	_, err = e.run(ctx, u.Endpoint, nil, nil, "rm", "-f", existing.ID)

	return err
}

// image returns u's image, building u.Dir's Dockerfile when u names none.
func (e Engine) image(ctx context.Context, u contract.Unit) (string, error) {
	if u.Image != "" {
		return u.Image, nil
	}

	image := contract.UnitName(u.Owner, u.Name) + ":latest"

	args := []string{"build", labelFlag, labelOwner + "=" + u.Owner, "-t", image}
	if u.NoCache {
		args = append(args, "--pull", "--no-cache")
	}

	args = append(args, u.Dir)

	if _, err := e.run(ctx, u.Endpoint, nil, nil, args...); err != nil {
		return "", fmt.Errorf("build %s: %w", u.Name, err)
	}

	return image, nil
}

func network(u contract.Unit) string {
	if u.Network != "" {
		return u.Network
	}

	return contract.OwnerName(u.Owner)
}

func (e Engine) ensureNetwork(ctx context.Context, endpoint, owner, name string) error {
	if _, err := e.run(ctx, endpoint, nil, nil, "network", "inspect", name); err == nil {
		return nil
	}

	_, err := e.run(ctx, endpoint, nil, nil, "network", "create", labelFlag, labelOwner+"="+owner, name)

	return err
}

// hostFlags make the host reachable from the container: as hostAlias, and under every name in u.HostNames, so a
// public URL of another service resolves to where the proxy answers.
func hostFlags(u contract.Unit) []string {
	args := []string{"--add-host", hostAlias + ":host-gateway"}

	for _, n := range u.HostNames {
		args = append(args, "--add-host", n+":host-gateway")
	}

	return args
}

// runFlags are the flags docker create and docker run share for u.
func runFlags(u contract.Unit, name string) []string {
	group := u.Group
	if group == "" {
		group = ownGroup
	}

	args := []string{
		"--name", name, labelFlag, labelOwner + "=" + u.Owner, labelFlag, labelUnit + "=" + u.Name,
		labelFlag, labelProject + "=" + group, labelFlag, labelService + "=" + u.Name,
	}
	if u.Platform != "" {
		args = append(args, "--platform", u.Platform)
	}
	if u.WorkDir != "" {
		args = append(args, "--workdir", u.WorkDir)
	}
	for _, capability := range u.CapAdd {
		args = append(args, "--cap-add", capability)
	}
	args = append(args, hostFlags(u)...)

	if u.HostNetwork {
		args = append(args, "--network", "host")
	} else {
		args = append(args, "--network", network(u), "--network-alias", u.Name)

		if u.HostPort > 0 && u.Port > 0 {
			args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:%d", u.HostPort, u.Port))

			if u.BindHost != "" {
				args = append(args, "-p", fmt.Sprintf("%s:%d:%d", u.BindHost, u.HostPort, u.Port))
			}
		}

		for _, p := range u.Publish {
			args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:%d", p, p))
		}

		for _, p := range u.PublishUDP {
			args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:%d/udp", p, p))
		}
	}

	args = append(args, passFlags(u)...)

	if u.Command != "" {
		args = append(args, "--entrypoint", "/bin/sh")
	} else if u.Entrypoint != "" {
		args = append(args, "--entrypoint", u.Entrypoint)
	}

	return args
}

// passFlags pass u's env, by name so that values stay off the command line, and its mounts to docker run.
func passFlags(u contract.Unit) []string {
	var args []string

	for _, k := range slices.Sorted(maps.Keys(u.Env)) {
		args = append(args, "-e", k)
	}

	for _, m := range u.Mounts {
		v := m.Source + ":" + m.Target
		if m.ReadOnly {
			v += ":ro"
		}

		args = append(args, "-v", v)
	}

	return args
}

func command(u contract.Unit) []string {
	if u.Command != "" {
		return []string{"-c", u.Command}
	}

	return u.Args
}

// Status implements [contract.Engine].
func (e Engine) Status(ctx context.Context, u contract.Unit, h contract.Handle) (string, error) {
	c, err := e.verify(ctx, u, h)

	switch {
	case err != nil:
		return "", err
	case c == nil:
		return contract.UnitMissing, nil
	case c.State.Running || (h["completed"] == "true" && c.State.ExitCode == 0):
		return contract.UnitRunning, nil
	default:
		return contract.UnitExited, nil
	}
}

// Stop implements [contract.Engine].
func (e Engine) Stop(ctx context.Context, u contract.Unit, h contract.Handle) error {
	c, err := e.verify(ctx, u, h)
	if err != nil || c == nil || !c.State.Running {
		return err
	}

	_, err = e.run(ctx, u.Endpoint, nil, nil, "stop", "-t", stopWait, c.ID)

	return err
}

// Remove implements [contract.Engine].
func (e Engine) Remove(ctx context.Context, u contract.Unit, h contract.Handle) error {
	c, err := e.verify(ctx, u, h)
	if err != nil || c == nil {
		return err
	}

	_, err = e.run(ctx, u.Endpoint, nil, nil, "rm", "-f", c.ID)

	return err
}

// Logs implements [contract.Engine].
func (e Engine) Logs(ctx context.Context, u contract.Unit, h contract.Handle, follow bool, w io.Writer) error {
	c, err := e.verify(ctx, u, h)
	if err != nil {
		return err
	}

	if c == nil {
		return contract.Errorf(contract.NotFound, "%s has no container", u.Name)
	}

	args := []string{"logs", c.ID}
	if follow {
		args = []string{"logs", "--follow", c.ID}
	}

	cmd := dockerCmd(ctx, u.Endpoint, args...)
	cmd.Stdout, cmd.Stderr = w, w

	if err = cmd.Run(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("docker logs %s: %w", u.Name, err)
	}

	return nil
}

// execMarker is the variable every exec's command gets, with a value of its own; the processes it starts inherit it.
const execMarker = "LOCALSPACE_EXEC"

// killMarked kills, inside a container, every process whose environment holds $1 (execMarker=value). Without sh,
// tr or grep in the image it kills nothing, as before there was a way.
const killMarked = `for e in /proc/[0-9]*/environ; do
  if tr '\0' '\n' < "$e" 2>/dev/null | grep -qx "$1"; then p=${e%/environ}; kill -KILL "${p#/proc/}" 2>/dev/null; fi
done`

const (
	// execStopTimeout bounds the exec that kills a cancelled command's processes.
	execStopTimeout = 10 * time.Second
	// execWaitDelay is how long a cancelled exec waits for docker exec to close its output.
	execWaitDelay = 5 * time.Second
)

// Exec implements [contract.Engine]. When ctx ends, killing docker exec is not enough: Docker has no way to stop
// an exec, so the command would keep running in the container (moby/moby#9098). Every process the command starts
// inherits its marker, and a second exec kills those that carry it.
func (e Engine) Exec(
	ctx context.Context,
	u contract.Unit,
	h contract.Handle,
	argv []string,
	stdio contract.Stdio,
) (int, error) {
	c, err := e.verify(ctx, u, h)
	if err != nil {
		return 0, err
	}

	if c == nil || !c.State.Running {
		return 0, contract.Errorf(contract.Conflict, "%s is not running; run lo up first", u.Name)
	}

	args := []string{"exec", "-i"}
	if f, ok := stdio.In.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		args = append(args, "-t")
	}

	marker := execMarker + "=" + rand.Text()
	args = append(args, "--env", marker, c.ID)

	cmd := dockerCmd(ctx, u.Endpoint, append(args, argv...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdio.In, stdio.Out, stdio.Err
	cmd.WaitDelay = execWaitDelay
	cmd.Cancel = func() error {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execStopTimeout)
		defer cancel()

		_ = dockerCmd(stopCtx, u.Endpoint, "exec", c.ID, "sh", "-c", killMarked, "sh", marker).Run()

		return cmd.Process.Kill()
	}

	err = cmd.Run()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode(), nil
	}

	if err != nil {
		return 0, fmt.Errorf("docker exec %s: %w", u.Name, err)
	}

	return 0, nil
}

// RunOnce implements [contract.Engine].
func (e Engine) RunOnce(ctx context.Context, u contract.Unit, argv []string, stdin io.Reader) (string, error) {
	image, err := e.image(ctx, u)
	if err != nil {
		return "", err
	}

	if !u.HostNetwork {
		if err = e.ensureNetwork(ctx, u.Endpoint, u.Owner, network(u)); err != nil {
			return "", err
		}
	}

	args := append([]string{"run", "--rm", "-i"}, hostFlags(u)...)
	if u.HostNetwork {
		args = append(args, "--network", "host")
	} else {
		args = append(args, "--network", network(u))
	}

	args = append(args, passFlags(u)...)

	args = append(append(args, "--entrypoint", ""), image)
	args = append(args, argv...)

	return e.run(ctx, u.Endpoint, u.Env, stdin, args...)
}

// volumeLabels inspects volume name and returns its labels; docker's error says when there is no such volume.
func (e Engine) volumeLabels(ctx context.Context, endpoint, name string) (map[string]string, error) {
	out, err := e.run(ctx, endpoint, nil, nil, "volume", "inspect", formatFlag, "{{json .Labels}}", name)
	if err != nil {
		return nil, err
	}

	var labels map[string]string
	_ = json.Unmarshal([]byte(out), &labels)

	return labels, nil
}

// EnsureVolume implements [contract.Engine].
func (e Engine) EnsureVolume(ctx context.Context, endpoint, owner, name string) (bool, error) {
	labels, err := e.volumeLabels(ctx, endpoint, name)
	if err == nil {
		if labels[labelOwner] != owner {
			return false, contract.Errorf(contract.Conflict,
				"volume %s exists without label %s=%s; localspace did not create it", name, labelOwner, owner)
		}

		return false, nil
	}

	if _, err = e.run(ctx, endpoint, nil, nil, "volume", "create", labelFlag, labelOwner+"="+owner, name); err != nil {
		return false, err
	}

	return true, nil
}

// RemoveVolume implements [contract.Engine].
func (e Engine) RemoveVolume(ctx context.Context, endpoint, owner, name string) error {
	labels, err := e.volumeLabels(ctx, endpoint, name)
	if err != nil {
		if strings.Contains(err.Error(), "No such") {
			return nil
		}

		return err
	}

	if labels[labelOwner] != owner {
		return contract.Errorf(contract.Conflict, "volume %s lacks label %s=%s; left untouched", name, labelOwner,
			owner)
	}

	_, err = e.run(ctx, endpoint, nil, nil, "volume", "rm", name)

	return err
}

// RemoveOwner implements [contract.Engine]: the owner's networks, volumes and built images. Images go by tag, as
// identical builds of several services share one image.
func (e Engine) RemoveOwner(ctx context.Context, endpoint, owner string) error {
	filter := "label=" + labelOwner + "=" + owner

	for _, kind := range []string{"network", "volume", "image"} {
		args := []string{kind, "ls", "-q", "--filter", filter}
		if kind == "image" {
			args = []string{kind, "ls", "--filter", filter, formatFlag, "{{.Repository}}:{{.Tag}}"}
		}

		out, err := e.run(ctx, endpoint, nil, nil, args...)
		if err != nil {
			return err
		}

		for name := range strings.FieldsSeq(out) {
			if _, err = e.run(ctx, endpoint, nil, nil, kind, "rm", name); err != nil {
				return err
			}
		}
	}

	return nil
}

// VolumeSizes implements [contract.VolumeSizer] through `docker system df -v`, which measures every volume of the
// endpoint at once and takes a second or two; callers ask for it on demand, never on every view.
func (e Engine) VolumeSizes(ctx context.Context, endpoint string) (map[string]int64, error) {
	out, err := e.run(ctx, endpoint, nil, nil, "system", "df", "-v", formatFlag, "{{json .Volumes}}")
	if err != nil {
		return nil, err
	}

	var volumes []struct {
		Name string `json:"Name"`
		Size string `json:"Size"`
	}
	if err = json.Unmarshal([]byte(out), &volumes); err != nil {
		return nil, fmt.Errorf("read docker system df: %w", err)
	}

	sizes := make(map[string]int64, len(volumes))

	for _, v := range volumes {
		// Docker writes sizes in decimal units ("12.3MB"); a size it could not measure ("N/A") is left out.
		if n, sizeErr := units.FromHumanSize(v.Size); sizeErr == nil {
			sizes[v.Name] = n
		}
	}

	return sizes, nil
}
