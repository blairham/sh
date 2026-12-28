// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"syscall"

	"github.com/blairham/sh/syntax"
)

// The steps of a redirection list that open no file: a seek, a body the shell
// already holds, and a duplication or close. Each makes one redirection and
// says whether the list stops there, which is applyRedirList returning what it
// has so far; a step that does not stop has made its redirection and the list
// goes on to the next (#7907).

// seek makes `<#` or `>#` on fd, which moves where a descriptor next reads or
// writes.
func (l *redirList) seek(rd *syntax.Redirect, fd int) (stop bool) {
	r := l.r
	if rd.N == nil && rd.Op == syntax.TokLessHash {
		// The reading operator with no number is standard input, exactly as
		// a plain `<` is.
		fd = 0
	}
	if !r.seekRedirect(rd, fd) {
		r.redirErr = true
		return true
	}
	return false
}

// hereDocument makes a here-document or a here-string written on fd, or on
// the descriptor fdVar picks, holding its piece of the list's trace. last says
// no redirection follows it.
func (l *redirList) hereDocument(
	trace *redirTrace, rd *syntax.Redirect, fd int, fdVar string, last bool,
) (stop bool) {
	r := l.r
	body := r.heredocBody(rd)
	if r.redirErr {
		// The body could not be expanded, and the process the redirection
		// was for is where that happened — so the command is what was given
		// up, not the shell. See giveUpTheCommand.
		return true
	}
	trace.hold(r, heredocTracePiece(rd, body), last, true)
	// The descriptor it was written for, which this branch used to throw
	// away: the body went to standard input whatever number stood in front of
	// the operator, so `cat 3<<X` fed the document to the command, `exec
	// 3<<X` left nothing behind, `{v}<<X` allocated nothing, and `cat <<X
	// 3<<Y` read Y. Unanimous across bash 5.3, ksh93, zsh and dash — and a
	// correction rather than an axis, because every column answers all four
	// the same way (#2743).
	//
	// A here-document has a *direction* the operator fixes, so an unwritten
	// number is 0 here where the loop's own default is 1.
	hfd := 0
	if rd.N != nil {
		hfd = fd
	}
	if fdVar == "" {
		l.holds.save(hfd, false)
	}
	// And `{v}<<X` picks a descriptor the same way `{v}<file` does, with the
	// same axis deciding whether it outlives the command.
	persists := false
	if fdVar != "" {
		persists = r.fdVarOutlivesItsCommand()
		if r.unspecified {
			r.redirErr = true
			return true
		}
		hfd = r.nextFreeFd(-1)
		l.holds.took(hfd)
	}
	if r.refuseFdOverLimitFor(fdVar, hfd, "") || r.unspecified {
		r.redirErr = true
		return true
	}
	// The text is put on a real descriptor, which is what lets a child that
	// names the number itself read it. See Runner.heredocReader.
	src, closer := r.heredocReader(body)
	if closer != nil && !persists {
		l.closers = append(l.closers, closer)
	}
	// A body joins the set as an opened file does: `cat <f <<<hi` is the file
	// and then the line, measured, so the source need not be a file to be one
	// of several.
	held := r.eachSource(hfd, src, l.sources)
	if fdVar == "" {
		l.holds.join(hfd, true)
	}
	switch hfd {
	case 0:
		r.Stdin = held
	case 1, 2:
		// The document is readable and the number is not writable, which is
		// what a descriptor opened for reading is. Measured on `echo hi
		// 1<<R`: bash reports `write error: Bad file descriptor`, and ksh93
		// and zsh lose the text in silence — the same two answers they give
		// a stream closed with `>&-`, which is the axis that already decides
		// it.
		w := readOnlyStream{Reader: held}
		if hfd == 1 {
			r.redirectStdout(w)
		} else {
			r.Stderr = w
		}
	default:
		if !persists {
			l.saveFds()
		}
		r.setFd(hfd, held)
		r.redirWrote(hfd)
		if fdVar != "" && !l.storeFdVar(fdVar, hfd, closer, persists, "") {
			r.redirErr = true
			return true
		}
	}
	return false
}

// redirDup is a duplication or close as the list has read it: the descriptor
// it writes, or the `{name}` that picks one; the target word, after the move
// suffix and the coprocess letter have been read off it; the word as it
// expanded; the source a move closes, or -1; and whether the duplication takes
// a coprocess's end away from the letter that reached it.
type redirDup struct {
	fd                int
	fdVar             string
	name, expanded    string
	moveFrom          int
	handOverCoprocEnd bool
}

