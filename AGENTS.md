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
| `make install` | `go install` it, for `chaos-lab dev link` (chaos-lab never looks on PATH) |
| `make test` | `go test -race ./...` (no cluster) |
| `make e2e` | nothing-to-nothing twice on real kind clusters (docker, kind, a few minutes) |
| `make docs` | regenerate `docs/cli.md` |

## Structure

- `cmd/kind-compose-provider/`: `main`, one line: `command.Main`.
- `command/`: Nomad-style CLI (hashicorp/cli + go-flags + lipgloss), and `Main`, which serves the
  plugin when chaos-lab's handshake cookie is set and runs the CLI otherwise.
- `internal/provider/`: the four calls, options, and per-run records.
- `internal/kc/`: the kind-compose CLI (`up`, `down`, `describe`). Never kind-compose's code.
- `pkg/chaosmesh/`: the pinned Chaos Mesh install through Helm's Go SDK, and where its daemon runs.
- `pkg/prometheus/`: the pinned Prometheus manifest, labeled for the provider that applies it.
- `internal/addons/`: applies the pinned Prometheus (`pkg/prometheus`) and metrics-server manifests, and
  the Prometheus relay a vcluster reaches its host's Prometheus through, server-side.
- `internal/kindaws/`: the kind-aws CLI (`create`, `kubeconfig`, `pod-identity list`/`delete`), and what
  a run's kind-aws target needs (`target.go`: the pin's `requires`, the lock beside the runs'
  kind-compose.yml files, the run's kind-aws.yml adopting its vcluster, and the dev override).
  Never kind-aws's code. Unless the `kind-aws` option names a binary, it runs the release `pin/`
  pins through `kind-compose plugin exec kind-aws` (`kindaws.Pinned`, in
  `$XDG_STATE_HOME/kind-compose-provider/kind-aws`), and a mode run records the kind-compose binary so
  Teardown runs the same way. To move the pin, run `kind-compose update` in `pin/` and commit both
  files; the lock must pin every platform (`TestTheLockPinsEveryPlatform`).
- `internal/vcluster/`: a run's vcluster through Helm's Go SDK, and the port-forward to its API.
- `pkg/services/`: chaos-lab's `redis` and `kafka` endpoints from a kind-aws services config and
  the instance installed from it.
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
  Its `chaos-daemon` is privileged, and a cluster that refuses it (a PodSecurity level on the
  namespace, or on a vcluster's host namespace) would leave Helm waiting out its 5 minutes: the install
  watches for the refusal (`pkg/chaosmesh/refused.go`: a controller's `FailedCreate` of pods or a
  vcluster's `SyncError` on a Pod, that says "is forbidden", seen since this attempt began, on a pod
  still Pending) and stops at once, quoting it. Both reasons also carry what refuses no pod: transient
  errors (an update conflict) and a vcluster's RBAC on other kinds (forbidden to update a Service's
  status on a real EKS host), both measured, hence the wording and kind tests; events outlive their attempt, hence the start time, which is not rounded down. Any
  other failed wait names each pod that is not ready and why.
