# gorm-opengauss design

This document defines the planned GORM dialector built on
[go-opengauss](https://github.com/cocosip/go-opengauss) (the `database/sql` driver) for **openGauss**.
See [development.md](development.md) for implementation and acceptance status.

- Release: **v0.4.0** (Go 1.27.0, driver v0.4.0, GORM v1.31.2; toolchain and dependency maintenance,
  no dialect code change)
- Module path: `github.com/cocosip/gorm-opengauss`; package name: `opengauss`
- GORM baseline and verified version: `gorm.io/gorm` **v1.31.2**; older GORM versions are not part of
  this release's support claim
- Driver baseline: `github.com/cocosip/go-opengauss` **v0.4.0** (remote module, no `replace`)
- Go version: **1.27.0**, as required by the underlying driver
- Server baseline: openGauss 7.x (verified on 7.0.0 build 2397a86f); 6.x/5.x are not verified and are
  out of scope for this release. All five database compatibility modes A/B/C/PG/D are supported and
  live-verified on 7.0.0; they are server semantics, not separate dialect profiles

---

## 1. Background and constraints

### 1.1 What the driver provides (verified against go-opengauss v0.3.0)

| Capability | Details | Implications for GORM |
| --- | --- | --- |
| Registration | Package `opengauss`, registered driver name `opengauss`, standard library only, no CGO | The dialect imports the package directly; no blank import is needed |
| Entry points | `NewConnector(dsn string) (*Connector, error)` → `sql.OpenDB`; `NewConnectorFromConfig(cfg Config) (*Connector, error)` (v0.1.3); `NewConnectorWithDialer(dsn, dial)`; `ParseDSN(dsn) (*Config, error)` (validates without opening a connection); `sql.Open("opengauss", dsn)` | `Initialize` must use the driver parser and `sql.OpenDB`; no invented DSN format. Structured settings reach the dialector through the `Conn` field (§3, D4) |
| Structured config | `Config` is exported and `NewConnectorFromConfig` turns it into a `Connector`, applying the same defaults and cross-field checks as `ParseDSN` (`RuntimeParams`, certificate pairs, `connect_timeout`) | `Config` still takes a DSN instead of a second driver-config field: a caller who wants structured settings builds the connector and passes `sql.OpenDB(connector)` as `Conn` |
| DSN | libpq keyword/value **and** URL (`postgres://`, `postgresql://`, `opengauss://`); comma-separated host/port lists; service file, passfile and `PG*` environment fallback; a DSN without `user` uses the OS user name; a key that is not a connection setting becomes a startup runtime parameter (v0.1.3) | The dialect never normalizes or re-serializes a DSN; every driver rejection propagates from `Initialize` |
| DSN defaults | `host=localhost`, `dbname` defaults to `user`, `sslmode=prefer`, `vector_types=off` | Examples must pass `sslmode` explicitly: TLS is attempted by default and never downgraded |
| Placeholders | Extended protocol with **`$n`**; the driver does **not** rewrite `?`; statements without arguments use the simple protocol | `BindVarTo` emits `$n`; `Explain` must use the numeric-placeholder path (§5.2) |
| Parameters in | `string` is text; `[]byte` is a `bytea` value written in the `\x` hex form (v0.1.3; v0.1.2 sent it as text); `int64`/`float64` decimal, `bool` → `1`/`0`, `time.Time` ISO with zone offset, `nil` → NULL. A `driver.NamedValueChecker` on both the connection and the statement accepts `uint64`/`uint` (a value above `MaxInt64` is sent as decimal text) | The dialect binds values untouched and leaves conversion to the driver. `Bytea` is no longer required for a `bytea` column (§6.2); it stays for the nil/empty distinction and for callers written against the older driver |
| Values out | Decoded by type OID: `bool`, `int2/int4/int8/oid`→`int64`, `float4/float8`→`float64`, `bytea`→`[]byte`, `date/timestamp/timestamptz`→`time.Time`; **every other type is returned as the exact server text** (numeric, JSON, UUID, interval, arrays, enums, domains) | Ordinary GORM fields work; exact decimals, JSON and vectors need text-aware fields or scanners (§6.2); arrays can use the driver's typed array values |
| Arrays | `Array(any)` and the typed values (`BoolArray`, `Int64Array`, `Float64Array`, `StringArray`, `ByteaArray`, `GenericArray`) implement `driver.Valuer` and `sql.Scanner`; encoding writes nested braces, scanning accepts one dimension | A model field of that type plus a `type:<elem>[]` tag is enough: the tag passes through `DataTypeOf` and the dialect adds no array machinery (§6.1) |
| Generated keys | `LastInsertId` returns a typed error ("use INSERT ... RETURNING"); `INSERT ... RETURNING` is supported | Create must list `RETURNING` in its clauses and let GORM scan the result (§5.5); there is no fallback |
| Errors | `*opengauss.Error{Severity, Code (SQLSTATE), Message, Detail, Hint, Table, Column, Constraint, …}`; `errors.As` extracts it; local failures wrap `context` causes for `errors.Is` | `Translate` maps SQLSTATE values, never message text (§8) |
| Server version | `server_version` stays PostgreSQL-compatible (`9.2.4`); `DetectServerVersion(ctx, *sql.Conn) (ServerVersion, error)` parses the `SELECT version()` banner once per physical session and refuses to run inside a transaction | The dialect borrows one connection at `Initialize`; external pools need a declared version or one query (§4.1) |
| Column metadata | `DatabaseTypeName` reports internal names (`int8`, `float8`, `bool`, `bpchar`, `varchar`, `text`, `timestamptz`, `numeric`, `bytea`, `raw`, `blob`, `json`, `jsonb`, `nvarchar2`, `record`, `vector`/`halfvec`/`sparsevec`, and `elem[]` for arrays); `ColumnTypeLength` is reported only for `char`/`varchar`/`nvarchar2`/`bit`/`varbit`; `ColumnTypePrecisionScale` for `numeric`; **nullability is unknown** | The Migrator compares names through an alias view and must read nullability from the catalog, not from the driver (§7) |
| Interfaces | `DriverContext`, `Connector`, `QueryerContext`, `ExecerContext`, `ConnPrepareContext`, `ConnBeginTx`, `Pinger`, rows column-type interfaces, `Validator`, `SessionResetter` | `PrepareStmt`, transactions and pool reuse work; an unusable session is discarded instead of returned |
| Extensions | `CopyIn`/`CopyInWithOptions`, `COPY … TO STDOUT` through `QueryContext`, `NewListener`, `ExecuteMultiSearch`, `DetectVectorTypes`, `RegisterTLSConfig`, `RegisterGSSProvider` | Exposed through one pinned-connection helper instead of being hidden behind the `Dialector` interface (§10) |
| Driver diagnostics | `Config.Logger *slog.Logger`, `Config.NoticeHandler`, `Config.PreparedBinaryResults` (prepared statements only), `DetectCapabilities` with per-session caching | Passed through the driver `Config` built into a `Conn`; the dialector adds no mirror fields (§3 D4). `PreparedBinaryResults` needs GORM `PrepareStmt: true` |
| Additional values | `hstore.Hstore`, `NullTime`, `EnableInfinityTs`, `FormatTimestamp`, `ParseTimestamp`, `QuoteIdentifier`, `QuoteLiteral` | hstore needs `gorm:"type:hstore"`; `NullTime` maps through its `time.Time` field; timestamp helpers and quote helpers are caller-side. The dialector reuses `QuoteLiteral` for column comments |
| Logical replication | `CreateLogicalSlot`, `DropLogicalSlot`, `ReadLogicalChanges`, `PeekLogicalChanges` (all take `*sql.DB`) | Called through `db.DB()`, not `WithConn`; they require `wal_level=logical` and replication rights |
| Compatibility mode | `Config.CompatibilityMode` and the `compatibilityMode`/`compatibility_mode` DSN accept `auto` (default), `A`, `B`, `C`, `PG` and `D`; a concrete declaration is validated on physical connection open, `auto` probes `SHOW sql_compatibility` lazily and pins the observed mode per connector (v0.3.0) | The dialector inherits a concrete DSN declaration and skips its `datcompatibility` query; its own concrete `Config.CompatibilityMode` is passed to the connector, and conflicting concrete declarations fail initialization. `QuoteTo` and the upsert builders use the same resolved mode; the declaration path is live-verified on 7.0.0 |
| B-mode identifiers | A concrete mode is used directly; with `auto`, `CopyIn`/`Listener` probe `SHOW sql_compatibility` only when a name needs quoting (a `Listener` once at open) and use backticks in B mode; `QuoteIdentifier` stays double-quoted | `QuoteTo` also uses backticks when the compatibility mode is B; sharing a concrete declaration with the driver keeps COPY/Listener quoting in the same mode; the mixed-case/reserved-name live case passed in PG, A, B, C and D (including declared-mode `CopyIn`) |
| Transport | `sslmode` disable/allow/prefer/require/verify-ca/verify-full, inline certificates, encrypted keys, registered TLS configs, `target_session_attrs`, `connect_timeout` | The dialect inherits the driver's policy and performs no TLS work of its own |

One driver fact shapes this dialect:

**Column metadata uses internal type names and reports no nullability.** GORM's migrator compares
database type names against the spellings `DataTypeOf` generates and reads `Nullable()`; both need
catalog data (§7).

The other fact of the v0.1.2 baseline — `[]byte` parameters are text, so `bytea` needs a wrapper — was
removed by driver v0.1.3: a `[]byte` parameter is now a `bytea` value written in the `\x` hex form.
`Bytea` (§6.2) stays for the explicit nil/empty distinction and for callers written against the older
driver, but it is no longer required.

### 1.2 What the dialect must add

1. GORM entry points (`Open`, `New`, `Config`) and an `Initialize` that owns connection creation.
2. SQL generation: quoting, `$n` placeholders, data types, locking, pagination, upsert, savepoints.
3. A Migrator over openGauss catalogs (the generic migrator is MySQL-shaped in the places that matter).
4. Error translation from SQLSTATE to GORM sentinel errors.
5. Server-version recording, with no SQL form silently gated on an unreliable banner.
6. A documented bridge for driver extensions that GORM cannot express.
7. An optional `bytea` value type: the driver binds `[]byte` as bytea from v0.1.3, and the type keeps the
   nil/empty distinction explicit for callers who want it.
8. Documentation and tests for the driver v0.2.0 additions: structured `Logger`/`NoticeHandler`/
   `PreparedBinaryResults`, capability discovery, `hstore`, `NullTime`, infinity timestamps, logical
   replication helpers, quote helpers and B-mode identifier quoting.
9. Documentation and tests for the driver v0.3.0 compatibility-mode declaration: DSN inheritance, `auto`
   detection, conflicting declarations, unsupported values and passing the dialect's concrete mode to the
   driver connector. Offline tests cover the parser rules; the live suite also opens declared-mode
   connections and runs a mixed-case `CopyIn` through the declared driver mode.

### 1.3 Non-goals

- **dolphin / MySQL-wire listener.** A separate protocol served on a separate port; `go-sql-driver/mysql`
  already speaks it and this dialect is the native-wire path.
- **Fully encrypted database (全密态).** Client-side key management and column codecs are not implemented
  by the driver and are documented as unsupported there; the dialect does not paper over it.
- **Logical replication streaming, oGRAC clusters.** No documented client protocol for either; tracked
  upstream, not implemented here.
- **TLS live acceptance and Kerberos.** Inherited driver boundaries; this project does not re-verify them.
- ORM behaviour outside the GORM dialector contract (no query builder, no migration framework of its own,
  no pool manager).

---

## 2. Overall structure

One package, one dialect: SQL generation is PostgreSQL-style, and the server's database compatibility
mode changes server semantics rather than the wire protocol.

```
gorm-opengauss/
├── opengauss.go          # Config, Open(dsn), New(cfg), Dialector, Apply, Initialize
├── dialect.go            # QuoteTo, BindVarTo, DefaultValueOf, Explain, SavePoint, RollbackTo
├── datatype.go           # DataTypeOf, string/int/float/time sizing rules
├── bytea.go              # Bytea: optional driver.Valuer + sql.Scanner for a bytea column value
├── migrator.go           # Migrator: generic reuse plus openGauss catalog/index/comment helpers
├── error_translator.go   # SQLSTATE → gorm.ErrDuplicatedKey / ErrForeignKeyViolated / ErrCheckConstraintViolated
├── version.go            # banner parse, ServerVersion recording, Dialector.ServerVersion()
├── options.go            # WithConn[T]: pinned-connection bridge for COPY/LISTEN/vector (M3, done)
├── doc.go                # package documentation
├── *_test.go             # offline unit and SQL-snapshot tests
├── docs/
│   ├── design.md         # this document
│   ├── development.md    # tasks, dependencies, acceptance status
│   └── compatibility.md  # feature × server version × compat mode matrix (M3)
├── cmd/gorm-ogtest/      # standalone acceptance runner with a JSON report (M3)
└── tests/integration/    # build tag `integration`, DSNs from the environment
```

**Tradeoff**: no `pkgmode`/`bmode` subpackages. The database compatibility mode is a server property that
the dialect neither needs nor may guess; splitting packages would duplicate `Initialize`, the Migrator and
every test without changing a single generated statement.

---

## 3. Config and entry points

```go
type Config struct {
    DSN  string        // driver DSN: keyword/value or URL; required unless Conn is set
    Conn gorm.ConnPool // external pool; mutually exclusive with DSN

    CompatibilityMode string // auto (or empty), A, B, C, PG or D; concrete = declared, empty/auto = detect (internal pool or *sql.DB) / unknown

    DefaultStringSize        uint // 0 → text
    DefaultDatetimePrecision *int // nil → 6 (openGauss TIMESTAMP/TIMESTAMPTZ max precision)
    DisableDatetimePrecision bool // emit timestamptz without a precision

    SkipInitializeWithVersion bool   // skip the version probe; version stays unknown
    ServerVersion             string // raw banner or "7.0.0"; avoids the probe for external pools

    // Internal state, filled by Initialize.
    version    serverVersion
    nowFuncSet bool
}

type Dialector struct {
    Config *Config
}
```

`Open(dsn string)` and `New(cfg Config)` perform **no** networking: they record configuration and let
`Initialize` return parsing and configuration errors, so `gorm.Open` reports failures the normal way.

```go
gorm.Open(opengauss.Open("host=127.0.0.1 port=5432 user=app password=secret dbname=app sslmode=disable"), &gorm.Config{})
gorm.Open(opengauss.New(opengauss.Config{DSN: dsn, DefaultStringSize: 255}), &gorm.Config{})
```

Rules:

1. **Exclusive inputs.** Exactly one of `DSN`, `Conn`. Both or neither is a configuration error returned
   from `Initialize`.
2. **Driver validation is not relaxed.** Unknown DSN parameters, invalid `sslmode`/`target_session_attrs`
   and missing credentials stay errors; the dialect adds no DSN keys and rewrites none.
3. **The mode is read or declared, never guessed.** A database's compatibility mode is a server property, so
   `Initialize` reads `datcompatibility` from `pg_database` when no concrete mode is declared. A concrete
   declaration comes from `Config.CompatibilityMode` or the driver's `compatibilityMode`/`compatibility_mode`
   DSN setting (driver v0.3.0; `auto` and empty mean detect, any other value is rejected locally); two
   different concrete declarations fail initialization, and a DSN declaration is inherited when the field is
   auto/empty, skipping the dialect's query. When the dialector owns the pool, its concrete declaration is
   passed to the driver connector so the driver validates it on physical connection open and its `CopyIn`
   and `Listener` helpers quote with the same mode. B, C and D reject `INSERT … ON CONFLICT` and need the
   MySQL upsert form (§5.6), so the builder is installed for those three modes and nowhere else, and only
   when the caller did not supply its own `ON CONFLICT` builder. B additionally rejects `RETURNING` on that
   statement, while C and D accept it but reject assigning a primary or unique key column. PG and A accept
   the PostgreSQL dialect this package emits. Mode-dependent semantics the dialect cannot emulate (A-mode
   empty-string-as-NULL, B-mode bare-`numeric` rounding) stay documented boundaries.
4. **External `Conn`.** Never modified, wrapped or closed by the dialect. Because the driver cannot be
   asked for metadata through an arbitrary `gorm.ConnPool`, the caller must supply `ServerVersion` or
   accept one `SELECT version()` probe (or skip probing and leave the version unknown).
5. **No `WithoutReturning`.** The driver has no `LastInsertId`, so dropping `RETURNING` would leave every
   generated key unpopulated. A proxy that strips `RETURNING` is unsupported, and the dialect says so
   instead of offering a switch that silently loses keys.
6. **Identifier length.** When the caller supplies no `NamingStrategy`, `Apply` installs
   `schema.NamingStrategy{IdentifierMaxLength: 63}` (openGauss, like PostgreSQL, truncates at
   `NAMEDATALEN`-1 = 63 bytes). A caller-supplied strategy is never mutated; a zero `IdentifierMaxLength`
   on a caller-supplied strategy is filled in, matching `gorm.io/driver/postgres`.
7. **`NowFunc`.** `Apply` only records whether the caller supplied one; `Initialize` installs
   microsecond truncation for callers that did not.

---

## 4. Initialize flow

```
Initialize(db)
 ├─ 1. Validate input exclusivity; reject both-empty and both-set
 ├─ 2. Build the candidate pool: ParseDSN → reconcile compatibilityMode (inherit the DSN declaration, reject
 │      conflicts) → NewConnectorFromConfig when the dialector overrides the driver mode, else NewConnector(DSN)
 │      → sql.OpenDB (no dialect-issued SQL yet)
 │      external Conn: use it as-is, never close it
 ├─ 3. Record the server version (§4.1) — fatal on an internal probe failure, tolerated when skipped
 ├─ 4. Install NowFunc (when the caller supplied none)
 ├─ 5. Register default callbacks, matching gorm.io/driver/postgres except that RETURNING is
 │      added to create only (§5.5):
 │      CreateClauses = [INSERT, VALUES, ON CONFLICT, RETURNING]
 │      UpdateClauses = [UPDATE, SET, FROM, WHERE]
 │      DeleteClauses = [DELETE, FROM, WHERE]
 ├─ 6. Register the B/C/D `ON CONFLICT` builder when the mode needs it and the caller supplied none;
 │      GORM's defaults are already PostgreSQL syntax for every other clause (§5.4–§5.6)
 ├─ 7. Attach the candidate pool to db.ConnPool only after every fallible step succeeded
 └─ 8. db.DB() works through the real *sql.DB; SavePointerDialectorInterface is implemented
```

### 4.1 Version probe and external pools

- **Internal pool**: borrow one `*sql.Conn` from the candidate pool and call
  `opengauss.DetectServerVersion(ctx, conn)`. The driver caches the parsed banner per physical session and
  refuses the probe inside a transaction, so it must run before any user transaction exists. One probe
  round trip is unavoidable: the driver exposes no free metadata accessor.
- **External pool**: an external `*sql.DB` works with the same call. Any other `gorm.ConnPool` (a
  `*sql.Tx`, a prepared-statement wrapper) cannot be asked for a driver connection and must not be probed
  through SQL: use `Config.ServerVersion` when set, otherwise record an unknown version. A `*sql.Tx`
  owner who wants a version supplies it in configuration.
- **`SkipInitializeWithVersion`** skips the probe only. An unknown version is recorded, not fatal, and
  no SQL form depends on it in this release (§9).
- A version probe failure is an `Initialize` error: startup never continues with silently unknown
  capabilities when the caller asked for them.

### 4.2 Resource ownership on failure

GORM v1.31.2 closes the pool it obtains through `db.DB()` when `Dialector.Initialize` fails. Therefore:

- Build the internal pool as a **local candidate** and attach it to `db.ConnPool` only after every
  fallible step succeeded; on failure close only pools the dialect created.
- If early attachment is unavoidable, clear `db.ConnPool` and `db.Statement.ConnPool` before returning the
  error, so GORM cannot close a caller-owned pool or a pool that owns an open transaction.
- Never close or detach an external `Conn`.
- Offline tests must prove through `gorm.Open` — not by calling `Initialize` directly — that a failed
  initialization leaves a caller-supplied pool and an open transaction usable.

---

## 5. Dialect behavior

| Aspect | Behavior |
| --- | --- |
| `Name()` | `"opengauss"` |
| `QuoteTo` | Double quotes in PG/A/C/D, backticks in B; a B-mode name containing a backtick is a `U&"..."` identifier (backslashes and double quotes doubled); embedded active quote characters are doubled, dotted segments are quoted individually (dots inside quotes stay in that identifier), segments already quoted with the active character pass through; identifiers are never uppercased |
| `BindVarTo` | `$n`, counters derived from `stmt.Vars` |
| `DefaultValueOf` | `DEFAULT` |
| `Explain` | `logger.ExplainSQL(sql, numericPlaceholder, '\'', vars...)` where `numericPlaceholder` matches `\$\d+` |
| LIMIT/OFFSET | Native `LIMIT n OFFSET m`; no override |
| Row locking | Native `FOR UPDATE` / `FOR SHARE` / `FOR KEY SHARE` with `NOWAIT`/`SKIP LOCKED`; no override |
| Savepoint | `SAVEPOINT <name>` / `ROLLBACK TO SAVEPOINT <name>`, quoted identifier |
| Create | GORM's `VALUES` builder + `RETURNING` clause from `CreateClauses` |
| Upsert | GORM's own `ON CONFLICT (...) DO UPDATE SET` / `DO NOTHING` builder |
| Update `FROM` | Listed, as in `gorm.io/driver/postgres`, so `UPDATE … FROM` is available when a caller adds `clause.From`; a plain update still renders `UPDATE … SET … WHERE` |

### 5.1 Identifiers

`QuoteTo` wraps each dotted segment in `"` in the PostgreSQL-shaped modes and in backticks in a
B-compatibility database, where a double-quoted token is a string literal. Embedded active quote
characters are doubled. B mode's backtick syntax cannot escape an embedded backtick, so a B-mode name
containing one is written as a `U&"..."` identifier (backslashes and double quotes inside it are doubled).
A segment already quoted with the mode's own quote character, or as a `U&"..."` identifier in B mode, is
left untouched so a caller's explicit SQL is not quoted twice; other quote characters are ordinary
identifier characters and are escaped. Dots inside a quoted segment belong to that identifier rather than
splitting it. Names are never uppercased: GORM's naming strategy produces lower-case snake_case, and
quoting makes the name exact while openGauss folds unquoted identifiers to lower case anyway.

The driver's own `CopyIn` and `Listener` helpers follow the same B-mode rule (v0.3.0; the `U&"..."` form
for a name containing a backtick since v0.3.1): a concrete
`compatibilityMode` declaration is used and validated on physical connection open; with `auto` they probe
`SHOW sql_compatibility` only when quoting needs it (a `Listener` once at its session open). When this
dialector owns the pool, a concrete `CompatibilityMode` is shared with the connector so both layers agree.
A mixed-case table and a reserved column name are covered by the integration suite, which passed in PG, A
and B (and C/D on v0.2.0).

