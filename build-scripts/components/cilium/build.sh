#!/bin/bash
# Build cilium-agent and its host-side helpers, plus the eBPF C sources.
#
# Uses the same make targets as upstream's own agent image
# (images/cilium/Dockerfile:44-45), so what lands in the snap matches what
# lands in quay.io/cilium/cilium:
#
#   build-container          -> daemon, cilium-dbg, cilium-health, bugtool,
#                               hubble, plugins/cilium-cni, tools/*
#   install-container-binary -> installs the above into $DESTDIR/usr/bin and,
#                               via its install-bpf dependency (Makefile:200),
#                               copies bpf/ into $DESTDIR/var/lib/cilium/bpf.
#
# NOSTRIP=1 keeps symbols (Makefile.defs:149-156); useful while debugging a PoC.

INSTALL="${1}"

set -eu

export GOTOOLCHAIN=local
export CGO_ENABLED=0
# Snapcraft's `platforms:` shorthand currently builds each arch natively
# (build-on == build-for), so `go env GOARCH` is already correct; this only
# matters if a future build-on/build-for split cross-builds instead, same as
# upstream's own Dockerfile (images/cilium/Dockerfile:44, GOARCH=${TARGETARCH}).
export GOARCH="${CRAFT_ARCH_BUILD_FOR:-$(go env GOARCH)}"

make \
  DESTDIR="${INSTALL}" \
  PKG_BUILD=1 \
  NOSTRIP=1 \
  build-container install-container-binary

# CRDs for kubernetes mode (`cilium-snap.setup-k8s`). The operator normally
# registers these from the same embedded YAML; without one, they are applied by
# hand. Only the CRDs the agent in this snap consumes are shipped.
CRD_SRC="pkg/k8s/apis/cilium.io/client/crds"
CRD_DST="${INSTALL}/cilium/manifests/crds"
mkdir -p "${CRD_DST}"
for crd in \
  v2/ciliumcidrgroups \
  v2/ciliumclusterwidenetworkpolicies \
  v2/ciliumendpoints \
  v2/ciliumidentities \
  v2/ciliumloadbalancerippools \
  v2/ciliumnetworkpolicies \
  v2/ciliumnodeconfigs \
  v2/ciliumnodes \
  v2alpha1/ciliuml2announcementpolicies \
  v2alpha1/ciliumpodippools; do
  cp "${CRD_SRC}/${crd}.yaml" "${CRD_DST}/$(basename "${crd}").yaml"
done
