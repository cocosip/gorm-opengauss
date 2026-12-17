//go:build integration

// Package integration_test contains the live openGauss acceptance suite. It
// runs only with -tags=integration and an OPENGAUSS_DSN in the environment; a
// missing DSN is a skip, never a pass.
package integration_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	obdriver "github.com/cocosip/go-opengauss"
	"github.com/cocosip/go-opengauss/hstore"
	"github.com/cocosip/gorm-opengauss"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// account is the main model of the suite. The unique index on Name is what the
// duplicate-key translation test needs.
type account struct {
	ID        uint64          `gorm:"primaryKey"`
	Name      string          `gorm:"size:50;not null;uniqueIndex"`
	Balance   int64           `gorm:"not null;default:0"`
	Active    bool            `gorm:"not null;default:true"`
	Score     float64         `gorm:"precision:12;scale:2"`
	Payload   opengauss.Bytea `gorm:"type:bytea"`
	Note      string          `gorm:"comment:integration note"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (account) TableName() string { return "og_it_accounts" }

// ledger is the child model for association and transaction tests.
type ledger struct {
	ID        uint64 `gorm:"primaryKey"`
	AccountID uint64 `gorm:"not null;index"`
	Amount    int64  `gorm:"not null"`
}

func (ledger) TableName() string { return "og_it_ledgers" }

// invoice and invoiceLine exercise has-many key propagation: the parent key is
// read back by RETURNING and written into the child rows.
type invoice struct {
	ID     uint64        `gorm:"primaryKey"`
	Number string        `gorm:"size:20;not null"`
	Lines  []invoiceLine `gorm:"foreignKey:InvoiceID"`
}

func (invoice) TableName() string { return "og_it_invoices" }

type invoiceLine struct {
	ID        uint64 `gorm:"primaryKey"`
	InvoiceID int64  `gorm:"not null;index"`
	Amount    int64  `gorm:"not null"`
}

func (invoiceLine) TableName() string { return "og_it_invoice_lines" }

// counter exercises the uint64 boundary and the text form of numeric.
type counter struct {
	ID    uint64 `gorm:"primaryKey"`
	Value uint64 `gorm:"not null"`
}

func (counter) TableName() string { return "og_it_counters" }

// document exercises a text-valued jsonb column.
type document struct {
	ID      uint64 `gorm:"primaryKey"`
	Payload string `gorm:"type:jsonb"`
}

func (document) TableName() string { return "og_it_documents" }

// vectorDocument exercises a vector column: vectors bind and scan as text.
type vectorDocument struct {
	ID        uint64 `gorm:"primaryKey"`
	Embedding string `gorm:"type:vector(3)"`
}

func (vectorDocument) TableName() string { return "og_it_vectors" }

// rawDocument carries a plain []byte on a bytea column: since driver v0.1.3 a
// []byte parameter is a bytea value, so opengauss.Bytea is no longer required.
type rawDocument struct {
	ID   uint64 `gorm:"primaryKey"`
	Data []byte `gorm:"type:bytea"`
}

func (rawDocument) TableName() string { return "og_it_raw_documents" }

// arrayDocument carries the driver's typed arrays behind a column tag.
type arrayDocument struct {
	ID    uint64               `gorm:"primaryKey"`
	Nums  obdriver.Int64Array  `gorm:"type:bigint[]"`
	Names obdriver.StringArray `gorm:"type:text[]"`
}

func (arrayDocument) TableName() string { return "og_it_arrays" }

// hstoreDocument exercises the driver's hstore value type. GORM assigns no
// column type to the map, so the tag is required, like an array.
type hstoreDocument struct {
	ID    uint64        `gorm:"primaryKey"`
	Attrs hstore.Hstore `gorm:"type:hstore"`
}

func (hstoreDocument) TableName() string { return "og_it_hstore" }

// nullTimeDocument exercises the driver's nullable timestamp value.
type nullTimeDocument struct {
	ID uint64 `gorm:"primaryKey"`
	At obdriver.NullTime
}

func (nullTimeDocument) TableName() string { return "og_it_nulltime" }

// binaryDocument exercises prepared statements with binary results.
type binaryDocument struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:20"`
	Data []byte `gorm:"type:bytea"`
}

func (binaryDocument) TableName() string { return "og_it_binary" }

// quotedDocument uses names that require quoting, including a reserved word.
type quotedDocument struct {
	ID         uint64 `gorm:"primaryKey"`
	Select     string `gorm:"column:select;size:20"`
	MixedLabel string `gorm:"column:MixedLabel;size:20"`
}

func (quotedDocument) TableName() string { return "og_it_Quoted" }

// declaredDocument is used by the declared compatibility-mode test. Its table
// name and one column require quoting in every mode.
type declaredDocument struct {
	ID     uint64 `gorm:"primaryKey"`
	Name   string `gorm:"size:20"`
	Select string `gorm:"column:select;size:20"`
}

func (declaredDocument) TableName() string { return "og_it_Declared" }

// columnOpsModel is used by the live rename/drop column migration test.
type columnOpsModel struct {
	ID      uint64 `gorm:"primaryKey"`
	OldName string `gorm:"size:20"`
}

func (columnOpsModel) TableName() string { return "og_it_column_ops" }

// commentV1 and commentV2 share a table and differ only in a column comment.
// The new comment carries a quote and a backslash to exercise COMMENT quoting.
type commentV1 struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:20;comment:old comment"`
}

func (commentV1) TableName() string { return "og_it_comment_sync" }

type commentV2 struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:20;comment:new 'quoted' \\ comment"`
}

func (commentV2) TableName() string { return "og_it_comment_sync" }

// migrationV1 and migrationV2 describe the same table before and after an
// incremental AutoMigrate: a widened column and two new ones.
type migrationV1 struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:20"`
	Extra string `gorm:"size:10"`
}

func (migrationV1) TableName() string { return "og_it_migrations" }

type migrationV2 struct {
	ID    uint64 `gorm:"primaryKey"`
	Name  string `gorm:"size:20;index"`
	Extra string `gorm:"size:100"`
	Added int64  `gorm:"not null;default:7"`
	Flag  bool   `gorm:"not null;default:false"`
}

func (migrationV2) TableName() string { return "og_it_migrations" }

var (
	dsn  string
	db   *gorm.DB
	caps *captureLogger
)

// captureLogger records every executed statement so a test can assert what
// AutoMigrate did or did not emit.
type captureLogger struct {
	logger.Interface
	mu  sync.Mutex
	sql []string
}

func (l *captureLogger) LogMode(logger.LogLevel) logger.Interface { return l }

func (l *captureLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	statement, _ := fc()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sql = append(l.sql, statement)
}

func (l *captureLogger) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sql = nil
}

func (l *captureLogger) statements() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.sql...)
}

