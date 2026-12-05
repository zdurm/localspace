package core

import (
	"bufio"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/docker/go-units"
	"github.com/samber/do/v2"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/kernel"
)

// dbSizeCommand is `lo db size`: how much data each resource of a workspace holds in its volumes.
func dbSizeCommand(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:               "size <workspace>",
		ValidArgsFunction: completeArgs(i),
		Short:             "Show how much data each resource of a workspace holds in its volumes",
		Args:              cobra.ExactArgs(1),
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) ([]contract.DataSize, error) {
				return c.DataSizes(cmd.Context(), args[0])
			}),
			func(w io.Writer, sizes []contract.DataSize) error {
				tw := kernel.Table(w)
				for _, s := range sizes {
					_, _ = fmt.Fprintf(tw, "%s\t%s\n", s.Resource, units.HumanSize(float64(s.Bytes)))
				}

				return tw.Flush()
			},
		),
	}
}

func upCommand(i do.Injector) *cobra.Command {
	var (
		services []string
		envFlags []string
		yes      bool
	)

	cmd := &cobra.Command{
		Use:               "up [<workspace>]",
		ValidArgsFunction: completeArgs(i),
		Short:             "Get the sources, set up the resources and start the services until they are ready",
		Args:              cobra.MaximumNArgs(1),
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.UpResult, error) {
				flags, err := parseDotted(envFlags, "--env", "service.KEY=value")
				if err != nil {
					return contract.UpResult{}, err
				}

				name, err := workspaceArg(cmd, c, args, true)
				if err != nil {
					return contract.UpResult{}, err
				}

				r := contract.UpRequest{
					Name: name, Services: services, Env: flags, Anyway: yes, AllowDomains: yes,
					Progress: func(ev contract.Event) {
						_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s %s %s\n", ev.Type, ev.Unit, ev.Message)
					},
				}

				res, err := c.Up(cmd.Context(), r)

				// Each answer lifts one refusal, so the loop ends after at most two.
				for err != nil {
					if err = proceed(cmd, err, &r); err != nil {
						return res, err
					}

					res, err = c.Up(cmd.Context(), r)
				}

				return res, nil
			}),
			func(w io.Writer, r contract.UpResult) error {
				writeWarnings(w, r.Warnings)

				if err := writeWorkspace(w, r.Workspace); err != nil {
					return err
				}

				for _, f := range r.Failed {
					_, _ = fmt.Fprintf(w, "failed: %s (lo logs %s %s)\n", f, r.Workspace.Name, f)
				}

				return nil
			},
		),
	}

	cmd.Flags().StringSliceVar(&services, "service", nil,
		"start only these `service`s, the services in their depends_on, and the resources that they use")
	cmd.Flags().StringArrayVar(&envFlags, "env", nil, "service.KEY=value for this run, repeatable")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false,
		"skip the prompts. Start when this machine has less free memory or disk than the workspace uses on average. "+
			"Add the domains of the template that this machine does not answer")

	return cmd
}

// proceed answers a refusal of lo up by asking the person at the terminal, and sets the flag of r that lifts it: the
// template has domains this machine does not answer, or the machine looks short for the start. It returns nil when
// r is ready to try again, else the error to report.
func proceed(cmd *cobra.Command, err error, r *contract.UpRequest) error {
	if _, ok := errors.AsType[*contract.DomainsError](err); ok && !r.AllowDomains {
		if err = askDomains(cmd, err); err == nil {
			r.AllowDomains = true
		}

		return err
	}

	short, ok := errors.AsType[*contract.ShortError](err)
	if !ok || r.Anyway {
		return err
	}

	if _, ok = terminal(cmd); !ok {
		return contract.Errorf(contract.Conflict, "%s; lo up --yes starts it anyway", short.Need.Reason)
	}

	if err = confirm(cmd, false, short.Need.Reason+". Start anyway? [y/N] "); err != nil {
		return err
	}

	r.Anyway = true

	return nil
}

