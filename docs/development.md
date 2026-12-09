# gorm-opengauss development plan and progress

This document defines the development tasks derived from [design.md](design.md). The **Status** column
tracks progress directly; this file is the single source of truth for "what is done".

**Current progress: 21 / 28 completed, 1 in progress, 6 not started, 0 blocked. Next: the live re-run on
driver v0.1.3 (G24) and the M2 matrix (G30, G31, G33), which needs 6.x/5.x servers and the A/C/PG/D
databases, then the remaining M3 tasks (G51, G52).**

The package is implemented and verified: `dialect.go`, `datatype.go`, `bytea.go`, `upsert.go`,
`error_translator.go`, `migrator.go`, `version.go`, `opengauss.go` and `options.go`, plus an offline suite
and the live integration suite in `tests/integration`. Offline verification (`go build`, `go vet`,
`go test`, `gofmt`, `go mod tidy -diff`, `golangci-lint --build-tags=integration`) is clean: 68 top-level
offline tests and 92.2% statement coverage.

**Recorded live run (M1 acceptance):** openGauss **7.0.0 build 2397a86f**, database `risdb`,
`datcompatibility = B`, driver `github.com/cocosip/go-opengauss` **v0.1.2**, `gorm.io/gorm` **v1.31.2**,
15 integration tests, 15 pass, 0 fail, 0 skip. Run with
`go test -tags=integration ./tests/integration -count=1`. The B-mode boundaries this run proved are
recorded in design.md §5.5, §5.6 and §7 (R15, R16, R18). The run was repeated on **driver v0.1.2** after removing
the dialect's `uint64` workaround: the driver's new `driver.NamedValueChecker` accepts the value itself, so
`BindVarTo` now binds every argument untouched, and the `uint64` boundary test still passes. Two further tests pin the corrected B-mode facts: no upsert form
can return a value (the standard `ON CONFLICT … RETURNING` spelling fails with the same `0A000`), and `<=>`
is a boolean there while `<->`, `<#>`, `l2_distance`, `cosine_distance`, `inner_product` and
`vector_negative_inner_product` are the verified alternatives.

The current dependency is the published `github.com/cocosip/go-opengauss` **v0.1.3** (no `replace`); the
recorded run above was taken on **v0.1.2**. v0.1.3 changes the `[]byte` parameter to a bytea value, adds
`NewConnectorFromConfig` and the array values, and keeps the offline suite, `go build`, `go vet` and lint
green; its live re-run is **G24**. `gorm.io/gorm` stays **v1.31.2**. Only the M1 target (openGauss 7.x) is
in scope for the first usable release; 6.x/5.x and the remaining compatibility modes are M2 acceptance
items.

**Maintenance rules**:

- Set a task to `◐` when starting, `✅` only after its acceptance criteria are met, or `⚠️` when blocked,
  with a one-line reason in the row. Partially done work stays `◐` with the remaining work described.
- Whenever a status changes, update the progress summary, the next task, the phase overview, and the
  verification matrix (§6).
- Edit task scope, dependencies, and acceptance criteria in place, and keep `design.md` in sync. Do not
  append work logs or change histories at the end.
- Documentation edits, temporary experiments, and driver-side tests never complete a task here.
- A `✅` in §6 requires a recorded live run (server build, compatibility mode, counts). A unit test, a
  DryRun snapshot, or a skipped run cannot confirm server acceptance.
- Never mark a cell `✅` "because the PostgreSQL driver does it": openGauss has its own catalog and
  compatibility modes.

**Status legend**: ☐ Not started | ◐ In progress | ✅ Completed | ⚠️ Blocked/on hold | — Not applicable

---

## 1. Phase overview

| Phase | Goal | Design sections | Status |
| --- | --- | --- | --- |
| M0 | Repository skeleton: module, docs, CI/CD, lint, gitignore, license | §2, §12, §15 | ✅ |
| M1 | **Fully usable dialect on openGauss 7.x** (first usable release) | §3–§9, §11 | ✅ |
| M2 | Version and compatibility-mode matrix: 6.x/5.x, A/B/C/PG/D databases | §6.2, §7, §9 | ☐ |
| M3 | Extension bridge (`WithConn` done), acceptance runner, compatibility matrix | §10, §13 | ◐ |

