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
//
// The three axes are read rather than asked: this runs at every program
// start, and a vector that leaves them unanswered is one that hands on only
// what the script exported — the standard's reading — not a run that should
// stop to say the shells disagree.
func (r *Runner) underscoreForAProgram(path string, env []string, replacing bool) []string {
	sem := r.sem()
	if sem.ProgramIsHandedItsPathAsUnderscore != Yes {
		return env
	}
	if replacing && sem.ExecReplacementIsHandedItsPathAsUnderscore != Yes {
		return env
	}
	value := path
	if sem.ProgramUnderscoreCarriesTheShellsPID == Yes {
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
