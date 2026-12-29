package tests

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/altamkeen/myco/"

type rule struct {
	name      string
	match     func(rel string) bool
	forbidden []string
}

func under(prefix string) func(string) bool {
	return func(rel string) bool { return rel == prefix || strings.HasPrefix(rel, prefix+"/") }
}

var rules = []rule{
	{
		name:      "OLTP never reaches the analytical store",
		match:     func(r string) bool { return under("app/repositories")(r) || under("internal/orm")(r) },
		forbidden: []string{module + "internal/analytics", "github.com/ClickHouse/"},
	},
	{
		name:      "analytics never reaches Postgres",
		match:     under("internal/analytics"),
		forbidden: []string{module + "internal/orm", module + "app/repositories", "github.com/jackc/pgx"},
	},
	{
		name: "dashboards depend only on AnalyticsRepository (no Postgres)",
		match: func(r string) bool {
			for _, seg := range strings.Split(r, "/") {
				if strings.Contains(seg, "dashboard") {
					return true
				}
			}
			return false
		},
		forbidden: []string{module + "internal/orm", module + "app/repositories", "github.com/jackc/pgx", "database/sql"},
	},
}

func TestArchitectureBoundaries(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root not found from tests/: %v", err)
	}
	fset := token.NewFileSet()
	checked := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "node_modules", "tmp", "bench":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		relFile, _ := filepath.Rel(root, path)
		rel := filepath.ToSlash(filepath.Dir(relFile))
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		checked++
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			for _, r := range rules {
				if !r.match(rel) {
					continue
				}
				for _, bad := range r.forbidden {
					if strings.HasPrefix(p, bad) {
						t.Errorf("%s: %s imports %q", r.name, filepath.ToSlash(relFile), p)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no Go files checked")
	}
	t.Logf("checked %d Go files", checked)
}