### 5.2 Placeholders and `Explain`

The driver sends SQL text unchanged to the extended protocol's Parse message, so the dialect must emit
`$n` itself:

```go
func (d *Dialector) BindVarTo(writer clause.Writer, stmt *gorm.Statement, _ interface{}) {
    _ = writer.WriteByte('$')
    _, _ = writer.WriteString(strconv.Itoa(len(stmt.Vars)))
}
```

`stmt.Vars` is appended before `BindVarTo` is called, so the length is the 1-based placeholder number —
the same contract `gorm.io/driver/postgres` relies on. Two consequences:

- `?` must never reach the driver as a placeholder. It is GORM's template character only, and GORM
  replaces it through `AddVar` before the statement is sent.
- **A literal `?` operator collides with GORM's templating.** openGauss/PostgreSQL JSONB has `?`, `?|`
  and `?&` operators; a condition such as `Where("data ? ?", "k")` is rewritten into invalid SQL because
  GORM counts both characters as placeholders. Use the function form (`jsonb_exists(data, ?)`,
  `jsonb_exists_any(...)`) or a parameterless `gorm.Expr`; the README documents the workaround.
- `Explain` must resolve `$n`, not `?`: `logger.ExplainSQL` needs the numeric regexp, otherwise logged SQL
  shows the placeholder verbatim.

