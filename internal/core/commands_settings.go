package core

import (
	"cmp"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"

	"github.com/samber/do/v2"
	"github.com/samber/lo"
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
		Short: "Show if names in the domains reach this machine, and how to set that up",
		Args:  cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) (contract.DNSStatus, error) {
				return c.DNS(cmd.Context())
			}),
			writeDNSStatus,
		),
	}
	cmd.AddCommand(dnsSetupCmd(i), dnsAddCmd(i), dnsRmCmd(i), dnsLsCmd(i))

	return cmd
}

func dnsAddCmd(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:   "add <domain>...",
		Short: "Make localspace's DNS server answer the names that workspaces use in a domain",
		Long: "Add domains to the settings. The DNS server answers only the names that workspaces use in them, " +
			"such as front.shop-a.acme.com, and sends each other name on. " +
			"Run lo proxy dns setup one time after this, to send the domains to the server.",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: runCore(i, func(cmd *cobra.Command, c contract.Core, args []string) error {
			for _, d := range args {
				if _, err := c.AddDNSDomain(cmd.Context(), d); err != nil {
					return err
				}

				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Added %s.\n", d); err != nil {
					return err
				}
			}

			_, err := fmt.Fprintf(
				cmd.OutOrStdout(),
				"Run %s one time to send the names to the DNS server.\n",
				dnsSetupCommand,
			)

			return err
		}),
	}
}

// dnsRmCmd removes a domain from the settings and deletes its resolver file. Deleting the file takes an
// administrator, so it runs with sudo in this terminal first: a domain whose file stays would send its names to a
// server that no longer answers them.
func dnsRmCmd(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:               "rm <domain>",
		Short:             "Stop answering the names in a domain, and delete its resolver file with sudo and a password prompt",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: runCore(i, func(cmd *cobra.Command, c contract.Core, args []string) error {
			st, err := c.DNS(cmd.Context())
			if err != nil {
				return err
			}

			domain := args[0]

			i := slices.IndexFunc(st.Domains, func(d contract.DNSDomain) bool { return d.Name == domain && !d.Default })
			if i < 0 {
				return contract.Errorf(
					contract.NotFound,
					"the DNS server does not answer %s; lo proxy dns ls lists them",
					domain,
				)
			}

			if row := st.Domains[i]; row.Remove != "" {
				if err = runSudo(
					cmd,
					fmt.Sprintf("Deleting the resolver file of %s with sudo:", domain),
					row.Remove,
				); err != nil {
					return contract.Errorf(contract.Unavailable, "deleting the resolver file did not finish: %w", err)
				}
			}

			if _, err = c.RemoveDNSDomain(cmd.Context(), domain); err != nil {
				return err
			}

			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Removed %s.\n", domain)

			return err
		}),
	}
}

func dnsLsCmd(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:   "ls",
		Short: "List the domains that the DNS server answers, the template that has each domain, and the names it answers",
		Args:  cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) ([]contract.DNSDomain, error) {
				st, err := c.DNS(cmd.Context())

				return st.Domains, err
			}),
			writeDNSDomains,
		),
	}
}

func writeDNSDomains(w io.Writer, domains []contract.DNSDomain) error {
	if len(domains) == 0 {
		_, err := fmt.Fprintln(w, "No domain needs the DNS server.")

		return err
	}

	tw := kernel.Table(w)
	_, _ = fmt.Fprintln(tw, "DOMAIN\tTEMPLATE\tRESOLVER\tNAMES")

	for _, d := range domains {
		names := strings.Join(d.Names, ", ")
		if d.Default {
			names = "every name"
		}

		resolver := "not set up"
		if d.Resolver {
			resolver = "set up"
		}

		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", d.Name, cmp.Or(d.Template, "-"), resolver, cmp.Or(names, "-"))
	}

	return tw.Flush()
}

// dnsSetupCmd points the system's resolver at localspace's DNS server, once. Writing the resolver files takes an
// administrator, so it runs the command DNSStatus.Runs names with sudo, which asks for the password in this terminal
// (or the settings page's, which runs this command); it shows that command first.
func dnsSetupCmd(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Send the domains' names to localspace's DNS server one time, with sudo and a password prompt",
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
					"Nothing to set up: the domain is localhost and no domain is added, or public URLs use IP addresses.",
				)

				return err
			case st.Resolver:
				_, err = fmt.Fprintln(out, "Already set up: names in the domains reach localspace's DNS server.")

				return err
			case st.Runs == "":
				return contract.Errorf(
					contract.Unavailable,
					"localspace does not know how to set up the resolver on this system; send the domains %s to 127.0.0.1",
					strings.Join(lo.Map(st.Domains, func(d contract.DNSDomain, _ int) string { return d.Name }), ", "),
				)
			}

			if err = runSudo(cmd, "Writing the resolver files with sudo:", st.Runs); err != nil {
				return contract.Errorf(contract.Unavailable, "the resolver setup did not finish: %w", err)
			}

			if st, err = c.DNS(cmd.Context()); err != nil {
				return err
			}

			if !st.Resolver {
				return contract.Errorf(
					contract.Unavailable,
					"the resolver files were written but do not point at the DNS server",
				)
			}

			_, err = fmt.Fprintln(out, "Done: names in the domains now reach localspace's DNS server.")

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

	for _, n := range s.PortNotes {
		_, _ = fmt.Fprintf(w, "ports     %s\n", n)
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
	if err := writeDNSServer(w, d); err != nil {
		return err
	}

	for _, n := range d.Notes {
		if _, err := fmt.Fprintf(w, "note      %s\n", n); err != nil {
			return err
		}
	}

	return nil
}

func writeDNSServer(w io.Writer, d contract.DNSStatus) error {
	if !d.Needed {
		_, err := fmt.Fprintln(w,
			"dns       not needed: the domain is localhost and no domain is added, or public URLs use IP addresses")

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
		"dns       server %s on port %d, system resolver %s; other names go to the system's resolver\n",
		running,
		d.Port,
		resolver,
	); err != nil {
		return err
	}

	for _, dom := range d.Domains {
		what := "answers " + cmp.Or(strings.Join(dom.Names, ", "), "no names yet")
		if dom.Default {
			what = "answers every name"
		}

		if _, err := fmt.Fprintf(w, "          %s: %s\n", dom.Name, what); err != nil {
			return err
		}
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
