package opengauss

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// stubPool is a gorm.ConnPool that records executed statements and fails every
// query. Tests use it to prove a path issues no SQL, or to capture the SQL GORM
// builds without a server.
type stubPool struct {
	mu       sync.Mutex
	execs    []string
	prepares int
}

var errStubQuery = errors.New("stub pool: query not expected")

// stubResult implements sql.Result for recorded statements.
type stubResult struct{}

func (stubResult) LastInsertId() (int64, error) { return 0, nil }
func (stubResult) RowsAffected() (int64, error) { return 1, nil }

func (p *stubPool) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prepares++
	return nil, errors.New("stub pool: prepare not expected")
}

func (p *stubPool) ExecContext(_ context.Context, query string, _ ...interface{}) (sql.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.execs = append(p.execs, query)
	return stubResult{}, nil
}

func (p *stubPool) QueryContext(context.Context, string, ...interface{}) (*sql.Rows, error) {
	return nil, errStubQuery
}

func (p *stubPool) QueryRowContext(context.Context, string, ...interface{}) *sql.Row {
	return nil
}

func (p *stubPool) statements() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.execs...)
}

// user is the model used by the SQL-shape tests.
type user struct {
	ID        uint   `gorm:"primaryKey"`
	Name      string `gorm:"size:50;not null"`
	Email     string `gorm:"uniqueIndex;size:100"`
	Age       int
	Active    bool
	Balance   float64
	Score     float64 `gorm:"precision:10;scale:2"`
	CreatedAt time.Time
	Data      Bytea  `gorm:"type:bytea;comment:raw payload"`
	Note      string `gorm:"comment:user note"`
}

func (user) TableName() string { return "og_users" }

// item is the model used by the upsert SQL-shape tests.
type item struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:20"`
}

func (item) TableName() string { return "og_items" }

// flagModel carries a boolean default, the case whose live catalog text is
// unreliable.
type flagModel struct {
	ID   uint64 `gorm:"primaryKey"`
	Flag bool   `gorm:"not null;default:true"`
}

// openStubDB opens a dialector over stubPool without touching a server: an
// external pool plus SkipInitializeWithVersion performs no probe at all.
func openStubDB(t *testing.T, compat, version string) (*gorm.DB, *Dialector, *stubPool) {
	t.Helper()
	pool := &stubPool{}
	dialector := New(Config{
		Conn:                      pool,
		CompatibilityMode:         compat,
		ServerVersion:             version,
		SkipInitializeWithVersion: true,
	}).(*Dialector)
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db, dialector, pool
}

// dryRun returns a DryRun session: GORM builds and logs the statement without
// executing it, and Statement.SQL holds the result.
func dryRun(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{DryRun: true})
}

// requireSchema parses a model once for the data-type tests.
func requireSchema(t *testing.T, value interface{}) *schema.Schema {
	t.Helper()
	parsed, err := schema.Parse(value, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("schema.Parse: %v", err)
	}
	return parsed
}