// askDomains asks the person at the terminal whether to add the domains of a [contract.DomainsError] to this
// machine's DNS settings. It returns nil when they agree; else the error, which without a terminal says to use --yes.
func askDomains(cmd *cobra.Command, err error) error {
	refusal, ok := errors.AsType[*contract.DomainsError](err)
	if !ok {
		return err
	}

	if _, ok = terminal(cmd); !ok {
		return err
	}

	list := strings.Join(refusal.Domains, " and ")

	return confirm(
		cmd,
		false,
		fmt.Sprintf(
			"Template %s wants localspace to answer %s on this machine.\nAdd %s? [y/N] ",
			refusal.Template,
			list,
			list,
		),
	)
}

// workspaceArg is the workspace a command names or, without a name, the worktree-mode workspace of the current
// directory, which up records when it is new.
func workspaceArg(cmd *cobra.Command, c contract.Core, args []string, create bool) (string, error) {
	if len(args) > 0 {
		return args[0], nil
	}

	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("find the current directory: %w", err)
	}

	return c.WorkspaceAt(cmd.Context(), dir, create)
}

func downCommand(i do.Injector) *cobra.Command {
	var (
		services []string
		force    bool
	)

	cmd := &cobra.Command{
		Use:               "down [<workspace>]",
		ValidArgsFunction: completeArgs(i),
		Short:             "Stop the processes and containers of a workspace, and keep its worktrees, data and ports",
		Args:              cobra.MaximumNArgs(1),
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.Workspace, error) {
				name, err := workspaceArg(cmd, c, args, false)
				if err != nil {
					return contract.Workspace{}, err
				}

				return c.Down(cmd.Context(), name, services, force)
			}),
			writeWorkspace,
		),
	}

	cmd.Flags().StringSliceVar(&services, "service", nil, "stop only these `service`s")
	cmd.Flags().BoolVar(&force, "force", false,
		"stop it although a running service of a different workspace reaches it through an external part")

	return cmd
}

func logsCommand(i do.Injector) *cobra.Command {
	var follow bool

	cmd := &cobra.Command{
		Use:               "logs <workspace> [unit ...]",
		ValidArgsFunction: completeArgs(i, unitsIn),
		Short:             "Print the logs of a workspace's services and resources",
		Args:              cobra.MinimumNArgs(1),
		RunE: runCore(i, func(cmd *cobra.Command, c contract.Core, args []string) error {
			// Units write colors; a file, a pipe or NO_COLOR gets the plain text.
			out, isFile := cmd.OutOrStdout().(*os.File)
			colors := isFile && term.IsTerminal(int(out.Fd())) && os.Getenv("NO_COLOR") == ""

			return c.Logs(cmd.Context(), args[0], args[1:], follow, func(line contract.LogLine) error {
				return kernel.Emit(cmd, line, func(w io.Writer) error {
					text := line.Line
					if !colors {
						text = ansi.Strip(text)
					}

					_, writeErr := fmt.Fprintf(w, "%s | %s\n", line.Unit, text)

					return writeErr
				})
			})
		}),
	}

	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines")

	return cmd
}

func dbCommand(i do.Injector) *cobra.Command {
	var yes bool

	reset := &cobra.Command{
		Use:               "reset <workspace> <resource>",
		ValidArgsFunction: completeArgs(i, resourcesIn),
		Short:             "Reset a resource from its seed and delete its data",
		Args:              cobra.ExactArgs(2), //nolint:mnd // workspace and resource
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.ResourceState, error) {
				if err := confirm(cmd, yes, fmt.Sprintf("Re-create %s from its seed? [y/N] ", args[1])); err != nil {
					return contract.ResourceState{}, err
				}

				return c.DBReset(cmd.Context(), args[0], args[1])
			}),
			func(w io.Writer, r contract.ResourceState) error {
				_, err := fmt.Fprintf(w, "%s %s re-created (%s)\n", r.Kind, r.Name, r.Status)

				return err
			},
		),
	}

	reset.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")

	parent := &cobra.Command{Use: "db", Short: "Work with a workspace's resources"}
	parent.AddCommand(reset, dbSizeCommand(i))

	return parent
}

