// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// abandonTheCommand is the one door to controlAbandon: the command being run
// is given up, the rest of the *input line* goes with it, and the shell picks
// up at the next line.
//
// One door rather than the ten assignments it replaces, because every one of
// them had the same bug and it could only be fixed in one place: they wrote
// `r.abandonLine = r.line`, the line the **failing command** was written on,
// and the statement loop skips the statements that share it. Those two lines
// are the same number only when the failure is at the top level, which is
// where every one of the ten was measured. Inside a function body they are
// different, and bash gives up the line that **called** the function rather
// than the line inside it (#3503).
//
// The status is the caller's to set. Some of these refusals carry the
// dialect's fatal status and some carry a 1 of their own, and which is which
// is measured per site; this sets the control flow alone.
func (r *Runner) abandonTheCommand() {
	r.ctl, r.abandonLine = controlAbandon, r.giveUpLine()
	r.abandonPassesBorrowedText = false
	r.takeAStoreRefusal()
}

// giveUpPastBorrowedText is abandonTheCommand for the give-ups that do not
// stop at an `eval` or a `.`: the line given up is the one the shell itself
// is reading, however deep in borrowed text the failure was.
//
// Measured 2026-10-15 on bash 5.3.20 and 3.2.57 from a script file, each
// followed by `echo same` on its line and `echo next $?` on the next:
//
//	a=(1); eval "echo \${a[1+]}; echo in"            the complaint, `next 1`
//	a=(1); . ./d.sh, d.sh `echo ${a[1+]}` + 2nd line  the same, line 2 unread
//	typeset -i n; eval "n=1+<newline>echo in2"        the same
//	f() { eval "n=1+"; echo f; }; f                   the same
//	eval "echo \$((1/0)); echo in"                   `same`, `next 0`: stops
//	readonly r=1; eval 'r=2<newline>echo inner'       `inner`: stops
//
// so a bracketed subscript and a typed value are the two that pass, and the
// last two rows are the controls for the ones that do not (#6631).
func (r *Runner) giveUpPastBorrowedText() {
	r.abandonTheCommand()
	r.abandonPassesBorrowedText = true
}

// giveUpLine is how much of the input a give-up takes with it: the last line
// of the top-level statement the shell is currently running.
//
// Not r.line, which is the line of whatever failed. Measured 2026-09-17,
// `env -i PATH=/usr/bin:/bin LC_ALL=C`, script files, one shape per row, with
// `unset 'a[b c]'` as the failure and `; echo "same=$?"` behind the *caller*:
//
//	                                        bash 5.3  bash 3.2  here before
//	unset …; echo same                      no same   no same   no same
//	f(){ unset …; }; f; echo same           no same   no same   same=1
//	f(){ unset …; }; echo pre; f; echo same no same   no same   same=1
//	if true; then f; fi; echo same          no same   no same   same=1
//	g(){ unset …; }; f(){ g; }; f; echo s.  no same   no same   same=1
//	( f; echo insub ); echo same            same=1    same=1    same=1
//
// The same six rows with a reassignment to a readonly name and with
// `echo "$((1/0))"` in place of the `unset` answer identically, so this is
// the give-up mechanism and not one site's mistake.
//
// The complaint's own location is **not** this line: bash writes `line 3` for
// a failure three lines inside a function body while giving up the line 6 the
// call was on, so r.line stays what the diagnostic reports and only the
// give-up moves.
//
// A subshell is the row that does not move, and it needs nothing here: the
// parentheses run in a copy of this runner, so the give-up ends the copy and
// the parent never sees it. A function body is the case this exists for,
// because it runs in *this* runner with no statement loop of its own.
//
// Borrowed text — an `eval` or a `.` — has a loop of its own and is a file as
// far as giving up a line goes, which was already measured and already right:
// see the loop in interp/source.go, which sets this field for its own
// statements and puts the caller's back afterwards.
func (r *Runner) giveUpLine() int {
	if r.inputLine != 0 {
		return r.inputLine
	}
	// Nothing is running at input level — a trap body, or a caller driving
	// Runner.stmt directly — so the failing line is the best answer there is,
	// which is what this did everywhere before.
	return r.line
}

