package opengauss

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
)

// catalog is a scripted openGauss catalog behind the fake database/sql driver.
// It answers the queries the Migrator issues and records every statement, so the
// SQL of each helper is asserted without a server.
type catalog struct {
	count       int64
	tables      []string
	tableInfo   []driver.Value
	columns     [][]any
	constraints [][]any
	indexes     [][]any
}

// answer implements the scripted driver's query hook.
func (c *catalog) answer(query string) ([]string, [][]driver.Value, error) {
	trimmed := strings.TrimSpace(query)
	switch {
	case strings.HasPrefix(trimmed, "SELECT current_schema()"):
		return []string{"current_schema"}, [][]driver.Value{{"public"}}, nil
	case strings.Contains(query, "table_schema, table_name, table_type"):
		return []string{"table_schema", "table_name", "table_type"}, [][]driver.Value{c.tableInfo}, nil
	case strings.Contains(query, "count(*)"):
		return []string{"count"}, [][]driver.Value{{c.count}}, nil
	case strings.Contains(query, "FROM information_schema.tables"):
		rows := make([][]driver.Value, len(c.tables))
		for i, table := range c.tables {
			rows[i] = []driver.Value{table}
		}
		return []string{"table_name"}, rows, nil
	case strings.Contains(query, "tc.constraint_type"):
		return []string{"constraint_type", "column_name", "constraint_name"}, toDriverValues(c.constraints), nil
	case strings.Contains(query, "format_type"):
		return []string{
			"column_name", "nullable", "data_type", "character_maximum_length",
			"numeric_precision", "numeric_scale", "datetime_precision", "column_default",
			"column_comment", "is_identity",
		}, toDriverValues(c.columns), nil
	case strings.Contains(query, "indisunique"):
		return []string{"index_name", "is_unique", "column_name"}, toDriverValues(c.indexes), nil
	default:
		return nil, nil, fmt.Errorf("catalog: unexpected query %q", query)
	}
}

func toDriverValues(rows [][]any) [][]driver.Value {
	converted := make([][]driver.Value, len(rows))
	for i, row := range rows {
		converted[i] = make([]driver.Value, len(row))
		for j, value := range row {
			converted[i][j] = value
		}
	}
	return converted
}

// requireStatementContaining asserts that one recorded statement contains want.
func requireStatementContaining(t *testing.T, statements []string, want string) {
	t.Helper()
	for _, statement := range statements {
		if strings.Contains(statement, want) {
			return
		}
	}
	t.Fatalf("no statement contains %q: %v", want, statements)
}

// openCatalogDB opens a dialector over the scripted catalog and returns the
// recorder holding every statement it saw.
func openCatalogDB(t *testing.T, cat *catalog) (*gorm.DB, func() []string) {
	t.Helper()
	sqlDB, target := openScriptedDB(t, cat.answer)
	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db, target.statements
}

func TestMigratorIntrospectionQueries(t *testing.T) {
	cat := &catalog{
		count:     1,
		tables:    []string{"og_items", "og_users"},
		tableInfo: []driver.Value{"public", "og_users", "BASE TABLE"},
	}
	db, statements := openCatalogDB(t, cat)
	m := db.Migrator()

	if !m.HasTable(&user{}) {
		t.Fatal("HasTable reports false")
	}
	if !m.HasColumn(&user{}, "Name") {
		t.Fatal("HasColumn reports false for a Go field name")
	}
	if !m.HasColumn(&user{}, "name") {
		t.Fatal("HasColumn reports false for a column name")
	}
	if !m.HasConstraint(&user{}, "uni_og_users_email") {
		t.Fatal("HasConstraint reports false")
	}
	if !m.HasIndex(&user{}, "idx_og_users_name") {
		t.Fatal("HasIndex reports false")
	}

	tables, err := m.GetTables()
	if err != nil {
		t.Fatalf("GetTables: %v", err)
	}
	if len(tables) != 2 || tables[0] != "og_items" {
		t.Fatalf("GetTables = %v", tables)
	}

	if got := m.CurrentDatabase(); got != "public" {
		t.Fatalf("CurrentDatabase = %q", got)
	}

	tableType, err := m.TableType(&user{})
	if err != nil {
		t.Fatalf("TableType: %v", err)
	}
	if tableType == nil || tableType.Type() != "BASE TABLE" || tableType.Name() != "og_users" {
		t.Fatalf("TableType = %v", tableType)
	}

	recorded := statements()
	requireStatementContaining(t, recorded, "table_type = 'BASE TABLE'")
	requireStatementContaining(t, recorded, "FROM pg_catalog.pg_indexes")
	requireStatementContaining(t, recorded, "SELECT current_schema()")

	// The helpers translate a Go field name and an index name from the model.
	requireStatementContaining(t, recorded, "column_name = $2")
}

