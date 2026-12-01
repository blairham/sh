// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// judgeAFailingReturnInItsFrame ends the shell over a `return` with a
// non-zero status where `set -e` is in force in the frame it returns from and
// nothing tests it, in the dialect that judges a `return` there. See
// Semantics.FailingReturnIsJudgedInItsFrame (#7083).
//
// The tested count is the whole of the exemption: it is raised by an `if`
// condition, a `!` and every operand of `&&` and `||` but the last, and a
// call made in one of those carries it into the body, so `if f` exempts the
// `return` in `f` as it exempts `f`.
//
// Ending the shell is the `set -e` stop checkErrExit makes, so the status, the
// EXIT trap and what a boundary makes of it are that stop's own.
func (r *Runner) judgeAFailingReturnInItsFrame(status int) {
	if status == 0 || r.ctl != controlReturn || !r.errexit || r.tested != 0 || r.unspecified {
		return
	}
	if !r.ask(r.sem().FailingReturnIsJudgedInItsFrame,
		"a failing `return` judged by `set -e` in the frame it returns from") {
		return
	}
	r.ctl, r.abandon, r.errexitStopped = controlExit, abandonRequested, true
}
