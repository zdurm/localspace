package core

import (
	"fmt"
	"io"
	"strings"

	"github.com/docker/go-units"
	"github.com/samber/do/v2"
	"github.com/samber/lo"
	"github.com/spf13/cobra"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/kernel"
)

// commands are the core's commands, each calling the core it invokes from i.
func commands(i do.Injector) []*cobra.Command {
	return []*cobra.Command{
		templateCommand(i), newCommand(i), lsCommand(i), rmCommand(i), envCommand(i), secretCommand(i),
		upCommand(i), downCommand(i), logsCommand(i), dbCommand(i), execCommand(i), openCommand(i),
		proxyCommand(i), sharedCommand(i), setCommand(i), checkoutCommand(i), skillCommand(), statsCommand(i),
		runsCommand(i), commitsCommand(i), commitCommand(i), restartCommand(i), editCommand(i), editorsCommand(i),
		graphCommand(i), connectionsCommand(i),
		settingsCommand(i), aboutCommand(i), setupCmd(i), initCommand(i),
	}
}

func invoke(i do.Injector) (contract.Core, error) {
	return do.InvokeNamed[contract.Core](i, contract.CoreService)
}

// withCore is a command's [kernel.Handle] function that gets the core invoked from i.
func withCore[T any](
	i do.Injector,
	fn func(cmd *cobra.Command, c contract.Core, args []string) (T, error),
) func(*cobra.Command, []string) (T, error) {
	return func(cmd *cobra.Command, args []string) (T, error) {
		c, err := invoke(i)
		if err != nil {
			var zero T

			return zero, err
		}

		return fn(cmd, c, args)
	}
}

// runCore is a command's RunE that gets the core invoked from i.
func runCore(
	i do.Injector,
	fn func(cmd *cobra.Command, c contract.Core, args []string) error,
) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		c, err := invoke(i)
		if err != nil {
			return err
		}

		return fn(cmd, c, args)
	}
}

func envCommand(i do.Injector) *cobra.Command {
	var reveal bool

	cmd := &cobra.Command{
		Use:               "env <workspace> <service>",
		ValidArgsFunction: completeArgs(i, servicesIn),
		Short:             "Print the resolved env of a service and mask the secrets",
		Args:              cobra.ExactArgs(2), //nolint:mnd // workspace and service
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) ([]contract.EnvVar, error) {
				return c.Env(cmd.Context(), args[0], args[1], reveal)
			}),
			func(w io.Writer, vars []contract.EnvVar) error {
				for _, v := range vars {
					if _, err := fmt.Fprintf(w, "%s=%s\n", v.Name, v.Value); err != nil {
						return err
					}
				}

				return nil
			},
		),
	}

	cmd.Flags().BoolVar(&reveal, "reveal", false, "print secret values")

	return cmd
}

// secretSet is what `lo secret set` reports.
type secretSet struct {
	Path string `json:"path"`
}

func secretCommand(i do.Injector) *cobra.Command {
	parent := &cobra.Command{Use: "secret", Short: "Store the values behind ${secret:...} references"}
	parent.AddCommand(&cobra.Command{
		Use:   "set <path>",
		Short: "Store a secret read from stdin",
		Args:  cobra.ExactArgs(1),
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (secretSet, error) {
				value, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return secretSet{}, fmt.Errorf("read the secret from stdin: %w", err)
				}

				return secretSet{Path: args[0]},
					c.SetSecret(cmd.Context(), args[0], strings.TrimSuffix(string(value), "\n"))
			}),
			func(w io.Writer, s secretSet) error {
				_, err := fmt.Fprintf(w, "stored secret %s\n", s.Path)

				return err
			},
		),
	}, &cobra.Command{
		Use:   "ls",
		Short: "List stored secrets",
		Args:  cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) ([]string, error) {
				return c.Secrets(cmd.Context())
			}),
			func(w io.Writer, paths []string) error {
				for _, p := range paths {
					_, _ = fmt.Fprintln(w, p)
				}

				return nil
			},
		),
	})

	return parent
}