func TestMigratorColumnTypesFromCatalogRows(t *testing.T) {
	cat := &catalog{
		constraints: [][]any{
			{"PRIMARY KEY", "id", "og_users_pkey"},
			{"UNIQUE", "email", "uni_og_users_email"},
		},
		columns: [][]any{
			{"id", false, "bigint", nil, nil, nil, nil, "nextval('og_users_id_seq'::regclass)", "", "NO"},
			{"name", false, "character varying(50)", int64(50), nil, nil, nil, "", "user note", "NO"},
			{"email", true, "character varying(100)", int64(100), nil, nil, nil, "", "", "NO"},
		},
	}
	db, statements := openCatalogDB(t, cat)

	columns, err := db.Migrator().ColumnTypes(&user{})
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	if len(columns) != 3 {
		t.Fatalf("ColumnTypes returned %d columns", len(columns))
	}

	byName := make(map[string]gorm.ColumnType, len(columns))
	for _, column := range columns {
		byName[column.Name()] = column
	}
	if primary, ok := byName["id"].PrimaryKey(); !ok || !primary {
		t.Fatalf("id PrimaryKey = %v/%v", primary, ok)
	}
	if auto, ok := byName["id"].AutoIncrement(); !ok || !auto {
		t.Fatalf("id AutoIncrement = %v/%v", auto, ok)
	}
	if unique, ok := byName["email"].Unique(); !ok || !unique {
		t.Fatalf("email Unique = %v/%v", unique, ok)
	}
	if length, ok := byName["name"].Length(); !ok || length != 50 {
		t.Fatalf("name Length = %d/%v", length, ok)
	}
	if comment, ok := byName["name"].Comment(); !ok || comment != "user note" {
		t.Fatalf("name Comment = %q/%v", comment, ok)
	}

	requireStatementContaining(t, statements(), "FROM information_schema.table_constraints")
	requireStatementContaining(t, statements(), "format_type")
}

func TestMigratorGetIndexesFromCatalogRows(t *testing.T) {
	cat := &catalog{
		indexes: [][]any{
			{"idx_og_users_name", false, "name"},
			{"idx_og_users_name", false, "email"},
			{"ux_og_users_email", true, "email"},
		},
	}
	db, _ := openCatalogDB(t, cat)

	indexes, err := db.Migrator().GetIndexes(&user{})
	if err != nil {
		t.Fatalf("GetIndexes: %v", err)
	}
	if len(indexes) != 2 {
		t.Fatalf("GetIndexes returned %d indexes", len(indexes))
	}
	if indexes[0].Name() != "idx_og_users_name" || len(indexes[0].Columns()) != 2 {
		t.Fatalf("first index = %v %v", indexes[0].Name(), indexes[0].Columns())
	}
	if unique, ok := indexes[1].Unique(); !ok || !unique {
		t.Fatalf("second index Unique = %v/%v", unique, ok)
	}
}

