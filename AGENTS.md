# AGENTS.md: kind-compose-provider

Guidance for AI coding agents working in this repo. `CLAUDE.md` imports it.

## Project overview

chaos-lab's provider for kind-compose. chaos-lab starts the binary through HashiCorp go-plugin
(gRPC) and calls Info, Provision, Attach and Teardown; the provider drives the kind-compose CLI and
answers with an `EnvironmentDescriptor`. Module `github.com/blairham/kind-compose-provider`, Go 1.27.

## Quick reference

| | |
| --- | --- |
| `make build` | `build/kind-compose-provider` |
| `make install` | `go install` it, where chaos-lab finds it on PATH |
| `make test` | `go test -race ./...` (no cluster) |
| `make e2e` | nothing-to-nothing twice on real kind clusters (docker, kind, a few minutes) |
| `make docs` | regenerate `docs/cli.md` |

## Structure

- `cmd/kind-compose-provider/`: `main`, one line: `command.Main`.
- `command/`: Nomad-style CLI (hashicorp/cli + go-flags + lipgloss), and `Main`, which serves the
  plugin when chaos-lab's handshake cookie is set and runs the CLI otherwise.
- `internal/provider/`: the four calls, options, and per-run records.
- `internal/kc/`: the kind-compose CLI (`up`, `down`, `describe`). Never kind-compose's code.
- `internal/chaosmesh/`: the pinned Chaos Mesh install through Helm's Go SDK.
- `internal/addons/`: the pinned Prometheus and metrics-server manifests, server-side applied.
- `e2e/`: the end-to-end test, built only with `-tags e2e`.

## Design decisions

- **The kind-compose CLI is the whole interface.** kind-compose's packages are `internal/`; the
  provider runs the binary and parses `describe`'s JSON. A kind-compose without `describe` is
  refused with a message saying so.
- **Everything is named after the run id**: the project, so its namespace, and with an owned
  target its cluster. Teardown gets only the run id, so Provision writes a run record
  (`$XDG_STATE_HOME/kind-compose-provider/runs/<run id>.json`) **before** `up`, and Teardown reads
  it: a run that failed halfway is still torn down, and Teardown without a record is a no-op.
- **Teardown is `down -v --rmi local`.** Every run is its own project, so the images it built are
  its own and would pile up otherwise.
- **Chaos Mesh: the provider installs, the cluster owns.** Only when describe says the target is
  `kind`; never on a `context:` target, whose owner decides. Never uninstalled. Idempotent: the
  pinned version already deployed is left alone. Helm's cache is the provider's own
  (`$XDG_CACHE_HOME/kind-compose-provider/helm`), never the user's Helm config.
- **Prometheus on kind, by default.** chaos-lab reads container CPU and memory from the
  environment's `prometheus` endpoint, so on a `kind` target the provider applies a pinned
  Prometheus (`internal/addons/prometheus.yaml`: server only, cAdvisor every 5s, two hours in
  memory) and names `monitoring/prometheus:web`. `prometheus-endpoint` names another one instead,
  and is the only way on a `context:` target. metrics-server (pinned v0.9.1, plus
  `--kubelet-insecure-tls` for kind's self-signed kubelets) is opt-in: chaos-lab does not read it.
  Same rules as Chaos Mesh: only on kind, applied without forcing, never removed.
- **Options are strict.** An unknown key, or a per-service key for a service the project does not
  have, is an error.
- **A declared environment is rendered, not written by hand.** A scenario's own environment files
  win, then the environment it declares (its `RigSpec`), then the `config`/`file` options; the
  options still choose the target. The `RigSpec` is rendered by chaos-lab's `sdk/go/rig` into
  `runs/<run id>.compose.yaml` beside the run record (0600: environment overrides can be secrets),
  passed to kind-compose with `-f`, and removed with the record at Teardown. Its `http_port` and
  `ready_path` reach the descriptor unless the options set them.

## Conventions

- Go, gofumpt, golangci-lint v2 via the pre-commit hook (never by hand); SPDX header on every
  `.go` file. American English, no em dashes in prose.
- chaos-lab is required at a released tag (`go get github.com/blairham/chaos-lab@vX.Y.Z`). Never
  add a local `replace`: CI cannot resolve it.
- The baseline's synced files (`.golangci.yml`, `.pre-commit-config.yaml`, `.gitleaks.toml`,
  `.yamllint.yml`, `.editorconfig`, `.github/renovate.json5`, `.github/CODEOWNERS`, the Scorecard and
  CodeQL workflows) are rendered by `blairham/.github`'s `make sync REPO=kind-compose-provider`;
  never hand-edit them. It is listed in `repos.yml` there, so the weekly drift check covers it.

## CI/CD

- `ci.yml` calls `blairham/.github`'s `go-ci.yml` (Pre-commit, Build and test on Ubuntu and macOS,
  Fuzz); its checks report as `CI / <job>`.
- `e2e.yml` runs `make e2e` on an amd64 runner for every pull request, every push to `main` and
  weekly, with the chaos-lab version `go.mod` requires and pinned kind and kind-compose releases
  (bump those two in the workflow by hand). It fails if the test skipped.
- `pr-title.yml` requires a Conventional Commit title: it is the changelog entry and the bump.
- Releases are release-please's (`release-please.yml`): merging its `chore(main): release X.Y.Z`
  pull request tags and calls `release.yml`, which runs `go-release.yml`: archives, a signed
  `checksums.txt`, provenance, and the bottled Homebrew formula in `blairham/homebrew-tap`
  (`homebrew_bottles:`, from the `blairham/goreleaser` fork). The first release is `v0.0.0`. No image.
- The repository needs the same settings as kind-compose: the `RELEASE_APP_CLIENT_ID` variable,
  the `RELEASE_APP_PRIVATE_KEY` and `HOMEBREW_TAP_TOKEN` secrets, private vulnerability reporting,
  and a `main` ruleset requiring the CI and PR title checks.

## Testing

- Unit tests fake kind-compose (a `KindCompose` interface, and a shell-script stand-in for the CLI
  runner) and the Chaos Mesh install. They need no cluster.
- `make e2e` is the evidence that matters: it inventories docker and the provider's state, runs
  chaos-lab twice from nothing, and compares. It has been shown to fail with every leftover listed
  when teardown is skipped (`-keep`). Only what a run made counts (`leftovers` in
  `e2e/inventory_test.go`: names carrying the run id, new dangling volumes, the test's own state),
  because the docker host is shared and other sessions' containers come and go mid-run.
