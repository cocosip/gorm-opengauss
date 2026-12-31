# gorm-opengauss

An openGauss dialector for [GORM](https://gorm.io), built on
[go-opengauss](https://github.com/cocosip/go-opengauss) (the `database/sql` driver for the native openGauss
wire protocol).

> **Status: v0.5.0 — release-ready for openGauss 7.0.0 on the driver v0.5.0 baseline.** 110 offline tests pass
> with no database (94.4% root-package statement coverage). GORM is v1.31.2 and the module language version is
> `go 1.27.0`. v0.5.0 is a dependency maintenance release: it moves the driver to v0.5.0, which exports
> `Config.Passfile` and `Config.SSLPassword` and fixes MD5-SHA256 (authentication request 11) against
> openGauss 7.0.0; no dialect code changed and no driver API used here changed. The 33-test live suite was
> recorded on openGauss 7.0.0 (build 2397a86f) with driver v0.3.0 and GORM
> v1.31.2 on 2026-12-17, run as `SYSADMIN` (`ogadmin`) over `sslmode=require`, in PG (`appdb`), A
> (`appdb_a`), B (`appdb_b`), C (`appdb_c`) and D (`appdb_d`): 31 pass / 2 skip in PG, A, C and D, 32 pass /
> 1 skip in B. The skips are the B-only boundary case on non-B modes and the listener case while the
> server's thread pool is on; the listener case passed separately in all five databases with the thread pool
> temporarily off and restored afterwards. The logical-replication case passed in all five as SYSADMIN.
> Compatibility-mode declaration, foreign-key/check error translation, column rename/drop and changed column
> comments are covered live too. The live matrix was not re-run for driver v0.4.0 or v0.5.0; the per-mode
> matrix is in [docs/compatibility.md](docs/compatibility.md) and release history is in
> [docs/changelog.md](docs/changelog.md). openGauss 6.x/5.x are not verified in this release (no servers
> available; deferred).

## Requirements

| Item | Baseline |
| --- | --- |
| Go | module `go 1.27.0` |
| GORM | `gorm.io/gorm` v1.31.2 (verified; older versions are not targeted) |
| Driver | `github.com/cocosip/go-opengauss` v0.5.0 |
| Server | openGauss 7.x verified (7.0.0); 6.x/5.x are not verified in this release (deferred) |
| CGO | Not required; both the driver and this dialector are pure Go |

All five database compatibility modes — **A, B, C, PG and D** — are supported. On openGauss 7.0.0 each
was exercised live in the recorded run: B/C/D upserts automatically use `ON DUPLICATE KEY UPDATE`, and
identifier quoting follows the mode (backticks in B, double quotes in PG/A/C/D).

```sh
go get github.com/cocosip/gorm-opengauss
```

The module verifies against `sum.golang.org`. A version published minutes ago can still 404 from a proxy's
sumdb mirror — goproxy.cn answers `temporarily unavailable` while it backfills — even though the checksum
line is already in `sum.golang.org`; retrying is the fix. If you need to inspect or pre-validate a DSN
before a pool exists, the driver exports `opengauss.ParseDSN(dsn) (*Config, error)`.

## Quick start

```go
package main

import (
	"log"
	"time"

	"github.com/cocosip/gorm-opengauss"
	"gorm.io/gorm"
)

type User struct {
	ID        uint64
	Name      string `gorm:"size:50;not null;uniqueIndex"`
	Balance   int64  `gorm:"not null;default:0"`
	Payload   opengauss.Bytea `gorm:"type:bytea"`
	CreatedAt time.Time
}

func main() {
	dsn := "host=127.0.0.1 port=5432 user=app password=secret dbname=app sslmode=disable"

	db, err := gorm.Open(opengauss.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		log.Fatal(err)
	}
	if err := db.AutoMigrate(&User{}); err != nil {
		log.Fatal(err)
	}

	user := User{Name: "alice", Payload: opengauss.Bytea{0x00, 0xff}}
	if err := db.Create(&user).Error; err != nil {
		log.Fatal(err)
	}
	log.Printf("created user %d", user.ID) // populated from INSERT ... RETURNING
}
```

`sslmode` is passed explicitly on purpose: the driver defaults to `prefer`, and the dialector never changes
the caller's transport policy. DSN parameters are the driver's own; unknown keys are rejected by the driver,
not silently ignored here.

## Configuration

```go
dialector := opengauss.New(opengauss.Config{
	DSN:                      dsn,
	DefaultStringSize:        255,
	DefaultDatetimePrecision: func() *int { p := 3; return &p }(),
})
db, err := gorm.Open(dialector, &gorm.Config{})
```

| Field | Meaning |
| --- | --- |
| `DSN` | Driver DSN (keyword/value or URL). Exactly one of `DSN` and `Conn` is required |
| `Conn` | Existing `gorm.ConnPool`. Never closed, wrapped or modified by the dialector |
| `CompatibilityMode` | `auto` (or empty), `A`, `B`, `C`, `PG` or `D`, case-insensitive. Empty/`auto` means "detect" for an internal pool or an `*sql.DB`; for any other pool it means unknown. A concrete value is declared to the driver when the dialector owns the pool |
| `DefaultStringSize` | Column length for strings without a `size` tag. `0` emits `text` |
| `DefaultDatetimePrecision` | Timestamp fractional precision; `nil` means microseconds (6) |
| `DisableDatetimePrecision` | Emit `timestamptz` without a precision |
| `SkipInitializeWithVersion` | Skip the startup probe entirely: no version read and no compatibility-mode read; a mode declared through `CompatibilityMode` or the DSN is still recorded |
| `ServerVersion` | Supply the release (`"7.0.0"` or a full banner) instead of reading it |

`Open` and `New` perform no networking: configuration and DSN errors surface from `gorm.Open` like any other
initialization error.

## Server version and compatibility mode

The dialector reads the release and the database compatibility mode at startup and exposes them for
diagnostics:

```go
dialector := opengauss.Open(dsn).(*opengauss.Dialector)
// after gorm.Open
dialector.ServerVersion()     // "7.0.0", or "" when not read
dialector.CompatibilityMode() // "B", or "" when unknown
```

The mode matters because **B, C and D databases reject `INSERT … ON CONFLICT`** with SQLSTATE `0A000`.
In those modes the dialector emits MySQL's `ON DUPLICATE KEY UPDATE` instead (see [Upsert](#upsert)).
PG and A use the standard `ON CONFLICT` form; an unknown mode also uses the standard form.

B also rejects `RETURNING` on the MySQL upsert form, so its upsert cannot read back generated values.
C and D accept `RETURNING` there and can read them back, but reject updating a primary or unique key
column; the dialector filters those columns out of `UpdateAll` and fails closed on an explicit
assignment to one.

Reading the mode is a server round trip. With `SkipInitializeWithVersion: true`, or when `Conn` is not an
`*sql.DB` (for example a transaction), pass `CompatibilityMode`/`ServerVersion` yourself if you need the
B/C/D behavior — otherwise upserts are sent in the standard form and the server rejects them loudly.

Driver v0.3.0 also lets the mode be **declared** instead of detected: the driver `Config.CompatibilityMode`
field, or the DSN `compatibilityMode` setting with `compatibility_mode` as its only alias (`auto`, `A`, `B`,
`C`, `PG`, `D`; values are case-insensitive). The dialector follows the same rules:

- `opengauss.Open(dsn)` and `opengauss.New(Config{DSN: dsn})` inherit a concrete DSN declaration. The
  `datcompatibility` query is skipped, `Dialector.CompatibilityMode()` reports the declared mode even with
  `SkipInitializeWithVersion: true`, and the B/C/D upsert builder and quoting rules are selected from it.
- `Config.CompatibilityMode` accepts the same spellings. `auto` and empty both mean "detect". A concrete
  value wins over a DSN left at `auto`/omitted and is passed to the driver connector, so GORM-generated SQL,
  `CopyIn` and `Listener` all use and validate the same mode. Two different concrete declarations (field
  vs DSN) are rejected by `gorm.Open`.
- The driver checks a concrete declaration against `SHOW sql_compatibility` when a physical connection
  opens; an empty or mismatched server report is an error. Passing a concrete declaration therefore also
  validates the mode before a `CopyIn` transaction begins, instead of letting an auto-mode probe fail
  inside that transaction.
- With an external `Conn`, the dialector cannot see or change the driver's `Config`. If you build the pool
  with `NewConnectorFromConfig`, set `obdriver.Config.CompatibilityMode` (or put the key in the DSN) there
  as well; `Config.CompatibilityMode` on this dialector only controls the SQL GORM generates.

## Identifiers

Every identifier is quoted, so `UserProfile` styled names, reserved words and mixed case all work. The
PG, A, C and D modes use double quotes; a B-compatibility database uses backticks, because it reads a
double-quoted token as a string literal. A B-mode name that contains a backtick uses a `U&"..."` identifier
instead, because backtick quoting cannot escape an embedded backtick; backslashes and double quotes inside
it are doubled. GORM's naming strategy turns `UserProfile` into the table `user_profiles` and the column
`user_profile`; because the identifier is quoted, the generated name is used exactly as written. A segment
already quoted with the mode's own quote character (double quotes in PG/A/C/D, backticks in B) is
preserved rather than quoted twice; other quote characters are treated as ordinary characters and escaped.
A dot inside a quoted segment stays part of that identifier.

openGauss truncates identifiers at `NAMEDATALEN-1` = 63 bytes. When no naming strategy is supplied, the
dialector installs `schema.NamingStrategy{IdentifierMaxLength: 63}`, so long names are truncated in Go —
consistently — instead of silently by the server. A strategy you supply is never replaced; a zero
`IdentifierMaxLength` on it is filled in with 63.

The driver v0.3.0 `CopyIn`/`Listener` helpers follow the same rule on their own: B mode uses backticks and
PG/A/C/D use double quotes; since v0.3.1 a B-mode name containing a backtick uses the `U&"..."` form too.
A concrete `compatibilityMode` declaration is validated when the physical
connection opens. With `auto`, `CopyIn` probes `SHOW sql_compatibility` only when a table, schema or column
name needs quoting, and a `Listener` resolves the mode once when its session opens. When the dialector owns
the pool, a concrete declaration from its `Config.CompatibilityMode` or DSN is shared with the driver, so
both layers agree. The integration suite includes a mixed-case table and a reserved column name case,
verified in PG, A, B, C and D on driver v0.2.0 and again in the v0.3.0 run (including `CopyIn` with the
declared mode and mixed-case table).

## Using an existing pool

```go
sqlDB, err := sql.OpenDB(connector) // or sql.Open(...) with another driver wrapper
db, err := gorm.Open(opengauss.New(opengauss.Config{Conn: sqlDB}), &gorm.Config{})
```

The dialector uses the pool as-is: it never closes, wraps or reconfigures it, and a failed dialector
initialization leaves it usable. GORM itself closes the pool returned by `db.DB()` when its automatic ping
fails, even for a pool supplied through `Conn`; pass `DisableAutomaticPing: true` when the caller owns a
shared pool and handles connectivity itself. An `*sql.DB` is probed once for the version and the
compatibility mode; any other `gorm.ConnPool` is not probed and stays untouched. When `ServerVersion` and a
concrete compatibility mode are both configured (in `Config` or the DSN), no connection is borrowed for
initialization.

### Structured driver configuration

`NewConnectorFromConfig` (driver v0.1.3 and later) builds a connector from the driver's own `Config`, which is how a
setting that a DSN spells awkwardly — `RuntimeParams`, a certificate pair, `connect_timeout` — is passed:

```go
cfg, err := obdriver.ParseDSN(dsn)
if err != nil {
	return err
}
cfg.RuntimeParams = map[string]string{"search_path": "app"}

connector, err := obdriver.NewConnectorFromConfig(*cfg)
if err != nil {
	return err
}

db, err := gorm.Open(opengauss.New(opengauss.Config{Conn: sql.OpenDB(connector)}), &gorm.Config{})
```

The dialector keeps one input shape (`DSN` or `Conn`) instead of mirroring the driver's config surface; a
`*sql.DB` built this way is probed like any other.

The same structured path carries driver options that a DSN cannot express or that the dialector does not
mirror:

| Driver `Config` field | Effect |
| --- | --- |
| `Logger *slog.Logger` | Driver connection, prepare, query and command diagnostics; nil keeps the driver silent. This is separate from GORM's logger |
| `NoticeHandler func(*opengauss.Error)` | Receives NOTICE and WARNING messages on pooled connections; the callback runs on the connection's read goroutine, so keep it short |
| `PreparedBinaryResults bool` | Requests binary results for int2/int4/int8, bytea and uuid on prepared statements. Pair it with GORM's `PrepareStmt: true`; one-shot queries stay text |
| `Passfile string` | Driver v0.5.0: path to a libpq-compatible password file. An explicit non-empty path is validated when the connector is built; an explicit `Password` keeps precedence |
| `SSLPassword string` | Driver v0.5.0: passphrase for an RFC 1423 encrypted `sslkey`; never included in errors or `Config.String` |

Assign them to the `Config` returned by `ParseDSN` before calling `NewConnectorFromConfig`, as in the
example above. The dialector never exposes or rewrites these driver settings itself.

The driver v0.3.0 `CompatibilityMode` field is set on that same parsed `Config`. For an external pool the
dialector cannot read it back, so configure the driver side yourself when you use `CopyIn`/`Listener`
through `WithConn` or `db.Transaction`; otherwise the two sides may resolve different modes.

## Models and data types

| Go type | Column | Notes |
| --- | --- | --- |
| `bool` | `boolean` | |
| `int8`/`int16` | `smallint` | widths follow the Go type, as in `gorm.io/driver/postgres` |
| `int32` | `integer` | |
| `int`, `int64` | `bigint` | |
| `uint8` | `smallint` | an unsigned width is one bit wider |
| `uint16` | `integer` | |
| `uint32` | `bigint` | |
| `uint64` | `numeric(20,0)` | exact; see the boundary note below |
| auto-increment key | `smallserial`/`serial`/`bigserial` | an auto-increment `uint64` is `bigserial` and caps at 2^63-1 |
| `float32`, `float64` | `double precision` | a declared `precision` tag emits `numeric(p[,s])` instead |
| `string` with `size:n` | `varchar(n)` | `DefaultStringSize`, else `text` |
| `time.Time` | `timestamptz(6)` | `precision` tag, then `DefaultDatetimePrecision`, then 6 |
| `[]byte` | `bytea` | written in the hex form; no wrapper needed on driver v0.1.3 (below) |
| custom tag | verbatim | `gorm:"type:nvarchar2(20)"` is passed through |

The driver v0.2.0 value types work through GORM with the same pass-through rule:

| Field | Column | Notes |
| --- | --- | --- |
| `obdriver.NullTime` | `timestamptz(6)` | GORM infers `time.Time` from its first field; a nil value is SQL NULL |
| `hstore.Hstore` | `hstore` | Requires `gorm:"type:hstore"` and the server's `hstore` extension. The extension is not created by `AutoMigrate` |
| `time.Time` with infinity | `timestamptz` | Call `obdriver.EnableInfinityTs(negative, positive)` before scanning or binding `infinity`/`-infinity`; without it the server text stays text |

`timetz`/`time` columns are reachable through an explicit tag and stay text-valued, as the driver
returns them as text. `format_type` spellings such as `time with time zone` are normalized for
AutoMigrate comparisons, so a repeated run does not rewrite a `time` column.

Two boundaries are worth knowing before they surprise you:

- **`uint64` above `MaxInt64`.** `database/sql`'s default converter would reject such a value, so the
  driver converts it to decimal text (since v0.1.2), which the server parses as `numeric`. Nothing is truncated
  and the dialector does not rewrite parameters; the `18446744073709551615` boundary is covered by the live
  suite.
- **`numeric`, JSON, UUID and interval values arrive as text.** Scan them into `string`, `json.RawMessage`
  or a caller scanner. A `float64` scan works but loses exactness. Arrays have their own typed values
  ([below](#arrays)).

## `bytea`

Since driver **v0.1.3** a `[]byte` parameter is a bytea value written in the `\x` hex form, so a plain
`[]byte` field works:

```go
type Document struct {
	ID      uint64 `gorm:"primaryKey"`
	Content []byte `gorm:"type:bytea"`
}

doc := Document{Content: []byte{0x00, 0xff, 0x41}}
db.Create(&doc) // stored as the exact bytes
```

On driver v0.1.2 the same field was sent as text and failed with `SQLSTATE 22021` as soon as the payload was
not valid UTF-8, which is why the package still ships an explicit value type:

```go
type LegacyDocument struct {
	ID      uint64
	Content opengauss.Bytea `gorm:"type:bytea"`
}
```

`Bytea` is optional. It keeps the nil/empty distinction explicit — a `nil` slice is `NULL`, an empty
non-nil slice is an empty `bytea` — and `Bytea.Value()` writes the `\x`-hex text form while `Bytea.Scan`
accepts that form, `[]byte`, and other text. Do not wrap JSON, UUID text or raw SQL fragments: those are
`[]byte` values for other purposes.

## Arrays

An array column is a tagged field plus one of the driver's typed array values (`obdriver` below is the
`github.com/cocosip/go-opengauss` import): `BoolArray`, `Int64Array`, `Float64Array`, `StringArray`,
`ByteaArray`, or `Array(&slice)` for anything else. The tag is required, because GORM assigns no column type
to a slice field on its own:

```go
type Row struct {
	ID    uint64               `gorm:"primaryKey"`
	Nums  obdriver.Int64Array  `gorm:"type:bigint[]"`
	Names obdriver.StringArray `gorm:"type:text[]"`
}
```

Encoding writes the braces form (`{1,2,3}`); scanning accepts one dimension. `AutoMigrate` writes the tag
verbatim and leaves an existing array column alone on a second run.

## Vector columns

A `vector` column is a passthrough type: `gorm:"type:vector(3)"` is written as given, values travel as
text (`[1,2,3]`) and scan into `string` (or a scanner of your own). `AutoMigrate` does not touch an
existing vector column.

Distance has one silent trap. In a B-compatibility database `<=>` is MySQL's null-safe equality, so
`ORDER BY embedding <=> $1` does **not** fail: it returns a `boolean` and sorts by it, which returns the
wrong rows with no error at all (verified: identical vectors give `true`, different vectors `false`).
Use one of these instead — all verified on openGauss 7.0.0:

| Need | Expression |
| --- | --- |
| L2 distance | `ORDER BY embedding <-> $1` |
| Largest inner product | `ORDER BY embedding <#> $1` (negative inner product: 14 comes back as `-14`) |
| Cosine distance | `cosine_distance(embedding, $1)` |
| L2 distance (function) | `l2_distance(embedding, $1)` |
| Inner product | `inner_product(embedding, $1)` |
| Negative inner product | `vector_negative_inner_product(embedding, $1)` |

In an A, C, PG or D database `<=>` is not shadowed, but the expressions above work there too, so they are
the portable choice. See design.md §6.2.

## Placeholders and the `?` operator

The dialector emits `$n` placeholders. Never write a literal `?` that is meant as a PostgreSQL/JSONB
operator: GORM treats every `?` in a clause as a placeholder. Use the function form or a
parameter-free expression instead:

```go
db.Where("jsonb_exists(payload, ?)", "key") // fine
db.Where("payload->>'a' = ?", "1")          // fine, no ? operator
db.Where("payload ? ?", "key")              // broken: both characters are placeholders
```

## Create, generated keys and associations

There is no `LastInsertId`; keys come from `INSERT … RETURNING`, exactly as with
`gorm.io/driver/postgres`:

- single and batch `Create` populate keys, and batch order is preserved;
- an association's parent key is populated before the foreign-key rows are written;
- `Save` of a struct whose key is zero uses `Create`; a slice always uses an upsert.

`CreateClauses` are `[INSERT, VALUES, ON CONFLICT, RETURNING]`; `Update` and `Delete` keep GORM's defaults.

## Upsert

The standard form is GORM's own `clause.OnConflict`:

```go
db.Clauses(clause.OnConflict{
	Columns:   []clause.Column{{Name: "id"}},
	DoUpdates: clause.AssignmentColumns([]string{"balance"}),
}).Create(&user)

db.Clauses(clause.OnConflict{DoNothing: true}).Create(&user)
```

In a B, C or D database the dialector rewrites that clause into `ON DUPLICATE KEY UPDATE`:

| `clause.OnConflict` | B/C/D-mode SQL |
| --- | --- |
| `DoUpdates` / `UpdateAll` | ``ON DUPLICATE KEY UPDATE `col`=VALUES(`col`)`` |
| `DoNothing` | ``ON DUPLICATE KEY UPDATE `id`=`id` `` |
| `Columns` | accepted and ignored: the MySQL form has no conflict target |
| `Where`, `TargetWhere`, `OnConstraint` | **rejected** with `errUpsertUnsupported`, never half-rewritten |
| `DoUpdates` expression referencing `excluded` | **rejected** with `errUpsertExcludedReference`; a plain `excluded.<column>` (and `clause.AssignmentColumns`) becomes `VALUES(<column>)`, while expressions pass through only when they do not reference `excluded` |

The `DoNothing` example shows B's form. C and D reject assigning a key column, so there the dialector
self-assigns the first non-key column and fails closed when the model has none.

Two limitations come from the server, not from this package:

1. **No B-mode upsert can return a value.** The B server rejects `RETURNING` on
   `INSERT … ON DUPLICATE KEY UPDATE` (SQLSTATE `0A000`), and it rewrites the PostgreSQL `ON CONFLICT`
   spelling into the same statement before rejecting it, so switching syntax does not help. The dialector
   drops `RETURNING` in B; `Save` of rows that already carry their key works, and an upsert that relies
   on a generated key leaves it unset. C and D keep `RETURNING` and return the key. Two correct B-mode
   patterns exist:

   ```go
   // Write, then read: the upsert never sees the key, a follow-up query fills it.
   db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row)
   db.Where("name = ?", row.Name).First(&row)

   // Update, then insert when nothing matched: the insert keeps RETURNING.
   result := db.Model(&Row{}).Where("name = ?", row.Name).Updates(&row)
   if result.RowsAffected == 0 {
       db.Create(&row)
   }
   ```

2. `INSERT IGNORE` cannot be produced from a clause builder, so `DoNothing` uses the self-assignment form.

## `AutoMigrate` and the Migrator

The Migrator embeds GORM's generic one and overrides the parts that are MySQL-shaped or that the driver
reports incompletely:

- `ColumnTypes` reads `information_schema.columns` plus `format_type` and `pg_description`, then merges
  `table_constraints`/`key_column_usage` — nullability, defaults, primary key, unique and comments are all
  available;
- `HasTable`, `GetTables`, `HasColumn`, `HasConstraint`, `HasIndex` (`pg_indexes`), `GetIndexes`
  (`pg_index`), `DropIndex`, `RenameIndex` and `TableType` use openGauss catalogs;
- a model whose `TableName()` returns `schema.table` is looked up, altered, indexed and commented in that
  explicit schema; unqualified tables continue to resolve through the current schema;
- column comments are emitted as `COMMENT ON COLUMN` because there is no inline comment syntax;
- a repeated `AutoMigrate` emits no `ALTER`: the diff normalizes `format_type` spellings, compares precision
  only when the model declares one, treats type-tag aliases such as `int4`/`integer` and `decimal`/`numeric`
  as equal, compares explicit length/precision/scale changes, and skips primary keys. `default:(-)` keeps
  GORM's no-managed-default meaning, and `-:migration` fields emit no column comment. A `DryRun`
  `AutoMigrate` still reads the catalog so it can log the `ALTER` it would run.

Known catalog quirk: openGauss records **every boolean literal column default as the text `false`**
(`DEFAULT true` and `DEFAULT 'true'` included), while applying the correct value on insert. The migrator
therefore does not compare boolean literal defaults; change one with manual DDL if needed. Expression
defaults such as `DEFAULT (1 = 1)` are recorded faithfully and are compared.

## Errors

`gorm.Open(..., &gorm.Config{TranslateError: true})` maps SQLSTATE values to GORM sentinels:

| SQLSTATE | GORM error |
| --- | --- |
| `23505` unique violation | `gorm.ErrDuplicatedKey` |
| `23503` foreign-key violation | `gorm.ErrForeignKeyViolated` |
| `23514` check violation | `gorm.ErrCheckConstraintViolated` |

Everything else — including not-null (`23502`) and non-driver errors — is returned unchanged. Nothing is
matched by message text, and a failed transaction is never retried.

## Transactions and savepoints

`db.Transaction` nesting works through `SAVEPOINT`/`ROLLBACK TO SAVEPOINT`, which the dialector implements:

```go
err := db.Transaction(func(tx *gorm.DB) error {
	if err := tx.Create(&order).Error; err != nil {
		return err
	}
	if err := tx.SavePoint("after_order").Error; err != nil {
		return err
	}
	if err := tx.Create(&orderLine).Error; err != nil {
		return err
	}
	return tx.RollbackTo("after_order").Error
})
```

## Driver extensions: COPY, vector diagnostics

GORM cannot express the driver's COPY/LISTEN/vector helpers, so the dialector hands out the pinned connection
instead of wrapping them:

```go
vectorTypes, err := opengauss.WithConn(db, func(ctx context.Context, conn *sql.Conn) (obdriver.VectorTypes, error) {
	return obdriver.DetectVectorTypes(ctx, conn)
})
```

- a plain pool lends one connection, returned before `WithConn` returns; GORM's `PrepareStmt` wrapper is
  unwrapped to the underlying pool;
- a connection you already pinned (`*sql.Conn`) is reused and left open;
- inside a transaction the statement owns the `*sql.Tx`, so `WithConn` refuses to borrow a second connection
  that would escape it — pass the `*sql.Tx` to the driver helper yourself. `CopyIn` takes a `*sql.Tx`, so a
  bulk load belongs in `db.Transaction`; a prepared transaction is refused the same way.

The same bridge reaches the driver v0.2.0 per-session diagnostics:

```go
caps, err := opengauss.WithConn(db, func(ctx context.Context, conn *sql.Conn) (obdriver.Capabilities, error) {
	return obdriver.DetectCapabilities(ctx, conn)
})
```

`DetectCapabilities` reports version, hstore, vector types, logical decoding, LISTEN/NOTIFY and COPY
progress with evidence; the report is cached on the physical session and is refused inside a transaction,
which `WithConn` already rejects.

The logical-replication helpers take a `*sql.DB`, not a pinned `*sql.Conn`, so use `db.DB()` instead of
`WithConn`:

```go
sqlDB, err := db.DB()
if err != nil {
	return err
}
err = obdriver.CreateLogicalSlot(ctx, sqlDB, "app_slot", "mppdb_decoding")
```

`CreateLogicalSlot`, `DropLogicalSlot`, `ReadLogicalChanges` and `PeekLogicalChanges` need
`wal_level=logical` and a free slot owned by an account with replication rights; the dialector does not
wrap them. `QuoteIdentifier` and `QuoteLiteral` are also driver helpers. The dialector uses the driver's
`QuoteLiteral` for `COMMENT ON COLUMN`, so a comment with a quote or backslash is emitted as a safe
E-string. `QuoteIdentifier` returns standard double quotes; a caller targeting B mode must use backticks
itself (or a `U&"..."` identifier when the name contains a backtick), while the driver's `CopyIn` and
`Listener` helpers choose the quote style from the resolved compatibility mode (including one declared in
`obdriver.Config`).

## Testing

```sh
go build ./... && go vet ./... && go test ./... -count=1
golangci-lint run --build-tags=integration ./...
go test -tags=integration ./... -run '^$'   # compile the live suite

# live acceptance (never committed; the suite skips without a DSN)
OPENGAUSS_DSN="host=127.0.0.1 port=5432 user=sysadmin password=secret dbname=app sslmode=require" \
  go test -tags=integration ./tests/integration -count=1

# shared acceptance runner: JSON report for every configured target
go run ./cmd/gorm-ogtest -out gorm-ogtest-report.json \
  -target appdb="host=127.0.0.1 port=5432 user=sysadmin password=secret dbname=appdb sslmode=require"
```

Use a `SYSADMIN` account for the live run so the logical-replication case executes instead of
skipping on replication privileges. The listener case additionally needs `enable_thread_pool=off`.
A missing `OPENGAUSS_DSN` is a skip, never a pass. Recorded results live in
[docs/compatibility.md](docs/compatibility.md); release history is in
[docs/changelog.md](docs/changelog.md).

## Documentation

- [Design](docs/design.md): driver capability boundaries, `Initialize`, SQL generation, type mapping,
  Migrator, error translation, CI/CD, risks
- [Compatibility matrix](docs/compatibility.md): feature × server version × compatibility mode matrix
- [Changelog](docs/changelog.md): release history, dependency baselines and verification status

## License

MIT. See [LICENSE](LICENSE).