func TestMigratorIndexDDL(t *testing.T) {
	cat := &catalog{count: 0}
	db, statements := openCatalogDB(t, cat)
	m := db.Migrator()

	if err := m.DropIndex(&user{}, "idx_og_users_name"); err != nil {
		t.Fatalf("DropIndex: %v", err)
	}
	if err := m.RenameIndex(&user{}, "idx_old_name", "idx_new_name"); err != nil {
		t.Fatalf("RenameIndex: %v", err)
	}

	recorded := statements()
	requireStatementContaining(t, recorded, `DROP INDEX IF EXISTS "idx_og_users_name"`)
	requireStatementContaining(t, recorded, `ALTER INDEX "idx_old_name" RENAME TO "idx_new_name"`)
}

func TestMigratorAddColumnEmitsComment(t *testing.T) {
	cat := &catalog{}
	db, statements := openCatalogDB(t, cat)

	if err := db.Migrator().AddColumn(&user{}, "Note"); err != nil {
		t.Fatalf("AddColumn: %v", err)
	}

	recorded := statements()
	requireStatementContaining(t, recorded, `ALTER TABLE "og_users" ADD "note"`)
	requireStatementContaining(t, recorded, `COMMENT ON COLUMN "og_users"."note" IS E'user note'`)
}

func TestMigrateColumnSkipsPrimaryKeys(t *testing.T) {
	cat := &catalog{}
	db, statements := openCatalogDB(t, cat)
	field := requireSchema(t, &user{}).LookUpField("ID")

	live := migrator.ColumnType{
		NameValue:       sqlNullString("id"),
		DataTypeValue:   sqlNullString("bigint"),
		NullableValue:   sqlNullBool(false),
		PrimaryKeyValue: sqlNullBool(true),
	}
	if err := db.Migrator().MigrateColumn(&user{}, field, live); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	for _, statement := range statements() {
		if strings.HasPrefix(statement, "ALTER TABLE") {
			t.Fatalf("a primary key produced %q", statement)
		}
	}
}

func TestMigrateColumnSyncsOnlyAChangedComment(t *testing.T) {
	field := requireSchema(t, &user{}).LookUpField("Note")

	unchanged := migrator.ColumnType{
		NameValue:     sqlNullString("note"),
		DataTypeValue: sqlNullString("text"),
		NullableValue: sqlNullBool(true),
		CommentValue:  sqlNullString("user note"),
	}
	cat := &catalog{}
	db, statements := openCatalogDB(t, cat)
	if err := db.Migrator().MigrateColumn(&user{}, field, unchanged); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	for _, statement := range statements() {
		if strings.Contains(statement, "COMMENT ON") {
			t.Fatalf("an unchanged comment was rewritten: %q", statement)
		}
	}

	changed := unchanged
	changed.CommentValue = sqlNullString("stale")
	cat = &catalog{}
	db, statements = openCatalogDB(t, cat)
	if err := db.Migrator().MigrateColumn(&user{}, field, changed); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	requireStatementContaining(t, statements(), "COMMENT ON COLUMN")
}

