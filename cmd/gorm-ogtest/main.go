// Command gorm-ogtest runs a shared acceptance case list against one or more
// openGauss DSNs and writes a JSON report with pass/fail/skip/not-applicable
// counts. It is the M3 acceptance runner described in docs/development.md.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"time"

	obdriver "github.com/cocosip/go-opengauss"
	"github.com/cocosip/go-opengauss/hstore"
	"github.com/cocosip/gorm-opengauss"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

var (
	errNotApplicable = errors.New("not applicable")
	errSkip          = errors.New("skip")
)

const (
	statusPass          = "pass"
	statusFail          = "fail"
	statusSkip          = "skip"
	statusNotApplicable = "not_applicable"
)

type target struct {
	name string
	dsn  string
}

type targetList []target

func (t *targetList) String() string {
	parts := make([]string, 0, len(*t))
	for _, target := range *t {
		parts = append(parts, target.name)
	}
	return strings.Join(parts, ",")
}

func (t *targetList) Set(value string) error {
	name, dsn, ok := strings.Cut(value, "=")
	if !ok || name == "" || dsn == "" {
		return fmt.Errorf("target must be name=dsn, got %q", value)
	}
	*t = append(*t, target{name: name, dsn: dsn})
	return nil
}

type counts struct {
	Pass          int `json:"pass"`
	Fail          int `json:"fail"`
	Skip          int `json:"skip"`
	NotApplicable int `json:"not_applicable"`
}

type caseReport struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type targetReport struct {
	Name              string       `json:"name"`
	ServerVersion     string       `json:"server_version,omitempty"`
	CompatibilityMode string       `json:"compatibility_mode,omitempty"`
	Counts            counts       `json:"counts"`
	Cases             []caseReport `json:"cases"`
}

type report struct {
	GeneratedAt time.Time      `json:"generated_at"`
	Targets     []targetReport `json:"targets"`
	Totals      counts         `json:"totals"`
}

type captureLogger struct {
	logger.Interface
	statements []string
}

func (l *captureLogger) LogMode(logger.LogLevel) logger.Interface { return l }

func (l *captureLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	statement, _ := fc()
	l.statements = append(l.statements, statement)
}

func (l *captureLogger) reset() { l.statements = nil }

type runnerItem struct {
	ID      uint64 `gorm:"primaryKey"`
	Name    string `gorm:"size:40;uniqueIndex"`
	Balance int64  `gorm:"not null;default:0"`
}

func (runnerItem) TableName() string { return "og_runner_items" }

type runnerQuoted struct {
	ID         uint64 `gorm:"primaryKey"`
	Select     string `gorm:"column:select;size:20"`
	MixedLabel string `gorm:"column:MixedLabel;size:20"`
}

func (runnerQuoted) TableName() string { return "og_runner_Quoted" }

type runnerTypes struct {
	ID    uint64               `gorm:"primaryKey"`
	Value uint64               `gorm:"not null"`
	Data  []byte               `gorm:"type:bytea"`
	Names obdriver.StringArray `gorm:"type:text[]"`
}

func (runnerTypes) TableName() string { return "og_runner_types" }

type runnerHstore struct {
	ID    uint64        `gorm:"primaryKey"`
	Attrs hstore.Hstore `gorm:"type:hstore"`
}

func (runnerHstore) TableName() string { return "og_runner_hstore" }

type caseDef struct {
	name string
	run  func(context.Context, *gorm.DB, *captureLogger, string) error
}

var cases = []caseDef{
	{name: "identity", run: caseIdentity},
	{name: "crud", run: caseCRUD},
	{name: "automigrate_idempotent", run: caseAutoMigrateIdempotent},
	{name: "upsert", run: caseUpsert},
	{name: "quoted_identifiers", run: caseQuotedIdentifiers},
	{name: "type_round_trip", run: caseTypeRoundTrip},
	{name: "hstore_round_trip", run: caseHstoreRoundTrip},
	{name: "error_translation", run: caseErrorTranslation},
	{name: "b_upsert_returning_boundary", run: caseBUpsertReturningBoundary},
}

