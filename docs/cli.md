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
| [`teardown`](#teardown) | List the runs that are still up, or tear some down |
| [`chaos-mesh`](#chaos-mesh) | Install the pinned Chaos Mesh on a kind cluster |
| [`version`](#version) | Print the version |

## teardown

List the runs that are still up, or tear some down.

```text
Usage: kind-compose-provider teardown [options] [<run id> ...]

  With no run id, list the runs this machine provisioned and has not torn
  down, and change nothing. With run ids, tear those down as chaos-lab
  would have: the project, and for a local or remote mode run its vcluster,
  its host namespace with its volumes, and its context in your kubeconfig.

  A run needs this when its chaos-lab did not tear it down: it was kept
  (chaos-lab run -keep), or chaos-lab and this provider were both killed.
  When only chaos-lab is killed, the provider tears its run down by itself.

Teardown Options:

  -force
    Tear a run down even though the provider process that provisioned it
    still runs. Its chaos-lab is then most likely still using it.
```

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