`PrepareStmt: true` works: the driver implements `ConnPrepareContext`, and prepared statements always use
the extended protocol (one statement each). GORM's own `?`-to-`$n` translation happens before Prepare, so
the prepared text is stable.

### 5.3 `DefaultValueOf`, `NowFunc` and savepoints

- `DefaultValueOf` returns `clause.Expr{SQL: "DEFAULT"}`; openGauss accepts `DEFAULT` inside `VALUES`.
- `NowFunc` is installed only when the caller supplied none and truncates to microseconds, matching the
  maximum `timestamp`/`timestamptz` precision (6). The driver sends `time.Time` as ISO text with its zone
  offset, so microseconds are the last digits that survive.
- `SavePoint`/`RollbackTo` implement `gorm.SavePointerDialectorInterface`, used by
  `db.Transaction` nesting; names are quoted identifiers.

### 5.4 Pagination and locking

No `ClauseBuilders` override is registered for `LIMIT` or `FOR`: openGauss accepts the PostgreSQL forms
GORM emits. `FOR SHARE` is a real shared lock here, so GORM's `clause.Locking{Strength: "SHARE"}` keeps its
meaning — unlike Oracle-mode targets, nothing is silently upgraded to `FOR UPDATE`. Live verification of
`FOR KEY SHARE` and `SKIP LOCKED` belongs to the integration suite, not to a rewrite.

