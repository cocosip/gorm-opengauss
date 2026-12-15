# gorm-opengauss development plan and progress

This document defines the development tasks derived from [design.md](design.md). The **Status** column
tracks progress directly; this file is the single source of truth for "what is done".

**Current progress: 26 / 28 completed, 1 in progress, 1 not started, 0 blocked. All M1 and M3 tasks are
complete; M2's G30 and G33 need openGauss 6.x/5.x servers. The 7.0.0 PG/A/B/C/D matrix, acceptance runner
and compatibility document are complete.**

The package is implemented and verified: `dialect.go`, `datatype.go`, `bytea.go`, `upsert.go`,
`error_translator.go`, `migrator.go`, `version.go`, `opengauss.go` and `options.go`, plus an offline suite
and the live integration suite in `tests/integration`. Offline verification (`go build`, `go vet`,
`go test`, `gofmt`, `go mod tidy -diff`, `golangci-lint --build-tags=integration`) is clean: 105 top-level
offline tests and 94.8% root-package statement coverage.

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

The current dependency is the published `github.com/cocosip/go-opengauss` **v0.2.0** (no `replace`); the
recorded run above was taken on **v0.1.2**. v0.2.0 adds structured `Logger`/`NoticeHandler`/
`PreparedBinaryResults`, `DetectCapabilities`, `hstore.Hstore`, `NullTime`, timestamp helpers, logical
replication helpers, quote helpers and B-mode identifier quoting in `CopyIn`/`Listener`. The offline
suite, `go build`, `go vet`, `go mod tidy -diff` and lint are green against it; its live run is recorded
above (G24). `gorm.io/gorm` stays **v1.31.2**. Only the M1 target (openGauss 7.x) is in scope for the first
usable release; 6.x/5.x and the remaining compatibility modes are M2 acceptance items.

**Recorded live run (driver v0.2.0, 2026-12-15):** openGauss **7.0.0 build 2397a86f**, driver
**v0.2.0**, GORM **v1.31.2**, `sslmode=require`, 29 integration tests run as **SYSADMIN (`ogadmin`)**:

- `appdb` (PG): 27 pass, 0 fail, 2 skip (B-only boundary; listener while thread pooling is on).
- `appdb_a` (A): 27 pass, 0 fail, 2 skip (same).
- `appdb_b` (B): 28 pass, 1 skip (listener while thread pooling is on).
- `appdb_c` (C): 27 pass, 0 fail, 2 skip (B-only boundary; listener).
- `appdb_d` (D): 27 pass, 0 fail, 2 skip (B-only boundary; listener).

`appdb_c` and `appdb_d` were created on the same 7.0.0 instance with `DBCOMPATIBILITY 'C'` and `'D'`.
The listener case passed separately in all five databases with `enable_thread_pool=off`; the setting was
restored to `on` afterwards. Logical replication passed as SYSADMIN in all five. The B-mode suite passed
with backtick-quoted GORM SQL, while PG/A/C/D used double quotes. B/C/D upserts used the MySQL form,
`DoNothing` honored the C/D key restriction, and C/D generated-key readback passed; hstore, `NullTime`,
prepared binary results, capability discovery, COPY, multi-search, arrays and `[]byte` all passed in the
five modes.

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
| M2 | Version and compatibility-mode matrix: 6.x/5.x, A/B/C/PG/D databases | §6.2, §7, §9 | ◐ |
| M3 | Extension bridge (`WithConn` done), acceptance runner, compatibility matrix | §10, §13 | ✅ |

---

