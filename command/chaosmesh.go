// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package command

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/blairham/kind-compose-provider/internal/provider"
	"github.com/blairham/kind-compose-provider/pkg/chaosmesh"
)

// ChaosMeshCommand installs the provider's pinned Chaos Mesh on a kind
// cluster by hand: what Provision does on its own, for a cluster a person
// stood up.
type ChaosMeshCommand struct{ Meta }

// ChaosMeshOptions are chaos-mesh's options.
type ChaosMeshOptions struct {
	Context      string `long:"context"       required:"true"`
	Kubeconfig   string `long:"kubeconfig"`
	ChartVersion string `long:"chart-version"`
}

// Name is the command's name.
func (c *ChaosMeshCommand) Name() string { return cmdChaosMesh }

// Synopsis implements cli.Command.
func (c *ChaosMeshCommand) Synopsis() string {
	return "Install the pinned Chaos Mesh on a kind cluster"
}

// Help implements cli.Command.
func (c *ChaosMeshCommand) Help() string {
	return helpText(fmt.Sprintf(`
Usage: kind-compose-provider chaos-mesh -context=<kind-name> [options]

  Install Chaos Mesh %s on a kind cluster, as Provision does on its own:
  Helm's Go SDK (no helm binary), containerd as the runtime, no dashboard,
  into the chaos-mesh namespace. A cluster already running that version is
  left alone; another version is upgraded. It never uninstalls.

  Only kind contexts (kind-*) are accepted: Chaos Mesh brings cluster-wide
  CRDs and a privileged daemon, and on any other cluster that is its owner's
  decision. Helm's chart cache is the provider's own, never ~/.config/helm.

Chaos-mesh Options:

  -context=<name>
    The kind cluster's kube context, e.g. kind-chaos-lab. Required: the
    current context is never used.

  -kubeconfig=<path>
    The kubeconfig holding the context. Defaults to kubectl's loading
    rules ($KUBECONFIG, else ~/.kube/config).

  -chart-version=<version>
    The Chaos Mesh chart version. Defaults to %s.
`, chaosmesh.DefaultVersion, chaosmesh.DefaultVersion))
}

// Run implements cli.Command.
func (c *ChaosMeshCommand) Run(args []string) int {
	var opts ChaosMeshOptions
	rest, ok := c.Parse(c.Name(), &opts, args)
	if !ok {
		return 1
	}
	if len(rest) > 0 {
		c.UI.Error(fmt.Sprintf("chaos-mesh takes no arguments, got %v", rest))
		return 1
	}
	if !strings.HasPrefix(opts.Context, "kind-") {
		c.UI.Error(fmt.Sprintf("refusing context %q: chaos-mesh installs only on kind clusters (kind-*)", opts.Context))
		return 1
	}
	p, err := provider.New(Version)
	if err != nil {
		c.UI.Error(err.Error())
		return 1
	}
	c.UI.Info(fmt.Sprintf("Installing Chaos Mesh on %s ...", opts.Context))
	res, err := chaosmesh.Ensure(ctx(), chaosmesh.Cluster{Kubeconfig: opts.Kubeconfig, Context: opts.Context},
		chaosmesh.Options{Version: opts.ChartVersion, CacheDir: filepath.Join(p.CacheDir, "helm")})
	if err != nil {
		c.UI.Error(err.Error())
		return 1
	}
	version := opts.ChartVersion
	if version == "" {
		version = chaosmesh.DefaultVersion
	}
	c.UI.Output(styles.accent.Render("✔") + fmt.Sprintf(" Chaos Mesh %s on %s: %s", version, opts.Context, res))
	return 0
}
