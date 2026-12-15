package opengauss

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"

	obdriver "github.com/cocosip/go-opengauss"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
)

// Migrator implements gorm.Migrator for openGauss. The generic migrator is
// reused where it is already PostgreSQL-shaped: column DDL, constraints, index
// creation and the AutoMigrate diff. The overrides below replace the helpers
// that the generic implementation spells for MySQL, and the catalog queries that
// must read openGauss' own system views.
type Migrator struct {
	migrator.Migrator
	dialector *Dialector
}

func migratorBase(db *gorm.DB, dialector *Dialector) migrator.Migrator {
	return migrator.Migrator{Config: migrator.Config{
		DB:                          db,
		Dialector:                   dialector,
		CreateIndexAfterCreateTable: true,
	}}
}

// queryRaw runs a catalog read even when the session is DryRun, so a dry-run
// AutoMigrate can still introspect and log the DDL it would run.
func (m Migrator) queryRaw(sql string, values ...interface{}) *gorm.DB {
	db := m.DB
	if db.DryRun {
		db = db.Session(&gorm.Session{})
		db.DryRun = false
	}
	return db.Raw(sql, values...)
}

// CurrentDatabase returns the current schema. The generic implementation runs
// MySQL's SELECT DATABASE(), which openGauss does not have.
func (m Migrator) CurrentDatabase() (name string) {
	m.queryRaw("SELECT current_schema()").Scan(&name)
	return
}

// HasTable implements gorm.Migrator.
func (m Migrator) HasTable(value interface{}) bool {
	var count int64
	_ = m.RunWithValue(value, func(stmt *gorm.Statement) error {
		schemaName, tableName := schemaAndTable(stmt, stmt.Table)
		predicate, args := schemaPredicate("table_schema", schemaName)
		args = append(args, tableName)
		return m.queryRaw(`
SELECT count(*) FROM information_schema.tables
WHERE `+predicate+` AND table_name = ? AND table_type = 'BASE TABLE'`,
			args...).Scan(&count).Error
	})
	return count > 0
}

// GetTables implements gorm.Migrator.
func (m Migrator) GetTables() (tables []string, err error) {
	err = m.queryRaw(`
SELECT table_name FROM information_schema.tables
WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'
ORDER BY table_name`).Scan(&tables).Error
	return
}

// HasColumn implements gorm.Migrator.
func (m Migrator) HasColumn(value interface{}, name string) bool {
	var count int64
	_ = m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if field := stmt.Schema.LookUpField(name); field != nil {
				name = field.DBName
			}
		}
		schemaName, tableName := schemaAndTable(stmt, stmt.Table)
		predicate, args := schemaPredicate("table_schema", schemaName)
		args = append(args, tableName, name)
		return m.queryRaw(`
SELECT count(*) FROM information_schema.columns
WHERE `+predicate+` AND table_name = ? AND column_name = ?`,
			args...).Scan(&count).Error
	})
	return count > 0
}

// HasConstraint implements gorm.Migrator.
func (m Migrator) HasConstraint(value interface{}, name string) bool {
	var count int64
	_ = m.RunWithValue(value, func(stmt *gorm.Statement) error {
		schemaName, tableName := schemaAndTable(stmt, stmt.Table)
		predicate, args := schemaPredicate("table_schema", schemaName)
		args = append(args, tableName, name)
		return m.queryRaw(`
SELECT count(*) FROM information_schema.table_constraints
WHERE `+predicate+` AND table_name = ? AND constraint_name = ?`,
			args...).Scan(&count).Error
	})
	return count > 0
}

// HasIndex implements gorm.Migrator. information_schema.statistics does not
// exist on a PostgreSQL-wire catalog, so the check reads pg_indexes.
func (m Migrator) HasIndex(value interface{}, name string) bool {
	var count int64
	_ = m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(name); idx != nil {
				name = idx.Name
			}
		}
		schemaName, tableName := schemaAndTable(stmt, stmt.Table)
		predicate, args := schemaPredicate("schemaname", schemaName)
		args = append(args, tableName, name)
		return m.queryRaw(`
SELECT count(*) FROM pg_catalog.pg_indexes
WHERE `+predicate+` AND tablename = ? AND indexname = ?`,
			args...).Scan(&count).Error
	})
	return count > 0
}

