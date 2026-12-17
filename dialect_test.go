package opengauss

import (
	"errors"
	"math"
	"strings"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestQuoteTo(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "users", want: `"users"`},
		{in: "public.users", want: `"public"."users"`},
		{in: `weird"name`, want: `"weird""name"`},
		{in: "", want: ""},
		{in: "*", want: "*"},
		{in: `"already"`, want: `"already"`},
		{in: `"a.b"`, want: `"a.b"`},
		{in: `schema."a.b"`, want: `"schema"."a.b"`},
		{in: `"a""b"`, want: `"a""b"`},
		{in: "`backtick`", want: "\"`backtick`\""},
		{in: "[bracket]", want: `"[bracket]"`},
	}

	dialector := &Dialector{Config: &Config{}}
	for _, testCase := range cases {
		var builder strings.Builder
		dialector.QuoteTo(&builder, testCase.in)
		if got := builder.String(); got != testCase.want {
			t.Fatalf("QuoteTo(%q) = %q, want %q", testCase.in, got, testCase.want)
		}
	}
}

func TestQuoteToUsesBackticksInCompatibilityModeB(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "users", want: "`users`"},
		{in: "public.users", want: "`public`.`users`"},
		{in: "weird`name", want: "U&\"weird`name\""},
		{in: "a`b\"c\\d", want: "U&\"a`b\"\"c\\\\d\""},
		{in: "schema.weird`name", want: "`schema`.U&\"weird`name\""},
		{in: "U&\"weird`name\"", want: "U&\"weird`name\""},
		{in: "U&\"a.b\"", want: "U&\"a.b\""},
		{in: "schema.U&\"a.b\"", want: "`schema`.U&\"a.b\""},
		{in: "", want: ""},
		{in: "*", want: "*"},
		{in: `"already"`, want: "`\"already\"`"},
		{in: "`already`", want: "`already`"},
		{in: "`a.b`", want: "`a.b`"},
		{in: "schema.`a.b`", want: "`schema`.`a.b`"},
	}

	dialector := &Dialector{Config: &Config{compat: compatMySQL}}
	for _, testCase := range cases {
		var builder strings.Builder
		dialector.QuoteTo(&builder, testCase.in)
		if got := builder.String(); got != testCase.want {
			t.Fatalf("QuoteTo(%q) = %q, want %q", testCase.in, got, testCase.want)
		}
	}
}

func TestBindVarToNumbersPlaceholders(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}
	stmt := &gorm.Statement{}
	var builder strings.Builder

	stmt.Vars = append(stmt.Vars, 1)
	dialector.BindVarTo(&builder, stmt, 1)
	stmt.Vars = append(stmt.Vars, "two")
	dialector.BindVarTo(&builder, stmt, "two")

	if got, want := builder.String(), "$1$2"; got != want {
		t.Fatalf("placeholders = %q, want %q", got, want)
	}
}

// Argument conversion is the driver's job: since v0.1.2 it accepts a uint64
// above MaxInt64 itself, so the dialector must not rewrite the value.
func TestBindVarToLeavesArgumentsUntouched(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}
	var builder strings.Builder

	stmt := &gorm.Statement{Vars: []interface{}{uint64(math.MaxUint64)}}
	dialector.BindVarTo(&builder, stmt, uint64(math.MaxUint64))
	if got, want := stmt.Vars[0], uint64(math.MaxUint64); got != want {
		t.Fatalf("BindVarTo rewrote the argument to %v", got)
	}
	if got, want := builder.String(), "$1"; got != want {
		t.Fatalf("placeholder = %q, want %q", got, want)
	}
}

func TestExplainRendersNumericPlaceholders(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}
	rendered := dialector.Explain(`SELECT * FROM "og_items" WHERE "id" = $1 AND "name" = $2`, 42, "x")

	if strings.Contains(rendered, "$1") || strings.Contains(rendered, "$2") {
		t.Fatalf("Explain left a placeholder in place: %s", rendered)
	}
	if !strings.Contains(rendered, "42") || !strings.Contains(rendered, "x") {
		t.Fatalf("Explain dropped a value: %s", rendered)
	}
}