// duplicate makes `N>&M`, `N<&M` or `N>&-`, op saying which direction the
// list reads it in.
func (l *redirList) duplicate(rd *syntax.Redirect, op syntax.Kind, d redirDup) (stop bool) {
	r := l.r
	fd, fdVar, name, moveFrom := d.fd, d.fdVar, d.name, d.moveFrom
	if !isDescriptorSpec(name) {
		r.refuseDupTarget(rd, name, fdVar, fd)
		return true
	}
	if rd.N == nil && op == syntax.TokLessAmp {
		fd = 0
	}
	if m, err := strconv.Atoi(strings.TrimSuffix(name, "-")); err == nil {
		// Copying a joined stream ends its join. See copiedFrom.
		l.holds.copiedFrom(m)
	}
	if (fdVar == "" && fd == 1) || name == "1" {
		// Standard output replaced or copied: a command substitution's output
		// is needed as a descriptor for either, before the save. See
		// bodyOutput.
		r.needsBodyOutput()
	}
	if fdVar == "" {
		// A close replaces the stream as much as a duplication does, and
		// copies nothing while it does it.
		if name == "-" {
			l.holds.closed(fd)
		} else {
			l.holds.save(fd, true)
		}
		if name != "-" {
			l.holds.join(fd, op == syntax.TokLessAmp)
		}
	}
	if moveFrom >= 0 && (fdVar != "" || moveFrom != fd) {
		// And a move takes its source away for the command as well. See
		// redirHolds.moved.
		l.holds.moved(moveFrom)
	}
	// One dialect will not take a duplication target wider than a single
	// digit, and refuses before it looks at what is open.
	if r.refuseWideDupTarget(name) || r.unspecified {
		r.redirErr = true
		return true
	}
	if fdVar != "" {
		if name == "-" {
			return l.closeThroughName(fdVar)
		}
		// `exec {name}>&2` picks a fresh descriptor aimed where the target
		// aims now, and the name receives its number.
		//
		// The relocating form gives the source's number back before it
		// chooses, so `{v}<&$w-` answers with `$w`'s own number and the move
		// is a rename. The duplicating form chooses first and closes after,
		// so the name gets the next one up.
		fd = r.nextFreeFd(moveFrom)
		l.holds.took(fd)
	}
	// A frozen name, in the dialects that look at it before the duplication —
	// and before the close half of a move. See Runner.fdVarFrozenRefusedFirst.
	if r.fdVarFrozenRefusedFirst(fdVar, "") {
		r.redirErr = true
		return true
	}
	persists := fdVar != "" && r.fdVarOutlivesItsCommand()
	if r.unspecified {
		r.redirErr = true
		return true
	}
	// The number, before the duplication that would use it. There is no file
	// here for a refusal to have created, which is the whole of why this side
	// is checked earlier than the other.
	if r.refuseFdOverLimitFor(fdVar, fd, name) || r.unspecified {
		r.redirErr = true
		return true
	}
	if fd > 2 && !persists {
		l.saveFds()
	}
	// Whether a move's destination was open as the move was made, which bash
	// reads twice: such a move says first that it could not duplicate, and
	// gives its source back when the command ends. See
	// FdMoveDuplicatesThenCloses. A `{name}`'s number is a fresh one, so the
	// question is never asked of it.
	destOpen := moveFrom >= 0 && fdVar == "" && r.streamOpen(fd)
	// And whether a move's source was itself a copy, read before the
	// duplication marks the destination as one: a move takes what its source
	// was with it. See Runner.duplicated.
	movesACopy := moveFrom >= 0 && r.duplicated(moveFrom)
	if err := r.dupFd(
		fd,
		name,
		r.dupTargetText(rd, fd, moveFrom, d.expanded),
		rd.Op != syntax.TokLessAmp,
		l.opened,
	); err != nil {
		// One dialect says first that the descriptor it picked for the name
		// could not be made a copy of the source — and the same of a move
		// onto a number that was open. Only for a source that is a number: a
		// word that is not one is the ambiguous redirect, which no copy was
		// tried for. See Diagnostics.FdVariableDuplicationFailed.
		if _, numeric := atoi(name); numeric && (fdVar != "" || destOpen) {
			if w := r.diag().FdVariableDuplicationFailed; w != "" {
				r.errf("%s%s\n", r.diag().prefixWithoutLine(r.name(), ""),
					fmt.Sprintf(w, r.diag().reasonText(reason(syscall.EBADF))))
			}
		}
		r.diagf("%v\n", err)
		// A duplication that fails is a redirection that failed, and carries
		// the same number as one whose file would not open. It said 1 here
		// whatever the dialect answered, so the one dialect that reports 2
		// reported 2 for `>nodir/f` and 1 for `>&3` — the same event, two
		// numbers, and only the first of them measured.
		r.status = r.redirectFailureStatus()
		r.redirErr = true
		return true
	}
	if d.handOverCoprocEnd {
		r.coprocEndHandedOver(rd.Op)
	}
	// The close half of a move, once the duplication it follows has happened.
	// Never where the two numbers are the same — `5<&5-` relocates a
	// descriptor onto itself, which is a descriptor that is still open, and
	// closing it would be a close the script did not write.
	if moveFrom >= 0 {
		r.markDuplicated(fd, movesACopy)
	}
	if moveFrom >= 0 && moveFrom != fd {
		l.closeMovedSource(moveFrom, r.moveCloseIsForKeeps(fdVar, destOpen))
	}
	r.redirWrote(fd)
	// A duplication opens nothing of its own — the entry is a second name for
	// a file something else holds — so a refused store takes only the name.
	if fdVar != "" && !l.storeFdVar(fdVar, fd, nil, persists, "") {
		r.redirErr = true
		return true
	}
	return false
}

