// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// A literal appended to through a declaration is stored ahead of the
// command's redirections, like every other valued operand, and the utility's
// refusal of the name `c+` is made behind them, into the command's own
// standard error. Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`) from
// script files and `-c`, five runs each, where this shell wrote the refusal
// to the terminal ahead of the redirections and, for an indexed array, did
// not store the append (#8096). See interp/declarationstoredahead.go.
func TestAnAppendedOperandIsRefusedIntoTheRedirections(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, want string
		status          int
	}{
		// The issue's row: the refusal ends the script, and says nothing.
		{"a compound", `c=(a=1); typeset c+=(b=1) 2>/dev/null; echo st=$?`, "", 1},
		{
			"the store",
			`c=(a=1); command typeset c+=(b=1) 2>/dev/null; echo st=$?; typeset -p c`,
			"st=1\ntypeset -C c=(a=1;b=1)\n", 0,
		},
		{
			"into a file",
			`c=(a=1); command typeset c+=(b=1) 2>e; echo st=$?; [[ $(<e) == *'typeset: c+: invalid variable name' ]] && echo held`,
			"st=1\nheld\n", 0,
		},
		{"a fresh name", `typeset c+=(b=1) 2>/dev/null; echo st=$?`, "", 1},
		{
			"a letter",
			`c=(a=1); command typeset -r c+=(b=1) 2>/dev/null; echo st=$?; typeset -p c`,
			"st=1\ntypeset -C c=(a=1;b=1)\n", 0,
		},
		{"export", `c=(a=1); command export c+=(b=1) 2>/dev/null; echo st=$?`, "st=1\n", 0},
		{
			"operands behind it",
			`c=(a=1); command typeset c+=(b=1) 2>/dev/null x=2 y=(p=1); echo st=$? x=$x; typeset -p y`,
			"st=1 x=2\ntypeset -C y=(p=1)\n", 0,
		},
		// An indexed array is appended to as well.
		{
			"an indexed array",
			`a=(1); command typeset a+=(2) 2>/dev/null; echo st=$?; typeset -p a`,
			"st=1\ntypeset -a a=(1 2)\n", 0,
		},
		// A redirection that fails, and the store made ahead of it all the
		// same.
		{
			"a failed redirection",
			`c=(a=1); command typeset c+=(b=1) x=2 2>/dev/null >/nope/x; echo st=$? x=$x; typeset -p c`,
			"st=1 x=2\ntypeset -C c=(a=1;b=1)\n", 0,
		},
		{
			"an indexed array, a failed redirection",
			`a=(1); command typeset a+=(2) 2>/dev/null >/nope/x; echo st=$?; typeset -p a`,
			"st=1\ntypeset -a a=(1 2)\n", 0,
		},
		// The trace: the append, then the command line with its name.
		{
			"traced",
			`c=(a=1); set -x; command typeset c+=(b=1) 2>/dev/null; set +x`,
			"+ c.b=1\n+ command typeset c+\n+ 2> /dev/null\n", 0,
		},
		// The controls: a group's redirection, and a scalar append, which
		// already kept its refusal behind them.
		{"a group", `c=(a=1); { typeset c+=(b=1); } 2>/dev/null; echo st=$?`, "", 1},
		{"a scalar", `x=0; typeset x+=5 2>/dev/null; echo st=$?`, "", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if out, st := runKsh(t, t.TempDir(), c.src); out != c.want || st != c.status {
				t.Errorf("got %q (%d), want %q (%d)", out, st, c.want, c.status)
			}
		})
	}
	t.Run("onto standard error's own target", func(t *testing.T) {
		t.Parallel()
		out, st := runKsh(t, t.TempDir(), `c=(a=1); typeset c+=(b=1) 2>&1; echo st=$?`)
		if !strings.HasSuffix(out, "typeset: c+: invalid variable name\n") || st != 1 {
			t.Errorf("got %q (%d)", out, st)
		}
	})
}
