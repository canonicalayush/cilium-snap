package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/canonical/cilium-snap/ciliumd/internal/ipam"
	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

func (a *app) ipamCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "ipam", Short: "Manage the per-node pod CIDR pool"}
	cmd.AddCommand(a.ipamInitCmd(), a.ipamClaimCmd(), a.ipamReleaseCmd(), a.ipamShowCmd())
	return cmd
}

// withStore runs f with the etcd store and a context bounded by cliTimeout.
func (a *app) withStore(cmd *cobra.Command, f func(context.Context, store.Store) error) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), cliTimeout)
	defer cancel()
	s, err := a.openStore()
	if err != nil {
		return err
	}
	return f(ctx, s)
}

func (a *app) ipamInitCmd() *cobra.Command {
	var o ipam.InitOptions
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Store the pool configuration unless it exists (flags default to POD_CIDR, SERVICE_CIDR, NODE_CIDR_MASK)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f := cmd.Flags()
			if !f.Changed("pod-cidr") {
				o.PodCIDR = a.cfg.PodCIDR
			}
			if !f.Changed("service-cidr") {
				o.ServiceCIDR = a.cfg.ServiceCIDR
			}
			if !f.Changed("node-cidr-mask") {
				o.NodeCIDRMask = a.cfg.NodeCIDRMask
			}
			return a.withStore(cmd, func(ctx context.Context, s store.Store) error {
				cfg, err := ipam.Init(ctx, s, a.cfg.K8sSnapArgsDir, o)
				if err != nil {
					return err
				}
				out, err := json.Marshal(cfg)
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), string(out))
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&o.Force, "force", false, "overwrite an existing pool configuration")
	cmd.Flags().StringVar(&o.PodCIDR, "pod-cidr", "", "cluster pod CIDR")
	cmd.Flags().StringVar(&o.ServiceCIDR, "service-cidr", "", "cluster service CIDR")
	cmd.Flags().IntVar(&o.NodeCIDRMask, "node-cidr-mask", 0, "prefix length of the per-node CIDRs")
	return cmd
}

func (a *app) ipamClaimCmd() *cobra.Command {
	var node, rng string
	cmd := &cobra.Command{
		Use:   "claim",
		Short: "Print the pod CIDR of a node, claiming one if needed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			node = a.defaultNode(node)
			if !cmd.Flags().Changed("range") {
				rng = a.cfg.IPv4Range
			}
			local, err := ipam.LocalPrefixes()
			if err != nil {
				return err
			}
			return a.withStore(cmd, func(ctx context.Context, s store.Store) error {
				cidr, err := ipam.Claim(ctx, s, node, rng, local)
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), cidr)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&node, "node", "", "node name (default: this node)")
	cmd.Flags().StringVar(&rng, "range", "", "claim this CIDR instead of carving one (default: IPV4_RANGE)")
	return cmd
}

func (a *app) ipamReleaseCmd() *cobra.Command {
	var node string
	cmd := &cobra.Command{
		Use:   "release",
		Short: "Delete the pod CIDR claim and the kvstore node records of a node",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			node = a.defaultNode(node)
			return a.withStore(cmd, func(ctx context.Context, s store.Store) error {
				return ipam.Release(ctx, s, node)
			})
		},
	}
	cmd.Flags().StringVar(&node, "node", "", "node name (default: this node)")
	return cmd
}

func (a *app) ipamShowCmd() *cobra.Command {
	var node, field string
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Print pod-cidr, service-cidr or node-cidr",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			node = a.defaultNode(node)
			return a.withStore(cmd, func(ctx context.Context, s store.Store) error {
				v, err := ipam.Show(ctx, s, node, field)
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), v)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&node, "node", "", "node name (default: this node)")
	cmd.Flags().StringVar(&field, "field", "", "pod-cidr, service-cidr or node-cidr")
	_ = cmd.MarkFlagRequired("field")
	return cmd
}

func (a *app) defaultNode(node string) string {
	if node != "" {
		return node
	}
	return a.cfg.NodeName
}