// DropIndex implements gorm.Migrator. The generic form is MySQL's
// DROP INDEX name ON table.
func (m Migrator) DropIndex(value interface{}, name string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(name); idx != nil {
				name = idx.Name
			}
		}
		schemaName, _ := schemaAndTable(stmt, stmt.Table)
		if schemaName != "" {
			return m.DB.Exec("DROP INDEX IF EXISTS ?.?",
				clause.Column{Name: schemaName}, clause.Column{Name: name}).Error
		}
		return m.DB.Exec("DROP INDEX IF EXISTS ?", clause.Column{Name: name}).Error
	})
}

// RenameIndex implements gorm.Migrator.
func (m Migrator) RenameIndex(value interface{}, oldName, newName string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema != nil {
			if idx := stmt.Schema.LookIndex(oldName); idx != nil {
				oldName = idx.Name
			}
			if idx := stmt.Schema.LookIndex(newName); idx != nil {
				newName = idx.Name
			}
		}
		schemaName, _ := schemaAndTable(stmt, stmt.Table)
		if schemaName != "" {
			return m.DB.Exec("ALTER INDEX ?.? RENAME TO ?",
				clause.Column{Name: schemaName}, clause.Column{Name: oldName},
				clause.Column{Name: newName}).Error
		}
		return m.DB.Exec("ALTER INDEX ? RENAME TO ?",
			clause.Column{Name: oldName}, clause.Column{Name: newName}).Error
	})
}

// TableType implements gorm.Migrator. The generic implementation reports
// "not supported".
func (m Migrator) TableType(value interface{}) (gorm.TableType, error) {
	var tableType migrator.TableType
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		schemaName, tableName := schemaAndTable(stmt, stmt.Table)
		predicate, args := schemaPredicate("table_schema", schemaName)
		args = append(args, tableName)
		return m.queryRaw(`
SELECT table_schema, table_name, table_type FROM information_schema.tables
WHERE `+predicate+` AND table_name = ?`,
			args...).Row().Scan(&tableType.SchemaValue, &tableType.NameValue, &tableType.TypeValue)
	})
	return tableType, err
}

// columnTypesQuery reads one row per column with everything AutoMigrate
// compares: the full SQL type from format_type (so length and precision are
// part of the name, as in gorm.io/driver/postgres), nullability (the driver
// reports it as unknown), the default, and the comment.
const columnTypesQuery = `
SELECT
    c.column_name,
    (c.is_nullable = 'YES') AS nullable,
    COALESCE(format_type(a.atttypid, a.atttypmod), c.udt_name) AS data_type,
    c.character_maximum_length,
    c.numeric_precision,
    c.numeric_scale,
    c.datetime_precision,
    COALESCE(c.column_default, '') AS column_default,
    COALESCE(d.description, '') AS column_comment,
    COALESCE(c.is_identity, 'NO') AS is_identity
FROM information_schema.columns AS c
JOIN pg_catalog.pg_class AS cl
    ON cl.relname = c.table_name
   AND cl.relnamespace = (SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = c.table_schema)
JOIN pg_catalog.pg_attribute AS a
    ON a.attrelid = cl.oid
   AND a.attname = c.column_name
   AND a.attnum > 0
   AND NOT a.attisdropped
LEFT JOIN pg_catalog.pg_description AS d
    ON d.objoid = cl.oid
   AND d.objsubid = a.attnum
WHERE %s
  AND c.table_name = ?
ORDER BY c.ordinal_position`

