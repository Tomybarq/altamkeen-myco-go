package orm

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"sync"
)

// Namer is implemented by every model to declare its table name.
type Namer interface {
	TableName() string
}

// fieldInfo describes how one struct field maps to a table column.
type fieldInfo struct {
	index      int
	col        string
	readonly   bool // selected on reads, skipped on writes (defaults/generated columns)
	textCast   bool // select as col::text and write as $n::type (uuid columns)
	insertable bool
	updatable  bool
	auto       bool // id / created_at / updated_at / deleted_at handled by the DB
}

// tableInfo is the cached reflection mapping of a model struct.
type tableInfo struct {
	name    string
	typ     reflect.Type
	fields  []fieldInfo
	idIdx   int // field index of "id", -1 when absent
	softIdx int // field index of "deleted_at", -1 when absent
}

var (
	infoCache sync.Map // reflect.Type -> *tableInfo
)

// tableInfoOf builds (and caches) the mapping for the struct pointed to by ptr.
func tableInfoOf(ptr any) *tableInfo {
	t := reflect.TypeOf(ptr).Elem()
	if cached, ok := infoCache.Load(t); ok {
		return cached.(*tableInfo)
	}
	name, ok := ptr.(Namer)
	if !ok {
		panic(fmt.Sprintf("orm: %s must implement TableName() string", t.String()))
	}
	info := &tableInfo{name: name.TableName(), typ: t, idIdx: -1, softIdx: -1}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("db")
		if tag == "-" {
			continue
		}
		if tag == "" {
			continue // untagged fields are not persisted
		}
		parts := strings.Split(tag, ",")
		col := parts[0]
		fi := fieldInfo{index: i, col: col, insertable: true, updatable: true}
		for _, opt := range parts[1:] {
			switch opt {
			case "readonly":
				fi.readonly = true
				fi.insertable = false
				fi.updatable = false
			case "text":
				fi.textCast = true
			case "auto":
				fi.auto = true
				fi.insertable = false
				fi.updatable = false
			}
		}
		if col == "id" {
			info.idIdx = i
			fi.auto = true
			fi.insertable = false
			fi.updatable = false
		}
		if col == "deleted_at" {
			info.softIdx = i
			fi.auto = true
		}
		info.fields = append(info.fields, fi)
	}
	infoCache.Store(t, info)
	return info
}

func (t *tableInfo) hasSoftDelete() bool { return t.softIdx >= 0 }

// selectColumns returns the default projection expressions.
func (t *tableInfo) selectColumns() []string {
	cols := make([]string, 0, len(t.fields))
	for _, f := range t.fields {
		cols = append(cols, f.selectExpr())
	}
	return cols
}

func (f fieldInfo) selectExpr() string {
	if f.textCast {
		return f.col + "::text"
	}
	return f.col
}

// insertFields returns fields written by Create (everything not auto/readonly).
func (t *tableInfo) insertFields() []fieldInfo {
	var out []fieldInfo
	for _, f := range t.fields {
		if f.insertable {
			out = append(out, f)
		}
	}
	return out
}

// returningFields returns auto/readonly columns filled by INSERT ... RETURNING.
func (t *tableInfo) returningFields() []fieldInfo {
	var out []fieldInfo
	for _, f := range t.fields {
		if _, ok := f.returningExpr(); ok {
			out = append(out, f)
		}
	}
	return out
}

func (f fieldInfo) returningExpr() (string, bool) {
	switch f.col {
	case "id", "created_at", "updated_at":
		return f.col, true
	}
	if f.readonly {
		return f.selectExpr(), true
	}
	return "", false
}

// fieldByCol finds the index of the field mapped to col.
func (t *tableInfo) fieldByCol(col string) (fieldInfo, bool) {
	for _, f := range t.fields {
		if f.col == col {
			return f, true
		}
	}
	return fieldInfo{}, false
}

// scanTargets returns pointers to the struct fields matching cols, in order.
// Each entry of cols is a select expression whose underlying column is either
// "col" or "col::text".
func (t *tableInfo) scanTargets(dst any, cols []string) ([]any, error) {
	v := reflect.ValueOf(dst)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return nil, fmt.Errorf("orm: scan target must be a non-nil pointer, got %T", dst)
	}
	elem := v.Elem()
	targets := make([]any, 0, len(cols))
	for _, c := range cols {
		col := c
		if i := strings.Index(col, "::"); i >= 0 {
			col = col[:i]
		}
		f, ok := t.fieldByCol(col)
		if !ok {
			return nil, fmt.Errorf("orm: %s has no field for column %q", t.typ.String(), col)
		}
		targets = append(targets, elem.Field(f.index).Addr().Interface())
	}
	return targets, nil
}

// scanStruct scans the current row into dst using all default select columns.
func (t *tableInfo) scanStruct(rows *sql.Rows, dst any) error {
	cols := t.selectColumns()
	targets, err := t.scanTargets(dst, cols)
	if err != nil {
		return err
	}
	return rows.Scan(targets...)
}

// valueOf reads field i of the struct pointed to by m.
func valueOf(m any, i int) any {
	return reflect.ValueOf(m).Elem().Field(i).Interface()
}

// setValue assigns v to field i of the struct pointed to by m, converting
// basic numeric types when needed.
func setValue(m any, i int, v any) error {
	fv := reflect.ValueOf(m).Elem().Field(i)
	if v == nil {
		fv.Set(reflect.Zero(fv.Type()))
		return nil
	}
	rv := reflect.ValueOf(v)
	if rv.Type().AssignableTo(fv.Type()) {
		fv.Set(rv)
		return nil
	}
	if rv.Type().ConvertibleTo(fv.Type()) && sameKindClass(rv.Kind(), fv.Kind()) {
		fv.Set(rv.Convert(fv.Type()))
		return nil
	}
	return fmt.Errorf("orm: cannot assign %T to %s", v, fv.Type())
}

func sameKindClass(a, b reflect.Kind) bool {
	num := func(k reflect.Kind) bool {
		switch k {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
			reflect.Float32, reflect.Float64:
			return true
		}
		return false
	}
	return num(a) && num(b)
}
