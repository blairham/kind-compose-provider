# Provider options

Every option the provider reads, passed as `-provider-opt key=value` on the chaos-lab command line, or
under a mode's `options:` in a chaos-lab config (see [Run modes](../run-modes.md)). The command line the
provider answers to directly (`teardown`, `chaos-mesh`, `version`) is in [the command reference](../cli.md).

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
| `prometheus-endpoint` | a Prometheus to read instead, `<namespace>/<service>:<port>` (the Service port by number or name; in a mode the provider looks a name up on the host and relays its number) or a URL; nothing is installed |
| `metrics-server` | `true` to install metrics-server on kind, for `kubectl top` (default `false`) |
| `ready-path.<service>`, `http-port.<service>` | what chaos-lab's HTTP primitives use |
| `cluster` | local mode: the kind-aws cluster that hosts each run's vcluster, created when missing |
| `context`, `kubeconfig` | remote mode: the existing cluster that hosts each run's vcluster |
| `registry` | either mode: where images the project builds are pushed for the vcluster to pull |
| `services` | either mode: a kind-aws.yml whose `rds`, `elasticache` and `msk` stand-ins each run gets, and whose `podIdentity` entries are its Pod Identity associations on a kind-aws host |
| `kind-aws` | a kind-aws binary (v0.12.0 or later) to run instead of the pinned one: kind-compose runs it as its kind-aws target through a dev override, and the provider runs it for `create` and for what a run left on its host. Unset, the provider uses the kind-aws release it pins (`internal/kindaws/pin/kind-compose.lock`), which kind-compose fetches and verifies: no kind-aws install, but kind-compose v0.8.0 or later |
| `node-selector` | either mode: host node labels the run's vcluster and every pod it syncs must land on, `key=value,...` |
| `tolerations` | either mode: host taints they tolerate, `key=value:Effect` or `key:Effect`, comma-separated |

Unknown keys, and per-service keys for services the project does not have, are errors.

## Prometheus and metrics-server

On kind the provider installs a pinned Prometheus (v3.17.0, server only, in namespace `monitoring`)
that scrapes the kubelets' cAdvisor metrics every 5s, and names it as the environment's `prometheus`
endpoint: chaos-lab reads container CPU and memory from it, and skips scenarios that need them
without one. On a `context:` target nothing is installed; name that cluster's Prometheus with
`prometheus-endpoint`. Like Chaos Mesh, both add-ons are applied idempotently and never removed.

Under kind-compose's `isolation: vcluster`, Chaos Mesh goes inside the project's vcluster, but
Prometheus and metrics-server go on the kind cluster under it, once for every project: inside a
vcluster they would reach only its stand-in kubelets, which refuse. A small relay in the vcluster
(`monitoring/prometheus:web`, forwarding to the host's Prometheus) is the endpoint chaos-lab reads.
This needs a kind-compose whose `describe` reports the host cluster.

## The scenario's own environment

A scenario's own environment files take precedence over `config` and `file`, and so does an
environment the scenario declares (its `RigSpec`), which the provider renders into a compose file for
the run with chaos-lab's `sdk/go/rig`. The options still choose the target. Rendering a declared environment needs
chaos-lab v0.1.0 or later and kind-compose v0.3.2 or later, which accepts `-f` from a directory with
no compose file of its own. A component with the `tls` knob is asked over https, and the components
marked `kafka_broker` (`kafka` is one by default) become the `kafka` endpoint, each at its Service on
port 9092, unless the run's services hand over a `kafka` endpoint of their own. The
`readiness_http_path` knob needs kind-compose v0.12.0 or later; an older one refuses the rendered
file rather than ignoring the probe.
