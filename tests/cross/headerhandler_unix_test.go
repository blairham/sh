// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"strings"
	"testing"
)

// A trapped signal a command substitution in a compound's word sends the
// shell, read through each preset: interp.Semantics.
// HandlerForASubstitutionsOwnSignalInACompoundsWordWaitsForACommand (#7631).
//
// ksh93 holds the handler until the first command after the word has run to
// its end, so it lands after the body's first command; bash, zsh, dash and
// BusyBox ash run it before the body. A pipeline is where ksh93 forks, and it
// runs the handler before one starts. Measured 2026-12-25 under `-c`,
// ksh93u+ 2012-08-01, bash 5.3.20, zsh 5.9.3, dash, and BusyBox ash in
// alpine@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b;
// the rows are written below with the answers.
//
// The signal is the substitution's own `kill $$`, so nothing here waits on a
// clock or on another process.
func TestAHandlerACompoundsWordRaisedRunsWhereTheShellsRunIt(t *testing.T) {
	const (
		trap = `trap 'echo T' USR1; `
		k    = `$(kill -USR1 $$)`
	)
	for _, c := range []struct {
		src string
		// ksh is ksh93's answer, and others is every other column's; a row
		// with others empty is put to ksh and bash alone, where `select`
		// writes its menu the same way.
		ksh, others string
		bash        string
	}{
		{
			trap + `case ` + k + ` in *) echo c1; echo c2;; esac; echo after`,
			"c1 T c2 after", "T c1 c2 after", "",
		},
		{
			trap + `for i in ` + k + ` a b; do echo i=$i; done; echo after`,
			"i=a T i=b after", "T i=a i=b after", "",
		},
		{
			trap + `case ` + k + ` in *) echo c1 && echo c2;; esac; echo after`,
			"c1 T c2 after", "T c1 c2 after", "",
		},
		{
			trap + `case ` + k + ` in *) { echo i; }; echo j;; esac; echo after`,
			"i T j after", "T i j after", "",
		},
		// The pattern of the arm that matched is in the word too.
		{
			trap + `case x in ` + k + `x) echo pat;; esac; echo after`,
			"pat T after", "T pat after", "",
		},
		// A bare assignment is a command that runs to its end.
		{
			trap + `case ` + k + ` in *) x=1; echo j;; esac; echo after`,
			"T j after", "T j after", "",
		},
		// With no body to run, the compound is the command that ends.
		{
			trap + `case ` + k + ` in nomatch) ;; esac; echo after`,
			"T after", "T after", "",
		},
		{
			trap + `for i in ` + k + `; do echo i; done; echo after`,
			"T after", "T after", "",
		},
		// A pipeline runs it before it starts.
		{
			trap + `case ` + k + ` in *) echo c1 | cat; echo c3;; esac; echo after`,
			"T c1 c3 after", "T c1 c3 after", "",
		},
		// The menu is written and the read finds nothing; the loop is the
		// command that ends.
		{
			trap + `select i in ` + k + ` a; do echo s; break; done </dev/null 2>&1; echo after`,
			"1) a T after", "", "1) a #? T after",
		},
	} {
		wants := map[string]string{"ksh": c.ksh}
		if c.others != "" {
			for _, d := range []string{"bash", "zsh", "dash", "ash"} {
				wants[d] = c.others
			}
		} else {
			wants["bash"] = c.bash
		}
		for dialect, want := range wants {
			t.Run(dialect+"/"+c.src, func(t *testing.T) {
				ws, out, errs := runInAGroup(t, dialect, c.src)
				if ws.Signaled() || ws.ExitStatus() != 0 {
					t.Errorf("ended %v, want an exit at 0 (stderr %q)", ws, errs)
				}
				if got := strings.Join(strings.Fields(out), " "); got != want {
					t.Errorf("wrote %q, want %q (stderr %q)", got, want, errs)
				}
			})
		}
	}
}
