package opengauss

import (
	"errors"

	obdriver "github.com/cocosip/go-opengauss"
	"gorm.io/gorm"
)

// Server error codes translated to GORM sentinels. These are SQLSTATE values
// the driver reports in *opengauss.Error; nothing is matched by message text.
const (
	sqlStateUniqueViolation     = "23505"
	sqlStateForeignKeyViolation = "23503"
	sqlStateCheckViolation      = "23514"
)

// Translate implements gorm.ErrorTranslator. Unmatched and non-driver errors are
// returned unchanged. A lost COMMIT answer is not distinguishable in the
// driver's current surface, so nothing is rewritten into a retry-friendly error.
func (d *Dialector) Translate(err error) error {
	if err == nil {
		return nil
	}

	var serverErr *obdriver.Error
	if errors.As(err, &serverErr) {
		switch serverErr.Code {
		case sqlStateUniqueViolation:
			return gorm.ErrDuplicatedKey
		case sqlStateForeignKeyViolation:
			return gorm.ErrForeignKeyViolated
		case sqlStateCheckViolation:
			return gorm.ErrCheckConstraintViolated
		}
	}

	return err
}
