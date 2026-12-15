package opengauss

import (
	"database/sql"
	"strings"
	"testing"

	"gorm.io/gorm/clause"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
)

func TestDefaultValueExpressionRendersLiteral(t *testing.T) {
	db, dialector, _ := openStubDB(t, "", "")
	m := Migrator{Migrator: migratorBase(db, dialector), dialector: dialector}
	parsed := requireSchema(t, &flagModel{})

	expression, ok := m.defaultValueExpression(parsed.LookUpField("Flag")).(clause.Expr)
	if !ok {
		t.Fatalf("default value is not a clause.Expr")
	}
	if expression.SQL != "true" {
		t.Fatalf("boolean default rendered as %q, want true", expression.SQL)
	}
	if strings.Contains(expression.SQL, "$") {
		t.Fatalf("DDL default kept a bind placeholder: %q", expression.SQL)
	}
}

func TestDefaultValueExpressionKeepsARawExpression(t *testing.T) {
	db, dialector, _ := openStubDB(t, "", "")
	m := Migrator{Migrator: migratorBase(db, dialector), dialector: dialector}

	expression, ok := m.defaultValueExpression(&schema.Field{DefaultValue: "(1 = 1)"}).(clause.Expr)
	if !ok || expression.SQL != "(1 = 1)" {
		t.Fatalf("defaultValueExpression = %#v", expression)
	}
}

func TestBooleanLiteralDefaultIsIgnoredByTheDiff(t *testing.T) {
	parsed := requireSchema(t, &flagModel{})
	field := parsed.LookUpField("Flag")

	live := migrator.ColumnType{DefaultValueValue: sql.NullString{String: "false", Valid: true}}
	if !isBooleanLiteralDefault(live, field) {
		t.Fatalf("the catalog text %q was not recognized", "false")
	}

	view := columnTypeView{base: live, field: field, unreadableDefault: true}
	value, ok := view.DefaultValue()
	if !ok || value != field.DefaultValue {
		t.Fatalf("DefaultValue() = (%q, %v), want the declared default", value, ok)
	}

	expression := migrator.ColumnType{DefaultValueValue: sql.NullString{String: "(1 = 1)", Valid: true}}
	if isBooleanLiteralDefault(expression, field) {
		t.Fatalf("an expression default must stay comparable")
	}
}

func TestColumnTypeViewHidesUndeclaredPrecision(t *testing.T) {
	undeclared := requireSchema(t, &flagModel{}).LookUpField("Flag")
	view := columnTypeView{
		base:  migrator.ColumnType{DecimalSizeValue: sql.NullInt64{Int64: 6, Valid: true}},
		field: undeclared,
	}
	if _, _, ok := view.DecimalSize(); ok {
		t.Fatalf("a precision the model does not declare must not be compared")
	}

	declared := requireSchema(t, &dataTypes{}).LookUpField("AtMilli")
	view = columnTypeView{
		base:  migrator.ColumnType{DecimalSizeValue: sql.NullInt64{Int64: 6, Valid: true}},
		field: declared,
	}
	if precision, _, ok := view.DecimalSize(); !ok || precision != 6 {
		t.Fatalf("DecimalSize() = (%d, %v), want the live precision 6", precision, ok)
	}
}

func TestNeedsCommentSyncComparesTheLiveComment(t *testing.T) {
	field := requireSchema(t, &user{}).LookUpField("Note")

	unchanged := migrator.ColumnType{CommentValue: sql.NullString{String: "user note", Valid: true}}
	if needsCommentSync(unchanged, field) {
		t.Fatal("an unchanged comment would be rewritten on every AutoMigrate")
	}

	changed := migrator.ColumnType{CommentValue: sql.NullString{String: "stale", Valid: true}}
	if !needsCommentSync(changed, field) {
		t.Fatal("a different live comment was not detected")
	}

	missing := migrator.ColumnType{}
	if !needsCommentSync(missing, field) {
		t.Fatal("a column without a comment was not detected")
	}
}

