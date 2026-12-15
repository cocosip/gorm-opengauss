package opengauss

import (
	"database/sql/driver"
	"encoding/hex"
	"fmt"
)

// Bytea is an explicit []byte value for a bytea column.
//
// Since driver v0.1.3 a []byte parameter is itself a bytea value written in the
// \x hex form, so Bytea is optional. It remains useful where the nil/empty
// distinction must be explicit (a nil Bytea is NULL, an empty one is an empty
// bytea) and for code written against driver v0.1.2, which sent []byte as text
// and failed with SQLSTATE 22021 for a non-UTF-8 payload. It writes the \x hex
// form and accepts both \x hex and raw bytes when scanning:
//
//	type Blob struct {
//		ID   uint64
//		Data opengauss.Bytea `gorm:"type:bytea"`
//	}
type Bytea []byte

// Value implements driver.Valuer. A nil slice is NULL; an empty non-nil slice is
// an empty bytea, so the two stay distinguishable.
func (b Bytea) Value() (driver.Value, error) {
	if b == nil {
		return nil, nil
	}
	return `\x` + hex.EncodeToString(b), nil
}

// Scan implements sql.Scanner. The driver returns bytea values already decoded,
// but a text column reaches this method as a string, so the \x form is decoded
// when present.
func (b *Bytea) Scan(src interface{}) error {
	switch value := src.(type) {
	case nil:
		*b = nil
		return nil
	case []byte:
		if value == nil {
			*b = nil
			return nil
		}
		// Keep an empty, non-nil value non-nil: SQL NULL and an empty bytea
		// must stay distinguishable.
		*b = make(Bytea, len(value))
		copy(*b, value)
		return nil
	case string:
		decoded, err := decodeByteaText(value)
		if err != nil {
			return err
		}
		*b = decoded
		return nil
	default:
		return fmt.Errorf("opengauss: cannot scan %T into Bytea", src)
	}
}

// decodeByteaText decodes the hex text form and passes any other text through
// as bytes, which keeps an escape-format value readable instead of failing.
func decodeByteaText(text string) (Bytea, error) {
	if len(text) < 2 || text[0] != '\\' || (text[1] != 'x' && text[1] != 'X') {
		return Bytea(text), nil
	}
	decoded, err := hex.DecodeString(text[2:])
	if err != nil {
		return nil, fmt.Errorf("opengauss: invalid bytea hex text: %w", err)
	}
	return decoded, nil
}
