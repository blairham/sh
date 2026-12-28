// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"testing"

	"github.com/blairham/sh/dialect/ksh"
	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/syntax"
)

// `command` in front of a declaration utility keeps the utility's array and
// compound operands here, where bash 5.3 refuses the `(` and zsh 5.9.3 reads
// a glob qualifier. Measured 2026-12-28 on ksh93u+, five runs each from `-c`
// and from script files (#8054):
//
//	command typeset c=(a=1); echo ${c.a}          1
//	command command typeset c=(1 2); echo ${c[1]} 2
//	command readonly c=(1 2); echo ${c[1]}        2
//	'command' typeset c=(a=1); echo ${c.a}        1
//	command -p typeset c=(a=1)                    `(' unexpected, status 3
//	builtin typeset c=(a=1)                       `(' unexpected, status 3
//
// And behind `command`, a redirection that fails does not end the script:
// `command typeset c=(a=1) >/nonexistent/x; echo st=$?` prints st=1.
func TestADeclarationBehindCommandKeepsItsCompoundOperand(t *testing.T) {
	d := ksh.Dialect()
	if !d.DeclarationThroughCommand {
		t.Fatal("DeclarationThroughCommand is off, want it on")
	}
	for _, tc := range []struct{ src, want string }{
		{"command typeset c=(a=1); echo \"${c.a}\"", "1\n"},
		{"command command typeset c=(1 2); echo \"${c[1]}\"", "2\n"},
		{"command readonly c=(1 2); echo \"${c[1]}\"", "2\n"},
		{"'command' typeset c=(a=1); echo \"${c.a}\"", "1\n"},
		{"command typeset c=(a=1); typeset -p c", "typeset -C c=(a=1)\n"},
		{"command typeset c=(a=1) 2>/dev/null >/nonexistent/x; echo \"st=$?\"", "st=1\n"},
	} {
		out, _, err := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, tc.src)
		if err != nil || out != tc.want {
			t.Errorf("%q: out = %q, err = %v, want %q", tc.src, out, err, tc.want)
		}
	}
	for _, src := range []string{
		"command -p typeset c=(a=1)",
		"builtin typeset c=(a=1)",
	} {
		if _, err := syntax.Parse(src, d); err == nil {
			t.Errorf("%q parsed, want the `(` refused", src)
		}
	}
}
