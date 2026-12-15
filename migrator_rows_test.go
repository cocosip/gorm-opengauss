package opengauss

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"gorm.io/gorm"
)

// scriptedRows feeds the catalog mapping a fixed result set, so the metadata
// the generic AutoMigrate diff relies on is tested without a server.
type scriptedRows struct {
	rows [][]any
	next int
	err  error
}

func (r *scriptedRows) Next() bool {
	if r.next >= len(r.rows) {
		return false
	}
	r.next++
	return true
}

func (r *scriptedRows) Err() error { return r.err }

func (r *scriptedRows) Scan(dest ...any) error {
	if r.next == 0 || r.next > len(r.rows) {
		return errors.New("scripted rows: scan outside of a row")
	}
	values := r.rows[r.next-1]
	if len(values) != len(dest) {
		return fmt.Errorf("scripted rows: %d values for %d destinations", len(values), len(dest))
	}
	for i, destination := range dest {
		if err := assignScripted(destination, values[i]); err != nil {
			return err
		}
	}
	return nil
}

func assignScripted(destination, value any) error {
	switch target := destination.(type) {
	case *string:
		text, _ := value.(string)
		*target = text
	case *bool:
		flag, _ := value.(bool)
		*target = flag
	case *sql.NullInt64:
		if value == nil {
			*target = sql.NullInt64{}
			return nil
		}
		number, ok := value.(int64)
		if !ok {
			return fmt.Errorf("scripted rows: %T is not an int64", value)
		}
		*target = sql.NullInt64{Int64: number, Valid: true}
	case *sql.NullString:
		if value == nil {
			*target = sql.NullString{}
			return nil
		}
		text, ok := value.(string)
		if !ok {
			return fmt.Errorf("scripted rows: %T is not a string", value)
		}
		*target = sql.NullString{String: text, Valid: true}
	default:
		return fmt.Errorf("scripted rows: unsupported destination %T", destination)
	}
	return nil
}

func TestColumnTypesRestoresCatalogMetadata(t *testing.T) {
	rows := &scriptedRows{rows: [][]any{
		{"id", false, "bigint", nil, nil, nil, nil, "nextval('og_items_id_seq'::regclass)", "", "NO"},
		{"name", true, "character varying(50)", int64(50), nil, nil, nil, "", "display name", "NO"},
		{"score", true, "numeric(12,2)", nil, int64(12), int64(2), nil, "0", "", "NO"},
		{"created_at", false, "timestamp(6) with time zone", nil, nil, nil, int64(6), "now()", "", "NO"},
		{"dolphin_id", false, "integer", nil, nil, nil, nil, "", "", "YES"},
	}}

	columns, err := mapColumnTypes(rows, []string{"id"}, []string{"name"})
	if err != nil {
		t.Fatalf("mapColumnTypes: %v", err)
	}
	if len(columns) != 5 {
		t.Fatalf("mapped %d columns, want 5", len(columns))
	}

	byName := make(map[string]gorm.ColumnType, len(columns))
	for _, column := range columns {
		byName[column.Name()] = column
	}

	// A serial default is a sequence reference: it marks the column as
	// auto-increment and is not reported as a default.
	id := byName["id"]
	if auto, ok := id.AutoIncrement(); !ok || !auto {
		t.Fatalf("id AutoIncrement = %v/%v, want true", auto, ok)
	}
	if value, ok := id.DefaultValue(); ok {
		t.Fatalf("id DefaultValue = %q, want none", value)
	}
	if primary, ok := id.PrimaryKey(); !ok || !primary {
		t.Fatalf("id PrimaryKey = %v/%v, want true", primary, ok)
	}

	name := byName["name"]
	if nullable, ok := name.Nullable(); !ok || !nullable {
		t.Fatalf("name Nullable = %v/%v, want true", nullable, ok)
	}
	if unique, ok := name.Unique(); !ok || !unique {
		t.Fatalf("name Unique = %v/%v, want true", unique, ok)
	}
	if length, ok := name.Length(); !ok || length != 50 {
		t.Fatalf("name Length = %d/%v, want 50", length, ok)
	}
	if comment, ok := name.Comment(); !ok || comment != "display name" {
		t.Fatalf("name Comment = %q/%v", comment, ok)
	}
	if got := name.DatabaseTypeName(); got != "varchar" {
		t.Fatalf("name DatabaseTypeName = %q, want base name varchar", got)
	}
	if got, ok := name.ColumnType(); !ok || got != "character varying(50)" {
		t.Fatalf("name ColumnType = (%q, %v), want the full format_type spelling", got, ok)
	}

	precision, scale, ok := byName["score"].DecimalSize()
	if !ok || precision != 12 || scale != 2 {
		t.Fatalf("score DecimalSize = (%d, %d, %v), want (12, 2, true)", precision, scale, ok)
	}

	// A timestamp carries its fractional precision in the same slot.
	if precision, _, ok := byName["created_at"].DecimalSize(); !ok || precision != 6 {
		t.Fatalf("created_at DecimalSize = (%d, %v), want 6", precision, ok)
	}

	// An identity column is auto-increment even without a sequence default.
	if auto, ok := byName["dolphin_id"].AutoIncrement(); !ok || !auto {
		t.Fatalf("dolphin_id AutoIncrement = %v/%v, want true", auto, ok)
	}
}