// confirm asks on a terminal unless yes is set, and refuses without a terminal.
func confirm(cmd *cobra.Command, yes bool, question string) error {
	if yes {
		return nil
	}

	in, ok := terminal(cmd)
	if !ok {
		return contract.Errorf(contract.Conflict, "lo %s needs --yes when not run interactively", cmd.CommandPath()[3:])
	}

	_, _ = fmt.Fprint(cmd.ErrOrStderr(), question)

	answer, _ := bufio.NewReader(in).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
		return contract.Errorf(contract.Conflict, "cancelled")
	}

	return nil
}

// terminal is the command's input when it is a terminal someone can answer on.
func terminal(cmd *cobra.Command) (*os.File, bool) {
	in, ok := cmd.InOrStdin().(*os.File)

	return in, ok && term.IsTerminal(int(in.Fd()))
}

func execCommand(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:               "exec <workspace> <service> -- <command> [args ...]",
		ValidArgsFunction: completeArgs(i, servicesIn),
		Short:             "Run a command in the directory of a service with its env, or in its container",
		Args:              cobra.MinimumNArgs(3), //nolint:mnd // workspace, service and a command
		RunE: runCore(i, func(cmd *cobra.Command, c contract.Core, args []string) error {
			code, err := c.Exec(cmd.Context(), args[0], args[1], args[2:], contract.Stdio{
				In: cmd.InOrStdin(), Out: cmd.OutOrStdout(), Err: cmd.ErrOrStderr(),
			})
			if err != nil {
				return err
			}

			if code != 0 {
				return &kernel.ExitError{Code: code}
			}

			return nil
		}),
	}
}

// opened is what `lo open` reports.
type opened struct {
	URL string `json:"url"`
}

func openCommand(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:               "open <workspace> [service]",
		ValidArgsFunction: completeArgs(i, servicesIn),
		Short:             "Open a service's public URL in the browser",
		Args:              cobra.RangeArgs(1, 2), //nolint:mnd // workspace and an optional service
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (opened, error) {
				svc := ""
				if len(args) > 1 {
					svc = args[1]
				}

				url, err := c.OpenURL(cmd.Context(), args[0], svc)
				if err != nil {
					return opened{}, err
				}

				browser := "xdg-open"
				if runtime.GOOS == "darwin" {
					browser = "open"
				}

				if err = exec.CommandContext(cmd.Context(), browser, url).Run(); err != nil {
					return opened{URL: url}, contract.Errorf(contract.Unavailable, "%s %s: %w", browser, url, err)
				}

				return opened{URL: url}, nil
			}),
			func(w io.Writer, o opened) error {
				_, err := fmt.Fprintln(w, o.URL)

				return err
			},
		),
	}
}

func proxyCommand(i do.Injector) *cobra.Command {
	parent := &cobra.Command{Use: "proxy", Short: "Work with the proxy that serves public URLs"}
	parent.AddCommand(trustCmd(i))
	parent.AddCommand(dnsCommand(i))
	parent.AddCommand(proxyRestartCmd(i))
	parent.AddCommand(proxyRootCmd(i))

	return parent
}

func proxyRestartCmd(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: "Remove the containers of the proxy and the DNS server, and start them again on the same ports",
		Args:  cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) (contract.ProxyRestart, error) {
				return c.RestartProxy(cmd.Context())
			}),
			writeProxyRestart,
		),
	}
}

func writeProxyRestart(w io.Writer, r contract.ProxyRestart) error {
	proxy := "proxy    not running: no running service is exposed"
	if r.Proxy {
		proxy = fmt.Sprintf("proxy    restarted on http %d, https %d", r.Ports.HTTP, r.Ports.HTTPS)
	}

	dns := "dns      not running"
	if r.DNS {
		dns = "dns      restarted"
	}

	_, err := fmt.Fprintf(w, "%s\n%s\n", proxy, dns)
	for _, n := range r.Notes {
		_, _ = fmt.Fprintf(w, "note     %s\n", n)
	}

	return err
}