## 2. M0: repository skeleton

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G01 | Initialize module | `go.mod` with module `github.com/cocosip/gorm-opengauss` and `go 1.26.0`, `doc.go` with the package comment stating the supported scope, and the dependency pins (`gorm.io/gorm@v1.31.2`, `github.com/cocosip/go-opengauss@v0.2.0`, both remote, no `replace`) with a committed `go.sum` | — | `go build ./...`, `go vet ./...` and `go mod tidy -diff` pass | ✅ |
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
| G11 | Initialize wiring and ownership | Candidate pool `NewConnector`→`sql.OpenDB`; callbacks registered with `CreateClauses = [INSERT, VALUES, ON CONFLICT, RETURNING]`, `UpdateClauses = [UPDATE, SET, FROM, WHERE]` and `DeleteClauses = [DELETE, FROM, WHERE]`; `NowFunc` microsecond truncation; the only conditional `ClauseBuilders` override is the B/C/D `ON CONFLICT` builder, installed only when the caller supplied none (G32); pool attached to `db.ConnPool` only after every fallible step; only owned pools closed on failure; `db.DB()` works; `SavePointerDialectorInterface` implemented | G10 | Unit tests: exact create/update/delete clause lists (RETURNING on create only), `NowFunc` installed only when unset, no builder registered in PG/A, caller-supplied builder preserved, and a failed `gorm.Open` (with an external `Conn`) leaves the caller's pool and open transaction usable | ✅ |
| G12 | Version detection and recording | Internal pool: borrow one `*sql.Conn` and call `opengauss.DetectServerVersion`, closing the connection afterwards; external `*sql.DB`: `Config.ServerVersion`, else one `SELECT version()` when probing is allowed; any other `gorm.ConnPool`: `Config.ServerVersion` or unknown, never probed through SQL; `SkipInitializeWithVersion` skips only the probe; parse a supplied banner or `"7.0.0"`; `Dialector.ServerVersion()` accessor; unknown version is recorded, not fatal | G11 | Unit tests: internal path uses the driver probe, skipped probe issues no SQL, external `*sql.DB` path issues exactly one query, a non-`*sql.DB` pool issues none, banner and short-form parsing, empty/absent version tolerated, probe failure is an `Initialize` error | ✅ |

### 3.2 Dialect behavior

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G13 | `QuoteTo` | Double quotes in PG/A/C/D and backticks in B, escaped active quote characters, dotted segments quoted individually (a dot inside a quoted segment stays in that identifier), already-quoted segmentation only with the mode's own quote character, never uppercased (design.md §5.1) | G10 | Unit tests including empty input, embedded quotes, `schema.table.column`, quoted dots (`"a.b"`), B-mode backticks, and foreign quote characters treated as ordinary identifier text | ✅ |
| G14 | `BindVarTo`, `DefaultValueOf`, `Explain` | `$n` from `len(stmt.Vars)`; `DEFAULT`; `logger.ExplainSQL` with the `\$\d+` numeric-placeholder regexp (design.md §5.2–§5.3) | G10 | Unit tests: monotonic `$1…$N` across mixed `AddVar` arguments, rendered `Explain` output contains values and no `$n`, `DEFAULT` expression | ✅ |
| G15 | `DataTypeOf` | Every row of design.md §6.1, including `numeric(20,0)` for `uint64`, `bigserial` for an auto-increment `uint64`, `real`/`double precision` instead of bare `numeric`, string sizing precedence (`Size` → `DefaultStringSize` → `text`), `timestamptz(p)` with precision 6 default and the disable switch, `bytea`, custom tags verbatim | G10 | Table-driven unit tests for every row plus sizing precedence and precision on/off/default; parsed-model check that `AutoMigrate` uses the same strings | ✅ |
| G16 | `Bytea` value type | `bytea.go`: `Value()` emits `\x`-hex text (empty slice stays an empty slice, not NULL); `Scan` accepts `\x` hex, escape text and `[]byte`; invalid input returns an error instead of silent truncation (design.md §6.2, R1). Optional since driver v0.1.3, which binds a plain `[]byte` as a bytea value | G10, G15 | Unit tests: round trip of NUL, `0xff` and ASCII payloads, empty value, NULL scan, malformed hex rejected; a model using `Bytea` binds through GORM without a `[]byte` parameter | ✅ |
| G17 | Clause builders and upsert verification | Register no `LIMIT`/`FOR` builder; prove GORM's defaults emit PostgreSQL syntax for insert/select/pagination/locking; keep the standard `ON CONFLICT` builder for PG/A and install the MySQL form for B/C/D (design.md §5.4, §5.6) | G11, G14 | DryRun snapshots: `LIMIT`/`OFFSET` variants, `FOR UPDATE`/`FOR SHARE`/`FOR KEY SHARE`/`SKIP LOCKED`, upsert with `Columns`+`UpdateAll`, `DoNothing`, and a fail-closed `OnConstraint`; live pagination, locking and both upsert forms in all five modes | ✅ |
| G18 | Create, `RETURNING` and generated keys | Verify the `RETURNING` path end to end: single create, batch create, `Save(&slice)`, association key propagation, input order preserved; no `LastInsertId`, no `MAX(id)`, no replay; update/delete keep GORM's default clauses (design.md §5.5, R3) | G11, G15 | Offline snapshot of `INSERT … RETURNING` and its scan target; live key population covered by G22 (single, batch, association propagation, input order); the B-mode upsert cannot return generated values, recorded in R15 and covered by a live `Save` test | ✅ |

