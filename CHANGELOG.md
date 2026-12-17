# Changelog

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
