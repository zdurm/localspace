// Package template reads a template's localspace.yaml and checks it statically: fields, values and references, each
// problem reported at the line it is about.
package template

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"go.yaml.in/yaml/v3"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/ref"
)

// FileName is the template file inside a template's directory.
const FileName = "localspace.yaml"

// RepoFileName is the template file at the root of a repository in worktree mode.
const RepoFileName = ".localspace.yaml"

// Mode says how a template file is used.
type Mode int

const (
	// TemplateMode is a template directory: every service names its repo.
	TemplateMode Mode = iota
	// WorktreeMode is a repository's .localspace.yaml: every service runs from the worktree holding it.
	WorktreeMode
)

// Template is a template's localspace.yaml.
type Import struct {
	Connection string `yaml:"connection"`

	Workspace string `yaml:"workspace"`
	Service   string `yaml:"service"`
	Fallback  string `yaml:"fallback"`
	AutoStart bool   `yaml:"auto_start"`
}

type Template struct {
	Group string `yaml:"group"`

	Imports map[string]Import `yaml:"imports"`

	Defaults Defaults          `yaml:"defaults"`
	Repos    map[string]string `yaml:"repos"`
	// HTTPS is nil when the template does not say, which leaves the scheme to the machine settings.
	HTTPS     *bool               `yaml:"https"`
	Services  map[string]Service  `yaml:"services"`
	Resources map[string]Resource `yaml:"resources"`
}

// TLS reports whether the template's public URLs are HTTPS: what the template says, else machine, the machine
// settings' default.
func (t Template) TLS(machine bool) bool {
	if t.HTTPS != nil {
		return *t.HTTPS
	}

	return machine
}

// Defaults apply to every service unless a workspace chooses otherwise.
type Defaults struct {
	Ref string `yaml:"ref"`
}

// Service is one process or container of the system.
type ServiceMount struct {
	Source   string `yaml:"source"`
	Target   string `yaml:"target"`
	Bind     bool   `yaml:"bind"`
	ReadOnly bool   `yaml:"read_only"`
	External bool   `yaml:"external"`
}

type Service struct {
	Platform   string         `yaml:"platform"`
	WorkDir    string         `yaml:"working_dir"`
	CapAdd     []string       `yaml:"cap_add"`
	OneShot    bool           `yaml:"oneshot"`
	Args       []string       `yaml:"args"`
	Entrypoint string         `yaml:"entrypoint"`
	Volumes    []ServiceMount `yaml:"volumes"`
	Publish    []int          `yaml:"publish"`
	PublishUDP []int          `yaml:"publish_udp"`
	DependsOn  []string       `yaml:"depends_on"`

	// Image runs a prebuilt container image, such as chrislusf/seaweedfs:4.55, instead of code from a repo.
	Image     string            `yaml:"image"`
	Repo      string            `yaml:"repo"`
	Dir       string            `yaml:"dir"`
	Run       string            `yaml:"run"`
	Command   string            `yaml:"command"`
	Setup     string            `yaml:"setup"`
	Port      int               `yaml:"port"`
	Expose    bool              `yaml:"expose"`
	Hostname  string            `yaml:"hostname"`
	Env       map[string]string `yaml:"env"`
	Ready     string            `yaml:"ready"`
	OnSwitch  string            `yaml:"on_switch"`
	RebuildOn []string          `yaml:"rebuild_on"`
	// Shareable lets workspaces share one instance of the service; the template's author asserts it depends on
	// nothing a workspace owns. Shared shares it by default and implies Shareable.
	Shareable bool              `yaml:"shareable"`
	Shared    bool              `yaml:"shared"`
	Mounts    map[string]string `yaml:"mounts"`
}

// CanShare reports whether workspaces may share the service: only when its template says so.
func (s Service) CanShare() bool {
	return s.Shareable || s.Shared
}

// FromSource reports whether the service runs code from a source, a repo or the worktree, rather than an image.
func (s Service) FromSource() bool {
	return s.Image == ""
}

// SourceServices are the template's services that run code from a source, sorted.
func (t Template) SourceServices() []string {
	return lo.Filter(slices.Sorted(maps.Keys(t.Services)), func(name string, _ int) bool {
		return t.Services[name].FromSource()
	})
}

