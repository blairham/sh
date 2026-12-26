// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **`set -e` firing or `${x?word}` inside a call runs dash's and ash's EXIT
// trap with every call still standing, as `exit` does** —
// Semantics.StopInsideACallRunsTheExitTrapInsideIt (#7725). Measured
// 2026-12-26 on dash 0.5.12 and BusyBox ash 1.37.0 in the pinned alpine
// image. Both read every call's locals and the script's own `$1`, under `-c`,
// on a script file and on standard input. ksh93's `function` body has lost
// its `typeset` local by then (`x=out`). The bash row is #7744's and is
// pinned here only at what this shell still does, so that a change to it is
// a decision someone has to make.
func TestAStopInsideACallRunsTheExitTrapInsideIt(t *testing.T) {
	const probe = `trap 'echo "x=$x y=$y a=$1"' EXIT
g() { local y=gy; STOP; }
f() { local x=in; g garg; }
x=out; y=outy; set -- top; PRE f arg
`
	inside, gone := "x=in y=gy a=top\n", "x=out y=outy a=top\n"
	for _, c := range []struct{ name, stop, pre, script, bash string }{
		{"set -e", "false", "set -e;", inside, gone},
		{"${x?word}", ": ${q?b}", "", inside, gone},
		{"${x?word} under set -e", ": ${q?b}", "set -e;", inside, gone},
		// The control: a failure `set -e` is not on for is no stop, and the
		// trap runs once the calls have returned, in every column.
		{"a failure with set -e off", "false", "", gone, gone},
	} {
		src := strings.NewReplacer("STOP", c.stop, "PRE", c.pre).Replace(probe)
		for name, want := range map[string]string{"dash": c.script, "ash": c.script, "bash": c.bash} {
			out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
			if err != nil {
				t.Fatal(err)
			}
			// The `${x?word}` rows write the refusal first; the trap's line
			// is the last one in every row.
			if !strings.HasSuffix(out, want) || strings.Count(out, "x=") != 1 {
				t.Errorf("%s, %s: got %q, want it to end %q", c.name, name, out, want)
			}
		}
	}
}

// **The trap runs where the stop was raised, and with what wrapped it already
// taken down, as dash's does for `exit`.** A stop inside `{ f; } >o` writes
// the trap to standard output, and the stop's own status reaches both the
// body and the shell. Measured 2026-12-26 on dash 0.5.12 under `-c` (#7725).
func TestAStopInsideACallRunsTheExitTrapOutsideItsRedirections(t *testing.T) {
	for _, c := range []struct {
		name, stop string
		status     int
	}{
		{"set -e", "set -e; f() { local x=in; false; }", 1},
		{"${x?word}", "f() { local x=in; : ${q?b}; }", 2},
	} {
		dir := t.TempDir()
		src := `trap 'echo "T x=$x st=$?"' EXIT; ` + c.stop + `; x=out; { f; } >o; echo after`
		for _, name := range []string{"dash", "ash"} {
			out, st, err := presets[name].Combined(t, dialecttest.Base{Dir: dir}, src)
			if err != nil {
				t.Fatal(err)
			}
			want := "T x=in st=" + string(rune('0'+c.status)) + "\n"
			if !strings.HasSuffix(out, want) || st != c.status {
				t.Errorf("%s, %s: got %q status %d, want it to end %q with status %d",
					c.name, name, out, st, want, c.status)
			}
		}
	}
}