### 5.5 Create, `RETURNING` and generated keys

GORM uses `RETURNING` when the dialect lists it in `CreateClauses`:

- `CreateClauses = [INSERT, VALUES, ON CONFLICT, RETURNING]`, exactly as `gorm.io/driver/postgres`.
- GORM adds `clause.Returning` with `Schema.FieldsWithDefaultDBValue`, executes through
  `ConnPool.QueryContext` and scans the returned row back into the model. Batch inserts keep input order.
- The driver's `LastInsertId` is a typed error, so there is nothing to fall back to: no `MAX(id)`
  inference, no write replay, no `WithoutReturning` switch (§3 rule 5).
- Associations work through the same callback ordering: a parent's generated key is populated before
  foreign-key and join-table writes.
- `Update`/`Delete` do **not** add `RETURNING` to their clause lists: this dialect exposes no
  `clause.Returning` contract for them, and adding it would change `RowsAffected` handling for no benefit.
  Enhancements are M3 at most.
- **B-compatibility boundary (verified live on 7.0.0, build 2397a86f):** the B server rejects `RETURNING`
  on any upsert. It rewrites `INSERT … ON CONFLICT … DO UPDATE` into `INSERT … ON DUPLICATE KEY UPDATE`
  internally and then refuses the clause with SQLSTATE `0A000` — "RETURNING clause is not yet supported
  whithin INSERT ON DUPLICATE KEY UPDATE statement" — so the standard spelling fails exactly like the MySQL
  one, and no syntax-level escape exists (both spellings are recorded by the live suite). The B-mode conflict
  builder therefore drops the `RETURNING` clause before it is built, which keeps the statement valid and
  makes GORM use the execute path, so `RowsAffected` stays correct. The unavoidable consequence is
  documented in §5.6: an upsert in a B database cannot read database-generated values back.

### 5.6 Upsert

GORM's `ON CONFLICT` builder already emits PostgreSQL syntax, including `(columns)` targets,
`TargetWhere`, `SET` assignments and `DO NOTHING`. That form is used in PG and A; B, C and D need the
MySQL form.

**B/C/D compatibility (verified live, 7.0.0 build 2397a86f):** B, C and D reject
`INSERT … ON CONFLICT` with SQLSTATE `0A000` (the message names `B_FORMAT`, `C_FORMAT` or `D_FORMAT`) and
accept MySQL's `ON DUPLICATE KEY UPDATE` instead. `Initialize` therefore installs a replacement builder
(`ClauseBuilders["ON CONFLICT"]`) when the database reports `B`, `C` or `D`. The translation is
deliberately narrow, because a half-rewritten conflict clause is worse than a rejected one:

- `Columns` (the conflict target) is accepted and ignored: `ON DUPLICATE KEY UPDATE` has no target, and the
  row is identified by the primary or unique key. This is the only silent acceptance, and it matches the
  MySQL statement's semantics rather than weakening them.
- A plain `excluded.<column>` value (including `clause.AssignmentColumns`) becomes `VALUES(<column>)`.
  `clause.Expr` values are rendered unchanged only when they do not reference `excluded`; an
  `excluded.<column>` reference inside raw expression SQL or an expression variable has no safe generic
  rewrite and returns `errUpsertExcludedReference` instead of emitting invalid `excluded` SQL.
- `DoNothing` becomes a self-assignment: B uses the primary key (`"id"="id"`), while C and D assign the
  first non-key column because they reject updating a key. A model with no non-key column fails closed.
  `INSERT IGNORE` cannot be produced from a clause builder because it changes the statement prefix.
- `UpdateAll` (what `Save` uses) and `DoUpdates` map directly, including expressions and `clause.Expr`
  values that do not reference `excluded`. C and D reject assigning a primary or unique key column, so
  `UpdateAll` drops those columns;
  an explicit `DoUpdates` assignment to one returns `errUpsertKeyUpdateUnsupported` instead of being
  silently dropped.
- `Where`, `TargetWhere` and `OnConstraint` have **no** MySQL equivalent, so the builder returns
  `errUpsertUnsupported` instead of dropping them. The statement is never sent.
- B drops `RETURNING`, because the server rejects the combination (§5.5). `Save` of rows that already
  carry their key is unaffected; an upsert that relies on a generated key leaves it unset. That is a
  server limitation, recorded in R15, not an emulation choice. Switching to the standard `ON CONFLICT`
  spelling does not help: the server rewrites it to the same statement before rejecting `RETURNING`, which
  the live suite records for both spellings. C and D keep `RETURNING` and return the generated key.

For PG and A the dialect registers no builder and **emits the statement and lets the server judge
it** rather than gating on the version banner: a rejected upsert fails before any row is written, and the
banner is a weak signal (`server_version` is a hard-coded `9.2.4`; forks such as MogDB report their own
product).

Application-side patterns for a B database, where an upsert cannot return a generated key:

- **Write, then read.** Execute the upsert (`OnConflict{UpdateAll}` or `DoUpdates`) and fetch the row again
  through a unique key. `Save` of rows that already carry their key is this pattern with the key known.
- **Update, then insert.** Run `Model(...).Where(...).Updates(...)` and call `Create` only when
  `RowsAffected == 0`. This keeps `RETURNING` for the insert and therefore populates the key, at the cost of
  one extra statement on an insert path.

Both are recorded in the README, because they are the only correct options: the server offers no statement
that both upserts and returns.

---

## 6. Data types

### 6.1 `DataTypeOf`

An explicit `gorm:"type:..."` tag always wins: the dialect returns it unchanged and never substitutes a
"safer" spelling.