func TestSavePointStatements(t *testing.T) {
	db, dialector, pool := openStubDB(t, "", "")

	if err := dialector.SavePoint(db, "sp_one"); err != nil {
		t.Fatalf("SavePoint: %v", err)
	}
	if err := dialector.RollbackTo(db, "sp_one"); err != nil {
		t.Fatalf("RollbackTo: %v", err)
	}

	statements := pool.statements()
	if len(statements) != 2 {
		t.Fatalf("executed %v, want two statements", statements)
	}
	if want := `SAVEPOINT "sp_one"`; statements[0] != want {
		t.Fatalf("SavePoint SQL = %q, want %q", statements[0], want)
	}
	if want := `ROLLBACK TO SAVEPOINT "sp_one"`; statements[1] != want {
		t.Fatalf("RollbackTo SQL = %q, want %q", statements[1], want)
	}
}

func TestUpsertUsesMySQLSyntaxInCompatibilityModeB(t *testing.T) {
	db, _, _ := openStubDB(t, compatMySQL, "7.0.0")

	cases := []struct {
		name     string
		conflict clause.OnConflict
		want     string
	}{
		{
			name: "do update",
			conflict: clause.OnConflict{
				Columns:   []clause.Column{{Name: "id"}},
				DoUpdates: clause.AssignmentColumns([]string{"name"}),
			},
			want: "ON DUPLICATE KEY UPDATE `name`=VALUES(`name`)",
		},
		{
			name:     "update all",
			conflict: clause.OnConflict{UpdateAll: true},
			want:     "ON DUPLICATE KEY UPDATE `name`=VALUES(`name`)",
		},
		{
			name:     "do nothing",
			conflict: clause.OnConflict{DoNothing: true},
			want:     "ON DUPLICATE KEY UPDATE `id`=`id`",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			tx := dryRun(db).Clauses(testCase.conflict).Create(&item{ID: 1, Name: "a"})
			if tx.Error != nil {
				t.Fatalf("Create: %v", tx.Error)
			}
			sql := tx.Statement.SQL.String()
			if !strings.Contains(sql, testCase.want) {
				t.Fatalf("SQL %q does not contain %q", sql, testCase.want)
			}
			if strings.Contains(sql, "ON CONFLICT") {
				t.Fatalf("SQL %q kept the PostgreSQL conflict syntax", sql)
			}
		})
	}
}

func TestUpsertUsesMySQLSyntaxAndKeepsReturningInCAndD(t *testing.T) {
	for _, mode := range []string{compatC, compatD} {
		t.Run(mode, func(t *testing.T) {
			db, _, _ := openStubDB(t, mode, "7.0.0")

			tx := dryRun(db).Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "id"}},
				DoUpdates: clause.AssignmentColumns([]string{"name"}),
			}).Create(&item{ID: 1, Name: "a"})
			if tx.Error != nil {
				t.Fatalf("Create: %v", tx.Error)
			}
			sql := tx.Statement.SQL.String()
			if !strings.Contains(sql, "ON DUPLICATE KEY UPDATE") {
				t.Fatalf("SQL %q lacks the MySQL upsert form", sql)
			}
			if strings.Contains(sql, "ON CONFLICT") {
				t.Fatalf("SQL %q kept the PostgreSQL conflict syntax", sql)
			}
			if !strings.Contains(sql, "RETURNING") {
				t.Fatalf("SQL %q dropped RETURNING, which C/D accept on upsert: %s", sql, sql)
			}
		})
	}
}

func TestUpsertFailsClosedForUnsupportedShape(t *testing.T) {
	db, _, _ := openStubDB(t, compatMySQL, "7.0.0")

	tx := dryRun(db).Clauses(clause.OnConflict{OnConstraint: "og_items_pkey", DoNothing: true}).
		Create(&item{ID: 1})
	if !errors.Is(tx.Error, errUpsertUnsupported) {
		t.Fatalf("error = %v, want errUpsertUnsupported", tx.Error)
	}
}

