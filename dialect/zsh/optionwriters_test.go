// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"unsafe"

	"github.com/blairham/sh/interp"
)

// The option write count (interp/optiongeneration.go) lets a LOCAL_OPTIONS
// save reuse the bits it read last and a restore skip a table nothing moved.
// Both are sound only if **every** write to state an option reads moves the
// count, and a write that does not is invisible: the save hands back stale
// bits and the restore skips a put-back a script can see. So the coverage is
// held here twice, from either end.
//
//   - TestEveryFieldAnOptionMovesIsGuarded flips every option in the table and
//     reads which runner fields changed. Each one must be named in
//     optionFields (guarded) or incidentalFields (moved as a side effect, and
//     never read back by an option), so an option whose state is somewhere new
//     fails until that place is listed.
//   - TestEveryWriteToAnOptionFieldMovesTheCount reads the source of every
//     package that holds a runner and finds each write to a guarded field. The
//     function the write is in — the innermost one, a closure counting as its
//     own — must call MarkOptionsMoved, so a new writer fails until it does.

// optionFields are the interp.Runner fields an option reads, by name.
var optionFields = []string{
	// The three wholes a saved table holds by value or pointer.
	"Semantics", "Dialect", "DialectOptions",
	// `set` letters and `set -o` names.
	"allexport", "errexit", "monitor", "noclobber", "noexec", "noglob", "nounset", "pipefail",
	"verbose", "xtrace", "noBraceExpand", "histIgnoreDups", "editingMode", "restricted",
	// The switches the zsh table moves under names of their own.
	"arithForcesFloat", "arithPrecedence", "arithPrecedenceMoved", "autoCd",
	"badPatternGlobIsTheWordItself", "cdOperandCanNameAVariable", "cdResolvesDotDot",
	"cdResolvesSymlinks", "checksRunningJobsAtExit", "clobberEmpty", "continuePastFatal",
	"cshNullGlob", "evalTextKeepsTheCallersLocation", "globSortsNumerically", "hangUpJobsAtExit",
	"histExpand", "histExpandMoved", "histSubstPattern", "localLoops", "markDirs", "matchOptions",
	"numericRangesOff", "operandsKeepTheirAssignments", "pathDirs", "printExitValue", "promptBang",
	"promptPercentOff", "rmStarSilent", "shFileExpansion", "stoppedJobExitCheckOff",
	"tracesEachSourcedFile", "tracksCommands", "tracksCommandsMoved", "warnsEnclosingScopeSet",
	"warnsGlobalCreatedInAFunction",
	// The letter tables `shoptionletters` installs, which a restore puts back
	// after its loop.
	"optionLetterNames", "refusedOptionLetters",
	// What `zle` and `interactive` read as their base, which no setter in
	// the table moves and so the flips above cannot find.
	"Interactive",
}

// notRunnerWrites are writes the scan finds that are to a field of the same
// name on some other type, by function and field. Each says whose field.
var notRunnerWrites = map[string]string{
	"zsocketOptions verbose":       "zsocket's own -v flag",
	"setWhenceLetter verbose":      "whence's own mode",
	"saveShellOptions pipefail":    "a saved copy, shellOptions.pipefail",
	"parseGlobQualifiers markDirs": "a glob qualifier's own letter",
	"setDefaults Semantics":        "the front end's driver.Shell, before a runner exists",
}

// incidentalFields move when an option is set and are read by no option, so
// writing them needs no count. Each says why.
var incidentalFields = map[string]string{
	// The variable store's own bookkeeping: `emacs` and `vi` select a keymap,
	// which writes a variable, and `restricted` freezes a list of names.
	"cellCount": "variable store", "cellIndex": "variable store", "cellProbes": "variable store",
	"cellSlab": "variable store", "cellsMade": "variable store", "lastCell": "variable store",
	"lastCellName": "variable store", "prevCell": "variable store", "prevCellName": "variable store",
	"liveCells": "variable store", "attrCount": "variable store", "attrTotal": "variable store",
	"restrictedFrozen": "the names `restricted` froze; the option reads restricted",
	// Caches keyed on what they cache, so a stale entry is never consulted.
	"dialectMoves": "memo of grammar moves, keyed on the grammar moved from",
	"bound":        "methods bound for a grammar, rebuilt when the grammar changes",
	"semOwned":     "who may write the vector in place; Semantics is the state",
	"semSpare":     "a spare vector to fill; Semantics is the state",
	// A refusal's own diagnostic.
	"streams": "a diagnostic written by a refused option",
	// The count itself and what it guards.
	"optionGen": "the count", "optionCache": "the cache the count guards",
}

// optionFieldReaders are the methods called on a guarded field that only
// read it. A call of any other method on one is a write, so a mutator added
// to one of these types is counted the day it is called.
var optionFieldReaders = []string{"Has", "Each", "None", "On", "Bytes"}

