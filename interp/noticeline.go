// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// One dialect does not locate the notice for a foreground program a signal
// killed at that program's line. It uses a line that the construct around the
// program decides, a mark the shell moves as it goes. A complete command read
// at the top of a script, a sourced file or an `eval`'s text moves the mark to
// the line that command ends on. A function call moves it to the line its body
// opens on, a `for … in`, a `select` and a `case` to their own first line, and
// a `( … )` to the line of its `)` — except for the program the copy would have
// exec'd, whose death is the parentheses' own and is at the parent's mark. Each of those puts the mark back as it ends. An
// `if`, a `while` or `until`, a brace group, an arithmetic `for`, an and-or
// list and a simple command leave it alone. A pipeline's job listing is located
// at the same mark.
//
// Measured 2026-12-25 under `-c`, from a script file and on standard input
// alike, on GNU bash 5.3.20, K being `/bin/sh -c 'kill -USR1 $$'`. The number
// is the line each row writes:
//
//	f() {⏎:⏎K⏎}⏎echo⏎f                          1
//	g() { K; } on line 7, called on line 8     7
//	h()⏎{⏎:; K⏎} on lines 9 to 12              10, the line of `{`
//	f() { :; }⏎g() {⏎:⏎f⏎K⏎}⏎g                  2: the call to f put it back
//	f() {⏎:⏎if :; then⏎K⏎fi⏎}⏎f                 1
//	f() {⏎:⏎while :; do⏎:⏎K⏎break⏎done⏎}⏎f       1, and the same for until
//	f() {⏎for i in 1; do⏎K⏎done⏎K⏎}⏎f          2, then 1
//	f() {⏎:⏎for ((i=0;i<1;i++)); do⏎K⏎done⏎}⏎f  1
//	f() {⏎:⏎case x in⏎x)⏎K⏎esac⏎}⏎f             3
//	f() {⏎:⏎(⏎K⏎:⏎)⏎}⏎f                         6, the line of `)`
//	f() {⏎:⏎{⏎K⏎:⏎}⏎}⏎f                         1
//	f() {⏎:⏎: | K⏎}⏎f                           1, the job listing too
//	f() {⏎:⏎eval ":⏎K"⏎}⏎f                       4, the eval's line and on
//	:⏎for i in 1; do⏎:⏎K⏎done                  2
//	:⏎if :; then⏎:⏎K⏎fi                        5, the line of `fi`
//	:⏎while :; do⏎:⏎K⏎break⏎done               6
//	{ :⏎K⏎:⏎}                                  4
//	K &&⏎:                                     2
//	{ :⏎K⏎:⏎} & wait $!                        4, from the job's body
//
// Here, before, every row wrote the line K itself is on (#7619). A notice a
// `wait` writes is located at the `wait`, which is a command of its own, and
// so is not located at the mark: `f() {⏎:⏎K &⏎:⏎wait $!⏎}⏎f` writes 5 in bash.
// See Diagnostics.KilledNoticeIsLocatedAtTheEnclosingMark.

// marksANoticeLine says this dialect keeps the mark at all.
func (r *Runner) marksANoticeLine() bool {
	return r.diagVector().KilledNoticeIsLocatedAtTheEnclosingMark
}

// markATopLevelStatement moves the mark to the line st ends on, where st is a
// complete command read at the top of the text the shell is reading.
func (r *Runner) markATopLevelStatement(st *syntax.Stmt) {
	if r.noticeNested == 0 && r.marksANoticeLine() {
		r.noticeLine = r.lineOf(st.End())
	}
}

// noticeScope is what a scope found on entry, for leaveANoticeScope to put
// back. A value rather than a returned func, because a scope is entered for
// every compound command and every call, and a closure holding these would be
// an allocation each time (TestConstructAllocations).
type noticeScope struct {
	line, nested int
	kept         bool
}

// leaveANoticeScope puts back what the scope found on entry.
func (r *Runner) leaveANoticeScope(s noticeScope) {
	if s.kept {
		r.noticeLine, r.noticeNested = s.line, s.nested
	}
}