func TestMain(m *testing.M) {
	dsn = os.Getenv("OPENGAUSS_DSN")
	if dsn == "" {
		os.Exit(m.Run())
	}

	caps = &captureLogger{Interface: logger.Discard}
	var err error
	db, err = gorm.Open(opengauss.Open(dsn), &gorm.Config{
		Logger:         caps,
		TranslateError: true,
	})
	if err != nil {
		panic("gorm.Open: " + err.Error())
	}

	dropTables()
	code := m.Run()
	dropTables()
	os.Exit(code)
}

func dropTables() {
	if db == nil {
		return
	}
	for _, table := range []string{
		"og_it_invoice_lines", "og_it_invoices", "og_it_counters", "og_it_documents",
		"og_it_vectors", "og_it_arrays", "og_it_raw_documents", "og_it_migrations",
		"og_it_ledgers", "og_it_accounts",
	} {
		_ = db.Exec("DROP TABLE IF EXISTS " + table + " CASCADE").Error
	}
}

// requireDSN skips a test when no server is configured.
func requireDSN(t *testing.T) {
	t.Helper()
	if dsn == "" {
		t.Skip("OPENGAUSS_DSN is not set")
	}
}

func requireCleanTables(t *testing.T) {
	t.Helper()
	requireDSN(t)
	dropTables()
	if err := db.AutoMigrate(&account{}, &ledger{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
}

func TestOpenGaussServerIdentity(t *testing.T) {
	requireDSN(t)

	dialector, ok := db.Dialector.(*opengauss.Dialector)
	if !ok {
		t.Fatalf("dialector is %T", db.Dialector)
	}

	if dialector.ServerVersion() == "" {
		t.Fatalf("the dialect recorded no server version")
	}
	if mode := dialector.CompatibilityMode(); mode == "" {
		t.Fatalf("the dialect recorded no compatibility mode")
	} else {
		t.Logf("openGauss %s, database compatibility %s", dialector.ServerVersion(), mode)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB(): %v", err)
	}
	if err := sqlDB.PingContext(context.Background()); err != nil {
		t.Fatalf("ping: %v", err)
	}
}

// TestOpenGaussCompatibilityBoundaries pins the two mode-dependent server
// semantics the dialector documents instead of emulating: A turns an empty
// string into NULL and B rounds a bare numeric to its decimal(10,0) spelling.
func TestOpenGaussCompatibilityBoundaries(t *testing.T) {
	requireDSN(t)
	mode := compatibilityMode(t)

	var emptyIsNull bool
	if err := db.Raw("SELECT ''::text IS NULL").Scan(&emptyIsNull).Error; err != nil {
		t.Fatalf("empty-string query: %v", err)
	}
	if emptyIsNull != (mode == "A") {
		t.Fatalf("empty string IS NULL = %v in mode %s, want %v", emptyIsNull, mode, mode == "A")
	}

	var numeric string
	if err := db.Raw("SELECT 1.5::numeric::text").Scan(&numeric).Error; err != nil {
		t.Fatalf("bare numeric query: %v", err)
	}
	wantNumeric := "1.5"
	if mode == "B" {
		wantNumeric = "2"
	}
	if numeric != wantNumeric {
		t.Fatalf("1.5::numeric::text = %q in mode %s, want %q", numeric, mode, wantNumeric)
	}
}

func TestOpenGaussCreateReadUpdateDelete(t *testing.T) {
	requireCleanTables(t)

	created := account{
		Name:    "alice",
		Balance: 100,
		Active:  true,
		Score:   12.5,
		Payload: opengauss.Bytea{0x00, 0xff, 0x41},
		Note:    "first",
	}
	if err := db.Create(&created).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.ID == 0 {
		t.Fatalf("Create did not populate the generated key")
	}

	var loaded account
	if err := db.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.Name != created.Name || loaded.Balance != created.Balance || !loaded.Active {
		t.Fatalf("read back %+v, want %+v", loaded, created)
	}
	if !bytes.Equal(loaded.Payload, created.Payload) {
		t.Fatalf("bytea round trip = % x, want % x", loaded.Payload, created.Payload)
	}
	if loaded.CreatedAt.IsZero() || loaded.UpdatedAt.IsZero() {
		t.Fatalf("timestamps were not populated: %+v", loaded)
	}

	if err := db.Model(&loaded).Updates(map[string]any{"balance": 250, "note": "second"}).Error; err != nil {
		t.Fatalf("Updates: %v", err)
	}
	if err := db.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("First after update: %v", err)
	}
	if loaded.Balance != 250 || loaded.Note != "second" {
		t.Fatalf("update did not stick: %+v", loaded)
	}

	if err := db.Delete(&account{}, created.ID).Error; err != nil {
		t.Fatalf("Delete: %v", err)
	}
	var count int64
	if err := db.Model(&account{}).Where("id = ?", created.ID).Count(&count).Error; err != nil {
		t.Fatalf("Count: %v", err)
	}
	if count != 0 {
		t.Fatalf("row survived Delete")
	}
}

func TestOpenGaussGeneratedKeysKeepInputOrder(t *testing.T) {
	requireCleanTables(t)

	accounts := []account{{Name: "b1"}, {Name: "b2"}, {Name: "b3"}}
	if err := db.Create(&accounts).Error; err != nil {
		t.Fatalf("batch Create: %v", err)
	}
	for i, created := range accounts {
		if created.ID == 0 {
			t.Fatalf("batch Create left row %d without a key", i)
		}
		if i > 0 && created.ID <= accounts[i-1].ID {
			t.Fatalf("keys are not in input order: %v", []uint64{accounts[0].ID, accounts[1].ID, accounts[2].ID})
		}
	}

	more := []account{{Name: "c1"}, {Name: "c2"}}
	if err := db.Create(&more).Error; err != nil {
		t.Fatalf("second batch Create: %v", err)
	}
	if more[0].ID == 0 || more[1].ID == 0 {
		t.Fatalf("second batch left keys unset: %+v", more)
	}

	// Save on rows that already have a key is an upsert. It must update them;
	// reading back generated values is impossible in this mode (see the upsert
	// test), so only the stored state is asserted.
	for i := range accounts {
		accounts[i].Balance = int64(i + 1)
	}
	if err := db.Save(&accounts).Error; err != nil {
		t.Fatalf("Save existing rows: %v", err)
	}
	for i, saved := range accounts {
		var loaded account
		if err := db.First(&loaded, saved.ID).Error; err != nil {
			t.Fatalf("First(%d): %v", saved.ID, err)
		}
		if loaded.Balance != int64(i+1) {
			t.Fatalf("Save did not update row %d: %+v", i, loaded)
		}
	}
}

func TestOpenGaussUpsert(t *testing.T) {
	requireCleanTables(t)

	original := account{Name: "upsert", Balance: 1}
	if err := db.Create(&original).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}

	update := account{ID: original.ID, Name: "upsert", Balance: 99}
	err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"balance"}),
	}).Create(&update).Error
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}

	var loaded account
	if err := db.First(&loaded, original.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.Balance != 99 {
		t.Fatalf("upsert did not update the row: %+v", loaded)
	}

	duplicate := account{ID: original.ID, Name: "duplicate", Balance: 5}
	err = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&duplicate).Error
	if err != nil {
		t.Fatalf("upsert do nothing: %v", err)
	}
	if err := db.First(&loaded, original.ID).Error; err != nil {
		t.Fatalf("First after do nothing: %v", err)
	}
	if loaded.Name != "upsert" {
		t.Fatalf("do nothing overwrote the row: %+v", loaded)
	}
}