func TestUpsertUsesStandardSyntaxWhenModeIsUnknown(t *testing.T) {
	db, _, _ := openStubDB(t, "", "")

	tx := dryRun(db).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"name"}),
	}).Create(&item{ID: 1, Name: "a"})
	if tx.Error != nil {
		t.Fatalf("Create: %v", tx.Error)
	}

	sql := tx.Statement.SQL.String()
	if !strings.Contains(sql, `ON CONFLICT ("id") DO UPDATE SET`) {
		t.Fatalf("SQL %q lacks the standard ON CONFLICT form", sql)
	}
	if !strings.Contains(sql, `"excluded"."name"`) {
		t.Fatalf("SQL %q lacks the excluded reference", sql)
	}
}

func TestUpsertDropsReturningInCompatibilityModeB(t *testing.T) {
	db, _, _ := openStubDB(t, compatMySQL, "7.0.0")

	tx := dryRun(db).Clauses(clause.OnConflict{DoNothing: true}).Create(&item{Name: "a"})
	if tx.Error != nil {
		t.Fatalf("Create: %v", tx.Error)
	}
	if sql := tx.Statement.SQL.String(); strings.Contains(sql, "RETURNING") {
		t.Fatalf("upsert kept RETURNING, which the server rejects: %s", sql)
	}
}

func TestInsertKeepsReturningInCompatibilityModeB(t *testing.T) {
	db, _, _ := openStubDB(t, compatMySQL, "7.0.0")

	tx := dryRun(db).Create(&item{Name: "a"})
	if tx.Error != nil {
		t.Fatalf("Create: %v", tx.Error)
	}
	if sql := tx.Statement.SQL.String(); !strings.Contains(sql, "RETURNING") {
		t.Fatalf("plain insert lost RETURNING, so generated keys cannot be read: %s", sql)
	}
}

func TestUpsertMySQLValueShapes(t *testing.T) {
	db, _, _ := openStubDB(t, compatMySQL, "7.0.0")

	// A literal is bound as a parameter.
	literal := dryRun(db).Clauses(clause.OnConflict{
		DoUpdates: clause.Assignments(map[string]any{"name": "literal"}),
	}).Create(&item{Name: "a"})
	if literal.Error != nil {
		t.Fatalf("Create: %v", literal.Error)
	}
	if sql := literal.Statement.SQL.String(); !strings.Contains(sql, "ON DUPLICATE KEY UPDATE `name`=$") {
		t.Fatalf("a literal assignment was not bound: %s", sql)
	}

	// A column reference is quoted, not treated as the excluded row.
	reference := dryRun(db).Clauses(clause.OnConflict{
		DoUpdates: clause.Assignments(map[string]any{"name": clause.Column{Name: "other"}}),
	}).Create(&item{Name: "a"})
	if reference.Error != nil {
		t.Fatalf("Create: %v", reference.Error)
	}
	if sql := reference.Statement.SQL.String(); !strings.Contains(sql, "ON DUPLICATE KEY UPDATE `name`=`other`") {
		t.Fatalf("a column reference was not quoted: %s", sql)
	}
}

func TestUpsertDoNothingNeedsAColumn(t *testing.T) {
	db, _, _ := openStubDB(t, compatMySQL, "7.0.0")

	err := dryRun(db).Table("bare_rows").Clauses(clause.OnConflict{DoNothing: true}).
		Create(map[string]any{"id": 1}).Error
	if !errors.Is(err, errUpsertNeedsColumn) {
		t.Fatalf("error = %v, want errUpsertNeedsColumn", err)
	}
}

func TestUpsertBuilderIgnoresUnrelatedClauses(t *testing.T) {
	statement := &gorm.Statement{}
	buildOnConflictMySQL(clause.Clause{Expression: clause.Expr{SQL: "unrelated"}}, statement)
	if statement.SQL.Len() != 0 {
		t.Fatalf("the builder wrote %q for an unrelated expression", statement.SQL.String())
	}
}

// plainBuilder is a clause.Builder that is not a *gorm.Statement, so the
// DO NOTHING fallback has no model to name a no-op column.
type plainBuilder struct{ errs []error }

