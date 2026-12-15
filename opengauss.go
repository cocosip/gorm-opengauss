package opengauss

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	obdriver "github.com/cocosip/go-opengauss"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/schema"
)

// DriverName is the name this dialector reports to GORM.
const DriverName = "opengauss"

// defaultIdentifierLength is the openGauss identifier limit: NAMEDATALEN-1
// bytes, as in PostgreSQL. Truncating in Go keeps names stable and
// collision-free instead of letting the server cut them silently.
const defaultIdentifierLength = 63

// Compatibility modes reported by openGauss. Only modeMySQL changes generated
// SQL; every other mode accepts the PostgreSQL dialect this package emits.
const (
	compatMySQL = "B"
	compatC     = "C"
	compatD     = "D"
)

// Config configures the dialector. Exactly one of DSN and Conn must be set.
type Config struct {
	// DSN is the driver's own connection string: libpq keyword/value or a URL.
	// Unknown parameters are rejected by the driver, not by this package.
	DSN string
	// Conn is an existing pool. It is never closed or modified by this
	// dialector, and it is never probed unless it is an *sql.DB.
	Conn gorm.ConnPool

	// CompatibilityMode is the database compatibility mode: A, B, C, PG or D.
	// Empty means "detect" for an internal or *sql.DB pool, and "unknown" for
	// any other pool, which falls back to the standard ON CONFLICT syntax.
	CompatibilityMode string

	// DefaultStringSize is the column length used for strings without a size
	// tag. Zero means text.
	DefaultStringSize uint
	// DefaultDatetimePrecision overrides the timestamp fractional precision
	// (default: microseconds, the largest openGauss keeps).
	DefaultDatetimePrecision *int
	// DisableDatetimePrecision emits timestamp types without a precision.
	DisableDatetimePrecision bool

	// SkipInitializeWithVersion skips the startup probe entirely, including
	// the compatibility-mode read. SQL generation then uses CompatibilityMode
	// as configured, or the standard ON CONFLICT form when it is empty.
	SkipInitializeWithVersion bool
	// ServerVersion supplies the release ("7.0.0" or a full banner) and skips
	// the version query. The compatibility mode is still read when possible.
	ServerVersion string

	// Fixed by Initialize.
	version    serverVersion
	compat     string
	nowFuncSet bool
}

// Dialector is the GORM dialector for openGauss.
type Dialector struct {
	Config *Config
}

// Open creates a dialector from a DSN. It performs no networking.
func Open(dsn string) gorm.Dialector {
	return &Dialector{Config: &Config{DSN: dsn}}
}

// New creates a dialector from a configuration. It performs no networking.
func New(config Config) gorm.Dialector {
	return &Dialector{Config: &config}
}

// Name implements gorm.Dialector.
func (d *Dialector) Name() string { return DriverName }

// Apply implements the optional gorm config hook. It runs before GORM installs
// its defaults, which is the only moment a caller-supplied value can be told
// apart from a default.
func (d *Dialector) Apply(config *gorm.Config) error {
	if d.Config == nil {
		d.Config = &Config{}
	}
	d.Config.nowFuncSet = config.NowFunc != nil

	switch strategy := config.NamingStrategy.(type) {
	case nil:
		config.NamingStrategy = schema.NamingStrategy{IdentifierMaxLength: defaultIdentifierLength}
	case *schema.NamingStrategy:
		if strategy.IdentifierMaxLength <= 0 {
			strategy.IdentifierMaxLength = defaultIdentifierLength
		}
	case schema.NamingStrategy:
		if strategy.IdentifierMaxLength <= 0 {
			strategy.IdentifierMaxLength = defaultIdentifierLength
			config.NamingStrategy = strategy
		}
	}
	return nil
}

// Initialize implements gorm.Dialector.
func (d *Dialector) Initialize(db *gorm.DB) error {
	if err := d.Config.validate(); err != nil {
		return err
	}

	pool := d.Config.Conn
	var owned *sql.DB
	if pool == nil {
		connector, err := obdriver.NewConnector(d.Config.DSN)
		if err != nil {
			return fmt.Errorf("opengauss: %w", err)
		}
		owned = sql.OpenDB(connector)
		pool = owned
	}

	info, err := d.readServerInfo(pool)
	if err != nil {
		if owned != nil {
			_ = owned.Close()
		}
		return err
	}
	d.Config.version = info.version
	d.Config.compat = info.compat

	if !d.Config.nowFuncSet {
		// Microseconds are the largest fractional precision openGauss keeps.
		db.NowFunc = func() time.Time { return time.Now().Local().Truncate(time.Microsecond) }
	}

	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
		CreateClauses: []string{"INSERT", "VALUES", "ON CONFLICT", "RETURNING"},
		UpdateClauses: []string{"UPDATE", "SET", "FROM", "WHERE"},
		DeleteClauses: []string{"DELETE", "FROM", "WHERE"},
	})

	// A builder supplied by the caller wins, as in GORM's own drivers.
	if _, ok := db.ClauseBuilders["ON CONFLICT"]; !ok {
		switch d.Config.compat {
		case compatMySQL:
			// B rejects INSERT ... ON CONFLICT and also rejects RETURNING on the
			// MySQL upsert form (upsert.go).
			db.ClauseBuilders["ON CONFLICT"] = buildOnConflictMySQL
		case compatC, compatD:
			// C and D reject INSERT ... ON CONFLICT too, but accept RETURNING on
			// ON DUPLICATE KEY UPDATE, so keep the RETURNING clause there.
			db.ClauseBuilders["ON CONFLICT"] = buildOnConflictMySQLKeepReturning
		}
	}

	// Attached last: on failure above, db.ConnPool stays nil, so gorm.Open
	// cannot close a pool this dialector does not own.
	db.ConnPool = pool
	return nil
}