func caseIdentity(ctx context.Context, db *gorm.DB, _ *captureLogger, _ string) error {
	dialector, ok := db.Dialector.(*opengauss.Dialector)
	if !ok {
		return fmt.Errorf("dialector is %T, want *opengauss.Dialector", db.Dialector)
	}
	if dialector.ServerVersion() == "" {
		return errors.New("no server version recorded")
	}
	if dialector.CompatibilityMode() == "" {
		return errors.New("no compatibility mode recorded")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(ctx)
}

func caseCRUD(ctx context.Context, db *gorm.DB, _ *captureLogger, _ string) error {
	db = db.WithContext(ctx)
	if err := db.Migrator().DropTable(&runnerItem{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&runnerItem{}); err != nil {
		return err
	}
	created := runnerItem{Name: "crud", Balance: 1}
	if err := db.Create(&created).Error; err != nil {
		return err
	}
	if created.ID == 0 {
		return errors.New("create did not populate the generated key")
	}
	var loaded runnerItem
	if err := db.First(&loaded, created.ID).Error; err != nil {
		return err
	}
	if loaded.Name != created.Name || loaded.Balance != created.Balance {
		return fmt.Errorf("read back %+v, want %+v", loaded, created)
	}
	if err := db.Model(&loaded).Update("balance", 7).Error; err != nil {
		return err
	}
	if err := db.Delete(&runnerItem{}, created.ID).Error; err != nil {
		return err
	}
	var count int64
	if err := db.Model(&runnerItem{}).Where("id = ?", created.ID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return errors.New("delete left a row behind")
	}
	return nil
}

func caseAutoMigrateIdempotent(ctx context.Context, db *gorm.DB, caps *captureLogger, _ string) error {
	db = db.WithContext(ctx)
	if err := db.Migrator().DropTable(&runnerItem{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&runnerItem{}); err != nil {
		return err
	}
	caps.reset()
	if err := db.AutoMigrate(&runnerItem{}); err != nil {
		return err
	}
	for _, statement := range caps.statements {
		trimmed := strings.ToUpper(strings.TrimSpace(statement))
		if strings.HasPrefix(trimmed, "ALTER TABLE") || strings.HasPrefix(trimmed, "COMMENT ON") {
			return fmt.Errorf("a repeated AutoMigrate emitted %q", statement)
		}
	}
	return nil
}

func caseUpsert(ctx context.Context, db *gorm.DB, _ *captureLogger, _ string) error {
	db = db.WithContext(ctx)
	if err := db.Migrator().DropTable(&runnerItem{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&runnerItem{}); err != nil {
		return err
	}
	original := runnerItem{Name: "upsert", Balance: 1}
	if err := db.Create(&original).Error; err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{UpdateAll: true}).
		Create(&runnerItem{ID: original.ID, Name: original.Name, Balance: 9}).Error; err != nil {
		return err
	}
	var loaded runnerItem
	if err := db.First(&loaded, original.ID).Error; err != nil {
		return err
	}
	if loaded.Balance != 9 {
		return fmt.Errorf("upsert did not update balance: %+v", loaded)
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&runnerItem{ID: original.ID, Name: original.Name, Balance: 5}).Error; err != nil {
		return err
	}
	if err := db.First(&loaded, original.ID).Error; err != nil {
		return err
	}
	if loaded.Balance != 9 {
		return fmt.Errorf("do-nothing overwrote balance: %+v", loaded)
	}
	return nil
}

func caseQuotedIdentifiers(ctx context.Context, db *gorm.DB, _ *captureLogger, _ string) error {
	db = db.WithContext(ctx)
	if err := db.Migrator().DropTable(&runnerQuoted{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&runnerQuoted{}); err != nil {
		return err
	}
	created := runnerQuoted{Select: "reserved", MixedLabel: "mixed"}
	if err := db.Create(&created).Error; err != nil {
		return err
	}
	var loaded runnerQuoted
	if err := db.First(&loaded, created.ID).Error; err != nil {
		return err
	}
	if loaded.Select != created.Select || loaded.MixedLabel != created.MixedLabel {
		return fmt.Errorf("quoted round trip = %+v, want %+v", loaded, created)
	}
	return nil
}

func caseTypeRoundTrip(ctx context.Context, db *gorm.DB, _ *captureLogger, _ string) error {
	db = db.WithContext(ctx)
	if err := db.Migrator().DropTable(&runnerTypes{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&runnerTypes{}); err != nil {
		return err
	}
	created := runnerTypes{
		Value: math.MaxUint64,
		Data:  []byte{0x00, 0xff, 0x41},
		Names: obdriver.StringArray{"a", "b c"},
	}
	if err := db.Create(&created).Error; err != nil {
		return err
	}
	var loaded runnerTypes
	if err := db.First(&loaded, created.ID).Error; err != nil {
		return err
	}
	if loaded.Value != created.Value || !reflect.DeepEqual(loaded.Data, created.Data) ||
		!reflect.DeepEqual(loaded.Names, created.Names) {
		return fmt.Errorf("type round trip = %+v, want %+v", loaded, created)
	}
	return nil
}

func caseHstoreRoundTrip(ctx context.Context, db *gorm.DB, _ *captureLogger, _ string) error {
	db = db.WithContext(ctx)
	var probe string
	if err := db.Raw(`SELECT 'a=>1'::hstore`).Scan(&probe).Error; err != nil {
		return fmt.Errorf("%w: hstore is unavailable: %v", errSkip, err)
	}
	if err := db.Migrator().DropTable(&runnerHstore{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&runnerHstore{}); err != nil {
		return err
	}
	want := hstore.Hstore{Map: map[string]sql.NullString{
		"a": {String: "1", Valid: true},
		"b": {},
	}}
	created := runnerHstore{Attrs: want}
	if err := db.Create(&created).Error; err != nil {
		return err
	}
	var loaded runnerHstore
	if err := db.First(&loaded, created.ID).Error; err != nil {
		return err
	}
	if !reflect.DeepEqual(loaded.Attrs.Map, want.Map) {
		return fmt.Errorf("hstore round trip = %#v, want %#v", loaded.Attrs.Map, want.Map)
	}
	return nil
}

func caseErrorTranslation(ctx context.Context, db *gorm.DB, _ *captureLogger, _ string) error {
	db = db.WithContext(ctx)
	if err := db.Migrator().DropTable(&runnerItem{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&runnerItem{}); err != nil {
		return err
	}
	if err := db.Create(&runnerItem{Name: "duplicate"}).Error; err != nil {
		return err
	}
	err := db.Create(&runnerItem{Name: "duplicate"}).Error
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		return fmt.Errorf("duplicate error = %v, want gorm.ErrDuplicatedKey", err)
	}
	return nil
}

func caseBUpsertReturningBoundary(ctx context.Context, db *gorm.DB, _ *captureLogger, mode string) error {
	if mode != "B" {
		return errNotApplicable
	}
	db = db.WithContext(ctx)
	if err := db.Migrator().DropTable(&runnerItem{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&runnerItem{}); err != nil {
		return err
	}
	err := db.Exec(`INSERT INTO og_runner_items (name) VALUES ('probe')
		ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name RETURNING id`).Error
	if err == nil {
		return errors.New("the server accepted ON CONFLICT ... RETURNING")
	}
	if !strings.Contains(err.Error(), "0A000") {
		return fmt.Errorf("error = %v, want SQLSTATE 0A000", err)
	}
	return nil
}

func runTarget(ctx context.Context, t target) (rep targetReport) {
	rep = targetReport{Name: t.name}
	caps := &captureLogger{Interface: logger.Discard}
	db, err := gorm.Open(opengauss.Open(t.dsn), &gorm.Config{
		Logger:         caps,
		TranslateError: true,
	})
	if err != nil {
		rep.Cases = []caseReport{{Name: "open", Status: statusFail, Error: err.Error()}}
		rep.Counts.Fail = 1
		return rep
	}
	if dialector, ok := db.Dialector.(*opengauss.Dialector); ok {
		rep.ServerVersion = dialector.ServerVersion()
		rep.CompatibilityMode = dialector.CompatibilityMode()
	}
	defer func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}()
	if err := db.Migrator().DropTable(&runnerItem{}, &runnerQuoted{}, &runnerTypes{}, &runnerHstore{}); err != nil {
		rep.Cases = []caseReport{{Name: "setup", Status: statusFail, Error: err.Error()}}
		rep.Counts.Fail = 1
		return rep
	}
	defer func() {
		if err := db.Migrator().DropTable(&runnerItem{}, &runnerQuoted{}, &runnerTypes{}, &runnerHstore{}); err != nil {
			rep.Cases = append(rep.Cases, caseReport{Name: "cleanup", Status: statusFail, Error: err.Error()})
			rep.Counts.Fail++
		}
	}()
	db = db.WithContext(ctx)
	for _, c := range cases {
		result := caseReport{Name: c.name}
		err := c.run(ctx, db, caps, rep.CompatibilityMode)
		switch {
		case err == nil:
			result.Status = statusPass
			rep.Counts.Pass++
		case errors.Is(err, errNotApplicable):
			result.Status = statusNotApplicable
			rep.Counts.NotApplicable++
		case errors.Is(err, errSkip):
			result.Status = statusSkip
			result.Error = err.Error()
			rep.Counts.Skip++
		default:
			result.Status = statusFail
			result.Error = err.Error()
			rep.Counts.Fail++
		}
		rep.Cases = append(rep.Cases, result)
	}
	return rep
}

func main() {
	var targets targetList
	flag.Var(&targets, "target", "name=dsn; repeatable. When omitted, OPENGAUSS_DSN, OPENGAUSS_LEGACY_DSN, OPENGAUSS_BCOMPAT_DSN, OPENGAUSS_CCOMPAT_DSN and OPENGAUSS_DCOMPAT_DSN are used")
	out := flag.String("out", "gorm-ogtest-report.json", "path of the JSON report")
	flag.Parse()

	if len(targets) == 0 {
		for _, env := range []struct {
			name string
			key  string
		}{
			{name: "default", key: "OPENGAUSS_DSN"},
			{name: "legacy", key: "OPENGAUSS_LEGACY_DSN"},
			{name: "bcompat", key: "OPENGAUSS_BCOMPAT_DSN"},
			{name: "ccompat", key: "OPENGAUSS_CCOMPAT_DSN"},
			{name: "dcompat", key: "OPENGAUSS_DCOMPAT_DSN"},
		} {
			if dsn := os.Getenv(env.key); dsn != "" {
				targets = append(targets, target{name: env.name, dsn: dsn})
			}
		}
	}
	if len(targets) == 0 {
		fmt.Fprintln(os.Stderr, "gorm-ogtest: no target DSN configured")
		os.Exit(2)
	}

	result := report{GeneratedAt: time.Now().UTC()}
	for _, t := range targets {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		targetResult := runTarget(ctx, t)
		cancel()
		result.Targets = append(result.Targets, targetResult)
		result.Totals.Pass += targetResult.Counts.Pass
		result.Totals.Fail += targetResult.Counts.Fail
		result.Totals.Skip += targetResult.Counts.Skip
		result.Totals.NotApplicable += targetResult.Counts.NotApplicable
		fmt.Printf("%s (mode %s, version %s): pass=%d fail=%d skip=%d not_applicable=%d\n",
			targetResult.Name, targetResult.CompatibilityMode, targetResult.ServerVersion,
			targetResult.Counts.Pass, targetResult.Counts.Fail, targetResult.Counts.Skip,
			targetResult.Counts.NotApplicable)
	}

	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gorm-ogtest: encode report:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "gorm-ogtest: write report:", err)
		os.Exit(1)
	}
	fmt.Printf("report: %s (pass=%d fail=%d skip=%d not_applicable=%d)\n",
		*out, result.Totals.Pass, result.Totals.Fail, result.Totals.Skip, result.Totals.NotApplicable)
	if result.Totals.Fail > 0 {
		os.Exit(1)
	}
}