// RunKind is the run kind the service's unit records: a workspace's effective template names it for every
// service; a template read as written gives container when it names none.
func (s Service) RunKind() contract.RunKind {
	if s.Run == runProcess {
		return contract.RunProcess
	}

	return contract.RunContainer
}

// References are the names, of services and resources, that s's env refers to. A value that does not scan was
// reported when the template loaded.
func (s Service) References() map[string]bool {
	out := map[string]bool{}
	for _, target := range s.DependsOn {
		out[target] = true
	}

	for _, v := range s.Env {
		refs, _ := ref.Scan(v)
		for _, r := range refs {
			if r.Kind == ref.Attr {
				out[r.Name] = true
			}
		}
	}

	return out
}

// Reaches are what s refers to in its env and the volumes it mounts.
func (s Service) Reaches() map[string]bool {
	out := s.References()
	for res := range s.Mounts {
		out[res] = true
	}

	return out
}

// ResourcesOf are the resources of t that service name reaches, sorted.
func (t Template) ResourcesOf(name string) []string {
	return lo.Filter(slices.Sorted(maps.Keys(t.Services[name].Reaches())), func(target string, _ int) bool {
		_, isResource := t.Resources[target]

		return isResource
	})
}

// Switch actions: what `lo set` does to a service whose source changed.
const (
	SwitchRestart = "restart"
	SwitchRebuild = "rebuild"
	SwitchNone    = "none"
)

// SwitchAction is what `lo set` does to s when changed paths differ between its old and new source: rebuild when
// one matches rebuild_on (a pattern, or a directory ending in /), else on_switch, restart by default.
func (s Service) SwitchAction(changed []string) string {
	for _, p := range changed {
		for _, pattern := range s.RebuildOn {
			if matched, _ := path.Match(pattern, p); matched ||
				(strings.HasSuffix(pattern, "/") && strings.HasPrefix(p, pattern)) {
				return SwitchRebuild
			}
		}
	}

	if s.OnSwitch == "" {
		return SwitchRestart
	}

	return s.OnSwitch
}

// Resource is a stateful dependency created per workspace.
type Resource struct {
	Kind         string `yaml:"kind"`
	Version      int    `yaml:"version"`
	Image        string `yaml:"image"`
	Seed         Seed   `yaml:"seed"`
	ReadonlyRole bool   `yaml:"readonly_role"`
}

const (
	runContainer = "container"
	runProcess   = "process"
	attrName     = "name"
	kindPostgres = "postgres"
	kindMongo    = "mongo"
	kindS3       = "s3"
	kindVolume   = "volume"
)

var (
	// Service and resource keys become container aliases and host names, so they must be DNS labels.
	keyPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// Decoder messages: "line 11: field exspose not found in type template.Service" and "yaml: line 5: ...".
	unknownField = regexp.MustCompile(`^line (\d+): field (\S+) not found in type \S+$`)
	lineMessage  = regexp.MustCompile(`^(?:yaml: )?line (\d+): (.*)$`)
)

// Kinds are the resource kinds a template may use: the installed resource providers, built in or from plugins.
type Kinds interface {
	// Attributes lists what references may read from kind; false when no provider of kind is installed.
	Attributes(kind string) ([]string, bool)
	// Names lists the installed kinds.
	Names() []string
}

// KindMap is a fixed set of [Kinds]: kind → attributes.
type KindMap map[string][]string

// Attributes implements [Kinds].
func (m KindMap) Attributes(kind string) ([]string, bool) {
	attrs, ok := m[kind]

	return attrs, ok
}

// Names implements [Kinds].
func (m KindMap) Names() []string { return slices.Sorted(maps.Keys(m)) }

// Validate reads dir/localspace.yaml and returns every problem in it, given the installed resource kinds. The error
// is for a template that cannot be found or read; problems in a template that can be read are in the report.
func Validate(dir string, kinds Kinds) (contract.TemplateReport, error) {
	_, report, err := Load(dir, filepath.Join(dir, FileName), TemplateMode, kinds)

	return report, err
}

