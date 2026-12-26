// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
)

// copyMomentSem is killSem with Semantics.CopysSignalIsAnswered set to m.
func copyMomentSem(m CopysSignalMoment) Semantics {
	s := killSem()
	s.SignalHandlerSeesEarlierStatus = No
	s.SignalHandlerSeesTheNegatedStatus = No
	s.CopysSignalIsAnswered = m
	return s
}

// What a lone `( … )` aims at the shell is answered where each of the four
// moments reaches it, and the redirection the copy sits in decides whether
// the handler writes past it — Semantics.CopysSignalIsAnswered, measured in
// the type's own comment (#7358). The construct is held fixed in each row and
// only the moment moves, so a row that differs between two columns is the
// moment deciding it.
func TestACopysSignalIsAnsweredWhereEachMomentReachesIt(t *testing.T) {
	const trap = "trap 'echo U' USR1; "
	moments := []CopysSignalMoment{
		CopysSignalInsideItsRedirections, CopysSignalAsItEnds,
		CopysSignalAsABodyEnds, CopysSignalAsACommandEnds,
	}
	for _, c := range []struct {
		src  string
		want [4]string
	}{
		{`( kill -USR1 $$ ) >/dev/null`, [4]string{"b", "U b", "U b", "U b"}},
		{`{ ( kill -USR1 $$ ); } >/dev/null`, [4]string{"b", "b", "U b", "U b"}},
		{`{ { ( kill -USR1 $$ ); }; } >/dev/null`, [4]string{"b", "b", "U b", "b"}},
		{`if :; then ( kill -USR1 $$ ); fi >/dev/null`, [4]string{"b", "b", "b", "U b"}},
		{`eval '( kill -USR1 $$ )' >/dev/null`, [4]string{"b", "b", "b", "U b"}},
	} {
		for i, m := range moments {
			out, errs, st := killRun(t, trap+c.src+"; echo b", copyMomentSem(m), Diagnostics{})
			if got := strings.Join(strings.Fields(out), " "); got != c.want[i] || errs != "" || st != 0 {
				t.Errorf("moment %d: %s\n got %q, stderr %q, status %d\nwant %q", m, c.src, got, errs, st, c.want[i])
			}
		}
	}
}

// And where every moment gives one answer, or no redirection stands for the
// answer to be inside, the question is not put: a shell that has not answered
// it runs these as every shell does. Where the moments part it refuses by
// name.
func TestACopysSignalAsksOnlyWhereTheMomentsPart(t *testing.T) {
	const trap = "trap 'echo U' USR1; "
	sem := copyMomentSem(CopysSignalMomentUnspecified)
	for _, c := range []struct{ src, want string }{
		{`( kill -USR1 $$ ); echo b`, "U b"},
		{`{ if :; then ( kill -USR1 $$ ); fi; } >/dev/null; echo b`, "b"},
		{`{ ( kill -USR1 $$ ); :; } >/dev/null; echo b`, "b"},
		{`f() { ( kill -USR1 $$ ); }; f >/dev/null; echo b`, "b"},
	} {
		out, errs, st := killRun(t, trap+c.src, sem, Diagnostics{})
		if got := strings.Join(strings.Fields(out), " "); got != c.want || errs != "" || st != 0 {
			t.Errorf("%s\n got %q, stderr %q, status %d\nwant %q", c.src, got, errs, st, c.want)
		}
	}
	_, errs, _ := killRun(t, trap+`{ ( kill -USR1 $$ ); } >/dev/null`, sem, Diagnostics{})
	if !strings.Contains(errs, "a `( … )` copy aimed at the shell") {
		t.Errorf("parted moments: stderr %q, want the axis named", errs)
	}
}