| `schema.DataType` | SQL type |
| --- | --- |
| Bool | `boolean` |
| Int (8/16/32) | `smallint` / `integer` / `integer` |
| Int 64 | `bigint` |
| Uint (8/16/32) | `smallint` / `integer` / `bigint` (each fits the unsigned range) |
| Uint 64 | `numeric(20,0)`; an auto-increment key cannot be numeric → `bigserial`, capped at 2^63-1 |
| Auto-increment Int/Uint | `smallserial` / `serial` / `bigserial` by width |
| Float, `precision` set | `numeric(p,s)` when a scale is set, otherwise `numeric(p)` |
| Float otherwise (`float32` and `float64`) | `double precision` |
| String, `size > 0` | `varchar(n)` |
| String, `DefaultStringSize > 0` | `varchar(n)` |
| String otherwise | `text` |
| Time | `timestamptz(p)`, where `p` is the field `precision` tag, else `DefaultDatetimePrecision`, else 6; `timestamptz` without a precision when `DisableDatetimePrecision` is set |
| Bytes | `bytea` |
| Custom | the tag value verbatim |

Rationale for the non-obvious rows:

- **`numeric(20,0)` for `uint64`.** A signed 64-bit column silently loses the upper half of the range
  (values above 18446744073709551615-2^63). Exact 20-digit `numeric` keeps it; `database/sql` converts the
  driver's text value to `uint64` on scan.
- **`bigserial` for an auto-increment `uint64`.** openGauss identity/serial columns are integer-based;
  the key caps at 2^63-1 and the README says so. A non-identity `uint64` keeps all 20 digits.
- **`double precision` instead of the PostgreSQL driver's bare `decimal`.** openGauss documents that a
  bare `numeric` in a B-compatibility database is `decimal(10,0)` and rounds; mapping a Go `float64` to it
  would lose precision without any error. `real`/`double precision` are unambiguous in every mode.
- **`serial` family, not `IDENTITY`.** `serial` exists across openGauss releases and works with `RETURNING`; identity
  columns are listed as new in 7.0.0 LTS, so using them would exclude the earlier targets this project
  supports. This choice is revisited only if `serial` support regresses or a sequence-less path is required.
- **`timestamptz(p)` first.** The documented spelling is `TIMESTAMP[(p)] [WITH TIME ZONE]`; `timestamptz`
  is the PostgreSQL alias and is expected to be accepted (verify live, with `timestamp with time zone` as
  the fallback spelling). Timestamps are stored with a zone so a `time.Time` round trip is exact; a
  caller who needs wall-clock semantics uses `gorm:"type:timestamp(6)"`.

openGauss-specific types are reachable through the `type:` tag and stay text-valued (§6.2):
`nvarchar2(n)`, `raw(n)`, `blob`, `clob`, `number`, `int16`, `vector(n)`, `json`, `jsonb`, `uuid`.

An array type is the same passthrough: `gorm:"type:bigint[]"` or `gorm:"type:text[]"` is emitted
verbatim, and the driver's typed array value (`obdriver.Int64Array`, `StringArray`, …) supplies the bind
and scan format. Without the tag a named slice type has no column type, because GORM sets no `DataType`
for a slice kind, so the tag is required.

### 6.2 Value boundaries

- **`bytea` takes `[]byte` directly on driver v0.1.3.** A `[]byte` parameter is written in the `\x` hex
  form, so `Data []byte` with `gorm:"type:bytea"` stores the exact bytes. On v0.1.2 the same field was
  sent as text and failed with SQLSTATE `22021` for non-UTF-8 payloads.

  The dialect still ships one small type:

  ```go
  // Bytea is a []byte column value; Value() → `\x` + hex, Scan() accepts hex text and []byte.
  type Bytea []byte
  ```

  It is optional, not required: it keeps the nil/empty distinction explicit (a nil `Bytea` is NULL, an
  empty non-nil one is an empty `bytea`) and stays available to code written against the older driver.
  There is no pool-wide `[]byte` rewrite, because `[]byte` also carries JSON, UUID text and raw SQL
  fragments.
- **Exact decimals stay text.** `numeric`/`decimal`/`money` arrive as text; scanning into `float64` or
  `string` works through `database/sql`, but a value that must stay exact uses `string`, `sql.Scanner`, or
  a decimal type. The README states this instead of promising float fidelity.
- **Arrays use the driver's typed values.** `Int64Array`, `StringArray` (and the rest) bind and scan an
  array column; the `type:<elem>[]` tag supplies the DDL (§6.1).
- **JSON, UUID, intervals, enums, domains** are text; use `string`, `[]byte` (with a `type:jsonb`
  tag and the caveat above), `json.RawMessage`, or a caller scanner. The driver does not name user-defined,
  domain or enum types through `DatabaseTypeName`, and AutoMigrate never creates them.
- **Vectors** bind and scan as text (`'[1,2,3]'`, verified live on 7.0.0); `vector_types=auto` makes the
  driver name the OID for 6.x extension installs, and 7.x kernel types are named without a probe.
  `gorm:"type:vector(3)"` is a passthrough like any other tag, and a repeated `AutoMigrate` leaves the column
  alone.
- **A vector distance spelled `<=>` fails silently in a B database.** There `<=>` is MySQL's null-safe
  equality, so it returns `boolean` (`pg_typeof` = boolean; identical vectors give true, different vectors
  give false — both verified live). `ORDER BY embedding <=> $1` therefore sorts by a boolean and returns the
  wrong rows **without any error**, which is more dangerous than a rejection. Verified alternatives: `ORDER BY
  embedding <-> $1` (L2, distance 0 for an identical vector), `embedding <#> $1` (negative inner product:
  `[1,2,3]·[1,2,3]=14` comes back as `-14`, so order ascending for the largest inner product), and the
  function forms `l2_distance`, `cosine_distance`, `inner_product`, `vector_negative_inner_product`. All of
  them are pinned by a live test.
- **Time** needs no option: the driver decodes `date`/`timestamp`/`timestamptz` to `time.Time` and encodes
  parameters with a zone offset. There is no `ParseTime` setting to get wrong.
- **Empty string in an A-compatibility database equals NULL.** That is server semantics; the dialect does
  not emulate or mask it. Documented as a boundary in the README and the compatibility matrix.
- **`uint64` above `MaxInt64` is accepted by the driver.** `database/sql`'s default converter rejects such a
  value ("uint64 values with high bit set are not supported"); the driver's `driver.NamedValueChecker`
  (v0.1.2) converts a `uint64`/`uint` above `MaxInt64` into decimal text, which the server parses as
  `numeric`. The dialect therefore binds values untouched — `BindVarTo` used to perform that rewriting in
  v0.1.0 and no longer does — and the documented `uint64` → `numeric(20,0)` mapping is usable end to end
  (verified live with `18446744073709551615` on driver v0.1.2).
- **`hstore` is a tag-only type.** The driver's `hstore.Hstore` implements `sql.Scanner` and
   `driver.Valuer`; GORM assigns no column type to its map field, so a model declares
   `gorm:"type:hstore"`. `AutoMigrate` never creates the extension; the test skips when it is absent.
- **`NullTime` maps as a timestamp.** GORM infers `time.Time` from the value type's first field, so
   `NullTime` emits `timestamptz(6)` and scans NULL as an invalid value. No dialect branch is needed.
- **Infinity timestamps are opt-in.** Without `EnableInfinityTs` the driver returns `infinity`/
   `-infinity` as text; with it, a `time.Time` field round-trips the configured sentinel values.
- **`time`/`timetz` stay text-valued.** They are reachable with an explicit `type:` tag. The Migrator
   normalizes `time with time zone` to `timetz` and `time without time zone` to `time`, so a repeated
   `AutoMigrate` does not rewrite the column.
- **A negative numeric scale is preserved.** A `precision`/`scale` tag with a negative scale emits
   `numeric(p,-s)`, matching A-mode `numeric(10,-2)` metadata reported by driver v0.2.0.

---

## 7. Migrator

