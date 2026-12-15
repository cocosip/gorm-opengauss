package opengauss

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

var (
	// errWithConnNoPool reports a statement that has no pool to borrow from.
	errWithConnNoPool = errors.New(
		"opengauss: WithConn needs an initialized pool; open the database first")
	// errWithConnTx reports a transaction, whose owner must pass the *sql.Tx
	// instead of letting WithConn borrow a second connection.
	errWithConnTx = errors.New(
		"opengauss: WithConn cannot borrow a second connection inside a transaction; " +
			"pass the *sql.Tx to the driver extension instead")
)

// WithConn runs fn with the connection the current statement uses, or with a
// connection borrowed from a plain pool for the duration of the call.
//
// The driver extensions GORM cannot express through a Dialector (COPY ... TO
// STDOUT, the per-session diagnostics) need a *sql.Conn, not a gorm.ConnPool.
// WithConn hands that connection over without wrapping it:
//
//	vectorTypes, err := opengauss.WithConn(db, func(ctx context.Context, conn *sql.Conn) (obdriver.VectorTypes, error) {
//		return obdriver.DetectVectorTypes(ctx, conn)
//	})
//	if err != nil {
//		return err
//	}
//
// The driver's CopyIn takes a *sql.Tx, so a bulk load belongs in
// db.Transaction and reads the transaction from there instead of borrowing a
// separate connection.
//
// Inside a transaction the statement's pool is the *sql.Tx, and borrowing a
// second connection would escape the transaction boundary. WithConn refuses that
// case instead of silently doing it: pass the *sql.Tx to the extension.
//
// The borrowed connection is returned to the pool before WithConn returns, so a
// cursor, COPY stream or listener created inside fn must not outlive it.
func WithConn[T any](db *gorm.DB, fn func(ctx context.Context, conn *sql.Conn) (T, error)) (T, error) {
	var zero T
	if db == nil || db.Statement == nil {
		return zero, errWithConnNoPool
	}

	ctx := db.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}

	// GORM wraps the statement pool when PrepareStmt is enabled. Unwrap those
	// wrappers so a prepared-statement session borrows from the real pool; a
	// prepared transaction still must not borrow a second connection.
	pool := db.Statement.ConnPool
	for {
		switch wrapped := pool.(type) {
		case *gorm.PreparedStmtDB:
			if wrapped == nil {
				return zero, errWithConnNoPool
			}
			pool = wrapped.ConnPool
		case *gorm.PreparedStmtTX:
			return zero, errWithConnTx
		default:
			goto resolved
		}
		if pool == nil {
			return zero, errWithConnNoPool
		}
	}

resolved:
	switch pool := pool.(type) {
	case *sql.Conn:
		// Already inside a session the caller pinned: use it, do not close it.
		return fn(ctx, pool)
	case *sql.Tx:
		return zero, errWithConnTx
	case *sql.DB:
		conn, err := pool.Conn(ctx)
		if err != nil {
			return zero, fmt.Errorf("opengauss: borrow a connection: %w", err)
		}
		defer func() { _ = conn.Close() }()
		return fn(ctx, conn)
	default:
		return zero, errWithConnNoPool
	}
}
