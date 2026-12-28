# Getting started

This walks through one chaos-lab run on a laptop: kind-compose creates a kind cluster for the run and
deploys an unchanged compose project on it, the provider installs Chaos Mesh and Prometheus, chaos-lab
hard-kills the project's `api` containers and checks they come back, and the cluster is deleted
afterwards. It takes about four minutes.

## What you need

- docker, which kind runs on.
- [kind-compose](https://github.com/blairham/kind-compose) on `PATH` (`brew install
  blairham/tap/kind-compose`; this was run with v0.18.0). kind-compose creates the kind cluster itself.
- [chaos-lab](https://github.com/blairham/chaos-lab) (this was run with v0.13.0).
- Go, to build the provider from this checkout and the example scenario.

## 1. Build the provider

```sh
make build        # build/kind-compose-provider
```

chaos-lab never looks for a provider on `PATH`. Here it is run by its path; to use a released build
instead, see [Using a released build](#using-a-released-build).

## 2. Get a scenario and an environment

A scenario is a plugin binary named `<name>-scenario` in chaos-lab's plugin dir. Build chaos-lab's
example `HardKillRecovery` into a directory of your own and point chaos-lab at it:

```sh
export CHAOS_LAB_PLUGIN_DIR=$HOME/chaos-lab-plugins
GOBIN=$CHAOS_LAB_PLUGIN_DIR go install github.com/blairham/chaos-lab/examples/scenarios/go/hardkill@v0.13.0
mv $CHAOS_LAB_PLUGIN_DIR/hardkill $CHAOS_LAB_PLUGIN_DIR/hardkill-scenario
```

The environment is chaos-lab's `examples/environments/kind-compose-basic`: redis plus a two-replica
`api` that is ready only while it can reach redis. Copy it out of a chaos-lab checkout:

```sh
cp -R <chaos-lab checkout>/examples/environments/kind-compose-basic .
```

Its `kind-compose.yml` has two targets: `lab`, a shared cluster that outlives the runs, and
`ephemeral`, a cluster of the run's own, created by `up` and deleted by `down -v`. This walkthrough
uses `ephemeral`.

## 3. Run it

```sh
chaos-lab run -no-history -s HardKillRecovery --set component=api \
  -provider <this checkout>/build/kind-compose-provider \
  -provider-opt project-directory=kind-compose-basic -provider-opt target=ephemeral
```

The provider's own lines, with kind-compose's output (cluster creation, the image build, the
containers) left out:

```text
  > kind-compose up chaos-e5faf1011c
  > Chaos Mesh on kind-kind-compose-chaos-e5faf1011c: installed
  > Prometheus on kind-kind-compose-chaos-e5faf1011c: monitoring/prometheus:web
  > hard-killing 2 pod(s) of api: [api-1 api-2]
  > after recovery: 2 pod(s) [api-1 api-2]
  > pod api-1: same uid, restarts 0 -> 1
  > pod api-2: same uid, restarts 0 -> 1
  > kill evidence: 2 restarted in place, 0 replaced
  > tearing down environment chaos-e5faf1011c
  > kind-compose down -v chaos-e5faf1011c
PASS  HardKillRecovery  api recovered from a hard kill within 1m0s
```

Among kind-compose's lines are `Creating kind cluster kind-compose-chaos-e5faf1011c`, `Building api`
and, at the end, `Deleting kind cluster kind-compose-chaos-e5faf1011c`. "Same uid, restarts 0 -> 1" is
chaos-lab's evidence that the kill went through Chaos Mesh: the containers were killed in place and
kind-compose's bare pods recovered. The exit status is 0 for PASS.

## 4. Check nothing is left

```sh
kind get clusters                    # no kind-compose-chaos-<run id>
kind-compose-provider teardown       # lists the runs still up
```

```text
no runs are up
```

With `-provider-opt target=lab` instead, the run is a namespace on the shared `kind-chaos-lab`
cluster, which is faster to iterate on and stays after the run.

## Using a released build

Require the provider in your project's `chaos-lab.yaml`:

```yaml
requires:
  providers:
    chaos-lab/provider/kind-compose: "~> 0.7"
```

and chaos-lab fetches the signed build from `ghcr.io/blairham/chaos-lab/provider/kind-compose`,
verifies it and pins it in `chaos-lab.lock` on first use (`chaos-lab init` does it up front). Then
`-provider kind-compose` runs that build. To run a local build under that name instead,
`chaos-lab dev link chaos-lab/provider/kind-compose <checkout>`; `make install` puts one in
`$(go env GOPATH)/bin` to link.

## Next

- [Run modes](run-modes.md): a vcluster per run on a kind-aws cluster (`local`) or an existing one
  (`remote`), with AWS stand-ins and Pod Identity.
- [Provider options](reference/options.md): every option.
- [Command reference](cli.md): `teardown`, `chaos-mesh` and `version`.
