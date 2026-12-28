// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestAnOperatorActsOnTheNameAReferenceYields holds `${!x OP}` on a reference
// aimed at a name: the operator acts on the name as the value, and a
// transformation that describes a name describes the target (#7989).
//
// Measured 2026-12-28 on GNU bash 5.3.20, `-c`, five runs a row with every
// run identical.
func TestAnOperatorActsOnTheNameAReferenceYields(t *testing.T) {
	t.Parallel()
	const x = `export y=v; declare -n x=y; `
	rows := []struct{ name, src, want string }{
		{"a trim", x + `echo "[${!x#y}] [${!x%y}]"`, "[] []\n"},
		{"a replacement", x + `echo "[${!x/y/Q}]"`, "[Q]\n"},
		{"a substring", x + `echo "[${!x:0:1}]"`, "[y]\n"},
		{"a case change", x + `echo "[${!x^^}]"`, "[Y]\n"},
		{"the defaults", x + `echo "[${!x-d}] [${!x:-z}] [${!x=q}] [${!x:?m}]"`, "[y] [y] [y] [y]\n"},
		{"the quoting", x + `echo "[${!x@Q}] [${!x@U}]"`, "['y'] [Y]\n"},
		{"the target's letters", x + `echo "[${!x@a}]"`, "[x]\n"},
		{"the target's statement", x + `echo "[${!x@A}]"`, "[declare -x y='y']\n"},
		{"through a chain", x + `declare -n w=x; echo "[${!w%y}] [${!w@Q}]"`, "[] ['y']\n"},
		// The controls: the bare spelling and the alternative were already
		// the name.
		{"the bare name", x + `echo "[${!x}] [${!x+p}]"`, "[y] [p]\n"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			var both bytes.Buffer
			driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", row.src, "X"})
			if both.String() != row.want {
				t.Errorf("%s\n%q, want %q", row.src, both.String(), row.want)
			}
		})
	}
}