// constraintsQuery reports the primary-key and unique constraints, which decide
// the PrimaryKey and Unique flags the generic diff relies on.
const constraintsQuery = `
SELECT tc.constraint_type, kcu.column_name, tc.constraint_name
FROM information_schema.table_constraints AS tc
JOIN information_schema.key_column_usage AS kcu
    ON kcu.constraint_name = tc.constraint_name
   AND kcu.constraint_schema = tc.constraint_schema
   AND kcu.table_name = tc.table_name
WHERE %s
  AND tc.table_name = ?
  AND tc.constraint_type IN ('PRIMARY KEY', 'UNIQUE')
ORDER BY tc.constraint_name, kcu.ordinal_position`

// indexesQuery lists user indexes with their columns in key order. Indexes that
// back a constraint are excluded: they are created implicitly and the generic
// migrator must not try to manage them.
const indexesQuery = `
SELECT i.relname AS index_name, ix.indisunique AS is_unique, a.attname AS column_name
FROM pg_catalog.pg_index AS ix
JOIN pg_catalog.pg_class AS i ON i.oid = ix.indexrelid
JOIN pg_catalog.pg_class AS t ON t.oid = ix.indrelid
JOIN pg_catalog.pg_namespace AS n ON n.oid = t.relnamespace
JOIN LATERAL unnest(ix.indkey::int2[]) WITH ORDINALITY AS k(attnum, ord) ON true
JOIN pg_catalog.pg_attribute AS a ON a.attrelid = t.oid AND a.attnum = k.attnum
WHERE %s
  AND t.relname = ?
  AND ix.indisprimary = false
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint AS con WHERE con.conindid = ix.indexrelid)
ORDER BY i.relname, k.ord`

// ColumnTypes implements gorm.Migrator.
func (m Migrator) ColumnTypes(value interface{}) ([]gorm.ColumnType, error) {
	columns := make([]gorm.ColumnType, 0)
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		schemaName, tableName := schemaAndTable(stmt, stmt.Table)
		primaryKeys, uniques, err := m.constraintColumns(schemaName, tableName)
		if err != nil {
			return err
		}

		predicate, args := schemaPredicate("c.table_schema", schemaName)
		args = append(args, tableName)
		rows, err := m.queryRaw(fmt.Sprintf(columnTypesQuery, predicate), args...).Rows()
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()

		columns, err = mapColumnTypes(rows, primaryKeys, uniques)
		return err
	})
	return columns, err
}

// rowsSource is the part of *sql.Rows the catalog mapping reads. Taking the
// interface lets a test drive the mapping with scripted rows instead of a
// server.
type rowsSource interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