// CompatibilityMode returns the effective database compatibility mode, or an
// empty string when it is unknown. It is meaningful after a successful
// gorm.Open.
func (d *Dialector) CompatibilityMode() string { return d.Config.compat }

// ServerVersion returns the recorded product release, for example "7.0.0", or
// an empty string when it was not read.
func (d *Dialector) ServerVersion() string { return d.Config.version.String() }

func (c *Config) validate() error {
	switch {
	case c == nil:
		return errors.New("opengauss: Config is nil")
	case c.DSN != "" && c.Conn != nil:
		return errors.New("opengauss: DSN and Conn are mutually exclusive")
	case c.DSN == "" && c.Conn == nil:
		return errors.New("opengauss: one of DSN or Conn is required")
	}
	c.CompatibilityMode = normalizeCompat(c.CompatibilityMode)
	return nil
}

// normalizeCompat upper-cases a configured compatibility mode and leaves an
// empty or unrecognized value empty, which means "unknown".
func normalizeCompat(mode string) string {
	switch mode = strings.ToUpper(strings.TrimSpace(mode)); mode {
	case "A", "B", "C", "PG", "D":
		return mode
	default:
		return ""
	}
}

// serverInfo is what initialization learns about the server before any GORM
// statement runs.
type serverInfo struct {
	compat  string
	version serverVersion
}

// readServerInfo reads the product version and the database compatibility mode
// from one borrowed connection. An internal pool or an external *sql.DB can be
// asked; any other gorm.ConnPool cannot, and then only the configured values
// are recorded.
func (d *Dialector) readServerInfo(pool gorm.ConnPool) (serverInfo, error) {
	info := serverInfo{compat: d.Config.CompatibilityMode}

	if d.Config.ServerVersion != "" {
		info.version = parseServerVersion(d.Config.ServerVersion)
	}

	if d.Config.SkipInitializeWithVersion {
		return info, nil
	}
	if info.version.raw != "" && info.compat != "" {
		// Both diagnostics were supplied, so there is nothing to ask the
		// server and no reason to borrow a connection.
		return info, nil
	}

	sqlDB, ok := pool.(*sql.DB)
	if !ok {
		return info, nil
	}

	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return serverInfo{}, fmt.Errorf("opengauss: open a connection for initialization: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if info.version.raw == "" {
		detected, err := obdriver.DetectServerVersion(ctx, conn)
		if err != nil {
			return serverInfo{}, fmt.Errorf("opengauss: read server version: %w", err)
		}
		info.version = serverVersion{
			product: detected.Product,
			major:   detected.Major,
			minor:   detected.Minor,
			patch:   detected.Patch,
			raw:     detected.Raw,
			known:   detected.Major > 0 || detected.Minor > 0 || detected.Patch > 0,
		}
	}

	if info.compat == "" {
		if info.compat, err = readCompatibilityMode(ctx, conn); err != nil {
			return serverInfo{}, err
		}
	}

	return info, nil
}

// readCompatibilityMode reads datcompatibility for the current database. The
// value decides whether MySQL-compatible upsert syntax is required.
func readCompatibilityMode(ctx context.Context, conn *sql.Conn) (string, error) {
	const query = "SELECT datcompatibility FROM pg_database WHERE datname = current_database()"
	var mode string
	if err := conn.QueryRowContext(ctx, query).Scan(&mode); err != nil {
		return "", fmt.Errorf("opengauss: read database compatibility mode: %w", err)
	}
	return normalizeCompat(mode), nil
}

// Migrator implements gorm.Dialector.
func (d *Dialector) Migrator(db *gorm.DB) gorm.Migrator {
	return Migrator{
		Migrator:  migratorBase(db, d),
		dialector: d,
	}
}

// Compile-time contract checks: a signature change in GORM fails the build here
// instead of at a caller.
var (
	_ gorm.Dialector                     = (*Dialector)(nil)
	_ gorm.ErrorTranslator               = (*Dialector)(nil)
	_ gorm.SavePointerDialectorInterface = (*Dialector)(nil)
	_ gorm.Migrator                      = Migrator{}
)