---

## 2. M0: repository skeleton

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G01 | Initialize module | `go.mod` with module `github.com/cocosip/gorm-opengauss` and `go 1.26.0`, `doc.go` with the package comment stating the supported scope, and the dependency pins (`gorm.io/gorm@v1.31.2`, `github.com/cocosip/go-opengauss@v0.1.3`, both remote, no `replace`) with a committed `go.sum` | — | `go build ./...`, `go vet ./...` and `go mod tidy -diff` pass | ✅ |
| G02 | README skeleton | Purpose, development status warning, requirements table, intended `gorm.Open` usage matching design.md §3, `sslmode` default warning (design.md §1.1, R11), documentation index, license pointer | — | Review passes; every statement matches design.md and marks unverified scope as planned | ✅ |
| G03 | CI/CD skeleton | `.github/workflows/ci.yml` (test matrix Ubuntu/Windows/macOS, `CGO_ENABLED=0`, Ubuntu-only `go mod verify`/`go build`/integration compile/race+coverage upload, lint job with `gofmt -l`, `go mod tidy -diff`, `actionlint`, `golangci-lint --build-tags=integration`), `codeql.yml` (`build-mode: manual`, weekly cron), `release.yml` (tag `v*`, tests, build, changelog, release), `dependabot.yml` (weekly, grouped) | — | Files match design.md §12 and parse as YAML; `actionlint` v1.7.12 reports no error. The `go build`/`go test`/`golangci-lint` steps can only pass once G01 lands the first package | ✅ |
| G04 | Lint and repository hygiene | `.golangci.yml` (`version: "2"`, 10m timeout, the eleven linters of design.md §12, `_test.go` exclusions for `goconst`/`unparam`), `.gitignore` (build output, coverage, IDE/OS, agent session dirs, `gorm-ogtest-report.json`, `tests/acceptance/*.local.json`, `tests/integration/*.local.env`), `.gitattributes` (`* text=auto eol=lf` plus explicit LF for the metadata files) | — | Config files parse as YAML; `git check-attr` reports `text: set` and `eol: lf` for tracked text files. The first real lint run is part of G21, because golangci-lint needs at least one package | ✅ |
| G05 | Design and development documents | `docs/design.md` and `docs/development.md` in English, cross-referenced, with the status vocabulary and maintenance rules | — | Review passes; every driver fact quoted in design.md §1.1 is traceable to the driver's source or docs | ✅ |
| G06 | License file | MIT `LICENSE` matching `gorm-oceanbase`, plus the README license statement | G02 | File present and referenced from the README | ✅ |

---

## 3. M1: fully usable dialect on openGauss 7.x

### 3.1 Entry points and initialization

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G10 | Config and entry points | Fields from design.md §3; `Open`/`New` perform no networking; reject `DSN`+`Conn` and access neither; driver validation never relaxed; no DSN normalization or re-serialization; `Name()` = `opengauss`; `Apply` installs `IdentifierMaxLength: 63` only when the caller supplied no naming strategy and records `NowFunc` presence without overwriting it | G01 | Unit tests: every input branch, no side effects on caller config, `Apply` leaves a supplied strategy and `NowFunc` untouched while filling a zero identifier limit | ✅ |
| G11 | Initialize wiring and ownership | Candidate pool `NewConnector`→`sql.OpenDB`; callbacks registered with `CreateClauses = [INSERT, VALUES, ON CONFLICT, RETURNING]`, `UpdateClauses = [UPDATE, SET, FROM, WHERE]` and `DeleteClauses = [DELETE, FROM, WHERE]`; `NowFunc` microsecond truncation; the only `ClauseBuilders` override is the B-mode `ON CONFLICT` builder (G32); pool attached to `db.ConnPool` only after every fallible step; only owned pools closed on failure; `db.DB()` works; `SavePointerDialectorInterface` implemented | G10 | Unit tests: exact create/update/delete clause lists (RETURNING on create only), `NowFunc` installed only when unset, no builder registered, and a failed `gorm.Open` (with an external `Conn`) leaves the caller's pool and open transaction usable | ✅ |
| G12 | Version detection and recording | Internal pool: borrow one `*sql.Conn` and call `opengauss.DetectServerVersion`, closing the connection afterwards; external `*sql.DB`: `Config.ServerVersion`, else one `SELECT version()` when probing is allowed; any other `gorm.ConnPool`: `Config.ServerVersion` or unknown, never probed through SQL; `SkipInitializeWithVersion` skips only the probe; parse a supplied banner or `"7.0.0"`; `Dialector.ServerVersion()` accessor; unknown version is recorded, not fatal | G11 | Unit tests: internal path uses the driver probe, skipped probe issues no SQL, external `*sql.DB` path issues exactly one query, a non-`*sql.DB` pool issues none, banner and short-form parsing, empty/absent version tolerated, probe failure is an `Initialize` error | ✅ |