// mapColumnTypes turns catalog rows into the column metadata the generic
// migrator compares.
func mapColumnTypes(rows rowsSource, primaryKeys, uniques []string) ([]gorm.ColumnType, error) {
	columns := make([]gorm.ColumnType, 0)
	for rows.Next() {
		var (
			name       string
			nullable   bool
			dataType   string
			length     sql.NullInt64
			precision  sql.NullInt64
			scale      sql.NullInt64
			datetime   sql.NullInt64
			defaultVal sql.NullString
			comment    sql.NullString
			identity   string
		)
		if err := rows.Scan(&name, &nullable, &dataType, &length, &precision, &scale,
			&datetime, &defaultVal, &comment, &identity); err != nil {
			return nil, err
		}

		// DatabaseTypeName is the base type without length/precision, matching
		// the database/sql contract; ColumnType keeps the full format_type
		// spelling the migrator compares for length and precision changes.
		baseType := stripTypeModifiers(normalizeTypeName(dataType))
		column := migrator.ColumnType{
			NameValue:         sql.NullString{String: name, Valid: true},
			DataTypeValue:     sql.NullString{String: baseType, Valid: true},
			ColumnTypeValue:   sql.NullString{String: dataType, Valid: true},
			NullableValue:     sql.NullBool{Bool: nullable, Valid: true},
			PrimaryKeyValue:   sql.NullBool{Bool: contains(primaryKeys, name), Valid: true},
			UniqueValue:       sql.NullBool{Bool: contains(uniques, name), Valid: true},
			LengthValue:       length,
			DefaultValueValue: sql.NullString{String: defaultVal.String, Valid: defaultVal.String != ""},
			CommentValue:      sql.NullString{String: comment.String, Valid: comment.String != ""},
		}
		// A serial default is a sequence reference, not a column default:
		// keeping it would make every AutoMigrate diff see a missing default.
		if strings.HasPrefix(strings.ToLower(defaultVal.String), "nextval(") {
			column.AutoIncrementValue = sql.NullBool{Bool: true, Valid: true}
			column.DefaultValueValue = sql.NullString{}
		}
		if identity != "" && !strings.EqualFold(identity, "NO") {
			column.AutoIncrementValue = sql.NullBool{Bool: true, Valid: true}
		}
		// DecimalSize is the only slot the generic diff reads for precision,
		// so it carries the numeric precision or the fractional time
		// precision. Every other type reports it as unknown.
		switch {
		case isNumericTypeName(dataType):
			column.DecimalSizeValue = precision
			column.ScaleValue = scale
		case isTimeTypeName(dataType):
			column.DecimalSizeValue = datetime
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return columns, nil
}

// constraintColumns returns the primary-key column names and the column names
// covered by a single-column unique constraint. A composite unique constraint
// is not reported per column, because the generic diff compares one column.
func (m Migrator) constraintColumns(schemaName, table string) (primaryKeys, uniques []string, err error) {
	predicate, args := schemaPredicate("tc.table_schema", schemaName)
	args = append(args, table)
	rows, err := m.queryRaw(fmt.Sprintf(constraintsQuery, predicate), args...).Rows()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	return parseConstraintColumns(rows)
}

// parseConstraintColumns groups the constraint rows into primary-key columns and
// single-column unique columns.
func parseConstraintColumns(rows rowsSource) (primaryKeys, uniques []string, err error) {
	type constraintState struct {
		kind    string
		columns []string
	}
	collected := make(map[string]*constraintState)
	order := make([]string, 0)

	for rows.Next() {
		var constraintType, column, constraintName string
		if err := rows.Scan(&constraintType, &column, &constraintName); err != nil {
			return nil, nil, err
		}
		state, ok := collected[constraintName]
		if !ok {
			state = &constraintState{kind: constraintType}
			collected[constraintName] = state
			order = append(order, constraintName)
		}
		state.columns = append(state.columns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	for _, name := range order {
		state := collected[name]
		switch state.kind {
		case "PRIMARY KEY":
			primaryKeys = append(primaryKeys, state.columns...)
		case "UNIQUE":
			if len(state.columns) == 1 {
				uniques = append(uniques, state.columns[0])
			}
		}
	}
	return primaryKeys, uniques, nil
}

// GetIndexes implements gorm.Migrator.
func (m Migrator) GetIndexes(value interface{}) ([]gorm.Index, error) {
	built := make([]migrator.Index, 0)
	err := m.RunWithValue(value, func(stmt *gorm.Statement) error {
		schemaName, tableName := schemaAndTable(stmt, stmt.Table)
		predicate, args := schemaPredicate("n.nspname", schemaName)
		args = append(args, tableName)
		rows, err := m.queryRaw(fmt.Sprintf(indexesQuery, predicate), args...).Rows()
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()

		var current *migrator.Index
		for rows.Next() {
			var indexName, columnName string
			var unique bool
			if err := rows.Scan(&indexName, &unique, &columnName); err != nil {
				return err
			}
			if current == nil || current.NameValue != indexName {
				built = append(built, migrator.Index{
					TableName:       stmt.Table,
					NameValue:       indexName,
					UniqueValue:     sql.NullBool{Bool: unique, Valid: true},
					PrimaryKeyValue: sql.NullBool{Valid: true},
				})
				current = &built[len(built)-1]
			}
			current.ColumnList = append(current.ColumnList, columnName)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}

	indexes := make([]gorm.Index, len(built))
	for i := range built {
		indexes[i] = built[i]
	}
	return indexes, nil
}

// CreateTable implements gorm.Migrator. Comments are a separate statement
// because openGauss has no inline column comment syntax.
func (m Migrator) CreateTable(values ...interface{}) error {
	if err := m.Migrator.CreateTable(values...); err != nil {
		return err
	}
	for _, value := range values {
		if err := m.commentColumns(value, ""); err != nil {
			return err
		}
	}
	return nil
}

// AddColumn implements gorm.Migrator, adding the comment of the new column.
func (m Migrator) AddColumn(value interface{}, field string) error {
	if err := m.Migrator.AddColumn(value, field); err != nil {
		return err
	}
	return m.commentColumns(value, field)
}

// commentColumns emits COMMENT ON COLUMN for every commented field, or only for
// the named field when one is given.
func (m Migrator) commentColumns(value interface{}, only string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema == nil {
			return nil
		}
		for _, name := range stmt.Schema.DBNames {
			field := stmt.Schema.LookUpField(name)
			if field == nil || field.IgnoreMigration || field.Comment == "" {
				continue
			}
			if only != "" && !strings.EqualFold(field.DBName, only) && !strings.EqualFold(field.Name, only) {
				continue
			}
			if err := m.DB.Exec("COMMENT ON COLUMN ?.? IS ?",
				m.CurrentTable(stmt), clause.Column{Name: field.DBName},
				clause.Expr{SQL: obdriver.QuoteLiteral(field.Comment)}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// MigrateColumn implements gorm.Migrator. Primary keys are skipped: a serial key
// is reported as its integer type and comparing it would emit a spurious ALTER
// on every run. Non-primary columns compare the declared type against the full
// live type first, so a changed length, precision, scale or alias is honoured;
// when the types are equivalent, GORM's generic diff handles the remaining
// attributes through a view that reports the declared spelling.
func (m Migrator) MigrateColumn(value interface{}, field *schema.Field, columnType gorm.ColumnType) error {
	if field.IgnoreMigration {
		return nil
	}
	if !field.PrimaryKey {
		declaredType := strings.ToLower(strings.TrimSpace(m.DataTypeOf(field)))
		if !typesEquivalent(declaredType, columnFullType(columnType)) {
			if err := m.AlterColumn(value, field.DBName); err != nil {
				return err
			}
			if err := m.MigrateColumnUnique(value, field, columnType); err != nil {
				return err
			}
		} else {
			name := declaredType
			if name == "" {
				name = stripTypeModifiers(normalizeTypeName(columnFullType(columnType)))
			}
			view := columnTypeView{
				base:              columnType,
				field:             field,
				name:              name,
				unreadableDefault: isBooleanLiteralDefault(columnType, field),
			}
			if err := m.Migrator.MigrateColumn(value, field, view); err != nil {
				return err
			}
		}
	}
	// A repeated AutoMigrate must not re-issue the same COMMENT statement.
	if needsCommentSync(columnType, field) {
		return m.commentColumns(value, field.DBName)
	}
	return nil
}

// needsCommentSync reports whether the live column comment differs from the
// model, so an unchanged comment is left alone.
func needsCommentSync(columnType gorm.ColumnType, field *schema.Field) bool {
	live, ok := columnType.Comment()
	return !ok || live != field.Comment
}

// columnTypeView narrows what the generic diff sees: the declared type spelling
// (whose equivalence with the live type was already checked), a precision that
// only matters when the model declares one, and a boolean default the server
// records faithfully. Every other method is forwarded, because embedding
// gorm.ColumnType directly would collide with its ColumnType() method.
type columnTypeView struct {
	base  gorm.ColumnType
	field *schema.Field
	name  string

	// unreadableDefault marks a boolean column whose literal default the server
	// records as the text "false" whatever the value is.
	unreadableDefault bool
}

func (v columnTypeView) Name() string                { return v.base.Name() }
func (v columnTypeView) DatabaseTypeName() string    { return v.name }
func (v columnTypeView) ColumnType() (string, bool)  { return v.base.ColumnType() }
func (v columnTypeView) PrimaryKey() (bool, bool)    { return v.base.PrimaryKey() }
func (v columnTypeView) AutoIncrement() (bool, bool) { return v.base.AutoIncrement() }
func (v columnTypeView) Length() (int64, bool)       { return v.base.Length() }
func (v columnTypeView) Nullable() (bool, bool)      { return v.base.Nullable() }
func (v columnTypeView) Unique() (bool, bool)        { return v.base.Unique() }
func (v columnTypeView) ScanType() reflect.Type      { return v.base.ScanType() }
func (v columnTypeView) Comment() (string, bool)     { return v.base.Comment() }

// DecimalSize reports a precision only when the model declares one. Without a
// declared precision the generic comparison would read the precision this
// dialect itself generated (numeric(20,0) for uint64, timestamptz(6) by default)
// as a difference and alter the column on every AutoMigrate run.
func (v columnTypeView) DecimalSize() (int64, int64, bool) {
	if v.field == nil || v.field.Precision == 0 {
		return 0, 0, false
	}
	return v.base.DecimalSize()
}

// DefaultValue reports the declared default for a column whose live default
// cannot be read back, so the diff neither churns nor silently drops a default.
func (v columnTypeView) DefaultValue() (string, bool) {
	if v.unreadableDefault && v.field != nil {
		return v.field.DefaultValue, v.field.HasDefaultValue
	}
	return v.base.DefaultValue()
}

// isBooleanLiteralDefault reports the openGauss catalog quirk behind
// unreadableDefault: every boolean literal default, true or false, is recorded
// as the text "false". Expression defaults such as (1 = 1) are recorded as
// written and stay comparable.
func isBooleanLiteralDefault(columnType gorm.ColumnType, field *schema.Field) bool {
	if field.GORMDataType != schema.Bool {
		return false
	}
	value, ok := columnType.DefaultValue()
	return ok && (value == "true" || value == "false")
}

// AlterColumn implements gorm.Migrator. The generic form emits ALTER COLUMN TYPE
// without a USING clause, which openGauss rejects for a change that needs an
// explicit cast, so the type change carries one.
func (m Migrator) AlterColumn(value interface{}, field string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		if stmt.Schema == nil {
			return fmt.Errorf("opengauss: AlterColumn needs a model, got %T", value)
		}
		fieldInfo := stmt.Schema.LookUpField(field)
		if fieldInfo == nil {
			return fmt.Errorf("opengauss: no field %q on table %q", field, stmt.Table)
		}

		current, err := m.columnType(value, fieldInfo.DBName)
		if err != nil {
			return err
		}
		if current == nil {
			return nil
		}

		table := m.CurrentTable(stmt)
		column := clause.Column{Name: fieldInfo.DBName}
		// FullDataTypeOf also renders NOT NULL and DEFAULT, which are not part
		// of an ALTER COLUMN TYPE clause, so the type comes from DataTypeOf.
		// A serial type is not an ALTER target, so its integer base is used.
		targetType := serialBaseType(m.DataTypeOf(fieldInfo))
		target := clause.Expr{SQL: targetType}

		if canonicalTypeName(targetType) != canonicalTypeName(columnFullType(current)) {
			if err := m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? TYPE ? USING ?::?",
				table, column, target, column, target).Error; err != nil {
				return err
			}
		}

		if fieldInfo.NotNull {
			if nullable, ok := current.Nullable(); ok && nullable {
				if err := m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? SET NOT NULL", table, column).Error; err != nil {
					return err
				}
			}
		} else if nullable, ok := current.Nullable(); ok && !nullable {
			if err := m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? DROP NOT NULL", table, column).Error; err != nil {
				return err
			}
		}

		if fieldInfo.AutoIncrement {
			// A serial column's default is a sequence reference owned by the
			// type; it is never rewritten here.
			return nil
		}

		currentDefault, hasDefault := current.DefaultValue()
		hasManagedDefault := fieldInfo.HasDefaultValue && fieldInfo.DefaultValue != "(-)" &&
			!strings.EqualFold(fieldInfo.DefaultValue, "NULL") &&
			(fieldInfo.DefaultValueInterface != nil || fieldInfo.DefaultValue != "")
		if !hasManagedDefault {
			if !hasDefault {
				return nil
			}
			return m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? DROP DEFAULT", table, column).Error
		}
		// A type or nullability change can call AlterColumn while the default is
		// already correct; rewriting the identical literal would be noise. More
		// complex server-normalized expressions are re-applied rather than
		// guessed at.
		if hasDefault {
			if expression, ok := m.defaultValueExpression(fieldInfo).(clause.Expr); ok &&
				strings.TrimSpace(expression.SQL) == strings.TrimSpace(currentDefault) {
				return nil
			}
		}
		return m.DB.Exec("ALTER TABLE ? ALTER COLUMN ? SET DEFAULT ?",
			table, column, m.defaultValueExpression(fieldInfo)).Error
	})
}

// defaultValueExpression renders a field default as an SQL literal or a raw
// expression, never as a bind parameter: a DDL statement cannot take one.
func (m Migrator) defaultValueExpression(field *schema.Field) clause.Expression {
	if field.DefaultValueInterface != nil {
		stmt := &gorm.Statement{Vars: []interface{}{field.DefaultValueInterface}}
		m.dialector.BindVarTo(stmt, stmt, field.DefaultValueInterface)
		return clause.Expr{SQL: m.dialector.Explain(stmt.SQL.String(), field.DefaultValueInterface)}
	}
	return clause.Expr{SQL: field.DefaultValue}
}

// columnType returns the live column with the given name, or nil.
func (m Migrator) columnType(value interface{}, column string) (gorm.ColumnType, error) {
	columns, err := m.ColumnTypes(value)
	if err != nil {
		return nil, err
	}
	for _, candidate := range columns {
		if strings.EqualFold(candidate.Name(), column) {
			return candidate, nil
		}
	}
	return nil, nil
}

// normalizeTypeName rewrites the names format_type returns into the spellings
// DataTypeOf generates, so the generic prefix comparison compares like with like.
func normalizeTypeName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.HasSuffix(name, " with time zone"):
		base := strings.TrimSuffix(name, " with time zone")
		switch {
		case strings.HasPrefix(base, "timestamp"):
			return "timestamptz" + strings.TrimPrefix(base, "timestamp")
		case strings.HasPrefix(base, "time"):
			return "timetz" + strings.TrimPrefix(base, "time")
		}
	case strings.HasSuffix(name, " without time zone"):
		base := strings.TrimSuffix(name, " without time zone")
		switch {
		case strings.HasPrefix(base, "timestamp"):
			return "timestamp" + strings.TrimPrefix(base, "timestamp")
		case strings.HasPrefix(base, "time"):
			return "time" + strings.TrimPrefix(base, "time")
		}
	case strings.HasPrefix(name, "character varying"):
		return "varchar" + strings.TrimPrefix(name, "character varying")
	case strings.HasPrefix(name, "character("):
		return "char" + strings.TrimPrefix(name, "character")
	}
	return name
}

// schemaAndTable resolves an explicitly qualified table name. A model whose
// TableName returns "schema.table" reaches the migrator as stmt.Table ==
// "table" with stmt.Schema.Table still carrying the schema, while a string
// table passed to Table("schema.table") keeps both parts in table.
func schemaAndTable(stmt *gorm.Statement, table string) (schemaName, tableName string) {
	if schemaName, tableName := splitQualifiedTable(table); schemaName != "" {
		return schemaName, tableName
	}
	if stmt != nil && stmt.Schema != nil {
		if schemaName, tableName := splitQualifiedTable(stmt.Schema.Table); schemaName != "" {
			return schemaName, tableName
		}
	}
	return "", table
}

func splitQualifiedTable(name string) (schemaName, tableName string) {
	if schemaName, tableName, ok := strings.Cut(name, "."); ok && schemaName != "" && tableName != "" {
		return schemaName, tableName
	}
	return "", name
}

// schemaPredicate renders a catalog filter. Unqualified tables keep using
// current_schema() so the generated SQL matches the search_path behavior; an
// explicit schema becomes a bind parameter immediately before the table name.
func schemaPredicate(column, schemaName string) (string, []interface{}) {
	if schemaName == "" {
		return column + " = current_schema()", nil
	}
	return column + " = ?", []interface{}{schemaName}
}

// columnFullType returns the live type with its length/precision modifiers,
// falling back to the base name for a ColumnType built without the full form.
func columnFullType(columnType gorm.ColumnType) string {
	if columnType == nil {
		return ""
	}
	if full, ok := columnType.ColumnType(); ok && full != "" {
		return full
	}
	return columnType.DatabaseTypeName()
}

// typesEquivalent reports whether the declared type and the live type name
// describe the same column. Aliases map to one canonical base, modifiers are
// compared exactly, and numeric(p) equals numeric(p,0).
func typesEquivalent(declared, live string) bool {
	if strings.TrimSpace(declared) == "" || strings.TrimSpace(live) == "" {
		return true
	}
	return canonicalTypeName(declared) == canonicalTypeName(live)
}

// typeAliases maps the canonical base names format_type returns to the other
// spellings a model tag may use.
var typeAliases = map[string][]string{
	"smallint":         {"int2", "serial2", "smallserial"},
	"integer":          {"int", "int4", "serial4", "serial"},
	"bigint":           {"int8", "serial8", "bigserial"},
	"boolean":          {"bool"},
	"real":             {"float4"},
	"double precision": {"float8", "float"},
	"numeric":          {"decimal"},
	"varchar":          {"character varying"},
	"char":             {"character", "bpchar"},
	"bit varying":      {"varbit"},
}

// canonicalTypeBase resolves one type base through the alias table.
func canonicalTypeBase(base string) string {
	for canonical, aliases := range typeAliases {
		if base == canonical {
			return canonical
		}
		for _, alias := range aliases {
			if base == alias {
				return canonical
			}
		}
	}
	return base
}

// splitTypeSuffix separates the base name from its modifier suffix.
func splitTypeSuffix(name string) (base, suffix string) {
	if i := strings.IndexByte(name, '('); i >= 0 {
		return strings.TrimSpace(name[:i]), name[i:]
	}
	return name, ""
}

// stripTypeModifiers removes parenthesized length/precision modifiers while
// keeping an array suffix, so "character varying(50)[]" becomes "varchar[]".
func stripTypeModifiers(name string) string {
	var builder strings.Builder
	depth := 0
	for i := 0; i < len(name); i++ {
		switch name[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				builder.WriteByte(name[i])
			}
		}
	}
	return strings.TrimSpace(builder.String())
}

// canonicalTypeName maps alias spellings to the canonical name and keeps the
// parameter suffix, so an unchanged column compares equal and a changed
// precision/scale does not.
func canonicalTypeName(name string) string {
	base, suffix := splitTypeSuffix(normalizeTypeName(name))
	base = canonicalTypeBase(base)
	suffix = strings.ReplaceAll(suffix, " ", "")
	if base == "numeric" && strings.HasPrefix(suffix, "(") && strings.HasSuffix(suffix, ")") &&
		!strings.Contains(suffix, ",") {
		suffix = suffix[:len(suffix)-1] + ",0)"
	}
	return base + suffix
}

// isTimeTypeName reports whether the live type holds a timestamp, whose
// fractional precision the generic diff compares through DecimalSize.
func isTimeTypeName(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, "timestamp") ||
		strings.HasPrefix(name, "timetz") ||
		strings.HasPrefix(name, "time(") ||
		strings.HasPrefix(name, "time ") ||
		name == "time"
}

// isNumericTypeName reports whether the live type carries a decimal precision.
func isNumericTypeName(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, "numeric") || strings.HasPrefix(name, "decimal")
}

// serialBaseType maps a serial type to the integer type beneath it, which is the
// only form valid in ALTER COLUMN TYPE.
func serialBaseType(name string) string {
	switch name {
	case typeSmallserial:
		return typeSmallint
	case typeSerial:
		return typeInteger
	case typeBigserial:
		return typeBigint
	}
	return name
}

// contains reports whether values holds name.
func contains(values []string, name string) bool {
	for _, value := range values {
		if strings.EqualFold(value, name) {
			return true
		}
	}
	return false
}
