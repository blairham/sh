// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
)

// This file implements `exec`, the third of the four builtins specialBuiltins
// called special before any of them existed.
//
// `exec` is two commands sharing a name, and they have almost nothing to do
// with each other:
//
//	exec > log        keep the redirections and carry on
//	exec cmd args     run cmd instead of this shell, and do not carry on
//
// The first is pure runner state. The second is the interesting one, and the
// interesting part is not shell semantics — it is that this package is a
// library.

func init() {
	// Registered here rather than in the builtins literal for the same reason
	// eval and `.` are: it reaches the dispatcher that reads that map.
	builtins["exec"] = biExec
}

// biExec replaces this shell with a command, or keeps its redirections.
//
// With no words at all it is the redirection form: the redirections were
// already applied by the caller, and the whole of the work is telling the
// caller not to put them back. Measured, and unanimous: `exec > f; echo one;
// echo two` leaves both lines in f, and a `trap … EXIT` still fires at the end
// because the shell is still there.
func biExec(r *Runner, ctx context.Context, args []string) int {
	if len(args) == 0 {
		// Not r.status: `false; exec; echo $?` reports 0 in every shell in
		// the panel, so the redirection form clears a failure the way an
		// empty eval does.
		r.keepRedirs = true
		// And nothing ran, which an `exec` in front of this one has to see.
		r.ranNoCommand = true
		return 0
	}
	return r.replaceSelf(ctx, args)
}

// replaceSelf runs a command in place of this shell.
//
// **This package is a library, and that decides the default.** A real shell
// calls execve and becomes the command: same pid, same signal dispositions,
// nothing of the shell left. A library cannot do that behind its embedder's
// back — a program using a Runner to interpret a script would have its own
// process replaced by whatever that script named, which is not a shell feature
// but a way to lose a program. The same reasoning the core's `cd` uses for not
// calling os.Chdir applies here with much larger consequences.
//
// So the default is to run the command as a child with this shell's streams
// and then stop the script with its status, and ReplaceProcess opts into the
// real thing. What differs between them is narrow and worth naming: the pid
// (`$$` survives a real exec and a child gets its own), the signal
// dispositions, and being the process the *parent* waits for. What does not
// differ is anything the conformance harness can observe — the output, the
// status, and that nothing after it runs.
func (r *Runner) replaceSelf(ctx context.Context, argv []string) int {
	// `exec -a name cmd` and friends: bash, ksh93 and zsh take options here
	// and dash takes none, so a leading `-a` is a command called "-a" there.
	// The axis is asked before the lookup, because which word is the command
	// depends on the answer.
	// The `-` modifier asks for exactly what `-l` asks for, and it asks for
	// it *here* rather than at the external-command door: `exec` is the one
	// builtin that stands in front of a command, so `- exec /bin/sh -c '…'`
	// hands over `-/bin/sh`. Which of it and `-a` wins is then the question
	// Runner.execArgv already answers for the letter — measured, `exec -a yy
	// - /bin/sh -c '…'` writes `[yy]` in zsh 5.9.2, exactly as `exec -l -a
	// yy` does there.
	var flags execFlags
	if r.dashPrecommand {
		flags.login = true
	}
	argv, flags, code := r.execOptions(argv, flags)
	if code != 0 {
		return code
	}
	if len(argv) == 0 {
		// Every option and no command, which is the redirection form again.
		r.keepRedirs = true
		return 0
	}
	// **The words behind `exec` may be this shell's own command**, in the one
	// dialect that reads them that way: a function, a builtin, or a
	// precommand modifier standing in front of either. Asked before the
	// lookup, because which road the words take is the whole of the answer.
	// See Semantics.ExecReachesTheShellsOwnCommands.
	if status, ran := r.execThroughThisShell(ctx, argv); ran {
		return status
	}
	return r.replaceSelfWith(ctx, argv, flags)
}

