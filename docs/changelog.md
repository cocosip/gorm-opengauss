# Changelog

Notable changes to `github.com/cocosip/gorm-opengauss`. Releases are git tags on the module root, so a
consumer pins one with `go get github.com/cocosip/gorm-opengauss@<version>`.

## v0.5.0 — 2026-12-31

Dependency maintenance release on the driver v0.5.0 baseline; no dialect code changed.

### Changed

- **Driver v0.5.0.** `go.mod` moves `github.com/cocosip/go-opengauss` from v0.4.0 to v0.5.0, and `go mod
  tidy` drops the stale v0.4.0 checksums. Driver v0.5.0 exports `Config.Passfile` and
  `Config.SSLPassword` so `NewConnectorFromConfig` can express passfile and RFC 1423 encrypted `sslkey`
  settings, and corrects MD5-SHA256 (authentication request 11) against openGauss 7.0.0.
- The module keeps `go 1.27.0`, GORM v1.31.2 and the indirect dependencies (`jinzhu/inflection v1.0.0`,
  `jinzhu/now v1.1.5`, `golang.org/x/text v0.45.0`).

### Documentation

- README, design and compatibility docs describe the v0.5.0 baseline, the driver's new structured
  `Config` fields and the MD5-SHA256 fix.
- Removed `docs/development.md` (development status/progress). Live verification remains in
  [compatibility.md](compatibility.md); release history is recorded here.
- Offline verification: 110 tests pass with 94.4% root-package statement coverage. The live matrix in
  [compatibility.md](compatibility.md) was recorded on 2026-12-17 with driver v0.3.0 and was not re-run
  for v0.4.0 or v0.5.0.

## v0.4.0 — 2026-12-23

### Changed

- **Minimum Go toolchain raised to 1.27.0** and dependency baseline moved to `go-opengauss` v0.4.0
  (minimum Go toolchain raised; no API or dialect change).
- Pruned stale `go.sum` checksums for unused tool modules.

## v0.3.1 — 2026-12-17

### Fixed

- **Driver v0.3.1 B-mode identifiers containing backticks.** `QuoteTo` now emits a `U&"..."` identifier
  (doubling backslashes and double quotes) instead of an invalid doubled backtick, matching the driver's
  `CopyIn`/`Listener` quoting.

## v0.3.0 — 2026-12-17

### Added

- **SQL compatibility-mode declaration** on `opengauss.Config` and the DSN
  (`compatibilityMode`, alias `compatibility_mode`), with `auto`/`A`/`B`/`C`/`PG`/`D` validation, DSN
  inheritance, conflicting-declaration rejection and propagation of a concrete mode to the driver
  connector.
- Live coverage for declared-mode connections and `CopyIn`, column comment sync, foreign-key/check error
  translation, column rename/drop and the five-mode matrix on openGauss 7.0.0.

### Changed

- Dependency baseline moved to driver v0.3.0.

## v0.2.0 — 2026-12-15

### Added

- `WithConn` pinned-connection bridge for driver extensions (`CopyIn`, `DetectCapabilities`,
  `DetectVectorTypes`, listeners), plus compatibility helpers and live acceptance runner
  (`cmd/gorm-ogtest`).

### Fixed

- Preserved caller-built `ON CONFLICT` builders and failed closed on expressions referencing `excluded`;
  unwrapped `PrepareStmt` pools in `WithConn` and kept an empty `Bytea` non-nil.
- Compared canonical column types (including explicit schemas) in the migrator, fixed `DryRun` catalog
  reads, default markers and ignored column comments.
- Dependency baseline moved to driver v0.2.0.
