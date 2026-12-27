// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// BuiltinWriteFailed is a builtin saying that its own write did not happen,
// so the shell's sentence for a failed write can be said.
//
// The shell has two of those sentences and neither belongs to the builtin: one
// is the dialect's `BuiltinWriteError`, and one is the sentence for a write to a
// stream **something else** closed — `write error: bad file descriptor`, with no
// builtin in the location, which is what `exec >&-; print foo` gets and what
// `print foo >&-` does not. Which of them is said, whether the command fails,
// and what a broken pipe does instead are all decided in builtinWriteStatus and
// are not this caller's business; all it has to do is not swallow the error.
//
// Exported for dialect builtins that write through a stream of their own rather
// than through Runner.printf. `echo` and `printf` are this package's and record
// it already, which is why `exec >&-; echo foo` said `write error: bad file
// descriptor` while the same line with `print` said nothing at all: one builtin
// out of three was handling the error itself and dropping it (#4436, the
// `'>&-' with attempt to use closed fd` chunk of A04redirect.ztst).
//
// A builtin that has its *own* sentence for the failure — `print -u3` on a
// descriptor open for reading is `bad mode on fd 3` — says that instead and does
// not call this: the reference writes one sentence there, not two.
func (r *Runner) BuiltinWriteFailed(err error) {
	if err != nil {
		r.writeFailedAfter(0, err)
	}
}

// BuiltinWritesToItsOwnDescriptor says the running builtin writes to a
// descriptor it was told to use by number, as `print -u4` is, so a write of
// its that fails draws the builtin's own sentence and not the stream sentence
// (Diagnostics.InheritedClosedStreamWriteError), which is about the standard
// output a builtin finds. Called before the write rather than at the failure,
// because a write to the standard output can be held and fail only once the
// builtin has returned; the mark lasts until the builtin's status is decided. Measured 2026-12-01 on zsh 5.9.2 with XFSZ
// ignored under `ulimit -f 1`: `print -u4` after `exec 4>f`, `print -u4` with
// `4>f` on the command and `print -u1` after `exec 1>f` each write only
// `zsh:print:1: write error: file too large`, where a plain `print` after
// `exec 1>f` writes that and then `zsh:1: write error: file too large` (#7229).
func (r *Runner) BuiltinWritesToItsOwnDescriptor() {
	r.writeFailedOnItsOwnDescriptor = true
}
