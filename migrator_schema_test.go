package opengauss

import (
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
)

// schemaWidget lives outside the search_path schema, so every catalog lookup
// and every DDL statement must qualify it explicitly.
type schemaWidget struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:20;comment:schema comment"`
}

func (schemaWidget) TableName() string { return "app.og_widgets" }

func openSchemaCatalogDB(t *testing.T, cat *catalog) (*gorm.DB, *scriptedDriver) {
	t.Helper()
	sqlDB, target := openScriptedDB(t, cat.answer)
	db, err := gorm.Open(New(Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db, target
}

func TestSchemaQualifiedMigratorUsesExplicitSchema(t *testing.T) {
	cat := &catalog{
		count:     1,
		tableInfo: []driver.Value{"app", "og_widgets", "BASE TABLE"},
	}
	db, target := openSchemaCatalogDB(t, cat)
	m := db.Migrator()

	if !m.HasTable(&schemaWidget{}) {
		t.Fatal("HasTable reports false")
	}
	if !m.HasTable("app.og_widgets") {
		t.Fatal("HasTable reports false for an explicitly qualified table name")
	}
	if !m.HasColumn(&schemaWidget{}, "Name") {
		t.Fatal("HasColumn reports false")
	}
	if !m.HasConstraint(&schemaWidget{}, "uni_widget") {
		t.Fatal("HasConstraint reports false")
	}
	if !m.HasIndex(&schemaWidget{}, "idx_widget") {
		t.Fatal("HasIndex reports false")
	}
	if _, err := m.TableType(&schemaWidget{}); err != nil {
		t.Fatalf("TableType: %v", err)
	}
	if _, err := m.ColumnTypes(&schemaWidget{}); err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	if _, err := m.GetIndexes(&schemaWidget{}); err != nil {
		t.Fatalf("GetIndexes: %v", err)
	}

	statements := target.statements()
	args := target.statementArgs()
	if len(statements) == 0 || len(statements) != len(args) {
		t.Fatalf("recorded %d statements and %d argument lists", len(statements), len(args))
	}
	for i, statement := range statements {
		if strings.Contains(statement, "current_schema()") {
			t.Fatalf("schema-qualified lookup %q still filters on current_schema()", statement)
		}
		if len(args[i]) < 2 || args[i][0].Value != "app" || args[i][1].Value != "og_widgets" {
			t.Fatalf("statement %q bound args %+v, want schema app and table og_widgets first", statement, args[i])
		}
	}
}

func TestSchemaQualifiedMigratorDDLAndIndexes(t *testing.T) {
	cat := &catalog{columns: [][]any{
		{"name", true, "character varying(10)", int64(10), nil, nil, nil, "", "schema comment", "NO"},
	}}
	db, target := openSchemaCatalogDB(t, cat)
	m := db.Migrator()

	if err := m.CreateTable(&schemaWidget{}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	if err := m.AddColumn(&schemaWidget{}, "Name"); err != nil {
		t.Fatalf("AddColumn: %v", err)
	}
	if err := m.DropIndex(&schemaWidget{}, "idx_widget"); err != nil {
		t.Fatalf("DropIndex: %v", err)
	}
	if err := m.RenameIndex(&schemaWidget{}, "idx_old", "idx_new"); err != nil {
		t.Fatalf("RenameIndex: %v", err)
	}
	if err := m.AlterColumn(&schemaWidget{}, "Name"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}

	statements := target.statements()
	for _, want := range []string{
		`CREATE TABLE "app"."og_widgets"`,
		`COMMENT ON COLUMN "app"."og_widgets"."name" IS E'schema comment'`,
		`ALTER TABLE "app"."og_widgets" ADD "name"`,
		`DROP INDEX IF EXISTS "app"."idx_widget"`,
		`ALTER INDEX "app"."idx_old" RENAME TO "idx_new"`,
		`ALTER TABLE "app"."og_widgets" ALTER COLUMN "name" TYPE varchar(20) USING "name"::varchar(20)`,
	} {
		requireStatementContaining(t, statements, want)
	}
}

// aliasTypesModel uses explicit type tags whose spellings differ from the
// canonical names format_type returns for the live columns.
type aliasTypesModel struct {
	ID      uint64  `gorm:"primaryKey"`
	Count   int     `gorm:"type:int4"`
	Price   float64 `gorm:"type:decimal(10,2)"`
	Enabled bool    `gorm:"type:bool"`
	Label   string  `gorm:"type:character varying(30)"`
	Ratio   float64 `gorm:"precision:12;scale:2"`
}

func (aliasTypesModel) TableName() string { return "og_alias_types" }

func TestMigrateColumnTreatsTypeTagAliasesAsUnchanged(t *testing.T) {
	parsed := requireSchema(t, &aliasTypesModel{})
	db, _, _ := openStubDB(t, "", "")

	liveColumns := map[string]migrator.ColumnType{
		"count": {
			DataTypeValue: sqlNullString("integer"),
			NullableValue: sqlNullBool(true),
		},
		"price": {
			DataTypeValue:    sqlNullString("numeric(10,2)"),
			NullableValue:    sqlNullBool(true),
			DecimalSizeValue: sql.NullInt64{Int64: 10, Valid: true},
			ScaleValue:       sql.NullInt64{Int64: 2, Valid: true},
		},
		"enabled": {
			DataTypeValue: sqlNullString("boolean"),
			NullableValue: sqlNullBool(true),
		},
		"label": {
			DataTypeValue: sqlNullString("character varying(30)"),
			LengthValue:   sql.NullInt64{Int64: 30, Valid: true},
			NullableValue: sqlNullBool(true),
		},
		"ratio": {
			DataTypeValue:    sqlNullString("numeric(12,2)"),
			NullableValue:    sqlNullBool(true),
			DecimalSizeValue: sql.NullInt64{Int64: 12, Valid: true},
			ScaleValue:       sql.NullInt64{Int64: 2, Valid: true},
		},
	}

	for name, live := range liveColumns {
		field := parsed.FieldsByDBName[name]
		if field == nil {
			t.Fatalf("model has no column %q", name)
		}
		live.NameValue = sqlNullString(name)
		if err := db.Migrator().MigrateColumn(&aliasTypesModel{}, field, live); err != nil {
			t.Fatalf("MigrateColumn(%s): %v", name, err)
		}
	}
	for declared, live := range map[string]string{
		"int4":                           "integer",
		"bool":                           "boolean",
		"decimal(10,2)":                  "numeric(10,2)",
		"character varying(30)":          "varchar(30)",
		"int8":                           "bigint",
		"time(6) with time zone":         "timetz(6)",
		"timestamp(6) without time zone": "timestamp(6)",
		"numeric(10)":                    "numeric(10,0)",
	} {
		if !typesEquivalent(declared, live) {
			t.Fatalf("typesEquivalent(%q, %q) = false, want true", declared, live)
		}
	}
	for declared, live := range map[string]string{
		"int4":                        "bigint",
		"int8":                        "integer",
		"numeric(10,2)":               "numeric(10,3)",
		"character varying(30)":       "character(30)",
		"timestamp(6) with time zone": "timestamp(6) without time zone",
	} {
		if typesEquivalent(declared, live) {
			t.Fatalf("typesEquivalent(%q, %q) = true, want false", declared, live)
		}
	}
}

func TestMigrateColumnStillAltersAChangedPrecision(t *testing.T) {
	cat := &catalog{columns: [][]any{
		{"ratio", true, "numeric(12,3)", nil, int64(12), int64(3), nil, "", "", "NO"},
	}}
	db, target := openSchemaCatalogDB(t, cat)
	field := requireSchema(t, &aliasTypesModel{}).LookUpField("Ratio")
	live := migrator.ColumnType{
		NameValue:        sqlNullString("ratio"),
		DataTypeValue:    sqlNullString("numeric(12,3)"),
		NullableValue:    sqlNullBool(true),
		DecimalSizeValue: sql.NullInt64{Int64: 12, Valid: true},
		ScaleValue:       sql.NullInt64{Int64: 3, Valid: true},
	}

	if err := db.Migrator().MigrateColumn(&aliasTypesModel{}, field, live); err != nil {
		t.Fatalf("MigrateColumn: %v", err)
	}
	requireStatementContaining(t, target.statements(),
		`ALTER TABLE "og_alias_types" ALTER COLUMN "ratio" TYPE numeric(12,2) USING "ratio"::numeric(12,2)`)
}

func TestColumnFullTypePrefersTheFullSpelling(t *testing.T) {
	if got := columnFullType(nil); got != "" {
		t.Fatalf("columnFullType(nil) = %q, want empty", got)
	}
	full := migrator.ColumnType{
		DataTypeValue:   sqlNullString("varchar"),
		ColumnTypeValue: sqlNullString("character varying(50)"),
	}
	if got := columnFullType(full); got != "character varying(50)" {
		t.Fatalf("columnFullType(full) = %q, want the ColumnType spelling", got)
	}
	factory := migrator.ColumnType{DataTypeValue: sqlNullString("varchar")}
	if got := columnFullType(factory); got != "varchar" {
		t.Fatalf("columnFullType(fallback) = %q, want the base name", got)
	}
}

func TestTypesEquivalentTreatsAnUnknownSideAsCompatible(t *testing.T) {
	if !typesEquivalent("", "integer") || !typesEquivalent("integer", "") {
		t.Fatal("an empty side must not force an ALTER")
	}
}

func TestStripTypeModifiersKeepsArraySuffix(t *testing.T) {
	cases := map[string]string{
		"varchar(10)[]": "varchar[]",
		"numeric(12,2)": "numeric",
		"vector(3)":     "vector",
		"text":          "text",
	}
	for input, want := range cases {
		if got := stripTypeModifiers(input); got != want {
			t.Fatalf("stripTypeModifiers(%q) = %q, want %q", input, got, want)
		}
	}
}
