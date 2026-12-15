package opengauss

import (
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

type changedTypesModel struct {
	ID     uint64    `gorm:"primaryKey"`
	Amount string    `gorm:"type:numeric(10,4)"`
	When   time.Time `gorm:"type:timestamptz(3)"`
	Wide   int64     `gorm:"type:int8"`
	Label  string    `gorm:"type:character varying(30)"`
}

func (changedTypesModel) TableName() string { return "og_changed_types" }

func TestMigrateColumnDetectsExplicitTypeChanges(t *testing.T) {
	cat := &catalog{columns: [][]any{
		{"id", false, "bigint", nil, nil, nil, nil, "nextval('og_changed_types_id_seq'::regclass)", "", "NO"},
		{"amount", true, "numeric(10,2)", nil, int64(10), int64(2), nil, "", "", "NO"},
		{"when", true, "timestamp(6) with time zone", nil, nil, nil, int64(6), "", "", "NO"},
		{"wide", true, "integer", nil, nil, nil, nil, "", "", "NO"},
		{"label", true, "character(30)", int64(30), nil, nil, nil, "", "", "NO"},
	}}
	db, target := openSchemaCatalogDB(t, cat)
	columns, err := db.Migrator().ColumnTypes(&changedTypesModel{})
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	byName := mapColumnsByName(columns)
	parsed := requireSchema(t, &changedTypesModel{})

	for _, name := range []string{"amount", "when", "wide", "label"} {
		live := byName[name]
		if live == nil {
			t.Fatalf("catalog did not report column %q", name)
		}
		if err := db.Migrator().MigrateColumn(&changedTypesModel{}, parsed.FieldsByDBName[name], live); err != nil {
			t.Fatalf("MigrateColumn(%s): %v", name, err)
		}
	}

	statements := target.statements()
	for _, want := range []string{
		`ALTER TABLE "og_changed_types" ALTER COLUMN "amount" TYPE numeric(10,4) USING "amount"::numeric(10,4)`,
		`ALTER TABLE "og_changed_types" ALTER COLUMN "when" TYPE timestamptz(3) USING "when"::timestamptz(3)`,
		`ALTER TABLE "og_changed_types" ALTER COLUMN "wide" TYPE int8 USING "wide"::int8`,
		`ALTER TABLE "og_changed_types" ALTER COLUMN "label" TYPE character varying(30) USING "label"::character varying(30)`,
	} {
		requireStatementContaining(t, statements, want)
	}
}

func mapColumnsByName(columns []gorm.ColumnType) map[string]gorm.ColumnType {
	byName := make(map[string]gorm.ColumnType, len(columns))
	for _, column := range columns {
		byName[column.Name()] = column
	}
	return byName
}

type timezoneDefaultModel struct {
	ID uint64    `gorm:"primaryKey"`
	At time.Time `gorm:"type:timestamp(6) with time zone;default:CURRENT_TIMESTAMP"`
}

func (timezoneDefaultModel) TableName() string { return "og_timezone_defaults" }

func TestMigrateColumnLeavesLongTimezoneTagAndDefaultUnchanged(t *testing.T) {
	cat := &catalog{columns: [][]any{
		{"id", false, "bigint", nil, nil, nil, nil, "nextval('og_timezone_defaults_id_seq'::regclass)", "", "NO"},
		{"at", true, "timestamp(6) with time zone", nil, nil, nil, int64(6), "CURRENT_TIMESTAMP", "", "NO"},
	}}
	db, target := openSchemaCatalogDB(t, cat)
	columns, err := db.Migrator().ColumnTypes(&timezoneDefaultModel{})
	if err != nil {
		t.Fatalf("ColumnTypes: %v", err)
	}
	byName := mapColumnsByName(columns)
	field := requireSchema(t, &timezoneDefaultModel{}).LookUpField("At")
	if byName["at"] == nil {
		t.Fatal("catalog did not report column at")
	}

	for run := 0; run < 2; run++ {
		if err := db.Migrator().MigrateColumn(&timezoneDefaultModel{}, field, byName["at"]); err != nil {
			t.Fatalf("MigrateColumn run %d: %v", run+1, err)
		}
	}
	for _, statement := range target.statements() {
		trimmed := strings.ToUpper(strings.TrimSpace(statement))
		if strings.HasPrefix(trimmed, "ALTER TABLE") || strings.HasPrefix(trimmed, "COMMENT ON") {
			t.Fatalf("a stable long-form time-zone column emitted %q", statement)
		}
	}
}

type ignoredDefaultModel struct {
	ID    uint64 `gorm:"primaryKey"`
	Value string `gorm:"default:(-)"`
}

func (ignoredDefaultModel) TableName() string { return "og_ignored_defaults" }

func TestAlterColumnNeverSetsTheIgnoreDefaultMarker(t *testing.T) {
	parsed := requireSchema(t, &ignoredDefaultModel{})
	field := parsed.LookUpField("Value")
	if field == nil || !field.HasDefaultValue {
		t.Fatalf("default:(-) field = %#v", field)
	}

	// No live default: nothing to drop and nothing invalid to set.
	cat := &catalog{columns: [][]any{
		{"value", true, "text", nil, nil, nil, nil, "", "", "NO"},
	}}
	db, target := openSchemaCatalogDB(t, cat)
	if err := db.Migrator().AlterColumn(&ignoredDefaultModel{}, "Value"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	for _, statement := range target.statements() {
		if strings.Contains(statement, "DEFAULT") {
			t.Fatalf("default:(-) emitted %q", statement)
		}
	}

	// A live default is dropped, as in GORM's PostgreSQL migrator.
	cat = &catalog{columns: [][]any{
		{"value", true, "text", nil, nil, nil, nil, "'old'::text", "", "NO"},
	}}
	db, target = openSchemaCatalogDB(t, cat)
	if err := db.Migrator().AlterColumn(&ignoredDefaultModel{}, "Value"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	requireStatementContaining(t, target.statements(),
		`ALTER TABLE "og_ignored_defaults" ALTER COLUMN "value" DROP DEFAULT`)
}

type ignoredCommentModel struct {
	ID      uint64 `gorm:"primaryKey"`
	Kept    string `gorm:"-:migration;comment:hidden comment"`
	Visible string `gorm:"comment:visible comment"`
}

func (ignoredCommentModel) TableName() string { return "og_ignored_comments" }

func TestCommentColumnsSkipsIgnoredMigrationFields(t *testing.T) {
	db, _, pool := openStubDB(t, "", "")
	if err := db.Migrator().CreateTable(&ignoredCommentModel{}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	statements := pool.statements()
	requireStatementContaining(t, statements,
		`COMMENT ON COLUMN "og_ignored_comments"."visible" IS E'visible comment'`)
	for _, statement := range statements {
		if strings.Contains(statement, "hidden comment") ||
			(strings.HasPrefix(statement, "COMMENT ON") && strings.Contains(statement, `"kept"`)) {
			t.Fatalf("an ignored field emitted %q", statement)
		}
	}
}

func TestDryRunAutoMigrateCanIntrospectAnExistingColumn(t *testing.T) {
	cat := &catalog{
		count: 1,
		columns: [][]any{
			{"id", false, "bigint", nil, nil, nil, nil, "nextval('og_widgets_id_seq'::regclass)", "", "NO"},
			{"name", true, "character varying(10)", int64(10), nil, nil, nil, "", "schema comment", "NO"},
		},
	}
	db, _ := openSchemaCatalogDB(t, cat)
	if err := dryRun(db).AutoMigrate(&schemaWidget{}); err != nil {
		t.Fatalf("dry-run AutoMigrate: %v", err)
	}
}