### 3.3 Migrator and error translation

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G19 | Migrator | Embed `migrator.Migrator`; override `CurrentDatabase`, `HasTable`, `GetTables`, `HasColumn`, `HasConstraint`, `HasIndex`, `GetIndexes`, `DropIndex`, `RenameIndex`, `TableType`, `ColumnTypes`, `CreateTable`/`AddColumn` comments, `MigrateColumn` (canonical type comparison, primary keys skipped), `CreateIndexAfterCreateTable`; honor explicit `schema.table` names and dry-run catalog reads (design.md §7) | G11, G15 | Offline: generated DDL snapshots, alias/base-type unit tests, explicit-schema catalog/DDL tests, type-change precision/scale tests, dry-run introspection, `ColumnTypes` mapping against a scripted row set. Live: `AutoMigrate` create, incremental add/widen, initial comment emission, introspection, and a **second and third** `AutoMigrate` that emit no `ALTER` (G22, G24). `DropColumn` and changing an existing column comment are not in the recorded live suite yet | ✅ |
| G20 | Error translation | `errors.As(*opengauss.Error)`; `23505`→`ErrDuplicatedKey`, `23503`→`ErrForeignKeyViolated`, `23514`→`ErrCheckConstraintViolated`; unmatched, `23502` and non-driver errors unchanged; no message matching; no retry (design.md §8) | G10 | Unit tests: matched, unmatched, wrapped, non-driver, nil, and a `TranslateError: true` end-to-end path through `gorm.Open`, plus a live duplicate key | ✅ |

### 3.4 Tests and documentation

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G21 | Offline suite | 105 top-level unit and DryRun tests for G10–G20 using only real configuration paths (external `Conn` with `SkipInitializeWithVersion`, recording pool, a scripted `database/sql` driver that answers the catalog queries and records every statement, scripted catalog rows, structured driver config); the Migrator's catalog queries, DDL helpers, explicit-schema resolution, type-tag aliases and dry-run reads are asserted offline; failure paths through `gorm.Open`; `WithConn` borrow/reuse/refusal/cancellation including `PrepareStmt`; no test requires a database (design.md §11.1–§11.3) | G10–G20 | `go test ./... -count=1` passes with no DSN set (94.8% root-package statement coverage); `golangci-lint run --build-tags=integration ./...` reports zero issues | ✅ |
| G22 | Integration suite and live acceptance | Build tag `integration`, `OPENGAUSS_DSN`: CRUD, associations, transactions/savepoints, `AutoMigrate` twice, generated keys (single/batch/`Save`), upsert update and do-nothing, pagination, locking, type round trips (`uint64` boundary, `Bytea` with NUL and `0xff`, `[]byte` without `Bytea`, `bigint[]`/`text[]`, `numeric` into `float64`/`string`, `jsonb`, `vector` text), error translation, plus the driver-v0.2.0 hstore, `NullTime`, prepared binary results, capability and logical-replication cases, quoted identifiers and the extension bridge cases; functions named `TestOpenGauss…` | G11–G20 | **Live run recorded**: server build, database compatibility mode, driver and GORM versions, pass/fail/skip counts. CI compiles the suite only; a missing DSN is a skip, not a pass. The suite has 29 integration tests; all five 7.0.0 compatibility modes passed in the G24 run as SYSADMIN, including logical replication and the separate listener run with thread pooling off. A `Save(&slice)` of new rows cannot read keys back in B mode (R15) | ✅ |
| G23 | Usage documentation | README: DSN and `sslmode` default, version probe and `SkipInitializeWithVersion`, identifier case and the 63-byte limit, `bytea` with or without `Bytea`, text-valued decimals/JSON/vectors, array columns, the `?`/JSONB-operator workaround, upsert and B-mode boundaries, external pool and structured-config prerequisites (`Logger`, `NoticeHandler`, `PreparedBinaryResults`), `WithConn`, `hstore`/`NullTime`/infinity values, logical replication, `TranslateError`, no `LastInsertId` | G21, G22 | Review passes; every claim backed by a passing test or a recorded acceptance run | ✅ |
| G24 | Driver v0.2.0 re-acceptance | Re-run the whole live suite on driver v0.2.0 and record it: the v0.1.3 `[]byte`→bytea change, the array tests, the stricter `AutoMigrate` idempotence assertion (no repeated `COMMENT ON COLUMN`), plus the existing cases and the v0.2.0 hstore, `NullTime`, prepared-binary, capability, logical-replication and quoted-identifier cases; confirm `go.sum` and the README claims match | G22 | Recorded 2026-12-15 on 7.0.0 build 2397a86f as SYSADMIN in PG/A/B/C/D: 27 pass/2 skip, 27/2, 28/1, 27/2, 27/2; listener passed separately in all five with thread pooling off | ✅ |

