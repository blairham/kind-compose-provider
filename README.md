# kind-compose-provider

[![CI](https://github.com/blairham/kind-compose-provider/actions/workflows/ci.yml/badge.svg)](https://github.com/blairham/kind-compose-provider/actions/workflows/ci.yml)
[![CodeQL](https://github.com/blairham/kind-compose-provider/actions/workflows/codeql.yml/badge.svg)](https://github.com/blairham/kind-compose-provider/actions/workflows/codeql.yml)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/blairham/kind-compose-provider/badge)](https://scorecard.dev/viewer/?uri=github.com/blairham/kind-compose-provider)
[![Go Reference](https://pkg.go.dev/badge/github.com/blairham/kind-compose-provider.svg)](https://pkg.go.dev/github.com/blairham/kind-compose-provider)
[![Go version](https://img.shields.io/github/go-mod/go-version/blairham/kind-compose-provider)](go.mod)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

A [chaos-lab](https://github.com/blairham/chaos-lab) provider that stands environments up with
[kind-compose](https://github.com/blairham/kind-compose): an unchanged docker-compose project on a
kind cluster (or any cluster kind-compose can reach), described to chaos-lab by labels.

## Why

A chaos scenario needs the environment it breaks, and most services already describe theirs in a
compose file. This provider runs that file unchanged on Kubernetes through kind-compose, one project
per run, with Chaos Mesh and Prometheus in place so chaos-lab's faults and measurements work, and takes
it all down afterwards. The run modes put every run in a vcluster of its own, so a scenario sees the
same environment on a laptop as on a shared EKS cluster.

## What works

| | |
|---|---|
| A project per run | `kind-compose up` with the run id as the project name: its own namespace, or with an owned-cluster target its own kind cluster |
| Faults | a pinned Chaos Mesh (chart 2.8.10) on kind, so a hard kill kills containers in place; on amd64 and arm64 |
| Metrics | a pinned Prometheus on kind, or another one you name; metrics-server on request |
| Declared environments | a scenario's `RigSpec`, rendered into a compose file for the run |
| Run modes | `local` (a vcluster per run on a kind-aws cluster, created when missing) and `remote` (a vcluster per run on an existing cluster, EKS included) |
| AWS stand-ins | [kind-aws](https://github.com/blairham/kind-aws)'s RDS, ElastiCache, MSK and S3 in a mode run (`services`), with Pod Identity on a kind-aws host and static keys elsewhere |
| Cleanup | `kind-compose down -v --rmi local` at Teardown, a teardown when chaos-lab is killed, and `kind-compose-provider teardown` for what is left |

Every option is in [the options reference](docs/reference/options.md).

## Quick start

From a directory holding chaos-lab's `examples/environments/kind-compose-basic`, with kind-compose on
`PATH` and chaos-lab's `HardKillRecovery` scenario in its plugin dir:

```sh
make build    # in this checkout
chaos-lab run -s HardKillRecovery --set component=api \
  -provider <this checkout>/build/kind-compose-provider \
  -provider-opt project-directory=kind-compose-basic -provider-opt target=ephemeral
# ...
#   > kill evidence: 2 restarted in place, 0 replaced
#   > kind-compose down -v chaos-e5faf1011c
# PASS  HardKillRecovery  api recovered from a hard kill within 1m0s
```

[Getting started](docs/getting-started.md) walks through it, with the scenario, the environment and
the full output.

### Install

chaos-lab installs it. Require it in your project's `chaos-lab.yaml`:

```yaml
requires:
  providers:
    chaos-lab/provider/kind-compose: "~> 0.7"
```

and chaos-lab fetches the signed build from `ghcr.io/blairham/chaos-lab/provider/kind-compose`,
verifies it and pins it in `chaos-lab.lock` on first use (`chaos-lab init` does it up front). To run a
local build instead, `chaos-lab dev link chaos-lab/provider/kind-compose <checkout>`; `make install`
puts one in `$(go env GOPATH)/bin` to link. chaos-lab never looks for a provider on `PATH`.

It runs `kind-compose`, which must be installed too (`brew install blairham/tap/kind-compose`).

Run by hand, the binary is a small command line: `kind-compose-provider chaos-mesh -context
kind-<name>` installs the same pinned Chaos Mesh on a kind cluster, and `version` prints the
version. See [docs/cli.md](docs/cli.md).

## How it runs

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

In a mode (`chaos-lab run -m local`), the provider instead installs a vcluster named after the run id
on the host (a kind-aws cluster for `local`, an existing cluster for `remote`), puts Chaos Mesh, a
Prometheus relay, the AWS stand-ins and the project inside it, and deletes the vcluster and its host
namespace at Teardown. When chaos-lab is killed, the provider tears its runs down by itself; a run the
provider could not tear down, or one kept with `-keep`, is listed and removed by
`kind-compose-provider teardown`. [Run modes](docs/run-modes.md) has all of it, and EKS.

## Documentation

| | |
|---|---|
| [Getting started](docs/getting-started.md) | the quick start above, step by step |
| [Run modes](docs/run-modes.md) | `local` and `remote`, AWS stand-ins, Pod Identity, EKS, runs that outlive chaos-lab |
| [Provider options](docs/reference/options.md) | every option, the add-ons, the scenario's own environment |
| [Command reference](docs/cli.md) | `teardown`, `chaos-mesh` and `version` |
| [Design decisions](AGENTS.md#design-decisions) | why it is built this way |

### Known gaps

- On a real EKS host, Pod Identity associations are not created through the EKS API
  ([#27](https://github.com/blairham/kind-compose-provider/issues/27)); runs get static keys there instead.
- On a host with kind-aws's own Pod Identity, an MSK cluster with IAM auth has no static keys to sign
  with, so that run is refused.
- Not run on EKS yet: `NetworkPartitionRecovery`, `DeclaredEnvironmentRecovery` and a project that
  builds images. CI runs the scenarios on kind only, and the run modes are not in `make e2e` yet.
- EC2 nodes only on EKS: Chaos Mesh's daemon is privileged, which Fargate does not allow.
- A project that builds images needs `registry=` in either mode.
- Chaos Mesh, Prometheus and metrics-server are never removed from a cluster they were installed on.

## Tests

```sh
make test   # go test -race ./..., no cluster
make e2e    # every example scenario, twice, on real kind clusters
```

`make test` needs no cluster. `make e2e` runs every example scenario (hard kill, network partition,
network delay, disk fault, CPU stress) through the provider twice on real kind clusters, each from
nothing back to nothing. It fails if a scenario's evidence is missing, if a run leaves anything
behind (a cluster, container, network or image named after its run id, a new dangling volume, or
provider or kind-compose state), or if the two runs differ. Other work on the same docker host does
not fail it. Every
scenario must PASS on amd64 and arm64 alike; IOChaos runs on arm64 from Chaos Mesh 2.8.10.

## Contributing

Contributions are welcome; read [CONTRIBUTING.md](CONTRIBUTING.md) first. Contributions require a
signed [CLA](CLA.md). This project follows a [Code of Conduct](CODE_OF_CONDUCT.md).

## Security

Report vulnerabilities privately, never in a public issue; see [SECURITY.md](SECURITY.md), which also
lists what the provider can do on your machine and clusters.

Releases are signed with cosign; see [Verifying a release](SECURITY.md#verifying-a-release).

## License

[Apache License 2.0](LICENSE). See [NOTICE](NOTICE).
