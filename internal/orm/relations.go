package orm

import (
	"context"
	"fmt"
	"reflect"
)

// reflectFieldAddr returns a pointer to field i of the struct pointed to by m.
func reflectFieldAddr(m any, i int) any {
	return reflect.ValueOf(m).Elem().Field(i).Addr().Interface()
}

// HasMany loads the children of parentID where child.fk = parentID.
//
//	items, err := orm.HasMany[models.OrderItem](ctx, tx, "order_id", order.ID)
func HasMany[T any](ctx context.Context, exec Executor, fk string, parentID int64, mods ...Scope) ([]T, error) {
	if !identRe.MatchString(fk) {
		return nil, fmt.Errorf("orm: invalid foreign key %q", fk)
	}
	repo := NewRepo[T](exec)
	q := repo.Query().Where(fk+" = ?", parentID).Scope(mods...)
	return repo.Get(ctx, q)
}

// BelongsTo loads the parent row identified by id. Returns ErrNotFound if the
// parent does not exist (or is soft-deleted).
func BelongsTo[T any](ctx context.Context, exec Executor, id int64) (*T, error) {
	repo := NewRepo[T](exec)
	return repo.First(ctx, repo.Query().Where("id = ?", id))
}

// ManyToMany loads target rows linked through a pivot table:
//
//	roles, err := orm.ManyToMany[models.Role](ctx, db, "role_user", "user_id", "role_id", "id", userID)
//
// It issues two queries (pivot ids, then targets) to stay within the simple
// query builder instead of generating joins.
func ManyToMany[T any](ctx context.Context, exec Executor, pivotTable, pivotLocalFK, pivotForeignFK, targetPK string, parentID int64) ([]T, error) {
	for _, id := range []string{pivotTable, pivotLocalFK, pivotForeignFK, targetPK} {
		if !identRe.MatchString(id) {
			return nil, fmt.Errorf("orm: invalid identifier %q", id)
		}
	}
	rows, err := exec.QueryContext(ctx,
		fmt.Sprintf("SELECT %s FROM %s WHERE %s = $1", pivotForeignFK, pivotTable, pivotLocalFK), parentID)
	if err != nil {
		return nil, fmt.Errorf("orm: pivot %s: %w", pivotTable, err)
	}
	defer func() { _ = rows.Close() }()

	var ids []any
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("orm: pivot scan %s: %w", pivotTable, err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	repo := NewRepo[T](exec)
	return repo.Get(ctx, repo.Query().WhereIn(targetPK, ids...))
}
