package main

import (
	"context"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/cilium/cilium/pkg/labelsfilter"

	"github.com/canonical/cilium-snap/ciliumd/internal/agentapi"
	"github.com/canonical/cilium-snap/ciliumd/internal/config"
	"github.com/canonical/cilium-snap/ciliumd/internal/gc"
	"github.com/canonical/cilium-snap/ciliumd/internal/k8smode"
	"github.com/canonical/cilium-snap/ciliumd/internal/kube"
	"github.com/canonical/cilium-snap/ciliumd/internal/labelsync"
	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

func (a *app) runCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "run",
		Short: "Run the daemon: label sync (standalone) or CiliumNode pod CIDRs (kubernetes), plus garbage collection",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := a.openStore()
			if err != nil {
				return err
			}
			if a.cfg.Mode != config.ModeKubernetes {
				if err := labelsfilter.ParseLabelPrefixCfg(a.log, nil, nil, ""); err != nil {
					return err
				}
			}
			g, ctx := errgroup.WithContext(cmd.Context())
			g.Go(func() error {
				gc.Run(ctx, a.log, s, a.cfg.GCInterval, a.gcKinds(s))
				return nil
			})
			if a.cfg.Mode == config.ModeKubernetes {
				g.Go(func() error { return k8smode.Run(ctx, a.log, a.cfg, s, a.cfg.NodeName) })
			} else {
				g.Go(func() error { return labelsync.Run(ctx, a.log, a.cfg, agentapi.NewUnix(agentapi.DefaultSocket)) })
			}
			return g.Wait()
		},
	}
}

func (a *app) gcCmd() *cobra.Command {
	var once bool
	cmd := &cobra.Command{
		Use:   "gc",
		Short: "Garbage collect stale identities, IPAM claims and CiliumNodes every GC_INTERVAL, or once with --once",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := a.openStore()
			if err != nil {
				return err
			}
			if !once {
				gc.Run(cmd.Context(), a.log, s, a.cfg.GCInterval, a.gcKinds(s))
				return nil
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), cliTimeout)
			defer cancel()
			ks, err := a.gcKinds(s)(ctx)
			if err != nil {
				return err
			}
			return gc.Once(ctx, a.log, s, 0, ks)
		},
	}
	cmd.Flags().BoolVar(&once, "once", false, "run a single round and exit")
	return cmd
}

// gcKinds returns the garbage collection kinds of the configured mode. The
// Kubernetes kinds need the API server, so they are built per round.
func (a *app) gcKinds(s store.Store) func(context.Context) ([]gc.Kind, error) {
	return func(ctx context.Context) ([]gc.Kind, error) {
		if a.cfg.Mode != config.ModeKubernetes {
			return []gc.Kind{gc.IdentityKind(s, a.cfg.ClusterID), gc.ClaimKind(s, a.cfg.NodeName, nil)}, nil
		}
		restCfg, err := kube.Load(a.cfg.K8sKubeconfig)
		if err != nil {
			return nil, err
		}
		c, err := k8smode.NewCluster(restCfg)
		if err != nil {
			return nil, err
		}
		return c.GCKinds(ctx, s, a.cfg.NodeName), nil
	}
}
