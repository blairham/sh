// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"io"
	"strings"
)

// holdTheTerminal takes the terminal for -k, and before the byte source is
// built so that -t still bounds it — measured, `read -k -t 1` inside a widget
// waits a second for a keystroke and reports 1 when none comes. A source -u or
// -p already named is left alone: it may not be a terminal, and `read -k 2 -u
// 3 v` on a file reads two bytes of the file.
//
// It hands back what puts the terminal back, for biRead to defer, and the
// status to return where there is no terminal to take.
func (c *readCall) holdTheTerminal() (restore func(), code int, stop bool) {
	explicit := io.Reader(nil)
	if _, uNamed := c.optArg['u']; uNamed || c.coprocSource >= 0 {
		explicit = c.in
	}
	src, restore, held := c.r.readKeySource(explicit)
	if !held {
		return restore, c.r.readNoTerminal(), true
	}
	c.in = src
	return restore, 0, false
}

// chooseTheSource settles what stands in for the stream: the editor buffer
// stack for -z, nothing at all for a number a `-n` read stuck, or a stream at
// its end for a pipe `exec` opened. It reports the status to return where
// asking ends the builtin.
func (c *readCall) chooseTheSource() (int, bool) {
	r := c.r
	// `-z` does not read the shell's input at all: it takes one entry off the
	// editor buffer stack and reads *that*, leaving the stream for the next
	// reader. So the substitution is of the **source** and nothing else —
	// every rule below is the one an ordinary `read` follows, which is what
	// the measurement says: the entry is split on IFS, the last name takes its
	// remainder, `-r` decides the escapes, and `-E` echoes the values.
	//
	// An empty stack is a source at end of input, which is the measured answer
	// rather than a special case: `read -z l` with nothing pushed leaves `l`
	// cleared and *present* at status 1 — exactly what a plain `read` at end
	// of input does. See interp/editorbuffer.go.
	//
	// It rides the letter rather than an axis for the reason `-q` beside it
	// does: no other shell in the panel has a `read -z` at all. Measured
	// 2026-09-28 — `invalid option` on bash 5.3.20, `unknown option` on
	// ksh93u+, `Illegal option -z` on dash, each at 2 (#4966).
	c.buffered = strings.Contains(c.opts, "z")
	if c.buffered {
		entry, popped := r.popEditorBuffer()
		text := ""
		if popped {
			// The delimiter the rest of this builtin is looking for. An entry
			// never carries one of its own — measured, `print -z` joins its
			// operands with a space and adds no terminator — so the newline
			// is what turns a popped entry into a record.
			text = entry + "\n"
		}
		c.in = strings.NewReader(text)
	}
	// A number a `-n` read found at its end, in the dialect where that sticks,
	// reads as an empty record without a byte being asked for; and in the
	// dialect that finds a pipe `exec` opened at its end under a count, the
	// stream is read as though it had ended once it has something to read
	// (#7179). See countedreadend.go. Neither is about `-p`, `-k` or `-z`.
	if c.coprocSource >= 0 || c.readsKeys || c.buffered {
		return 0, false
	}
	c.stuck = r.readIsStuck(c.readFd, c.stream)
	if c.stuck || c.count <= 0 || c.exact || !r.execFds[c.readFd] {
		return 0, false
	}
	if f, finds := countedReadFindsItsEnd(c.in); finds {
		if r.ask(r.sem().ReadCountOfAPipeExecOpenedFindsItsEnd,
			"a `read -n` of a pipe `exec` opened finding it at its end") {
			c.in = streamAtItsEnd{ctx: c.ctx, f: f}
		}
		if r.unspecified {
			return 2, true
		}
	}
	return 0, false
}