The Migrator embeds `migrator.Migrator` and reuses it where the generic implementation is already
PostgreSQL-shaped. The generic implementation is MySQL-shaped in exactly the places the
`gorm.io/driver/postgres` migrator overrides, so the same overrides apply here — written against verified
openGauss catalogs, not copied blindly.

| Kept from the generic migrator | Why it fits |
| --- | --- |
| `CreateConstraint`, `DropConstraint`, `CreateIndex`, `MigrateColumnUnique`, `AutoMigrate` diffing | driven by `ColumnTypes` + this dialect's `DataTypeOf` |
| `DropColumn`, `RenameColumn` | standard `ALTER TABLE … DROP/RENAME COLUMN` syntax; neither is overridden (and neither is in the recorded live suite yet) |

| Overridden | Why |
| --- | --- |
| `CurrentDatabase` | the generic implementation runs MySQL's `SELECT DATABASE()`; catalog filters need `current_schema()` |
| `HasTable`, `GetTables` | `information_schema.tables` with `table_type = 'BASE TABLE'`; an explicit `schema.table` filters its own schema, an unqualified model uses `current_schema()` |
| `HasColumn`, `HasConstraint` | `information_schema.columns` / `table_constraints`; both apply the same explicit-schema filter and resolve Go field names |
| `HasIndex` | `pg_indexes`, because `information_schema.statistics` does not exist on PostgreSQL-wire catalogs; explicit schemas filter `schemaname` |
| `GetIndexes` | `pg_index`/`pg_class`/`pg_attribute`; the generic implementation reports "not supported"; explicit schemas filter `nspname` |
| `DropIndex`, `RenameIndex` | the generic forms are MySQL's `DROP INDEX name ON table` and `ALTER TABLE … RENAME INDEX`; an explicit schema qualifies the index in PostgreSQL's two-part form |
| `TableType` | the generic implementation reports "not supported" |
| `ColumnTypes` | the generic implementation only exposes driver metadata: **no nullability, default, primary key, unique or comment**, and the driver reports unknown nullability by design. The override reads `information_schema.columns` (name, nullability, length, precision, scale, datetime precision, default, identity) plus `format_type(atttypid, atttypmod)` for the full type spelling and `pg_description` for comments, then merges `table_constraints`/`key_column_usage` for the primary-key and single-column unique flags. `DatabaseTypeName()` is the base type without modifiers; `ColumnType()` keeps the full `format_type` spelling |
| `CreateTable` / `AddColumn` | comments are separate DDL: openGauss has no inline column comment, so the override emits `COMMENT ON COLUMN schema.table.column IS …` after the table/column exists. The table is the model's explicit table if it has one; fields with `-:migration` are skipped |
| `MigrateColumn` | compares the declared type (including explicit `type:` tag spellings) with the full live type through one canonical form: aliases such as `int4`/`integer`, `decimal(n,s)`/`numeric(n,s)` and long time-zone spellings compare equal, `numeric(p)` equals `numeric(p,0)`, and length/precision/scale changes are still detected. Primary keys are skipped as in the PostgreSQL driver, so a `serial` key is never rewritten. When the types are equivalent GORM's generic diff handles nullability, defaults and comments through a view of the declared spelling; when they differ the override calls `AlterColumn` directly. Comments are synced separately by `COMMENT ON COLUMN` and only when changed. Catalog reads go through a `queryRaw` helper that temporarily leaves `DryRun`, so a dry-run `AutoMigrate` can log the DDL it would run |
| `AlterColumn` | the generic form emits `ALTER COLUMN … TYPE` without a cast, which openGauss rejects when a conversion is needed. The override compares canonical type names, emits `TYPE … USING col::type`, maps a serial type to its integer base (a serial is not an ALTER target), updates nullability and defaults, and renders defaults as literals because DDL cannot take bind parameters. `default:(-)` means no managed default: the live default is dropped or left alone, never rendered as `SET DEFAULT (-)` |

Additional rules:

- `CreateIndexAfterCreateTable: true`: openGauss, like PostgreSQL, has no inline `INDEX` clause inside
  `CREATE TABLE`, so indexes are emitted after the table.
- **Explicit schemas are honored everywhere.** A model whose `TableName()` returns `schema.table`
  reaches the migrator as `stmt.Table = table` with `stmt.Schema.Table` still qualified; catalog
  queries, comments and index DDL resolve the schema from that or from a string table name, while an
  unqualified model keeps `current_schema()` / search-path resolution.
- **Catalog assumptions must be verified, not assumed.** openGauss carries a PostgreSQL 9.2-compatible
  catalog in front of newer syntax: the PostgreSQL driver's own `ColumnTypes` query selects
  `identity_increment`, a PG 10+ column that is expected to be absent here, so this dialect does not
  select it and detects auto-increment through a `nextval(...)` default instead. `CREATE INDEX
  IF NOT EXISTS` (PG 9.5+) and `ALTER TABLE … ADD COLUMN IF NOT EXISTS` are likewise verification items,
  not assumptions. Anything the server rejects gets an explicit flag or a different DDL form, never a
  relaxed test.
- `MigrateColumn` must be idempotent: the acceptance test runs `AutoMigrate` twice and asserts the second
  run emits no `ALTER` (the failure mode the sibling KingbaseES project hit live). The offline suite
  additionally pins explicit type-tag aliases, changed precision/scale, long time-zone tags with a
  `CURRENT_TIMESTAMP` default, `default:(-)`, ignored migration fields and dry-run introspection.
- AutoMigrate never creates named types, extensions or arrays.
- **Boolean literal defaults cannot be compared.** Verified live: `pg_get_expr` and
  `information_schema.columns.column_default` record `DEFAULT true`, `DEFAULT false` and `DEFAULT 'true'`
  all as the text `false`, while the server applies the correct value at insert time. The dialect therefore
  reports the declared default for a boolean column whose live default is that unresolved literal, so
  AutoMigrate neither churns nor silently drops it. A genuine change of a boolean default is not detected
  automatically; that is recorded as R16 and reported upstream.

---

## 8. Error translation

`Translate(err)` uses `errors.As` for `*opengauss.Error` and maps `Code` (SQLSTATE):

| SQLSTATE | GORM error |
| --- | --- |
| `23505` unique violation | `gorm.ErrDuplicatedKey` |
| `23503` foreign key violation | `gorm.ErrForeignKeyViolated` |
| `23514` check violation | `gorm.ErrCheckConstraintViolated` |

Rules:

- Unmatched errors and non-driver errors are returned unchanged; no message-text matching.
- `23502` (not-null violation) has no GORM sentinel and stays a driver error with its SQLSTATE.
- A lost `COMMIT` answer is **not** distinguishable in the driver's current surface, so nothing is
  rewritten into a retry-friendly error and the dialect never retries. The README states that a failed
  commit has an unknown outcome.
- Translation is opt-in through `gorm.Config{TranslateError: true}`, as GORM requires.

---

## 9. Version recording and capability gating

`version.go` records the server version for diagnostics and exposes it:

```go
func (d *Dialector) ServerVersion() string // parsed product version, e.g. "7.0.0"; "" when unknown
```

Rules:

- Internal pools use `DetectServerVersion`; external pools use `Config.ServerVersion` or one `SELECT
  version()` probe (§4.1).
- The banner parser tolerates a missing component, a release suffix (`-RC1`) and a build hash; a banner
  without a product word keeps its raw text and an unknown version.
- **No SQL form is gated on the version in this release.** The two documented version-dependent forms are
  `INSERT … ON CONFLICT` (7.0.0 LTS) and `IDENTITY` columns (7.0.0 LTS); the dialect avoids identity
  entirely (§6.1) and lets the server reject an unsupported upsert before DML (§5.6). A gate may only be
  added with a live acceptance record that proves the older target fails and that the gate does not block
  a target where the statement works.
- A version parse failure is recorded, never fatal.

---

## 10. Driver extensions outside the Dialector

`options.go` provides one helper; it wraps nothing and re-exports nothing:

