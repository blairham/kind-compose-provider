# Changelog

## [0.11.0](https://github.com/blairham/kind-compose-provider/compare/v0.10.0...v0.11.0) (2026-12-21)


### Added

* carry the rig's tls and kafka_broker knobs into the descriptor ([#61](https://github.com/blairham/kind-compose-provider/issues/61)) ([afa5068](https://github.com/blairham/kind-compose-provider/commit/afa5068e74a9a3a1398317cd59d3ff761314d73d))
* **services:** describe ElastiCache cluster mode and MSK IAM ([#62](https://github.com/blairham/kind-compose-provider/issues/62)) ([085654d](https://github.com/blairham/kind-compose-provider/commit/085654d6288823af4dab8f968abe1a5f1b36d060))

## [0.10.0](https://github.com/blairham/kind-compose-provider/compare/v0.9.0...v0.10.0) (2026-12-20)


### Added

* a run on a host without Pod Identity hands its pods kind-aws's static keys ([#57](https://github.com/blairham/kind-compose-provider/issues/57)) ([8b35aa4](https://github.com/blairham/kind-compose-provider/commit/8b35aa4c67273c6b58b8ef246d0ba398f0672b2f))
* a run's services and Pod Identity go through kind-compose's kind-aws target ([#56](https://github.com/blairham/kind-compose-provider/issues/56)) ([74cf145](https://github.com/blairham/kind-compose-provider/commit/74cf145fc18b65318952f5af0ba1ee0882284507))
* run kind-aws 0.10.0 ([#53](https://github.com/blairham/kind-compose-provider/issues/53)) ([6bb2443](https://github.com/blairham/kind-compose-provider/commit/6bb24431488cbf1284acd0a9482aa14083189b0d))


### Fixed

* a mode's prometheus-endpoint takes a named port ([#58](https://github.com/blairham/kind-compose-provider/issues/58)) ([fc041e9](https://github.com/blairham/kind-compose-provider/commit/fc041e98af82ab8a1a11abfd607c7c73f7b6d910))

## [0.9.0](https://github.com/blairham/kind-compose-provider/compare/v0.8.0...v0.9.0) (2026-12-19)


### Added

* run the kind-aws this release pins, through kind-compose ([#51](https://github.com/blairham/kind-compose-provider/issues/51)) ([1c59055](https://github.com/blairham/kind-compose-provider/commit/1c59055e2837e82607ffd9b819784d05d8987a1a))

## [0.8.0](https://github.com/blairham/kind-compose-provider/compare/v0.7.0...v0.8.0) (2026-12-18)


### ⚠ BREAKING CHANGES

* the formula is no longer updated, and is removed from blairham/homebrew-tap. Require the provider in chaos-lab.yaml instead.

### Added

* stop publishing a Homebrew formula ([#49](https://github.com/blairham/kind-compose-provider/issues/49)) ([06c6028](https://github.com/blairham/kind-compose-provider/commit/06c602872b96dceb62ba61add0962b0ea4a26060))

## [0.7.0](https://github.com/blairham/kind-compose-provider/compare/v0.6.0...v0.7.0) (2026-12-18)


### Added

* publish each release to the chaos-lab plugin registry ([#47](https://github.com/blairham/kind-compose-provider/issues/47)) ([f0944ad](https://github.com/blairham/kind-compose-provider/commit/f0944ad2b11b31cc01d664a92d932c62cfb40f37))

## [0.6.0](https://github.com/blairham/kind-compose-provider/compare/v0.5.0...v0.6.0) (2026-12-17)


### Added

* export chaosmesh, prometheus and services for k3s-provider ([#46](https://github.com/blairham/kind-compose-provider/issues/46)) ([fe6ddec](https://github.com/blairham/kind-compose-provider/commit/fe6ddeca9d35d6ead0fd584d6e5dc94da1ad7ab2))


### Fixed

* a killed chaos-lab no longer leaves its run on the host ([#42](https://github.com/blairham/kind-compose-provider/issues/42)) ([bdefdbb](https://github.com/blairham/kind-compose-provider/commit/bdefdbb6d2c05a110e476423bb44fb99feaf7219))
* run Chaos Mesh's daemon only on nodes holding the run's pods ([#45](https://github.com/blairham/kind-compose-provider/issues/45)) ([b5a0723](https://github.com/blairham/kind-compose-provider/commit/b5a0723ec606f9d8605ee1f8a3a71db630b57d83))

## [0.5.0](https://github.com/blairham/kind-compose-provider/compare/v0.4.0...v0.5.0) (2026-12-17)


### Added

* node-selector and tolerations place a mode's run on its host ([#34](https://github.com/blairham/kind-compose-provider/issues/34)) ([53fb84c](https://github.com/blairham/kind-compose-provider/commit/53fb84c333975269f9da950deb4ce39f60594420))
* per-run Pod Identity associations on a kind-aws host ([#29](https://github.com/blairham/kind-compose-provider/issues/29)) ([57a36f0](https://github.com/blairham/kind-compose-provider/commit/57a36f02bab16cdf1bbe1da4faabcf13113dc8f1))


### Fixed

* count only pods as refused when Chaos Mesh installs ([#33](https://github.com/blairham/kind-compose-provider/issues/33)) ([63b33c1](https://github.com/blairham/kind-compose-provider/commit/63b33c1b57c2cdb22de71d5146a73c6ac55cd3b6))
* say why Chaos Mesh failed when the cluster refuses its privileged daemon ([#32](https://github.com/blairham/kind-compose-provider/issues/32)) ([f727bab](https://github.com/blairham/kind-compose-provider/commit/f727bab880bdb1ed4cf88c64240baabee7246e35))

## [0.4.0](https://github.com/blairham/kind-compose-provider/compare/v0.3.0...v0.4.0) (2026-12-17)


### Added

* local and remote run modes, each run in its own vcluster ([#24](https://github.com/blairham/kind-compose-provider/issues/24)) ([34b848d](https://github.com/blairham/kind-compose-provider/commit/34b848d1cf6b53b8bf35f04efcec46b726c6b067)), closes [#22](https://github.com/blairham/kind-compose-provider/issues/22)
* under a vcluster, Prometheus runs on the host with a relay inside ([#25](https://github.com/blairham/kind-compose-provider/issues/25)) ([0a84970](https://github.com/blairham/kind-compose-provider/commit/0a84970376e22d7aa075f94ef54ff6a1fa633693))

## [0.3.0](https://github.com/blairham/kind-compose-provider/compare/v0.2.0...v0.3.0) (2026-12-17)


### Added

* install Prometheus on kind, and require chaos-lab v0.3.0 ([#20](https://github.com/blairham/kind-compose-provider/issues/20)) ([93338fa](https://github.com/blairham/kind-compose-provider/commit/93338facbb17f8ea9a3550729d591fed4bfdec97))

## [0.2.0](https://github.com/blairham/kind-compose-provider/compare/v0.1.0...v0.2.0) (2026-12-16)


### Added

* **release:** host the homebrew bottles on GitHub Packages ([#15](https://github.com/blairham/kind-compose-provider/issues/15)) ([f29d85c](https://github.com/blairham/kind-compose-provider/commit/f29d85ceb3f99c8153d5d8a103ee3a2346816a43))

## [0.1.0](https://github.com/blairham/kind-compose-provider/compare/v0.0.0...v0.1.0) (2026-12-16)


### Added

* render a scenario's declared environment instead of requiring compose files ([#12](https://github.com/blairham/kind-compose-provider/issues/12)) ([c9d75f2](https://github.com/blairham/kind-compose-provider/commit/c9d75f20fc96dce7cf548837e3196c7afcda19c8))

## 0.0.0 (2026-12-15)


### Added

* kind-compose-provider, chaos-lab environments from kind-compose ([6e72ec4](https://github.com/blairham/kind-compose-provider/commit/6e72ec45ab4af974dbc7090f9059c66464e9f9ea))

## Changelog

All notable changes to kind-compose-provider are recorded here. A release's notes are its section here.
release-please writes every section, the first (0.0.0) included, from the Conventional Commit
titles of the pull requests it carries (see CONTRIBUTING.md); edit a title, not this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html). Pre-stable releases (`v0.x.y`)
make no API-stability promise.
