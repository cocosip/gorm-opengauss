// Package opengauss provides a GORM dialector for openGauss.
//
// It is built on github.com/cocosip/go-opengauss, the database/sql driver for
// the native openGauss wire protocol, and generates PostgreSQL-dialect SQL:
// $n placeholders, quoted identifiers (double quotes in PG/A/C/D and backticks
// in B; a B-mode name containing a backtick uses a U&"..." identifier), INSERT
// ... RETURNING for generated keys, native LIMIT/OFFSET, and native row
// locking.
//
// # Server compatibility modes
//
// openGauss runs each database in a compatibility mode (A, B, C, PG or D). The
// dialect reads the mode at initialization because B, C and D reject
// INSERT ... ON CONFLICT with SQLSTATE 0A000, so the dialect emits MySQL's
// ON DUPLICATE KEY UPDATE there instead.
//
// Since driver v0.3.0 the mode can also be declared instead of detected:
// Config.CompatibilityMode accepts auto (or empty), A, B, C, PG and D
// case-insensitively, and a DSN may set compatibilityMode (with
// compatibility_mode as its only alias). A concrete DSN declaration is
// inherited without the datcompatibility probe. A concrete Config.CompatibilityMode
// wins over a DSN left at auto and is passed to the driver connector when this
// dialector owns the pool, so GORM-generated SQL plus the driver's CopyIn and
// Listener helpers use and validate one mode. Conflicting concrete declarations
// fail initialization. auto and empty still read the mode from the server.
//
// B also rejects RETURNING on any upsert: it rewrites ON CONFLICT into that
// statement form internally, so the standard spelling fails the same way and no
// syntax-level workaround exists. In B an upsert therefore cannot read back
// database-generated values: Save of rows that already carry their key works,
// but an upsert that relies on a generated key leaves it unset. C and D accept
// RETURNING on the MySQL form and do return the key, but reject assigning a
// primary or unique key column there. Use Create for rows that need a key in B,
// or read the row back through a unique key after the upsert (docs/design.md §5.6).
//
// # Values
//
// Since driver v0.1.3 a []byte parameter is a bytea value written in the hex
// form, so a bytea column takes a plain []byte. Bytea stays available for the
// explicit nil/empty distinction. Five other boundaries reach users of this
// package:
//
//   - numeric, JSON, UUID, interval and array values arrive as text; keep them
//     in string, []byte or a caller scanner instead of float64.
//   - An array column pairs one of the driver's typed array values with a type
//     tag, for example Nums obdriver.Int64Array with `gorm:"type:bigint[]"`.
//   - hstore.Hstore needs `gorm:"type:hstore"`; NullTime maps to timestamptz and
//     scans NULL as an invalid value. Infinity timestamps require the driver's
//     EnableInfinityTs helper.
//   - The driver has no LastInsertId; generated keys come from RETURNING.
//   - A uint64 above MaxInt64 is accepted: the driver converts it to decimal
//     text, and uint64 columns map to numeric(20,0). An auto-increment uint64
//     key maps to bigserial instead and caps at 2^63-1.
//
// # Driver extensions
//
// WithConn hands the statement's *sql.Conn to code that needs one (COPY ... TO
// STDOUT, DetectVectorTypes, DetectCapabilities, a listener), returns a borrowed
// connection, unwraps GORM's PrepareStmt pool wrapper, and refuses to borrow a
// second one inside a transaction.
//
// The logical-replication helpers CreateLogicalSlot, DropLogicalSlot,
// ReadLogicalChanges and PeekLogicalChanges take a *sql.DB, so reach them
// through db.DB() rather than WithConn.
//
// Usage:
//
//	db, err := gorm.Open(opengauss.Open(dsn), &gorm.Config{})
//	if err != nil {
//		return err
//	}
//
// where dsn is a libpq keyword/value string or a URL accepted by the driver.
package opengauss
