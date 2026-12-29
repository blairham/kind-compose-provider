# kind-compose-provider (archived)

**This repository is archived and no longer maintained.** Its last release is
[v0.11.0](https://github.com/blairham/kind-compose-provider/releases/tag/v0.11.0).

It was a [chaos-lab](https://github.com/blairham/chaos-lab) provider plugin. It stood environments up
with [kind-compose](https://github.com/blairham/kind-compose): an unchanged docker-compose project on
a kind cluster, or a vcluster per run on an existing cluster, with Chaos Mesh and Prometheus in place.

## What replaced it

From chaos-lab v0.14.0, chaos-lab has no provider plugins. Environments are **backends** in
`backends.yaml`, the file every tool on [stack-spec](https://github.com/blairham/stack-spec) reads.
chaos-lab brings them up through the [cluster-providers](https://github.com/blairham/cluster-providers)
runtime and deploys the scenario's stack with a stack-spec engine. What this provider did now maps
onto that runtime:

| This provider | chaos-lab v0.14.0 and later |
| --- | --- |
| `-provider kind-compose`, `-mode local` | a backend with `cluster: {provider: kind}` |
| `-mode remote` (an existing cluster, by context) | `cluster: {provider: existing, options: {kubeconfig: ...}}` |
| a vcluster per run | `vcluster: true` on the backend |
| the pinned Chaos Mesh and Prometheus on kind | `addons: [{name: chaosmesh}, {name: prometheus}]` |
| a compose file (`file`) | a stack-spec `stack.yaml`, passed with `-stack` |
| a scenario's declared environment, rendered by `sdk/go/rig` | the same declaration, rendered by chaos-lab's `sdk/go/stackrender` |
| kind-aws stand-ins (`services`) | not yet: [chaos-lab#119](https://github.com/blairham/chaos-lab/issues/119) |

Start with chaos-lab's
[Migrating from providers](https://github.com/blairham/chaos-lab/blob/main/docs/migrating-from-providers.md).
A chaos-lab v0.14.0 config that still names this provider fails with an error that writes out a
`backends.yaml` to start from.

## If you still run it

Releases up to v0.11.0 stay published and signed, and work with chaos-lab v0.13 and earlier. Nothing
new will be fixed or released. Remove `chaos-lab/provider/kind-compose` from `requires.providers`
when you move to chaos-lab v0.14.0.

## License

[Apache License 2.0](LICENSE).
