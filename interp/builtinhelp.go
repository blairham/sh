// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "context"

// `--help` given to a builtin.
//
// It matters far more than its shape suggests, because on one platform
// fifteen commands in /usr/bin are the same three-word stub around `builtin`,
// so `/usr/bin/alias --help` is a shell builtin call and is the commonest way
// a person or a script pokes at one. Every disagreement the real-script run
// sweep found was this.
//
// It is a *diagnostic* question rather than a semantic one: whether the option
// exists at all differs by shell, and where it exists the answer is text the
// shell prints. So it is answered by Diagnostics.BuiltinHelp, and a dialect
// with no entry for a name refuses `--help` as the option nobody has, which
// is what it already did.

// helpOption is the word, exactly. An abbreviation is not it and neither is
// `--help=x`: measured, both are refused as bad options rather than answered.
const helpOption = "--help"

// builtinHelpAnswer answers `--help` for a builtin, reporting whether there
// was an answer to give.
//
// The answer goes to standard output. That is the whole reason this is not
// routed through the refusal path it sits next to: a script that runs
// `alias --help` and keeps the output gets the text, and one that keeps only
// standard error gets nothing.
func (r *Runner) builtinHelpAnswer(name string) (int, bool) {
	help := r.diag().BuiltinHelp[name]
	if help == "" {
		return 0, false
	}
	r.printf("%s\n", help)
	return orDefault(r.diag().BuiltinHelpStatus, 2), true
}

// versionOption is the word a builtin answers with its own version line, in
// the dialect that has one. See Diagnostics.BuiltinVersion.
const versionOption = "--version"

// builtinVersionAnswer answers `--version` for a builtin, reporting whether
// there was an answer to give. Standard error, unlike `--help`: measured on
// ksh93u+ 2012-08-01, `umask --version 2>/dev/null` writes nothing.
func (r *Runner) builtinVersionAnswer(name string) (int, bool) {
	line := r.diag().BuiltinVersion[name]
	if line == "" {
		return 0, false
	}
	r.errf("%s\n", line)
	return orDefault(r.diag().BuiltinHelpStatus, 2), true
}

// callBuiltin runs one, answering `--help` written as its first word first.
//
// The first word rather than anywhere, because that is all this can know:
// `--help` standing where an option stands is the parser's question, and the
// parser is the only thing that knows a letter took the next word as its
// argument. builtinOptionsArg answers it there for every builtin that reads
// its options through it; this covers the rest — `exit`, `shift`, `local`,
// `kill` and the other builtins with no option region at all — and covers the
// shape every caller in the wild writes.
//
// It is also the one place all three dispatch routes meet, which is why the
// fold of a failed write moved in here with it: the outer dispatch, `command`
// and `builtin` all did the same three lines, and a fourth route would have
// been a fourth copy to forget.
func (r *Runner) callBuiltin(ctx context.Context, name string, fn Builtin, args []string) int {
	if len(args) > 0 && args[0] == helpOption {
		if status, ok := r.builtinHelpAnswer(name); ok {
			return status
		}
	}
	if len(args) > 0 && args[0] == versionOption {
		if status, ok := r.builtinVersionAnswer(name); ok {
			return status
		}
	}
	r.writeFailed, r.writePipeCopies = nil, 0
	r.heldOutputEndedInANewline = false
	refused := r.refusedInACommand
	r.refusedInACommand = false
	var hold builtinHold
	if _, nested := r.Stdout.(*heldOutput); nested || !writesNoOutput(name) {
		hold = r.holdBuiltinOutput()
	}
	status := fn(r, ctx, args)
	r.endBuiltinHold(hold)
	status = r.builtinWriteStatus(ctx, name, status)
	if r.refusedInACommand && status == 0 {
		// A write this builtin made was refused, which fails the builtin
		// whatever it went on to do — see Runner.refuseReadonlyInACommand.
		status = 1
	}
	r.refusedInACommand = refused
	return status
}

// writesNoOutput names the builtins that never write to their standard
// output — a test and the three that only set a status — so that holding
// what they write until they return holds nothing. The hold was an
// allocation on every `[ … ]` in the dialects that hold (#6496). Their
// `--help` and `--version` are answered above, before any hold. One inside
// another's hold still takes it, since ending a nested hold is what lets the
// outer one's text through.
func writesNoOutput(name string) bool {
	switch name {
	case "[", "test", ":", "true", "false":
		return true
	}
	return false
}