func (b *plainBuilder) WriteByte(byte) error            { return nil }
func (b *plainBuilder) WriteString(string) (int, error) { return 0, nil }
func (b *plainBuilder) WriteQuoted(interface{})         {}
func (b *plainBuilder) AddVar(clause.Writer, ...any)    {}
func (b *plainBuilder) AddError(err error) error {
	b.errs = append(b.errs, err)
	return err
}

func TestUpsertDoNothingNeedsAStatement(t *testing.T) {
	builder := &plainBuilder{}
	buildOnConflictMySQL(clause.Clause{Expression: clause.OnConflict{DoNothing: true}}, builder)
	if len(builder.errs) != 1 || !errors.Is(builder.errs[0], errUpsertNeedsColumn) {
		t.Fatalf("errors = %v, want errUpsertNeedsColumn", builder.errs)
	}
}

// noKeyItem has no primary key, so a B-mode DO NOTHING defers to its first
// column.
type noKeyItem struct{ Name string }

func (noKeyItem) TableName() string { return "og_no_key" }

type keyedItem struct {
	ID      uint64 `gorm:"primaryKey"`
	Name    string `gorm:"uniqueIndex"`
	Balance int64
	Note    string
}

func (keyedItem) TableName() string { return "og_keyed_items" }

type compositeKeyItem struct {
	ID uint64 `gorm:"primaryKey"`
	A  string `gorm:"uniqueIndex:uni_ab"`
	B  string `gorm:"uniqueIndex:uni_ab"`
	C  int
}

func (compositeKeyItem) TableName() string { return "og_composite_key_items" }

type onlyKeyItem struct {
	ID uint64 `gorm:"primaryKey"`
}

func (onlyKeyItem) TableName() string { return "og_only_key_items" }

func TestUpsertCAndDFiltersKeyAssignmentsFromUpdateAll(t *testing.T) {
	for _, mode := range []string{compatC, compatD} {
		t.Run(mode, func(t *testing.T) {
			db, _, _ := openStubDB(t, mode, "7.0.0")
			tx := dryRun(db).Clauses(clause.OnConflict{UpdateAll: true}).
				Create(&keyedItem{ID: 1, Name: "a", Balance: 2, Note: "n"})
			if tx.Error != nil {
				t.Fatalf("Create: %v", tx.Error)
			}
			sql := tx.Statement.SQL.String()
			if strings.Contains(sql, `"name"=VALUES("name")`) {
				t.Fatalf("SQL %q assigns the unique key column", sql)
			}
			if !strings.Contains(sql, `"balance"=VALUES("balance")`) {
				t.Fatalf("SQL %q lost the non-key assignment", sql)
			}
		})
	}
}

func TestUpsertCAndDFiltersCompositeUniqueKeys(t *testing.T) {
	db, _, _ := openStubDB(t, compatC, "7.0.0")
	tx := dryRun(db).Clauses(clause.OnConflict{UpdateAll: true}).
		Create(&compositeKeyItem{ID: 1, A: "a", B: "b", C: 3})
	if tx.Error != nil {
		t.Fatalf("Create: %v", tx.Error)
	}
	sql := tx.Statement.SQL.String()
	for _, column := range []string{"a", "b"} {
		if strings.Contains(sql, `"`+column+`"=VALUES("`+column+`")`) {
			t.Fatalf("SQL %q assigns composite unique column %s", sql, column)
		}
	}
	if !strings.Contains(sql, `"c"=VALUES("c")`) {
		t.Fatalf("SQL %q lost the non-key assignment", sql)
	}
}

func TestUpsertCAndDFailsClosedOnExplicitKeyAssignment(t *testing.T) {
	for _, mode := range []string{compatC, compatD} {
		t.Run(mode, func(t *testing.T) {
			db, _, _ := openStubDB(t, mode, "7.0.0")
			tx := dryRun(db).Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "name"}},
				DoUpdates: clause.Assignments(map[string]any{"name": "other"}),
			}).Create(&keyedItem{Name: "a"})
			if !errors.Is(tx.Error, errUpsertKeyUpdateUnsupported) {
				t.Fatalf("error = %v, want errUpsertKeyUpdateUnsupported", tx.Error)
			}
		})
	}
}

