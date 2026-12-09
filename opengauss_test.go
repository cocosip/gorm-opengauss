package opengauss

import (
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestInitializeRequiresExactlyOneInput(t *testing.T) {
	cases := []struct {
		name   string
		config Config
		want   string
	}{
		{name: "neither", config: Config{}, want: "one of DSN or Conn"},
		{name: "both", config: Config{DSN: "host=localhost", Conn: &stubPool{}}, want: "mutually exclusive"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := gorm.Open(New(testCase.config), &gorm.Config{})
			if err == nil {
				t.Fatalf("gorm.Open accepted an invalid configuration")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error %q does not contain %q", err, testCase.want)
			}
		})
	}
}

func TestOpenReportsInvalidDSNWithoutNetwork(t *testing.T) {
	cases := []string{
		"host=127.0.0.1 port=not-a-number user=app",
		"host=127.0.0.1 user=app sslmode=invalid-policy",
	}

	for _, dsn := range cases {
		db, err := gorm.Open(Open(dsn), &gorm.Config{})
		if err == nil {
			t.Fatalf("gorm.Open accepted invalid DSN %q", dsn)
		}
		if db.ConnPool != nil {
			t.Fatalf("a failed initialization attached a pool")
		}
	}
}

func TestInitializeKeepsExternalPoolAndUsesConfiguration(t *testing.T) {
	db, dialector, pool := openStubDB(t, "b", "openGauss 7.0.0 build abc")

	if db.ConnPool != gorm.ConnPool(pool) {
		t.Fatalf("db.ConnPool is %T, want the caller's pool", db.ConnPool)
	}
	if statements := pool.statements(); len(statements) != 0 {
		t.Fatalf("initialization issued SQL without being allowed to probe: %v", statements)
	}

	if got := dialector.CompatibilityMode(); got != compatMySQL {
		t.Fatalf("CompatibilityMode() = %q, want %q", got, compatMySQL)
	}
	if got := dialector.ServerVersion(); got != "7.0.0" {
		t.Fatalf("ServerVersion() = %q, want 7.0.0", got)
	}

	createClauses := db.Callback().Create().Clauses
	wantClauses := []string{"INSERT", "VALUES", "ON CONFLICT", "RETURNING"}
	if !equalStrings(createClauses, wantClauses) {
		t.Fatalf("CreateClauses = %v, want %v", createClauses, wantClauses)
	}
	updateClauses := db.Callback().Update().Clauses
	if !equalStrings(updateClauses, []string{"UPDATE", "SET", "FROM", "WHERE"}) {
		t.Fatalf("UpdateClauses = %v", updateClauses)
	}
	deleteClauses := db.Callback().Delete().Clauses
	if !equalStrings(deleteClauses, []string{"DELETE", "FROM", "WHERE"}) {
		t.Fatalf("DeleteClauses = %v", deleteClauses)
	}

	strategy, ok := db.NamingStrategy.(schema.NamingStrategy)
	if !ok {
		t.Fatalf("NamingStrategy is %T, want schema.NamingStrategy", db.NamingStrategy)
	}
	if strategy.IdentifierMaxLength != defaultIdentifierLength {
		t.Fatalf("IdentifierMaxLength = %d, want %d", strategy.IdentifierMaxLength, defaultIdentifierLength)
	}

	if nanos := db.NowFunc().Nanosecond(); nanos%1000 != 0 {
		t.Fatalf("NowFunc() = %d ns, want microsecond precision", nanos)
	}
}

func TestInitializeAppliesNoProbePolicy(t *testing.T) {
	// SkipInitializeWithVersion with an *sql.DB would still avoid the probe.
	// The stub pool proves the same path issues no statement at all.
	_, dialector, pool := openStubDB(t, "", "")
	if got := dialector.ServerVersion(); got != "" {
		t.Fatalf("ServerVersion() = %q, want empty", got)
	}
	if got := dialector.CompatibilityMode(); got != "" {
		t.Fatalf("CompatibilityMode() = %q, want empty", got)
	}
	if statements := pool.statements(); len(statements) != 0 {
		t.Fatalf("unexpected SQL: %v", statements)
	}
}

func TestApplyKeepsCallerNamingAndNowFunc(t *testing.T) {
	strategy := &schema.NamingStrategy{SingularTable: true, IdentifierMaxLength: 10}
	now := func() time.Time { return time.Unix(0, 0).UTC() }

	pool := &stubPool{}
	dialector := New(Config{Conn: pool, CompatibilityMode: "A", SkipInitializeWithVersion: true})
	db, err := gorm.Open(dialector, &gorm.Config{NamingStrategy: strategy, NowFunc: now})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	if db.NamingStrategy != schema.Namer(strategy) {
		t.Fatalf("the caller's naming strategy was replaced")
	}
	if strategy.IdentifierMaxLength != 10 {
		t.Fatalf("IdentifierMaxLength = %d, want the caller's 10", strategy.IdentifierMaxLength)
	}
	if got := db.NowFunc(); !got.Equal(now()) {
		t.Fatalf("NowFunc() = %v, want the caller's function", got)
	}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// customNamer is a schema.Namer that is not a schema.NamingStrategy, so Apply
// must leave it untouched.
type customNamer struct{ schema.NamingStrategy }

func (customNamer) TableName(string) string { return "custom" }

func TestApplyFillsOnlyZeroIdentifierLimits(t *testing.T) {
	pointer := &schema.NamingStrategy{}
	if _, err := gorm.Open(New(Config{Conn: &stubPool{}, SkipInitializeWithVersion: true}),
		&gorm.Config{NamingStrategy: pointer}); err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if pointer.IdentifierMaxLength != defaultIdentifierLength {
		t.Fatalf("pointer strategy limit = %d", pointer.IdentifierMaxLength)
	}

	value := schema.NamingStrategy{}
	db, err := gorm.Open(New(Config{Conn: &stubPool{}, SkipInitializeWithVersion: true}),
		&gorm.Config{NamingStrategy: value})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	filled, ok := db.NamingStrategy.(schema.NamingStrategy)
	if !ok || filled.IdentifierMaxLength != defaultIdentifierLength {
		t.Fatalf("value strategy = %#v", db.NamingStrategy)
	}
	if value.IdentifierMaxLength != 0 {
		t.Fatalf("the caller's value strategy was mutated")
	}

	db, err = gorm.Open(New(Config{Conn: &stubPool{}, SkipInitializeWithVersion: true}),
		&gorm.Config{NamingStrategy: customNamer{}})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if _, ok := db.NamingStrategy.(customNamer); !ok {
		t.Fatalf("a custom namer was replaced by %T", db.NamingStrategy)
	}
}

func TestConfigValidateRejectsNil(t *testing.T) {
	var config *Config
	if err := config.validate(); err == nil {
		t.Fatal("a nil Config was accepted")
	}
}
