package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Hooks let models run logic around persistence, mirroring Eloquent events.
type (
	BeforeCreate interface {
		BeforeCreate(ctx context.Context) error
	}
	AfterCreate interface {
		AfterCreate(ctx context.Context) error
	}
	BeforeUpdate interface {
		BeforeUpdate(ctx context.Context) error
	}
	AfterUpdate interface {
		AfterUpdate(ctx context.Context) error
	}
	BeforeDelete interface {
		BeforeDelete(ctx context.Context) error
	}
)

// Repo is a typed repository over a single table. It works with *DB or *Tx so a
// service can compose several repository calls in one transaction.
type Repo[T any] struct {
	exec Executor
	info *tableInfo
}

// NewRepo binds a repository to an executor.
func NewRepo[T any](exec Executor) *Repo[T] {
	var zero T
	return &Repo[T]{exec: exec, info: tableInfoOf(&zero)}
}

// WithExecutor returns a copy of the repository that runs on exec (usually *Tx).
func (r *Repo[T]) WithExecutor(exec Executor) *Repo[T] {
	return &Repo[T]{exec: exec, info: r.info}
}

// Table returns the mapped table name.
func (r *Repo[T]) Table() string { return r.info.name }

// Query starts a new query for this repository's table.
func (r *Repo[T]) Query() *Query {
	return NewQuery(r.info.name)
}

// SelectSQL renders the SQL that Get would execute (exposed for tests/debugging).
func (r *Repo[T]) SelectSQL(q *Query) (string, []any) {
	return r.prepare(q).build()
}

func (r *Repo[T]) prepare(q *Query) *Query {
	qq := q.Clone()
	if qq.table == "" {
		qq.table = r.info.name
	}
	if len(qq.columns) == 0 {
		qq.columns = r.info.selectColumns()
	}
	qq.applySoftDelete(r.info.hasSoftDelete())
	return qq
}

// Get executes the query and scans every row into T.
func (r *Repo[T]) Get(ctx context.Context, q *Query) ([]T, error) {
	return r.getPrepared(ctx, r.prepare(q))
}

// First returns the first matching row or ErrNotFound.
func (r *Repo[T]) First(ctx context.Context, q *Query) (*T, error) {
	qq := r.prepare(q)
	if qq.limit == 0 {
		qq.limit = 1
	}
	items, err := r.getPrepared(ctx, qq)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrNotFound
	}
	return &items[0], nil
}

func (r *Repo[T]) getPrepared(ctx context.Context, qq *Query) ([]T, error) {
	query, args := qq.build()
	rows, err := r.exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("orm: select %s: %w", r.info.name, err)
	}
	defer func() { _ = rows.Close() }()

	var out []T
	for rows.Next() {
		var item T
		if err := r.info.scanStruct(rows, &item); err != nil {
			return nil, fmt.Errorf("orm: scan %s: %w", r.info.name, err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orm: rows %s: %w", r.info.name, err)
	}
	return out, nil
}

// Count returns the number of rows matching q (ignoring limit/offset/order).
func (r *Repo[T]) Count(ctx context.Context, q *Query) (int64, error) {
	qq := r.prepare(q)
	qq.columns = nil
	qq.orders = nil
	qq.limit = 0
	qq.offset = 0
	query, args := qq.buildCount()
	var n int64
	if err := r.exec.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("orm: count %s: %w", r.info.name, err)
	}
	return n, nil
}

// Exists reports whether any row matches q.
func (r *Repo[T]) Exists(ctx context.Context, q *Query) (bool, error) {
	n, err := r.Count(ctx, q)
	return n > 0, err
}