func TestColumnTypesReportsOnlySingleColumnUniques(t *testing.T) {
	rows := &scriptedRows{rows: [][]any{
		{"a", false, "integer", nil, nil, nil, nil, "", "", "NO"},
		{"b", false, "integer", nil, nil, nil, nil, "", "", "NO"},
		{"c", false, "integer", nil, nil, nil, nil, "", "", "NO"},
	}}
	constraintRows := &scriptedRows{rows: [][]any{
		{"PRIMARY KEY", "a", "og_pkey"},
		{"UNIQUE", "b", "og_single"},
		{"UNIQUE", "a", "og_pair"},
		{"UNIQUE", "c", "og_pair"},
	}}

	primaryKeys, uniques, err := parseConstraintColumns(constraintRows)
	if err != nil {
		t.Fatalf("parseConstraintColumns: %v", err)
	}
	if len(primaryKeys) != 1 || primaryKeys[0] != "a" {
		t.Fatalf("primary keys = %v, want [a]", primaryKeys)
	}
	if len(uniques) != 1 || uniques[0] != "b" {
		t.Fatalf("uniques = %v, want [b] (a composite unique is not per column)", uniques)
	}

	columns, err := mapColumnTypes(rows, primaryKeys, uniques)
	if err != nil {
		t.Fatalf("mapColumnTypes: %v", err)
	}
	for _, column := range columns {
		if unique, ok := column.Unique(); !ok || unique != (column.Name() == "b") {
			t.Fatalf("%s Unique = %v/%v", column.Name(), unique, ok)
		}
	}
}

func TestColumnTypesPropagatesCatalogErrors(t *testing.T) {
	wantErr := errors.New("catalog unavailable")
	if _, err := mapColumnTypes(&scriptedRows{err: wantErr}, nil, nil); !errors.Is(err, wantErr) {
		t.Fatalf("mapColumnTypes error = %v, want %v", err, wantErr)
	}
	if _, _, err := parseConstraintColumns(&scriptedRows{err: wantErr}); !errors.Is(err, wantErr) {
		t.Fatalf("parseConstraintColumns error = %v, want %v", err, wantErr)
	}

	// A row with the wrong shape is an error, not a zero value.
	malformed := &scriptedRows{rows: [][]any{{"only-two", true}}}
	if _, err := mapColumnTypes(malformed, nil, nil); err == nil {
		t.Fatal("a malformed catalog row was accepted")
	}
}