- **Prometheus on kind, by default.** chaos-lab reads container CPU and memory from the
  environment's `prometheus` endpoint, so on a `kind` target the provider applies a pinned
  Prometheus (`pkg/prometheus/prometheus.yaml`: server only, cAdvisor every 5s, two hours in
  memory) and names `monitoring/prometheus:web`. `prometheus-endpoint` names another one instead,
  and is the only way on a `context:` target. metrics-server (pinned v0.9.1, plus
  `--kubelet-insecure-tls` for kind's self-signed kubelets) is opt-in: chaos-lab does not read it.
  Same rules as Chaos Mesh: only on kind, applied without forcing, never removed.
  **Under a vcluster** (`describe` reports `host`), both go on the host cluster, because they read
  the kubelets and a vcluster's stand-in kubelets refuse; a relay Deployment inside the vcluster
  (`addons.PrometheusRelay`, the modes' relay, dialing the host Service's ClusterIP, which routes because synced pods
  are host pods) keeps the endpoint `monitoring/prometheus:web`. Chaos Mesh stays inside the vcluster.
- **Options are strict.** An unknown key, or a per-service key for a service the project does not
  have, is an error.
- **A declared environment is rendered, not written by hand.** A scenario's own environment files
  win, then the environment it declares (its `RigSpec`), then the `config`/`file` options; the
  options still choose the target. The `RigSpec` is rendered by chaos-lab's `sdk/go/rig` into
  `runs/<run id>.compose.yaml` beside the run record (0600: environment overrides can be secrets),
  passed to kind-compose with `-f`, and removed with the record at Teardown. Its `http_port` and
  `ready_path` reach the descriptor unless the options set them. Its `tls` knob is the
  component's `http_tls`, and `Project.KafkaBrokers` becomes `endpoints["kafka"]`
  (`<namespace>/<broker>:9092`, the rig naming no Kafka port), which a kafka endpoint from the run's
  services replaces (`withEndpoints` runs after `descriptor`).
- **Modes put every run in its own vcluster.** `cluster=` (local: a kind-aws cluster, created with
  `kind-aws create` and a provider-owned config when it does not answer) or `context=` (remote: an
  existing cluster, never created) only chooses the **host**. On it the provider installs a vcluster
  named after the run id in a host namespace of the same name (refused if that namespace exists, since
  it is deleted with the vcluster), and everything else goes inside: Chaos Mesh, the Prometheus relay,
  kind-aws's stand-ins and the project. The environment is the same on kind-aws and on EKS, and a run
  leaves nothing on the host. The vcluster is pinned to chaos-lab's integration suite's version
  (0.38.1, `loft-sh/vcluster-oss`).
  `node-selector` and `tolerations` place the run on a shared host: the control plane gets both as
  scheduling, the tolerations are enforced on every synced pod, and the selector limits the host nodes
  the vcluster syncs, which is what makes vcluster add it to each synced pod (measured on 0.38.1). It also
  syncs **every** node the selector matches, used or not, so a plain DaemonSet inside would cover them all.
  Without them, a run lands wherever the host's scheduler puts untolerated pods, which on a shared cluster
  is usually its system nodes.
- **In a mode, Chaos Mesh's privileged daemon runs only on nodes holding the run's pods**
  (`internal/provider/runnodes.go`, `chaosmesh.DaemonOnNamed`). It is installed on no node (a required
  node-affinity term no node matches), and for as long as the provider holds the run it names each node a
  pod of the run's namespace is assigned to (`chaosmesh.DaemonOn`: one `metadata.name` term per node,
  never removed), and Provision waits for a ready daemon on each before handing the run over. Node names,
  not a label: a vcluster hands a pod's node selector to the host as it is, and a label on a vcluster's
  node is not on the host's, so the host never schedules it (measured). The DaemonSet controller replaces
  the affinity of each pod with its own node-name term, which is all the host sees. `OnDelete`, so a node
  named mid-run adds a daemon and restarts none. Chaos Mesh's own pods, the Prometheus relay and the
  vcluster's DNS are not the run's.
