// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// withholdTheExitHook says whether the exit hook runs, once the EXIT trap has
// had its turn: not where `set -e` is what ended the shell, unless the trap's
// own `exit` took the ending over. Measured 2026-12-01 on zsh 5.9.2 -f after
// `zshexit() { echo H; }`: `trap 'echo T' EXIT; set -e; false` writes `T`
// alone at 1, and `trap 'echo T; exit 5' EXIT; set -e; false` writes `T` and
// `H` at 5 (#7084). See Runner.fireExitHook for the rest of the rows.
//
// stopped is whether `set -e` was ending the shell before the trap ran, and
// exitBefore whether `exit` had run by then — read by the caller, since the
// trap clears the first and may set the second.
func (r *Runner) withholdTheExitHook(stopped, exitBefore bool) {
	r.exitHookWithheld = stopped && (exitBefore || !r.exitRan)
}
