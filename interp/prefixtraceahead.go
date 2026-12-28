// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"io"

	"github.com/blairham/sh/syntax"
)

// A prefix's trace, kept where the trace went before the command's own
// redirections opened.
//
// **The stream decides by what is written, not by when it is written.** In
// one column a command's redirections open before its assignment prefix is
// walked, and the prefix's values expand behind them, so a substitution's
// child writes its own output to the redirected stderr. Its trace lines, and
// the line the prefix holds open while the child runs, go to the stderr the
// command started with. Measured 2026-12-28 on zsh 5.9.3
// (`/opt/homebrew/bin/zsh -f`), five runs each from `-c` and from a script
// file under `env -i PATH=/usr/bin:/bin LC_ALL=C`:
//
//	set -x; v=$(echo t >&2) true 2>err             `+zsh:1> v=+zsh:1> echo t`,
//	                                               `+zsh:1> v='' +zsh:1> true`;
//	                                               err holds `t`
//	set -x; v=$(echo t >&2) true                   the same lines, `t` among them
//	v=$(set -x; echo t >&2) true 2>err             err holds `+zsh:1> echo t`, `t`
//	set -x; v=$(echo t) w=$(print -u2 -r -- "$v") true 2>err
//	                                               both children's lines; err holds `t`
//	set -x; v=$(set +x; set -x; echo t >&2) true 2>err
//	                                               `+zsh:1> set +x`, `+zsh:1> echo t`
//	set -x; v=$(exec 2>e2; echo t) true 2>err      `+zsh:1> echo t`; err and e2 empty
//	set -x; v=$({ echo t; } 2>/dev/null) true 2>err
//	                                               `+zsh:1> echo t`; err empty
//	set -x; v=$(echo t >&2) 2>err                  `+zsh:1> v=+zsh:1> echo t`, `+zsh:1> v='' `
//	{ set -x; : $(echo t >&2); } 2>/dev/null       nothing written
//
// The first and third rows are the minimal pair. The same command writes the
// child's lines to the original stream when the shell running the command
// is tracing, and to the redirected one when only the child is. A function,
// an external program, `builtin`, `command`, `local`, `export`, `eval`, a
// background job and a redirection to another descriptor (`2>&3`) answer as
// `true` does. The command's own line was already written there, and so was
// a declaration's (interp/declarationredirsahead.go, whose mechanism this
// uses: Runner.traceAheadTo, which a clone keeps). With no command word the
// assignment's own line goes there as well, so Runner.openTheBareRedirections
// keeps it too.
//
// Where the command's last word on descriptor 2 closes it (`2>&-`, `2>err
// 2>&-`), the child's lines are lost and the parent's are not: `+zsh:1>
// v=+zsh:1> v='' +zsh:1> true`, and this shell writes the same.
//
// dash 0.5.12 and BusyBox ash in the pinned image walk the prefix behind the
// redirections too, and write the child's `+ echo t` to err. bash 5.3.20
// walks the prefix ahead of the redirections, so the question never comes
// up there. ksh93u+ writes `+ echo t` and `+ v=''` to err. This shell wrote
// the child's lines to err in zsh too (#8099).

// keepThePrefixTraceAhead points the trace at dest while a command's prefix
// is walked behind its redirections, in the dialect that keeps it there, so
// that a substitution's child, which keeps Runner.traceAheadTo, writes its
// lines there too. It hands back what Runner.traceAheadTo held and whether
// it moved it.
func (r *Runner) keepThePrefixTraceAhead(c *syntax.SimpleCmd, dest io.Writer) (io.Writer, bool) {
	if len(c.Assigns) == 0 || dest == nil {
		return nil, false
	}
	if !r.ask(r.sem().PrefixTraceStaysAheadOfTheRedirections,
		"a prefix's trace against the command's redirections") {
		return nil, false
	}
	outer := r.traceAheadTo
	r.traceAheadTo = dest
	return outer, true
}
