// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package prometheus is the pinned Prometheus chaos-lab's Kubernetes providers
// put in a cluster: one server, in memory, that scrapes the kubelets' cAdvisor
// metrics every 5s, which chaos-lab reads container CPU and memory from.
//
// It is shared with k3s-provider, so a fix (or Renovate's image bump) reaches
// both providers at once; applying it is each provider's own.
package prometheus

import (
	"bytes"
	_ "embed"
)

// Where it is in the cluster.
const (
	Namespace = "monitoring"
	Service   = "prometheus"
	Port      = "web"
	// Endpoint is the same, as chaos-lab names an endpoint.
	Endpoint = Namespace + "/" + Service + ":" + Port
)

//go:embed prometheus.yaml
var manifest []byte

// Manifest is the Kubernetes manifest as owner applies it: every object
// labeled app.kubernetes.io/managed-by=owner, and its cluster-wide RBAC named
// <owner>-prometheus, so two providers on one cluster do not share it.
func Manifest(owner string) []byte {
	return bytes.ReplaceAll(manifest, []byte("__OWNER__"), []byte(owner))
}
