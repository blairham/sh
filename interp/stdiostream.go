// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"errors"
	"io"
	"syscall"
)

// A builtin whose output goes through a buffered stream, and what a write
// that fails part of the way through that stream looks like from outside.
//
// One dialect's builtins do not write their output; they hand it to a
// buffer of 1024 bytes, piece by piece, and the buffer writes. A write that
// fails — into a pipe nobody reads, or past `ulimit -f` — raises its signal
// each time the buffer *tries*, and the buffer keeps what it could not write
// and tries again at its next chance. So how many times the handler runs, and
// whether the builtin says anything at all, are both decided by the pieces the
// builtin handed over and by how many bytes the destination took before it
// refused. Not by the builtin, not by the signal, and not by whether the text
// ends in a newline, which is what this was keyed on before (#7347), and which
// agrees with the stream on every row that was measured then.
//
// Measured 2026-12-25 on zsh 5.9.3 (macOS), each shell in a process group of
// its own, `trap 'echo c >&2' XFSZ; ulimit -f 1; WRITE > f; echo after=$?`
// with ulimit's 512 bytes as the room, and `{ trap 'echo c >&2' PIPE; sleep
// 0.3; WRITE; echo after=$? >&2; } | true` with none (B is the builtin's
// sentence, S the shell's, which only the pipe row draws):
//
//	WRITE                         past ulimit -f     broken pipe
//	echo -n <1535 x>              c B c   1          c B S c   1  (<1024)
//	echo -n <1536 x>              c       0          c S       0  (1024)
//	echo <1534 x>                 c B c   1          c B S c   1  (<1023)
//	echo <1536 x>                 c c B c 1          c c B S c 1  (1024)
//	echo -n <600 x> <600 x>       c B c   1          c c B S c 1
//	echo -n <2000 x> <2000 x>     c c c B c 1
//	printf %s <4000 x>            c       0          c S       0
//	printf %4000s x               c c B c 1
//	printf %5000s <1000 x>        c c c B c 1
//	printf %5000s <500 x>         c c B c 1
//	printf '%s\n%s\n' <2000 x> x2                    c c c c B S c 1
//
// with `print` answering as `echo` does, and `trap '' XFSZ` or `trap ''
// PIPE` leaving the same sentences and statuses with no handler to run. Every
// row is the stream below: a piece the buffer has no room for is either
// written straight out (a piece of a whole buffer or more, into an empty one)
// or tops the buffer up and writes it; each attempt that writes nothing is
// one signal; the builtin's own flush at its end is one more attempt where
// anything is left, and it is that flush failing — and only that — which
// draws the builtin's sentence and fails the command. What is left is tried
// once more after the builtin returns, which is the last handler, between
// commands. The shell's sentence asks only whether any write failed.
//
// A format's own text goes to the stream a byte at a time, which is why
// `printf "$big"` runs the handler once for every byte past the first 1024 —
// 68978 times for 70000 bytes, as #7529 counted — and a conversion's padding
// goes in pieces of 16 that are abandoned at the first that fails, after
// which the field's text is a piece of its own. bash 5.3, ksh93u+ and dash
// write a failed builtin's output once and run a handler once (#7228,
// #7529). See Semantics.BuiltinOutputGoesThroughAStdioBuffer.

// stdioBufferSize is the size of the modeled stream's buffer.
const stdioBufferSize = 1024

// stdioPadPiece is the size of the pieces a conversion's padding is handed
// to the stream in.
const stdioPadPiece = 16

// streamPiece is n bytes a builtin handed to the stream, in writes of each
// bytes — n where it was one write. abandon says the run stops at its first
// failed write rather than going on with the next, as a conversion's padding
// does.
//
// Or it is words, each a write of its own with a write of sep bytes between
// two, which is how `echo` and `print` hand their operands over: kept as the
// words themselves rather than a piece apiece, so a builtin writing a long
// list pays nothing for it unless the write fails.
type streamPiece struct {
	n, each int
	abandon bool
	words   []string
	sep     int
}

// streamOutcome is what the stream did with a builtin's pieces: how many
// writes it attempted that failed while the builtin ran, the builtin's own
// closing flush included, and whether anything was still left in it after
// that flush.
type streamOutcome struct {
	failed int
	left   bool
}

