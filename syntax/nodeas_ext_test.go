// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax_test

import (
	"testing"

	"github.com/blairham/sh/syntax"
)

// nodeAs is v as a T, failing the test where it is something else: a checked
// assertion for a test that reads a field straight off the node it expects.
func nodeAs[T any](t *testing.T, v any) T {
	t.Helper()
	got, ok := v.(T)
	if !ok {
		t.Fatalf("got %T, want %T", v, got)
	}
	return got
}

// firstCmdAs is the first command of f's first statement as a T, failing the
// test where that statement is not a pipeline or the command is another kind.
func firstCmdAs[T syntax.Command](t *testing.T, f *syntax.File) T {
	t.Helper()
	if len(f.Stmts) == 0 {
		t.Fatal("no statements")
	}
	return nodeAs[T](t, nodeAs[*syntax.Pipeline](t, f.Stmts[0].Expr).Cmds[0])
}