// replaceSelfWith is replaceSelf once the builtin's own options have been
// read off the front.
//
// A seam rather than a style: the interpreter a `#!` line names is a second
// command word for the *same* `exec`, so the retry has to arrive here with
// the flags the first attempt was given. Re-entering through replaceSelf
// would read the interpreter's path as a fresh option word and would lose an
// `-a` or a `-c` the script wrote.
func (r *Runner) replaceSelfWith(ctx context.Context, argv []string, flags execFlags) int {
	if r.restricted {
		// A restricted shell will not be replaced, and it says so before it
		// looks: measured, `exec /bin/sh`, `exec sh` and `exec nosuchcmd`
		// are one sentence at 1, so neither the slash nor whether the
		// command exists is reached. The builtin is named and the operand is
		// not — there is nothing to say about a word that was never looked
		// up.
		//
		// The redirection form above is untouched, which is the measurement
		// and is also the only reading that makes sense: `exec 3< f` in a
		// restricted shell is silent at 0, because the mode is about the
		// shell being replaced and not about `exec`. What the mode does stop
		// is `exec > f`, and it stops it in applyRedirs as an output
		// redirection like any other rather than here.
		// The command word is handed over as well as the builtin's name, and
		// one of the two dialects with the mode uses it: ksh93 writes `exec:
		// echo: restricted`. See Diagnostics.RestrictedExec — bash's sentence
		// names the builtin alone, which is why the two are one field a
		// dialect spells rather than two sites.
		r.diagf("%s\n", Wording(r.diag().RestrictedExec, "%[1]s: restricted", "exec", argv[0]))
		return r.endAfterRestrictedBuiltinRefusal()
	}

	path, spelled, written, lookErr := r.lookPathSpelled(argv[0])
	if lookErr != nil {
		path = argv[0]
	}
	// What the program is started by, which is not the path that was looked
	// up: see Runner.runSpelling and Runner.execRunSpelling (#6090).
	run := r.execRunSpelling(r.runSpelling(argv[0], path, spelled, written))
	action := r.act(Action{Kind: ActionExec, Path: path, Args: argv})
	if !r.allowed(ctx, action) {
		// A denied action is a command that failed rather than a broken
		// shell, and that is true here too: a refused `exec` leaves the shell
		// running, because the alternative is a gate that can end the script.
		return r.status
	}
	if lookErr != nil {
		r.emit(ctx, Event{Kind: EventError, Action: action, Err: lookErr})
		return r.execFailed(lookErr)
	}

	// A subshell must never replace the *process*.
	//
	// `( exec echo hi ); echo after` prints both lines in every shell in the
	// panel, because there the subshell is a separate process and exec
	// replaces only that one. Here a subshell is a cloned Runner inside the
	// same process, so calling execve in one would replace the parent shell
	// too — the `echo after` disappeared, and so would everything after it in
	// a real script. The same holds for a pipeline element, which is a
	// subshell by another name.
	//
	// Running it as a child and ending only this Runner is what a separate
	// process would have looked like from outside, which is the whole of what
	// a subshell has to preserve.
	//
	// A stream that is not one descriptor takes the same road, for the same
	// reason read from the other end: a replacement is handed *numbers*, and
	// the dialect that writes to every target of a repeated redirection leaves
	// `exec >a >b` a writer over two files, which is no number at all. See
	// namedStreamsCanBePlaced.
	if r.ReplaceProcess != nil && !r.inSubshell && r.namedStreamsCanBePlaced() {
		// The embedder has said this process is a shell and may stop being
		// one. Nothing after this line runs if it succeeds.
		r.emit(ctx, Event{Kind: EventCommandStart, Action: action})
		// The descriptor table crosses here for the reason it crosses to an
		// external child: a replacement is what the script parked those
		// descriptors *for*. `exec 3>h; exec /bin/sh -c 'echo repl >&3'` said
		// "Bad file descriptor" where every shell in the panel but ksh93
		// writes, because Go opens everything close-on-exec and a Runner's
		// descriptor 3 is not the process's 3. Placing them is the hook's
		// half — it is the process's own table being rewritten, which a
		// library may not touch.
		//
		// The named streams cross in the same slice rather than separately,
		// which is the one thing this route does not share with a child: an
		// external command has its 0, 1 and 2 built by os/exec, and a
		// replacement has only the numbers this process is holding at the
		// moment of the execve. So `exec >log; exec /bin/echo hi` wrote to
		// the terminal, past a redirection the script had already made.
		// This shell's last act, so what it made for itself goes now:
		// nothing after a successful execve is this shell, and Finish is not
		// on this road. The pipes of the command carrying the `exec` are
		// unlinked with it, which is what removeProcSubs would have done at
		// the end of that command had there been an end — a name going away
		// under an open descriptor is the ordinary case here, not a race.
		// Where the replacement starts, read while the shell still holds its
		// directory: cleanUpAtEnd lets go of that hold.
		// The pipeline elements this shell left running are goroutines and
		// would go with the process, where ksh93's are processes that outlive
		// it, so they finish first — as they did when a pipeline waited for
		// them. See strayelements.go.
		r.strays.join()
		dir, releaseDir := r.dirForReplacement()
		defer releaseDir()
		r.cleanUpAtEnd()
		// And the mask goes onto the process for the same reason it goes on
		// around a fork: an execve keeps the mask the image had, and this
		// shell's is not the process's. Taken off again on the way back,
		// which is only reached when the replacement failed. See
		// umaskscope.go.
		releaseMask := r.holdMaskForFork()
		// replacementEnviron rather than execEnviron: two columns take this
		// shell back out of the depth count on the way over, so the program
		// that stands in its place is not one deeper than it was. See
		// Semantics.ShellLevelExec — the fallback below is a child and keeps
		// the count, which is measured and not an omission.
		name, env, byEnv := r.namedByTheEnvironment(argv[0], r.replacementEnviron(flags))
		env = r.underscoreForAProgram(path, env, &flags)
		files := r.replacementFiles()
		named := r.execNameFlags(flags, byEnv)
		// A number the replacement cannot be given is said out loud, in the
		// sentence bash uses for a number it cannot hold, and the exec goes
		// ahead without it. See Runner.UnplaceableDescriptor.
		for _, fd := range r.unplaceableIn(files) {
			r.diagf("%v\n", r.errBadFd(fd, "", fd))
		}
		args := r.execArgv(argv, named, name)
		// And the dispositions the script set, which cleanUpAtEnd has just
		// handed back to the process: an execve keeps an ignore, and `trap ''
		// INT; exec cmd` is how a script hands one to the program that takes
		// its place. Put on for the replacement as for a fork, and taken off
		// again only on the way back. See childdispositions.go (#7050).
		err := r.startWithDispositions(func() error {
			return r.ReplaceProcess(dir, run, args, env, files)
		})
		releaseMask()
		// Only reached if the replacement failed, which is the one case where
		// there is still a shell to report it.
		//
		// A file the kernel will not start may still be a shell script — see
		// noexecscript.go, and execImageAsScript for why the same helper
		// answers both this door and a command word's.
		if st, ran := r.execImageAsScript(ctx, action, path, run, argv, r.execEnviron(flags), err); ran {
			return st
		}
		// And a `#!` naming an interpreter with no slash in it, which this
		// shell may be able to find where the kernel could not. Both doors
		// ask, for the reason the line above says (#4454).
		if next, ok := r.interpreterArgv(ctx, path, argv, err); ok {
			defer func() { r.interpRetry = nil }()
			return r.replaceSelfWith(ctx, next, flags)
		}
		r.emit(ctx, Event{Kind: EventError, Action: action, Err: err})
		// A start that failed rather than a lookup that did: wrapped so the
		// shared reporter has a name and a resolved path to work from. The
		// resolved path is also what puts this on the pathname side of the
		// exit-trap question, which is right — the file was found.
		// The interpreter a `#!` line named, for the dialects that read the
		// file to tell "this command is not there" from "the program its
		// first line names is not there" — see Runner.interpreterNamed. Both
		// doors ask, because `exec ./x` and `./x` word it identically, and
		// missing is what numbers it 127 in the dialects with no sentence of
		// their own for it.
		if pe := r.interpreterFailure(ctx, argv[0], path, err); pe != nil {
			return r.execFailed(pe)
		}
		return r.execFailed(&pathError{name: argv[0], resolved: path, err: err})
	}

	r.emit(ctx, Event{Kind: EventCommandStart, Action: action})
	r.dropReadBuffers()
	// The name the command finds in argv[0]: `-a` where it was given, an
	// exported `ARGV0` where the dialect reads one, and otherwise the word
	// that was typed. os/exec puts the resolved path there, which is the one
	// thing it should never be. The environment comes back with the name
	// spent, so the two are read together.
	name, env, byEnv := r.namedByTheEnvironment(argv[0], r.execEnviron(flags))
	env = r.underscoreForAProgram(path, env, &flags)
	cmd := exec.CommandContext(ctx, path, argv[1:]...)
	cmd.Args[0] = r.execArgv(argv, r.execNameFlags(flags, byEnv), name)[0]
	// Started by the spelling, set after construction so os/exec never
	// searches its own PATH for a bare one; cmd.Dir below is where it is
	// relative to. See Runner.runSpelling.
	cmd.Path = run
	// Standing in for a process replacement means standing where the process
	// is, which is the directory itself rather than the name this shell has
	// for it. The same reading as an ordinary external command — see
	// interp/helddirectory.go.
	cmd.Dir = r.dirNow()
	cmd.Env = env
	cmd.Stdin = r.childStdin()
	cmd.Stdout = childOut(r.stdout())
	cmd.Stderr = childOut(r.stderr())
	// Standing in for a process replacement means standing in for what one
	// inherits, so the descriptor table crosses here as it does for any other
	// external command.
	cmd.ExtraFiles = r.childFiles()

	if err := r.startMasked(cmd); err != nil {
		if st, ran := r.execImageAsScript(ctx, action, path, run, argv, cmd.Env, err); ran {
			return st
		}
		// And a `#!` naming an interpreter with no slash in it, which this
		// shell may be able to find where the kernel could not. Both doors
		// ask, for the reason the line above says (#4454).
		if next, ok := r.interpreterArgv(ctx, path, argv, err); ok {
			defer func() { r.interpRetry = nil }()
			return r.replaceSelfWith(ctx, next, flags)
		}
		r.emit(ctx, Event{Kind: EventError, Action: action, Err: err})
		// A start that failed rather than a lookup that did: wrapped so the
		// shared reporter has a name and a resolved path to work from. The
		// resolved path is also what puts this on the pathname side of the
		// exit-trap question, which is right — the file was found.
		// The interpreter a `#!` line named, for the dialects that read the
		// file to tell "this command is not there" from "the program its
		// first line names is not there" — see Runner.interpreterNamed. Both
		// doors ask, because `exec ./x` and `./x` word it identically, and
		// missing is what numbers it 127 in the dialects with no sentence of
		// their own for it.
		if pe := r.interpreterFailure(ctx, argv[0], path, err); pe != nil {
			return r.execFailed(pe)
		}
		return r.execFailed(&pathError{name: argv[0], resolved: path, err: err})
	}
	status := r.exitStatus(cmd.Wait())
	r.emit(ctx, Event{Kind: EventCommandEnd, Action: action, Status: status})

	// The script stops, and the EXIT trap does *not* run. That is unanimous
	// across the panel and it is not a special case there: the trap died with
	// the process the exec replaced. Standing in a child for that replacement
	// means saying so explicitly, or `trap 'echo T' EXIT; exec echo hi` prints
	// a T that no real shell prints.
	r.status = status
	r.exitTrap = nil
	r.stopTheShell()
	return status
}