// closeThroughName makes `{name}>&-`, which closes the descriptor the variable
// holds.
func (l *redirList) closeThroughName(fdVar string) (stop bool) {
	r := l.r
	// A frozen name refuses the close outright in two of the columns that
	// have this form, and bash closes it in silence. Asked only when the name
	// *is* frozen, which is the rare case — see
	// Semantics.ReadonlyFdVariableRefusesAClose — so an ordinary close never
	// reaches the axis and a Semantics with no answer here still closes
	// descriptors.
	//
	// Nothing about the close writes the name: a successful `exec {m}>&-`
	// leaves `m` holding the number it held, measured. So this is the
	// attribute refusing an operation rather than an assignment being
	// refused, and it cannot be folded into the store's check above.
	if r.attrHas(fdVar, attrReadonly) &&
		r.ask(r.sem().ReadonlyFdVariableRefusesAClose,
			"a frozen name refusing the close of the descriptor it holds") {
		if w := r.diag().FdVariableReadonlyClose; w != "" {
			r.diagf("%s\n", fmt.Sprintf(w, fdVar))
		}
		r.status = 1
		r.redirErr = true
		return true
	}
	if r.unspecified {
		r.redirErr = true
		return true
	}
	// `exec {name}>&-` closes the descriptor the variable holds. The close is
	// for keeps — this path never joins the save — so the pipe or file behind
	// it really ends, which is what lets a coprocess see its input finish.
	v, okv := r.fdVarValue(fdVar)
	n, okn := atoi(v)
	if !okv || !okn {
		if r.ask(r.sem().FdVariableBadCloseIsAnError,
			"closing through a variable that holds no descriptor") {
			r.diagf("%s\n", Wording(r.diag().FdVariableWithoutADescriptor,
				"%[1]s: ambiguous redirect", fdVar))
			r.status = 1
			r.redirErr = true
			return true
		}
		if r.unspecified {
			r.redirErr = true
			return true
		}
		return false
	}
	if _, open := r.fds[n]; !open && n > 2 &&
		r.ask(r.sem().FdVariableFailedCloseIsReported,
			"a close through a variable naming no open descriptor") {
		// Nothing is behind the number, so the close this line asks for
		// cannot happen. One column says so and the rest are silent — and the
		// *status* is not the question: `exec` is 0 either way and the command
		// this redirection belongs to still runs. See
		// Semantics.FdVariableFailedCloseIsReported.
		//
		// Above the table's own three, which are the named streams rather
		// than entries in it: `v=1; exec {v}<&-` closes standard output for
		// real and says nothing, in the column that speaks here as much as in
		// the others.
		r.diagf("%s\n", Wording(r.diag().FdVariableFailedClose,
			"failed to close file descriptor %[1]d: %[2]s", n, "bad file descriptor"))
	}
	if r.unspecified {
		r.redirErr = true
		return true
	}
	if held, ok := r.fds[n]; ok {
		delete(r.fds, n)
		// Only when this was the last name for it. A duplicate is a second
		// name for one open file, so ending the file because one name went
		// would take the others with it — and the sharpest case is the one a
		// prompt does on every start: `exec {s}>&1` then `exec {s}>&-` left
		// the shell with no stdout at all (#2127).
		if c, ok := held.(io.Closer); ok && !r.fdAliased(held) {
			_ = c.Close()
		}
	}
	r.redirWrote(n)
	r.coprocEndClosedByName(fdVar, n)
	return false
}

