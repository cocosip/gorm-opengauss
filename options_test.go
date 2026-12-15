package opengauss

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	obdriver "github.com/cocosip/go-opengauss"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// compatAnswer answers the compatibility-mode query the way the server would.
func compatAnswer(mode string) func(string) ([]string, [][]driver.Value, error) {
	return func(string) ([]string, [][]driver.Value, error) {
		return []string{"datcompatibility"}, [][]driver.Value{{mode}}, nil
	}
}

func TestInitializeReadsCompatibilityModeOnceFromAnExternalDB(t *testing.T) {
	sqlDB, target := openScriptedDB(t, compatAnswer("B"))

	dialector := New(Config{Conn: sqlDB, ServerVersion: "7.0.0"}).(*Dialector)
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	statements := target.statements()
	if len(statements) != 1 {
		t.Fatalf("initialization issued %d statements, want exactly 1: %v", len(statements), statements)
	}
	if !strings.Contains(statements[0], "datcompatibility") {
		t.Fatalf("statement = %q, want the compatibility-mode query", statements[0])
	}
	if got := dialector.CompatibilityMode(); got != compatMySQL {
		t.Fatalf("CompatibilityMode() = %q, want %q", got, compatMySQL)
	}

	// The probe result decides which conflict builder is installed.
	result := dryRun(db).Clauses(clause.OnConflict{UpdateAll: true}).Create(&item{Name: "a"})
	if sql := result.Statement.SQL.String(); !strings.Contains(sql, "ON DUPLICATE KEY UPDATE") {
		t.Fatalf("the B-mode builder is not installed: %s", sql)
	}
}

func TestInitializeSkipsTheProbeWhenAsked(t *testing.T) {
	sqlDB, target := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return nil, nil, errors.New("no statement expected")
	})

	dialector := New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}).(*Dialector)
	if _, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Discard}); err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if statements := target.statements(); len(statements) != 0 {
		t.Fatalf("the probe was skipped but SQL ran: %v", statements)
	}
	if got := dialector.ServerVersion(); got != "" {
		t.Fatalf("ServerVersion() = %q, want empty", got)
	}
}

// The driver's DetectServerVersion reaches into its own connection type, so the
// version probe itself cannot be driven by the scripted driver; supplying a
// version covers the branch that skips it.
func TestInitializeUsesAConfiguredCompatibilityMode(t *testing.T) {
	sqlDB, target := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return nil, nil, errors.New("no statement expected")
	})

	dialector := New(Config{
		Conn:              sqlDB,
		ServerVersion:     "7.0.0",
		CompatibilityMode: "b",
	}).(*Dialector)
	if _, err := gorm.Open(dialector, &gorm.Config{
		Logger:               logger.Discard,
		DisableAutomaticPing: true,
	}); err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if got := dialector.CompatibilityMode(); got != compatMySQL {
		t.Fatalf("CompatibilityMode() = %q, want %q", got, compatMySQL)
	}
	if statements := target.statements(); len(statements) != 0 {
		t.Fatalf("a configured mode still queried the catalog: %v", statements)
	}
	if stats := sqlDB.Stats(); stats.OpenConnections != 0 {
		t.Fatalf("configured version and mode still borrowed a connection: %d open", stats.OpenConnections)
	}
}

