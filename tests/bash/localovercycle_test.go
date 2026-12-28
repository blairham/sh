// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// A local made over the shell's own cycle says the circular pair, and **the
// reference letter's value decides the rest**: with no value a third
// warning, with the local's own name as the value the self reference's pair
// first and this pair after it, and with a value that is no name nothing
// before the refusal. The array letter keeps the pair (#7940).
//
// Measured 2026-12-27 on GNU bash 5.3.20, `-c` with `X` as `$0`, five runs a
// row with every run identical, over the closed global self reference `x=G;
// g(){ declare -gn x=x; LINE; echo "in $?"; }; g` and over the two-name cycle
// `declare -n x=y y=x; g(){ LINE; echo "in $?"; }; g`. B is the builtin's
// circular warning and C the shell's.
func TestALocalOverTheShellsOwnCycleSaysWhatItsValueDecides(t *testing.T) {
	t.Parallel()
	const (
		c      = "X: line 1: warning: x: circular name reference\n"
		arr    = "X: line 1: local: x: reference variable cannot be an array\nin 1\n"
		noName = "X: line 1: local: `1': invalid variable name for name reference\nin 1\n"
	)
	b := func(builtin string) string {
		return "X: line 1: " + builtin + ": warning: x: circular name reference\n"
	}
	rows := []struct{ name, line, want string }{
		{"a valueless reference letter", `declare -n x`, c + c + c + "in 0\n"},
		{"the same under local", `local -n x`, c + c + c + "in 0\n"},
		{"the same under typeset", `typeset -n x`, c + c + c + "in 0\n"},
		{"the same beside another letter", `declare -nx x`, c + c + c + "in 0\n"},
		{"only the first local", `local -n x; local -n x`, c + c + c + "in 0\n"},
		{"another valueless letter", `declare -x x`, c + c + "in 0\n"},
		{"a value that names another", `local -n x=c`, c + c + "in 0\n"},
		{"the local's own name", `local -n x=x`, b("local") + c + c + c + "in 0\n"},
		{"the same under declare", `declare -n x=x`, b("declare") + c + c + c + "in 0\n"},
		{"a value that is no name", `local -n x=1`, noName},
		{"the array letter", `local -na x`, c + c + arr},
		{"the array letter and its own name", `local -na x=x`, b("local") + c + c + arr},
	}
	shapes := []struct{ name, decl, prefix string }{
		{"self", `x=G; g(){ declare -gn x=x; `, b("declare") + c},
		{"cycle", `declare -n x=y y=x; g(){ `, ""},
	}
	for _, sh := range shapes {
		for _, row := range rows {
			t.Run(sh.name+"/"+row.name, func(t *testing.T) {
				t.Parallel()
				src := sh.decl + row.line + `; echo "in $?"; }; g`
				var both bytes.Buffer
				code := driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src, "X"})
				if want := sh.prefix + row.want; both.String() != want || code != 0 {
					t.Errorf("%s\n%q at %d, want %q at 0", src, both.String(), code, want)
				}
			})
		}
	}
}