// Load reads file, a template whose relative paths resolve against dir, and checks it for mode against the
// installed resource kinds. The template is usable only when the report has no problems. The error is for a file
// that cannot be found or read.
func Load(dir, file string, mode Mode, kinds Kinds) (Template, contract.TemplateReport, error) {
	report := contract.TemplateReport{Template: filepath.Base(dir), File: file, Problems: []contract.Problem{}}

	src, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return Template{}, report, contract.Errorf(contract.NotFound, "no %s in %s", filepath.Base(file), dir)
	}

	if err != nil {
		return Template{}, report, fmt.Errorf("read template: %w", err)
	}

	c := &checker{dir: dir, mode: mode, kinds: kinds, report: &report}
	c.parse(src)

	slices.SortStableFunc(report.Problems, func(a, b contract.Problem) int { return a.Line - b.Line })

	return c.t, report, nil
}

// Path turns a template path into a file path: relative to the template's directory dir, or under ~/.
func Path(dir, p string) string {
	p = config.ExpandHome(p)
	if filepath.IsAbs(p) {
		return p
	}

	return filepath.Join(dir, p)
}

type checker struct {
	dir    string
	mode   Mode
	kinds  Kinds
	root   *yaml.Node
	t      Template
	report *contract.TemplateReport
}

// parse decodes src strictly, recording unknown fields and wrong types as problems, then checks what it decoded.
func (c *checker) parse(src []byte) {
	var root yaml.Node
	if err := yaml.Unmarshal(src, &root); err != nil {
		c.addDecodeError(err.Error())

		return
	}

	c.root = &root

	dec := yaml.NewDecoder(bytes.NewReader(src))
	dec.KnownFields(true)

	err := dec.Decode(&c.t)

	var typeErr *yaml.TypeError

	switch {
	case errors.Is(err, io.EOF):
		c.addf(nil, "the template is empty")

		return
	case errors.As(err, &typeErr):
		for _, msg := range typeErr.Errors {
			c.addDecodeError(msg)
		}
	case err != nil:
		c.addDecodeError(err.Error())

		return
	}

	if c.mode == WorktreeMode && len(c.t.Repos) > 0 {
		c.addf([]string{"repos"}, "repos are not used in %s; every service runs from this worktree", RepoFileName)
	}

	for alias, target := range c.t.Imports {
		if strings.Contains(target.Workspace, "{scope}") && c.t.Group == "" {
			c.addf([]string{"imports", alias}, "{scope} imports require a group")
		}
	}
	c.checkServices()
	c.checkResources()
}

func (c *checker) addDecodeError(msg string) {
	if m := unknownField.FindStringSubmatch(msg); m != nil {
		line, _ := strconv.Atoi(m[1])
		c.report.Problems = append(c.report.Problems, contract.Problem{
			Line: line, Message: fmt.Sprintf("unknown field %q", m[2]),
		})

		return
	}

	if m := lineMessage.FindStringSubmatch(msg); m != nil {
		line, _ := strconv.Atoi(m[1])
		c.report.Problems = append(c.report.Problems, contract.Problem{Line: line, Message: m[2]})

		return
	}

	c.report.Problems = append(c.report.Problems, contract.Problem{Message: msg})
}

// addf records a problem at the value found at path, or at the closest enclosing node that exists.
func (c *checker) addf(path []string, format string, args ...any) {
	p := contract.Problem{Path: strings.Join(path, "."), Message: fmt.Sprintf(format, args...)}
	if n := c.node(path); n != nil {
		p.Line, p.Column = n.Line, n.Column
	}

	c.report.Problems = append(c.report.Problems, p)
}

// node returns the value at path, or the deepest node on the way to it.
func (c *checker) node(path []string) *yaml.Node {
	if c.root == nil || len(c.root.Content) == 0 {
		return nil
	}

	n := c.root.Content[0]

	for _, key := range path {
		next := valueOf(n, key)
		if next == nil {
			return n
		}

		n = next
	}

	return n
}

func valueOf(mapping *yaml.Node, key string) *yaml.Node {
	if mapping.Kind != yaml.MappingNode {
		return nil
	}

	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}

	return nil
}

