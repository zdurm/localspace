package core

import (
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/samber/do/v2"
	"github.com/spf13/cobra"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/kernel"
)

func settingsCommand(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use: "settings",
		Short: "Show the machine settings that the dashboard's settings page edits: how public URLs are named, " +
			"and the DNS that they must have",
		Args: cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) (contract.Settings, error) {
				return c.Settings(cmd.Context())
			}),
			writeSettings,
		),
	}
}

func aboutCommand(i do.Injector) *cobra.Command {
	var check bool

	cmd := &cobra.Command{
		Use:   "about",
		Short: "Show the version of this localspace and where it keeps things, and look for a newer release with --check",
		Args:  cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) (contract.About, error) {
				return c.About(cmd.Context(), check)
			}),
			writeAbout,
		),
	}
	cmd.Flags().BoolVar(&check, "check", false, "look for the newest release on the release host")

	return cmd
}

func writeAbout(w io.Writer, a contract.About) error {
	if _, err := fmt.Fprintf(w, "version   %s %s/%s %s\nhome      %s\nconfig    %s\n",
		a.Version, a.OS, a.Arch, a.Go, a.Home, a.Config); err != nil {
		return err
	}

	var err error

	switch {
	case a.Update && a.Latest != nil:
		_, err = fmt.Fprintf(w, "update    %s is out: %s\n", a.Latest.Version, a.Latest.URL)
	case a.Check != "":
		_, err = fmt.Fprintf(w, "update    %s\n", a.Check)
	case a.Latest != nil:
		_, err = fmt.Fprintf(w, "update    up to date (latest %s)\n", a.Latest.Version)
	}

	return err
}

func dnsCommand(i do.Injector) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dns",
		Short: "Show if names in the domain reach this machine, and how to set that up",
		Args:  cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) (contract.DNSStatus, error) {
				return c.DNS(cmd.Context())
			}),
			writeDNSStatus,
		),
	}
	cmd.AddCommand(dnsSetupCmd(i))

	return cmd
}

// dnsSetupCmd points the system's resolver at localspace's DNS server, once. Writing the resolver file takes an
// administrator, so it runs the command DNSStatus.Runs names with sudo, which asks for the password in this terminal
// (or the settings page's, which runs this command); it shows that command first.
func dnsSetupCmd(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Send the domain's names to localspace's DNS server one time, with sudo and a password prompt",
		Args:  cobra.NoArgs,
		RunE: runCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) error {
			st, err := c.DNS(cmd.Context())
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()

			switch {
			case !st.Needed:
				_, err = fmt.Fprintln(
					out,
					"Nothing to set up: the domain is localhost or public URLs use IP addresses.",
				)

				return err
			case st.Resolver:
				_, err = fmt.Fprintf(out, "Already set up: names under .%s reach localspace's DNS server.\n", st.Domain)

				return err
			case st.Runs == "":
				return contract.Errorf(contract.Unavailable,
					"localspace does not know how to set up the resolver on this system; send .%s to 127.0.0.1",
					st.Domain)
			}

			if err = runSudo(
				cmd,
				fmt.Sprintf("Writing the resolver file for .%s with sudo:", st.Domain),
				st.Runs,
			); err != nil {
				return contract.Errorf(contract.Unavailable, "the resolver setup did not finish: %w", err)
			}

			if st, err = c.DNS(cmd.Context()); err != nil {
				return err
			}

			if !st.Resolver {
				return contract.Errorf(
					contract.Unavailable,
					"the resolver file was written but does not point at the DNS server",
				)
			}

			_, err = fmt.Fprintf(out, "Done: names under .%s now reach localspace's DNS server.\n", st.Domain)

			return err
		}),
	}
}

// runSudo shows line under intro, then runs it in this terminal, where sudo asks for the password. Callers pass
// lines localspace built from validated settings and paths, never free text.
func runSudo(cmd *cobra.Command, intro, line string) error {
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\n  %s\n", intro, line); err != nil {
		return err
	}

	sh := exec.CommandContext(cmd.Context(), "/bin/sh", "-c", line)
	sh.Stdin, sh.Stdout, sh.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()

	return sh.Run()
}

