// Command ciliumd is the helper daemon and CLI of the cilium snap.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/canonical/cilium-snap/ciliumd/internal/config"
	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

// cliTimeout bounds the one-shot commands.
const cliTimeout = 30 * time.Second

// app is the state shared by the subcommands, filled in before each runs.
type app struct {
	cfg config.Config
	log *slog.Logger
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := newRootCmd().ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ciliumd:", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	a := &app{log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	root := &cobra.Command{
		Use:           "ciliumd",
		Short:         "Helper daemon and CLI of the cilium snap",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(*cobra.Command, []string) (err error) {
			a.cfg, err = config.FromEnv()
			return err
		},
	}
	root.AddCommand(a.nodeNameCmd(), a.ipamCmd(), a.runCmd(), a.gcCmd(), a.policyCmd())
	return root
}

func (a *app) nodeNameCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "node-name",
		Short: "Print the Kubernetes node name of this host",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), a.cfg.NodeName)
		},
	}
}

func (a *app) openStore() (store.Store, error) {
	return store.NewEtcd(a.cfg.EtcdEndpoint)
}
