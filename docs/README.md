# kind-compose-provider docs

## Using it

| Doc | What it covers |
|---|---|
| [getting-started.md](getting-started.md) | **Start here.** One chaos-lab run on a kind cluster of its own: a compose project up, its pods hard-killed and recovered, the cluster gone |
| [run-modes.md](run-modes.md) | `local` and `remote` modes: a vcluster per run on a kind-aws cluster or an existing one, AWS stand-ins, Pod Identity, EKS, and runs that outlive chaos-lab |

## Reference

| Doc | What it covers |
|---|---|
| [reference/options.md](reference/options.md) | Every `-provider-opt`, the Prometheus and metrics-server add-ons, and the scenario's own environment |
| [cli.md](cli.md) | `teardown`, `chaos-mesh` and `version`, generated from the commands' own help by `make docs` |

## Design

| Doc | What it covers |
|---|---|
| [../AGENTS.md](../AGENTS.md#design-decisions) | Every design decision, with its reason |
