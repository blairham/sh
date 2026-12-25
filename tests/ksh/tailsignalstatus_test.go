// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package ksh_test

import (
	"context"
	"fmt"
	"io"
	"strings"
	"syscall"
	"testing"

	"github.com/blairham/sh/dialect/ksh"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// A script ending on a status of 256 + N dies of signal N in ksh93, unless a
// `( … )` that left that status was the last thing a `-c` string ran, with
// no trap left to run after it: then the shell exits 128 + N, for a signal
// whose default is to do nothing as well. Measured 2026-12-25 on ksh93u+
// 2012-08-01, each shell in a process group of its own and the parent reading
// the wait status (#7540). See interp.Runner.tailParensEndOnTheirSignal.
//
// The hook records the death rather than dying. A death is what the end of
// the shell asks for; an exit is the status Finish returns with none asked.
func TestATailSubshellsSignalStatusIsAnExitAndAnyOtherIsADeath(t *testing.T) {
	cont := 256 + int(syscall.SIGCONT)
	for _, tc := range []struct {
		src      string
		lastPart bool
		died     syscall.Signal
		status   int
	}{
		// The tail: 128 + N.
		{"(exit 271)", true, 0, 143},
		{"true; (exit 271)", true, 0, 143},
		{"false || (exit 271)", true, 0, 143},
		{"{ (exit 271); }", true, 0, 143},
		{"if true; then (exit 271); fi", true, 0, 143},
		{"( (exit 271) )", true, 0, 143},
		{"true | (exit 271)", true, 0, 143},
		{"{ true | (exit 271); }", true, 0, 143},
		{"true | { (exit 271); }", true, 0, 143},
		{"trap : INT; (exit 271)", true, 0, 143},
		{"trap : EXIT; trap - EXIT; (exit 271)", true, 0, 143},
		{fmt.Sprintf("(exit %d)", cont), true, 0, 128 + int(syscall.SIGCONT)},
		{fmt.Sprintf("true | (exit %d)", cont), true, 0, 128 + int(syscall.SIGCONT)},
		// Anything after the parentheses, or no tail at all: a death.
		{"(exit 271)", false, syscall.SIGTERM, 0},
		{"(exit 271); exit", true, syscall.SIGTERM, 0},
		{"(exit 271) && :", true, syscall.SIGTERM, 0},
		{"for i in 1; do (exit 271); done", true, syscall.SIGTERM, 0},
		{"f() { (exit 271); }; f", true, syscall.SIGTERM, 0},
		{"trap : EXIT; (exit 271)", true, syscall.SIGTERM, 0},
		{"trap '' EXIT; (exit 271)", true, syscall.SIGTERM, 0},
		{"trap : ERR; (exit 271)", true, syscall.SIGTERM, 0},
		{"true | (exit 271) && :", true, syscall.SIGTERM, 0},
		{"trap '' EXIT; true | (exit 271)", true, syscall.SIGTERM, 0},
		{"f() { return 271; }; true | f", true, syscall.SIGTERM, 0},
		{"true | (exit 271)", false, syscall.SIGTERM, 0},
	} {
		died, status := endOfAKshScript(t, tc.src, tc.lastPart)
		if died != tc.died || (tc.died == 0 && status != tc.status) {
			t.Errorf("%s (last part %v): died of %d, status %d; want died of %d, status %d",
				tc.src, tc.lastPart, died, status, tc.died, tc.status)
		}
	}
}

// endOfAKshScript runs src as the whole of a ksh script — a `-c` string where
// lastPart says so, where the front end knows nothing follows — and reports
// the signal the shell asked to die of, if any, and the status it ended on.
func endOfAKshScript(t *testing.T, src string, lastPart bool) (syscall.Signal, int) {
	t.Helper()
	f, err := syntax.Parse(src, ksh.Dialect())
	if err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	sem, diag := ksh.Semantics(), ksh.Diagnostics()
	var died syscall.Signal
	route := interp.RouteScriptFile
	if lastPart {
		route = interp.RouteCommandString
	}
	r := (&interp.Runner{
		Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard, Semantics: &sem, Diagnostics: &diag,
		Dir: t.TempDir(), Name: "ksh", Route: route,

		Dialect: presetDialect(),
		DieBySignal: func(s syscall.Signal) error {
			died = s
			return nil
		},
	}).SeedVars(map[string]string{"PATH": "/usr/bin:/bin"})
	ksh.Apply(r)
	r.ListenForFatalSignals = func() {}
	r.LastPart = lastPart
	ctx := context.Background()
	_, _ = r.Run(ctx, f)
	status := r.Finish(ctx)
	return died, status
}