### 3.2 Dialect behavior

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G13 | `QuoteTo` | Double quotes, `""` escaping, dotted segments quoted individually, already-quoted segment passthrough (`"x"`, `` `x` ``, `[x]`), never uppercased (design.md §5.1) | G10 | Unit tests including empty input, embedded quotes, `schema.table.column`, and MySQL-style quoted input | ✅ |
| G14 | `BindVarTo`, `DefaultValueOf`, `Explain` | `$n` from `len(stmt.Vars)`; `DEFAULT`; `logger.ExplainSQL` with the `\$\d+` numeric-placeholder regexp (design.md §5.2–§5.3) | G10 | Unit tests: monotonic `$1…$N` across mixed `AddVar` arguments, rendered `Explain` output contains values and no `$n`, `DEFAULT` expression | ✅ |
| G15 | `DataTypeOf` | Every row of design.md §6.1, including `numeric(20,0)` for `uint64`, `bigserial` for an auto-increment `uint64`, `real`/`double precision` instead of bare `numeric`, string sizing precedence (`Size` → `DefaultStringSize` → `text`), `timestamptz(p)` with precision 6 default and the disable switch, `bytea`, custom tags verbatim | G10 | Table-driven unit tests for every row plus sizing precedence and precision on/off/default; parsed-model check that `AutoMigrate` uses the same strings | ✅ |
| G16 | `Bytea` value type | `bytea.go`: `Value()` emits `\x`-hex text (empty slice stays an empty slice, not NULL); `Scan` accepts `\x` hex, escape text and `[]byte`; invalid input returns an error instead of silent truncation (design.md §6.2, R1). Optional since driver v0.1.3, which binds a plain `[]byte` as a bytea value | G10, G15 | Unit tests: round trip of NUL, `0xff` and ASCII payloads, empty value, NULL scan, malformed hex rejected; a model using `Bytea` binds through GORM without a `[]byte` parameter | ✅ |
| G17 | Clause builders and upsert verification | Register no `LIMIT`/`FOR` builder; prove GORM's defaults emit PostgreSQL syntax for insert/select/pagination/locking; keep the standard `ON CONFLICT` builder for every mode except B, where the MySQL form is installed (design.md §5.4, §5.6) | G11, G14 | DryRun snapshots: `LIMIT`/`OFFSET` variants, `FOR UPDATE`/`FOR SHARE`, upsert with `Columns`+`UpdateAll`, `DoNothing`, and a fail-closed `OnConstraint`; live pagination, locking and both upsert forms | ✅ |
| G18 | Create, `RETURNING` and generated keys | Verify the `RETURNING` path end to end: single create, batch create, `Save(&slice)`, association key propagation, input order preserved; no `LastInsertId`, no `MAX(id)`, no replay; update/delete keep GORM's default clauses (design.md §5.5, R3) | G11, G15 | Offline snapshot of `INSERT … RETURNING` and its scan target; live key population covered by G22 (single, batch, association propagation, input order); the B-mode upsert cannot return generated values, recorded in R15 and covered by a live `Save` test | ✅ |