---

## 4. M2: version and compatibility-mode matrix

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G30 | Server version matrix | Run the whole M1 acceptance suite against openGauss 7.x, 6.x and 5.x (`OPENGAUSS_LEGACY_DSN`); record which SQL forms each build accepts, including `ON CONFLICT`, `CREATE INDEX IF NOT EXISTS`, `ALTER TABLE … ADD COLUMN IF NOT EXISTS`, `serial`, `timestamptz` and `FOR KEY SHARE` | G22 | Each build has a recorded row (build, pass/fail/skip); every rejected form is either replaced by a verified spelling or gets an explicit error. 7.0.0 recorded; 6.x/5.x need servers | ☐ |
| G31 | Database compatibility-mode matrix | Repeat the DDL/DML acceptance in A, B, C, PG and D databases (`OPENGAUSS_BCOMPAT_DSN` for B); document A-mode empty-string-as-NULL, B-mode bare-`numeric` rounding and the B/C/D `ON CONFLICT` rejection (design.md §6.2, R8) | G22, G30 | Matrix recorded per mode; documented boundaries match observed behavior; no emulation is claimed in place of server semantics. A/B/C/D/PG recorded on 7.0.0; `docs/compatibility.md` records the details | ✅ |
| G32 | Upsert fallback | Promoted into M1 after the live run proved a B database rejects `ON CONFLICT` with SQLSTATE `0A000`: the dialect now installs a builder for B, C and D that emits `ON DUPLICATE KEY UPDATE`, maps plain `excluded.x` columns to `VALUES(x)`, renders `DO NOTHING` as a self-assignment (C/D use a non-key column), drops `RETURNING` only in B (R15), filters primary/unique columns from C/D `UpdateAll`, fails closed on explicit key updates in C/D, and fails closed for `Where`/`TargetWhere`/`OnConstraint` (`errUpsertUnsupported`) and for expressions that reference `excluded` (`errUpsertExcludedReference`). PG/A keep the standard builder; a caller-supplied builder in `gorm.Config.ClauseBuilders` wins | G17 | DryRun snapshots for both forms, fail-closed cases, and live insert/update/idempotent-rerun cases in all five 7.0.0 modes; PG/A standard `ON CONFLICT` passes and B/C/D fallback passes | ✅ |
| G33 | AutoMigrate hardening | Re-verify sequences (`serial` defaults), index DDL forms, comment DDL and `ALTER COLUMN … TYPE … USING` on every target; add the feature flags (`DontSupportRenameIndex`, `DontSupportRenameColumn`, …) only for forms proven rejected; re-run the double-`AutoMigrate` test per target | G19, G30, G31 | Two consecutive `AutoMigrate` runs emit no `ALTER` on every claimed target; rejected forms are flagged and tested. PG/A/B/C/D on 7.0.0 recorded in G24; 6.x/5.x remain | ◐ |