func (c *checker) checkServices() {
	for _, name := range slices.Sorted(maps.Keys(c.t.Services)) {
		at := func(field ...string) []string { return append([]string{"services", name}, field...) }
		s := c.t.Services[name]

		c.checkKey(at(), name)

		if _, isResource := c.t.Resources[name]; isResource {
			c.addf(at(), "%q is both a service and a resource, so references to it are ambiguous", name)
		}

		c.checkSource(at, name, s)
		c.checkRun(at, s)
		if s.Platform != "" && s.Platform != "linux/amd64" && s.Platform != "linux/arm64" {
			c.addf(at("platform"), "platform must be linux/amd64 or linux/arm64")
		}
		if s.WorkDir != "" && !filepath.IsAbs(s.WorkDir) {
			c.addf(at("working_dir"), "working_dir must be absolute")
		}
		for _, capability := range s.CapAdd {
			if capability != "SYS_ADMIN" {
				c.addf(at("cap_add"), "unsupported capability %q", capability)
			}
		}

		if s.OneShot && (s.FromSource() || s.Expose || s.Port > 0) {
			c.addf(at("oneshot"), "oneshot needs an image service without ports or exposure")
		}
		c.checkMounts(at, s)
		for _, target := range s.DependsOn {
			if _, ok := c.t.Services[target]; !ok {
				if _, resource := c.t.Resources[target]; !resource {
					c.addf(at("depends_on"), "unknown dependency %q", target)
				}
			}
		}
		if s.Command != "" && len(s.Args) > 0 {
			c.addf(at("args"), "args and command cannot be combined")
		}
		if s.Run == runProcess && (len(s.Volumes) > 0 || len(s.Args) > 0 || s.Entrypoint != "" || len(s.Publish) > 0 || len(s.PublishUDP) > 0 || s.Platform != "" || s.WorkDir != "" || len(s.CapAdd) > 0) {
			c.addf(at(), "container options cannot be used for a process")
		}
		for _, mount := range s.Volumes {
			if !filepath.IsAbs(mount.Target) || mount.Source == "" || strings.ContainsAny(mount.Source+mount.Target, ":\n\r") {
				c.addf(at("volumes"), "mounts need a source and an absolute target without colons or newlines")
			}
			if mount.Bind && !filepath.IsAbs(mount.Source) {
				c.addf(at("volumes"), "bind mount source must be absolute")
			}
			if !mount.Bind && !mount.External {
				c.addf(at("volumes"), "named volumes must be explicitly external; use mounts for managed resources")
			}
		}
		for _, port := range append(slices.Clone(s.Publish), s.PublishUDP...) {
			if port < 1 || port > contract.MaxPort {
				c.addf(at("publish"), "invalid published port %d", port)
			}
		}

		for _, key := range slices.Sorted(maps.Keys(s.Env)) {
			c.checkValue(at("env", key), s.Env[key])
		}
	}
}

func (c *checker) checkSource(at func(...string) []string, name string, s Service) {
	if !s.FromSource() {
		c.checkImage(at, s)

		return
	}

	switch {
	case c.mode == WorktreeMode:
		if s.Repo != "" {
			c.addf(at("repo"), "repos are not used in %s; every service runs from this worktree", RepoFileName)
		}
	case s.Repo == "":
		c.addf(at(), "service %q needs a repo", name)
	case c.t.Repos[s.Repo] == "":
		c.addf(at("repo"), "unknown repo %q; repos are listed under repos", s.Repo)
	}

	if s.Dir != "" && !filepath.IsLocal(s.Dir) {
		c.addf(at("dir"), "dir %q must stay inside the repository", s.Dir)
	}
}

// checkImage refuses what only code from a source has: a repo and a directory in it, running on the host, the
// setup and rebuild rules of a source that changes.
func (c *checker) checkImage(at func(...string) []string, s Service) {
	for _, f := range []struct {
		name string
		set  bool
	}{
		{"repo", s.Repo != ""},
		{"dir", s.Dir != ""},
		{"setup", s.Setup != ""},
		{"rebuild_on", len(s.RebuildOn) > 0},
		{"on_switch", s.OnSwitch != ""},
	} {
		if f.set {
			c.addf(at(f.name), "%s is for services built from a source; an image service runs %s as it is", f.name,
				s.Image)
		}
	}

	if s.Run == runProcess {
		c.addf(at("run"), "an image runs as a container; drop run: process")
	}
}