### 3.3 Migrator and error translation

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G19 | Migrator | Embed `migrator.Migrator`; override `CurrentDatabase`, `HasTable`, `GetTables`, `HasColumn`, `HasConstraint`, `HasIndex`, `GetIndexes`, `DropIndex`, `RenameIndex`, `TableType`, `ColumnTypes`, `CreateTable`/`AddColumn` comments, `MigrateColumn` (alias view, primary keys skipped), `CreateIndexAfterCreateTable` (design.md §7) | G11, G15 | Offline: generated DDL snapshots, alias/base-type unit tests, `ColumnTypes` mapping against a scripted row set. Live: `AutoMigrate` create, incremental add/alter/drop, comment emission, incremental add/widen, introspection, and a **second and third** `AutoMigrate` that emit no `ALTER` (G22) | ✅ |
| G20 | Error translation | `errors.As(*opengauss.Error)`; `23505`→`ErrDuplicatedKey`, `23503`→`ErrForeignKeyViolated`, `23514`→`ErrCheckConstraintViolated`; unmatched, `23502` and non-driver errors unchanged; no message matching; no retry (design.md §8) | G10 | Unit tests: matched, unmatched, wrapped, non-driver, nil, and a `TranslateError: true` end-to-end path through `gorm.Open`, plus a live duplicate key | ✅ |

### 3.4 Tests and documentation

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G21 | Offline suite | 68 top-level unit and DryRun tests for G10–G20 using only real configuration paths (external `Conn` with `SkipInitializeWithVersion`, recording pool, a scripted `database/sql` driver that answers the catalog queries and records every statement, scripted catalog rows); the Migrator's catalog queries and DDL helpers are asserted offline; failure paths through `gorm.Open`; `WithConn` borrow/reuse/refusal/cancellation; no test requires a database (design.md §11.1–§11.3) | G10–G20 | `go test ./... -count=1` passes with no DSN set (92.2% statement coverage); `golangci-lint run --build-tags=integration ./...` reports zero issues | ✅ |
| G22 | Integration suite and live acceptance | Build tag `integration`, `OPENGAUSS_DSN`: CRUD, associations, transactions/savepoints, `AutoMigrate` twice, generated keys (single/batch/`Save`), upsert update and do-nothing, pagination, locking, type round trips (`uint64` boundary, `Bytea` with NUL and `0xff`, `[]byte` without `Bytea`, `bigint[]`/`text[]`, `numeric` into `float64`/`string`, `jsonb`, `vector` text), error translation; functions named `TestOpenGauss…` | G11–G20 | **Live run recorded**: server build, database compatibility mode, driver and GORM versions, pass/fail/skip counts. CI compiles the suite only; a missing DSN is a skip, not a pass. Live run recorded: 15 tests, all pass, including the `vector` text round trip, the `<=>`/`<->` B-mode boundary and the upsert-versus-`RETURNING` boundary in both spellings. A `Save(&slice)` of new rows cannot read keys back in B mode (R15). Two driver-v0.1.3 tests (`[]byte` without `Bytea`, arrays) compile and are pending the live run in G24 | ✅ |
| G23 | Usage documentation | README: DSN and `sslmode` default, version probe and `SkipInitializeWithVersion`, identifier case and the 63-byte limit, `bytea` with or without `Bytea`, text-valued decimals/JSON/vectors, array columns, the `?`/JSONB-operator workaround, upsert and B-mode boundaries, external pool and structured-config prerequisites, `WithConn`, `TranslateError`, no `LastInsertId` | G21, G22 | Review passes; every claim backed by a passing test or a recorded acceptance run | ✅ |
| G24 | Driver v0.1.3 re-acceptance | Re-run the whole live suite on driver v0.1.3 and record it: the `[]byte`→bytea change, the new array tests, the stricter `AutoMigrate` idempotence assertion (no repeated `COMMENT ON COLUMN`), plus the existing 15 cases; confirm `go.sum` and the README claim match | G22 | A recorded run on v0.1.3 with build, `datcompatibility`, pass/fail/skip counts; every new test passes or the claim is removed | ☐ |