---

## 5. M3: enhancements (optional, scheduled as needed)

| ID | Task | Scope | Dependencies | Acceptance | Status |
| --- | --- | --- | --- | --- | --- |
| G50 | Extension bridge | `options.go` `WithConn[T]`: reuse the current `*sql.Conn`, borrow from a plain pool and return it, reject transaction contexts; documented example for `DetectVectorTypes`, `DetectCapabilities`, `COPY … TO STDOUT` through `QueryContext`, and the `CopyIn`-needs-a-`*sql.Tx` rule; `NewListener`/`ExecuteMultiSearch`/logical-replication helpers stay documented driver calls (design.md §10). Implemented and unit-tested | G11 | Unit tests: borrow/return, reuse, transaction rejection, cancellation — done. `DetectCapabilities`, `DetectVectorTypes`, `CopyIn` via `db.Transaction`, COPY TO STDOUT, `ExecuteMultiSearch`, `NewListener` (thread pooling off), and logical replication all ran live in all five 7.0.0 modes | ✅ |
| G51 | Acceptance runner | `cmd/gorm-ogtest`: one binary, shared case list, per-target DSNs, JSON report with pass/fail/skip/not-applicable counts | G22, G30 | Report recorded 2026-12-15: PG/A/C/D each 8 pass/1 not-applicable, B 9 pass/0; totals 41 pass, 0 fail, 0 skip, 4 not-applicable. The 6.x/5.x targets remain to be added when servers exist | ✅ |
| G52 | Compatibility matrix document | `docs/compatibility.md`: feature × server version × compatibility mode × validation status, including the upsert boundary, `Bytea`, text-valued types and extension transaction boundaries | G30, G31, G51 | `docs/compatibility.md` records 7.0.0 PG/A/B/C/D; 6.x/5.x cells are explicitly unverified, no unverified `✅` remains | ✅ |

---

## 6. Verification matrix

`✅` = implemented **and** verified live on that target · `◐` = implemented, live verification pending ·
`☐` = not implemented · `—` = not applicable.

The `7.x` and `B db` columns are backed by the driver v0.2.0 run on openGauss 7.0.0 build 2397a86f,
run as SYSADMIN: `appdb` (PG), `appdb_a` (A), `appdb_b` (B), `appdb_c` (C), `appdb_d` (D), GORM
v1.31.2, 29 integration tests (27 pass/2 skip in PG/A/C/D, 28 pass/1 skip in B; listener passes
separately in all five with thread pooling off). The `6.x`/`5.x` columns are M2 targets (G30). The
detailed per-mode matrix is [compatibility.md](compatibility.md); this table is the task-level summary.