// TestEveryFieldAnOptionMovesIsGuarded flips every option, from a plain
// runner and from an interactive one at a terminal, and requires every field
// that moved to be listed. See the file comment.
func TestEveryFieldAnOptionMovesIsGuarded(t *testing.T) {
	known := map[string]bool{}
	for _, f := range optionFields {
		known[f] = true
	}
	for f := range incidentalFields {
		known[f] = true
	}
	runners := map[string]func() *interp.Runner{
		"plain": func() *interp.Runner { return optionStateRunner(t) },
		"interactive": func() *interp.Runner {
			sem, diag, dl := Semantics(), Diagnostics(), Dialect()
			r := &interp.Runner{
				Stdout: io.Discard, Stderr: io.Discard,
				Semantics: &sem, Diagnostics: &diag, Dialect: &dl,
				Dir: t.TempDir(), Name: "zsh", Interactive: true, Terminal: true,
			}
			Apply(r)
			return r
		},
	}
	seen := map[string]bool{}
	flipped := 0
	for kind, newRunner := range runners {
		for i := range zshOptions {
			o := &zshOptions[i]
			if o.set == nil {
				continue
			}
			for _, from := range []bool{false, true} {
				r := newRunner()
				if o.get(r) != from {
					_ = o.set(r, from)
					if o.get(r) != from {
						continue
					}
				}
				before := runnerFields(r)
				_ = o.set(r, !from)
				if o.get(r) == from {
					continue
				}
				flipped++
				for name, v := range runnerFields(r) {
					if v == before[name] {
						continue
					}
					seen[name] = true
					if !known[name] {
						t.Errorf("%s (%s, from %v) moves Runner.%s, which is in neither optionFields nor "+
							"incidentalFields: list it, and if an option reads it, make every write to it "+
							"call MarkOptionsMoved", o.base, kind, from, name)
					}
				}
			}
		}
	}
	// Not blind: a flip has to be seen to move the fields it moves.
	if flipped < 300 {
		t.Errorf("only %d flips moved their option, want at least 300", flipped)
	}
	for _, f := range []string{"errexit", "matchOptions", "Semantics", "Dialect", "DialectOptions"} {
		if !seen[f] {
			t.Errorf("no flip moved Runner.%s: the comparison is not seeing the runner", f)
		}
	}
}

// runnerFields renders each field of r, deep enough to see a value change
// through the pointers and maps a runner keeps its options behind.
func runnerFields(r *interp.Runner) map[string]string {
	v := reflect.NewAt(reflect.TypeFor[interp.Runner](), unsafe.Pointer(r)).Elem()
	out := map[string]string{}
	for i := range v.NumField() {
		out[v.Type().Field(i).Name] = renderValue(v.Field(i), 4, map[uintptr]bool{})
	}
	return out
}