// boundTheWait wraps next, the byte source over the stream, in what bounds
// the wait for it: the deadline, or a trapped signal that gives the read up
// or stops it to run its handler. It hands back the source to read, what
// stops the wait, for biRead to defer, and the status to return where the
// builtin ends here.
func (c *readCall) boundTheWait(next func() (byte, int)) (func() (byte, int), func(), int, bool) {
	r := c.r
	// A regular file read in the dialect that holds what it read of one in
	// blocks, where a counted read that stopped on its count left a NUL in the
	// place of a newline (#7216). See countedreadnul.go.
	if c.coprocSource < 0 && !c.readsKeys && !c.buffered && !c.stuck {
		c.inBlocks = r.holdRead(c.in, c.timed)
	}
	// What a trapped signal that gives this read up looks at, in the dialect
	// that gives one up: the number the stream was named by and whether the
	// read counts. See Semantics.ReadAbandonedWhen. The signal itself is
	// cleared first, since only this read's may be reported.
	r.readAbandonedBy = 0
	readsFrom := c.readFd
	if c.coprocSource >= 0 {
		readsFrom = c.coprocSource
	}
	switch {
	case c.timed && c.timeout == 0:
		src, code, stop := c.readAtNoTimeAtAll(next)
		return src, nil, code, stop
	case c.timed:
		return c.readByTheDeadline(next, readsFrom)
	}
	// The read that never returns, which is the one a coprocess makes by
	// construction.
	r.settleBackgroundJobBeforeABlockingRead(c.in)
	// Or one a trapped signal gives up, in the dialect that does, or stops to
	// run its handler in the middle of, in the dialect that does that. See
	// Semantics.ReadIsAbandonedByATrappedSignal and Semantics.ReadHandlersRun.
	if watch, ok := r.readWatchFor(c.ctx, c.in, readsFrom, c.count >= 0, c.exact); ok && !c.buffered {
		src, stop := r.trapInterruptibleByteSource(c.in, watch)
		return src, stop, 0, false
	}
	return next, nil, 0, false
}

// readAtNoTimeAtAll is boundTheWait for `-t 0`. A timeout of zero is a
// question about the stream rather than a deadline that has already passed,
// and the panel answers it three ways — see ReadZeroTimeoutStyle.
func (c *readCall) readAtNoTimeAtAll(next func() (byte, int)) (func() (byte, int), int, bool) {
	r := c.r
	if src, reads := r.zeroTimeoutSource(c.in); reads {
		return src, 0, false
	}
	if r.sem().ReadZeroTimeout != ReadZeroTimeoutPolls {
		r.diagf("%s\n", r.unanswered("what `read -t 0` asks of the stream"))
		r.status = 2
		r.unspecified = true
		return next, 2, true
	}
	// The status is the whole answer: nothing is read and no name is touched,
	// in either direction.
	if inputWaiting(c.in) {
		return next, 0, true
	}
	return next, 1, true
}

// readByTheDeadline is boundTheWait for a deadline. A deadline bounds the wait
// but does not remove it, and a shell that started this job is blocked for the
// whole of it.
func (c *readCall) readByTheDeadline(
	next func() (byte, int),
	readsFrom int,
) (func() (byte, int), func(), int, bool) {
	r := c.r
	r.settleBackgroundJobBeforeABlockingRead(c.in)
	whole := !r.ask(r.sem().ReadTimeoutBoundsReadability,
		"`read -t` bounding the wait for the first byte rather than the whole read")
	if r.unspecified {
		return next, nil, 2, true
	}
	// A regular file never makes a reader wait, so no deadline can pass while
	// one is read and the block source above is already the answer. Handing it
	// to the timed machinery instead read it a byte per system call, each byte
	// a round trip to a goroutine: about 20 µs a line, against nothing for the
	// same `read` without `-t`. F-Sy-H reads its theme files with `read -r -t
	// 1`, three of them at every interactive start (#6363).
	if _, regular := rewindableFile(c.in); regular {
		return next, nil, 0, false
	}
	// A descriptor — standard input, a pipe, a `-u` number, the terminal `read
	// -k` holds — is asked whether a byte is there before one is read, so no
	// read is left in flight when the deadline passes to take a byte the next
	// reader was owed (#7021). See pollingDeadlineSource. Only a stream that
	// is not a descriptor keeps the reader goroutine.
	//
	// A trapped signal still gives it up, in the dialects that give one up
	// (#7027), and in the others may still end its wait for the first byte as
	// the deadline would (#7032), or stop it to run its handler (#7031).
	watch := r.timedReadWatchFor(c.ctx, c.in, readsFrom, c.count >= 0, c.exact)
	if polled, can := polledTimedSource(c.ctx, c.in, c.timeout, whole, watch); can {
		return polled, nil, 0, false
	}
	src, stop := r.timedByteSource(c.ctx, c.in, c.timeout, whole)
	return src, stop, 0, false
}