// namedStreamsCanBePlaced reports whether 0, 1 and 2 can be handed to a
// replacement as descriptor numbers.
//
// A replacement has no renumbering step: it becomes the command in this
// process, so each stream has to *be* a descriptor before the execve. Almost
// everything a stream can be still crosses on the table's own rules — a file
// is placed, and anything that is not one arrives as a nil, which is a number
// that must not be open there. `exec >&-; exec cmd` leaves the command a
// closed descriptor in all five shells, and an embedder's buffer has no
// number to hand over either.
//
// One shape breaks that reading, and it is the shell's own doing. Under the
// dialect that writes to *every* target of a repeated redirection, `exec >a
// >b` leaves standard output a writer over two files. Read as "not a file,
// therefore nil, therefore closed", the command found standard output closed
// and failed — `echo: fflush: Bad file descriptor` — where that shell writes
// `hi` into both.
//
// So the replacement is declined for exactly that stream, and the shell
// stands in for it with the child route it already has for a subshell:
// os/exec gives a stream that is not a file a pipe and copies from it, so
// both files get the bytes. What that costs is written down where the child
// route is — the pid, the signal dispositions, and being the process the
// parent waits for. Measured, the shell whose behavior this reproduces spends
// a process on it too: it forks a copier and keeps its own pid for the
// command, where we keep the pid for the shell and give the command a new
// one. The number of processes agrees; which of them is the command does not.
//
// The test is the marker rather than the type, and that is the whole of why
// multiTarget exists: "not an *os.File" would sweep in an embedder's buffer,
// which is a different case whose answer — a closed number — is measured and
// deliberate, and which no child route could improve on anyway.
//
// Only the named streams are asked about. A *numbered* descriptor with
// several targets is not this question: it is not modeled here at all, in a
// replacement or out of one, and no route through os/exec would carry it
// either, because ExtraFiles is files.
func (r *Runner) namedStreamsCanBePlaced() bool {
	return !isMultiTarget(r.Stdin) &&
		!isMultiTarget(r.Stdout) &&
		!isMultiTarget(r.Stderr)
}

