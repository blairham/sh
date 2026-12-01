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
// A pipeline element and a background job are boundaries too, at 2 from a
// file and at 1 under `-c`, and are not settled here yet (#7478).
func (r *Runner) settleAnExpansionStoreGiveUp(here bool) {
	if !r.storeRefusalGaveUp {
		return
	}
	r.storeRefusalGaveUp = false
	if here && r.sem().ExpansionStoreRefusalGivesUpAtTwo == Yes {
		r.status = 2
	}
}
