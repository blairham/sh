// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A reference with no target, aimed at its own name where no call holds it
// as a local, has nothing outside itself to refer to, so ksh93 refuses the
// aim as `invalid self reference` and the shell ends. A `function` body's
// local, or a POSIX-form body's local when a `function` body runs it, refers
// to the shell's own name and is taken. Measured 2026-12-28 against ksh93u+
// 2012-08-01 (`/bin/ksh`) from script files, five runs a row, every run
// identical. This shell took every one of them (#7964).
//
// The rule is "whether a call holds the reference as a local decides". The
// minimal pair is the first two rows: the same POSIX-form body, refused when
// the script calls it and taken when a `function` body does. See
// interp.Semantics.NamerefCycleIsRefused.
func TestASelfAimWithNowhereToReferToIsRefused(t *testing.T) {
	t.Parallel()
	const posix = `f() { typeset -n x; x=x; echo "in=$x"; }; `
	for _, c := range []struct{ name, src, want string }{
		{"the pair: called by the script", posix + `f; echo st=$?`, "p.sh: line 1: x: invalid self reference\n"},
		{"the pair: called by a function body", `function g { f; }; ` + posix + `g; echo st=$?`, "in=\nst=0\n"},
		{"at the top level", `typeset -n z; z=z; echo "after st=$?"`, "p.sh: line 1: z: invalid self reference\n"},
		{"typeset", `typeset -n z; typeset z=z; echo after`, "p.sh: line 1: z: invalid self reference\n"},
		{"an append", `typeset -n z; z+=z; echo after`, "p.sh: line 1: z: invalid self reference\n"},
		{"through a chain", `typeset -n z; typeset -n y=z; y=z; echo after`, "p.sh: line 1: z: invalid self reference\n"},
		{"export", `typeset -n z; export z=z; echo after`, "p.sh: line 1: z: invalid self reference\n"},
		{"readonly", `typeset -n z; readonly z=z; echo after`, "p.sh: line 1: z: invalid self reference\n"},
		{"a subshell ends at 1", `typeset -n z; (z=z; echo in); echo sub=$?`, "p.sh: line 1: z: invalid self reference\nsub=1\n"},
		{"an or-list does not catch it", `typeset -n z; z=z || echo failed; echo after`, "p.sh: line 1: z: invalid self reference\n"},
		{"eval reports 1", `typeset -n z; eval "z=z"; echo st=$?`, "p.sh[1]: eval: line 1: z: invalid self reference\nst=1\n"},
		{"a loop", `typeset -n z; for z in z; do echo body; done; echo after`, "p.sh: line 1: z: invalid self reference\n"},
		{"a loop in a POSIX-form body", `f() { typeset -n x; for x in x; do echo body; done; }; f; echo st=$?`, "p.sh: line 1: x: invalid self reference\n"},
		{"a loop under a function body", `function g { f; }; f() { typeset -n x; for x in x; do echo body; done; echo "in st=$?"; }; g; echo st=$?`, "body\nin st=0\nst=0\n"},
		{"an element is another name", `typeset -n z; z='z[1]'; echo "taken st=$?"`, "taken st=0\n"},
		{"a function body's local", `function f { typeset -n x; x=x; echo "in=$x st=$?"; }; f; echo st=$?`, "in= st=0\nst=0\n"},
		{"a function body's typeset", `function f { typeset -n x; typeset x=x; echo "in st=$?"; }; f; echo st=$?`, "in st=0\nst=0\n"},
		{"a prefix assignment", `typeset -n z; z=z echo hi; echo st=$?`, "hi\nst=0\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// A `function` body's unaimed reference aimed at its own name with no global
// of that name refers out to the shell's own name. The first write creates
// that name. Measured 2026-12-28 against ksh93u+ 2012-08-01 (`/bin/ksh`)
// from script files, five runs a row, every run identical (#7965). It was
// already right on main by the time it was measured again, and these rows
// pin it.
func TestASelfAimWithNoGlobalRefersOut(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		{"the issue's row", `function f { typeset -n q; q=q; echo "in=$q ref=${!q}"; q=hi; echo "in2=$q"; }; f; echo "st=$? q=$q"; typeset -p q`, "in= ref=q\nin2=hi\nst=0 q=hi\nq=hi\n"},
		{"the aim alone creates nothing", `function f { typeset -n q; q=q; }; f; echo "st=$? q=${q-unset}"`, "st=0 q=unset\n"},
		{"a write creates it", `function f { typeset -n q; q=q; q=hi; }; f; echo "q=$q"`, "q=hi\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
