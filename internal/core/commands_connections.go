package core

import (
	"fmt"
	"io"

	"github.com/samber/do/v2"
	"github.com/spf13/cobra"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/kernel"
)

func connectionsCommand(i do.Injector) *cobra.Command {
	var workspace string
	cmd := &cobra.Command{Use: "connections", Short: "Inspect and select local or remote service profiles for the next start", Args: cobra.NoArgs,
		RunE: kernel.Handle(withCore(i, func(cmd *cobra.Command, c contract.Core, _ []string) ([]contract.ConnectionState, error) {
			return c.Connections(cmd.Context(), workspace)
		}), writeConnections)}
	cmd.Flags().StringVar(&workspace, "workspace", "", "inspect a workspace's scoped connections and mode overrides")
	for _, reset := range []bool{false, true} {
		reset := reset
		var scope string
		use, short := "set <name> <auto|local|remote>", "Persist a connection mode and report running consumers that need restart"
		count := 2
		if reset {
			use = "reset <name>"
			short = "Remove a workspace override and inherit the global connection mode"
			count = 1
		}
		child := &cobra.Command{Use: use, Short: short, Args: cobra.ExactArgs(count), RunE: kernel.Handle(withCore(i, func(cmd *cobra.Command, c contract.Core, args []string) (contract.ConnectionChangeResult, error) {
			mode := contract.ConnectionMode("")
			if !reset {
				mode = contract.ConnectionMode(args[1])
			}
			return c.SetConnectionMode(cmd.Context(), contract.ConnectionModeChange{Name: args[0], Mode: mode, Workspace: scope})
		}), func(w io.Writer, result contract.ConnectionChangeResult) error {
			if err := writeConnections(w, result.Connections); err != nil {
				return err
			}
			for _, consumer := range result.Restart {
				if _, err := fmt.Fprintf(w, "restart: lo restart %s --service %s\n", consumer.Workspace, consumer.Service); err != nil {
					return err
				}
			}
			return nil
		})}
		child.Flags().StringVar(&scope, "workspace", "", "apply only to this workspace; omit for the global default")
		cmd.AddCommand(child)
	}
	return cmd
}

func writeConnections(w io.Writer, states []contract.ConnectionState) error {
	if _, err := fmt.Fprintln(w, "NAME\tMODE\tNEXT\tENDPOINT\tRESTART"); err != nil {
		return err
	}
	for _, s := range states {
		n := 0
		for _, consumer := range s.Consumers {
			if consumer.Restart {
				n++
			}
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\n", s.Name, s.Mode, s.Source, s.URL, n); err != nil {
			return err
		}
		if s.Problem != "" {
			if _, err := fmt.Fprintf(w, "  %s\n", s.Problem); err != nil {
				return err
			}
		}
	}
	return nil
}
