# kind-compose-provider

A [chaos-lab](https://github.com/blairham/chaos-lab) provider that stands environments up with
[kind-compose](https://github.com/blairham/kind-compose): an unchanged docker-compose project on a
kind cluster (or any cluster kind-compose can reach), described to chaos-lab by labels.

```sh
chaos-lab run -s HardKillRecovery --set component=api -provider kind-compose \
  -provider-opt project-directory=examples/environments/kind-compose-basic
```

For each run it:

1. runs `kind-compose up -d --wait` with the run id as the project name, so every run is its own
   namespace (or, with an owned-cluster target, its own cluster);
2. reads `kind-compose describe` and hands chaos-lab the kubeconfig, context, namespace and each
   service's pod labels, container and StatefulSet;
3. on a kind cluster, makes sure a pinned Chaos Mesh runs (Helm's Go SDK; no helm binary), so
   chaos-lab's HardKill kills containers and kind-compose's bare pods recover in place;
4. after the run, `kind-compose down -v --rmi local`: the project, its volumes and the images it
   built. An owned cluster goes with it; a shared one stays.

## Options (`-provider-opt key=value`)

| Key | |
| --- | --- |
| `project-directory` | the directory with `kind-compose.yml` |
| `config`, `file` | kind-compose.yml, or compose files (comma-separated) |
| `target` | a `kind-compose.yml` target |
| `project` | `-attach` only: the running project's name |
| `kind-compose` | the kind-compose binary (default: on PATH) |
| `chaos-mesh` | `false` to skip installing Chaos Mesh on kind (default `true`) |
| `chaos-mesh-version` | the chart version (default 2.8.10) |
| `prometheus` | `false` to skip installing Prometheus on kind (default `true`) |
| `prometheus-endpoint` | a Prometheus to read instead, `<namespace>/<service>:<port>` or a URL; nothing is installed |
| `metrics-server` | `true` to install metrics-server on kind, for `kubectl top` (default `false`) |
| `ready-path.<service>`, `http-port.<service>` | what chaos-lab's HTTP primitives use |

On kind the provider installs a pinned Prometheus (v3.17.0, server only, in namespace `monitoring`)
that scrapes the kubelets' cAdvisor metrics every 5s, and names it as the environment's `prometheus`
endpoint: chaos-lab reads container CPU and memory from it, and skips scenarios that need them
without one. On a `context:` target nothing is installed; name that cluster's Prometheus with
`prometheus-endpoint`. Like Chaos Mesh, both add-ons are applied idempotently and never removed.

Unknown keys, and per-service keys for services the project does not have, are errors.
A scenario's own environment files take precedence over `config` and `file`, and so does an
environment the scenario declares (its `RigSpec`), which the provider renders into a compose file for
the run with chaos-lab's `sdk/go/rig`. The options still choose the target. Rendering a declared environment needs
chaos-lab v0.1.0 or later and kind-compose v0.3.2 or later, which accepts `-f` from a directory with
no compose file of its own.

## Install

```sh
brew install blairham/tap/kind-compose-provider   # a bottle; --build-from-source works too
make install          # or from a checkout, into $(go env GOPATH)/bin
```

chaos-lab finds `kind-compose-provider` on `PATH`. It runs `kind-compose`, which must be installed
too (`brew install blairham/tap/kind-compose`). Releases are signed; see [SECURITY.md](SECURITY.md).

Run by hand, the binary is a small command line: `kind-compose-provider chaos-mesh -context
kind-<name>` installs the same pinned Chaos Mesh on a kind cluster, and `version` prints the
version. See [docs/cli.md](docs/cli.md).

## Test

`make test` needs no cluster. `make e2e` runs every example scenario (hard kill, network partition,
network delay, disk fault, CPU stress) through the provider twice on real kind clusters, each from
nothing back to nothing. It fails if a scenario's evidence is missing, if a run leaves anything
behind (a cluster, container, network or image named after its run id, a new dangling volume, or
provider or kind-compose state), or if the two runs differ. Other work on the same docker host does
not fail it. Every
scenario must PASS on amd64 and arm64 alike; IOChaos runs on arm64 from Chaos Mesh 2.8.10.