| Feature | 7.x | 6.x | 5.x | B db | Task |
| --- | --- | --- | --- | --- | --- |
| Connect through DSN, pool, `db.DB()` | ✅ | ☐ | ☐ | ✅ | G10, G11 |
| Server version probe and recording | ✅ | ☐ | ☐ | ✅ | G12 |
| Identifier quoting, 63-byte limit | ✅ | ☐ | ☐ | ✅ | G10, G13 |
| `$n` placeholders, `Explain` | ✅ | ☐ | ☐ | ✅ | G14 |
| Data types (`DataTypeOf`) | ✅ | ☐ | ☐ | ✅ | G15 |
| `bytea` through `Bytea` | ✅ | ☐ | ☐ | ✅ | G16 |
| Pagination (`LIMIT`/`OFFSET`) | ✅ | ☐ | ☐ | ✅ | G17 |
| Row locking (`FOR UPDATE`/`FOR SHARE`/`FOR KEY SHARE`/`SKIP LOCKED`) | ✅ | ☐ | ☐ | ✅ | G17 |
| Create + `RETURNING` (single) | ✅ | ☐ | ☐ | ✅ | G11, G18 |
| Create + `RETURNING` (batch, input order) | ✅ | ☐ | ☐ | ✅ | G18 |
| Association key propagation | ✅ | ☐ | ☐ | ✅ | G18 |
| Upsert `DO UPDATE` (MySQL form in B/C/D) | ✅ | ☐ | ☐ | ✅ | G17, G32 |
| Upsert `DO NOTHING` (MySQL form in B/C/D) | ✅ | ☐ | ☐ | ✅ | G17, G32 |
| Savepoints | ✅ | ☐ | ☐ | ✅ | G11 |
| `AutoMigrate` create | ✅ | ☐ | ☐ | ✅ | G19 |
| `AutoMigrate` incremental, idempotent second run | ✅ | ☐ | ☐ | ✅ | G19, G33 |
| Column comments (`COMMENT ON COLUMN`) | ✅ | ☐ | ☐ | ✅ | G19 |
| Error translation `23505` (`ErrDuplicatedKey`) | ✅ | ☐ | ☐ | ✅ | G20 |
| Error translation `23503`/`23514` (unit only) | ◐ | ◐ | ◐ | ◐ | G20 |
| `uint64` boundary (`numeric(20,0)`) | ✅ | ☐ | ☐ | ✅ | G15, G22 |
| Text-valued `numeric`/`jsonb` scans | ✅ | ☐ | ☐ | ✅ | G15, G22 |
| `vector` text round trip | ✅ | ☐ | ☐ | ✅ | G15, G22 |
| `[]byte` on `bytea` without `Bytea` | ✅ | ☐ | ☐ | ✅ | G24 |
| Array columns (`bigint[]`/`text[]`) | ✅ | ☐ | ☐ | ✅ | G24 |
| `hstore` through `hstore.Hstore` | ✅ | ☐ | ☐ | ✅ | G24 |
| `NullTime` round trip | ✅ | ☐ | ☐ | ✅ | G24 |
| Prepared binary results with GORM `PrepareStmt` | ✅ | ☐ | ☐ | ✅ | G24 |
| `WithConn` + `DetectCapabilities`/`DetectVectorTypes` | ✅ | ☐ | ☐ | ✅ | G24, G50 |
| `CopyIn` via `db.Transaction`; `COPY … TO STDOUT` via `WithConn` | ✅ | ☐ | ☐ | ✅ | G50 |
| `ExecuteMultiSearch` | ✅ | ☐ | ☐ | ✅ | G50 |
| `NewListener` (verified with thread pooling off) | ✅ | ☐ | ☐ | ✅ | G50 |
| Logical replication helpers through `db.DB()` | ✅ | ☐ | ☐ | ✅ | G24, G50 |
| Mixed-case/reserved identifiers in GORM SQL | ✅ | ☐ | ☐ | ✅ | G24 |
| Mode boundaries (A empty string, B bare `numeric`) | ✅ | ☐ | ☐ | ✅ | G31 |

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
OPENGAUSS_DSN="host=127.0.0.1 port=5432 user=sysadmin password=secret dbname=app sslmode=require" \
  go test -tags=integration ./tests/integration -run OpenGauss -count=1

# Acceptance runner: repeat -target for each database; JSON report is the output
go run ./cmd/gorm-ogtest -out gorm-ogtest-report.json \
  -target appdb="host=127.0.0.1 port=5432 user=sysadmin password=secret dbname=appdb sslmode=require" \
  -target appdb_b="host=127.0.0.1 port=5432 user=sysadmin password=secret dbname=appdb_b sslmode=require"

# When no -target is given the runner reads OPENGAUSS_DSN, OPENGAUSS_LEGACY_DSN,
# OPENGAUSS_BCOMPAT_DSN, OPENGAUSS_CCOMPAT_DSN and OPENGAUSS_DCOMPAT_DSN.
```

A skipped run (missing DSN) never counts as acceptance. A `-run` filter that matches nothing exits 0 with
"no tests to run", so check the reported test count, not just the exit code. Record the server build, the
database compatibility mode and the pass/fail/skip counts in the task row when completing an integration
task. The listener test needs `enable_thread_pool=off`; restart the server, run it, then restore `on`.

---

> G50–G52 are outside the M1/M2 delivery commitment; they complete the documented extension surface and
> the published compatibility matrix.