func (c *checker) checkRun(at func(...string) []string, s Service) {
	switch s.Run {
	case "", runContainer, runProcess:
	default:
		c.addf(at("run"), "unknown run %q; use container or process", s.Run)
	}

	if s.Port < 0 || s.Port > contract.MaxPort {
		c.addf(at("port"), "port %d is out of range", s.Port)
	}

	if s.Hostname != "" {
		if !s.Expose {
			c.addf(at("hostname"), "hostname needs expose: true")
		}
		if len(s.Hostname) > 253 || !strings.Contains(s.Hostname, ".") {
			c.addf(at("hostname"), "hostname must be a fully qualified DNS name")
		}
		for _, label := range strings.Split(s.Hostname, ".") {
			if !keyPattern.MatchString(label) {
				c.addf(at("hostname"), "hostname contains an invalid DNS label")
				break
			}
		}
		if s.CanShare() {
			c.addf(at("hostname"), "a fixed hostname cannot be shared")
		}
	}
	if s.Expose && s.Port == 0 {
		c.addf(at("expose"), "expose needs a port")
	}

	switch s.OnSwitch {
	case "", SwitchRestart, SwitchRebuild, SwitchNone:
	default:
		c.addf(at("on_switch"), "unknown on_switch %q; use restart, rebuild or none", s.OnSwitch)
	}
}

func (c *checker) checkMounts(at func(...string) []string, s Service) {
	if len(s.Mounts) > 0 && s.Run == runProcess {
		c.addf(at("mounts"), "mounts are for run: container; a process uses the host's files")
	}

	for _, res := range slices.Sorted(maps.Keys(s.Mounts)) {
		if r, ok := c.t.Resources[res]; !ok || r.Kind != kindVolume {
			c.addf(at("mounts", res), "%q is not a volume resource; only volumes can be mounted", res)
		}

		if !path.IsAbs(s.Mounts[res]) {
			c.addf(at("mounts", res), "mount path %q must be an absolute path in the container", s.Mounts[res])
		}
	}
}

func (c *checker) checkResources() {
	for _, name := range slices.Sorted(maps.Keys(c.t.Resources)) {
		at := func(field ...string) []string { return append([]string{"resources", name}, field...) }
		r := c.t.Resources[name]

		c.checkKey(at(), name)

		if _, known := c.kinds.Attributes(r.Kind); !known {
			if r.Kind == "" {
				c.addf(at(), "resource %q needs a kind", name)
			} else {
				c.addf(at("kind"), "unknown resource kind %q; installed: %s", r.Kind,
					strings.Join(c.kinds.Names(), ", "))
			}
		}

		if r.ReadonlyRole && r.Kind != kindPostgres {
			c.addf(at("readonly_role"), "readonly_role is only for postgres")
		}
		if r.Image != "" && r.Kind != kindPostgres {
			c.addf(at("image"), "image is only supported for postgres instance resources")
		}

		if !r.Seed.IsZero() {
			c.checkSeed(at, name, r)
		}
	}
}

func (c *checker) checkSeed(at func(...string) []string, name string, r Resource) {
	if r.Seed.File != "" {
		c.checkSeedFile(at, r)
	}

	if r.Seed.Run == "" {
		if r.Seed.Service != "" {
			c.addf(at("seed", "service"), "the seed names a service but no command to run in it")
		}

		return
	}

	s, ok := c.t.Services[r.Seed.Service]

	switch {
	case r.Seed.Service == "":
		c.addf(
			at("seed", "service"),
			"a seed command needs the service it runs in, such as the one whose code seeds it",
		)
	case !ok:
		c.addf(at("seed", "service"), "the seed runs in %q, which is not a service of the template", r.Seed.Service)
	case !s.Reaches()[name]:
		c.addf(
			at("seed", "service"),
			"%s does not reference %s in its env or mounts, so its seed command cannot reach it",
			r.Seed.Service,
			name,
		)
	}
}

