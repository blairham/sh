// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"testing"

	"github.com/blairham/sh/syntax"
)

// firstSimpleCmd is the first command of f's first statement as a simple
// command, failing the test where the parse came to anything else.
func firstSimpleCmd(t testing.TB, f *syntax.File) *syntax.SimpleCmd {
	t.Helper()
	if len(f.Stmts) == 0 {
		t.Fatal("no statements")
	}
	p, ok := f.Stmts[0].Expr.(*syntax.Pipeline)
	if !ok {
		t.Fatalf("first statement is %T, want a pipeline", f.Stmts[0].Expr)
	}
	sc, ok := p.Cmds[0].(*syntax.SimpleCmd)
	if !ok {
		t.Fatalf("first command is %T, want a simple command", p.Cmds[0])
	}
	return sc
}