// inputLineOf is the last line of one top-level statement, which is the line
// a give-up inside it gives up.
//
// The statement's own `;` counts, and that is not a detail: a statement
// continued with a backslash ends on an earlier line than the `;` that
// separates it from the next one, and the two of them are still one input
// line. Measured — `unset 'a[b c]' \` then `  ; echo "same=$?"` prints no
// `same` in bash 5.3.20 and 3.2.57, where taking only the words' last line
// would have run it. The same holds at the other end for a multi-line
// compound: `if true; then` … `fi; echo "same=$?"` gives the `echo` up too.
func (r *Runner) inputLineOf(st *syntax.Stmt) int {
	line := r.lineOf(st.End())
	if st.Semi.IsValid() {
		if l := r.lineOf(st.Semi); l > line {
			line = l
		}
	}
	return line
}

// giveUpForABadSubscript is abandonTheCommand plus the one rule that a
// give-up over an unevaluable **subscript** carries and no other give-up
// does: a `-c` string is given up whole rather than resumed at its next
// command.
//
// #3494 measured that rule and wrote it at the two builtin-operand sites —
// `unset 'a[b c]'` and the store a `read` or `printf -v` operand walks into.
// It belongs to every subscript, and the sites that expand one never got it,
// so `unset 'a[b c]'` and `a[b c]=v` — the same expression, one builtin apart
// — disagreed under `-c` (#3502).
//
// Measured 2026-09-17, `env -i PATH=/usr/bin:/bin LC_ALL=C`, each program run
// as a script file and as one `-c` string, `a=(1 2 3)` first and
// `echo "next=$?"; echo end` behind the failure on its own lines:
//
//	                        bash 5.3 file  bash 5.3 -c   bash 3.2 -c
//	a[b c]=v                next=1 end 0   nothing, 1    nothing, 1
//	a[b c]+=v               next=1 end 0   nothing, 1    nothing, 1
//	a=([b c]=v)             next=1 end 0   nothing, 1    n/a
//	${a[b c]}               next=1 end 0   nothing, 1    nothing, 1
//	${#a[b c]}              next=1 end 0   nothing, 1    nothing, 1
//	$(( a[b c]++ ))         next=1 end 0   nothing, 1    nothing, 1
//	a[1/0]=v                next=1 end 0   nothing, 1    nothing, 1
//
// **And it is a rule about subscripts and not about failed expansions**,
// which is the half #3502 had the other way round. The same arithmetic that
// ends a `-c` string inside brackets runs the next command outside them, in
// both builds:
//
//	                        bash 5.3 file  bash 5.3 -c
//	echo "$((1/0))"         next=1 end 0   next=1 end 0
//	echo "$((b c))"         next=1 end 0   next=1 end 0
//	echo "${v:b c:2}"       next=1 end 0   next=1 end 0
//	readonly r=1; r=2       next=1 end 0   next=1 end 0
//
// So this is a door of its own rather than a clause in failedExpansion: the
// bracketed spellings come through here and the bare ones do not. The rest of
// the panel cannot be asked — dash, ksh93, zsh and BusyBox ash end the script
// at all of these by both routes, which is what makes the rule the abandoning
// column's own rather than an axis.
//
// The status is the dialect's fatal one, 1 in bash, and not the 127 a failed
// expansion under `-c` carries there: measured, `bash -c 'a=(1 2 3)
// a[b c]=v'` exits 1 where `bash -c 'set -u; echo $NOPE'` exits 127 — see
// Diagnostics.ExpansionFailureStatusFromCommandString for the other half of
// that split.
func (r *Runner) giveUpForABadSubscript() {
	if r.Route == RouteCommandString {
		r.fatalQuiet()
		return
	}
	r.setFatalStatus()
	// controlAbandon rather than controlExit: it unwinds past loops,
	// functions, groups and subshells alike and is consumed at the top-level
	// statement loop, which is precisely the shape measured — past an `eval`
	// and a `.` as well.
	r.giveUpPastBorrowedText()
}

