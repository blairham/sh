// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEveryIntegerBaseWriteGoesThroughTheFilter holds the one property
// integerBaseNames' "no" rests on: a name is put in the integer base table
// only by setIntegerBase, which records it in the filter first. See
// interp/integerbasenames.go.
//
// So outside that function nothing may store into the table by index, take
// its address, or copy entries into it. Replacing the whole table is allowed
// only as a clone of the runner's own, which the clone's copy of the filter
// already covers.
func TestEveryIntegerBaseWriteGoesThroughTheFilter(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	const table = "integerBase"
	isTable := func(e ast.Expr) bool {
		sel, ok := e.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == table
	}
	allowed := map[string]bool{"setIntegerBase": true}
	sawSetter := false
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if allowed[fn.Name.Name] {
				sawSetter = true
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.AssignStmt:
					for i, lhs := range x.Lhs {
						if ix, ok := lhs.(*ast.IndexExpr); ok && isTable(ix.X) {
							t.Errorf("%s: %s stores into the integer base table by index; use setIntegerBase",
								fset.Position(x.Pos()), fn.Name.Name)
						}
						if isTable(lhs) && i < len(x.Rhs) && !wholeTableAllowed(x.Rhs[i], isTable) {
							t.Errorf("%s: %s replaces the integer base table with something not its own clone",
								fset.Position(x.Pos()), fn.Name.Name)
						}
					}
				case *ast.UnaryExpr:
					if x.Op == token.AND && isTable(x.X) {
						t.Errorf("%s: %s takes the integer base table's address",
							fset.Position(x.Pos()), fn.Name.Name)
					}
				case *ast.CallExpr:
					if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Copy" &&
						len(x.Args) > 0 && isTable(x.Args[0]) {
						t.Errorf("%s: %s copies entries into the integer base table",
							fset.Position(x.Pos()), fn.Name.Name)
					}
				}
				return true
			})
		}
	}
	if !sawSetter {
		t.Fatal("found no setIntegerBase: the walk read nothing it could check against")
	}
}

// wholeTableAllowed reports whether rhs is a value the table may be replaced
// with: nil, a fresh empty map, or a clone of an integer base table.
func wholeTableAllowed(rhs ast.Expr, isTable func(ast.Expr) bool) bool {
	switch x := rhs.(type) {
	case *ast.Ident:
		return x.Name == "nil"
	case *ast.CompositeLit:
		return len(x.Elts) == 0
	case *ast.CallExpr:
		if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "make" {
			return true
		}
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Clone" && len(x.Args) == 1 {
			return isTable(x.Args[0])
		}
	}
	return false
}