```go
// WithConn reuses the current *sql.Conn, or borrows one from a plain pool and returns it.
// It rejects transaction contexts, whose owner must pass the *sql.Tx instead.
func WithConn[T any](db *gorm.DB, fn func(ctx context.Context, conn *sql.Conn) (T, error)) (T, error)
```

- Documented examples instead of wrappers: `CopyIn`/`CopyInWithOptions` for bulk loads, `COPY … TO
  STDOUT` through `QueryContext`, `NewListener` for LISTEN/NOTIFY, `DetectServerVersion`/
  `DetectVectorTypes`/`DetectCapabilities` for per-session diagnostics, `ExecuteMultiSearch` for vector
  search.
- The v0.2.0 logical-replication helpers (`CreateLogicalSlot`, `DropLogicalSlot`, `ReadLogicalChanges`,
  `PeekLogicalChanges`) take a `*sql.DB`, so they are called through `db.DB()`, not `WithConn`. They are
  not wrapped by the dialect.
- `QuoteIdentifier`/`QuoteLiteral` are driver helpers; the Migrator uses `QuoteLiteral` for
  `COMMENT ON COLUMN` so a comment containing a quote or backslash is a safe E-string.
- Inside a transaction the caller passes the current `*sql.Tx`; borrowing a second connection would escape
  the transaction boundary. `WithConn` refuses that case rather than silently doing it.
- A COPY statement, cursor or listener belongs to the connection or transaction that created it and must
  not outlive it.
- The pool comes from `db.Statement.ConnPool`: GORM's `PrepareStmt` wrapper (`*gorm.PreparedStmtDB`) is
  unwrapped to the underlying pool; a `*sql.Conn` is used as-is and never closed, a `*sql.DB` lends one
  connection that is returned before `WithConn` returns, a `*sql.Tx` or prepared transaction
  (`*gorm.PreparedStmtTX`) is refused with `errWithConnTx`, and any other `gorm.ConnPool` is refused with
  `errWithConnNoPool`.
- This is M3: no GORM statement depends on it, and it is not a plugin.

---

## 11. Test strategy

1. **Offline unit tests, no server.** `QuoteTo`, `BindVarTo` (`$n` counter, monotonic across `AddVar`),
   `Explain` (numeric placeholders rendered), `DefaultValueOf`, `DataTypeOf` per row of §6.1, `Bytea`
   round trip (hex, escape text, invalid input), SQLSTATE translation, banner parsing, and `Apply`
   behaviour (naming strategy and `NowFunc` untouched when supplied).
   The catalog mapping behind `ColumnTypes` is driven by scripted rows, and a scripted `database/sql`
   driver covers the paths that need a real `*sql.DB`: the startup probe issuing exactly one
   compatibility query, a skipped probe issuing none, a failed probe leaving the caller's pool usable,
   and `WithConn` borrowing, reusing, refusing a transaction and honouring a cancelled context.
   Compatibility-mode declaration tests cover the canonical spellings (including `auto`), DSN inheritance
   and the `compatibility_mode` alias, conflicting declarations, rejection of unsupported configured, DSN
   and server-reported values, and override propagation into the driver `Config`.
   The same driver answers the Migrator's catalog queries, so every helper — `HasTable` through
   `AlterColumn` — runs offline and its generated SQL is asserted.
2. **SQL and execution snapshots.** DryRun SQL for insert/select/update/delete, batch insert, upsert with
   `Columns`/`UpdateAll`/`DoNothing`, locking, pagination, array columns, and AutoMigrate DDL, compared
   against the `gorm.io/driver/postgres` baseline where the dialects must agree. A recording
   `gorm.ConnPool` captures what AutoMigrate and Create would send without a database.
3. **Failure paths through `gorm.Open`.** Version-probe failure and connector failure must leave a
   caller-supplied pool and an open transaction usable; GORM closes `db.DB()` on failure, so this is
   tested through the public entry point, not by calling `Initialize` directly.
4. **Integration tests**, build tag `integration`, DSN from `OPENGAUSS_DSN`:
   CRUD, associations, transactions and savepoints, `AutoMigrate` then a second `AutoMigrate` with no
   `ALTER`, generated keys (single, batch, `Save(&slice)`), upsert (update/do-nothing), pagination,
   locking, type round trips (`uint64` boundary, `Bytea` with NUL and `0xff`, `numeric` into `float64` and
   `string`, `jsonb`, `vector` text), and error translation. Functions are named `TestOpenGauss…` so
   `-run OpenGauss` selects them.
   The v0.2.0 additions are integration cases too: `[]byte` without `Bytea`, arrays, `hstore`,
   `NullTime`, prepared binary results with GORM `PrepareStmt`, `WithConn` capability discovery, logical
   replication helpers through `db.DB()`, and a mixed-case/reserved-name table. The current live suite
   also covers declared-mode connections (both DSN spellings, `Config.CompatibilityMode` override,
   conflict rejection, declared-mode `CopyIn`), live foreign-key/check error translation (SQLSTATE
   `23503`/`23514`), column rename/drop and changed column comments.
5. **Live acceptance is explicit and local.** CI compiles the integration suite only
   (`go test -tags=integration ./... -run '^$'`). A missing DSN is a **skip**, never a pass; a `-run`
   filter that matches nothing exits 0 and is never acceptance. Each completed integration task records
   the server build, the database compatibility mode and the pass/fail/skip counts.

---

## 12. CI/CD, lint and repository hygiene

Aligned with the GORM/driver workflow shape; this repository keeps its own copy of the workflow files:

| Workflow | Trigger | Content |
| --- | --- | --- |
| `ci.yml` | push to `master`/`main`/`develop` and tags `v*`, PR, manual | Linux test job (`go mod verify`, `go build ./...`, `go test ./...` offline, root-package coverage floor 93% with artifact, integration-suite compile); platform job on Linux arm64/Windows/macOS (build, vet, unit tests); lint (gofmt, `go mod tidy -diff`, actionlint, golangci-lint); Linux race job; five-target CGO-disabled cross-build; tag-only release job gated on all five jobs |
| `codeql.yml` | push to `master`/`main`/`develop` and tags `v*`, PR, weekly cron, manual | Go analysis with `build-mode: manual` |
| `release.yml` | `workflow_call` from the `ci.yml` release job | changelog from `git log`, prerelease classification, GitHub release; no duplicate tests or builds |
| `dependabot.yml` | weekly | grouped `github-actions` and `gomod` updates |

Rules:

- The module declares `go 1.27.0`; CI runs a `1.27.x` toolchain with `GOTOOLCHAIN: local`, matching the
  driver's minimum and `golangci-lint` v2.14.0's requirement.
- Unit tests run over `./...`; coverage is measured on the library root package (`.`) so the live
  acceptance runner in `cmd/` does not dilute the denominator.
- A tag release is created only after test, platform, lint, race and build all pass. Prerelease tags
  (`rc`, `alpha`, `beta`, `pre`, `dev`, `snapshot`, `nightly`) are published as prereleases and are
  not marked latest.
- Lint job: `gofmt -l` over `git ls-files '*.go'`, `go mod tidy -diff`, `actionlint` (pinned), and
  `golangci-lint` v2.14.0 with `--build-tags=integration` so the integration suite is linted too.
- `.golangci.yml`: `version: "2"`, `timeout: 10m`, linters `errcheck`, `govet`, `ineffassign`,
  `staticcheck`, `unused`, `misspell`, `revive`, `unconvert`, `unparam`, `goconst`, `gocyclo`; per-file
  exclusions for `_test.go` on `goconst` and `unparam`, because table-driven tests repeat SQL spellings
  and helpers keep general signatures on purpose.
- `.gitignore`: binaries/`dist`/`bin`, test binaries, coverage output, `vendor/`, `go.work`, IDE and OS
  files, temporary files, agent session directories, and local acceptance artifacts
  (`gorm-ogtest-report.json`, `tests/acceptance/*.local.json`, `tests/integration/*.local.env`).
