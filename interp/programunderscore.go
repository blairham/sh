// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"os"
	"strings"
)

// underscoreForAProgram is the environment a program is started with once
// `_` has been set to the path it was started from, where the dialect hands
// one on. Every `_` entry already there goes — an exported `_`, a `_=v`
// prefix — because the shells that set it set it over both. replacing says
// the program takes this shell's place through `exec`, which one column
// answers differently. See Semantics.ProgramIsHandedItsPathAsUnderscore.
func (r *Runner) underscoreForAProgram(path string, env []string, replacing bool) []string {
	if !r.ask(r.sem().ProgramIsHandedItsPathAsUnderscore, "a program handed its path as `_`") {
		return env
	}
	if replacing && !r.ask(r.sem().ExecReplacementIsHandedItsPathAsUnderscore, "`exec` handing its program its path as `_`") {
		return env
	}
	value := path
	if r.ask(r.sem().ProgramUnderscoreCarriesTheShellsPID, "a program's `_` tagged with the shell's process id") {
		value = "*" + itoa(os.Getpid()) + "*" + path
	}
	kept := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, "_=") {
			kept = append(kept, entry)
		}
	}
	return append(kept, "_="+value)
}
