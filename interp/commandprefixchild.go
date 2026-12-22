// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"

	"github.com/blairham/sh/syntax"
)

// commandsProgramTakesTheChildsRoute is the program `command` runs and true,
// where the assignment prefix in front of `command <program>` is the program's
// to expand in its child — and the program is then run by the route a bare
// program takes, which is the one that expands the prefix there.
//
// `command` is transparent to the prefix in the two dialects that expand a
// program's prefix in its child: the child the builtin starts is the child
// the prefix is read in. Measured 2026-12-22 from script files under `env -i
// PATH=/usr/bin:/bin`, with `b=(x y z); i=1` first (#6988):
//
//	                                              ksh93u+       zsh 5.9.3   bash 5.3.20
//	y=$((i++)) command /usr/bin/true; echo $i     1             1           2
//	unset j; y=${j:=5} command /usr/bin/true      j empty       j empty     j=5
//	b[1/0]=v command /usr/bin/true; echo after $?  the division, after 1
//	y=$((1/0)) command /usr/bin/true              located as the shell's: `line 2:`
//
// which is exactly what each shell answers without the `command` in front.
// This shell expanded the prefix in itself through the builtin, so `i` went
// to 2, the subscript was never read and the program ran at 0, and a failure
// was located as the builtin's (`[2]:`).
//
// Only the plain spelling is handed over: `command` written, not shadowed by
// a function and not under a `-` modifier, and a program behind it rather
// than a builtin `command` reaches. A readonly name in the prefix stays with
// the builtin too, whose refusal is the one measured through `command`. `-p`
// is handed over with the search it asks for, which is measured the same way
// — `i=1; y=$((i++)) command -p /usr/bin/true; echo $i` is 1 in both — and
// is still scoped to the lookup alone, so the child is handed the caller's
// PATH as the builtin hands it. `-v` and `-V` run
// nothing and stay with the builtin, and so does a restricted shell's
// `command`, which makes refusals of its own. And only where a value could
// change the shell: elsewhere the two shells expand it to the same answer,
// and the builtin's route is the one every other prefixed `command` has
// always taken.
func (r *Runner) commandsProgramTakesTheChildsRoute(
	c *syntax.SimpleCmd,
	argv []string,
) (prog []string, defaultPath, ok bool) {
	if len(c.Assigns) == 0 || len(argv) < 2 || argv[0] != "command" {
		return nil, false, false
	}
	if r.restricted || r.dashPrecommand || !commandWordWasWritten(c) {
		return nil, false, false
	}
	if _, shadowed := r.funcs[r.namespaceFuncLookup("command")]; shadowed {
		return nil, false, false
	}
	if _, ok := r.lookupBuiltin("command"); !ok {
		return nil, false, false
	}
	rest := argv[1:]
	for len(rest) > 0 && len(rest[0]) > 1 && rest[0][0] == '-' {
		if rest[0] == "--" {
			rest = rest[1:]
			break
		}
		if strings.Trim(rest[0][1:], "p") != "" {
			return nil, false, false
		}
		defaultPath = true
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return nil, false, false
	}
	if r.reservedBuiltin(rest[0]) || r.commandReachesTheBuiltin(rest[0]) {
		return nil, false, false
	}
	if len(r.frozenPrefixNames(c.Assigns)) > 0 {
		return nil, false, false
	}
	if r.prefixExpansionShell(c.Assigns) == r {
		return nil, false, false
	}
	return rest, defaultPath, true
}

// commandReachesTheBuiltin is whether `command name` runs this shell's own
// `name` rather than a program: where the name is a builtin, or one the
// prelude presents, and the dialect's `command` reaches one. Where it does not
// — zsh without `posixbuiltins` — `command true` is a program, and its prefix
// is the child's: `i=1; y=$((i++)) command true; echo $i` is 1 in zsh 5.9.3
// and 2 with the option set. See Semantics.CommandReachesABuiltin.
func (r *Runner) commandReachesTheBuiltin(name string) bool {
	_, builtin := r.lookupBuiltin(name)
	if !builtin {
		_, builtin = r.presentedPreludeDecl(name)
	}
	return builtin && r.ask(r.sem().CommandReachesABuiltin, "`command` in front of a builtin running that builtin")
}

// prefixIsTheProgramsOwn reports whether the route that runs this command is
// a program's own, which expands the prefix in the child where the dialect
// does (Runner.prefixExpansionShell): a word no builtin answers for, or
// `command` handing its program over. A walk that writes the prefix's trace
// expands in the same copy, so `set -x` does not change what the shell is
// left holding.
func (r *Runner) prefixIsTheProgramsOwn(c *syntax.SimpleCmd, argv []string, kind prefixCommand) bool {
	if _, _, handedOver := r.commandsProgramTakesTheChildsRoute(c, argv); handedOver {
		return true
	}
	_, aBuiltinRunsIt := r.lookupBuiltin(argv[0])
	return kind.kind == prefixBeforeExternal && !aBuiltinRunsIt
}
