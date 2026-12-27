// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// A function's own declaration of one of the shell's produced arrays is
// refused for six names and is an ordinary local for four, and the name
// decides which.
//
// Measured 2026-12-27 on bash 5.3.20 and 3.2.57, `-c`, five runs a row, every
// run identical (#7881). The six — BASH_ARGC, BASH_ARGV, BASH_LINENO,
// BASH_SOURCE, FUNCNAME, GROUPS — refuse under every declaring spelling and
// leave the shell's parameter in view; the four — BASH_ALIASES, BASH_CMDS,
// DIRSTACK, PIPESTATUS — make a local the producer stands aside for, and are
// the shell's again after the return. See ProducedDeclaration.LocalIsRefused
// and LocalIsPlain.
func TestAProducedArrayUnderLocalIsWhatItsNameSays(t *testing.T) {
	const refused = ": variable may not be assigned value\n"
	for _, tc := range []struct{ src, want string }{
		// Refused, and the operand only.
		{
			"f(){ local FUNCNAME; echo $? $FUNCNAME; }; f",
			"sh: line 1: local: FUNCNAME" + refused + "1 f\n",
		},
		{
			"f(){ local BASH_SOURCE=x; echo $?; }; f",
			"sh: line 1: local: BASH_SOURCE" + refused + "1\n",
		},
		{
			"f(){ declare -i BASH_ARGC; echo $?; }; f",
			"sh: line 1: declare: BASH_ARGC" + refused + "1\n",
		},
		{
			"f(){ typeset BASH_ARGV; echo $?; }; f",
			"sh: line 1: typeset: BASH_ARGV" + refused + "1\n",
		},
		{
			"f(){ local -r BASH_LINENO; echo $?; }; f",
			"sh: line 1: local: BASH_LINENO" + refused + "1\n",
		},
		{
			"f(){ local x GROUPS y=3; echo $?; declare -p x y; }; f",
			"sh: line 1: local: GROUPS" + refused + "1\ndeclare -- x\ndeclare -- y=\"3\"\n",
		},
		{
			"f(){ local FUNCNAME[0]=x; echo $? $FUNCNAME; }; f",
			"sh: line 1: local: FUNCNAME" + refused + "1 f\n",
		},
		// A written literal is refused once more, under the function's name.
		{
			"f(){ local GROUPS=(1); echo $?; }; f; echo ${GROUPS[0]+set}",
			"sh: line 1: f: GROUPS" + refused + "sh: line 1: local: GROUPS" + refused + "1\nset\n",
		},
		{
			`f(){ local GROUPS="(1)"; echo $?; }; f`,
			"sh: line 1: local: GROUPS" + refused + "1\n",
		},
		// Not a local declaration, or no longer the shell's.
		{"f(){ declare -g GROUPS; export FUNCNAME; echo $?; }; f", "0\n"},
		{"f(){ declare -p FUNCNAME; }; f", "declare -a FUNCNAME=([0]=\"f\")\n"},
		{"unset FUNCNAME; f(){ local FUNCNAME=x; echo $FUNCNAME; }; f", "x\n"},
		// Plain locals.
		{
			`f(){ local PIPESTATUS=7; false; echo $PIPESTATUS; declare -p PIPESTATUS; }; f; echo "${PIPESTATUS[@]}"`,
			"7\ndeclare -- PIPESTATUS=\"7\"\n0\n",
		},
		{"f(){ local PIPESTATUS; true | false; declare -p PIPESTATUS; }; f", "declare -- PIPESTATUS\n"},
		{
			"f(){ local DIRSTACK; declare -p DIRSTACK; DIRSTACK=(a b c); echo ${#DIRSTACK[@]}; }; f; echo ${#DIRSTACK[@]}",
			"declare -- DIRSTACK\n3\n1\n",
		},
		{"f(){ local BASH_ALIASES; BASH_ALIASES[q]=echo; }; f; alias", ""},
		{
			"f(){ local BASH_CMDS=(x); declare -p BASH_CMDS; }; f; declare -p BASH_CMDS",
			"declare -a BASH_CMDS=([0]=\"x\")\ndeclare -A BASH_CMDS=()\n",
		},
		{"f(){ local BASH_ALIASES=(x); }; f; declare -p BASH_ALIASES", "declare -A BASH_ALIASES=()\n"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			if got, _ := answersRun(t, tc.src); got != tc.want {
				t.Errorf("%s\n= %q\nwant %q", tc.src, got, tc.want)
			}
		})
	}
}
