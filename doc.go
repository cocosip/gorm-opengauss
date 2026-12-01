// Package opengauss provides a GORM dialector for openGauss.
//
// It is built on github.com/cocosip/go-opengauss, the database/sql driver for
// the native openGauss wire protocol, and generates PostgreSQL-dialect SQL:
// $n placeholders, double-quoted identifiers, INSERT ... RETURNING for
// generated keys, native LIMIT/OFFSET, and native row locking.
//
// # Server compatibility modes
//
// openGauss runs each database in a compatibility mode (A, B, C, PG or D). The
// dialect reads the mode at initialization because one mode changes generated
// SQL: a B-compatibility database (the dolphin/MySQL mode) rejects
// INSERT ... ON CONFLICT with SQLSTATE 0A000, so the dialect emits MySQL's
// ON DUPLICATE KEY UPDATE there instead.
//
// The same server rejects RETURNING on any upsert: it rewrites ON CONFLICT into
// that statement form internally, so the standard spelling fails the same way
// and no syntax-level workaround exists. In a B database an upsert therefore
// cannot read back database-generated values: Save of rows that already carry
// their key works, but an upsert that relies on a generated key leaves it unset.
// Use Create for rows that need a key, or read the row back through a unique key
// after the upsert (docs/design.md §5.6).
//
// # Values
//
// The driver exchanges text values. Three consequences reach users of this
// package:
//
//   - A []byte parameter is text, so a bytea column needs the Bytea type.
//   - numeric, JSON, UUID, interval and array values arrive as text; keep them
//     in string, []byte or a caller scanner instead of float64.
//   - The driver has no LastInsertId; generated keys come from RETURNING.
//   - A uint64 above MaxInt64 is accepted: the driver converts it to decimal
//     text, and uint64 columns map to numeric(20,0) accordingly.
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
