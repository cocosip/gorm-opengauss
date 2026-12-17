package opengauss

import (
	"context"
	"strings"
	"testing"

	obdriver "github.com/cocosip/go-opengauss"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const compatibilityTestDSN = "host=127.0.0.1 port=5432 user=app password=secret dbname=app sslmode=disable"

func TestCanonicalCompat(t *testing.T) {
	valid := map[string]string{
		"":       "",
		"auto":   "",
		" AUTO ": "",
		"a":      "A",
		" b ":    "B",
		"c":      "C",
		"pg":     "PG",
		"D":      "D",
	}
	for input, want := range valid {
		got, ok := canonicalCompat(input)
		if !ok || got != want {
			t.Errorf("canonicalCompat(%q) = %q, %v; want %q, true", input, got, ok, want)
		}
	}
	for _, input := range []string{"mysql", "postgres", "B_FORMAT", "auto mode", "1"} {
		if got, ok := canonicalCompat(input); ok || got != "" {
			t.Errorf("canonicalCompat(%q) = %q, %v; want empty, false", input, got, ok)
		}
	}
}

func TestResolveDriverConfigCompatibilityMode(t *testing.T) {
	cases := []struct {
		name         string
		dsnParams    string
		configured   string
		wantMode     string
		wantOverride bool
		wantErr      string
	}{
		{name: "neither declares a mode"},
		{name: "DSN auto", dsnParams: " compatibilityMode=auto"},
		{name: "DSN concrete is inherited", dsnParams: " compatibilityMode=b", wantMode: "B"},
		{name: "DSN alias is inherited", dsnParams: " compatibility_mode=pg", wantMode: "PG"},
		{name: "dialect auto defers to DSN", dsnParams: " compatibilityMode=C", configured: "auto", wantMode: "C"},
		{name: "dialect overrides DSN auto", dsnParams: " compatibilityMode=auto", configured: "b", wantMode: "B", wantOverride: true},
		{name: "dialect overrides omitted mode", configured: "d", wantMode: "D", wantOverride: true},
		{name: "equal declarations need no override", dsnParams: " compatibilityMode=B", configured: "b", wantMode: "B"},
		{name: "conflicting declarations", dsnParams: " compatibilityMode=PG", configured: "B", wantErr: "conflicts"},
		{name: "unsupported DSN value", dsnParams: " compatibilityMode=oracle", wantErr: "unsupported compatibilityMode"},
		{name: "unsupported dialect value", configured: "oracle", wantErr: "unsupported compatibility mode"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			config := &Config{
				DSN:               compatibilityTestDSN + testCase.dsnParams,
				CompatibilityMode: testCase.configured,
			}
			err := config.validate()
			var (
				driverConfig *obdriver.Config
				override     bool
			)
			if err == nil {
				driverConfig, override, err = config.resolveDriverConfig()
			}
			if testCase.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), testCase.wantErr) {
					t.Fatalf("error = %v, want it to contain %q", err, testCase.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if config.CompatibilityMode != testCase.wantMode {
				t.Errorf("Config.CompatibilityMode = %q, want %q", config.CompatibilityMode, testCase.wantMode)
			}
			if override != testCase.wantOverride {
				t.Errorf("override = %v, want %v", override, testCase.wantOverride)
			}
			wantDriverMode := testCase.wantMode
			if wantDriverMode == "" {
				wantDriverMode = string(obdriver.CompatibilityModeAuto)
			}
			if got := string(driverConfig.CompatibilityMode); got != wantDriverMode {
				t.Errorf("driver CompatibilityMode = %q, want %q", got, wantDriverMode)
			}
			if _, err := obdriver.NewConnectorFromConfig(*driverConfig); err != nil {
				t.Fatalf("NewConnectorFromConfig: %v", err)
			}
		})
	}
}

func TestInitializeRejectsUnsupportedCompatibilityMode(t *testing.T) {
	pool := &stubPool{}
	_, err := gorm.Open(New(Config{Conn: pool, CompatibilityMode: "oracle"}), &gorm.Config{Logger: logger.Discard})
	if err == nil || !strings.Contains(err.Error(), "unsupported compatibility mode") {
		t.Fatalf("invalid configured mode error = %v, want unsupported compatibility mode", err)
	}
	if statements := pool.statements(); len(statements) != 0 {
		t.Fatalf("initialization issued SQL before rejecting the mode: %v", statements)
	}

	_, err = gorm.Open(Open(compatibilityTestDSN+" compatibilityMode=oracle"), &gorm.Config{Logger: logger.Discard})
	if err == nil || !strings.Contains(err.Error(), "compatibilityMode") {
		t.Fatalf("invalid DSN compatibilityMode error = %v", err)
	}
}

func TestInitializeAutoDetectsCompatibilityMode(t *testing.T) {
	sqlDB, target := openScriptedDB(t, compatAnswer("B"))
	dialector := New(Config{
		Conn:              sqlDB,
		ServerVersion:     "7.0.0",
		CompatibilityMode: "auto",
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
	statements := target.statements()
	if len(statements) != 1 || !strings.Contains(statements[0], "datcompatibility") {
		t.Fatalf("statements = %v, want one compatibility-mode query", statements)
	}
}

func TestInitializeRejectsUnsupportedReportedCompatibilityMode(t *testing.T) {
	sqlDB, _ := openScriptedDB(t, compatAnswer("oracle"))
	_, err := gorm.Open(New(Config{Conn: sqlDB, ServerVersion: "7.0.0"}), &gorm.Config{
		Logger:               logger.Discard,
		DisableAutomaticPing: true,
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported compatibility mode") {
		t.Fatalf("error = %v, want unsupported compatibility mode", err)
	}
	if pingErr := sqlDB.PingContext(context.Background()); pingErr != nil {
		t.Fatalf("caller's pool was closed after failed initialization: %v", pingErr)
	}
}
