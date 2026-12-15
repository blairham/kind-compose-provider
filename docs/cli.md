# Command reference

<!-- Generated from the commands' own help by `make docs`. Do not edit by hand. -->

```
kind-compose-provider <command> [options]
```

chaos-lab starts the binary itself (`chaos-lab run -provider kind-compose`);
these commands are for people. Options take one dash or two (`-context`,
`--context`). Errors go to standard error and the exit code is 1.

| Command | What it does |
| --- | --- |
| [`chaos-mesh`](#chaos-mesh) | Install the pinned Chaos Mesh on a kind cluster |
| [`version`](#version) | Print the version |

## chaos-mesh

Install the pinned Chaos Mesh on a kind cluster.

```text
Usage: kind-compose-provider chaos-mesh -context=<kind-name> [options]

  Install Chaos Mesh 2.8.10 on a kind cluster, as Provision does on its own:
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
    The Chaos Mesh chart version. Defaults to 2.8.10.
```

## version

Print the version.

```text
Usage: kind-compose-provider version
```