// setupCmd does this machine's one-time setup in one go: the resolver file of the domain and the trust of the proxy's
// local CA, as `lo proxy dns setup` and `lo proxy trust` would, in one shell so sudo asks for the password once.
func setupCmd(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Set up this machine one time for names in the domain and HTTPS certificates, with sudo and a password prompt",
		Args:  cobra.NoArgs,
		RunE: runCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) error {
			s, err := c.Settings(cmd.Context())
			if err != nil {
				return err
			}

			var lines []string

			if s.DNS.Needed && !s.DNS.Resolver && s.DNS.Runs != "" {
				lines = append(lines, s.DNS.Runs)
			}

			if s.CA != nil && s.CA.Needed && !s.CA.Trusted && s.CA.Runs != "" {
				lines = append(lines, s.CA.Runs)
			}

			out := cmd.OutOrStdout()

			if s.CA == nil && s.Proxy.HTTPS {
				if _, err = fmt.Fprintln(out, "HTTPS certificates: the proxy makes its CA when it first runs; "+
					"lo up a workspace, then run lo setup again."); err != nil {
					return err
				}
			}

			if len(lines) == 0 {
				_, err = fmt.Fprintln(out, "This machine is set up.")

				return err
			}

			if err = runSudo(cmd, "Setting this machine up with sudo:", strings.Join(lines, " && ")); err != nil {
				return contract.Errorf(contract.Unavailable, "the setup did not finish: %w", err)
			}

			_, err = fmt.Fprintln(out, "Done. Restart the browser if it still warns about certificates.")

			return err
		}),
	}
}

// trustCmd makes this machine trust the proxy's local CA, once, so browsers accept its HTTPS certificates; the
// command that adds it to the system's trust store needs an administrator and runs with sudo.
func trustCmd(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:   "trust",
		Short: "Trust the local CA of the proxy on this machine one time, for HTTPS URLs, with sudo and a password prompt",
		Args:  cobra.NoArgs,
		RunE: runCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) error {
			ca, err := c.CA(cmd.Context())
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()

			switch {
			case ca == nil:
				return contract.Errorf(contract.Conflict,
					"the proxy has no local CA yet; it makes one when it first serves an HTTPS URL")
			case ca.Trusted:
				_, err = fmt.Fprintf(out, "Already trusted: %s\n", ca.Path)

				return err
			}

			if err = runSudo(
				cmd,
				"Adding the proxy's local CA to the system's trust store with sudo:",
				ca.Runs,
			); err != nil {
				return contract.Errorf(contract.Unavailable, "trusting the CA did not finish: %w", err)
			}

			if ca, err = c.CA(cmd.Context()); err != nil || ca == nil || !ca.Trusted {
				return contract.Errorf(contract.Unavailable, "the CA was added but this machine does not trust it yet")
			}

			_, err = fmt.Fprintln(
				out,
				"Done: browsers that use the system's trust store accept localspace's HTTPS URLs; "+
					"restart the browser if it still warns. Firefox keeps its own store.",
			)

			return err
		}),
	}
}

func writeSettings(w io.Writer, s contract.Settings) error {
	p := s.Proxy

	_, err := fmt.Fprintf(w, `proxy     %s
address   %s
domain    %s
host      %s
https     %t
ip        %s
ports     http %d, https %d, dns %d
example   %s
usage     %s
`, p.Provider, p.Address, p.Domain, p.Host, p.HTTPS, p.IP, p.HTTPPort, p.HTTPSPort, p.DNSPort, s.Example,
		map[bool]string{true: "recorded", false: "not recorded"}[s.Usage.Record])
	if err != nil {
		return err
	}

	if err = writeDNSStatus(w, s.DNS); err != nil {
		return err
	}

	if len(s.Restart) > 0 {
		_, err = fmt.Fprintf(
			w,
			"restart   %s run with the old public URLs, which keep working; lo restart them to use the new ones\n",
			strings.Join(s.Restart, ", "),
		)
	}

	return err
}

func writeDNSStatus(w io.Writer, d contract.DNSStatus) error {
	if !d.Needed {
		_, err := fmt.Fprintln(w, "dns       not needed: the domain is localhost or public URLs use IP addresses")

		return err
	}

	resolver := "not set up"
	if d.Resolver {
		resolver = "set up"
	}

	running := "not running"
	if d.Running {
		running = "running"
	}

	if _, err := fmt.Fprintf(
		w,
		"dns       *.%s: server %s, system resolver %s\n",
		d.Domain,
		running,
		resolver,
	); err != nil {
		return err
	}

	if d.Setup != "" {
		_, err := fmt.Fprintf(w, "set it up with:\n  %s\n(it runs: %s)\n", d.Setup, d.Runs)

		return err
	}

	return nil
}

func proxyRootCmd(i do.Injector) *cobra.Command {
	var clear bool
	cmd := &cobra.Command{
		Use: "root [workspace service]", Short: "Route the global domain itself to the selected exposed service",
		Args: func(cmd *cobra.Command, args []string) error {
			if clear {
				return cobra.NoArgs(cmd, args)
			}
			return cobra.ExactArgs(2)(cmd, args)
		},
		RunE: kernel.Handle(withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.Settings, error) {
			s, err := c.Settings(cmd.Context())
			if err != nil {
				return contract.Settings{}, err
			}
			s.Proxy.Root = nil
			if !clear {
				s.Proxy.Root = &contract.ProxyRoot{Workspace: args[0], Service: args[1]}
			}
			return c.SetProxy(cmd.Context(), s.Proxy)
		}), writeSettings),
	}
	cmd.Flags().BoolVar(&clear, "clear", false, "stop routing the global domain to a service")
	return cmd
}