// isMultiTarget reports whether a stream is one the shell built out of
// several targets.
//
// Through a builtin's held output, which is how `exec` sees its own standard
// output: the hold wraps the stream for as long as a builtin runs, so `exec
// >a >b; exec /bin/echo hi` found a *heldOutput rather than the writer over
// two files, read it as placeable, and replaced the process with standard
// output closed (redir/a-multi-target-stream-crosses-a-replacement).
func isMultiTarget(v any) bool {
	if h, held := v.(*heldOutput); held {
		v = h.to
	}
	_, ok := v.(multiTarget)
	return ok
}

// execCannotRun reports an exec that could not happen.
//
// The wording is shared with an ordinary command, because the panel words the
// two identically in every case but one: a bare name that was never found is
// "command not found" from a command word and "exec: name: not found" here.
func (r *Runner) execCannotRun(err error) int {
	// One dialect calls a command that could not be found the shell's failure
	// rather than the builtin's: `exec nosuchcmd` is `zsh:1: command not
	// found: nosuchcmd`, with no `exec` segment — exactly what a bare command
	// word reports. The message still names exec wherever the dialect's
	// wording does; it is the *location* that must not.
	//
	// A dialect's answer and not a rule, which the second shell to name a
	// builtin in its location settled: BusyBox ash writes `./e.sh: exec: line
	// 1: /nonexistent/x: not found` and keeps it. See
	// Diagnostics.ExecNotFoundIsTheShellsOwn (#2761).
	if r.diag().ExecNotFoundIsTheShellsOwn {
		outer := r.inBuiltin
		r.inBuiltin = ""
		defer func() { r.inBuiltin = outer }()
	}
	return r.cannotRun(err, naming{
		bare:          r.diag().ExecNotFound,
		fallback:      "exec: %[1]s: not found",
		absolute:      true,
		cannotExecute: r.diag().ExecCannotExecute,
	})
}