func TestOpenGaussTransactionAndSavepoint(t *testing.T) {
	requireCleanTables(t)

	err := db.Transaction(func(tx *gorm.DB) error {
		owner := account{Name: "tx-owner"}
		if err := tx.Create(&owner).Error; err != nil {
			return err
		}
		if err := tx.Create(&ledger{AccountID: owner.ID, Amount: 10}).Error; err != nil {
			return err
		}

		if err := tx.SavePoint("after_ledger").Error; err != nil {
			return err
		}
		if err := tx.Create(&ledger{AccountID: owner.ID, Amount: 20}).Error; err != nil {
			return err
		}
		if err := tx.RollbackTo("after_ledger").Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Transaction: %v", err)
	}

	var ledgers []ledger
	if err := db.Find(&ledgers).Error; err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(ledgers) != 1 || ledgers[0].Amount != 10 {
		t.Fatalf("savepoint rollback kept %v, want one row of amount 10", ledgers)
	}

	// A failing transaction must roll back completely.
	wantErr := errors.New("rollback on purpose")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&account{Name: "rollback-me"}).Error; err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("Transaction error = %v, want %v", err, wantErr)
	}
	var count int64
	if err := db.Model(&account{}).Where("name = ?", "rollback-me").Count(&count).Error; err != nil {
		t.Fatalf("Count: %v", err)
	}
	if count != 0 {
		t.Fatalf("rolled-back row survived")
	}
}

func TestOpenGaussAutoMigrateIsIdempotent(t *testing.T) {
	requireCleanTables(t)

	caps.reset()
	if err := db.AutoMigrate(&account{}, &ledger{}); err != nil {
		for _, statement := range caps.statements() {
			t.Logf("after: %s", statement)
		}
		t.Fatalf("second AutoMigrate: %v", err)
	}
	for _, statement := range caps.statements() {
		trimmed := strings.ToUpper(strings.TrimSpace(statement))
		// A repeated AutoMigrate must not re-issue DDL of any kind, including the
		// column comments it emitted on the first run.
		if strings.HasPrefix(trimmed, "ALTER TABLE") || strings.HasPrefix(trimmed, "COMMENT ON") {
			t.Fatalf("a second AutoMigrate emitted %q", statement)
		}
	}
}

func TestOpenGaussUpsertFieldAndErrorTranslation(t *testing.T) {
	requireCleanTables(t)

	first := account{Name: "unique-name"}
	if err := db.Create(&first).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}

	duplicate := account{Name: "unique-name"}
	err := db.Create(&duplicate).Error
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("duplicate error = %v, want gorm.ErrDuplicatedKey", err)
	}
}

// TestOpenGaussErrorTranslationConstraints covers the two remaining SQLSTATE
// mappings live: a foreign-key violation (23503) and a check violation
// (23514), both through GORM's TranslateError path.
func TestOpenGaussErrorTranslationConstraints(t *testing.T) {
	requireDSN(t)
	const (
		parent = "og_it_err_parent"
		child  = "og_it_err_child"
	)
	cleanup := func() {
		_ = db.Exec("DROP TABLE IF EXISTS " + child).Error
		_ = db.Exec("DROP TABLE IF EXISTS " + parent).Error
	}
	cleanup()
	t.Cleanup(cleanup)

	if err := db.Exec("CREATE TABLE " + parent + " (id integer PRIMARY KEY)").Error; err != nil {
		t.Fatalf("CREATE TABLE parent: %v", err)
	}
	if err := db.Exec("CREATE TABLE " + child + " (id integer PRIMARY KEY, " +
		"parent_id integer NOT NULL REFERENCES " + parent + "(id), " +
		"amount integer NOT NULL CHECK (amount > 0))").Error; err != nil {
		t.Fatalf("CREATE TABLE child: %v", err)
	}
	if err := db.Exec("INSERT INTO " + parent + " (id) VALUES (1)").Error; err != nil {
		t.Fatalf("seed parent: %v", err)
	}

	err := db.Exec("INSERT INTO " + child + " (id, parent_id, amount) VALUES (1, 999, 10)").Error
	if !errors.Is(err, gorm.ErrForeignKeyViolated) {
		t.Fatalf("foreign key violation error = %v, want gorm.ErrForeignKeyViolated", err)
	}
	err = db.Exec("INSERT INTO " + child + " (id, parent_id, amount) VALUES (2, 1, 0)").Error
	if !errors.Is(err, gorm.ErrCheckConstraintViolated) {
		t.Fatalf("check violation error = %v, want gorm.ErrCheckConstraintViolated", err)
	}
}

func TestOpenGaussPaginationAndLocking(t *testing.T) {
	requireCleanTables(t)

	for i := 0; i < 5; i++ {
		if err := db.Create(&account{Name: "page-" + string(rune('a'+i)), Balance: int64(i)}).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	var page []account
	if err := db.Order("balance").Limit(2).Offset(1).Find(&page).Error; err != nil {
		t.Fatalf("paged Find: %v", err)
	}
	if len(page) != 2 || page[0].Balance != 1 || page[1].Balance != 2 {
		t.Fatalf("pagination returned %+v", page)
	}

	var locked []account
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Limit(1).Find(&locked).Error; err != nil {
		t.Fatalf("FOR UPDATE: %v", err)
	}
	if err := db.Clauses(clause.Locking{Strength: "SHARE"}).Limit(1).Find(&locked).Error; err != nil {
		t.Fatalf("FOR SHARE: %v", err)
	}
	if err := db.Clauses(clause.Locking{Strength: "KEY SHARE"}).Limit(1).Find(&locked).Error; err != nil {
		t.Fatalf("FOR KEY SHARE: %v", err)
	}
	if err := db.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Limit(1).Find(&locked).Error; err != nil {
		t.Fatalf("FOR UPDATE SKIP LOCKED: %v", err)
	}
}

// TestOpenGaussUpsertReturnsKey pins the mode difference: PG/A/C/D return the
// existing row's generated key from an upsert, while B cannot return it.
func TestOpenGaussUpsertReturnsKey(t *testing.T) {
	requireCleanTables(t)

	existing := account{Name: "key-return", Balance: 1}
	if err := db.Create(&existing).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	upserted := account{Name: "key-return", Balance: 2}
	if err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.Assignments(map[string]any{"balance": 2}),
	}).Create(&upserted).Error; err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if compatibilityMode(t) == "B" {
		if upserted.ID != 0 {
			t.Fatalf("B-mode upsert returned generated key %d; the documented boundary changed", upserted.ID)
		}
		return
	}
	if upserted.ID != existing.ID {
		t.Fatalf("upsert returned key %d, want %d", upserted.ID, existing.ID)
	}
}