func TestNormalizeTypeName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "bigint", want: "bigint"},
		{in: "integer", want: "integer"},
		{in: "boolean", want: "boolean"},
		{in: "numeric(20,0)", want: "numeric(20,0)"},
		{in: "character varying(50)", want: "varchar(50)"},
		{in: "character varying", want: "varchar"},
		{in: "character(10)", want: "char(10)"},
		{in: "timestamp(6) with time zone", want: "timestamptz(6)"},
		{in: "timestamp with time zone", want: "timestamptz"},
		{in: "timestamp(6) without time zone", want: "timestamp(6)"},
		{in: "timestamp without time zone", want: "timestamp"},
		{in: "time with time zone", want: "timetz"},
		{in: "time(6) with time zone", want: "timetz(6)"},
		{in: "time without time zone", want: "time"},
		{in: "time(6) without time zone", want: "time(6)"},
		{in: "timetz", want: "timetz"},
		{in: "BYTEA", want: "bytea"},
		{in: "  text  ", want: "text"},
	}

	for _, testCase := range cases {
		if got := normalizeTypeName(testCase.in); got != testCase.want {
			t.Fatalf("normalizeTypeName(%q) = %q, want %q", testCase.in, got, testCase.want)
		}
	}
}

func TestIsTimeTypeName(t *testing.T) {
	for _, name := range []string{
		"timestamp", "timestamp(6) with time zone", "time", "time(6)",
		"time with time zone", "time(6) without time zone", "timetz", "timetz(6)",
	} {
		if !isTimeTypeName(name) {
			t.Fatalf("isTimeTypeName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"bigint", "numeric", "time_zone", "date"} {
		if isTimeTypeName(name) {
			t.Fatalf("isTimeTypeName(%q) = true, want false", name)
		}
	}
}

// escapedCommentModel carries a comment with a quote and a backslash, so the
// emitted literal must use the driver's E-string quoting.
type escapedCommentModel struct {
	ID   uint64 `gorm:"primaryKey"`
	Note string `gorm:"comment:it's a \\ path"`
}

func (escapedCommentModel) TableName() string { return "og_escaped_comments" }

func TestCommentLiteralUsesDriverQuoting(t *testing.T) {
	if got := requireSchema(t, &escapedCommentModel{}).LookUpField("Note").Comment; got != `it's a \ path` {
		t.Fatalf("schema comment = %q", got)
	}
	db, _, pool := openStubDB(t, "", "")
	if err := db.Migrator().CreateTable(&escapedCommentModel{}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	var found bool
	for _, statement := range pool.statements() {
		if strings.Contains(statement,
			`COMMENT ON COLUMN "og_escaped_comments"."note" IS E'it''s a \\ path'`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the comment literal was not escaped by the driver: %v", pool.statements())
	}
}

func TestCreateTableEmitsCommentsAndSerialKey(t *testing.T) {
	db, _, pool := openStubDB(t, "", "")

	if err := db.Migrator().CreateTable(&user{}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	statements := pool.statements()
	if len(statements) == 0 {
		t.Fatal("CreateTable executed no statement")
	}

	var create string
	for _, statement := range statements {
		if strings.HasPrefix(statement, "CREATE TABLE") {
			create = statement
			break
		}
	}
	if create == "" {
		t.Fatalf("no CREATE TABLE in %v", statements)
	}

	for _, want := range []string{`"og_users"`, "bigserial", "varchar(50)", "bytea", "timestamptz(6)", "boolean"} {
		if !strings.Contains(create, want) {
			t.Fatalf("CREATE TABLE %q does not contain %q", create, want)
		}
	}

	var dataComment, noteComment bool
	for _, statement := range statements {
		if strings.Contains(statement, `COMMENT ON COLUMN "og_users"."data" IS E'raw payload'`) {
			dataComment = true
		}
		if strings.Contains(statement, `COMMENT ON COLUMN "og_users"."note" IS E'user note'`) {
			noteComment = true
		}
		if strings.Contains(statement, "COMMENT") && !strings.Contains(statement, "'") {
			t.Fatalf("comment statement is not a literal: %q", statement)
		}
	}
	if !dataComment || !noteComment {
		t.Fatalf("column comments missing in %v", statements)
	}
}