// execFailed reports an exec that could not happen and stops the script.
//
// The two halves are together here because the second reads the *error* the
// first was given: which EXIT-trap axis applies depends on whether a pathname
// was ever arrived at, and that is a property of the failure rather than of
// the call site. See execEnds.
func (r *Runner) execFailed(err error) int {
	return r.execEnds(err, r.execCannotRun(err))
}

// execEnds stops the script after an exec that could not happen.
//
// It always stops it — `exec nosuchcmd; echo REACHED` prints nothing in any
// shell in the panel, so unlike almost everything else here that is not an
// axis. One shell lets a *script* ask for the other answer, which is a
// capability rather than a disagreement and is read first: see
// Runner.ExecFailureLeavesTheShellRunning, and bash's `shopt -s execfail`. Whether the EXIT trap runs on the way out is **two** axes, because
// bash answers the two halves of the failure differently: it runs the trap
// when the PATH search came up with nothing and drops it when a file was
// named and would not start. dash and BusyBox ash run it either way, ksh93
// and zsh drop it either way. See Semantics.ExecFailureRunsExitTrap and
// Semantics.ExecFailureOnAPathnameRunsExitTrap (#3983).
func (r *Runner) execEnds(err error, status int) int {
	if r.ExecFailureLeavesTheShellRunning() {
		// One shell lets a script ask for a failed `exec` to be an ordinary
		// failed command, and then there is no way out to decide the trap
		// question on: the EXIT trap is neither run nor dropped here and
		// fires later at the shell's own end. See
		// Runner.ExecFailureLeavesTheShellRunning for the measurement.
		//
		// Returned rather than also written to r.status, which is what the
		// exit route below has to do and this one does not: the builtin's
		// return value *is* `$?` for a command that did not end the shell, so
		// assigning it here as well was a second write of the same fact. It
		// was written that way in #4316, and a mutation that zeroed the copy
		// broke no test — which is how a line with no consequence gets found.
		return status
	}
	axis, what := r.sem().ExecFailureRunsExitTrap,
		"an EXIT trap running after an `exec` whose name PATH did not have"
	if execNamedAFile(err) {
		axis, what = r.sem().ExecFailureOnAPathnameRunsExitTrap,
			"an EXIT trap running after an `exec` that could not start the file it named"
	}
	if !r.ask(axis, what) {
		r.exitTrap = nil
		// And the one a function call is holding, which is not standing
		// here to be dropped: see Runner.heldExitTrapIsLost.
		r.execDroppedTheExitTrap = true
	}
	r.status = status
	r.stopTheShell()
	return status
}

// execNamedAFile reports whether a failed exec ever arrived at a pathname.
//
// **A resolved path is the whole of the question**, which is what lets one
// predicate stand for three different roads into the same failure: an operand
// with a slash in it, which never consults PATH; a search that kept a
// candidate it could not run; and a lookup that succeeded and an execve that
// did not. The remaining road — a bare name PATH had nothing for — is the one
// that leaves resolved empty, and it is the one the other axis answers.
//
// Not "the operand contains a slash", which is the reading #3983 was filed
// with. A non-executable file *found on PATH* has no slash in its operand and
// bash drops the trap for it; a directory found on PATH has no slash either
// and bash runs the trap, because bash reports that as nothing found at all.
// Both fall out of the resolved path and neither falls out of the slash.
func execNamedAFile(err error) bool {
	var pe *pathError
	return errors.As(err, &pe) && pe.resolved != ""
}

// orElse is the empty-means-fall-back rule these wording fields use, in one
// place rather than at each call site.
func orElse(preferred, fallback string) string {
	if preferred != "" {
		return preferred
	}
	return fallback
}