// evaluatingASubscript reports whether the expression being evaluated is a
// subscript's own, inside the brackets of `${x[sub]}`, `x[sub]=v`, a builtin's
// `x[sub]` operand or an element in arithmetic. A store refused there is the
// subscript's failure, which gives a `-c` string up whole, where the same store
// refused outside brackets gives up the line.
//
// Measured 2026-12-25 on bash 5.3.20, `readonly r=1; CASE; echo same` then
// `echo "line2 st=$?"` on the next line (#7193):
//
//	                                -c              script file, stdin
//	echo ${x[r=5]}                  nothing, 1      line2 st=1
//	echo "${x[r=5]:-d}", ${x[r=5]#a} nothing, 1     line2 st=1
//	x[r=5]=1, x[r=5]+=1, x=([r=5]=1) nothing, 1     line2 st=1
//	read/printf -v/declare 'x[r=5]' nothing, 1      line2 st=1
//	[[ -v x[r=5] ]]                 nothing, 1      line2 st=1
//	echo ${x[y[r=5]]}               nothing, 1      line2 st=1
//	echo $(( x[r=5] ))              nothing, 1      line2 st=1
//	(( x[r=5] ))                    nothing, 1      line2 st=1
//	eval 'echo ${x[r=5]}; echo in'  nothing, 1      line2 st=1
//	f() { echo ${x[r=5]}; }; f      nothing, 1      line2 st=1
//	echo $(( r=5 ))                 line2 st=1      line2 st=1
//	echo ${x[$((r=5))]}             line2 st=1      line2 st=1
//	x=(1); echo ${x[@]:r=5}         line2 st=1      line2 st=1
//
// So the brackets decide, holding the store fixed: `$(( r=5 ))` and the same
// `$(( ))` nested inside a subscript are expanded before the subscript is read
// and give up the line, and a substring's offset is not a subscript. That is
// the `-c` reach giveUpForABadSubscript already carries for `${x[1+]}`. bash
// 3.2.57 does not refuse these stores at all, and ksh93 and zsh end the shell
// at the refusal, so only the column whose readonly refusal is not fatal
// arrives here.
func (r *Runner) evaluatingASubscript() bool {
	return r.subscriptEvalDepth > 0 || r.arithSubscriptDepth > 0
}

// GiveUpTheCommandAt is that same give-up for a **registered builtin** whose
// refusal costs the rest of the command rather than the shell, at a status the
// caller measured.
//
// Exported for the reason RefuseBuiltinUsagef is: a dialect's own builtin can
// already write the sentence, and had no way to say what the sentence costs.
// The two are different costs — RefuseBuiltinUsagef ends the script the way a
// usage error ends it, and this gives up the command and lets the next line
// run — so a builtin picks the one it was measured taking.
//
// Measured 2026-09-18 on bash 5.3.20, `history 1 2` as the refusal and
// `; echo a=$?` behind it, in a script file: the rest of the line never runs,
// and `$?` on the **next** line is the status handed in. A function body, an
// `if`, a `for` and a `||` all unwind the same way, and a subshell contains it
// — which is the shape giveUpForABadSubscript already had, so this is that
// door with the status opened up rather than a second mechanism.
//
// The command-string route is the other half and is not the caller's to
// choose: `bash -c 'history 1 2; echo a'` exits **1**, the dialect's fatal
// status, and never reaches the `echo`. So the status handed in is the one a
// *script* leaves behind, and the `-c` answer comes from the axis, exactly as
// it does for a bad subscript.
//
// It answers the status the builtin must **return**, which is the half a
// caller cannot work out for itself: the route decides it, and a builtin that
// returned the number it handed in reported 2 out of a `-c` where the shell
// had already ended at 1. Write it as `return r.GiveUpTheCommandAt(2)`.
func (r *Runner) GiveUpTheCommandAt(status int) int {
	if r.Route == RouteCommandString {
		r.fatalQuiet()
		return r.status
	}
	r.status = status
	r.abandonTheCommand()
	return status
}

// inputUnitLineOf is the last line of the input unit statement i belongs to:
// every statement the reader took in one go, which is a `;`-separated list up
// to the newline that ended it.
//
// Two statements are in one unit when the second begins on the line the first
// *ends* on — which is what "no newline between them" means once a
// backslash-continued command and a multi-line compound are both allowed to
// end past their own first line. Walked forward rather than grouped up front,
// because the loop already has the index and a unit is a handful of statements
// at most.
//
// It is not [Runner.inputLineOf], and the difference is measured: a give-up
// takes the statement's own line and the *reader* had got to the end of the
// unit. See Runner.inputUnitLine.
func (r *Runner) inputUnitLineOf(stmts []*syntax.Stmt, i int) int {
	if i < 0 || i >= len(stmts) {
		return 0
	}
	line := r.inputLineOf(stmts[i])
	for next := i + 1; next < len(stmts); next++ {
		if r.lineOf(stmts[next].Pos()) != r.lineOf(stmts[next-1].End()) {
			break
		}
		if l := r.inputLineOf(stmts[next]); l > line {
			line = l
		}
	}
	return line
}