- `.gitattributes`: `* text=auto eol=lf` plus explicit LF for `.gitignore`, `.gitattributes` and
  `.golangci.yml`, so a Windows checkout with `core.autocrlf=true` cannot make `gofmt -l` disagree with
  Linux CI.
- CI never needs a database. A release is cut only from a commit whose offline suite and live 7.0.0
  acceptance record are green. For this release the scope is openGauss 7.0.0 with compatibility modes
  A/B/C/PG/D, GORM v1.31.2 and Go 1.27.0; openGauss 6.x/5.x are not claimed.

---

## 13. Milestones

| Phase | Scope | Acceptance |
| --- | --- | --- |
| **M0** | Repository skeleton: module, README, CI/CD, lint, gitignore/gitattributes, docs, license | `go build ./...`, `go vet ./...`, `go mod tidy -diff` and `gofmt -l` clean; workflows present and lint-clean; docs reviewed |
| **M1** | **Fully usable dialect on openGauss 7.x**: Config/entry points, `Initialize`, version probe, quoting, `$n` placeholders, types, `Bytea`, `RETURNING` create, Migrator, error translation | Offline units and snapshots pass; live 7.x CRUD/associations/transactions/savepoints/AutoMigrate/generated keys/upsert/pagination/type round trips pass, with the build and compat mode recorded |
| **Deferred** | openGauss 6.x/5.x server-version matrix (no server available; out of scope for this release) | Not claimed |
| **M3** | Extension bridge (`WithConn`, done), acceptance runner with a JSON report, `docs/compatibility.md` | Examples compile and run live; matrix published with no unverified `✅` |

---

## 14. Risks and open questions

| # | Risk/question | Mitigation |
| --- | --- | --- |
| R1 | **Resolved in driver v0.1.3:** a `[]byte` parameter is a `bytea` value in the `\x` hex form, so a plain `[]byte` field works | A live test pins the raw and UTF-8 round trips with no wrapper; `Bytea` stays available for code written against v0.1.2 and for the explicit nil/empty distinction (§6.2) |
| R2 | `ON CONFLICT` is documented from 7.0.0 LTS and is rejected in B, C and D databases live | B/C/D databases get a verified `ON DUPLICATE KEY UPDATE` builder (§5.6) with a fail-closed path for shapes MySQL cannot express; PG and A emit the statement and surface the server SQLSTATE (a pre-DML failure); never gate on a banner that is best-effort |
| R3 | No `LastInsertId` | `RETURNING` only; no `MAX(id)`, no replay, no switch that silently drops keys |
| R4 | Driver metadata reports internal type names; the migrator would emit a spurious `ALTER` on every second `AutoMigrate` | Alias-normalized column view, primary keys skipped, and an integration test that runs `AutoMigrate` twice (§7) |
| R5 | openGauss' PostgreSQL 9.2-era catalog may lack PG 10+ columns and syntax used by the PostgreSQL driver (`identity_increment`, `CREATE INDEX IF NOT EXISTS`) | Select only verified columns, detect serial through `nextval(...)`, verify each DDL form live, keep a fallback spelling per rejected form |
| R6 | The driver reports unknown nullability | Read nullability from `information_schema.columns`; never infer it from driver metadata |
| R7 | Exact decimals, JSON, UUID, arrays and vectors arrive as text | Document `string`/`Scanner`/`json.RawMessage` usage; test `float64`, `string` and `uint64` scan paths |
| R8 | Database compatibility modes change server semantics (A: empty string is NULL; B: bare `numeric` rounds; B/C/D: `ON CONFLICT` rejected; B/C/D upsert key rules) | Treat modes as a server property: map Go floats without a declared precision to `double precision`, document the rest, and verify each mode live. All five modes are supported and live-verified on 7.0.0; openGauss 6.x/5.x are not verified in this release |
| R9 | Identifier folding and the 63-byte limit | Always quote; install `IdentifierMaxLength: 63` when the caller supplied no naming strategy |
| R10 | GORM closes `db.DB()` when `Initialize` fails, and also when its automatic ping fails | Attach the pool last and close only owned pools; test caller-pool usability through `gorm.Open`. GORM's own ping-failure close still applies to an external pool, so the README tells shared-pool callers to use `DisableAutomaticPing: true` when they own connectivity |
| R11 | `sslmode` defaults to `prefer`; a plaintext-only listener fails to connect | Quick start always passes `sslmode`; README explains the default and the no-downgrade rule |
| R12 | The driver is pre-1.0 and its API may change | Pin the version, depend only on `NewConnector`/`NewConnectorFromConfig`/`ParseDSN`/`DetectServerVersion`/`Error`/`ServerVersion`, `CompatibilityMode` and the driver helpers this dialect documents, and re-run the offline and live 7.0.0 suites on every upgrade. The current dependency baseline is driver v0.4.0 with GORM v1.31.2; the last recorded live run was on v0.3.0 |
| R13 | A lost `COMMIT` answer has an unknown outcome | Never retried; documented; error translation returns the driver error unchanged |
| R14 | Users expect dolphin, CE, logical replication or oGRAC support | Named explicitly as non-goals (§1.3); no partial or guessed support |
| R15 | A B-compatibility database rejects `RETURNING` on **any** upsert (SQLSTATE `0A000`, live for both `ON DUPLICATE KEY UPDATE` and `ON CONFLICT`, which the server rewrites internally) | The B-mode conflict builder drops `RETURNING` (§5.5); the dialect reads back no generated value for an upsert, `RowsAffected` stays correct, and `Save` of rows that carry their key is unaffected. There is no syntax-level workaround; §5.6 records the only two correct application patterns (write-then-read, update-then-insert). Reported upstream, not emulated |
| R16 | A boolean literal column default is recorded as the text `false` whatever its value (live, `pg_get_expr` and `column_default`) | Report the declared default for that unresolved literal (§7) so AutoMigrate is stable; a real default change on a boolean column needs manual DDL. Reported upstream |
| R17 | `database/sql`'s default converter rejects a `uint64` above `MaxInt64` | **Resolved in driver v0.1.2**: a `driver.NamedValueChecker` on the connection and the statement sends that value as decimal text (§6.2); the `18446744073709551615` boundary is covered by the live suite |
| R18 | In a B database `<=>` is MySQL's null-safe equality, so a vector cosine distance written that way returns a boolean and sorts silently wrong | Document the verified alternatives (`<->`, `<#>`, the four distance functions) in §6.2 and the README, and pin every one of them with a live test that also proves `<=>` returns boolean there |

---

## 15. Open decisions

| # | Decision | Default taken here |
| --- | --- | --- |
| D1 | Module path and package name | `github.com/cocosip/gorm-opengauss`, package `opengauss`, matching the driver and the sibling projects |
| D2 | License | MIT, matching `gorm-oceanbase` |
| D3 | Minimum Go version | `1.27.0`, the driver's baseline |
| D4 | Structured driver configuration (`Config.DSNConfig`) | Not added as a dialector field: `NewConnectorFromConfig` builds a `Connector` from the driver's `Config`, so a caller who needs structured settings — including v0.2.0 `Logger`, `NoticeHandler` and `PreparedBinaryResults`, or the v0.3.0 `CompatibilityMode` — passes `sql.OpenDB(connector)` through `Conn`. The dialector keeps one input shape (`DSN` or `Conn`) instead of mirroring the driver's config surface; with a DSN, a concrete `Config.CompatibilityMode` is passed to the connector it owns, while an external pool must configure the driver side itself |
| D5 | Integration DSN variable names | `OPENGAUSS_DSN` for the default target; the acceptance runner also reads `OPENGAUSS_BCOMPAT_DSN`/`OPENGAUSS_CCOMPAT_DSN`/`OPENGAUSS_DCOMPAT_DSN` for the compatibility targets and an optional `OPENGAUSS_LEGACY_DSN` (not verified in this release) |
| D6 | Auto-increment DDL | `serial` family; revisited only if live evidence shows a regression or a sequence-less path is required |