// enterANoticeScope is called as a compound command begins: nothing inside it
// is at the top any more, and the constructs that move the mark move it.
func (r *Runner) enterANoticeScope(c syntax.Command) noticeScope {
	if !r.marksANoticeLine() {
		return noticeScope{}
	}
	s := noticeScope{r.noticeLine, r.noticeNested, true}
	r.noticeNested++
	switch x := c.(type) {
	case *syntax.ForClause, *syntax.CaseClause, *syntax.SelectClause:
		// A `select` is the third: measured, `f() {⏎:⏎select x in a;
		// do⏎K⏎break⏎done <<<1⏎}⏎f` writes 3, and the same loop at the top
		// after a `:` line writes 2.
		r.noticeLine = r.lineOf(x.Pos())
	}
	return s
}

// markAForksOwnLine moves the mark in sub, the copy a `( … )` runs in, to the
// line of its `)`. Only in the copy: the notice for the parentheses dying
// themselves is the parent's, and is located at the parent's mark —
// measured, `f() {⏎:⏎( kill -USR1 $BASHPID )⏎:⏎}⏎f` writes line 1.
//
// The same holds for the program the fork would have exec'd, the list's tail
// (see Runner.recordKilled): the fork *is* that program, so its death is the
// parentheses' own and is located at the parent's mark too — measured, `f()
// {⏎:⏎(⏎:⏎K⏎)⏎}⏎f` writes `( :; K )` at line 1, where `f() {⏎:⏎(⏎K⏎:⏎)⏎}⏎f`
// writes K at line 6.
func (r *Runner) markAForksOwnLine(sub *Runner, c *syntax.Subshell) {
	if r.marksANoticeLine() {
		sub.noticeLine = r.lineOf(c.End())
		sub.parensNoticeLine = r.noticeLine
	}
}

// enterACallsNoticeScope is enterANoticeScope for a function call: the mark is
// the line the body opens on.
func (r *Runner) enterACallsNoticeScope(fn *syntax.FuncDecl) noticeScope {
	if !r.marksANoticeLine() || !fn.HasBody() {
		return noticeScope{}
	}
	s := noticeScope{r.noticeLine, r.noticeNested, true}
	r.noticeNested++
	r.noticeLine = r.lineOf(fn.Body().Pos())
	return s
}

// enterReadText is called as `eval` or `.` begins reading its text: the
// complete commands in it are at the top again.
func (r *Runner) enterReadText() noticeScope {
	if !r.marksANoticeLine() {
		return noticeScope{}
	}
	s := noticeScope{r.noticeLine, r.noticeNested, true}
	r.noticeNested = 0
	return s
}

// atTheNoticeLine puts the runner at the mark while a killed notice is written,
// where this dialect keeps one and something has set it. The returned func puts
// the runner back.
func (r *Runner) atTheNoticeLine() func() {
	return r.atANoticeLine(r.noticeLine)
}

// atAProgramsNoticeLine is atTheNoticeLine for the notice a program's own death
// writes, which is the parent's mark where the program is the one a `( … )`
// copy would have exec'd. Not for a pipeline's job listing: that tail is a job
// the copy runs and lists itself, at its own mark — measured, `f() {⏎:⏎(⏎: |
// K⏎)⏎}⏎f` lists it at line 5, the `)`.
func (r *Runner) atAProgramsNoticeLine() func() {
	if r.parensFork != nil && r.killed == r.parensFork {
		// The parentheses dying as the program they exec'd. See
		// markAForksOwnLine.
		return r.atANoticeLine(r.parensNoticeLine)
	}
	return r.atANoticeLine(r.noticeLine)
}

func (r *Runner) atANoticeLine(mark int) func() {
	if mark == 0 || !r.marksANoticeLine() {
		return func() {}
	}
	line := r.line
	r.line = mark
	return func() { r.line = line }
}
