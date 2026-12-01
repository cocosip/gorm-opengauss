package opengauss

import (
	"database/sql/driver"
	"encoding/hex"
	"fmt"
)

// Bytea is a []byte value for a bytea column.
//
// The driver sends every parameter as text, and []byte passes through
// unchanged, so binding a raw []byte to bytea fails with SQLSTATE 22021 as soon
// as the value is not valid UTF-8. Bytea carries the server's text
// representation instead: it writes the \x hex form and accepts both \x hex and
// raw bytes when scanning. Use it for bytea columns:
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
		*b = append(Bytea(nil), value...)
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