- **The vcluster's API is reached through the host's API server only.** The provider process holds a
  port-forward to the control plane pod for the run (`vcluster.Forward`, which opens a new connection
  when one drops, where client-go's forwarder would stop for good), writes the run's kubeconfig
  (`runs/<run id>.kubeconfig`, context `vcluster-<run id>`) and merges that context into the user's
  kubeconfig without touching the current context. chaos-lab keeps the provider running until it has
  torn the run down, so the forward outlives the scenario. Nothing is published on a node port.
  Attach in a mode is refused: a run's vcluster lives only while its run does.
- **kind-compose is pointed at the vcluster, not told about it.** The run gets its own
  `runs/<run id>.kind-compose.yml` with a single `context:` target, and the project's compose files
  (found as kind-compose finds them) are passed with `-f`. With `services`, that target is
  `provider: kind-aws` instead (`requires` and `runs/kind-compose.lock` from `pin/`), whose
  `runs/<run id>.kind-aws.yml` is the services file with the vcluster as its `context:` and `vcluster:`
  (blairham/kind-aws#97), and each `podIdentity:` entry's namespace set to the run's. So `up` installs
  the stand-ins before the project, and `down` removes them. The `kind-aws` option becomes a kind-compose
  dev override (`runs/<run id>.dev.yml`, `KIND_COMPOSE_DEV_OVERRIDES`), for Teardown's `down` too.
- **The stand-ins' endpoints come from the instance, not re-derived.** The services config gives
  ports, TLS and credentials; the instance's state ConfigMap (`kind-aws-services`) maps each AWS name
  to its Service, and its `kind-aws-ca` Secret holds the CA. MSK's brokers are handed over at their AWS
  names with `kafka.broker_map` (chaos-lab after v0.4.0). A cluster-mode ElastiCache group's nodes are the
  state's names under its configuration endpoint's domain (`clustercfg.` dropped), each mapped by
  `redis.node_map` to the pod kind-aws recorded, so no node naming is re-derived here. MSK IAM signs with
  the `kind-aws-iam` keys of the first `podIdentity` entry granting `msk`; SCRAM still wins when both are
  on, as it did before IAM was read.
- **Pod Identity mirrors EKS** (`internal/provider/podidentity.go`): the services file's `podIdentity:` entries are
  the run's associations, each a ServiceAccount in the run's namespace. The vcluster syncs ServiceAccounts to
  the host, and kind-aws, through the run's kind-aws target and its `vcluster:`, does the rest: the
  ServiceAccounts, the associations on the host for their copies (`vcluster.HostName`, vcluster 0.38.1's naming),
  the run's own S3 and STS for those pods, and the stand-ins accepting their sessions. A host without kind-aws's
  Pod Identity (EKS, a plain cluster: `pod-identity list` answers `ErrNoPodIdentity`) gets kind-aws's static keys
  in the run's `kind-aws-iam` Secret instead, and no ServiceAccount sync. The project cannot name them (the key
  names carry the run's namespace, and the same `up` makes them), so `internal/provider/statickeys.go` reads the
  project's model with `kind-compose config` and layers `runs/<run id>.static-keys.yaml` last: each service
  running as an entry's ServiceAccount gets its keys by `x-kind-compose.secretEnv` (kind-compose v0.9.0), keeping
  the rest of its `x-kind-compose`, and the run's STS, S3 and region where it sets none. The record's `podIdentity` is set
  before the vcluster, and Teardown deletes any runtime association `down` left for the run's host namespace
  (`pod-identity list`/`delete`). kind-aws's webhook knows nothing of vclusters.
- **Mode Teardown**: `kind-compose down` inside the vcluster when it can be reached (its images and
  kind-compose's state are on this machine), then the context in the user's kubeconfig, then the vcluster
  and its host namespace (Helm uninstall without waiting, then the namespace's deletion, waited for, which
  takes the volume claims Helm leaves). The stand-ins go with the vcluster. The wait is last, and
  `down` gets at most half of the time, because `Abandon` has 30 seconds and an EKS namespace takes a minute.
- **A run that outlives its chaos-lab** (`internal/provider/abandon.go`): the SDK's parent watch calls
  `Abandon` when chaos-lab was killed, which tears down the runs this process holds and tells nobody (the
  pipes are dead). When the provider died too, or with `-keep`, the record is what is left, and the
  `teardown` command works from it; a record's `pid` is how it tells a run still going.

- **`pkg/` is shared with k3s-provider, at a released tag.** `pkg/chaosmesh`, `pkg/prometheus` and
  `pkg/services` are k3s-provider's too (its #11), so the pinned Chaos Mesh (and the arm64 rules that came
  with 2.8.10), the Prometheus manifest and kind-aws's services contract are one in both providers. What
  differs is an option, not a copy: k3s's containerd socket and one controller (`chaosmesh.Options`), the
  owner the Prometheus objects are labeled with (`prometheus.Manifest`). They are this module's public API:
  a change that breaks a caller is a `feat!:`, and k3s-provider moves when it bumps. Everything else stays
  `internal/`.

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
- `e2e.yml` runs `make e2e SCENARIO=<name>` on an amd64 runner, one job per scenario, for every pull
  request, every push to `main` and weekly; `Scenarios on kind (amd64)` passes only when they all did
  and is the check `main` requires. It runs with the chaos-lab version `go.mod` requires and pinned kind and kind-compose releases
  (bump those two in the workflow by hand). It fails if the test skipped.
- `pr-title.yml` requires a Conventional Commit title: it is the changelog entry and the bump.
- Releases are release-please's (`release-please.yml`): merging its `chore(main): release X.Y.Z`
  pull request tags and calls `release.yml`, which runs `go-release.yml`: archives, a signed
  `checksums.txt` and provenance. `publish-plugin.yml` then publishes the release as the signed
  chaos-lab plugin `ghcr.io/blairham/chaos-lab/provider/kind-compose`, which is how users get it; there is no
  Homebrew formula.
  The first release is `v0.0.0`. No image.
- The repository needs the same settings as kind-compose: the `RELEASE_APP_CLIENT_ID` variable,
  the `RELEASE_APP_PRIVATE_KEY` secret, private vulnerability reporting,
  and a `main` ruleset requiring the CI and PR title checks.

## Testing

- Unit tests fake kind-compose (a `KindCompose` interface, and a shell-script stand-in for the CLI
  runner), kind-aws (`KindAWS`), the vcluster (`VCluster`), the clusters (`Kube`, client-go's fake)
  and the Chaos Mesh install. They need no cluster, and set `KUBECONFIG` to a temporary file.
- The modes are not in `make e2e` yet: they need a kind-aws release with the services layer. Their
  evidence is a local run recorded in the pull request that added them.
- `CPUStressInAVCluster` is `CPUStressStaysReady` under kind-compose's `isolation: vcluster`: both runs share one
  kind cluster the test makes, and neither may leave its namespace there. It needs kind-compose v0.5.0 or newer.
- `make e2e` is the evidence that matters: it inventories docker and the provider's state, runs
  chaos-lab twice from nothing, and compares. It has been shown to fail with every leftover listed
  when teardown is skipped (`-keep`). Only what a run made counts (`leftovers` in
  `e2e/inventory_test.go`: names carrying the run id, new dangling volumes, the test's own state),
  because the docker host is shared and other sessions' containers come and go mid-run.