// stdioOutcome runs pieces through the stream into a destination that takes
// room bytes and refuses everything after them.
func stdioOutcome(pieces []streamPiece, room int) streamOutcome {
	var out streamOutcome
	used := 0
	write := func(m int) int {
		if room <= 0 {
			out.failed++
			return 0
		}
		m = min(m, room)
		room -= m
		return m
	}
	flush := func() bool {
		for used > 0 {
			t := write(used)
			if t == 0 {
				return false
			}
			used -= t
		}
		return true
	}
	put := func(n int) bool {
		for n > 0 {
			switch space := stdioBufferSize - used; {
			case used > 0 && n > space:
				used, n = stdioBufferSize, n-space
				if !flush() {
					return false
				}
			case used == 0 && n >= stdioBufferSize:
				t := write(n / stdioBufferSize * stdioBufferSize)
				if t == 0 {
					return false
				}
				n -= t
			default:
				used, n = used+n, 0
			}
		}
		return true
	}
	for _, p := range pieces {
		if p.words != nil {
			for i, w := range p.words {
				if i > 0 {
					put(p.sep)
				}
				put(len(w))
			}
			continue
		}
		each := p.each
		if each <= 0 {
			each = p.n
		}
		for left := p.n; left > 0; left -= each {
			if !put(min(each, left)) && p.abandon {
				break
			}
		}
	}
	flush()
	out.left = used > 0
	return out
}

// streamPieces is what a builtin's held output was handed, piece by piece,
// and how much of it the destination took: kept on the runner as the hold
// ends, for builtinWriteStatus to run through the stream.
type streamPieces struct {
	pieces   []streamPiece
	accepted int
	known    bool
}

// outcome runs the pieces through the stream for a failed write with err,
// and reports whether it applies: only where the hold kept pieces, and only
// for the two failures that raise a signal.
func (s streamPieces) outcome(err error) (streamOutcome, bool) {
	if !s.known || len(s.pieces) == 0 ||
		!errors.Is(err, syscall.EPIPE) && !errors.Is(err, syscall.EFBIG) {
		return streamOutcome{}, false
	}
	return stdioOutcome(s.pieces, s.accepted), true
}

// truncate keeps the pieces of the first n bytes, as a `printf` that takes
// its pass back does.
func (s *streamPieces) truncate(n int) {
	for i, p := range s.pieces {
		if n <= 0 {
			s.pieces = s.pieces[:i]
			return
		}
		if p.n > n {
			s.pieces[i].n = n
			s.pieces = s.pieces[:i+1]
			return
		}
		n -= p.n
	}
}

// add records one more piece, folding a byte into a run of bytes before it.
func (s *streamPieces) add(p streamPiece) {
	if p.n <= 0 {
		return
	}
	if p.each == 1 && !p.abandon && len(s.pieces) > 0 {
		if last := &s.pieces[len(s.pieces)-1]; last.each == 1 && !last.abandon {
			last.n += p.n
			return
		}
	}
	s.pieces = append(s.pieces, p)
}

// writePieces writes text to w as one write, and where w is a builtin's held
// output that keeps pieces, records it as the pieces given rather than as one.
// The pieces' sizes add up to len(text), or they are not used.
func writePieces(w io.Writer, text string, pieces []streamPiece) (int, error) {
	h, ok := w.(*heldOutput)
	if !ok || !h.pieced {
		return io.WriteString(w, text)
	}
	return h.writeInPieces(text, pieces)
}

// stdoutKeepsPieces reports whether the running builtin's standard output
// keeps the pieces it is handed, so `printf` records them only where they
// are read.
func (r *Runner) stdoutKeepsPieces() bool {
	h, ok := r.Stdout.(*heldOutput)
	return ok && h.pieced
}

// WriteBuiltinWords writes text to w for a builtin whose text is words
// joined with sep and followed by end, which the modeled shell hands its
// stream a word, a separator and the end at a time. Where the words do not
// make the text — an escape changed one — it is one write. The words are
// kept, not copied. See Semantics.BuiltinOutputGoesThroughAStdioBuffer.
func (r *Runner) WriteBuiltinWords(w io.Writer, text string, words []string, sep, end string) (int, error) {
	h, ok := w.(*heldOutput)
	if !ok || !h.pieced {
		return io.WriteString(w, text)
	}
	joined := 0
	for i, word := range words {
		if i > 0 {
			joined += len(sep)
		}
		joined += len(word)
	}
	if len(words) == 0 || joined+len(end) != len(text) {
		return h.writeInPieces(text, nil)
	}
	return h.writeInPieces(text, []streamPiece{
		{n: joined, words: words, sep: len(sep)},
		{n: len(end)},
	})
}
