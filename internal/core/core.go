// Package core is the orchestration module: it plans and applies workspaces from templates and keeps their state.
// It returns contract values only; the kernel's CLI and the ui module's API render them.
package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/samber/do/v2"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/source"
	"github.com/sanlilab/localspace/internal/core/state"
	"github.com/sanlilab/localspace/internal/core/template"
	"github.com/sanlilab/localspace/internal/kernel"
)

// ServiceName is the name the core is provided under in the kernel's injector.
const ServiceName = contract.CoreService

// Module plugs the core into the kernel.
type Module struct{}

// Name implements [kernel.Module].
func (Module) Name() string { return ServiceName }

// Register provides the core and adds its commands.
func (Module) Register(r *kernel.Registrar) error {
	do.ProvideNamed(r.Injector(), ServiceName, func(i do.Injector) (contract.Core, error) {
		file, err := config.Path()
		if err != nil {
			return nil, err
		}

		settings, err := config.LoadFile(file)
		if err != nil {
			return nil, err
		}

		home, err := config.EnsureHome()
		if err != nil {
			return nil, err
		}

		store, err := state.Open(context.Background(), filepath.Join(home, "localspace.db"))
		if err != nil {
			return nil, err
		}

		c := New(settings, home, store, i)
		c.watchConfig(file)

		return c, nil
	})
	do.ProvideNamed(r.Injector(), contract.UsersService, func(i do.Injector) (contract.ProviderUsers, error) {
		return coreOf(i)
	})

	for _, c := range commands(r.Injector()) {
		r.Command(c)
	}

	registerChecks(r)

	return nil
}

// Core implements [contract.Core].
type Core struct {
	connectionsMu sync.Mutex

	settings config.Settings
	// proxyMu guards cached proxy/connection settings and the watched config file.
	// Read them through proxySettings or connectionSettings.
	proxyMu sync.RWMutex
	// configFile, when set, is config.yaml; routing settings reload when its stamp changes.
	configFile  string
	configStamp fileStamp
	home        string
	store       *state.Store
	i           do.Injector
	// capacities caches each engine endpoint's capacity ("engine endpoint" → contract.Capacity).
	capacities sync.Map
	// remotes caches each repository's origin remote (repository directory → contract.Remote).
	remotes sync.Map
	// recording is whether usage is recorded: the settings' usage.record, as SetUsage last saved it.
	recording atomic.Bool
	// free is the memory the machine has available and what the filesystem of a path has free.
	free func(ctx context.Context, path string) (uint64, uint64, error)
}

// New returns a core for the machine settings, keeping its files in home and its state in store; it reaches
// engines, resources, secret stores and the proxy through the injector i.
func New(settings config.Settings, home string, store *state.Store, i do.Injector) *Core {
	c := &Core{settings: settings, home: home, store: store, i: i, free: hostFree}
	c.recording.Store(settings.Usage.Records())

	return c
}

// Shutdown closes the state; the kernel's injector calls it after every command.
func (c *Core) Shutdown(ctx context.Context) error {
	if c.store == nil {
		return nil
	}

	return c.store.Shutdown(ctx)
}

// ValidateTemplate implements [contract.Core].
func (c *Core) ValidateTemplate(_ context.Context, name string) (contract.TemplateReport, error) {
	dir, err := c.findTemplate(name)
	if err != nil {
		return contract.TemplateReport{}, err
	}

	return template.Validate(dir, c.kinds())
}

// TemplateBranches implements [contract.Core].
func (c *Core) TemplateBranches(ctx context.Context, name, match string) ([]contract.RepoBranches, error) {
	dir, err := c.findTemplate(name)
	if err != nil {
		return nil, err
	}

	t, _, err := template.Load(dir, filepath.Join(dir, template.FileName), template.TemplateMode, c.kinds())
	if err != nil {
		return nil, err
	}

	return source.Branches(ctx, t, match)
}

// findTemplate returns the directory of the template called name, refusing a name found in more than one template
// directory rather than picking one.
func (c *Core) findTemplate(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", contract.Errorf(contract.Invalid, "%q is not a template name", name)
	}

	var found []string

	for _, dir := range c.settings.Templates {
		candidate := filepath.Join(dir, name)

		_, err := os.Stat(filepath.Join(candidate, template.FileName))

		switch {
		case err == nil:
			found = append(found, candidate)
		case !errors.Is(err, fs.ErrNotExist):
			return "", fmt.Errorf("look for template %s: %w", name, err)
		}
	}

	switch len(found) {
	case 0:
		return "", contract.Errorf(
			contract.NotFound,
			"no template %q in %s",
			name,
			strings.Join(c.settings.Templates, ", "),
		)
	case 1:
		return found[0], nil
	default:
		return "", contract.Errorf(contract.Conflict, "template %q is in both %s; rename one",
			name, strings.Join(found, " and "))
	}
}
