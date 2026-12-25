// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"os"
	"slices"
	"strings"
)

// underscoreForAProgram is the environment a program is started with once
// `_` has been set to the path it was started from, where the dialect hands
// one on. Every `_` entry already there goes — an exported `_`, a `_=v`
// prefix — because the shells that set it set it over both. replacing is the
// `exec` this program takes the shell's place through, nil for any other
// start, which one column answers differently. See Semantics.ProgramIsHandedItsPathAsUnderscore.
//
// The three axes are read rather than asked: this runs at every program
// start, and a vector that leaves them unanswered is one that hands on only
// what the script exported — the standard's reading — not a run that should
// stop to say the shells disagree.
func (r *Runner) underscoreForAProgram(path string, env []string, replacing *execFlags) []string {
	sem := r.sem()
	if sem.ProgramIsHandedItsPathAsUnderscore != Yes {
		return env
	}
	if replacing != nil && sem.ExecReplacementIsHandedItsPathAsUnderscore != Yes {
		if replacing.clearEnv {
			// `exec -c` hands on nothing, the prefix included. See
			// Runner.execEnviron.
			return env
		}
		return r.underscoreOnlyFromTheExecsPrefix(env)
	}
	if replacing != nil && replacing.clearEnv && sem.ExecClearedReplacementIsHandedItsPathAsUnderscore != Yes {
		// And where the replacement is handed its path, `-c` can still mean
		// nothing at all. See Semantics.ExecClearedReplacementIsHandedItsPathAsUnderscore.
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

// underscoreOnlyFromTheExecsPrefix is the environment the one column hands a
// program that replaces the shell through `exec`: no `_` at all, an exported
// one included, unless the `exec` itself carries a `_=v` prefix, which goes
// on as written. Measured 2026-12-02 on GNU bash 5.3.20, under `env -i
// PATH=/usr/bin:/bin` (#7463):
//
//	export _=ex; (exec env) | grep ^_=          nothing
//	_=zz exec env | grep ^_=                    _=zz
//	export _=ex; env | grep ^_=                 _=/usr/bin/env, as ever
//
// where this shell handed on the exported `_` with the last argument stamped
// over it, and the prefix with it.
func (r *Runner) underscoreOnlyFromTheExecsPrefix(env []string) []string {
	kept := env[:0:0]
	for _, entry := range env {
		if !strings.HasPrefix(entry, "_=") {
			kept = append(kept, entry)
		}
	}
	// The prefix's value is the write the producer of `$_` was handed, not
	// what the name reads — that is stamped with the last argument.
	if slices.Contains(r.prefixHeldNames, "_") {
		if value, ok := r.assigned["_"]; ok {
			kept = append(kept, "_="+value)
		}
	}
	return kept
}