// readTheSegment reads the record from next — or hands -q and -k their keys —
// and settles what the read leaves behind it: the bytes given back to the
// stream, a NUL that ends a counted value, the kept bytes still owed, a
// handler that left the shell, and a count that stuck the number at its end.
// giveBack is lineByteSource's, run as soon as the segment is read. It
// reports the status to return where the builtin ends here.
func (c *readCall) readTheSegment(next func() (byte, int), giveBack func()) (int, bool) {
	r := c.r
	next = c.inBlocks.source(next)
	// What a `-N` read a trapped signal gave up had taken from this number, in
	// the dialect that keeps it, is read ahead of the stream (#7177). See
	// Runner.keptRead.
	var kept *keptFirst
	if c.coprocSource < 0 && !c.readsKeys && !c.buffered && !c.stuck {
		if held := r.keptRead(c.readFd, c.stream); held != "" {
			kept = &keptFirst{kept: held, next: next}
			next = kept.read
		}
	}
	if c.query {
		return r.readQueryInto(next, c.keys, r.readKeyTarget(c.array, c.named, c.args)), true
	}
	if c.readsKeys {
		return r.readKeysInto(next, c.keys, r.readKeyTarget(c.array, c.named, c.args)), true
	}
	if c.delim != 0 {
		// A NUL that is not the delimiter is a byte of the record, and what
		// the dialect does with one is asked as it arrives. See
		// Runner.readDropsNul.
		next = r.readNulFilter(next, c.count >= 0)
	}
	c.end = endDelim
	if !c.stuck {
		c.text, c.lits, c.end = readSegment(next, c.raw, c.delim, c.wideDelim, c.count, c.exact,
			r.countsTheLocalesCharacters, r.readCharacterWidth)
	}
	giveBack()
	c.inBlocks.finish(c.end == endCount && c.count > 0 && !c.exact)
	// A NUL a counted read took ends its value, in the dialect where it does.
	// See Semantics.CountedReadEndsItsValueAtANul.
	if c.count >= 0 && r.sem().CountedReadEndsItsValueAtANul == Yes {
		c.text, c.lits = cutAtANul(c.text, c.lits, c.exact)
	}
	// What this read did not take of the kept bytes is still the number's.
	if kept != nil {
		c.left = kept.rest()
		r.keepRead(c.readFd, c.stream, c.left)
	}
	return c.afterTheSegment()
}

// afterTheSegment is readTheSegment's last two questions: whether a handler
// run in the middle of the read ended it, and whether a `-n` read that found
// the end sticks the number it read.
func (c *readCall) afterTheSegment() (int, bool) {
	r := c.r
	if r.unspecified {
		return 2, true
	}
	if r.ctl != controlNone && !r.readLeftByAReturnEndsAsAtTheEnd() {
		// A handler run in the middle of the read left the shell or the
		// function the read is in, and the read ended there with no name
		// touched: measured 2026-10-31, an EXIT trap after `exit 3` in one
		// reads the name as it was in bash, zsh and ksh93, and a `return 5`
		// returns 5 in bash 5.3 and ksh93. The status is the handler's. See
		// Semantics.ReadHandlersRun.
		if r.unspecified {
			return 2, true
		}
		return r.status, true
	}
	// A `-n` read that found the end before its first character, which one
	// dialect remembers against the number it read. Not one a trapped signal
	// gave up: that is not the end of anything. See
	// Semantics.ReadCountAtTheEndSticksTheDescriptor.
	if c.end == endEOF && c.text == "" && c.count > 0 && !c.exact && r.readAbandonedBy == 0 &&
		c.coprocSource < 0 && !c.readsKeys && !c.buffered {
		if r.ask(r.sem().ReadCountAtTheEndSticksTheDescriptor,
			"a `read -n` that found the end sticking the descriptor it read") {
			r.stickRead(c.readFd, c.stream)
		}
		if r.unspecified {
			return 2, true
		}
	}
	return 0, false
}
