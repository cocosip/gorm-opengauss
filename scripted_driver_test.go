package opengauss

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
)

// scriptedDriver is a database/sql driver that answers from one canned result
// and records the statements it received. Tests use it for the paths that need a
// real *sql.DB (the startup probe and WithConn) without a server.
type scriptedDriver struct {
	mu       sync.Mutex
	queries  []string
	args     [][]driver.NamedValue
	answer   func(query string) (columns []string, rows [][]driver.Value, err error)
	queryErr error
	execErr  error
}

var (
	scriptedRegistry sync.Map // target name -> *scriptedDriver
	scriptedOnce     sync.Once
	scriptedSequence atomic.Int64
)

// scriptedDriverType implements driver.Driver and resolves the target a test
// registered for its DSN.
type scriptedDriverType struct{}

func (scriptedDriverType) Open(name string) (driver.Conn, error) {
	value, ok := scriptedRegistry.Load(name)
	if !ok {
		return nil, fmt.Errorf("scripted driver: unknown target %q", name)
	}
	return &scriptedConn{target: value.(*scriptedDriver)}, nil
}

// openScriptedDB returns a *sql.DB over a scripted driver. Every query reaches
// answer, and the statements are recorded for assertions.
func openScriptedDB(
	t *testing.T,
	answer func(query string) (columns []string, rows [][]driver.Value, err error),
) (*sql.DB, *scriptedDriver) {
	t.Helper()
	scriptedOnce.Do(func() { sql.Register("opengauss-scripted", scriptedDriverType{}) })

	target := &scriptedDriver{answer: answer}
	name := fmt.Sprintf("target-%d", scriptedSequence.Add(1))
	scriptedRegistry.Store(name, target)

	sqlDB, err := sql.Open("opengauss-scripted", name)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
		scriptedRegistry.Delete(name)
	})
	return sqlDB, target
}

func (d *scriptedDriver) record(query string, args []driver.NamedValue) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queries = append(d.queries, query)
	d.args = append(d.args, append([]driver.NamedValue(nil), args...))
}

func (d *scriptedDriver) statements() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.queries...)
}

// statementArgs returns the bound arguments recorded with each statement.
func (d *scriptedDriver) statementArgs() [][]driver.NamedValue {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([][]driver.NamedValue(nil), d.args...)
}

type scriptedConn struct{ target *scriptedDriver }

func (c *scriptedConn) Prepare(string) (driver.Stmt, error) {
	return nil, fmt.Errorf("scripted driver: prepare is not supported")
}

func (c *scriptedConn) Close() error { return nil }

func (c *scriptedConn) Begin() (driver.Tx, error) { return scriptedTx{}, nil }

func (c *scriptedConn) Ping(context.Context) error { return nil }

func (c *scriptedConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.target.record(query, args)
	if c.target.queryErr != nil {
		return nil, c.target.queryErr
	}
	columns, rows, err := c.target.answer(query)
	if err != nil {
		return nil, err
	}
	return &scriptedResultRows{columns: columns, rows: rows}, nil
}

func (c *scriptedConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.target.record(query, args)
	if c.target.execErr != nil {
		return nil, c.target.execErr
	}
	return driver.RowsAffected(1), nil
}

type scriptedTx struct{}

func (scriptedTx) Commit() error   { return nil }
func (scriptedTx) Rollback() error { return nil }

type scriptedResultRows struct {
	columns []string
	rows    [][]driver.Value
	index   int
}

func (r *scriptedResultRows) Columns() []string { return r.columns }
func (r *scriptedResultRows) Close() error      { return nil }

func (r *scriptedResultRows) Next(dest []driver.Value) error {
	if r.index >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.index])
	r.index++
	return nil
}