---

## 4. M2: version and compatibility-mode matrix

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G30 | Server version matrix | Run the whole M1 acceptance suite against openGauss 7.x, 6.x and 5.x (`OPENGAUSS_LEGACY_DSN`); record which SQL forms each build accepts, including `ON CONFLICT`, `CREATE INDEX IF NOT EXISTS`, `ALTER TABLE … ADD COLUMN IF NOT EXISTS`, `serial`, `timestamptz` and `FOR KEY SHARE` | G22 | Each build has a recorded row (build, pass/fail/skip); every rejected form is either replaced by a verified spelling or gets an explicit error | ☐ |
| G31 | Database compatibility-mode matrix | Repeat the DDL/DML acceptance in A, B, C, PG and D databases (`OPENGAUSS_BCOMPAT_DSN` for B); document A-mode empty-string-as-NULL, B-mode bare-`numeric` rounding and the B-mode `ON CONFLICT` rejection (design.md §6.2, R8) | G22, G30 | Matrix recorded per mode; documented boundaries match observed behavior; no emulation is claimed in place of server semantics | ☐ |
| G32 | Upsert fallback | Promoted into M1 after the live run proved a B database rejects `ON CONFLICT` with SQLSTATE `0A000`: the dialect now installs a B-only builder that emits `ON DUPLICATE KEY UPDATE`, maps `excluded.x` to `VALUES(x)`, renders `DO NOTHING` as a self-assignment, drops `RETURNING` (server rejection, R15), and fails closed for `Where`/`TargetWhere`/`OnConstraint` (`errUpsertUnsupported`). Every other mode keeps the standard builder | G17 | DryRun snapshots for both forms, a fail-closed case, and live insert/update/idempotent-rerun cases on the B database. Remaining for M2: confirm A/C/PG/D databases still accept `ON CONFLICT` | ✅ |
| G33 | AutoMigrate hardening | Re-verify sequences (`serial` defaults), index DDL forms, comment DDL and `ALTER COLUMN … TYPE … USING` on every target; add the feature flags (`DontSupportRenameIndex`, `DontSupportRenameColumn`, …) only for forms proven rejected; re-run the double-`AutoMigrate` test per target | G19, G30, G31 | Two consecutive `AutoMigrate` runs emit no `ALTER` on every claimed target; rejected forms are flagged and tested | ☐ |

---

## 5. M3: enhancements (optional, scheduled as needed)

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G50 | Extension bridge | `options.go` `WithConn[T]`: reuse the current `*sql.Conn`, borrow from a plain pool and return it, reject transaction contexts; documented example for `DetectVectorTypes`, `COPY … TO STDOUT` through `QueryContext`, and the `CopyIn`-needs-a-`*sql.Tx` rule; `NewListener`/`ExecuteMultiSearch` stay documented driver calls (design.md §10). Implemented and unit-tested | G11 | Unit tests: borrow/return, reuse, transaction rejection, cancellation — done. Remaining: the documented calls run against a live server | ◐ |
| G51 | Acceptance runner | `cmd/gorm-ogtest`: one binary, shared case list, per-target DSNs, JSON report with pass/fail/skip/not-applicable counts | G22, G30 | A report is produced for every configured target and its counts are recorded here | ☐ |
| G52 | Compatibility matrix document | `docs/compatibility.md`: feature × server version × compatibility mode × validation status, including the upsert boundary, `Bytea`, text-valued types and extension transaction boundaries | G30, G31, G51 | Review passes; no unverified `✅` cell remains | ☐ |

---

## 6. Verification matrix

`✅` = implemented **and** verified live on that target · `◐` = implemented, live verification pending ·
`☐` = not implemented · `—` = not applicable.

