package opengauss

import (
	"errors"
	"regexp"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// errUpsertUnsupported reports an ON CONFLICT shape that has no MySQL form.
var errUpsertUnsupported = errors.New(
	"opengauss: this ON CONFLICT clause has no ON DUPLICATE KEY UPDATE equivalent; " +
		"only Columns, DoUpdates and DoNothing are supported in B/C/D databases")

// errUpsertNeedsColumn reports that a B-compatibility DO NOTHING clause had
// neither a conflict target nor a model to name a no-op column.
var errUpsertNeedsColumn = errors.New(
	"opengauss: ON CONFLICT DO NOTHING in a B/C/D database needs a model or a conflict target to assign as a no-op")

// errUpsertKeyUpdateUnsupported reports an explicit assignment to a primary or
// unique key column in C/D mode, where ON DUPLICATE KEY UPDATE rejects it.
var errUpsertKeyUpdateUnsupported = errors.New(
	"opengauss: C/D databases do not allow ON DUPLICATE KEY UPDATE to assign a primary or unique key column")

// errUpsertExcludedReference reports an excluded.<column> reference hidden
// inside an expression. Only a plain clause.Column is translated to VALUES();
// rewriting arbitrary SQL text would not be safe, so the builder fails closed.
var errUpsertExcludedReference = errors.New(
	"opengauss: excluded references inside expressions have no ON DUPLICATE KEY UPDATE translation; " +
		"use clause.AssignmentColumns or a clause.Column with Table \"excluded\"")

// excludedReference matches the excluded row qualifier in raw expression SQL,
// with or without identifier quotes around the table name.
var excludedReference = regexp.MustCompile("(?i)\\bexcluded[`\"]?\\s*\\.")

// buildOnConflictMySQL renders clause.OnConflict for a B-compatibility
// database, where INSERT ... ON CONFLICT is rejected with SQLSTATE 0A000
// ("INSERT ON CONFLICT is not supported in B_FORMAT") and the server accepts
// MySQL syntax instead. B also rejects RETURNING on that statement, so this
// builder drops it; C and D use buildOnConflictMySQLKeepReturning instead.
//
// The translation is deliberately narrow:
//   - a conflict target is ignored, because ON DUPLICATE KEY UPDATE has none;
//   - excluded.<column> becomes VALUES(<column>);
//   - DO NOTHING becomes a self-assignment, the MySQL no-op form;
//   - TargetWhere, Where and OnConstraint have no equivalent and fail closed.
func buildOnConflictMySQL(c clause.Clause, builder clause.Builder) {
	buildOnConflictMySQLFor(c, builder, true, false)
}

// buildOnConflictMySQLKeepReturning renders the same MySQL form for C and D
// databases. Both reject INSERT ... ON CONFLICT (SQLSTATE 0A000, C_FORMAT or
// D_FORMAT) but accept ON DUPLICATE KEY UPDATE ... RETURNING on openGauss
// 7.0.0, so database-generated values can still be read back there. Both also
// reject assigning a primary or unique key column in the update list, so
// UpdateAll drops those columns and an explicit assignment to one fails closed.
func buildOnConflictMySQLKeepReturning(c clause.Clause, builder clause.Builder) {
	buildOnConflictMySQLFor(c, builder, false, true)
}

func buildOnConflictMySQLFor(c clause.Clause, builder clause.Builder, dropReturning, restrictKeys bool) {
	onConflict, ok := c.Expression.(clause.OnConflict)
	if !ok {
		return
	}

	if len(onConflict.TargetWhere.Exprs) > 0 || len(onConflict.Where.Exprs) > 0 || onConflict.OnConstraint != "" {
		_ = builder.AddError(errUpsertUnsupported)
		return
	}

	// B's openGauss rejects RETURNING on INSERT ... ON DUPLICATE KEY UPDATE with
	// SQLSTATE 0A000. The create callback builds the clauses in order and only
	// then asks whether the statement returns rows, so dropping the clause here
	// keeps the SQL valid and selects the execute path, which reads RowsAffected
	// from the result. The consequence is unavoidable: a B-mode upsert cannot
	// read back database-generated values.
	stmt, _ := builder.(*gorm.Statement)
	if dropReturning && stmt != nil {
		delete(stmt.Clauses, "RETURNING")
	}
	if restrictKeys {
		keys := restrictedKeyFields(stmt)
		if onConflict.UpdateAll {
			filtered := make(clause.Set, 0, len(onConflict.DoUpdates))
			for _, assignment := range onConflict.DoUpdates {
				if keys[assignment.Column.Name] {
					continue
				}
				filtered = append(filtered, assignment)
			}
			onConflict.DoUpdates = filtered
			if len(filtered) == 0 {
				onConflict.DoNothing = true
			}
		} else {
			for _, assignment := range onConflict.DoUpdates {
				if keys[assignment.Column.Name] {
					_ = builder.AddError(errUpsertKeyUpdateUnsupported)
					return
				}
			}
		}
	}

	if len(onConflict.DoUpdates) == 0 || onConflict.DoNothing {
		column, err := noOpColumn(builder, onConflict.Columns, restrictKeys)
		if err != nil {
			_ = builder.AddError(err)
			return
		}
		_, _ = builder.WriteString("ON DUPLICATE KEY UPDATE ")
		builder.WriteQuoted(column)
		_ = builder.WriteByte('=')
		builder.WriteQuoted(column)
		return
	}

	_, _ = builder.WriteString("ON DUPLICATE KEY UPDATE ")
	for idx, assignment := range onConflict.DoUpdates {
		if _, ok := assignment.Value.(clause.Column); !ok && containsExcludedReference(assignment.Value) {
			_ = builder.AddError(errUpsertExcludedReference)
			return
		}
		if idx > 0 {
			_ = builder.WriteByte(',')
		}
		builder.WriteQuoted(assignment.Column)
		_ = builder.WriteByte('=')
		writeMySQLAssignmentValue(builder, assignment.Value)
	}
}

// containsExcludedReference reports whether value references the PostgreSQL
// excluded row in a shape the MySQL assignment renderer cannot translate.
func containsExcludedReference(value interface{}) bool {
	switch v := value.(type) {
	case clause.Column:
		return strings.EqualFold(v.Table, "excluded")
	case *clause.Column:
		return v != nil && strings.EqualFold(v.Table, "excluded")
	case clause.Expr:
		if excludedReference.MatchString(v.SQL) {
			return true
		}
		for _, arg := range v.Vars {
			if containsExcludedReference(arg) {
				return true
			}
		}
	case *clause.Expr:
		if v != nil {
			return containsExcludedReference(*v)
		}
	}
	return false
}

// writeMySQLAssignmentValue renders one update value. A reference to the
// excluded row becomes the MySQL VALUES() function; anything else keeps its
// normal rendering, including parameters and expressions.
func writeMySQLAssignmentValue(builder clause.Builder, value interface{}) {
	switch v := value.(type) {
	case clause.Column:
		if strings.EqualFold(v.Table, "excluded") {
			_, _ = builder.WriteString("VALUES(")
			builder.WriteQuoted(clause.Column{Name: v.Name})
			_ = builder.WriteByte(')')
			return
		}
		builder.WriteQuoted(v)
	case clause.Expr:
		v.Build(builder)
	default:
		builder.AddVar(builder, value)
	}
}

// noOpColumn picks the column a DO NOTHING clause assigns to itself. In B a
// conflict target chosen by the caller wins, otherwise the primary key of the
// statement's schema is used. In C/D a key column cannot be assigned there, so
// the first non-key column of the schema is used instead.
func noOpColumn(builder clause.Builder, columns []clause.Column, restrictKeys bool) (clause.Column, error) {
	if restrictKeys {
		stmt, ok := builder.(*gorm.Statement)
		if !ok || stmt.Schema == nil {
			return clause.Column{}, errUpsertNeedsColumn
		}
		keys := restrictedKeyFields(stmt)
		for _, name := range stmt.Schema.DBNames {
			if keys[name] {
				continue
			}
			return clause.Column{Name: name}, nil
		}
		return clause.Column{}, errUpsertNeedsColumn
	}
	if len(columns) > 0 {
		return columns[0], nil
	}
	stmt, ok := builder.(*gorm.Statement)
	if !ok || stmt.Schema == nil {
		return clause.Column{}, errUpsertNeedsColumn
	}
	if field := stmt.Schema.PrioritizedPrimaryField; field != nil {
		return clause.Column{Name: field.DBName}, nil
	}
	if len(stmt.Schema.DBNames) > 0 {
		return clause.Column{Name: stmt.Schema.DBNames[0]}, nil
	}
	return clause.Column{}, errUpsertNeedsColumn
}

// restrictedKeyFields reports the primary-key and unique-key columns of stmt.
// C/D reject ON DUPLICATE KEY UPDATE assignments to any of them.
func restrictedKeyFields(stmt *gorm.Statement) map[string]bool {
	keys := make(map[string]bool)
	if stmt == nil || stmt.Schema == nil {
		return keys
	}
	for _, name := range stmt.Schema.DBNames {
		field := stmt.Schema.LookUpField(name)
		if field == nil {
			continue
		}
		if field.PrimaryKey || field.Unique || field.UniqueIndex != "" {
			keys[name] = true
		}
	}
	for _, index := range stmt.Schema.ParseIndexes() {
		if index.Class != "UNIQUE" {
			continue
		}
		for _, option := range index.Fields {
			if option.Field != nil {
				keys[option.DBName] = true
			}
		}
	}
	return keys
}