func (c *checker) checkSeedFile(at func(...string) []string, r Resource) {
	file := r.Seed.File

	switch r.Kind {
	case kindPostgres:
		if !strings.HasSuffix(file, ".sql") && !strings.HasSuffix(file, ".sql.gz") {
			c.addf(at("seed"), "a postgres seed file is a .sql or .sql.gz dump")
		}
	case kindVolume:
		if !strings.HasSuffix(file, ".tar.gz") && !strings.HasSuffix(file, ".tgz") {
			c.addf(at("seed"), "a volume seed file is a .tar.gz or .tgz archive")
		}
	case "redis", kindMongo, kindS3:
		c.addf(at("seed"), "%s takes no seed file; seed it with a command (run and service)", r.Kind)

		return
	}

	if _, err := os.Stat(Path(c.dir, file)); err != nil {
		c.addf(at("seed"), "seed %s does not exist", file)
	}
}

func (c *checker) checkKey(path []string, name string) {
	if !keyPattern.MatchString(name) {
		c.addf(path, "%q must be lowercase letters, digits and dashes, as it becomes a host name", name)
	}
}

// checkValue checks every ${...} reference in an env value.
func (c *checker) checkValue(path []string, value string) {
	refs, err := ref.Scan(value)

	for _, r := range refs {
		if msg := c.checkReference(r); msg != "" {
			c.addf(path, "%s", msg)
		}
	}

	if err != nil {
		c.addf(path, "%s", err.Error())
	}
}

// checkReference returns what is wrong with r, or "".
func (c *checker) checkReference(r ref.Ref) string {
	switch r.Kind {
	case ref.Secret:
		if r.Path == "" {
			return "${secret:} needs a path"
		}

		return ""
	case ref.Env:
		if r.Name == "" {
			return "${env:} needs a variable name"
		}

		return ""
	case ref.Workspace:
		if !slices.Contains([]string{attrName, "slug"}, r.Attr) {
			return fmt.Sprintf("%s: workspace has name and slug", r.Raw)
		}

		return ""
	}

	if r.Attr == "" {
		return fmt.Sprintf("%s needs the form name.attribute", r.Raw)
	}

	if target, imported := c.t.Imports[r.Name]; imported {
		if target.Connection != "" {
			if target.Workspace != "" || target.Service != "" || target.Fallback != "" || target.AutoStart {
				return "connection imports cannot also define workspace, service, fallback or auto_start"
			}
			if strings.HasPrefix(r.Attr, "value.") && len(r.Attr) > len("value.") {
				return ""
			}
			return checkServiceReference(r.Name, r.Attr, Service{Port: 1, Expose: true})
		}
		if target.Workspace == "" || target.Service == "" {
			return "imports need workspace and service"
		}
		return checkServiceReference(r.Name, r.Attr, Service{Port: 1, Expose: true})
	}
	if s, isService := c.t.Services[r.Name]; isService {
		return checkServiceReference(r.Name, r.Attr, s)
	}

	if res, isResource := c.t.Resources[r.Name]; isResource {
		return checkResourceReference(r.Name, r.Attr, res, c.kinds)
	}

	return fmt.Sprintf("unknown service or resource %q", r.Name)
}

func checkServiceReference(name, attr string, s Service) string {
	switch attr {
	case "internal_url", "internal_host", "port":
		if s.Port == 0 {
			return fmt.Sprintf("%s needs service %q to have a port", attr, name)
		}
	case "public_url", "public_port", "websocket_url":
		if !s.Expose {
			return fmt.Sprintf("%s needs service %q to have expose: true", attr, name)
		}
	default:
		return fmt.Sprintf("service %q has no %s; use internal_url, internal_host, port, public_url or public_port",
			name, attr)
	}

	return ""
}

func checkResourceReference(name, attr string, r Resource, kinds Kinds) string {
	attrs, known := kinds.Attributes(r.Kind)
	if !known {
		return "" // the unknown kind is reported on the resource itself
	}

	if !slices.Contains(attrs, attr) {
		return fmt.Sprintf("%s resource %q has no %s; use %s", r.Kind, name, attr, strings.Join(attrs, ", "))
	}

	if attr == "readonly_url" && !r.ReadonlyRole {
		return fmt.Sprintf("readonly_url needs resource %q to have readonly_role: true", name)
	}

	return ""
}