// execOptions takes the options `exec` accepts, which is a dialect question.
//
// bash, ksh93 and zsh take `-a name`, and dash takes nothing — measured:
// `exec -a myname sh -c 'echo $0'` prints myname in three of them and is
// "exec: -a: not found" in dash. So in dash a leading dash-word is the command
// and must not be eaten here.
//
// **The letters bundle, and `a` takes the rest of its own word when there is
// one and the next word otherwise.** This read one letter per word and
// required `-a`'s value to be a word of its own, so every bundled spelling was
// `bad option` at 1. Measured 2026-09-28 from script files under `env -i
// PATH=/usr/bin:/bin` with a scratch HOME, each row running `/bin/sh -c
// 'printf "[%s]" "$0"'`, against `/opt/homebrew/bin/zsh` — zsh 5.9.2
// (aarch64-apple-darwin25.4.0), `go version -m`: *not a Go executable* — and
// the rest of the panel beside it:
//
//	written        bash 5.3.20  bash 3.2.57  ksh93u+       zsh 5.9.2
//	-a zz          [zz]         [zz]         [zz]          [zz]      control
//	-azz           [zz]         [zz]         [zz]          [zz]
//	-la zz         [-zz]        [-zz]        no -l         [zz]
//	-lazz          [-zz]        [-zz]        no -l         [zz]
//	-laz           [-z]         [-z]         no -l         [z]
//	-ca zz         [zz]         [zz]         [zz]          [zz]
//	-al zz         zz: not found (all four)
//	-a-x           [-x]         [-x]         [-x]          [-x]
//	-a -l          [-l]         [-l]         [-l]          [-l]
//	-a ""          []           []           []            []
//
// The `-al zz` row is the discriminating one and it is why this is one rule
// rather than two: `a` takes the rest of its word, which is the single letter
// `l`, so argv[0] becomes `l` and the *next* word `zz` is the command — which
// is then not found. A reading where `-a` merely allowed an attached value
// would make `-al` a bundle of two letters and would run the command; a
// reading where the letters simply bundled would make `-al` legal and leave
// `-a` wanting a word. Only "`a` consumes the rest of its word" explains it,
// and `-laz` confirms it from the other side — the `z` after `la` is the
// value and not a third letter.
//
// dash is untouched by all of it: it has no options here, so a leading
// dash-word is the command in that column and the loop is never entered.
//
// It returns the remaining words, the argv[0] override if one was given, and a
// status if the words could not be read at all.
func (r *Runner) execOptions(argv []string, flags execFlags) (rest []string, _ execFlags, code int) {
	if len(argv) == 0 || !strings.HasPrefix(argv[0], "-") || argv[0] == "-" {
		return argv, flags, 0
	}
	if r.dashPrecommand {
		// A `-` modifier in front of this one switched the option scan off
		// entirely, so the dash-word is the command's name. See
		// PrecommandDash — `- exec -l /bin/sh -c '…'` is `command not found:
		// -l` at 127 in zsh 5.9.2, which is a *name* that was not there and
		// not a usage error.
		return argv, flags, 0
	}
	if !r.ask(r.sem().ExecTakesOptions, "`exec` taking options of its own") {
		// Not an error: the word is the command, and looking it up will
		// produce the dialect's own "not found" for it.
		return argv, flags, 0
	}
	for len(argv) > 0 && strings.HasPrefix(argv[0], "-") && argv[0] != "-" {
		if argv[0] == "--" {
			return argv[1:], flags, 0
		}
		word := argv[0]
		argv = argv[1:]
		for i := 1; i < len(word); i++ {
			switch word[i] {
			case 'a':
				// **`a` takes the rest of its own word when there is one and
				// the next word otherwise**, which is what makes `-al zz` a
				// name of `l` and a command of `zz` rather than a bundle of
				// two letters. See the doc comment's grid.
				if i+1 < len(word) {
					flags.argv0, flags.argv0Set = word[i+1:], true
					// The letter took the remainder, so the bundle is spent.
					i = len(word)
					continue
				}
				if len(argv) == 0 {
					r.diagf("exec: -a: %s\n", "option requires an argument")
					return nil, flags, 2
				}
				flags.argv0, flags.argv0Set, argv = argv[0], true, argv[1:]
			case 'l':
				if !r.ask(r.sem().ExecTakesTheLoginLetter, "`exec -l`") {
					return nil, flags, r.execBadOption(word[i])
				}
				flags.login = true
			case 'c':
				if !r.ask(r.sem().ExecTakesTheEmptyEnvironmentLetter, "`exec -c`") {
					return nil, flags, r.execBadOption(word[i])
				}
				flags.clearEnv = true
			default:
				return nil, flags, r.execBadOption(word[i])
			}
		}
	}
	return argv, flags, 0
}

// execBadOption is a letter this dialect's `exec` has not got, reported the
// way every other builtin reports one — the dialect's wording, its usage
// line, and its rule about a special builtin's failure ending the script,
// which `exec` is in dash and ksh93.
//
// It replaced a sentence of this package's own that three dialects printed
// and none of them writes (#3056): ksh93 says `exec: -l: unknown option` and
// then its usage line, and the script stops there.
// The **letter** and not the word it stood in, which every column that has
// the letters names that way: `exec -lx cmd` is `exec: -x: invalid option` in
// bash 5.3.20 and bash 3.2.57 and `unknown exec flag -x` in zsh 5.9.2, and
// ksh93u+ names the first letter it has not got out of `-la`. The dash is put
// back on here so the one character reads as the option it spells — bash
// writes `exec: --: invalid option` for `exec -l-a`, which is this same rule
// with the letter itself being a dash.
func (r *Runner) execBadOption(letter byte) int {
	if r.unspecified {
		return r.status
	}
	return r.badBuiltinOption("exec", "-"+string(letter))
}

