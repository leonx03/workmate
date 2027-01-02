package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Only this program looks for releases at GitHub. A test that opens an app with that option
// would ask GitHub too, so the only one that does never lets its app run.
func TestOnlyThisProgramLooks(t *testing.T) {
	var found []string
	read, root := 0, filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || filepath.Ext(p) != ".go" {
			return nil
		}
		read++
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		at, err := filepath.Rel(root, p)
		ast.Inspect(f, func(n ast.Node) bool {
			var name, to ast.Expr
			switch n := n.(type) {
			case *ast.KeyValueExpr:
				name, to = n.Key, n.Value
			case *ast.AssignStmt:
				if x, ok := n.Lhs[0].(*ast.SelectorExpr); ok {
					name, to = x.Sel, n.Rhs[0]
				}
			}
			if x, ok := name.(*ast.Ident); ok && x.Name == "FindsReleases" {
				value, _ := to.(*ast.Ident)
				if value == nil || value.Name != "true" {
					t.Errorf("%s gives FindsReleases something else than true", at)
				}
				found = append(found, filepath.ToSlash(at))
			}
			return true
		})
		return err
	})
	if err != nil || read < 50 {
		t.Fatal(read, err)
	}
	slices.Sort(found)
	if want := []string{"cmd/workmate/main.go", "internal/app/releases_test.go"}; !slices.Equal(found, want) {
		t.Errorf("these look for releases: %q, and not %q", found, want)
	}
}
