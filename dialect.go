package opengauss

import (
	"regexp"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// QuoteTo implements gorm.Dialector. Every dotted segment is quoted and
// embedded quotes are doubled. A B-compatibility database reads a double-quoted
// token as a string literal, so that mode uses backticks; every other mode uses
// double quotes. A segment that is already quoted in a form the driver accepts
// is preserved, so caller-written SQL is not quoted twice. Identifiers are never
// upper-cased: GORM's naming strategy produces lower-case snake_case, and
// quoting makes the name exact.
func (d *Dialector) QuoteTo(writer clause.Writer, str string) {
	if str == "" {
		return
	}
	quote := byte('"')
	if d.Config != nil && d.Config.compat == compatMySQL {
		quote = '`'
	}
	for i, part := range strings.Split(str, ".") {
		if i > 0 {
			_ = writer.WriteByte('.')
		}
		writeIdentifier(writer, part, quote)
	}
}

func writeIdentifier(writer clause.Writer, part string, quote byte) {
	if part == "" || part == "*" || isQuotedIdentifier(part) {
		_, _ = writer.WriteString(part)
		return
	}
	quoted := string(quote)
	_ = writer.WriteByte(quote)
	_, _ = writer.WriteString(strings.ReplaceAll(part, quoted, quoted+quoted))
	_ = writer.WriteByte(quote)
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
	// Values are bound untouched: argument conversion belongs to the driver,
	// which since v0.1.2 accepts a uint64 above MaxInt64 and sends it as decimal
	// text (see docs/design.md §6.2).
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