func sharedCommand(i do.Injector) *cobra.Command {
	var force bool

	rm := &cobra.Command{
		Use:   "rm <service>@<ref>",
		Short: "Stop a shared instance and drop its resources, but refuse while any workspace uses it",
		Args:  cobra.ExactArgs(1),
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.Removal, error) {
				return c.SharedRemove(cmd.Context(), args[0], force)
			}),
			func(w io.Writer, r contract.Removal) error {
				_, err := fmt.Fprintf(w, "removed shared %s\n", r.Workspace)

				return err
			},
		),
	}
	rm.Flags().BoolVar(&force, "force", false, "remove owned worktrees even with uncommitted or unpushed work")

	parent := &cobra.Command{Use: "shared", Short: "Work with service instances that some workspaces share"}
	parent.AddCommand(&cobra.Command{
		Use:   "ls",
		Short: "List shared instances and the workspaces that use them",
		Args:  cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) ([]contract.SharedInstance, error) {
				return c.SharedList(cmd.Context())
			}),
			func(w io.Writer, list []contract.SharedInstance) error {
				tw := kernel.Table(w)
				_, _ = fmt.Fprintln(tw, "SHARED\tTEMPLATE\tSTATUS\tUSERS")

				for _, s := range list {
					_, _ = fmt.Fprintf(tw, "%s@%s\t%s\t%s\t%s\n", s.Service, s.Ref, s.Template, s.Status,
						strings.Join(s.Users, ","))
				}

				return tw.Flush()
			},
		),
	}, rm)

	return parent
}

func setCommand(i do.Injector) *cobra.Command {
	var (
		req   contract.SetRequest
		attrs []string
	)

	cmd := &cobra.Command{
		Use: "set <workspace> " +
			"[service=ref|repo=ref|service=<path>|service=remote:<name>|service=<url>|part=workspace:<name>|part=auto ...]",
		ValidArgsFunction: completeArgs(i),
		Short: "Switch the sources of a workspace's repos, or where a service, resource or external part runs, and " +
			"keep the data",
		Args: cobra.MinimumNArgs(1),
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.SetResult, error) {
				req.Name = args[0]

				var err error
				if req.Picks, err = parsePairs(args[1:], "service=ref"); err != nil {
					return contract.SetResult{}, err
				}

				if req.Attrs, err = parseDotted(attrs, "--attr", "unit.attribute=value"); err != nil {
					return contract.SetResult{}, err
				}

				return c.Set(cmd.Context(), req)
			}),
			func(w io.Writer, r contract.SetResult) error {
				writeWarnings(w, r.Warnings)

				return writeWorkspace(w, r.Workspace)
			},
		),
	}

	cmd.Flags().BoolVar(&req.Force, "force", false, "replace owned worktrees even with uncommitted or unpushed work")
	cmd.Flags().StringArrayVar(&attrs, "attr", nil,
		"unit.attribute=value for the remote of a service or resource, repeatable")

	return cmd
}

//go:embed skill.md
var skill string

//go:embed skill_template.md
var skillTemplate string

// skillTopicTemplate is the topic of the guide to write a template.
const skillTopicTemplate = "template"

// skillDoc is what `lo skill` reports.
type skillDoc struct {
	Markdown string `json:"markdown"`
}

func skillCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "skill [template]",
		Short: "Print the guide coding agents follow to use localspace",
		Long: "Print the guide that coding agents follow to use localspace. " +
			"With the topic template, print the guide to write a template.",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []cobra.Completion{skillTopicTemplate},
		RunE: kernel.Handle(
			func(_ *cobra.Command, args []string) (skillDoc, error) {
				if len(args) == 0 {
					return skillDoc{Markdown: skill}, nil
				}

				if args[0] != skillTopicTemplate {
					return skillDoc{}, contract.Errorf(contract.Invalid, "%q is not a skill topic, the topic is %s",
						args[0], skillTopicTemplate)
				}

				return skillDoc{Markdown: skillTemplate}, nil
			},
			func(w io.Writer, s skillDoc) error {
				_, err := io.WriteString(w, s.Markdown)

				return err
			},
		),
	}
}