func TestAlterColumnEmitsTypeCast(t *testing.T) {
	cat := &catalog{columns: [][]any{
		{"note", true, "character varying(10)", int64(10), nil, nil, nil, "", "", "NO"},
	}}
	db, statements := openCatalogDB(t, cat)

	if err := db.Migrator().AlterColumn(&user{}, "Note"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	requireStatementContaining(t, statements(),
		`ALTER TABLE "og_users" ALTER COLUMN "note" TYPE text USING "note"::text`)
}

func TestAlterColumnAppliesNotNullAndDefaults(t *testing.T) {
	cat := &catalog{columns: [][]any{
		{"name", true, "character varying(50)", int64(50), nil, nil, nil, "", "", "NO"},
	}}
	db, statements := openCatalogDB(t, cat)

	if err := db.Migrator().AlterColumn(&user{}, "Name"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	requireStatementContaining(t, statements(), `ALTER COLUMN "name" SET NOT NULL`)

	// A declared default the live column lacks is written as a literal.
	cat = &catalog{columns: [][]any{
		{"flag", true, "boolean", nil, nil, nil, nil, "", "", "NO"},
	}}
	db, statements = openCatalogDB(t, cat)
	if err := db.Migrator().AlterColumn(&flagModel{}, "Flag"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	requireStatementContaining(t, statements(), `ALTER COLUMN "flag" SET DEFAULT true`)

	// A default the model dropped is removed.
	cat = &catalog{columns: [][]any{
		{"age", true, "bigint", nil, nil, nil, nil, "0", "", "NO"},
	}}
	db, statements = openCatalogDB(t, cat)
	if err := db.Migrator().AlterColumn(&user{}, "Age"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	requireStatementContaining(t, statements(), `ALTER COLUMN "age" DROP DEFAULT`)
}

func TestAlterColumnLeavesASerialKeyAlone(t *testing.T) {
	cat := &catalog{columns: [][]any{
		{"id", false, "bigint", nil, nil, nil, nil, "nextval('og_users_id_seq'::regclass)", "", "NO"},
	}}
	db, statements := openCatalogDB(t, cat)

	if err := db.Migrator().AlterColumn(&user{}, "ID"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	for _, statement := range statements() {
		if strings.Contains(statement, "SET DEFAULT") || strings.Contains(statement, "TYPE") {
			t.Fatalf("a serial key was rewritten: %q", statement)
		}
	}
}

func TestSerialBaseType(t *testing.T) {
	cases := map[string]string{
		typeSmallserial: typeSmallint,
		typeSerial:      typeInteger,
		typeBigserial:   typeBigint,
		"text":          "text",
	}
	for input, want := range cases {
		if got := serialBaseType(input); got != want {
			t.Fatalf("serialBaseType(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDialectorNameAndDefaultValue(t *testing.T) {
	dialector := New(Config{Conn: &stubPool{}}).(*Dialector)
	if dialector.Name() != DriverName {
		t.Fatalf("Name() = %q", dialector.Name())
	}

	field := requireSchema(t, &user{}).LookUpField("Age")
	expression, ok := dialector.DefaultValueOf(field).(clause.Expr)
	if !ok || expression.SQL != "DEFAULT" {
		t.Fatalf("DefaultValueOf = %#v", dialector.DefaultValueOf(field))
	}
}

func sqlNullString(value string) sql.NullString {
	return sql.NullString{String: value, Valid: true}
}

func sqlNullBool(value bool) sql.NullBool {
	return sql.NullBool{Bool: value, Valid: true}
}

// openCatalogDBWithExecError opens the scripted catalog with every Exec
// statement failing, so the error paths of the DDL helpers are reachable.
func openCatalogDBWithExecError(t *testing.T, cat *catalog, execErr error) *gorm.DB {
	t.Helper()
	sqlDB, target := openScriptedDB(t, cat.answer)
	target.execErr = execErr
	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db
}

func TestColumnTypeViewForwardsEveryMethod(t *testing.T) {
	base := migrator.ColumnType{
		NameValue:          sqlNullString("name"),
		ColumnTypeValue:    sqlNullString("varchar"),
		PrimaryKeyValue:    sqlNullBool(true),
		AutoIncrementValue: sqlNullBool(false),
		LengthValue:        sql.NullInt64{Int64: 50, Valid: true},
		NullableValue:      sqlNullBool(false),
		UniqueValue:        sqlNullBool(true),
		CommentValue:       sqlNullString("note"),
	}
	field := requireSchema(t, &user{}).LookUpField("Name")
	view := columnTypeView{base: base, field: field, name: "varchar(50)"}

	if got := view.Name(); got != "name" {
		t.Fatalf("Name = %q", got)
	}
	if got := view.DatabaseTypeName(); got != "varchar(50)" {
		t.Fatalf("DatabaseTypeName = %q", got)
	}
	if columnType, ok := view.ColumnType(); !ok || columnType != "varchar" {
		t.Fatalf("ColumnType = (%q, %v)", columnType, ok)
	}
	if primary, ok := view.PrimaryKey(); !ok || !primary {
		t.Fatalf("PrimaryKey = (%v, %v)", primary, ok)
	}
	if auto, ok := view.AutoIncrement(); !ok || auto {
		t.Fatalf("AutoIncrement = (%v, %v)", auto, ok)
	}
	if length, ok := view.Length(); !ok || length != 50 {
		t.Fatalf("Length = (%d, %v)", length, ok)
	}
	if nullable, ok := view.Nullable(); !ok || nullable {
		t.Fatalf("Nullable = (%v, %v)", nullable, ok)
	}
	if unique, ok := view.Unique(); !ok || !unique {
		t.Fatalf("Unique = (%v, %v)", unique, ok)
	}
	if comment, ok := view.Comment(); !ok || comment != "note" {
		t.Fatalf("Comment = (%q, %v)", comment, ok)
	}
	_ = view.ScanType()
}

type ignoredFieldModel struct {
	ID   uint64 `gorm:"primaryKey"`
	Kept string `gorm:"-:migration"`
}

func TestMigrateColumnHonorsIgnoreMigration(t *testing.T) {
	field := requireSchema(t, &ignoredFieldModel{}).LookUpField("Kept")
	if field == nil {
		t.Fatal("the ignored field is missing from the schema")
	}
	if !field.IgnoreMigration {
		t.Fatalf("the field does not carry IgnoreMigration")
	}

	cat := &catalog{}
	db, statements := openCatalogDB(t, cat)
	if err := db.Migrator().MigrateColumn(&ignoredFieldModel{}, field, migrator.ColumnType{}); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	if recorded := statements(); len(recorded) != 0 {
		t.Fatalf("an ignored field produced %v", recorded)
	}
}

func TestAlterColumnErrorPaths(t *testing.T) {
	cat := &catalog{}
	db, _ := openCatalogDB(t, cat)

	if err := db.Migrator().AlterColumn(&user{}, "Missing"); err == nil {
		t.Fatal("AlterColumn accepted a field that does not exist")
	}
	if err := db.Table("og_users").Migrator().AlterColumn(nil, "missing"); err == nil {
		t.Fatal("AlterColumn accepted a value without a model")
	}
}

func TestAlterColumnIgnoresAMissingLiveColumn(t *testing.T) {
	cat := &catalog{}
	db, statements := openCatalogDB(t, cat)

	if err := db.Migrator().AlterColumn(&user{}, "Name"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	for _, statement := range statements() {
		if strings.HasPrefix(statement, "ALTER TABLE") {
			t.Fatalf("a missing live column produced %q", statement)
		}
	}
}

func TestMigratorFailurePaths(t *testing.T) {
	boom := errors.New("boom")
	cat := &catalog{}
	db := openCatalogDBWithExecError(t, cat, boom)

	if err := db.Migrator().CreateTable(&user{}); !errors.Is(err, boom) {
		t.Fatalf("CreateTable error = %v", err)
	}
	if err := db.Migrator().AddColumn(&user{}, "Note"); !errors.Is(err, boom) {
		t.Fatalf("AddColumn error = %v", err)
	}
	if err := db.Migrator().DropIndex(&user{}, "idx_og_users_name"); !errors.Is(err, boom) {
		t.Fatalf("DropIndex error = %v", err)
	}
	if err := db.Migrator().RenameIndex(&user{}, "a", "b"); !errors.Is(err, boom) {
		t.Fatalf("RenameIndex error = %v", err)
	}
}

// openCatalogDBWithQueryError opens the scripted catalog with every query
// failing, so the catalog-error paths are reachable.
func openCatalogDBWithQueryError(t *testing.T, cat *catalog, queryErr error) *gorm.DB {
	t.Helper()
	sqlDB, target := openScriptedDB(t, cat.answer)
	target.queryErr = queryErr
	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db
}

func TestCatalogQueryFailuresSurface(t *testing.T) {
	boom := errors.New("catalog down")
	cat := &catalog{}
	db := openCatalogDBWithQueryError(t, cat, boom)

	if _, err := db.Migrator().ColumnTypes(&user{}); !errors.Is(err, boom) {
		t.Fatalf("ColumnTypes error = %v", err)
	}
	if _, err := db.Migrator().GetIndexes(&user{}); !errors.Is(err, boom) {
		t.Fatalf("GetIndexes error = %v", err)
	}
	if err := db.Migrator().AlterColumn(&user{}, "Name"); !errors.Is(err, boom) {
		t.Fatalf("AlterColumn error = %v", err)
	}
	if _, err := db.Migrator().TableType(&user{}); err == nil {
		t.Fatal("TableType accepted a failing catalog")
	}

	// The boolean helpers swallow a catalog error and report "absent".
	if db.Migrator().HasTable(&user{}) {
		t.Fatal("HasTable reports true on a failed query")
	}
	if db.Migrator().HasColumn(&user{}, "Name") {
		t.Fatal("HasColumn reports true on a failed query")
	}
	if db.Migrator().HasIndex(&user{}, "idx_og_users_email") {
		t.Fatal("HasIndex reports true on a failed query")
	}
	if db.Migrator().HasConstraint(&user{}, "uni_og_users_email") {
		t.Fatal("HasConstraint reports true on a failed query")
	}
}

func TestIndexHelpersResolveModelIndexNames(t *testing.T) {
	cat := &catalog{count: 1}
	db, statements := openCatalogDB(t, cat)

	// The field name of a declared index resolves to the index name.
	if !db.Migrator().HasIndex(&user{}, "Email") {
		t.Fatal("HasIndex did not resolve a field name")
	}
	if err := db.Migrator().DropIndex(&user{}, "Email"); err != nil {
		t.Fatalf("DropIndex: %v", err)
	}
	requireStatementContaining(t, statements(), `DROP INDEX IF EXISTS "idx_og_users_email"`)

	// Both sides of a rename resolve through the model.
	if err := db.Migrator().RenameIndex(&user{}, "Email", "idx_og_users_email"); err != nil {
		t.Fatalf("RenameIndex: %v", err)
	}
	requireStatementContaining(t, statements(),
		`ALTER INDEX "idx_og_users_email" RENAME TO "idx_og_users_email"`)
}

func TestAddColumnIgnoresAColumnWithoutComment(t *testing.T) {
	cat := &catalog{}
	db, statements := openCatalogDB(t, cat)

	if err := db.Migrator().AddColumn(&user{}, "Email"); err != nil {
		t.Fatalf("AddColumn: %v", err)
	}
	for _, statement := range statements() {
		if strings.Contains(statement, "COMMENT ON") {
			t.Fatalf("a column without a comment produced %q", statement)
		}
	}
}

func TestAlterColumnDropsNotNull(t *testing.T) {
	cat := &catalog{columns: [][]any{
		{"note", false, "text", nil, nil, nil, nil, "", "", "NO"},
	}}
	db, statements := openCatalogDB(t, cat)

	if err := db.Migrator().AlterColumn(&user{}, "Note"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	requireStatementContaining(t, statements(), `ALTER COLUMN "note" DROP NOT NULL`)
}

func TestCreateTableHandlesEveryValue(t *testing.T) {
	db, _, pool := openStubDB(t, "", "")

	if err := db.Migrator().CreateTable(&user{}, &flagModel{}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	statements := pool.statements()
	requireStatementContaining(t, statements, `CREATE TABLE "og_users"`)
	requireStatementContaining(t, statements, `CREATE TABLE "flag_models"`)
}