func templateCommand(i do.Injector) *cobra.Command {
	parent := &cobra.Command{Use: "template", Short: "Work with templates"}
	parent.AddCommand(&cobra.Command{
		Use:   "ls",
		Short: "List the templates in all template directories",
		Args:  cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) ([]contract.TemplateSummary, error) {
				return c.Templates(cmd.Context())
			}),
			func(w io.Writer, list []contract.TemplateSummary) error {
				tw := kernel.Table(w)
				_, _ = fmt.Fprintln(tw, "TEMPLATE\tSERVICES\tRESOURCES\tPROBLEMS\tAVG MEMORY\tAVG DISK\tDIRECTORY")

				for _, t := range list {
					memory, disk := "-", "-"
					if u := t.Usage; u != nil {
						memory, disk = sizeOrDash(u.Memory), sizeOrDash(u.Disk)
					}

					_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%s\t%s\t%s\n", t.Name, len(t.Services), len(t.Resources),
						t.Problems, memory, disk, t.Dir)
				}

				return tw.Flush()
			},
		),
	})
	parent.AddCommand(&cobra.Command{
		Use:               "validate <template>",
		ValidArgsFunction: completeTemplateArg(i),
		Short:             "Check a template's fields, values and references without starting anything",
		Args:              cobra.ExactArgs(1),
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.TemplateReport, error) {
				return c.ValidateTemplate(cmd.Context(), args[0])
			}),
			writeTemplateReport,
		),
	})
	parent.AddCommand(templateBranchesCommand(i))

	return parent
}

func templateBranchesCommand(i do.Injector) *cobra.Command {
	var match string

	cmd := &cobra.Command{
		Use:               "branches <template>",
		ValidArgsFunction: completeTemplateArg(i),
		Short:             "List the branches of each repo and the branch that lo new takes",
		Args:              cobra.ExactArgs(1),
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) ([]contract.RepoBranches, error) {
				return c.TemplateBranches(cmd.Context(), args[0], match)
			}),
			func(w io.Writer, list []contract.RepoBranches) error {
				tw := kernel.Table(w)
				_, _ = fmt.Fprintln(tw, "REPO\tSERVICES\tTAKES\tBRANCHES")

				for _, b := range list {
					takes := b.Default
					if b.Problem != "" {
						takes = b.Problem
					}

					_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", b.Repo, strings.Join(b.Services, ","), takes,
						strings.Join(b.Branches, " "))
				}

				return tw.Flush()
			},
		),
	}

	cmd.Flags().StringVar(&match, "match", "", "the `word` to give to lo new --match")

	return cmd
}

// writeTemplateReport prints one problem per line as file:line:column: message, the form editors jump to.
func writeTemplateReport(w io.Writer, r contract.TemplateReport) error {
	if len(r.Problems) == 0 {
		_, err := fmt.Fprintf(w, "%s: template %s is valid\n", r.File, r.Template)

		return err
	}

	for _, p := range r.Problems {
		if _, err := fmt.Fprintf(w, "%s: %s\n", p.At(r.File), p.Message); err != nil {
			return err
		}
	}

	return nil
}

func newCommand(i do.Injector) *cobra.Command {
	var (
		req       contract.NewRequest
		isolation []string
		env       []string
	)

	cmd := &cobra.Command{
		Use:               "new <workspace> --template <template> [service=ref|repo=ref|service=<path> ...]",
		Short:             "Resolve a workspace's sources and resources and record it",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.Workspace, error) {
				req.Name = args[0]

				var err error
				if req.Picks, err = parsePairs(args[1:], "service=ref"); err != nil {
					return contract.Workspace{}, err
				}

				if req.Isolation, err = parseIsolation(isolation); err != nil {
					return contract.Workspace{}, err
				}

				if req.Env, err = parseEnv(env); err != nil {
					return contract.Workspace{}, err
				}

				return c.New(cmd.Context(), req)
			}),
			writeWorkspace,
		),
	}

	cmd.Flags().StringVar(&req.Template, "template", "", "the template the workspace copies")
	_ = cmd.RegisterFlagCompletionFunc("template", completeTemplates(i))
	cmd.Flags().StringVar(&req.Match, "match", "", "take the one branch of each repo that has this `word` in its name")
	cmd.Flags().StringArrayVar(&isolation, "isolation", nil, "resource=instance|database, repeatable")
	cmd.Flags().StringSliceVar(&req.Share, "share", nil, "services that use a shared instance")
	cmd.Flags().StringSliceVar(&req.Own, "own", nil, "services that the template shares but this workspace runs itself")
	cmd.Flags().StringArrayVar(&env, "env", nil, "service.KEY=value that replaces the template's value, repeatable")
	_ = cmd.MarkFlagRequired("template")

	return cmd
}

