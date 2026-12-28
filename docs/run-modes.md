# Run modes: local and remote

Without a mode, each run is a kind-compose project on the target its `kind-compose.yml` names (see
[Getting started](getting-started.md)). A mode puts each run in a vcluster of its own instead, on a
kind-aws cluster or an existing one. Every option named here is in [the options
reference](reference/options.md).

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
yet ([#27](https://github.com/blairham/kind-compose-provider/issues/27)).

Teardown runs `kind-compose down` inside the vcluster (so its built images and kind-compose's state on
this machine go), deletes the vcluster and its host namespace, and removes its context from your
kubeconfig. The stand-ins, Chaos Mesh and the relay go with the vcluster; the host keeps nothing of the
run. A project that builds images needs `registry=` in either mode, since the vcluster is a `context:`
target.

## When a run outlives its chaos-lab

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

## On EKS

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
