// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// A fired `${a[@]:=word}` expands to the array read again after the store in
// ksh93, fields and all, where bash and zsh expand to the word. The
// whole-array spelling is what decides it: `${a[0]:=x}` over the same array
// is the word in ksh93 too.
//
// Measured 2026-12-25 on ksh93u+ 2012-08-01, bash 5.3.20 and zsh 5.9.3 from
// a script file, see Semantics.AFiredWholeArrayStoreYieldsTheList (#7606).
func TestAFiredWholeArrayStoreYieldsTheList(t *testing.T) {
	for _, tc := range []struct{ dialect, src, want string }{
		{"ksh", `a=("" b); echo "<${a[@]:=x}>"; typeset -p a`, "<x b>\ntypeset -a a=(x b)\n"},
		{"ksh", `a=("" b); echo "<${a[*]:=x}>"`, "<x b>\n"},
		{"ksh", `a=("" b); set -- ${a[@]:=x}; echo $#`, "2\n"},
		{"ksh", `a=("" ""); for w in "${a[@]:=x}"; do echo "[$w]"; done`, "[x]\n[]\n"},
		{"ksh", `a=("" ""); v=${a[*]:=x}; echo "<$v>"`, "<x >\n"},
		{"ksh", `a=("" ""); IFS=:; echo "<${a[*]:=x}>"`, "<x:>\n"},
		{"ksh", `a=("" b); echo "<${a[@]:=}>"`, "< b>\n"},
		{"ksh", `typeset -A j=([z]="" [y]=""); echo "<${j[*]:=w}>"; typeset -p j`, "<w >\ntypeset -A j=([y]=w [z]='')\n"},
		{"ksh", `typeset -A j=([z]="" [y]=""); for w in "${j[@]:=w}"; do echo "[$w]"; done`, "[w]\n[]\n"},
		// A here-document's body is a scalar context, which is answered off
		// the list path: measured 2026-12-28 on ksh93u+, the line is the
		// list read back and not the word.
		{"ksh", "a=(\"\" b); read v <<EOF\n${a[@]:=x}\nEOF\necho \"<$v>\"", "<x b>\n"},
		// The pair that names what decides it: the element spelling over the
		// same array, firing on the same empty element, is the word.
		{"ksh", `a=("" b); echo "<${a[0]:=x}>"`, "<x>\n"},
		// A name that was unset becomes a scalar, which is the word read
		// back either way.
		{"ksh", `unset a; for w in "${a[@]=x}"; do echo "[$w]"; done`, "[x]\n"},
		// The controls: the word, in the columns that substitute it.
		{"bash", `declare -A g=([a]=""); echo "<${g[@]:=w}>"`, "<w>\n"},
		{"zsh", `a=(); for w in "${a[@]:=p q}"; do echo "[$w]"; done; typeset -p a`, "[p q]\ntypeset -a a=( 'p q' )\n"},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, _, err := presets[tc.dialect].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteScriptFile}, "exec 2>/dev/null\n"+tc.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
