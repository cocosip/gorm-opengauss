# gorm-opengauss development status and verification

This document is the source of truth for what the current release is verified against. Design rationale
lives in [design.md](design.md); the per-mode feature matrix lives in [compatibility.md](compatibility.md).

## 1. Release status

**v0.4.0 is release-ready for the documented scope.** Offline checks are green on the current dependency set;
the recorded live suite below ran on driver v0.3.0 and was not repeated for v0.4.0.

| Item | Value |
| --- | --- |
| Release | **v0.4.0** |
| Server | openGauss **7.0.0 build 2397a86f** |
| Driver | `github.com/cocosip/go-opengauss` **v0.4.0** (remote module, no `replace`) |
| GORM | `gorm.io/gorm` **v1.31.2** |
| Go | module `go 1.27.0`; build, tests and lint run with a `go1.27.x` toolchain |
| Other dependencies | `jinzhu/inflection v1.0.0`, `jinzhu/now v1.1.5`, `golang.org/x/text v0.45.0` (latest compatible versions) |
| Offline suite | **110 tests pass** (verified 2026-12-23 with `go1.27.5`), 94.4% root-package statement coverage, `golangci-lint` 0 issues |
| Live suite | **33 integration tests** on driver v0.3.0; see the recorded run below |

v0.4.0 is a toolchain and dependency maintenance release. The module now declares `go 1.27.0`, the driver is
`go-opengauss` v0.4.0 (minimum Go toolchain raised to 1.27.0; no driver API change), and GORM v1.31.2 and the
other indirect modules are unchanged. No dialect code changed in this release. The recorded live run below
was made with driver v0.3.0.

### Scope

- **Supported**: openGauss 7.x (live-verified on 7.0.0), all five database compatibility modes
  **A, B, C, PG and D**, GORM v1.31.2, Go 1.27.0.
- **Not verified / out of scope for this release**: openGauss 6.x and 5.x (no server available; deferred),
  GORM versions other than v1.31.2, and the driver-level non-goals listed in design.md §1.3 (dolphin/MySQL
  wire listener, streaming logical replication, oGRAC, fully encrypted database, HA/OM/CM tooling).
- The acceptance runner still accepts an optional `OPENGAUSS_LEGACY_DSN` environment variable, but no
  legacy-server result is claimed in this release.

## 2. Live verification record (2026-12-17, driver v0.3.0)

Environment: `172.16.2.101:5432`, openGauss 7.0.0 build 2397a86f, driver v0.3.0, GORM v1.31.2, Go 1.26.0,
`sslmode=require`, account `ogadmin` (`SYSADMIN`).

| Database | Compatibility mode | Pass | Skip | Fail |
| --- | --- | --- | --- | --- |
| `appdb` | PG | 31 | 2 | 0 |
| `appdb_a` | A | 31 | 2 | 0 |
| `appdb_b` | B | 32 | 1 | 0 |
| `appdb_c` | C | 31 | 2 | 0 |
| `appdb_d` | D | 31 | 2 | 0 |

With the server's `enable_thread_pool=on`, the skips are:

- the B-only upsert/RETURNING boundary case on non-B modes;
- `TestOpenGaussListener`, because the server rejects `LISTEN` in thread-pool mode with SQLSTATE `0A000`.

`TestOpenGaussListener` passed separately in all five databases after temporarily setting
`enable_thread_pool=off`, and the setting was restored to `on` and the instance restarted afterwards.
`TestOpenGaussLogicalReplicationHelpers` passed as `ogadmin` in all five databases. All 33 tests therefore
pass on openGauss 7.0.0 across A/B/C/PG/D when the thread-pool-only listener case is run separately.

### Covered live

- CRUD, associations, transactions, savepoints, pagination and row locking.
- Generated keys (`RETURNING`) for single/batch create and associations; upsert (`DO UPDATE`, `DO NOTHING`,
  generated-key readback and the B/C/D `ON DUPLICATE KEY UPDATE` fallback), including the documented B and
  C/D boundaries.
- `AutoMigrate` create, incremental add/widen, idempotent second/third runs, initial and **changed column
  comments** (including a quote and a backslash in the new comment), column rename and drop, index
  introspection/rename/drop, explicit-schema catalogs and aliases.
- All five compatibility modes: quoting (backticks in B), A-mode empty-string-as-NULL, B-mode bare
  `numeric` rounding, vector operators and distance functions.
- Driver v0.3.0 compatibility-mode declaration: `compatibilityMode` and `compatibility_mode` DSN keys,
  `Config.CompatibilityMode` passed to the driver connector, declared-mode mixed-case `CopyIn`, and
  conflicting-declaration rejection.
- Data round trips: `[]byte`/`Bytea`, arrays, `hstore`, `NullTime`, `uint64` boundary, text-valued
  numeric/jsonb/vector, prepared binary results, quoted identifiers.
- Error translation live for `23505`, `23503` and `23514`.
- Extension bridge and driver helpers: `WithConn` + `DetectCapabilities`/`DetectVectorTypes`, `CopyIn` via
  `db.Transaction`, `COPY … TO STDOUT`, `ExecuteMultiSearch`, `NewListener` (thread pool off), and logical
  replication helpers through `db.DB()`.

## 3. Known boundaries

These are server or driver boundaries documented in README/design.md, not missing features:

- B mode rejects `RETURNING` on any upsert, so one upsert cannot read back a generated key there.
- C/D reject updating a primary or unique key column; the dialect filters or fails closed accordingly.
- B mode's `<=>` is boolean null-safe equality; use `<->`, `<#>`, or the distance functions instead.
- A mode treats an empty string as NULL; B mode rounds a bare `numeric`.
- `LISTEN` requires `enable_thread_pool=off` on the server.
- `LastInsertId` is unsupported; generated keys come from `RETURNING`.
- The driver owns transport/TLS/authentication; the dialect inherits its behavior.
- Mock/offline tests cover the DSN conflict cases and server errors that cannot be triggered without a
  suitable server state; everything else in the current 7.0.0 scope is live-verified.

## 4. Verification commands

Offline (no database; what CI runs):

```sh
go build ./...
go vet ./...
go test ./... -count=1
go test -tags=integration ./... -run '^$'   # compile the integration suite only
gofmt -l .
go mod tidy -diff
golangci-lint run --build-tags=integration ./...
```

Live acceptance (explicit, local):

```sh
OPENGAUSS_DSN="host=127.0.0.1 port=5432 user=sysadmin password=secret dbname=app sslmode=require" \
  go test -tags=integration ./tests/integration -run OpenGauss -count=1

# Acceptance runner: repeat -target for each database; JSON report is the output
go run ./cmd/gorm-ogtest -out gorm-ogtest-report.json \
  -target appdb="host=127.0.0.1 port=5432 user=sysadmin password=secret dbname=appdb sslmode=require" \
  -target appdb_b="host=127.0.0.1 port=5432 user=sysadmin password=secret dbname=appdb_b sslmode=require"
```

A skipped run (missing DSN) never counts as acceptance. A `-run` filter that matches nothing exits 0 with
"no tests to run", so check the reported test count, not just the exit code. The listener test needs
`enable_thread_pool=off`; restart the server, run it, then restore `on`.
