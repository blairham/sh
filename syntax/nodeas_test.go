// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax

import "testing"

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

// firstCmd is the first command of f's first statement, failing the test
// where that statement is not a pipeline.
func firstCmd(t *testing.T, f *File) Command {
	t.Helper()
	if len(f.Stmts) == 0 {
		t.Fatal("no statements")
	}
	return nodeAs[*Pipeline](t, f.Stmts[0].Expr).Cmds[0]
}

// firstCmdAs is firstCmd as a T, failing the test where it is another kind
// of command.
func firstCmdAs[T Command](t *testing.T, f *File) T {
	t.Helper()
	return nodeAs[T](t, firstCmd(t, f))
}
