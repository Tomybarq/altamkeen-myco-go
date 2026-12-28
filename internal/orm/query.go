package orm

import (
	"fmt"
	"regexp"
	"strings"
)

var identRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*)?$`)

// Query is an immutable-by-convention SQL builder. Methods mutate the receiver
// and return it for chaining; use Clone before sharing.
type Query struct {
	table       string
	columns     []string
	wheres      []string
	args        []any
	orders      []string
	limit       int
	offset      int
	withTrashed bool
	onlyTrashed bool
}

// NewQuery starts a query against table.
func NewQuery(table string) *Query {
	return &Query{table: table}
}

// Clone returns a deep-enough copy for safe modification.
func (q *Query) Clone() *Query {
	c := *q
	c.columns = append([]string(nil), q.columns...)
	c.wheres = append([]string(nil), q.wheres...)
	c.args = append([]any(nil), q.args...)
	c.orders = append([]string(nil), q.orders...)
	return &c
}

// Select overrides the projected columns (raw SQL fragments, developer-supplied).
func (q *Query) Select(cols ...string) *Query {
	q.columns = append([]string(nil), cols...)
	return q
}

// Where appends a predicate written with "?" placeholders, e.g.
// Where("organization_id = ? AND status = ?", orgID, "paid").
func (q *Query) Where(expr string, args ...any) *Query {
	base := len(q.args)
	var b strings.Builder
	idx := 0
	for i := 0; i < len(expr); i++ {
		if expr[i] == '?' && idx < len(args) {
			idx++
			fmt.Fprintf(&b, "$%d", base+idx)
			continue
		}
		b.WriteByte(expr[i])
	}
	q.wheres = append(q.wheres, b.String())
	q.args = append(q.args, args...)
	return q
}

// WhereRaw appends an already-numbered predicate with its arguments.
func (q *Query) WhereRaw(fragment string, args ...any) *Query {
	q.wheres = append(q.wheres, fragment)
	q.args = append(q.args, args...)
	return q
}

// WhereIn appends "col IN ($n, ...)". Empty values yield a always-false predicate.
func (q *Query) WhereIn(col string, values ...any) *Query {
	if !identRe.MatchString(col) {
		panic("orm: invalid identifier in WhereIn: " + col)
	}
	if len(values) == 0 {
		q.wheres = append(q.wheres, "FALSE")
		return q
	}
	ph := make([]string, len(values))
	base := len(q.args)
	for i, v := range values {
		ph[i] = fmt.Sprintf("$%d", base+i+1)
		q.args = append(q.args, v)
	}
	q.wheres = append(q.wheres, fmt.Sprintf("%s IN (%s)", col, strings.Join(ph, ", ")))
	return q
}

// WhereNull appends "col IS NULL".
func (q *Query) WhereNull(col string) *Query {
	if !identRe.MatchString(col) {
		panic("orm: invalid identifier in WhereNull: " + col)
	}
	q.wheres = append(q.wheres, col+" IS NULL")
	return q
}

// WhereNotNull appends "col IS NOT NULL".
func (q *Query) WhereNotNull(col string) *Query {
	if !identRe.MatchString(col) {
		panic("orm: invalid identifier in WhereNotNull: " + col)
	}
	q.wheres = append(q.wheres, col+" IS NOT NULL")
	return q
}

// OrderBy appends an ORDER BY term. dir is "asc" or "desc" (default asc).
func (q *Query) OrderBy(col, dir string) *Query {
	if !identRe.MatchString(col) {
		panic("orm: invalid identifier in OrderBy: " + col)
	}
	d := "ASC"
	if strings.EqualFold(dir, "desc") {
		d = "DESC"
	}
	q.orders = append(q.orders, col+" "+d)
	return q
}

// Limit sets LIMIT.
func (q *Query) Limit(n int) *Query {
	q.limit = n
	return q
}

// Offset sets OFFSET.
func (q *Query) Offset(n int) *Query {
	q.offset = n
	return q
}

// WithTrashed includes soft-deleted rows.
func (q *Query) WithTrashed() *Query {
	q.withTrashed = true
	q.onlyTrashed = false
	return q
}

// OnlyTrashed restricts the query to soft-deleted rows.
func (q *Query) OnlyTrashed() *Query {
	q.onlyTrashed = true
	q.withTrashed = false
	return q
}

// Scope applies reusable query scopes, mirroring Eloquent local scopes.
func (q *Query) Scope(scopes ...Scope) *Query {
	for _, s := range scopes {
		if s != nil {
			s(q)
		}
	}
	return q
}

// Scope is a reusable query modifier.
type Scope func(*Query)

// applySoftDelete adds the soft-delete predicate when the model supports it.
func (q *Query) applySoftDelete(hasSoftDelete bool) {
	if !hasSoftDelete || q.withTrashed {
		return
	}
	if q.onlyTrashed {
		q.wheres = append(q.wheres, "deleted_at IS NOT NULL")
		return
	}
	q.wheres = append(q.wheres, "deleted_at IS NULL")
}

func (q *Query) writeWhere(b *strings.Builder) {
	if len(q.wheres) > 0 {
		b.WriteString(" WHERE ")
		b.WriteString(strings.Join(q.wheres, " AND "))
	}
}

// build renders the SELECT statement.
func (q *Query) build() (string, []any) {
	var b strings.Builder
	cols := "*"
	if len(q.columns) > 0 {
		cols = strings.Join(q.columns, ", ")
	}
	fmt.Fprintf(&b, "SELECT %s FROM %s", cols, q.table)
	q.writeWhere(&b)
	if len(q.orders) > 0 {
		b.WriteString(" ORDER BY ")
		b.WriteString(strings.Join(q.orders, ", "))
	}
	next := len(q.args) + 1
	if q.limit > 0 {
		fmt.Fprintf(&b, " LIMIT $%d", next)
		next++
	}
	if q.offset > 0 {
		fmt.Fprintf(&b, " OFFSET $%d", next)
	}
	args := append([]any(nil), q.args...)
	if q.limit > 0 {
		args = append(args, q.limit)
	}
	if q.offset > 0 {
		args = append(args, q.offset)
	}
	return b.String(), args
}

// buildCount renders SELECT count(*) with the same WHERE clause.
func (q *Query) buildCount() (string, []any) {
	var b strings.Builder
	fmt.Fprintf(&b, "SELECT count(*) FROM %s", q.table)
	q.writeWhere(&b)
	return b.String(), append([]any(nil), q.args...)
}
