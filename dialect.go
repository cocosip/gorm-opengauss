package opengauss

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// QuoteTo implements gorm.Dialector. Every dotted segment is double quoted and
// embedded quotes are doubled. A segment that is already quoted in a form the
// driver accepts is preserved, so caller-written SQL is not quoted twice.
// Identifiers are never upper-cased: GORM's naming strategy produces lower-case
// snake_case, and quoting makes the name exact.
func (d *Dialector) QuoteTo(writer clause.Writer, str string) {
	if str == "" {
		return
	}
	for i, part := range strings.Split(str, ".") {
		if i > 0 {
			_ = writer.WriteByte('.')
		}
		writeIdentifier(writer, part)
	}
}

func writeIdentifier(writer clause.Writer, part string) {
	if part == "" || part == "*" || isQuotedIdentifier(part) {
		_, _ = writer.WriteString(part)
		return
	}
	_ = writer.WriteByte('"')
	_, _ = writer.WriteString(strings.ReplaceAll(part, `"`, `""`))
	_ = writer.WriteByte('"')
}

// isQuotedIdentifier reports whether the segment is already quoted.
func isQuotedIdentifier(s string) bool {
	if len(s) < 2 {
		return false
	}
	switch {
	case s[0] == '"' && s[len(s)-1] == '"':
		return true
	case s[0] == '`' && s[len(s)-1] == '`':
		return true
	case s[0] == '[' && s[len(s)-1] == ']':
		return true
	}
	return false
}

// BindVarTo implements gorm.Dialector. The driver sends statement text to the
// extended protocol unchanged, so the dialect must emit PostgreSQL's numbered
// placeholders itself. GORM appends to stmt.Vars before calling this, so the
// length is the 1-based placeholder number.
func (d *Dialector) BindVarTo(writer clause.Writer, stmt *gorm.Statement, _ interface{}) {
	// database/sql's default converter rejects a uint64 above MaxInt64 with
	// "uint64 values with high bit set are not supported", which reaches the
	// driver as an argument error. Sending the value as decimal text makes the
	// server convert it to numeric, which is exactly how uint64 columns are
	// declared.
	if last := len(stmt.Vars) - 1; last >= 0 {
		if value, ok := stmt.Vars[last].(uint64); ok && value > math.MaxInt64 {
			stmt.Vars[last] = strconv.FormatUint(value, 10)
		}
	}

	_ = writer.WriteByte('$')
	_, _ = writer.WriteString(strconv.Itoa(len(stmt.Vars)))
}

// DefaultValueOf implements gorm.Dialector.
func (d *Dialector) DefaultValueOf(_ *schema.Field) clause.Expression {
	return clause.Expr{SQL: "DEFAULT"}
}

// numericPlaceholder matches the placeholders this dialector generates, so
// logged SQL renders values instead of "$1".
var numericPlaceholder = regexp.MustCompile(`\$(\d+)`)

// Explain implements gorm.Dialector.
func (d *Dialector) Explain(sql string, vars ...interface{}) string {
	return logger.ExplainSQL(sql, numericPlaceholder, `'`, vars...)
}

// SavePoint implements gorm.SavePointerDialectorInterface.
func (d *Dialector) SavePoint(tx *gorm.DB, name string) error {
	tx.Exec("SAVEPOINT ?", clause.Column{Name: name})
	return tx.Error
}

// RollbackTo implements gorm.SavePointerDialectorInterface.
func (d *Dialector) RollbackTo(tx *gorm.DB, name string) error {
	tx.Exec("ROLLBACK TO SAVEPOINT ?", clause.Column{Name: name})
	return tx.Error
}
