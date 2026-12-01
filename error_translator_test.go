package opengauss

import (
	"errors"
	"fmt"
	"testing"

	obdriver "github.com/cocosip/go-opengauss"
	"gorm.io/gorm"
)

func TestTranslateServerErrors(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	cases := []struct {
		code string
		want error
	}{
		{code: "23505", want: gorm.ErrDuplicatedKey},
		{code: "23503", want: gorm.ErrForeignKeyViolated},
		{code: "23514", want: gorm.ErrCheckConstraintViolated},
	}

	for _, testCase := range cases {
		t.Run(testCase.code, func(t *testing.T) {
			wrapped := fmt.Errorf("create user: %w", &obdriver.Error{Code: testCase.code})
			if got := dialector.Translate(wrapped); got != testCase.want {
				t.Fatalf("Translate(%s) = %v, want %v", testCase.code, got, testCase.want)
			}
		})
	}
}

func TestTranslateLeavesOtherErrorsAlone(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	// 23502 (not-null violation) has no GORM sentinel, so it must not be rewritten.
	notNull := &obdriver.Error{Code: "23502"}
	if got := dialector.Translate(notNull); got != error(notNull) {
		t.Fatalf("Translate(23502) = %v, want the original error", got)
	}

	plain := errors.New("network is unreachable")
	if got := dialector.Translate(plain); got != plain {
		t.Fatalf("Translate(plain) = %v, want the original error", got)
	}

	if got := dialector.Translate(nil); got != nil {
		t.Fatalf("Translate(nil) = %v, want nil", got)
	}
}
