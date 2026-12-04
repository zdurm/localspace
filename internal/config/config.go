// Package config reads the machine settings: what runs a template on this machine.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/sanlilab/localspace/internal/contract"
)

// Settings are ~/.config/localspace/config.yaml.
type Settings struct {
	Connections Connections `yaml:"connections"`

	Engines   Engines                     `yaml:"engines"`
	Proxy     ProxySettings               `yaml:"proxy"`
	UI        UISettings                  `yaml:"ui"`
	MCP       MCPSettings                 `yaml:"mcp"`
	Logs      LogSettings                 `yaml:"logs"`
	Usage     UsageSettings               `yaml:"usage"`
	Secrets   string                      `yaml:"secrets"`
	Ports     string                      `yaml:"ports"`
	Templates []string                    `yaml:"templates"`
	Resources map[string]ResourceDefaults `yaml:"resources"`
}

// Engines choose what runs each kind of service.
type Engines struct {
	Container string `yaml:"container"`
	Process   string `yaml:"process"`
}

// ResourceDefaults choose how a resource kind is isolated per workspace.
type ResourceDefaults struct {
	Isolation string `yaml:"isolation"`
	Server    string `yaml:"server"`
}

// Defaults of settings that are not the proxy's (see proxy.go for those).
const (
	DefaultUIPort = 7090
	// DefaultLogRuns is how many earlier runs of each unit keep their log.
	DefaultLogRuns = 20
)

// UISettings choose where `lo ui serve` listens on 127.0.0.1.
type UISettings struct {
	Port int `yaml:"port"`
}

// MCPSettings choose whether `lo mcp` serves coding agents. It is off until turned on: it lets an agent start,
// stop and run commands in workspaces.
type MCPSettings struct {
	Enabled bool `yaml:"enabled"`
}

// LogSettings choose whether a unit's log is kept when it starts again, and for how many runs.
type LogSettings struct {
	// History is on unless set to false.
	History *bool `yaml:"history"`
	Keep    int   `yaml:"keep"`
}

// KeepsHistory reports whether earlier runs' logs are kept.
func (l LogSettings) KeepsHistory() bool {
	return l.History == nil || *l.History
}

// UsageSettings choose whether what workspaces use is recorded, for each template's averages and the question
// before a start the machine looks short for.
type UsageSettings struct {
	// Record is on unless set to false.
	Record *bool `yaml:"record"`
}

// Records reports whether usage is recorded.
func (u UsageSettings) Records() bool {
	return u.Record == nil || *u.Record
}

// UsageRecordEvery is how often a long-running command, such as lo ui serve or lo mcp, records what the running
// workspaces use.
const UsageRecordEvery = 5 * time.Minute

const homeMode = 0o700

// Dir is the configuration directory: $XDG_CONFIG_HOME/localspace, or ~/.config/localspace.
func Dir() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "localspace"), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home directory: %w", err)
	}

	return filepath.Join(home, ".config", "localspace"), nil
}

// Home is where localspace keeps what it creates and manages: $LOCALSPACE_HOME, or ~/.localspace.
func Home() (string, error) {
	if home := os.Getenv("LOCALSPACE_HOME"); home != "" {
		return home, nil
	}

	return defaultHome()
}

func defaultHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home directory: %w", err)
	}

	return filepath.Join(home, ".localspace"), nil
}

// EnsureHome creates [Home], readable by the user only, and returns it.
func EnsureHome() (string, error) {
	home, err := Home()
	if err != nil {
		return "", err
	}

	if err = os.MkdirAll(home, homeMode); err != nil {
		return "", fmt.Errorf("create %s: %w", home, err)
	}

	return home, nil
}

// Load reads config.yaml from Dir; see [LoadFile].
func Load() (Settings, error) {
	file, err := Path()
	if err != nil {
		return Settings{}, err
	}

	return LoadFile(file)
}

// LoadFile reads the settings file at file. A missing file means the defaults; template directories default to
// templates beside it, and a leading ~/ in them is the home directory.
func LoadFile(file string) (Settings, error) {
	dir := filepath.Dir(file)

	// Decoding keeps what the file does not set, so the defaults that are not zero values go in first.
	s := Settings{Proxy: ProxySettings{HTTPS: DefaultHTTPS}}

	src, err := os.ReadFile(file)

	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return Settings{}, fmt.Errorf("read %s: %w", file, err)
	default:
		dec := yaml.NewDecoder(bytes.NewReader(src))
		dec.KnownFields(true)

		if decErr := dec.Decode(&s); decErr != nil && !errors.Is(decErr, io.EOF) {
			return Settings{}, contract.Errorf(contract.Invalid, "%s: %w", file, decErr)
		}
	}

	if s.UI.Port == 0 {
		s.UI.Port = DefaultUIPort
	}

	if s.Logs.Keep <= 0 {
		s.Logs.Keep = DefaultLogRuns
	}

	s.Proxy = s.Proxy.WithDefaults()

	if err = s.Proxy.Validate(); err != nil {
		return Settings{}, contract.Errorf(contract.Invalid, "%s: %w", file, err)
	}

	if err = s.Connections.Validate(); err != nil {
		return Settings{}, err
	}
	if len(s.Templates) == 0 {
		s.Templates = []string{filepath.Join(dir, "templates")}
	}

	for i, t := range s.Templates {
		s.Templates[i] = ExpandHome(t)
	}

	return s, nil
}

// ExpandHome turns a leading ~/ into the user's home directory; path is returned as it is when it has none or the
// home directory is unknown.
func ExpandHome(path string) string {
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok {
		return path
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}

	return filepath.Join(home, rest)
}
