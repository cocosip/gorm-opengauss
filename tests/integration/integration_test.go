//go:build integration

// Package integration_test contains the live openGauss acceptance suite. It
// runs only with -tags=integration and an OPENGAUSS_DSN in the environment; a
// missing DSN is a skip, never a pass.
package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	obdriver "github.com/cocosip/go-opengauss"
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
	defaults := make(map[string]string, len(columns))
	for _, column := range columns {
		types[column.Name()] = normalizeForTest(column.DatabaseTypeName())
		if value, ok := column.DefaultValue(); ok {
			defaults[column.Name()] = value
		}
	}
	if types["extra"] != "character varying(100)" {
		t.Fatalf("extra type = %q, want character varying(100)", types["extra"])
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
	if err := db.Raw(`SELECT "embedding" <-> '[1,2,3]' FROM "og_it_vectors" WHERE "id" = ?`,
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

	err := db.Exec(`INSERT INTO "og_it_accounts" ("id", "name") VALUES (1, 'probe')
		ON CONFLICT ("id") DO UPDATE SET "name" = EXCLUDED."name" RETURNING "id"`).Error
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
			FROM "og_it_vectors" WHERE "id" = ?`, created.ID).Row().Scan(&value, &typeName)
		if err != nil {
			t.Fatalf("%s: %v", expression, err)
		}
		return value, typeName
	}

	cases := []struct {
		expression string
		want       string
	}{
		{`"embedding" <-> '[1,2,3]'`, "0"},                               // L2 distance
		{`"embedding" <#> '[1,2,3]'`, "-14"},                             // negative inner product
		{`l2_distance("embedding", '[1,2,3]')`, "0"},                     // function form
		{`cosine_distance("embedding", '[1,2,3]')`, "0"},                 // function form
		{`inner_product("embedding", '[1,2,3]')`, "14"},                  // function form
		{`vector_negative_inner_product("embedding", '[1,2,3]')`, "-14"}, // function form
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
	same, sameType := probe(`"embedding" <=> '[1,2,3]'`)
	other, otherType := probe(`"embedding" <=> '[3,2,1]'`)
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
