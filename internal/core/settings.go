package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/sanlilab/localspace/internal/config"
	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/state/db"
)

// Settings implements [contract.Core].
// The DNS server's state and the CA's trust are each a docker or keychain command (~20 and ~10 ms), so they are
// read in parallel.
func (c *Core) Settings(ctx context.Context) (contract.Settings, error) {
	set := c.proxySettings()

	var (
		wg                 sync.WaitGroup
		dns                contract.DNSStatus
		ca                 *contract.CAStatus
		restart            []string
		dnsErr, restartErr error
	)

	wg.Go(func() { dns, dnsErr = c.DNS(ctx) })
	// The CA is shown when there is one; not reaching it (Docker down) leaves the rest of the settings readable.
	wg.Go(func() { ca, _ = c.CA(ctx) })
	wg.Go(func() { restart, restartErr = c.restartNeeded(ctx) })
	wg.Wait()

	if err := errors.Join(dnsErr, restartErr); err != nil {
		return contract.Settings{}, err
	}

	return contract.Settings{
		Proxy: contract.ProxyConfig(set), DNS: dns, Example: c.example(ctx, set), CA: ca, Restart: restart,
		Usage: contract.UsageConfig{Record: c.recording.Load()}, PortNotes: c.portNotes(ctx, c.proxyPorts(ctx)),
	}, nil
}

// SetProxy implements [contract.Core].
func (c *Core) SetProxy(ctx context.Context, in contract.ProxyConfig) (contract.Settings, error) {
	old := c.proxySettings()

	next := config.ProxySettings(in)
	if next.Provider == "" {
		next.Provider = old.Provider
	}

	if err := c.validateProxy(next); err != nil {
		return contract.Settings{}, err
	}

	if next.Root != nil {
		l, err := c.loadWorkspace(ctx, next.Root.Workspace)
		if err != nil {
			return contract.Settings{}, err
		}
		s, ok := l.t.Services[next.Root.Service]
		if !ok || !s.Expose {
			return contract.Settings{}, contract.Errorf(contract.Invalid, "root target must be an exposed service")
		}
	}

	err := config.SaveProxy(next)
	if err != nil {
		return contract.Settings{}, err
	}

	c.setProxySettings(next)

	moved := next.HTTPPort != old.HTTPPort || next.HTTPSPort != old.HTTPSPort
	if moved {
		// A recorded fallback port no longer applies once the setting asks for another one.
		if err = c.forgetProxyPorts(ctx, old, next); err != nil {
			return contract.Settings{}, err
		}
	}

	if err = c.apply(ctx, applyOpts{movePorts: moved, startDNS: true}); err != nil {
		return contract.Settings{}, contract.Errorf(
			contract.Unavailable,
			"settings saved, but applying them failed: %w",
			err,
		)
	}

	return c.Settings(ctx)
}

// validateProxy checks next the way the settings file is checked, plus what only a running machine can tell: the
// provider is installed and, for ip: lan, the machine has a LAN address.
func (c *Core) validateProxy(next config.ProxySettings) error {
	if err := next.Validate(); err != nil {
		return err
	}

	// The domains added are checked against the proxy's, so a save never writes a file the next lo refuses.
	if err := c.dnsSettings().Validate(next); err != nil {
		return err
	}

	if !slices.Contains(c.installed("proxy."), next.Provider) {
		return contract.Errorf(contract.Invalid, "provider %q is not installed; installed: %s",
			next.Provider, strings.Join(c.installed("proxy."), ", "))
	}

	if next.Address == config.AddressIP && next.IP == config.IPLAN {
		if _, err := lanIP(); err != nil {
			return err
		}
	}

	return nil
}

// forgetProxyPorts drops the recorded port of each proxy port whose setting changed.
func (c *Core) forgetProxyPorts(ctx context.Context, old, next config.ProxySettings) error {
	for name, changed := range map[string]bool{
		httpName: next.HTTPPort != old.HTTPPort, httpsName: next.HTTPSPort != old.HTTPSPort,
	} {
		if !changed {
			continue
		}

		err := c.store.Q().DeletePort(ctx, db.DeletePortParams{Owner: proxyOwner, Name: name})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("forget the proxy's %s port: %w", name, err)
		}
	}

	return nil
}

// restartNeeded are the workspaces with a running service whose public URL a restart would change: it runs with the
// URL it started with, which the settings no longer make.
func (c *Core) restartNeeded(ctx context.Context) ([]string, error) {
	rows, err := c.store.Q().ListWorkspaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("read workspaces: %w", err)
	}

	var names []string

	for _, row := range rows {
		l, loadErr := c.load(ctx, row)
		if loadErr != nil {
			continue
		}

		for _, a := range c.addresses(ctx, l) {
			if a.Next != "" {
				names = append(names, row.Name)

				break
			}
		}
	}

	return names, nil
}
