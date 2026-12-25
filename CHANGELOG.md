# Changelog

All notable changes to this project are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.3.1](https://github.com/davidborzek/munpae/compare/v0.3.0...v0.3.1) (2026-12-25)


### Bug Fixes

* **deps:** bump Go toolchain and x/net for govulncheck ([#11](https://github.com/davidborzek/munpae/issues/11)) ([e2a1832](https://github.com/davidborzek/munpae/commit/e2a1832d0333d279eddeeb8befb72ee74478ae34))
* **deps:** bump go toolchain to 1.27.5 and x/net to v0.64.0 ([#39](https://github.com/davidborzek/munpae/issues/39)) ([fbd27ed](https://github.com/davidborzek/munpae/commit/fbd27edaba7fa627df2f753b08f45dda9e66c378))
* **deps:** update module github.com/caarlos0/env/v11 to v11.4.2 ([#23](https://github.com/davidborzek/munpae/issues/23)) ([887cf2d](https://github.com/davidborzek/munpae/commit/887cf2d2c4f6054f91502a7bb65c6e2f9c18ff05))
* **deps:** update module github.com/cloudflare/cloudflare-go to v0.119.0 ([#24](https://github.com/davidborzek/munpae/issues/24)) ([4c4995f](https://github.com/davidborzek/munpae/commit/4c4995ff173618d526fe3c66824f2070ec3499ba))
* **deps:** update module github.com/miekg/dns to v1.1.73 ([#20](https://github.com/davidborzek/munpae/issues/20)) ([e1cc138](https://github.com/davidborzek/munpae/commit/e1cc138594f570ad9d2dcb3c95a2843f06e7d685))
* **deps:** update module github.com/miekg/dns to v1.1.74 ([#41](https://github.com/davidborzek/munpae/issues/41)) ([8c486c6](https://github.com/davidborzek/munpae/commit/8c486c65f6c906e4cf4c6bc6544d3d7d8979d8d3))
* **deps:** update module github.com/prometheus/client_golang to v1.25.0 ([#25](https://github.com/davidborzek/munpae/issues/25)) ([36a5f80](https://github.com/davidborzek/munpae/commit/36a5f80017e429677d60fb4d20f12dbff9af1c93))
* **deps:** update module github.com/testcontainers/testcontainers-go to v0.45.0 ([#26](https://github.com/davidborzek/munpae/issues/26)) ([425eafa](https://github.com/davidborzek/munpae/commit/425eafa78271d0128dd047a8ef79e3d4bafa49a6))
* **webhook:** send TXT content quoted ([#10](https://github.com/davidborzek/munpae/issues/10)) ([d8cd33a](https://github.com/davidborzek/munpae/commit/d8cd33ad2de39d84636455f2c89f470f8c2b829f))

## [0.3.0](https://github.com/davidborzek/munpae/compare/v0.2.1...v0.3.0) (2026-08-14)


### Features

* **traefik:** resolve multi-entrypoint hosts deterministically ([#8](https://github.com/davidborzek/munpae/issues/8)) ([3825f0d](https://github.com/davidborzek/munpae/commit/3825f0d7c289a352730f6dbb3b0c0ffbaaca4313))

## [0.2.1](https://github.com/davidborzek/munpae/compare/v0.2.0...v0.2.1) (2026-08-12)


### Bug Fixes

* **reconcile:** don't flap DNS on container restarts ([#6](https://github.com/davidborzek/munpae/issues/6)) ([6cc6875](https://github.com/davidborzek/munpae/commit/6cc6875fdd76a5ad929f64182574e307ce6744d4))

## [0.2.0](https://github.com/davidborzek/munpae/compare/v0.1.0...v0.2.0) (2026-08-09)


### Features

* adopt dotted label separator per label-spec ([#2](https://github.com/davidborzek/munpae/issues/2)) ([4f1109d](https://github.com/davidborzek/munpae/commit/4f1109dee424904af03534563e5fba785e921eb0))


### Bug Fixes

* **cloudflare:** send TXT content pre-quoted ([#5](https://github.com/davidborzek/munpae/issues/5)) ([177b5ca](https://github.com/davidborzek/munpae/commit/177b5cadd56017f86809aab1bd8eb49a49629c59))
* stop reconcile loop on TXT ownership records ([#4](https://github.com/davidborzek/munpae/issues/4)) ([590def1](https://github.com/davidborzek/munpae/commit/590def18f9c63517becd8daa67b7dd05da5885ed))

## 0.1.0 (2026-07-22)


### Features

* publish DNS for Docker workloads from labels and Traefik ([ba886cf](https://github.com/davidborzek/munpae/commit/ba886cf925859a1f9139939e8b8851514332a1b5))


### Miscellaneous Chores

* cut the first release as 0.1.0 ([94d53c2](https://github.com/davidborzek/munpae/commit/94d53c285b94b0c09bf24b9e797fa31a32c6db39))

## [Unreleased]

### Added

- Event-driven reconcile loop over the Docker API with debouncing and a periodic
  resync.
- Sources: `docker-label` and `traefik` (Host/HostSNI rule parsing, entrypoint
  target anchors).
- Providers: `rfc2136` (bind, dynamic UPDATE + AXFR with TSIG), `cloudflare`
  (paginated, per-record proxied override), and `webhook` (external-dns webhook
  protocol client).
- `txt` ownership registry (and a `noop` registry) so munpae only touches
  records it created.
- `upsert-only` and `sync` reconcile policies.
- Prometheus `/metrics` and `/healthz` endpoints.
- CLI with `--dry-run`, `--version`, and `--help`.
- Multi-arch container image (`linux/amd64`, `linux/arm64`).

### Changed

- Container label keys now use a dot between `dns` and the field
  (`munpae.dns.hostname`), conforming to the shared label convention
  (`LABEL-SPEC.md`).
- Records for vanished containers are no longer deleted the instant a container
  drops out of the running set. `MUNPAE_GRACE_PERIOD` (default `5m`) keeps the
  record during a restart or compose-recreate, so `sync` no longer flaps DNS on
  container updates; it also survives a munpae restart by seeding from owned
  records on startup.
- `MUNPAE_INCLUDE_STOPPED` (`false`) makes the sources treat stopped-but-existing
  containers as still desired, so a `docker stop` (die) keeps its record until
  the container is removed.

### Deprecated

- The slash label form (`munpae.dns/<field>`, including
  `munpae.dns/traefik.entrypoint.<ep>.target`) in favour of the dot form. It is
  still honoured — the dot form wins when both are set — but logs a warning and
  increments `munpae_deprecated_label_total{label}`. It will be removed in a
  future minor release.

### Fixed

- Cloudflare: TXT record content is now sent pre-quoted and unquoted on read.
  Cloudflare requires TXT content to be quoted — it adds the quotes itself (with
  a warning) when sent raw, and stores/returns it wrapped in double quotes,
  splitting long values into 255-byte quoted chunks. munpae now quotes on write
  (no more Cloudflare warning) and unquotes on read, so diffs no longer see
  `"x"` != `x`.
- Ownership TXT records are reconciled against live provider state instead of
  being mirrored blindly onto every create/delete. A managed record whose
  ownership TXT still exists (e.g. the record was deleted out from under munpae)
  is now recreated without re-creating the surviving TXT, fixing a reconcile
  loop that repeatedly failed with `An identical record already exists (81058)`.
