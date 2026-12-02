// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// takeAStoreRefusal marks the give-up being raised as one a refused store in an
// expansion costs, or as not one, and clears the refusal it took.
func (r *Runner) takeAStoreRefusal() {
	r.storeRefusalGaveUp, r.storeRefusalPending = r.storeRefusalPending, false
}

// settleAnExpansionStoreGiveUp gives the give-up now being caught the status 2
// where it was a refused store made by `${name=word}` or `${name:=word}`, in
// the dialect that settles it there. here says whether the boundary catching it
// is one that does.
//
// Measured 2026-12-01 on bash 5.3.20, `readonly a` then the shape, with `echo
// next=$?` on the following line (#7198):
//
//	                                     script file  standard input  -c
//	: ${a:=x}  (also ${a=x}, ${a[k]:=x}) next=2       next=2          next=1
//	(: ${a:=x}); echo sub=$?             sub=2        sub=2           sub=2
//	(trap 'echo t=$?' EXIT; : ${a:=x})   t=2          -               -
//	x=$(: ${a:=x}); echo cs=$?           cs=1         -               cs=1
//	eval ': ${a:=x}'; echo ev=$?         ev=1         -               -
//	. file holding `: ${a:=x}`           1            -               -
//	readonly a; a=1                      next=1       -               -
//
// So the status is the boundary's and not the refusal's: the refusal says 1,
// as a plain assignment's does, and the input loop of a file or of standard
// input and the end of a `( )` subshell turn it into 2, where a `-c` string,
// a command substitution, `eval` and `.` leave the 1. ksh93u+, zsh 5.9.2,
// dash and BusyBox ash end the script at the refusal, so nothing is settled.
//
// A pipeline element and a background job are boundaries too; see
// settleAForkedStoreGiveUp.
func (r *Runner) settleAnExpansionStoreGiveUp(here bool) {
	if !r.storeRefusalGaveUp {
		return
	}
	r.storeRefusalGaveUp = false
	if here && r.sem().ExpansionStoreRefusalGivesUpAtTwo == Yes {
		r.status = 2
	}
}

// storeGiveUpReader is what reads the text a forked simple command came from,
// as far as a refused store's give-up ending that command goes.
type storeGiveUpReader uint8

const (
	// storeGiveUpReaderRoute is the shell's own input, so the route decides.
	storeGiveUpReaderRoute storeGiveUpReader = iota
	// storeGiveUpReaderSettles is the body of `( )`, which settles at 2
	// whatever the route.
	storeGiveUpReaderSettles
	// storeGiveUpReaderLeaves is a command substitution, `eval` or `.`,
	// which leave the 1.
	storeGiveUpReaderLeaves
)

// readerSettlesAStoreGiveUp says whether the reader of the text being run
// settles a refused store's give-up at 2 where it ends a forked simple
// command.
func (r *Runner) readerSettlesAStoreGiveUp() bool {
	switch r.storeGiveUpReader {
	case storeGiveUpReaderSettles:
		return true
	case storeGiveUpReaderLeaves:
		return false
	}
	return r.Route == RouteScriptFile || r.Route == RouteStandardInput
}

// settleAForkedStoreGiveUp settles a refused store's give-up ending a pipeline
// element or a background job, whose command is cmd.
//
// Measured 2026-12-02 on bash 5.3.20, `readonly a` first, the element's
// status read from PIPESTATUS or `wait $!` (#7478):
//
//	                                      script file  -c
//	: ${a:=x} | cat                       2            1
//	f() { : ${a:=x}; }; f | cat           2            1
//	cat </dev/null | : ${a:=x}            2            1
//	: ${a:=x} & wait $!                   2            1
//	{ : ${a:=x}; } | cat                  2            2
//	if true; then : ${a:=x}; fi | cat     2            2
//	echo in && : ${a:=x} &                2            2
//	(: ${a:=x} | cat; ...)                2            2
//	x=$(: ${a:=x} | cat; ...)             1            1
//	x=$({ : ${a:=x}; } | cat; ...)        2            2
//	eval ': ${a:=x} | cat; ...'           1            1
//	. file holding `: ${a:=x} | cat`      1            1
//
// Standard input reads as the script file does. So a compound command or a
// list settles at 2 wherever it is, and a simple command settles where the
// text it came from is read by a reader that does: the shell's own input
// from a file or standard input, or a `( )`, and not a `-c` string, a
// command substitution, `eval` or `.`.
func (r *Runner) settleAForkedStoreGiveUp(cmd any) {
	if r.ctl != controlAbandon && r.ctl != controlExit {
		return
	}
	r.settleAnExpansionStoreGiveUp(!isOneSimpleCommand(cmd) || r.readerSettlesAStoreGiveUp())
}
