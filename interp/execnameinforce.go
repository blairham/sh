// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// execNameInForce is the name an `exec -a` hands on to every program this
// shell starts while that `exec` is being set up and run, in the dialect
// where the letter reaches that far. See
// Semantics.ExecNameReachesTheProgramsItsCommandStarts.
//
// It is the command's and not the shell's: Runner.simple puts the outer
// value back when the command carrying the `exec` is over, which is only
// observable where that command left the shell standing — a subshell's
// `exec`, or one that reached no command — and is measured there: `(exec -a
// zz f); /bin/sh -c 'echo $0'` writes `/bin/sh` after it in zsh 5.9.3.
type execNameInForce struct {
	name string
	// set says an `-a` was written, which an empty name cannot say for
	// itself: `exec -a '' f` hands the programs in f an empty argv[0].
	set bool
}

// takeExecName puts the name the scan of `exec`'s option words has read in
// force for the rest of this command — its later words, its redirections,
// and the function or builtin the words name — where the dialect says so.
//
// Read rather than asked, as the trace reads its axes: the scan runs on every
// `exec` in the one dialect that reads options before globbing, and a core
// with no dialect chosen should keep the name on the command alone, which is
// what four of the five columns do.
func (r *Runner) takeExecName(s *execOptionScan) {
	if !s.named || r.sem().ExecNameReachesTheProgramsItsCommandStarts != Yes {
		return
	}
	r.execName = execNameInForce{name: s.name, set: true}
}

// programName is what a program this shell starts finds in argv[0], given
// the name the environment left (Runner.namedByTheEnvironment) and whether
// it was the environment that chose it.
//
// An exported ARGV0 wins over an `exec -a` in force, and the name in force
// wins over the `-` modifier, which it replaces rather than prefixes.
// Measured 2026-12-25 on zsh 5.9.3 under `env -i PATH=/usr/bin:/bin zsh -f
// -c`, with the program asking for `$0` (#7121):
//
//	f() { /bin/bash …; }; exec -a zz f                   zz
//	f() { - /bin/bash …; }; exec -a zz f                 zz, no dash
//	f() { ARGV0=qq /bin/bash …; }; exec -a zz f          qq
//	- /bin/bash …                                        -/bin/bash, the control
func (r *Runner) programName(name string, byEnv bool) string {
	if !byEnv && r.execName.set {
		return r.execName.name
	}
	return r.dashed(name)
}

// execNameFlags puts the name in force on an `exec` of a program that wrote
// no `-a` of its own, where the environment did not name it either. The
// `exec`'s own `-a` is the nearer one and wins — `f() { exec -a yy /bin/bash
// …; }; exec -a zz f` writes `yy` — and `-l` composes with the name exactly
// as it composes with a written `-a`, which in zsh means the name alone:
// `f() { exec -l /bin/bash …; }; exec -a zz f` writes `zz`.
func (r *Runner) execNameFlags(flags execFlags, byEnv bool) execFlags {
	if !byEnv && !flags.argv0Set && r.execName.set {
		flags.argv0, flags.argv0Set = r.execName.name, true
	}
	return flags
}