func lsCommand(i do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:   "ls",
		Short: "List workspaces",
		Args:  cobra.NoArgs,
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) ([]contract.Workspace, error) {
				return c.List(cmd.Context())
			}),
			func(w io.Writer, list []contract.Workspace) error {
				tw := kernel.Table(w)
				_, _ = fmt.Fprintln(tw, "NAME\tTEMPLATE\tSTATUS\tSERVICES")

				for _, ws := range list {
					running, restart := 0, ""

					for _, s := range ws.Services {
						if s.Status == contract.UnitRunning {
							running++
						}

						if s.NextURL != "" {
							restart = " (restart for new URLs)"
						}
					}

					_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d/%d running%s\n", ws.Name, ws.Template, ws.Status,
						running, len(ws.Services), restart)
				}

				return tw.Flush()
			},
		),
	}
}

func rmCommand(i do.Injector) *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:               "rm <workspace>",
		ValidArgsFunction: completeArgs(i),
		Short:             "Stop a workspace, drop its resources, remove its owned worktrees and forget it",
		Args:              cobra.ExactArgs(1),
		RunE: kernel.Handle(
			withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.Removal, error) {
				return c.Remove(cmd.Context(), args[0], force)
			}),
			func(w io.Writer, r contract.Removal) error {
				_, err := fmt.Fprintf(w, "removed %s\n", r.Workspace)

				for _, wt := range r.RemovedWorktrees {
					_, _ = fmt.Fprintf(w, "  worktree %s\n", wt)
				}

				for _, res := range r.DroppedResources {
					_, _ = fmt.Fprintf(w, "  resource %s\n", res)
				}

				return err
			},
		),
	}

	cmd.Flags().BoolVar(&force, "force", false, "remove owned worktrees even with uncommitted or unpushed work")

	return cmd
}

// writeWorkspace prints a workspace's sources, services and resources.
func writeWorkspace(w io.Writer, ws contract.Workspace) error {
	tw := kernel.Table(w)
	_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", ws.Name, ws.Template, ws.Status)

	for _, s := range ws.Sources {
		where := s.Path
		if where == "" {
			where = string(s.Location)
		}

		_, _ = fmt.Fprintf(tw, "  source %s\t%s\t%s\t%s\n", s.Repo, s.Ref, s.ChosenBy, where)
	}

	for _, s := range ws.Services {
		addr := s.PublicURL
		if addr == "" && s.HostPort > 0 {
			addr = fmt.Sprintf("127.0.0.1:%d", s.HostPort)
		}

		if s.NextURL != "" {
			addr += " (restart for " + s.NextURL + ")"
		}

		if s.Shared != "" {
			addr = "shared " + s.Shared
		}

		_, _ = fmt.Fprintf(tw, "  service %s\t%s\t%s\t%s\n", s.Name, s.Run, s.Status, addr)
	}

	for _, r := range ws.Resources {
		addr := ""
		if r.HostPort > 0 {
			addr = fmt.Sprintf("127.0.0.1:%d", r.HostPort)
		}

		_, _ = fmt.Fprintf(tw, "  resource %s\t%s %s\t%s\t%s\n", r.Name, r.Kind, r.Isolation, r.Status, addr)
	}

	return tw.Flush()
}

// parsePairs reads key=value arguments.
func parsePairs(args []string, form string) (map[string]string, error) {
	out := map[string]string{}

	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if !ok || k == "" || v == "" {
			return nil, contract.Errorf(contract.Invalid, "%q is not %s", a, form)
		}

		out[k] = v
	}

	return out, nil
}

func parseIsolation(args []string) (map[string]contract.Isolation, error) {
	pairs, err := parsePairs(args, "resource=instance|database")
	if err != nil {
		return nil, err
	}

	return lo.MapValues(pairs, func(v, _ string) contract.Isolation { return contract.Isolation(v) }), nil
}

// parseEnv reads service.KEY=value arguments into service → key → value.
func parseEnv(args []string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}

	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		svc, key, dotted := strings.Cut(k, ".")

		if !ok || !dotted || svc == "" || key == "" {
			return nil, contract.Errorf(contract.Invalid, "--env %q is not service.KEY=value", a)
		}

		if out[svc] == nil {
			out[svc] = map[string]string{}
		}

		out[svc][key] = v
	}

	return out, nil
}

// sizeOrDash is n bytes for people, or - when nothing was measured.
func sizeOrDash(n uint64) string {
	if n == 0 {
		return "-"
	}

	return units.BytesSize(float64(n))
}
