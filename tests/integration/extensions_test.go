//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	obdriver "github.com/cocosip/go-opengauss"
	"github.com/cocosip/gorm-opengauss"
	"gorm.io/gorm"
)

// TestOpenGaussWithConnVectorTypes exercises the documented WithConn bridge
// with the driver's per-session vector type probe.
func TestOpenGaussWithConnVectorTypes(t *testing.T) {
	requireDSN(t)

	types, err := opengauss.WithConn(db, func(ctx context.Context, conn *sql.Conn) (obdriver.VectorTypes, error) {
		return obdriver.DetectVectorTypes(ctx, conn)
	})
	if err != nil {
		t.Fatalf("WithConn(DetectVectorTypes): %v", err)
	}
	if !types.Available() {
		t.Skip("this server has no vector type")
	}
}

// TestOpenGaussCopyWithConn runs CopyIn through db.Transaction's *sql.Tx and
// COPY ... TO STDOUT through the WithConn bridge.
func TestOpenGaussCopyWithConn(t *testing.T) {
	requireDSN(t)

	table := fmt.Sprintf("og_it_copy_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE TABLE " + table + " (id integer, name text)").Error; err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	t.Cleanup(func() { _ = db.Exec("DROP TABLE IF EXISTS " + table).Error })

	err := db.Transaction(func(tx *gorm.DB) error {
		sqlTx, ok := tx.Statement.ConnPool.(*sql.Tx)
		if !ok {
			return fmt.Errorf("transaction pool is %T, want *sql.Tx", tx.Statement.ConnPool)
		}
		copyIn, err := obdriver.CopyIn(sqlTx, table, "id", "name")
		if err != nil {
			return err
		}
		if err := copyIn.Exec(1, "alice"); err != nil {
			_ = copyIn.Close()
			return err
		}
		if err := copyIn.Exec(2, "bob"); err != nil {
			_ = copyIn.Close()
			return err
		}
		return copyIn.Close()
	})
	if err != nil {
		t.Fatalf("CopyIn through Transaction: %v", err)
	}

	count, err := opengauss.WithConn(db, func(ctx context.Context, conn *sql.Conn) (int, error) {
		rows, err := conn.QueryContext(ctx, "COPY "+table+" TO STDOUT WITH (FORMAT csv)")
		if err != nil {
			return 0, err
		}
		defer func() { _ = rows.Close() }()
		n := 0
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				return 0, err
			}
			n++
		}
		return n, rows.Err()
	})
	if err != nil {
		t.Fatalf("COPY TO STDOUT through WithConn: %v", err)
	}
	if count != 2 {
		t.Fatalf("COPY TO STDOUT returned %d rows, want 2", count)
	}
}

// TestOpenGaussExecuteMultiSearch calls the driver's vector multi-search helper
// through the *sql.DB the dialector exposes.
func TestOpenGaussExecuteMultiSearch(t *testing.T) {
	requireDSN(t)

	var vectorTypes int64
	if err := db.Raw(`SELECT count(*) FROM pg_type WHERE typname = 'vector'`).Scan(&vectorTypes).Error; err != nil {
		t.Fatalf("pg_type: %v", err)
	}
	if vectorTypes == 0 {
		t.Skip("this server has no vector type")
	}

	table := fmt.Sprintf("og_it_multisearch_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE TABLE " + table + " (id integer, embedding vector(3))").Error; err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	t.Cleanup(func() { _ = db.Exec("DROP TABLE IF EXISTS " + table).Error })
	if err := db.Exec("INSERT INTO " + table + " (id, embedding) VALUES (1, '[1,2,3]'::vector), (2, '[3,2,1]'::vector)").Error; err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB(): %v", err)
	}
	results, err := obdriver.ExecuteMultiSearch(
		context.Background(),
		sqlDB,
		"SELECT id, embedding <-> $1::vector AS distance FROM "+table+" ORDER BY distance LIMIT 1",
		[][]any{{"[1,2,3]"}, {"[3,2,1]"}},
		nil,
		2,
	)
	if err != nil {
		t.Fatalf("ExecuteMultiSearch: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("ExecuteMultiSearch returned %d results, want 2", len(results))
	}
	for i, result := range results {
		if result.Err != nil {
			t.Fatalf("result %d: %v", i, result.Err)
		}
		if len(result.Rows) != 1 {
			t.Fatalf("result %d has %d rows, want 1", i, len(result.Rows))
		}
		if got := result.Rows[0]["id"]; got != int64(i+1) {
			t.Fatalf("result %d returned id %v, want %d", i, got, i+1)
		}
	}
}

// TestOpenGaussListener exercises NewListener's Listen/Unlisten path. The
// server rejects LISTEN when thread pooling is enabled; that is an environment
// skip, not a failure.
func TestOpenGaussListener(t *testing.T) {
	requireDSN(t)

	listener, err := obdriver.NewListener(dsn, time.Second, time.Minute)
	if err != nil {
		t.Fatalf("NewListener: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	channel := fmt.Sprintf("og_it_channel_%d", time.Now().UnixNano())
	if err := listener.Listen(channel); err != nil {
		var serverErr *obdriver.Error
		if errors.As(err, &serverErr) && serverErr.Code == "0A000" &&
			strings.Contains(serverErr.Message, "thread pool") {
			t.Skipf("the server rejects LISTEN in thread pool mode: %v", err)
		}
		t.Fatalf("Listen: %v", err)
	}
	if err := listener.Unlisten(channel); err != nil {
		t.Fatalf("Unlisten: %v", err)
	}
}
