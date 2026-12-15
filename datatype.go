package opengauss

import (
	"fmt"

	"gorm.io/gorm/schema"
)

// Integer type names, shared with the serial mapping in migrator.go.
const (
	typeSmallint    = "smallint"
	typeInteger     = "integer"
	typeBigint      = "bigint"
	typeSmallserial = "smallserial"
	typeSerial      = "serial"
	typeBigserial   = "bigserial"
)

// DataTypeOf implements gorm.Dialector. An explicit `gorm:"type:..."` tag
// always wins: GORM passes it through as the field data type string and this
// mapping must not second-guess it.
func (d *Dialector) DataTypeOf(field *schema.Field) string {
	switch field.DataType {
	case schema.Bool:
		return "boolean"
	case schema.Int, schema.Uint:
		return intTypeOf(field)
	case schema.Float:
		return floatTypeOf(field)
	case schema.String:
		return d.stringTypeOf(field)
	case schema.Time:
		return d.timeTypeOf(field)
	case schema.Bytes:
		return "bytea"
	default:
		return string(field.DataType)
	}
}

// intTypeOf maps a Go integer to the narrowest column that holds its range.
//
// An unsigned width is one bit wider than its signed counterpart, so the
// comparison uses size+1, exactly as gorm.io/driver/postgres does. A plain
// uint64 has no signed 64-bit equivalent and uses an exact 20-digit numeric; an
// auto-increment uint64 cannot, because serial columns are integer-based, so
// that key is bigserial and caps at 2^63-1.
func intTypeOf(field *schema.Field) string {
	size := field.Size
	if field.DataType == schema.Uint {
		size++
	}

	if field.DataType == schema.Uint && size > 63 {
		if field.AutoIncrement {
			return typeBigserial
		}
		return "numeric(20,0)"
	}

	base := typeBigint
	switch {
	case size <= 16:
		base = typeSmallint
	case size <= 32:
		base = typeInteger
	}

	if !field.AutoIncrement {
		return base
	}
	switch base {
	case typeSmallint:
		return typeSmallserial
	case typeInteger:
		return typeSerial
	default:
		return typeBigserial
	}
}

// floatTypeOf prefers an exact numeric when a precision is declared. The bare
// numeric type is deliberately not used: openGauss documents that in a
// B-compatibility database a bare numeric is decimal(10,0) and rounds, so a Go
// float64 maps to double precision instead.
func floatTypeOf(field *schema.Field) string {
	if field.Precision > 0 {
		if field.Scale != 0 {
			return fmt.Sprintf("numeric(%d,%d)", field.Precision, field.Scale)
		}
		return fmt.Sprintf("numeric(%d)", field.Precision)
	}
	return "double precision"
}

// stringTypeOf applies the documented precedence: an explicit size, then
// DefaultStringSize, then text. There is no universal length cap.
func (d *Dialector) stringTypeOf(field *schema.Field) string {
	if field.Size > 0 {
		return fmt.Sprintf("varchar(%d)", field.Size)
	}
	if d.Config.DefaultStringSize > 0 {
		return fmt.Sprintf("varchar(%d)", d.Config.DefaultStringSize)
	}
	return "text"
}

func (d *Dialector) timeTypeOf(field *schema.Field) string {
	if d.Config.DisableDatetimePrecision {
		return "timestamptz"
	}
	precision := 6
	if d.Config.DefaultDatetimePrecision != nil {
		precision = *d.Config.DefaultDatetimePrecision
	}
	if field.Precision > 0 {
		precision = field.Precision
	}
	return fmt.Sprintf("timestamptz(%d)", precision)
}