func TestCallerSuppliedConflictBuilderIsPreserved(t *testing.T) {
	called := false
	db, err := gorm.Open(New(Config{
		Conn:                      &stubPool{},
		CompatibilityMode:         compatMySQL,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		Logger: logger.Discard,
		ClauseBuilders: map[string]clause.ClauseBuilder{
			"ON CONFLICT": func(_ clause.Clause, builder clause.Builder) {
				called = true
				_, _ = builder.WriteString(`ON CONFLICT ("id") DO NOTHING`)
			},
		},
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	tx := dryRun(db).Clauses(clause.OnConflict{DoNothing: true}).Create(&item{ID: 1})
	if tx.Error != nil {
		t.Fatalf("Create: %v", tx.Error)
	}
	if !called {
		t.Fatal("the caller-supplied ON CONFLICT builder was overwritten")
	}
	if sql := tx.Statement.SQL.String(); strings.Contains(sql, "ON DUPLICATE KEY UPDATE") {
		t.Fatalf("the dialect rewrite replaced the caller builder: %s", sql)
	}
}

func TestInitializeReportsAFailedConnection(t *testing.T) {
	sqlDB, _ := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return nil, nil, errors.New("no statement expected")
	})
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	_, err := gorm.Open(New(Config{Conn: sqlDB, ServerVersion: "7.0.0"}),
		&gorm.Config{Logger: logger.Discard})
	if err == nil {
		t.Fatal("gorm.Open accepted a closed pool")
	}
	if !strings.Contains(err.Error(), "open a connection") {
		t.Fatalf("error = %v, want the connection failure", err)
	}
}

func TestFailedInitializationLeavesTheCallersPoolUsable(t *testing.T) {
	sqlDB, _ := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return nil, nil, errors.New("catalog unavailable")
	})

	_, err := gorm.Open(New(Config{Conn: sqlDB, ServerVersion: "7.0.0"}), &gorm.Config{Logger: logger.Discard})
	if err == nil {
		t.Fatal("gorm.Open accepted a failing startup probe")
	}
	if !strings.Contains(err.Error(), "compatibility mode") {
		t.Fatalf("error = %v, want the compatibility-mode failure", err)
	}
	if pingErr := sqlDB.PingContext(context.Background()); pingErr != nil {
		t.Fatalf("the caller's pool was closed after a failed initialization: %v", pingErr)
	}
}

func TestWithConnBorrowsAndReturnsFromAPlainPool(t *testing.T) {
	sqlDB, target := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return []string{"n"}, [][]driver.Value{{int64(41)}}, nil
	})
	sqlDB.SetMaxOpenConns(1)

	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	value, err := WithConn(db, func(ctx context.Context, conn *sql.Conn) (int64, error) {
		var n int64
		err := conn.QueryRowContext(ctx, `SELECT 41`).Scan(&n)
		return n, err
	})
	if err != nil {
		t.Fatalf("WithConn: %v", err)
	}
	if value != 41 {
		t.Fatalf("WithConn value = %d, want 41", value)
	}
	if statements := target.statements(); len(statements) != 1 {
		t.Fatalf("executed %v, want one statement", statements)
	}
	if stats := sqlDB.Stats(); stats.InUse != 0 {
		t.Fatalf("the borrowed connection was not returned: in use %d", stats.InUse)
	}
}

func TestWithConnReusesTheCurrentConnection(t *testing.T) {
	sqlDB, _ := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return []string{"n"}, [][]driver.Value{{int64(1)}}, nil
	})
	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("borrow a connection: %v", err)
	}
	defer func() { _ = conn.Close() }()

	session := db.Session(&gorm.Session{})
	session.Statement.ConnPool = conn

	got, err := WithConn(session, func(_ context.Context, current *sql.Conn) (*sql.Conn, error) {
		return current, nil
	})
	if err != nil {
		t.Fatalf("WithConn: %v", err)
	}
	if got != conn {
		t.Fatalf("WithConn used %p, want the current connection %p", got, conn)
	}
	// The pinned connection must stay open: WithConn does not own it.
	if err := conn.PingContext(ctx); err != nil {
		t.Fatalf("WithConn closed the current connection: %v", err)
	}
}

func TestWithConnRejectsATransaction(t *testing.T) {
	sqlDB, _ := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return []string{"n"}, [][]driver.Value{{int64(1)}}, nil
	})
	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	tx, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	session := db.Session(&gorm.Session{})
	session.Statement.ConnPool = tx

	called := false
	_, err = WithConn(session, func(context.Context, *sql.Conn) (int, error) {
		called = true
		return 0, nil
	})
	if !errors.Is(err, errWithConnTx) {
		t.Fatalf("WithConn error = %v, want errWithConnTx", err)
	}
	if called {
		t.Fatal("WithConn ran the callback inside a transaction")
	}
}