// locateOnACompound moves the line rd of the list rs is reported at, and how
// far past it the body of a here-document is, for a list written on a
// compound command, from where the command began to where the dialect
// reports it.
func (r *Runner) locateOnACompound(rd *syntax.Redirect, rs []*syntax.Redirect, bracketed bool, owner redirOwner) {
	switch r.diag().RedirectFailureLine {
	case LineOfRedirect:
		r.line = r.lineOf(rd.Pos())
	case LineBeforeRedirect:
		// One below, and **nought is a number this reaches** rather than a
		// floor to clamp against: the dialect that counts this way writes no
		// line at all where the count lands there. Measured 2026-09-26 over a
		// script file, ksh93u+ 2012-08-01, `env -i PATH=/usr/bin:/bin
		// HOME=<scratch> LC_ALL=C /bin/ksh f.sh` with stdin from /dev/null:
		//
		//	{ echo RAN; } <<END on line 1   f.sh:  1/0 : divide by zero
		//	the same on line 2              f.sh: line 1:  1/0 : divide by zero
		//	( cat ) < nosuch on line 1      f.sh: nosuch: cannot open …
		//	the same on line 2              f.sh: line 1: nosuch: cannot open …
		//
		// So the body's failure and the open's failure agree, and clamping to
		// 1 wrote `line 1` for the first of each pair — a line of the file,
		// and the wrong one. See Runner.locatedWithoutALine (#4710).
		r.line = r.lineOf(rd.Pos()) - 1
		r.locatedWithoutALine = r.line < 1
	}
	// And how far past that the **body** of a here-document on this command
	// is reported, which one column answers with where the reader had got to
	// rather than with where the command began. Only the body moves: a
	// redirection that could not be *opened* is reported at the line above
	// in that column too. Taken as a distance rather than as a line so that
	// the body's own numbering moves with it, and a refusal inside the body
	// and a failure of the body itself cannot disagree. See
	// heredoccommandend.go (#4690, #4712).
	if r.heredocBodyOnAReservedWordCompound(true, bracketed, owner) {
		if end := r.reservedWordCompoundEndLine(rs); end > r.line {
			r.heredocBodyLineShift = end - r.line
		}
	}
}

// coprocLetterTarget is the descriptor a coprocess letter name stands for as
// the target of rd, written on fd, and whether a coprocess was running to
// give one. Where none was, the refusal is reported and the redirection has
// failed.
func (r *Runner) coprocLetterTarget(rd *syntax.Redirect, fd int, name string) (target string, running bool) {
	end, running := r.coprocRedirectEnd(rd.Op)
	if !running {
		// Not an open that failed: the duplication's own refusal, with the
		// word where a number usually stands.
		r.diagf("%v\n", r.errBadFd(-1, Wording(
			r.diag().CoprocessDuplicationTargetName, "%[1]s", name,
		), fd))
		r.status = r.redirectFailureStatus()
		r.redirErr = true
		return name, false
	}
	return itoa(end), true
}

// moveSource reads the move suffix off a duplication's target word name,
// whose digits before the suffix are src: the source a `N<&M-` or `N>&M-`
// closes and the word without its suffix, or -1 and the word as it was where
// the suffix is not the operator. It says whether the list stops.
func (r *Runner) moveSource(rd *syntax.Redirect, src, name string) (moveFrom int, word string, stop bool) {
	moveFrom, word = -1, name
	form := r.fdMove()
	if r.unspecified {
		r.redirErr = true
		return moveFrom, word, true
	}
	if form != FdMoveIsNotAnOperator && r.moveSuffixCounts(rd) {
		// atoi cannot fail: fdMoveSource answered for digits.
		moveFrom, _ = atoi(src)
		word = src
	}
	if r.unspecified {
		r.redirErr = true
		return moveFrom, word, true
	}
	return moveFrom, word, false
}