func TestUpsertCAndDDoNothingUsesANonKeyColumn(t *testing.T) {
	db, _, _ := openStubDB(t, compatC, "7.0.0")
	tx := dryRun(db).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&keyedItem{ID: 1, Name: "a", Balance: 2})
	if tx.Error != nil {
		t.Fatalf("Create: %v", tx.Error)
	}
	sql := tx.Statement.SQL.String()
	if !strings.Contains(sql, `ON DUPLICATE KEY UPDATE "balance"="balance"`) {
		t.Fatalf("SQL %q does not self-assign a non-key column", sql)
	}
}

func TestUpsertCAndDDoNothingNeedsANonKeyColumn(t *testing.T) {
	db, _, _ := openStubDB(t, compatD, "7.0.0")
	tx := dryRun(db).Clauses(clause.OnConflict{DoNothing: true}).Create(&onlyKeyItem{ID: 1})
	if !errors.Is(tx.Error, errUpsertNeedsColumn) {
		t.Fatalf("error = %v, want errUpsertNeedsColumn", tx.Error)
	}
}

func TestUpsertDoNothingFallsBackToTheFirstColumn(t *testing.T) {
	db, _, _ := openStubDB(t, compatMySQL, "7.0.0")

	result := dryRun(db).Clauses(clause.OnConflict{DoNothing: true}).Create(&noKeyItem{Name: "a"})
	if result.Error != nil {
		t.Fatalf("Create: %v", result.Error)
	}
	if sql := result.Statement.SQL.String(); !strings.Contains(sql, "ON DUPLICATE KEY UPDATE `name`=`name`") {
		t.Fatalf("the no-op column fell back wrongly: %s", sql)
	}
}

func TestUpsertFailsClosedForExcludedInsideExpressions(t *testing.T) {
	for _, mode := range []string{compatMySQL, compatC, compatD} {
		t.Run(mode, func(t *testing.T) {
			db, _, _ := openStubDB(t, mode, "7.0.0")
			values := map[string]any{
				"raw expression":       gorm.Expr("excluded.name || 'x'"),
				"quoted expression":    gorm.Expr(`"excluded"."name" || 'x'`),
				"expression parameter": gorm.Expr("? || 'x'", clause.Column{Table: "excluded", Name: "name"}),
			}
			for name, value := range values {
				tx := dryRun(db).Clauses(clause.OnConflict{
					DoUpdates: clause.Assignments(map[string]any{"name": value}),
				}).Create(&item{Name: "a"})
				if !errors.Is(tx.Error, errUpsertExcludedReference) {
					t.Fatalf("%s error = %v, want errUpsertExcludedReference", name, tx.Error)
				}
			}

			tx := dryRun(db).Clauses(clause.OnConflict{
				DoUpdates: clause.Assignments(map[string]any{"name": gorm.Expr("UPPER(?)", "x")}),
			}).Create(&item{Name: "a"})
			if tx.Error != nil {
				t.Fatalf("an expression without excluded was rejected: %v", tx.Error)
			}
		})
	}
}

func TestContainsExcludedReference(t *testing.T) {
	cases := []struct {
		value interface{}
		want  bool
	}{
		{value: clause.Column{Table: "excluded", Name: "id"}, want: true},
		{value: &clause.Column{Table: "EXCLUDED", Name: "id"}, want: true},
		{value: &clause.Column{Name: "id"}, want: false},
		{value: clause.Column{Name: "id"}, want: false},
		{value: clause.Expr{SQL: "? + 1", Vars: []interface{}{clause.Column{Table: "excluded", Name: "id"}}}, want: true},
		{value: clause.Expr{SQL: "upper(name)"}, want: false},
		{value: (*clause.Expr)(nil), want: false},
		{value: 42, want: false},
	}
	for _, testCase := range cases {
		if got := containsExcludedReference(testCase.value); got != testCase.want {
			t.Fatalf("containsExcludedReference(%#v) = %v, want %v", testCase.value, got, testCase.want)
		}
	}
}