The `7.x` and `B db` columns are the same recorded run: openGauss 7.0.0 build 2397a86f, database `risdb`,
`datcompatibility = B`, driver v0.1.2, GORM v1.31.2, 15 integration tests all passing. The `6.x`/`5.x`
columns are M2 targets (G30). A cell is only `✅` for the mode it was executed in; the standard
`ON CONFLICT` form has **not** been observed on this server, because the database is a B database.
The two `◐` rows were added for driver v0.1.3 and have not been executed against a server yet (G24).

| Feature | 7.x | 6.x | 5.x | B db | Task |
| --- | --- | --- | --- | --- | --- |
| Connect through DSN, pool, `db.DB()` | ✅ | ☐ | ☐ | ✅ | G10, G11 |
| Server version probe and recording | ✅ | ☐ | ☐ | ✅ | G12 |
| Identifier quoting, 63-byte limit | ✅ | ☐ | ☐ | ✅ | G10, G13 |
| `$n` placeholders, `Explain` | ✅ | ☐ | ☐ | ✅ | G14 |
| Data types (`DataTypeOf`) | ✅ | ☐ | ☐ | ✅ | G15 |
| `bytea` through `Bytea` | ✅ | ☐ | ☐ | ✅ | G16 |
| Pagination (`LIMIT`/`OFFSET`) | ✅ | ☐ | ☐ | ✅ | G17 |
| Row locking (`FOR UPDATE`/`FOR SHARE`) | ✅ | ☐ | ☐ | ✅ | G17 |
| Create + `RETURNING` (single) | ✅ | ☐ | ☐ | ✅ | G11, G18 |
| Create + `RETURNING` (batch, input order) | ✅ | ☐ | ☐ | ✅ | G18 |
| Association key propagation | ✅ | ☐ | ☐ | ✅ | G18 |
| Upsert `DO UPDATE` (MySQL form in B) | ✅ | ☐ | ☐ | ✅ | G17, G32 |
| Upsert `DO NOTHING` (MySQL form in B) | ✅ | ☐ | ☐ | ✅ | G17, G32 |
| Savepoints | ✅ | ☐ | ☐ | ✅ | G11 |
| `AutoMigrate` create | ✅ | ☐ | ☐ | ✅ | G19 |
| `AutoMigrate` incremental, idempotent second run | ✅ | ☐ | ☐ | ✅ | G19, G33 |
| Column comments (`COMMENT ON COLUMN`) | ✅ | ☐ | ☐ | ✅ | G19 |
| Error translation (`23505`/`23503`/`23514`) | ✅ | ☐ | ☐ | ✅ | G20 |
| `uint64` boundary (`numeric(20,0)`) | ✅ | ☐ | ☐ | ✅ | G15, G22 |
| Text-valued `numeric`/`jsonb` scans | ✅ | ☐ | ☐ | ✅ | G15, G22 |
| `vector` text round trip | ✅ | ☐ | ☐ | ✅ | G15, G22 |
| `[]byte` on `bytea` without `Bytea` | ◐ | ☐ | ☐ | ◐ | G24 |
| Array columns (`bigint[]`/`text[]`) | ◐ | ☐ | ☐ | ◐ | G24 |
| Empty string vs NULL (A-mode semantics) | — | — | — | ☐ | G31 |

---

## 7. Verification commands

Offline (no database, what CI runs):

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
OPENGAUSS_DSN="host=127.0.0.1 port=5432 user=app password=secret dbname=app sslmode=disable" \
  go test -tags=integration ./tests/integration -run OpenGauss -count=1

# M2 targets
OPENGAUSS_LEGACY_DSN="..." go test -tags=integration ./tests/integration -run OpenGauss6 -count=1
OPENGAUSS_BCOMPAT_DSN="..." go test -tags=integration ./tests/integration -run OpenGaussB -count=1
```

A skipped run (missing DSN) never counts as acceptance. A `-run` filter that matches nothing exits 0 with
"no tests to run", so check the reported test count, not just the exit code. Record the server build, the
database compatibility mode and the pass/fail/skip counts in the task row when completing an integration
task.

---

> G50–G52 are outside the M1/M2 delivery commitment; they complete the documented extension surface and
> the published compatibility matrix.
