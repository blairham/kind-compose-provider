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

## Run modes: local and remote

chaos-lab says only how to run (`chaos-lab run -m local`); a mode in its config names this provider and
a few options, and the provider does the rest. Both modes put **every run in a vcluster of its own**,
so a scenario sees the same environment on a laptop as on a shared EKS cluster:

```yaml
# chaos-lab.yaml
modes:
  local:
    provider: kind-compose
    options: {cluster: chaos-lab-aws, project-directory: env, services: env/kind-aws.yml}
  remote:
    provider: kind-compose
    options: {context: dev-eks, project-directory: env, services: env/kind-aws.yml, registry: 123456789012.dkr.ecr.us-east-1.amazonaws.com}
```

- **local** (`cluster=<name>`): the host is a [kind-aws](https://github.com/blairham/kind-aws) cluster of
  that name, shared by every run. If it does not answer, the provider runs `kind-aws create` with a
  config of its own (`$XDG_STATE_HOME/kind-compose-provider/kind-aws/<name>.yml`: one node group); if it
  does, it is reused as it is. It is never deleted: `kind-aws delete -c <that file>` removes it.
- **remote** (`context=<kube context>`, optionally `kubeconfig=`): the host is that existing cluster. It
  is never created or changed beyond the run's own namespace.

For each run, on the host, the provider installs a vcluster (pinned 0.38.1, the open source build, the
version chaos-lab's integration suite runs) named after the run id, in a namespace of the same name. Its
API is reached through the host's API server only: the provider holds a port-forward to it for the run
and writes its context, `vcluster-<run id>`, to the run's kubeconfig and to yours (your current
context never changes). Then, inside the vcluster:

1. Chaos Mesh, the same pinned version as on kind;
2. container CPU and memory: on a local host the provider's Prometheus runs on the host, and the
   vcluster reaches it through a relay (`prometheus-endpoint=<namespace>/<service>:<port>` names the
   host's Prometheus on a remote host instead; without it, scenarios that need container usage are
   skipped);
3. the project, with kind-compose, as a `context:` target. With `services=<kind-aws.yml>` it is a
   `provider: kind-aws` target instead, whose kind-aws.yml (`runs/<run id>.kind-aws.yml`) is the services
   file adopting the run's vcluster. kind-compose fetches the kind-aws release this provider pins,
   verifies it, and has it install the RDS, ElastiCache, MSK and S3 stand-ins in the run's namespace, at
   the AWS names the file declares (with their names in the vcluster's own CoreDNS), before the project.

The descriptor names the vcluster's context, and, with `services`, chaos-lab's `redis` and `kafka`
endpoints: the first ElastiCache replication group (TLS checked against its primary endpoint name, with
the stand-ins' CA, and its AUTH token) and the first MSK cluster at its real broker names, on its most
guarded open listener (SASL/SCRAM with the first `scramSecrets` user, else IAM, else TLS, else
plaintext), with `kafka.broker_map` naming the Service behind each broker. That setting needs chaos-lab
after v0.4.0. A group with `clusterMode: enabled` is handed over at its configuration endpoint's name
with `redis.cluster` and a `redis.node_map` naming the pod behind each node, from the instance's state
(chaos-lab v0.11.0). An MSK cluster with `sasl: {iam: true}` is driven on 9098 with `AWS_MSK_IAM`,
signing with the static keys of the first `podIdentity` entry that grants `msk` (chaos-lab v0.11.0); a
host with kind-aws's own Pod Identity has no static keys, only per-pod sessions, so there that run
is refused.

**EKS Pod Identity.** The `services` file's `podIdentity:` entries are the run's Pod Identity associations
(kind-aws.yml's shape: `serviceAccount`, `roleArn`, and grants such as `s3: {read: [...]}` or `rds: {connect:
[...]}`). Each names a ServiceAccount in the run's namespace, where the project runs (the entry's `namespace:` is
what the same file means on EKS and is not read here); give a service that ServiceAccount with kind-compose's
`x-kind-compose: {serviceAccount: <name>}`. When the host has kind-aws's Pod Identity (a kind-aws cluster made by
kind-aws after v0.4.0):

1. the provider installs the run's vcluster with ServiceAccount sync to the host
   (`sync.toHost.serviceAccounts.enabled`), so each synced pod runs as a host ServiceAccount of its own,
   `<name>-x-<run id>-x-<run id>` in the run's host namespace (vcluster's naming, hashed past 63 characters);
2. the run's kind-aws.yml says where the vcluster runs (`vcluster:`), and kind-aws does the rest, as it does for
   kind-compose's own vclusters: it creates each ServiceAccount, associates its host copy on the host, points those
   pods at the run's own S3 and STS, and has the run's stand-ins accept their sessions, before the project is up;
3. `kind-compose down` removes the associations. At Teardown (also after a failed Provision, or when the vcluster
   could not be reached) the provider deletes any still made for the run's host namespace
   (`kind-aws pod-identity list -namespace <run id>`, then `delete`).

On a host without kind-aws's Pod Identity (EKS itself, or a plain cluster), kind-aws gives each entry static keys
instead, in the run's `kind-aws-iam` Secret, and the provider hands them to the project: when the services file has
`s3:` or an RDS instance with IAM authentication, it reads the project's model (`kind-compose config`) and layers
`runs/<run id>.static-keys.yaml` over it last. Each service running as an entry's ServiceAccount gets the entry's
`AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` from that Secret (kind-compose's `x-kind-compose.secretEnv`, so
kind-compose v0.9.0 or later), and `AWS_ENDPOINT_URL_STS`, `AWS_ENDPOINT_URL_S3` (with `s3:`) and `AWS_REGION`, each only
where the service does not set it. Its S3 grants and RDS IAM logins then work as with Pod Identity, as the IAM user
`<run id>.<serviceAccount>`. The vcluster syncs no ServiceAccounts there. Associating through the EKS API is not done
yet (#27).

Teardown runs `kind-compose down` inside the vcluster (so its built images and kind-compose's state on
this machine go), deletes the vcluster and its host namespace, and removes its context from your
kubeconfig. The stand-ins, Chaos Mesh and the relay go with the vcluster; the host keeps nothing of the
run. A project that builds images needs `registry=` in either mode, since the vcluster is a `context:`
target.

### When a run outlives its chaos-lab

- **chaos-lab is killed** (`kill -9`, the OOM killer, a closed terminal): the provider notices within a second and
  tears the run down by itself. It has 30 seconds; a namespace can take longer to go (about a minute on EKS), and then
  the host finishes deleting it alone.
- **The provider is killed too, or the run was kept** (`-keep`): nothing is torn down until you ask.

`kind-compose-provider teardown` lists the runs this machine still has on record, and takes one down as chaos-lab
would have, host namespace, volumes, cluster roles and kubeconfig context included:

```sh
kind-compose-provider teardown                    # list; changes nothing
kind-compose-provider teardown chaos-0123456789   # tear it down
```

### On EKS

Use `context=` with the cluster's own Prometheus and, when only some nodes will do, a placement:

```sh
chaos-lab run -s CPUStressStaysReady --set component=api -provider kind-compose \
  -provider-opt project-directory=. \
  -provider-opt context=<kube context> \
  -provider-opt prometheus-endpoint=<namespace>/<service>:<port> \
  -provider-opt node-selector=<label>=<value>,kubernetes.io/arch=arm64 \
  -provider-opt tolerations=<taint key>=<value>:NoSchedule
```

These passed on a shared EKS cluster, on a tainted pool of arm64 EC2 nodes, and left nothing of their runs on it:

| Scenario | What was seen |
|---|---|
| `CPUStressStaysReady` | 0.00 to 1.00 cores, the container's limit, read from the cluster's own Prometheus |
| `HardKillRecovery` | both replicas restarted in place |
| `NetworkDelayIsVisible` | readiness slowed by the injected 250ms, and recovered |
| `DiskFaultRecovery` | writes to redis on a PersistentVolume failed, and recovered |

And on an untainted pool of small amd64 EC2 nodes (2 CPUs, 4 GiB), with the cluster's default gp3 volumes:

| Scenario | What was seen |
|---|---|
| `HardKillRecovery` | restarted in place, 3 seconds after the kill |
| `RedisRoundTrip` | through the ElastiCache stand-in at its AWS name, TLS and AUTH token (`services`) |
| `KafkaRoundTrip` | through the MSK stand-in at its AWS broker names, TLS and SASL/SCRAM (`services`; needs a kind-aws after v0.6.0, whose brokers cannot write an EBS volume before that) |
| `CPUStressStaysReady` | 0.00 to 0.75 cores, the container's limit |

- **EC2 nodes only.** Chaos Mesh's daemon is privileged, which Fargate does not allow. Where Fargate profiles
  could take the run's pods, name EC2 nodes with `node-selector`.
- **Chaos Mesh's daemon runs only on the nodes that hold the run's pods**, however many `node-selector` matches,
  for as long as the run. A node a pod moves to mid-run gets one too, and keeps it until the run ends.
- **Images must already be where the cluster can pull them**, or the project needs `registry=`.

Not run on EKS yet: `NetworkPartitionRecovery`, `DeclaredEnvironmentRecovery` and a project that builds images. CI runs the scenarios on kind only.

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

Unknown keys, and per-service keys for services the project does not have, are errors.
A scenario's own environment files take precedence over `config` and `file`, and so does an
environment the scenario declares (its `RigSpec`), which the provider renders into a compose file for
the run with chaos-lab's `sdk/go/rig`. The options still choose the target. Rendering a declared environment needs
chaos-lab v0.1.0 or later and kind-compose v0.3.2 or later, which accepts `-f` from a directory with
no compose file of its own. A component with the `tls` knob is asked over https, and the components
marked `kafka_broker` (`kafka` is one by default) become the `kafka` endpoint, each at its Service on
port 9092, unless the run's services hand over a `kafka` endpoint of their own. The
`readiness_http_path` knob needs kind-compose v0.12.0 or later; an older one refuses the rendered
file rather than ignoring the probe.

## Install

chaos-lab installs it. Require it in your project's `chaos-lab.yaml`:

```yaml
requires:
  providers:
    chaos-lab/provider/kind-compose: "~> 0.7"
```

and chaos-lab fetches the signed build from `ghcr.io/blairham/chaos-lab/provider/kind-compose`,
verifies it and pins it in `chaos-lab.lock` on first use (`chaos-lab init` does it up front). To run a
local build instead, `chaos-lab dev link chaos-lab/provider/kind-compose <checkout>`; `make install`
puts one in `$(go env GOPATH)/bin`, which chaos-lab finds on `PATH` when the project does not require
the provider.

It runs `kind-compose`, which must be installed too (`brew install blairham/tap/kind-compose`).
Releases are signed; see [SECURITY.md](SECURITY.md).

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