func TestWithConnRejectsAPoolItCannotBorrowFrom(t *testing.T) {
	if _, err := WithConn[int]((*gorm.DB)(nil), func(context.Context, *sql.Conn) (int, error) {
		return 0, nil
	}); !errors.Is(err, errWithConnNoPool) {
		t.Fatalf("WithConn(nil) error = %v, want errWithConnNoPool", err)
	}

	db, _, _ := openStubDB(t, "", "")
	if _, err := WithConn[int](db, func(context.Context, *sql.Conn) (int, error) {
		return 0, nil
	}); !errors.Is(err, errWithConnNoPool) {
		t.Fatalf("WithConn on a bare gorm.ConnPool error = %v, want errWithConnNoPool", err)
	}
}

func TestWithConnHonorsACancelledContext(t *testing.T) {
	sqlDB, _ := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return []string{"n"}, [][]driver.Value{{int64(1)}}, nil
	})
	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	session := db.Session(&gorm.Session{Context: ctx})

	called := false
	if _, err := WithConn(session, func(context.Context, *sql.Conn) (int, error) {
		called = true
		return 0, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("WithConn error = %v, want context.Canceled", err)
	}
	if called {
		t.Fatal("WithConn ran the callback with a cancelled context")
	}
}

// WithConn must see through the wrapper GORM installs when PrepareStmt is
// enabled; otherwise every prepared session looks like an unknown pool.
func TestWithConnUnwrapsPreparedStatementPool(t *testing.T) {
	sqlDB, _ := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return []string{"n"}, [][]driver.Value{{int64(41)}}, nil
	})
	sqlDB.SetMaxOpenConns(1)
	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard, PrepareStmt: true})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if _, ok := db.Statement.ConnPool.(*gorm.PreparedStmtDB); !ok {
		t.Fatalf("ConnPool is %T, want *gorm.PreparedStmtDB", db.Statement.ConnPool)
	}

	value, err := WithConn(db, func(ctx context.Context, conn *sql.Conn) (int64, error) {
		var n int64
		err := conn.QueryRowContext(ctx, `SELECT 41`).Scan(&n)
		return n, err
	})
	if err != nil {
		t.Fatalf("WithConn: %v", err)
	}
	if value != 41 {
		t.Fatalf("WithConn value = %d, want 41", value)
	}
	if stats := sqlDB.Stats(); stats.InUse != 0 {
		t.Fatalf("the borrowed connection was not returned: in use %d", stats.InUse)
	}
}

// A transaction wrapped by PrepareStmt is still a transaction: WithConn must
// refuse rather than borrow a second connection outside it.
func TestWithConnRejectsPreparedTransaction(t *testing.T) {
	sqlDB, _ := openScriptedDB(t, func(string) ([]string, [][]driver.Value, error) {
		return nil, nil, errors.New("no query expected")
	})
	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard, PrepareStmt: true})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		_, err := WithConn(tx, func(context.Context, *sql.Conn) (int, error) {
			return 0, nil
		})
		return err
	})
	if !errors.Is(err, errWithConnTx) {
		t.Fatalf("WithConn error in a prepared transaction = %v, want errWithConnTx", err)
	}
}

// TestStructuredDriverConfigReachesGorm proves the v0.2.0-only driver options
// can be attached to a Config and passed through the Conn field without the
// dialector mirroring them.
func TestStructuredDriverConfigReachesGorm(t *testing.T) {
	cfg, err := obdriver.ParseDSN(
		"host=127.0.0.1 port=5432 user=app password=secret dbname=app sslmode=disable")
	if err != nil {
		t.Fatalf("ParseDSN: %v", err)
	}
	cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg.NoticeHandler = func(*obdriver.Error) {}
	cfg.PreparedBinaryResults = true

	connector, err := obdriver.NewConnectorFromConfig(*cfg)
	if err != nil {
		t.Fatalf("NewConnectorFromConfig: %v", err)
	}
	sqlDB := sql.OpenDB(connector)
	t.Cleanup(func() { _ = sqlDB.Close() })

	dialector := New(Config{
		Conn:                      sqlDB,
		SkipInitializeWithVersion: true,
	}).(*Dialector)
	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:               logger.Discard,
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if db.ConnPool != sqlDB {
		t.Fatalf("the structured pool did not reach GORM")
	}
}
