package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/canonical/cilium-snap/ciliumd/internal/policy"
)

func (a *app) policyCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "policy", Short: "Manage the static policy files of cilium-agent"}
	cmd.AddCommand(a.policyValidateCmd(), a.policyInstallCmd(), a.policyRemoveCmd(), a.policyListCmd(), a.policyQuarantineCmd())
	return cmd
}

func (a *app) policyValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate <file>...",
		Short: "Check that policy files are accepted by cilium-agent",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, files []string) error {
			invalid := 0
			for _, f := range files {
				data, err := os.ReadFile(f)
				if err == nil {
					err = policy.Validate(a.log, a.cfg.ClusterName, f, data)
				}
				if err != nil {
					invalid++
					fmt.Fprintf(cmd.ErrOrStderr(), "%s: %v\n", f, err)
					continue
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: ok\n", f)
			}
			if invalid > 0 {
				return fmt.Errorf("%d of %d policy files are invalid", invalid, len(files))
			}
			return nil
		},
	}
}

func (a *app) policyInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install <file>",
		Short: "Validate a policy file and install it into the policies directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return policy.Install(a.log, a.cfg.PoliciesDir, a.cfg.ClusterName, args[0])
		},
	}
}

func (a *app) policyRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove <name>.yaml from the policies directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return policy.Remove(a.cfg.PoliciesDir, args[0])
		},
	}
}

func (a *app) policyListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the installed policy files",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			names, err := policy.List(a.cfg.PoliciesDir)
			for _, n := range names {
				fmt.Fprintln(cmd.OutOrStdout(), n)
			}
			return err
		},
	}
}

func (a *app) policyQuarantineCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "quarantine",
		Short: "Move invalid files out of the policies directory so cilium-agent can start",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			moved, err := policy.Quarantine(a.log, a.cfg.PoliciesDir, a.cfg.PoliciesRejected, a.cfg.ClusterName)
			for _, n := range moved {
				fmt.Fprintln(cmd.OutOrStdout(), n)
			}
			return err
		},
	}
}
