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

// catchAStoreRefusalInArithCommandText takes back the give-up a refused store
// made by `${name=word}` or `${name:=word}` raised while the text of `(( ))`
// expanded, so the construct fails on its own terms instead. Called only where
// Semantics.FailedExpansionEscapesAnArithmeticCommand has answered No: the
// failure is the construct's, and a refused store is a failure like any other
// there, not the end of the shell it is as a simple command's word.
//
// Measured 2026-12-25 on zsh 5.9.3 under `-c`, `readonly a` first (#7192):
//
//	(( b = 15 + ${a[1]:=x}0 )); echo "st=$?"   the refusal, st=2
//	(( a[${a[1]:=x}]=5 )); echo "st=$?"        the refusal, st=2
//	(( b = $(( ${a[1]:=x} )) )); echo "st=$?"  the refusal, st=2
//	f() { (( b = ${a[1]:=x} )); echo in; }; f  the refusal, in
//	echo ${a[1]:=x}; echo next                 the refusal, ends at 1
//	echo $(( ${a[1]:=x} )); echo next          the refusal, ends at 1
//	[[ ${a[1]:=x} = y ]]; echo next            the refusal, ends at 1
//	(( b = ${x:?boom} )); echo next            `x: boom`, ends at 1
//
// So the `(( ))` command decides, holding the refusal fixed, and the kind of
// failure decides, holding the command fixed: `${x:?}` ends the shell from
// inside the text too, and is left alone here because it is no store refusal.
//
// A store refused inside a `$(( ))` nested in the text is the same failed
// expansion there, given up through the refusal's own fatal path rather than
// through `${name:=word}`'s, so storingInArithCommandText marks it as a store
// made through an expansion for the length of the text (#7642).
func (r *Runner) catchAStoreRefusalInArithCommandText() {
	if !r.storeRefusalGaveUp || !r.givingUpAlready() || r.abandon != abandonError {
		return
	}
	r.storeRefusalGaveUp = false
	r.ctl = controlNone
}

// storingInArithCommandText marks every store the text of `(( ))` makes while
// it expands — `$((r=5))` in `(( b = $((r=5)) ))` as well as `${a[1]:=x}` — as
// one made through an expansion, so a refusal it meets is the give-up
// catchAStoreRefusalInArithCommandText takes back. It returns the undo.
//
// Only where Semantics.FailedExpansionEscapesAnArithmeticCommand is No, the
// one column that takes the give-up back: read rather than asked, because
// the mark changes nothing until a store is refused, and the catch asks it
// there. Elsewhere a refused `$(( ))` store is not `${name:=word}`'s: bash
// 5.3.20 leaves `next=1` behind `readonly r=1; (( b = $((r=5)) ))` in a script
// file, where `${a[1]:=x}` in the same place settles at 2.
//
// Measured 2026-12-25 on zsh 5.9.3, `readonly r=1` first, `-c` and a script
// file alike:
//
//	(( b = $((r=5)) )); echo "same $?"            the refusal, same 2
//	(( x[$((r=5))] )); echo "same $?"             the refusal, same 2
//	(( b = $(( $((r=5)) + 1 )) )); echo "same $?" the refusal, same 2
//	f() { (( b = $((r=5)) )); echo "in $?"; }; f  the refusal, in 2
//	(( b = $((r=5)) )) || echo caught             the refusal, caught
//	echo $((r=5)); echo next                      the refusal, ends at 1
//	for (( i = $((r=5)); i<1; i++ )); do :; done  the refusal, ends at 1
//	[[ $((r=5)) = 1 ]]                            the refusal, ends at 1
//
// So the `(( ))` command decides, holding the refused store fixed: the same
// `$((r=5))` in a simple command's word, a `for (( ))` header or `[[ ]]` ends
// the shell (#7642).
func (r *Runner) storingInArithCommandText() (undo func()) {
	if r.sem().FailedExpansionEscapesAnArithmeticCommand != No || r.storingThroughExpansion {
		return func() {}
	}
	r.storingThroughExpansion = true
	return func() { r.storingThroughExpansion = false }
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
	case storeGiveUpReaderRoute:
		return r.Route == RouteScriptFile || r.Route == RouteStandardInput
	case storeGiveUpReaderSettles:
		return true
	}
	return false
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