func renderValue(v reflect.Value, depth int, seen map[uintptr]bool) string {
	switch v.Kind() {
	case reflect.Bool:
		return fmt.Sprint(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fmt.Sprint(v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return fmt.Sprint(v.Uint())
	case reflect.Float32, reflect.Float64:
		return fmt.Sprint(v.Float())
	case reflect.String:
		return v.String()
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		if v.IsNil() {
			return "nil"
		}
		return "set"
	case reflect.Interface:
		if v.IsNil() || depth <= 0 {
			return fmt.Sprint(v.IsNil())
		}
		return renderValue(v.Elem(), depth-1, seen)
	case reflect.Pointer:
		if v.IsNil() {
			return "nil"
		}
		if depth <= 0 || seen[v.Pointer()] {
			return fmt.Sprintf("p%x", v.Pointer())
		}
		seen[v.Pointer()] = true
		defer delete(seen, v.Pointer())
		return renderValue(v.Elem(), depth-1, seen)
	case reflect.Struct:
		var b strings.Builder
		for i := range v.NumField() {
			b.WriteString(renderValue(v.Field(i), depth, seen))
			b.WriteByte(',')
		}
		return b.String()
	case reflect.Slice, reflect.Array:
		if depth <= 0 {
			return fmt.Sprintf("len%d", v.Len())
		}
		var b strings.Builder
		for i := range min(v.Len(), 64) {
			b.WriteString(renderValue(v.Index(i), depth-1, seen))
			b.WriteByte(',')
		}
		return b.String()
	case reflect.Map:
		if depth <= 0 {
			return fmt.Sprintf("map%d", v.Len())
		}
		var ks []string
		for it := v.MapRange(); it.Next(); {
			ks = append(ks, renderValue(it.Key(), 1, seen)+"="+renderValue(it.Value(), depth-1, seen))
		}
		sort.Strings(ks)
		return strings.Join(ks, ";")
	}
	return v.Kind().String()
}

// optionWriteRoots are the packages that hold a runner and so can write one.
var optionWriteRoots = []string{"../../interp/*.go", "../*/*.go", "../../driver/*.go", "../../repl/*.go"}

// TestEveryWriteToAnOptionFieldMovesTheCount reads every write to a guarded
// field and requires the function it is in to call MarkOptionsMoved. See the
// file comment.
func TestEveryWriteToAnOptionFieldMovesTheCount(t *testing.T) {
	guarded := map[string]bool{}
	for _, f := range optionFields {
		guarded[f] = true
	}
	writes := 0
	seenNotRunner := map[string]bool{}
	for _, pattern := range optionWriteRoots {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range optionWrites(f, guarded) {
				writes++
				if _, ok := notRunnerWrites[w.fn+" "+w.field]; ok {
					seenNotRunner[w.fn+" "+w.field] = true
					continue
				}
				if !w.marks {
					t.Errorf("%s: %s writes Runner.%s and does not call MarkOptionsMoved: an option reads "+
						"that field, so a LOCAL_OPTIONS save would reuse stale bits and a restore skip it",
						path, w.fn, w.field)
				}
			}
		}
	}
	for k := range notRunnerWrites {
		if !seenNotRunner[k] {
			t.Errorf("notRunnerWrites names %q and the scan no longer finds it: delete the entry", k)
		}
	}
	// Not blind: the setters this was written against are dozens.
	if writes < 80 {
		t.Errorf("found only %d writes to guarded fields, want at least 80: the scan is not reading the tree", writes)
	}
}

type optionWrite struct {
	fn, field string
	marks     bool
}

// optionWrites finds the writes to a guarded field in f, each with whether
// its innermost function calls MarkOptionsMoved directly.
func optionWrites(f *ast.File, guarded map[string]bool) []optionWrite {
	written := func(e ast.Expr) string {
		for {
			switch x := e.(type) {
			case *ast.SelectorExpr:
				if guarded[x.Sel.Name] {
					return x.Sel.Name
				}
				e = x.X
			case *ast.IndexExpr:
				e = x.X
			case *ast.StarExpr:
				e = x.X
			case *ast.ParenExpr:
				e = x.X
			default:
				return ""
			}
		}
	}
	var out []optionWrite
	var walk func(body ast.Node, name string)
	walk = func(body ast.Node, name string) {
		marks := false
		var found []string
		ast.Inspect(body, func(n ast.Node) bool {
			if n == body {
				return true
			}
			switch n := n.(type) {
			case *ast.FuncLit:
				walk(n.Body, name+" (closure)")
				return false
			case *ast.AssignStmt:
				if n.Tok != token.DEFINE {
					for _, l := range n.Lhs {
						if w := written(l); w != "" {
							found = append(found, w)
						}
					}
				}
			case *ast.IncDecStmt:
				if w := written(n.X); w != "" {
					found = append(found, w)
				}
			case *ast.UnaryExpr:
				if n.Op == token.AND {
					if w := written(n.X); w != "" {
						found = append(found, w)
					}
				}
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if sel.Sel.Name == "MarkOptionsMoved" {
					marks = true
				} else if w := written(sel.X); w != "" && !slices.Contains(optionFieldReaders, sel.Sel.Name) {
					found = append(found, w)
				}
			}
			return true
		})
		for _, w := range found {
			out = append(out, optionWrite{fn: name, field: w, marks: marks})
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				walk(d.Body, d.Name.Name)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				if vs, ok := s.(*ast.ValueSpec); ok {
					walk(vs, "var "+vs.Names[0].Name)
				}
			}
		}
	}
	return out
}

// The scan has to be able to fail: a write with no mark beside it is found,
// one with a mark is passed, a closure is its own function, and a read is
// not a write.
func TestTheOptionWriteScanFindsAnUnmarkedWrite(t *testing.T) {
	const src = `package p
func unmarked(r *R) { r.errexit = true }
func marked(r *R) { r.errexit = true; r.MarkOptionsMoved() }
func outerMarks(r *R) { r.MarkOptionsMoved(); defer func() { r.xtrace = false }() }
func reads(r *R) bool { return r.DialectOptions.Has(3) || r.errexit }
func mutates(r *R) { r.DialectOptions.Set(3, true) }
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	guarded := map[string]bool{"errexit": true, "xtrace": true, "DialectOptions": true}
	got := map[string]bool{}
	for _, w := range optionWrites(f, guarded) {
		got[w.fn] = w.marks
	}
	want := map[string]bool{"unmarked": false, "marked": true, "outerMarks (closure)": false, "mutates": false}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("scan found %v, want %v", got, want)
	}
}
