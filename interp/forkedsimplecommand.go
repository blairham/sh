// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// isOneSimpleCommand reports whether a forked body is one simple command: a
// pipeline element, or a background pipeline, negated or not, whose last
// element is one. The last because that is the element the job's own process
// runs, the earlier ones being forks of their own: measured on zsh 5.9.2,
// `/bin/cat </dev/null | eval 'trap "echo X" EXIT; echo in' &` writes no X.
// Prefix assignments and redirections leave it one. See
// Semantics.ForkedSimpleCommandSkipsItsExitTrap.
func isOneSimpleCommand(n any) bool {
	if p, ok := n.(*syntax.Pipeline); ok {
		if len(p.Cmds) == 0 {
			return false
		}
		n = p.Cmds[len(p.Cmds)-1]
	}
	_, ok := n.(*syntax.SimpleCmd)
	return ok
}