func TestOpenGaussAssociationKeyPropagation(t *testing.T) {
	requireDSN(t)
	dropTables()
	if err := db.AutoMigrate(&invoice{}, &invoiceLine{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	parent := invoice{
		Number: "INV-1",
		Lines:  []invoiceLine{{Amount: 10}, {Amount: 20}},
	}
	if err := db.Create(&parent).Error; err != nil {
		t.Fatalf("Create with associations: %v", err)
	}
	if parent.ID == 0 {
		t.Fatalf("the parent key was not populated")
	}
	for i, line := range parent.Lines {
		if line.InvoiceID != int64(parent.ID) {
			t.Fatalf("line %d carries InvoiceID %d, want %d", i, line.InvoiceID, parent.ID)
		}
	}

	var loaded invoice
	if err := db.Preload("Lines").First(&loaded, parent.ID).Error; err != nil {
		t.Fatalf("Preload: %v", err)
	}
	if len(loaded.Lines) != 2 {
		t.Fatalf("preloaded %d lines, want 2", len(loaded.Lines))
	}
}

func TestOpenGaussUint64BoundaryAndTextValues(t *testing.T) {
	requireDSN(t)
	dropTables()
	if err := db.AutoMigrate(&counter{}, &document{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	created := counter{Value: math.MaxUint64}
	if err := db.Create(&created).Error; err != nil {
		t.Fatalf("Create max uint64: %v", err)
	}
	if created.ID == 0 {
		t.Fatalf("the uint64 key was not populated")
	}

	var loaded counter
	if err := db.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.Value != math.MaxUint64 {
		t.Fatalf("value round trip = %d, want %d", loaded.Value, uint64(math.MaxUint64))
	}

	// numeric arrives as text, which scans into a string unchanged.
	var asText string
	if err := db.Raw("SELECT value FROM og_it_counters WHERE id = ?", created.ID).Scan(&asText).Error; err != nil {
		t.Fatalf("text scan: %v", err)
	}
	if asText != "18446744073709551615" {
		t.Fatalf("text form = %q", asText)
	}

	stored := document{Payload: `{"a":1,"b":"text"}`}
	if err := db.Create(&stored).Error; err != nil {
		t.Fatalf("Create jsonb: %v", err)
	}
	var loadedDocument document
	if err := db.First(&loadedDocument, stored.ID).Error; err != nil {
		t.Fatalf("First jsonb: %v", err)
	}
	// jsonb is normalised by the server, so the payload is compared as JSON.
	var wantPayload, gotPayload map[string]any
	if err := json.Unmarshal([]byte(stored.Payload), &wantPayload); err != nil {
		t.Fatalf("unmarshal the written payload: %v", err)
	}
	if err := json.Unmarshal([]byte(loadedDocument.Payload), &gotPayload); err != nil {
		t.Fatalf("unmarshal the read payload: %v", err)
	}
	if !reflect.DeepEqual(wantPayload, gotPayload) {
		t.Fatalf("jsonb round trip = %q", loadedDocument.Payload)
	}

	// A jsonb filter written with ->> keeps the statement free of the "?"
	// operator, so placeholders stay unambiguous.
	var count int64
	if err := db.Model(&document{}).Where("payload->>'a' = ?", "1").Count(&count).Error; err != nil {
		t.Fatalf("jsonb filter: %v", err)
	}
	if count != 1 {
		t.Fatalf("jsonb filter matched %d rows, want 1", count)
	}
}

func TestOpenGaussIncrementalAutoMigrate(t *testing.T) {
	requireDSN(t)
	dropTables()
	if err := db.AutoMigrate(&migrationV1{}); err != nil {
		t.Fatalf("first AutoMigrate: %v", err)
	}
	if err := db.Create(&migrationV1{Name: "existing", Extra: "x"}).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := db.AutoMigrate(&migrationV2{}); err != nil {
		t.Fatalf("second AutoMigrate: %v", err)
	}

	columns, err := db.Migrator().ColumnTypes(&migrationV2{})
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	types := make(map[string]string, len(columns))
	fullTypes := make(map[string]string, len(columns))
	defaults := make(map[string]string, len(columns))
	for _, column := range columns {
		types[column.Name()] = normalizeForTest(column.DatabaseTypeName())
		full, _ := column.ColumnType()
		fullTypes[column.Name()] = normalizeForTest(full)
		if value, ok := column.DefaultValue(); ok {
			defaults[column.Name()] = value
		}
	}
	if types["extra"] != "varchar" || fullTypes["extra"] != "character varying(100)" {
		t.Fatalf("extra types = %q / %q, want varchar / character varying(100)", types["extra"], fullTypes["extra"])
	}
	if _, ok := types["added"]; !ok {
		t.Fatalf("column added is missing: %v", types)
	}
	if defaults["added"] != "7" {
		t.Fatalf("added default = %q, want 7", defaults["added"])
	}

	var seeded migrationV2
	if err := db.Where("name = ?", "existing").First(&seeded).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if seeded.Added != 7 {
		t.Fatalf("existing row got added = %d, want the default 7", seeded.Added)
	}

	// A third run must be a no-op again.
	caps.reset()
	if err := db.AutoMigrate(&migrationV2{}); err != nil {
		t.Fatalf("third AutoMigrate: %v", err)
	}
	for _, statement := range caps.statements() {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(statement)), "ALTER TABLE") {
			t.Fatalf("a repeated AutoMigrate emitted %q", statement)
		}
	}
}

func TestOpenGaussMigratorIntrospection(t *testing.T) {
	requireDSN(t)
	dropTables()
	if err := db.AutoMigrate(&migrationV2{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	migrator := db.Migrator()
	if !migrator.HasTable(&migrationV2{}) {
		t.Fatalf("HasTable reports false")
	}
	if !migrator.HasColumn(&migrationV2{}, "Extra") {
		t.Fatalf("HasColumn reports false for a Go field name")
	}
	if !migrator.HasColumn(&migrationV2{}, "extra") {
		t.Fatalf("HasColumn reports false for a column name")
	}

	indexes, err := migrator.GetIndexes(&migrationV2{})
	if err != nil {
		t.Fatalf("GetIndexes: %v", err)
	}
	var found bool
	for _, index := range indexes {
		if index.Name() == "idx_og_it_migrations_name" {
			found = true
			if columns := index.Columns(); len(columns) != 1 || columns[0] != "name" {
				t.Fatalf("index columns = %v", columns)
			}
			if unique, ok := index.Unique(); !ok || unique {
				t.Fatalf("index unique = %v/%v, want false", unique, ok)
			}
		}
	}
	if !found {
		t.Fatalf("GetIndexes did not report the index: %v", indexes)
	}
	if !migrator.HasIndex(&migrationV2{}, "idx_og_it_migrations_name") {
		t.Fatalf("HasIndex reports false")
	}

	if err := migrator.RenameIndex(&migrationV2{}, "idx_og_it_migrations_name", "idx_renamed_name"); err != nil {
		t.Fatalf("RenameIndex: %v", err)
	}
	if !migrator.HasIndex(&migrationV2{}, "idx_renamed_name") {
		t.Fatalf("the renamed index is not visible")
	}
	if err := migrator.DropIndex(&migrationV2{}, "idx_renamed_name"); err != nil {
		t.Fatalf("DropIndex: %v", err)
	}
	if migrator.HasIndex(&migrationV2{}, "idx_renamed_name") {
		t.Fatalf("the dropped index is still visible")
	}

	tableType, err := migrator.TableType(&migrationV2{})
	if err != nil {
		t.Fatalf("TableType: %v", err)
	}
	if tableType == nil || tableType.Type() != "BASE TABLE" {
		t.Fatalf("TableType = %v", tableType)
	}
}

// TestOpenGaussRenameAndDropColumn covers the two column DDL helpers inherited
// from GORM's generic migrator live.
func TestOpenGaussRenameAndDropColumn(t *testing.T) {
	requireDSN(t)
	t.Cleanup(func() { _ = db.Migrator().DropTable(&columnOpsModel{}) })
	if err := db.Migrator().DropTable(&columnOpsModel{}); err != nil {
		t.Fatalf("DropTable: %v", err)
	}
	if err := db.AutoMigrate(&columnOpsModel{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	if !db.Migrator().HasColumn(&columnOpsModel{}, "old_name") {
		t.Fatalf("old_name column is missing after AutoMigrate")
	}
	if err := db.Migrator().RenameColumn(&columnOpsModel{}, "old_name", "renamed"); err != nil {
		t.Fatalf("RenameColumn: %v", err)
	}
	if db.Migrator().HasColumn(&columnOpsModel{}, "old_name") {
		t.Fatalf("old_name still exists after RenameColumn")
	}
	if !db.Migrator().HasColumn(&columnOpsModel{}, "renamed") {
		t.Fatalf("renamed column is missing after RenameColumn")
	}
	if err := db.Migrator().DropColumn(&columnOpsModel{}, "renamed"); err != nil {
		t.Fatalf("DropColumn: %v", err)
	}
	if db.Migrator().HasColumn(&columnOpsModel{}, "renamed") {
		t.Fatalf("renamed column still exists after DropColumn")
	}
}

// TestOpenGaussAutoMigrateUpdatesColumnComment covers changing an existing
// column comment live, including a quote and a backslash, and keeps the
// unchanged-comment run idempotent.
func TestOpenGaussAutoMigrateUpdatesColumnComment(t *testing.T) {
	requireDSN(t)
	t.Cleanup(func() { _ = db.Migrator().DropTable(&commentV2{}) })
	if err := db.Migrator().DropTable(&commentV2{}); err != nil {
		t.Fatalf("DropTable: %v", err)
	}
	if err := db.AutoMigrate(&commentV1{}); err != nil {
		t.Fatalf("AutoMigrate v1: %v", err)
	}
	comment := func() string {
		columns, err := db.Migrator().ColumnTypes(&commentV2{})
		if err != nil {
			t.Fatalf("ColumnTypes: %v", err)
		}
		for _, column := range columns {
			if column.Name() == "name" {
				if value, ok := column.Comment(); ok {
					return value
				}
			}
		}
		t.Fatalf("column name not found")
		return ""
	}
	if got := comment(); got != "old comment" {
		t.Fatalf("initial comment = %q, want %q", got, "old comment")
	}

	caps.reset()
	if err := db.AutoMigrate(&commentV2{}); err != nil {
		t.Fatalf("AutoMigrate v2: %v", err)
	}
	const updated = "new 'quoted' \\ comment"
	if got := comment(); got != updated {
		t.Fatalf("updated comment = %q, want %q", got, updated)
	}
	emitted := false
	for _, statement := range caps.statements() {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(statement)), "COMMENT ON COLUMN") {
			emitted = true
		}
	}
	if !emitted {
		t.Fatalf("AutoMigrate did not emit COMMENT ON COLUMN for the changed comment: %v", caps.statements())
	}

	caps.reset()
	if err := db.AutoMigrate(&commentV2{}); err != nil {
		t.Fatalf("third AutoMigrate: %v", err)
	}
	for _, statement := range caps.statements() {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(statement)), "COMMENT ON") {
			t.Fatalf("unchanged comment emitted %q", statement)
		}
	}
}

// normalizeForTest lower-cases a catalog type name so assertions read naturally.
func normalizeForTest(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func TestOpenGaussVectorRoundTrip(t *testing.T) {
	requireDSN(t)
	dropTables()

	// The vector type is a kernel type on 7.x and may be absent on a minimal
	// install; a missing type is a skip, not a pass.
	var vectorTypes int64
	if err := db.Raw(`SELECT count(*) FROM pg_type WHERE typname = 'vector'`).Scan(&vectorTypes).Error; err != nil {
		t.Fatalf("pg_type: %v", err)
	}
	if vectorTypes == 0 {
		t.Skip("this server has no vector type")
	}

	if err := db.AutoMigrate(&vectorDocument{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	created := vectorDocument{Embedding: "[1,2,3]"}
	if err := db.Create(&created).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.ID == 0 {
		t.Fatalf("the key was not populated")
	}

	var loaded vectorDocument
	if err := db.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if loaded.Embedding != "[1,2,3]" {
		t.Fatalf("vector round trip = %q, want [1,2,3]", loaded.Embedding)
	}

	// The L2 distance operator keeps the statement free of placeholders of its
	// own. In a B-compatibility database <=> is MySQL's null-safe equality, so
	// the cosine spelling is shadowed there; <-> is unambiguous.
	var distance float64
	if err := db.Raw(`SELECT embedding <-> '[1,2,3]' FROM og_it_vectors WHERE id = ?`,
		created.ID).Scan(&distance).Error; err != nil {
		t.Fatalf("distance query: %v", err)
	}
	if distance != 0 {
		t.Fatalf("distance to itself = %v, want 0", distance)
	}

	caps.reset()
	if err := db.AutoMigrate(&vectorDocument{}); err != nil {
		t.Fatalf("second AutoMigrate: %v", err)
	}
	for _, statement := range caps.statements() {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(statement)), "ALTER TABLE") {
			t.Fatalf("a repeated AutoMigrate emitted %q", statement)
		}
	}
}

// compatibilityMode reports the database compatibility mode recorded at
// initialization, or "" when it is unknown.
func compatibilityMode(t *testing.T) string {
	t.Helper()
	dialector, ok := db.Dialector.(*opengauss.Dialector)
	if !ok {
		t.Fatalf("dialector is %T", db.Dialector)
	}
	return dialector.CompatibilityMode()
}

// TestOpenGaussUpsertCannotReturnInCompatibilityB records a server limitation
// that no dialect-level workaround can remove: a B-compatibility database
// rewrites ON CONFLICT into INSERT ... ON DUPLICATE KEY UPDATE internally and
// then refuses RETURNING, whichever spelling the client sends.
func TestOpenGaussUpsertCannotReturnInCompatibilityB(t *testing.T) {
	requireCleanTables(t)
	if mode := compatibilityMode(t); mode != "B" {
		t.Skipf("compatibility mode is %q, not B", mode)
	}

	err := db.Exec(`INSERT INTO og_it_accounts (id, name) VALUES (1, 'probe')
		ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name RETURNING id`).Error
	if err == nil {
		t.Fatalf("the server accepted ON CONFLICT ... RETURNING; the documented boundary changed")
	}
	if !strings.Contains(err.Error(), "0A000") {
		t.Fatalf("error = %v, want SQLSTATE 0A000", err)
	}

	// The dialect's own path executes the upsert without RETURNING, so the row
	// is written but a generated key cannot be read back.
	created := account{Name: "upsert-no-key"}
	if err := db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&created).Error; err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if created.ID != 0 {
		t.Fatalf("a generated key was populated (%d); the documented limitation changed", created.ID)
	}
	var count int64
	if err := db.Model(&account{}).Where("name = ?", "upsert-no-key").Count(&count).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("the upsert wrote %d rows, want 1", count)
	}

	// The documented workaround: read the row back through a unique key.
	var loaded account
	if err := db.Where("name = ?", "upsert-no-key").First(&loaded).Error; err != nil {
		t.Fatalf("read back: %v", err)
	}
	if loaded.ID == 0 {
		t.Fatalf("the stored row has no id")
	}
}

// TestOpenGaussVectorDistanceOperators pins the operators and function forms
// that work on a vector column, and the one that silently does not.
func TestOpenGaussVectorDistanceOperators(t *testing.T) {
	requireDSN(t)

	var vectorTypes int64
	if err := db.Raw(`SELECT count(*) FROM pg_type WHERE typname = 'vector'`).Scan(&vectorTypes).Error; err != nil {
		t.Fatalf("pg_type: %v", err)
	}
	if vectorTypes == 0 {
		t.Skip("this server has no vector type")
	}

	dropTables()
	if err := db.AutoMigrate(&vectorDocument{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	created := vectorDocument{Embedding: "[1,2,3]"}
	if err := db.Create(&created).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}

	probe := func(expression string) (value, typeName string) {
		t.Helper()
		err := db.Raw(`SELECT (`+expression+`)::text, pg_typeof(`+expression+`)::text
			FROM og_it_vectors WHERE id = ?`, created.ID).Row().Scan(&value, &typeName)
		if err != nil {
			t.Fatalf("%s: %v", expression, err)
		}
		return value, typeName
	}

	cases := []struct {
		expression string
		want       string
	}{
		{`embedding <-> '[1,2,3]'`, "0"},                               // L2 distance
		{`embedding <#> '[1,2,3]'`, "-14"},                             // negative inner product
		{`l2_distance(embedding, '[1,2,3]')`, "0"},                     // function form
		{`cosine_distance(embedding, '[1,2,3]')`, "0"},                 // function form
		{`inner_product(embedding, '[1,2,3]')`, "14"},                  // function form
		{`vector_negative_inner_product(embedding, '[1,2,3]')`, "-14"}, // function form
	}
	for _, testCase := range cases {
		value, typeName := probe(testCase.expression)
		if value != testCase.want {
			t.Fatalf("%s = %s, want %s", testCase.expression, value, testCase.want)
		}
		if typeName != "double precision" {
			t.Fatalf("%s type = %s, want double precision", testCase.expression, typeName)
		}
	}

	if compatibilityMode(t) != "B" {
		// In other modes <=> may be the vector cosine-distance operator; only
		// the B-mode meaning is asserted here.
		return
	}
	// In a B-compatibility database <=> is MySQL's null-safe equality: it
	// returns boolean and would sort silently instead of by distance.
	same, sameType := probe(`embedding <=> '[1,2,3]'`)
	other, otherType := probe(`embedding <=> '[3,2,1]'`)
	if sameType != "boolean" || otherType != "boolean" {
		t.Fatalf("<=> types = (%s, %s), want boolean", sameType, otherType)
	}
	if same == other {
		t.Fatalf("<=> returned %q for both vectors; the documented boundary changed", same)
	}
}

// TestOpenGaussBytesBindWithoutBytea pins the driver v0.1.3 change: a []byte
// parameter is written in the bytea hex form, so a plain []byte column needs no
// wrapper type.
func TestOpenGaussBytesBindWithoutBytea(t *testing.T) {
	requireDSN(t)
	dropTables()
	if err := db.AutoMigrate(&rawDocument{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	original := rawDocument{Data: []byte{0x00, 0xff, 0x41, 0x00}}
	if err := db.Create(&original).Error; err != nil {
		t.Fatalf("Create a raw []byte on bytea (driver v0.1.3 or newer): %v", err)
	}
	if original.ID == 0 {
		t.Fatalf("the key was not populated")
	}

	var loaded rawDocument
	if err := db.First(&loaded, original.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if !bytes.Equal(loaded.Data, original.Data) {
		t.Fatalf("bytea round trip = % x, want % x", loaded.Data, original.Data)
	}

	// Values that are valid UTF-8 must survive unchanged too; the driver sends
	// them in the same hex form.
	text := rawDocument{Data: []byte("plain text")}
	if err := db.Create(&text).Error; err != nil {
		t.Fatalf("Create a text payload: %v", err)
	}
	var loadedText rawDocument
	if err := db.First(&loadedText, text.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if string(loadedText.Data) != "plain text" {
		t.Fatalf("text payload = %q", loadedText.Data)
	}
}

// TestOpenGaussArrayRoundTrip pins the driver's typed arrays through a column
// tag, and that AutoMigrate leaves the array columns alone on a second run.
func TestOpenGaussArrayRoundTrip(t *testing.T) {
	requireDSN(t)
	dropTables()
	if err := db.AutoMigrate(&arrayDocument{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	created := arrayDocument{
		Nums:  obdriver.Int64Array{1, 2, 3},
		Names: obdriver.StringArray{"a", "b c"},
	}
	if err := db.Create(&created).Error; err != nil {
		t.Fatalf("Create arrays: %v", err)
	}
	if created.ID == 0 {
		t.Fatalf("the key was not populated")
	}

	var loaded arrayDocument
	if err := db.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if !reflect.DeepEqual(loaded.Nums, created.Nums) {
		t.Fatalf("bigint[] round trip = %v, want %v", loaded.Nums, created.Nums)
	}
	if !reflect.DeepEqual(loaded.Names, created.Names) {
		t.Fatalf("text[] round trip = %v, want %v", loaded.Names, created.Names)
	}

	caps.reset()
	if err := db.AutoMigrate(&arrayDocument{}); err != nil {
		t.Fatalf("second AutoMigrate: %v", err)
	}
	for _, statement := range caps.statements() {
		trimmed := strings.ToUpper(strings.TrimSpace(statement))
		if strings.HasPrefix(trimmed, "ALTER TABLE") || strings.HasPrefix(trimmed, "COMMENT ON") {
			t.Fatalf("a repeated AutoMigrate emitted %q", statement)
		}
	}
}

// TestOpenGaussHstoreRoundTrip pins the driver v0.2.0 hstore value through
// AutoMigrate, Create and First. The extension may be absent; that is a skip.
func TestOpenGaussHstoreRoundTrip(t *testing.T) {
	requireDSN(t)
	var probe string
	if err := db.Raw(`SELECT 'a=>1'::hstore`).Scan(&probe).Error; err != nil {
		t.Skipf("hstore is unavailable in this database: %v", err)
	}

	t.Cleanup(func() { _ = db.Migrator().DropTable(&hstoreDocument{}) })
	if err := db.AutoMigrate(&hstoreDocument{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	want := hstore.Hstore{Map: map[string]sql.NullString{
		"a": {String: "1", Valid: true},
		"b": {},
		"c": {String: `x "y" \z`, Valid: true},
	}}
	created := hstoreDocument{Attrs: want}
	if err := db.Create(&created).Error; err != nil {
		t.Fatalf("Create hstore: %v", err)
	}
	if created.ID == 0 {
		t.Fatalf("the key was not populated")
	}

	var loaded hstoreDocument
	if err := db.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("First hstore: %v", err)
	}
	if !reflect.DeepEqual(loaded.Attrs.Map, want.Map) {
		t.Fatalf("hstore round trip = %#v, want %#v", loaded.Attrs.Map, want.Map)
	}

	null := hstoreDocument{}
	if err := db.Create(&null).Error; err != nil {
		t.Fatalf("Create NULL hstore: %v", err)
	}
	var loadedNull hstoreDocument
	if err := db.First(&loadedNull, null.ID).Error; err != nil {
		t.Fatalf("First NULL hstore: %v", err)
	}
	if loadedNull.Attrs.Map != nil {
		t.Fatalf("NULL hstore = %#v, want nil", loadedNull.Attrs.Map)
	}
}

// TestOpenGaussNullTimeRoundTrip pins the driver v0.2.0 nullable timestamp
// through GORM's field mapping.
func TestOpenGaussNullTimeRoundTrip(t *testing.T) {
	requireDSN(t)
	t.Cleanup(func() { _ = db.Migrator().DropTable(&nullTimeDocument{}) })
	if err := db.AutoMigrate(&nullTimeDocument{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	stamp := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	created := nullTimeDocument{At: obdriver.NullTime{Time: stamp, Valid: true}}
	if err := db.Create(&created).Error; err != nil {
		t.Fatalf("Create null time: %v", err)
	}
	var loaded nullTimeDocument
	if err := db.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if !loaded.At.Valid || !loaded.At.Time.Equal(stamp) {
		t.Fatalf("NullTime = %v, valid %v; want %v", loaded.At.Time, loaded.At.Valid, stamp)
	}

	missing := nullTimeDocument{}
	if err := db.Create(&missing).Error; err != nil {
		t.Fatalf("Create NULL timestamp: %v", err)
	}
	var loadedMissing nullTimeDocument
	if err := db.First(&loadedMissing, missing.ID).Error; err != nil {
		t.Fatalf("First NULL timestamp: %v", err)
	}
	if loadedMissing.At.Valid {
		t.Fatalf("NULL timestamp = %v, want invalid", loadedMissing.At.Time)
	}
}

// TestOpenGaussQuotedIdentifiers pins GORM-generated SQL for a mixed-case table
// and a reserved column name. The compatibility mode dictates the quote style;
// a B-mode failure here is the signal to switch QuoteTo to backticks there.
func TestOpenGaussQuotedIdentifiers(t *testing.T) {
	requireDSN(t)
	t.Cleanup(func() { _ = db.Migrator().DropTable(&quotedDocument{}) })
	if err := db.AutoMigrate(&quotedDocument{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	created := quotedDocument{Select: "reserved", MixedLabel: "mixed"}
	if err := db.Create(&created).Error; err != nil {
		t.Fatalf("Create with quoted names: %v", err)
	}
	if created.ID == 0 {
		t.Fatalf("the key was not populated")
	}
	var loaded quotedDocument
	if err := db.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("First with quoted names: %v", err)
	}
	if loaded.Select != "reserved" || loaded.MixedLabel != "mixed" {
		t.Fatalf("quoted identifier round trip = %+v", loaded)
	}
}

// TestOpenGaussDeclaredCompatibilityMode covers driver v0.3.0's declaration
// path live: both DSN spellings are inherited without a startup probe, a
// concrete Config.CompatibilityMode is passed to the driver connector (which
// validates it and lets CopyIn quote the mixed-case table), and conflicting
// concrete declarations are rejected.
func TestOpenGaussDeclaredCompatibilityMode(t *testing.T) {
	requireDSN(t)
	mode := compatibilityMode(t)
	lower := strings.ToLower(mode)
	wantsMySQLUpsert := mode == "B" || mode == "C" || mode == "D"

	for _, key := range []string{"compatibilityMode", "compatibility_mode"} {
		dialector := opengauss.New(opengauss.Config{
			DSN:                       dsn + " " + key + "=" + lower,
			SkipInitializeWithVersion: true,
		}).(*opengauss.Dialector)
		declared, err := gorm.Open(dialector, &gorm.Config{
			Logger:               logger.Discard,
			DisableAutomaticPing: true,
		})
		if err != nil {
			t.Fatalf("gorm.Open with %s: %v", key, err)
		}
		if got := dialector.CompatibilityMode(); got != mode {
			t.Fatalf("%s=%s: CompatibilityMode() = %q, want %q", key, lower, got, mode)
		}
		result := declared.Session(&gorm.Session{DryRun: true}).
			Clauses(clause.OnConflict{UpdateAll: true}).
			Create(&declaredDocument{ID: 1, Name: "x"})
		sqlText := result.Statement.SQL.String()
		if got := strings.Contains(sqlText, "ON DUPLICATE KEY UPDATE"); got != wantsMySQLUpsert {
			t.Fatalf("%s=%s upsert SQL = %q, want MySQL form %v", key, lower, sqlText, wantsMySQLUpsert)
		}
		if sqlDB, err := declared.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}

	declaredDB, err := gorm.Open(opengauss.New(opengauss.Config{
		DSN:               dsn,
		CompatibilityMode: lower,
	}), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open with Config.CompatibilityMode: %v", err)
	}
	sqlDB, err := declaredDB.DB()
	if err != nil {
		t.Fatalf("declaredDB.DB(): %v", err)
	}
	t.Cleanup(func() {
		_ = declaredDB.Migrator().DropTable(&declaredDocument{})
		_ = sqlDB.Close()
	})
	if err := declaredDB.Migrator().DropTable(&declaredDocument{}); err != nil {
		t.Fatalf("DropTable: %v", err)
	}
	if err := declaredDB.AutoMigrate(&declaredDocument{}); err != nil {
		t.Fatalf("AutoMigrate with declared mode: %v", err)
	}

	row := declaredDocument{Name: "first", Select: "reserved"}
	if err := declaredDB.Create(&row).Error; err != nil {
		t.Fatalf("Create with declared mode: %v", err)
	}
	if row.ID == 0 {
		t.Fatalf("Create did not populate the key")
	}
	row.Name = "updated"
	if err := declaredDB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
		t.Fatalf("upsert with declared mode: %v", err)
	}
	var loaded declaredDocument
	if err := declaredDB.First(&loaded, row.ID).Error; err != nil {
		t.Fatalf("First with declared mode: %v", err)
	}
	if loaded.Name != "updated" || loaded.Select != "reserved" {
		t.Fatalf("declared-mode upsert round trip = %+v", loaded)
	}

	err = declaredDB.Transaction(func(tx *gorm.DB) error {
		sqlTx, ok := tx.Statement.ConnPool.(*sql.Tx)
		if !ok {
			return fmt.Errorf("transaction pool is %T, want *sql.Tx", tx.Statement.ConnPool)
		}
		copyIn, err := obdriver.CopyIn(sqlTx, "og_it_Declared", "id", "select", "name")
		if err != nil {
			return err
		}
		if err := copyIn.Exec(1000, "copied", "copy-name"); err != nil {
			_ = copyIn.Close()
			return err
		}
		return copyIn.Close()
	})
	if err != nil {
		t.Fatalf("CopyIn with declared mode: %v", err)
	}
	var copied declaredDocument
	if err := declaredDB.First(&copied, 1000).Error; err != nil {
		t.Fatalf("First after CopyIn: %v", err)
	}
	if copied.Select != "copied" || copied.Name != "copy-name" {
		t.Fatalf("CopyIn round trip = %+v", copied)
	}

	conflicting := "B"
	if mode == "B" {
		conflicting = "PG"
	}
	_, err = gorm.Open(opengauss.New(opengauss.Config{
		DSN:               dsn + " compatibilityMode=" + conflicting,
		CompatibilityMode: mode,
	}), &gorm.Config{Logger: logger.Discard})
	if err == nil || !strings.Contains(err.Error(), "conflicts with the DSN compatibilityMode") {
		t.Fatalf("conflicting declaration error = %v", err)
	}
}

// TestOpenGaussPreparedBinaryResults runs the suite's CRUD through GORM's
// prepared-statement cache with the driver's opt-in binary result format.
func TestOpenGaussPreparedBinaryResults(t *testing.T) {
	requireDSN(t)

	cfg, err := obdriver.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("ParseDSN: %v", err)
	}
	cfg.PreparedBinaryResults = true
	connector, err := obdriver.NewConnectorFromConfig(*cfg)
	if err != nil {
		t.Fatalf("NewConnectorFromConfig: %v", err)
	}
	sqlDB := sql.OpenDB(connector)
	t.Cleanup(func() { _ = sqlDB.Close() })

	prepared, err := gorm.Open(opengauss.New(opengauss.Config{Conn: sqlDB}), &gorm.Config{
		PrepareStmt: true,
		Logger:      logger.Discard,
	})
	if err != nil {
		t.Fatalf("gorm.Open with prepared statements: %v", err)
	}
	t.Cleanup(func() { _ = prepared.Migrator().DropTable(&binaryDocument{}) })
	if err := prepared.AutoMigrate(&binaryDocument{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	created := binaryDocument{Name: "binary", Data: []byte{0x00, 0xff, 0x41}}
	if err := prepared.Create(&created).Error; err != nil {
		t.Fatalf("Create with prepared statements: %v", err)
	}
	var loaded binaryDocument
	if err := prepared.First(&loaded, created.ID).Error; err != nil {
		t.Fatalf("First with prepared statements: %v", err)
	}
	if loaded.Name != created.Name || !bytes.Equal(loaded.Data, created.Data) {
		t.Fatalf("prepared binary round trip = %+v, want %+v", loaded, created)
	}
}

// TestOpenGaussWithConnCapabilities checks the documented WithConn bridge for
// the driver v0.2.0 capability report.
func TestOpenGaussWithConnCapabilities(t *testing.T) {
	requireDSN(t)

	caps, err := opengauss.WithConn(db, func(ctx context.Context, conn *sql.Conn) (obdriver.Capabilities, error) {
		return obdriver.DetectCapabilities(ctx, conn)
	})
	if err != nil {
		t.Fatalf("WithConn(DetectCapabilities): %v", err)
	}
	if !caps.VersionKnown || caps.Version.Product == "" {
		t.Fatalf("version = %+v, known %v; want a product banner", caps.Version, caps.VersionKnown)
	}
	for name, capability := range map[string]obdriver.Capability{
		"Hstore":          caps.Hstore,
		"VectorTypes":     caps.VectorTypes,
		"LogicalDecoding": caps.LogicalDecoding,
		"ListenNotify":    caps.ListenNotify,
		"CopyProgress":    caps.CopyProgress,
	} {
		if capability.State == obdriver.CapabilityUnknown || capability.Evidence == "" {
			t.Fatalf("%s = %+v, want a resolved state with evidence", name, capability)
		}
	}
}

// TestOpenGaussLogicalReplicationHelpers exercises the driver v0.2.0 logical
// decoding helpers through the *sql.DB the dialector exposes.
func TestOpenGaussLogicalReplicationHelpers(t *testing.T) {
	requireDSN(t)

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB(): %v", err)
	}
	ctx := context.Background()
	slot := fmt.Sprintf("og_it_slot_%d", time.Now().UnixNano())
	table := fmt.Sprintf("og_it_logical_%d", time.Now().UnixNano())
	if err := obdriver.CreateLogicalSlot(ctx, sqlDB, slot, "mppdb_decoding"); err != nil {
		t.Skipf("logical decoding is unavailable for this account or build: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = obdriver.DropLogicalSlot(cleanupCtx, sqlDB, slot)
		_ = db.Exec("DROP TABLE IF EXISTS " + table).Error
	})

	if err := db.Exec("CREATE TABLE " + table + " (id integer, label text)").Error; err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if err := db.Exec("INSERT INTO "+table+" (id, label) VALUES ($1, $2)", 1, "hello").Error; err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	containsInsert := func(changes []obdriver.LogicalChange) bool {
		for _, change := range changes {
			if strings.Contains(change.Data, table) &&
				strings.Contains(change.Data, `"op_type":"INSERT"`) {
				return true
			}
		}
		return false
	}
	peeked, err := obdriver.PeekLogicalChanges(ctx, sqlDB, slot, 0)
	if err != nil {
		t.Fatalf("PeekLogicalChanges: %v", err)
	}
	if !containsInsert(peeked) {
		t.Fatalf("PeekLogicalChanges did not return the INSERT for %s", table)
	}
	consumed, err := obdriver.ReadLogicalChanges(ctx, sqlDB, slot, 10)
	if err != nil {
		t.Fatalf("ReadLogicalChanges: %v", err)
	}
	if !containsInsert(consumed) {
		t.Fatalf("ReadLogicalChanges did not return the INSERT for %s", table)
	}
	empty, err := obdriver.ReadLogicalChanges(ctx, sqlDB, slot, 0)
	if err != nil {
		t.Fatalf("second ReadLogicalChanges: %v", err)
	}
	if containsInsert(empty) {
		t.Fatalf("the slot returned the INSERT again after it was consumed")
	}
}
