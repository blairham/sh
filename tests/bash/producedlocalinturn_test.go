// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// A literal operand over a produced array whose local is plain is placed at
// its turn like any other, so the operand behind it on the same line sees the
// local's elements. And a PIPESTATUS local holding an array is written with
// every record, where a scalar local, a valueless `local -a` and a table are
// left alone.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, two to three runs a row, every
// run identical (#7884). See ProducedDeclaration.LocalArrayTakesTheRecord.
func TestALiteralOverAPlainLocalProducerIsSeenInTurn(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{
			"g(){ local DIRSTACK=(x) y=(${DIRSTACK[0]}); declare -p y DIRSTACK; }; g; echo ${#DIRSTACK[@]}",
			"declare -a y=([0]=\"x\")\ndeclare -a DIRSTACK=([0]=\"x\")\n1\n",
		},
		{
			"g(){ local BASH_CMDS=(x) y=(${BASH_CMDS[0]}); declare -p y BASH_CMDS; }; g; declare -p BASH_CMDS",
			"declare -a y=([0]=\"x\")\ndeclare -a BASH_CMDS=([0]=\"x\")\ndeclare -A BASH_CMDS=()\n",
		},
		{
			"g(){ local BASH_ALIASES=(x) y=(${BASH_ALIASES[0]}); declare -p y; }; g; declare -p BASH_ALIASES",
			"declare -a y=([0]=\"x\")\ndeclare -A BASH_ALIASES=()\n",
		},
		{
			"g(){ local -A BASH_CMDS=([k]=v) y=(${BASH_CMDS[k]}); declare -p y BASH_CMDS; }; g",
			"declare -A y=([v]=\"\" )\ndeclare -A BASH_CMDS=([k]=\"v\" )\n",
		},
		{
			"g(){ local -a DIRSTACK=(a b) z=(${#DIRSTACK[@]}); declare -p z; }; g",
			"declare -a z=([0]=\"2\")\n",
		},
		{
			`f(){ local PIPESTATUS=(x) y=(${PIPESTATUS[0]}); declare -p y PIPESTATUS; }; f; echo "${PIPESTATUS[@]}"`,
			"declare -a y=([0]=\"x\")\ndeclare -a PIPESTATUS=([0]=\"0\")\n0\n",
		},
		// The record written into an array local.
		{"f(){ local PIPESTATUS=(x); false; declare -p PIPESTATUS; }; f", "declare -a PIPESTATUS=([0]=\"1\")\n"},
		{"f(){ local PIPESTATUS=(); true | false; declare -p PIPESTATUS; }; f", "declare -a PIPESTATUS=([0]=\"0\" [1]=\"1\")\n"},
		{"f(){ local PIPESTATUS=([5]=x); true | false; declare -p PIPESTATUS; }; f", "declare -a PIPESTATUS=([1]=\"1\" [5]=\"0\")\n"},
		{"f(){ local -i PIPESTATUS=(x); true | false; declare -p PIPESTATUS; }; f", "declare -ai PIPESTATUS=([0]=\"0\" [1]=\"1\")\n"},
		{
			"f(){ local PIPESTATUS=(x); g; declare -p PIPESTATUS; }; g(){ true | false | true; }; f",
			"declare -a PIPESTATUS=([0]=\"0\")\n",
		},
		// And not into anything else.
		{"f(){ local -a PIPESTATUS; true | false; declare -p PIPESTATUS; }; f", "declare -a PIPESTATUS\n"},
		{"f(){ local PIPESTATUS=7; true | false; declare -p PIPESTATUS; }; f", "declare -- PIPESTATUS=\"7\"\n"},
		{"f(){ local -A PIPESTATUS=([k]=v); true | false; declare -p PIPESTATUS; }; f", "declare -A PIPESTATUS=([k]=\"v\" )\n"},
		{`f(){ local PIPESTATUS=(x); }; f; true | false; echo "${PIPESTATUS[@]}"`, "0 1\n"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			if got, _ := answersRun(t, tc.src); got != tc.want {
				t.Errorf("%s\n= %q\nwant %q", tc.src, got, tc.want)
			}
		})
	}
}