// execFlags is what `exec`'s own options asked for, gathered rather than
// passed one at a time: they arrive together and are spent together, at the
// two seams a replacement has — its argument vector and its environment.
type execFlags struct {
	// argv0 is `-a name`, the name the replacement finds in argv[0].
	argv0 string
	// argv0Set says the letter was written, which an empty value cannot say
	// for itself. `exec -a "" cmd` hands the command an **empty** argv[0] in
	// bash 5.3.20, bash 3.2.57, ksh93u+ 2012-08-01 and zsh 5.9.2 — all four
	// columns that have the letter — where reading "no name given" off the
	// empty string handed over the word that was typed.
	argv0Set bool
	// login is `-l`, which marks the argv[0] as a login shell's.
	login bool
	// clearEnv is `-c`, which hands the replacement no environment.
	clearEnv bool
}

// argv builds the argument vector a replacement receives.
//
// The two letters meet here, and they do not compose the same way in the two
// shells that have both: bash puts the `-` on the name `-a` chose, and zsh
// lets `-a` win outright — in either order, so it is not a rule about which
// was written last. See Semantics.ExecLoginPrefixesTheGivenName.
//
// The prefix goes on the word as written, path and all, which is what the
// reference shells do: `exec -l /bin/sh` hands over `-/bin/sh`.
//
// base is the name before either letter is read: the word that was typed,
// unless an exported `ARGV0` asked for another one in the dialect that reads
// it. `-a` overrides it, which is the composition rather than a third rule —
// an explicit option beats an ambient variable, and `-l` then goes on
// whichever of the two is left. See interp/argv0env.go for the variable, and
// docs/spec/invocation.md for the one row of real zsh this does not follow.
func (r *Runner) execArgv(argv []string, flags execFlags, base string) []string {
	name := base
	switch {
	case flags.argv0Set && flags.login:
		if r.ask(r.sem().ExecLoginPrefixesTheGivenName, "`exec -l -a name`") {
			name = "-" + flags.argv0
		} else {
			name = flags.argv0
		}
	case flags.argv0Set:
		name = flags.argv0
	case flags.login:
		name = "-" + name
	}
	if name == argv[0] {
		return argv
	}
	out := append([]string(nil), argv...)
	out[0] = name
	return out
}

// execEnviron is the environment a replacement is handed: this shell's,
// unless `-c` asked for none.
//
// An empty slice and not nil, which is the difference between "no variables"
// and "whatever the process happens to hold": os/exec reads a nil Env as the
// caller's own environment, so `exec -c` written that way would have handed
// over everything and looked like it worked.
func (r *Runner) execEnviron(flags execFlags) []string {
	if flags.clearEnv {
		// What was exported goes in every column with the letter. The
		// exec's own prefix goes with it in bash and zsh — `V=1 exec -c
		// /usr/bin/printenv V` writes nothing and exits 1 — and stays in
		// ksh93, which writes `1`. See
		// Semantics.ExecClearedEnvironmentKeepsTheExecsPrefix.
		if len(r.prefixHeldNames) == 0 {
			return []string{}
		}
		keeps := r.sem().ExecClearedEnvironmentKeepsTheExecsPrefix
		if !r.ask(keeps, "`exec -c` and the exec's own assignment prefix") {
			return []string{}
		}
		return r.prefixReachesTheReplacement([]string{})
	}
	return r.prefixReachesTheReplacement(r.environ())
}

// prefixReachesTheReplacement puts the names this command's own assignment
// prefix is holding into the environment `exec` hands over.
//
// `exec` is the one builtin whose prefix stands in front of a **command**
// rather than in front of the shell doing something: the program that takes
// this shell's place is the command that was written there, so it is handed
// the prefix the way an external command in the same position is. Unanimous
// in the panel — `V=1 exec /usr/bin/printenv V` writes `1` in bash 5.3.20,
// ksh93u+ 2012-08-01, dash 0.5.12, zsh 5.9.2 and BusyBox ash 1.37.0, and in a
// subshell in every one of them.
//
// Not the same question as what a builtin's *children* are told, which the
// panel does split on and which Semantics.PrefixExportAtABuiltin answers:
// `V=1 eval 'printenv V'` writes `1` in bash alone. Four columns answer that
// one with "the attribute is left alone", so the name was in r.Vars and not in
// the environment, and four dialects handed the replacement nothing while bash
// looked correct for a reason that had nothing to do with `exec` (#4641).
//
// An entry already in the environment is **replaced** rather than joined: the
// name is exported and r.environ has already written it, so the two agree, and
// handing execve the same name twice would leave the stale copy first.
//
// `ARGV0=x exec cmd` comes with it and is not a rule of its own — the name
// the replacement is given is read out of the environment this builds, so a
// prefix that sets it is read there like any other (#4626).
func (r *Runner) prefixReachesTheReplacement(env []string) []string {
	unhanded := r.prefixNamesNoReplacementIsHanded(r.prefixHeldAssigns, r.prefixHeldNames)
	for _, name := range r.prefixHeldNames {
		if slices.Contains(unhanded, name) {
			// An element write, an array, or an append the dialect does not
			// hand on: the name goes only as exported, which env already
			// says. See Runner.prefixNamesNoReplacementIsHanded (#7682).
			continue
		}
		value, _ := r.getVar(name)
		entry := name + "=" + value
		i := slices.IndexFunc(env, func(kv string) bool {
			k, _, ok := strings.Cut(kv, "=")
			return ok && k == name
		})
		if i >= 0 {
			env[i] = entry
			continue
		}
		env = append(env, entry)
	}
	return env
}