// Create inserts m, fills auto/readonly fields via RETURNING, and runs hooks.
func (r *Repo[T]) Create(ctx context.Context, m *T) error {
	if h, ok := any(m).(BeforeCreate); ok {
		if err := h.BeforeCreate(ctx); err != nil {
			return err
		}
	}
	fields := r.info.insertFields()
	cols := make([]string, len(fields))
	ph := make([]string, len(fields))
	args := make([]any, len(fields))
	for i, f := range fields {
		cols[i] = f.col
		ph[i] = fmt.Sprintf("$%d", i+1)
		args[i] = valueOf(m, f.index)
	}
	ret := r.info.returningFields()
	retExprs := make([]string, 0, len(ret))
	retCols := make([]string, 0, len(ret))
	for _, f := range ret {
		expr, _ := f.returningExpr()
		retExprs = append(retExprs, expr)
		retCols = append(retCols, f.col)
	}
	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", r.info.name, strings.Join(cols, ", "), strings.Join(ph, ", "))
	if len(retExprs) > 0 {
		query += " RETURNING " + strings.Join(retExprs, ", ")
	}
	if len(retExprs) == 0 {
		if _, err := r.exec.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("orm: insert %s: %w", r.info.name, err)
		}
	} else {
		targets, err := r.info.scanTargets(m, retCols)
		if err != nil {
			return err
		}
		if err := r.exec.QueryRowContext(ctx, query, args...).Scan(targets...); err != nil {
			return fmt.Errorf("orm: insert %s: %w", r.info.name, err)
		}
	}
	if h, ok := any(m).(AfterCreate); ok {
		if err := h.AfterCreate(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Update writes the given columns (or every updatable column when cols is
// empty) for the row identified by m's id, refreshing updated_at.
func (r *Repo[T]) Update(ctx context.Context, m *T, cols ...string) error {
	if h, ok := any(m).(BeforeUpdate); ok {
		if err := h.BeforeUpdate(ctx); err != nil {
			return err
		}
	}
	if r.info.idIdx < 0 {
		return fmt.Errorf("orm: update %s: model has no id column", r.info.name)
	}
	type setPart struct {
		col string
		val any
	}
	var sets []setPart
	if len(cols) == 0 {
		for _, f := range r.info.fields {
			if f.updatable {
				sets = append(sets, setPart{col: f.col, val: valueOf(m, f.index)})
			}
		}
	} else {
		for _, c := range cols {
			f, ok := r.info.fieldByCol(c)
			if !ok || !f.updatable {
				return fmt.Errorf("orm: update %s: column %q is not updatable", r.info.name, c)
			}
			sets = append(sets, setPart{col: f.col, val: valueOf(m, f.index)})
		}
	}
	if len(sets) == 0 {
		return nil
	}
	parts := make([]string, len(sets))
	args := make([]any, 0, len(sets)+1)
	for i, s := range sets {
		args = append(args, s.val)
		parts[i] = fmt.Sprintf("%s = $%d", s.col, i+1)
	}
	args = append(args, valueOf(m, r.info.idIdx))
	query := fmt.Sprintf("UPDATE %s SET %s WHERE id = $%d", r.info.name, strings.Join(parts, ", "), len(args))
	if f, ok := r.info.fieldByCol("updated_at"); ok {
		query += " RETURNING updated_at"
		err := r.exec.QueryRowContext(ctx, query, args...).Scan(reflectFieldAddr(m, f.index))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("orm: update %s: %w", r.info.name, err)
		}
	} else {
		res, err := r.exec.ExecContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("orm: update %s: %w", r.info.name, err)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrNotFound
		}
	}
	if h, ok := any(m).(AfterUpdate); ok {
		if err := h.AfterUpdate(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Delete soft-deletes the row when the model has deleted_at, otherwise removes it.
func (r *Repo[T]) Delete(ctx context.Context, id int64) error {
	if r.info.hasSoftDelete() {
		return r.SoftDelete(ctx, id)
	}
	return r.ForceDelete(ctx, id)
}

// SoftDelete sets deleted_at = now() for id.
func (r *Repo[T]) SoftDelete(ctx context.Context, id int64) error {
	if !r.info.hasSoftDelete() {
		return r.ForceDelete(ctx, id)
	}
	res, err := r.exec.ExecContext(ctx,
		fmt.Sprintf("UPDATE %s SET deleted_at = now() WHERE id = $1 AND deleted_at IS NULL", r.info.name), id)
	if err != nil {
		return fmt.Errorf("orm: soft delete %s: %w", r.info.name, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Restore clears deleted_at for id.
func (r *Repo[T]) Restore(ctx context.Context, id int64) error {
	if !r.info.hasSoftDelete() {
		return fmt.Errorf("orm: restore %s: model has no deleted_at", r.info.name)
	}
	res, err := r.exec.ExecContext(ctx,
		fmt.Sprintf("UPDATE %s SET deleted_at = NULL WHERE id = $1 AND deleted_at IS NOT NULL", r.info.name), id)
	if err != nil {
		return fmt.Errorf("orm: restore %s: %w", r.info.name, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ForceDelete permanently removes the row.
func (r *Repo[T]) ForceDelete(ctx context.Context, id int64) error {
	res, err := r.exec.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE id = $1", r.info.name), id)
	if err != nil {
		return fmt.Errorf("orm: delete %s: %w", r.info.name, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetField writes a value into a persisted field by column name (used for
// fields refreshed via RETURNING).
func (r *Repo[T]) SetField(m *T, col string, v any) error {
	f, ok := r.info.fieldByCol(col)
	if !ok {
		return fmt.Errorf("orm: %s has no column %q", r.info.name, col)
	}
	return setValue(m, f.index, v)
}