// execThroughThisShell runs `exec`'s words as this shell's own command, where
// the dialect reads them that way, and reports whether it did.
//
// The lookup is the ordinary one and in the ordinary order — a function
// first, then a builtin — because that is what "an ordinary command word
// list" means. What is *not* ordinary is the ending: the shell stops
// afterwards, with the command's status, because that is what `exec` asked
// for and it is the half that makes this `exec` rather than a plain call.
//
// A word that is neither is left alone and takes the replacement road, which
// is how `exec /bin/sh -c …` still replaces the process. So this is a door in
// front of the existing one rather than a fork in it.
func (r *Runner) execThroughThisShell(ctx context.Context, argv []string) (status int, ran bool) {
	// **Read rather than asked**, which is the narrower of the two and is
	// deliberate. An unanswered axis ordinarily refuses, so that nobody
	// silently gets one shell's answer — but the word this fires on is
	// `exec <a name this shell has>`, which is `exec echo`, and refusing
	// that would make a core with no dialect chosen complain about a line it
	// has always run. Guessing here is not silent in the way that rule
	// guards against: the guess is the POSIX road, it is what four of the
	// five columns do and what PosixSemantics answers, and a script that
	// wants the fifth names that dialect. See the 108 other sites that read
	// an axis this way.
	if r.sem().ExecReachesTheShellsOwnCommands != Yes {
		return 0, false
	}
	fn, isFunc := r.funcs[r.namespaceFuncLookup(argv[0])]
	builtin, isBuiltin := r.lookupBuiltin(argv[0])
	if !isFunc && !isBuiltin {
		// A word this shell has no command for takes the replacement road
		// under either answer.
		return 0, false
	}
	// Cleared before rather than after, so that what is read below is this
	// call's own answer and not one a command earlier in the script left
	// behind.
	r.ranNoCommand = false
	switch {
	case isFunc:
		if err := r.callFunc(ctx, fn, argv[1:]); err != nil {
			// A function that ended the shell by its own route — `exit`,
			// or a refusal that abandons the script — has already said so,
			// and there is nothing for this to add.
			return r.status, true
		}
		status = r.status
	default:
		// The builtin that runs names *itself* in a diagnostic's location,
		// not the `exec` that reached it: measured, `exec shift` is
		// `zsh:shift:1: shift count must be <= $#` and not `zsh:exec:1:`.
		// The same bracket the ordinary builtin route keeps, for the same
		// reason — see biBuiltin, which does it one door along.
		outer := r.inBuiltin
		r.inBuiltin = argv[0]
		status = builtin(r, ctx, argv[1:])
		r.inBuiltin = outer
	}
	if r.ranNoCommand {
		// A prefix builtin reached nothing, so **nothing ran** — and the
		// shell that was going to be replaced is still here. Measured
		// 2026-09-28 on zsh 5.9.2:
		//
		//	exec builtin nosuchb    `no such builtin: nosuchb`, then `st=1`
		//	exec builtin            silent, then `st=0`
		//	exec command            silent, then `st=0`
		//	exec exec               silent, then `st=0`
		//
		// Every other row on this road ends the script, and they are not
		// the gentle ones: a bad option, a refused `shift`, a `break`
		// outside a loop and a name PATH did not have all end it. So the
		// noun is **whether a command ran**, not whether one succeeded.
		//
		// And an `exec` that reached no command is the **redirection form**,
		// so what it was written with is kept: `exec builtin >f` and
		// `exec command >f` are silent there and the file takes everything
		// the script writes afterwards, exactly as a bare `exec >f` does.
		r.keepRedirs = true
		r.status = status
		return status, true
	}
	r.status = status
	// The EXIT trap does not run, for the reason replaceSelfWith gives: the
	// trap died with the process the exec replaced, and standing in for that
	// replacement means saying so.
	r.exitTrap = nil
	r.stopTheShell()
	return status, true
}
