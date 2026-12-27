// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// The capabilities an interactive session has and a script cannot see, and
// the seams a dialect and a front end reach them through.
//
// They are here rather than in a dialect because none of them is one shell's
// idea. Keeping $COLUMNS abreast of the window, reading a bare directory name
// as a `cd`, offering every command for an empty word and looking at the job
// table before leaving are behaviors; the names `checkwinsize`, `autocd`,
// `no_empty_cmd_completion` and `checkjobs` are bash's spellings of them, and
// `autocd` and `checkjobs` are *also* zsh's spellings of two of them.
// A capability written into whichever dialect asked for it first is a
// capability the next dialect writes again — this repository has paid for that
// five times — so the behavior is the core's and each dialect only names it.
//
// Each pair is a getter and a setter rather than an exported field, for the
// reason every other switch here is: one of the three stores its state
// inverted, and a caller reaching past the accessor would be storing the
// option's bit rather than the shell's state. See
// Runner.emptyCommandWordOffersNothing.

// TracksWindowSize reports whether this shell keeps $LINES and $COLUMNS
// abreast of the terminal.
//
// For the front end, which is the only half of a shell holding a terminal to
// ask. interp cannot answer the window's size and does not try: it holds the
// permission, and repl holds the ioctl.
func (r *Runner) TracksWindowSize() bool { return r.tracksWindowSize }

// SetTracksWindowSize moves it, for a dialect naming the capability —
// `shopt -s checkwinsize` — or setting the default its shell starts with.
func (r *Runner) SetTracksWindowSize(on bool) { r.tracksWindowSize = on }

// AutoCd reports whether a bare directory name is read as a `cd` here.
//
// Exported for the two dialects that name it, both of which call it `autocd`.
// The behavior is in this package — see Runner.autoCdInstead — because a
// dialect that implemented it would be implementing it for the other one too,
// or, far more likely, instead of it.
func (r *Runner) AutoCd() bool { return r.autoCd }

// SetAutoCd moves it.
func (r *Runner) SetAutoCd(on bool) {
	r.autoCd = on
	r.MarkOptionsMoved()
}

// ChecksHashedCommand reports whether the command hash is looked at before it
// is believed.
//
// bash's `shopt -s checkhash` is the only spelling in the panel, and it is
// here rather than in that dialect for the reason every switch in this file
// is: the *behavior* is the core's — lookPath either falls back to a fresh
// search or does not — and three of the four shells do it with nothing set.
// See Semantics.CommandHashIsTrusted, which this can only turn down.
func (r *Runner) ChecksHashedCommand() bool { return r.checksHashedCommand }

// SetChecksHashedCommand moves it.
func (r *Runner) SetChecksHashedCommand(on bool) { r.checksHashedCommand = on }

// CompletesEmptyCommandWord reports whether completing an empty command word
// offers everything that could run — every builtin, function, reserved word
// and executable on PATH.
//
// True is what this shell does with nothing said, which is why the field
// behind it stores the *deviation*: the zero value of a Runner is the shell
// this has always been.
//
// For the front end, which does the completing. The state is here because a
// dialect's option builtin is what moves it and a script may move it between
// two keystrokes, so a front end that read it once at the start of a session
// would be answering with a setting the session had already changed.
func (r *Runner) CompletesEmptyCommandWord() bool { return !r.emptyCommandWordOffersNothing }

// SetCompletesEmptyCommandWord moves it, in the positive direction the getter
// reads.
//
// A dialect whose name for this is a negative — bash's
// `no_empty_cmd_completion` — inverts at its own table and not here, so that
// there is exactly one place in the program where the sense of the bit is
// decided.
func (r *Runner) SetCompletesEmptyCommandWord(on bool) { r.emptyCommandWordOffersNothing = !on }

// SearchesPathForSource reports whether `.` looks along $PATH for an operand
// with no slash in it — bash's `sourcepath`, which is on by default.
//
// One shell in the panel names it and the other four have the search with no
// way to turn it off, so the *capability* is core and the switch is bash's.
// Turning it off makes a bare operand a path relative to the shell's own
// directory and nothing else, which is what a shell with neither half of the
// mechanism does — and which is right often enough to be invisible until a
// script relies on either (#3058).
//
// `. -p list file` is the other half and is not this: an explicit list wins
// over the switch, so a `-p` still searches with `sourcepath` off.
func (r *Runner) SearchesPathForSource() bool { return !r.dotSearchesPathOff }

// SetSearchesPathForSource moves it.
func (r *Runner) SetSearchesPathForSource(on bool) { r.dotSearchesPathOff = !on }

// ReportsShiftPastTheEnd reports whether `shift` says anything when its count
// is above `$#` — bash's `shift_verbose`, which is off there by default.
//
// One shell in the panel names the question and the other four simply answer
// it: dash, ksh93 and zsh have a sentence for the count and always write it,
// and this shell is silent because its Diagnostics carries no wording rather
// than because anything withheld one. So the capability is the *withholding*,
// which is why the field behind this stores the deviation and a Runner that
// was never told reports.
//
// It governs the count above `$#` alone. The other end of the range —
// Diagnostics.ShiftNegativeCount — is written whatever this says, measured:
// the shell with the option names a negative count with it off as well as on.
func (r *Runner) ReportsShiftPastTheEnd() bool { return !r.shiftPastEndQuiet }

// SetReportsShiftPastTheEnd moves it.
func (r *Runner) SetReportsShiftPastTheEnd(on bool) { r.shiftPastEndQuiet = !on }

// ReportsLoopControlOutsideALoop reports whether a `break` or `continue` with
// no loop around it says so.
//
// The same shape ReportsShiftPastTheEnd has and for the same reason: two
// columns are silent here because their Diagnostics carries no wording rather
// than because anything withheld one, so the field behind this stores the
// deviation and a Runner that was never told reports. What moves it is POSIX
// mode in the one column whose mode moves it — see
// Semantics.LoopControlOutsideALoopSilentInPosixMode.
//
// It governs the sentence alone. Whether the misuse also ends the script is
// Semantics.LoopControlOutsideALoopIsFatal, which is read whatever this says:
// the column that stops is not the column that withholds.
func (r *Runner) ReportsLoopControlOutsideALoop() bool { return !r.loopControlQuiet }

// SetReportsLoopControlOutsideALoop moves it.
func (r *Runner) SetReportsLoopControlOutsideALoop(on bool) { r.loopControlQuiet = !on }

// ExpandsAnOperandsSubscriptAgain reports whether a subscript that reaches a
// builtin as **text** — `unset -v 'a[$k]'`, `printf -v 'c[$k]'`, `read
// 'b[$k]'`, `test -v 'g[$k]'` — is expanded once more before the element is
// found, which is bash's `assoc_expand_once` read the way round the shell
// behaves rather than the way round the option is named.
//
// One shell in the panel names the question and it names the suppression:
// `shopt -s assoc_expand_once` asks for the round to *stop*, and
// `array_expand_once` is the same switch under a second name. So the table
// inverts and this does not, for the reason CompletesEmptyCommandWord gives —
// there is exactly one place in the program where the sense of the bit is
// decided.
//
// It is a permission and not a behavior: the round happens where a dialect's
// axis says it does and this can only turn that down. The three axes are
// Semantics.UnsetExpandsAFlatSubscript,
// Semantics.OutputOperandExpandsAFlatSubscript and
// Semantics.TestIsSetExpandsAFlatSubscript, and the surfaces they cover are
// the four this option was measured to move. Two neighboring surfaces round
// under axes of their own and are deliberately out of reach here, because
// bash does not move them either: a declaration's operand and `[[ -v ]]`
// find the key `x y` with the option set and unset alike, measured
// 2026-09-19.
func (r *Runner) ExpandsAnOperandsSubscriptAgain() bool { return !r.operandSubscriptExpandedOnce }

// SetExpandsAnOperandsSubscriptAgain moves it, in the positive direction the
// getter reads.
func (r *Runner) SetExpandsAnOperandsSubscriptAgain(on bool) { r.operandSubscriptExpandedOnce = !on }

// EchoExpandsEscapes reports whether `echo` interprets its backslash escapes
// with no `-e` in front of them — bash's `xpg_echo`.
//
// Semantics.EchoInterpretsEscapes is where a dialect stands on this, and this
// is a script asking to stand on the other side of it while the shell runs.
// One shell in the panel has a name for that: the two columns that expand by
// default have no switch, and the one that agrees with this shell's default
// has no `shopt` at all.
//
// It is an override in one direction only, which is measured: the option
// turns expansion on and `echo -E` still turns it off for the one call. So a
// dialect that already expands is unaffected by it, and `-E` is answered
// ahead of it.
func (r *Runner) EchoExpandsEscapes() bool { return r.echoExpandsEscapes }

// SetEchoExpandsEscapes moves it.
func (r *Runner) SetEchoExpandsEscapes(on bool) { r.echoExpandsEscapes = on }

// CorrectsCdSpelling reports whether `cd` corrects a misspelled operand
// instead of refusing it.
//
// One shell in the panel names this (`cdspell`) and one names the same
// correction asked for by the completer (`dirspell`); both names are that
// dialect's and the correction is here, in spellcorrect.go. See
// Runner.correctPath.
func (r *Runner) CorrectsCdSpelling() bool { return r.cdCorrectsSpelling }

// SetCorrectsCdSpelling moves it.
func (r *Runner) SetCorrectsCdSpelling(on bool) { r.cdCorrectsSpelling = on }

// CorrectsCompletionSpelling reports whether completion retries a directory
// that is not there against the closest name that is — bash's `dirspell`,
// which is `cdspell`'s correction asked for by the Tab key instead of by `cd`.
//
// Two switches for one corrector rather than one switch for two names,
// because bash has two names and a session may set either alone: measured,
// `shopt -s cdspell` corrects a typed `cd` and leaves Tab alone, and
// `shopt -s dirspell` the other way about.
func (r *Runner) CorrectsCompletionSpelling() bool { return r.completionCorrectsSpelling }

// SetCorrectsCompletionSpelling moves it.
func (r *Runner) SetCorrectsCompletionSpelling(on bool) { r.completionCorrectsSpelling = on }

// ExpandsCompletedDirectory reports whether a completion writes the directory
// it read back into the line, rather than keeping the directory as it was
// typed — bash's `direxpand`.
//
// For the front end, which is the only half of a shell that has a line to
// write into. The state is here rather than there for the reason
// CompletesEmptyCommandWord's is: it is a `shopt` name a person types between
// two keystrokes, so a completer that read it once at startup would answer
// with a setting the session had already changed.
//
// The two names are a pair, and that is measured rather than assumed — see
// Runner.CorrectedDirectory, which carries the table.
func (r *Runner) ExpandsCompletedDirectory() bool { return r.completionExpandsDirectory }

// SetExpandsCompletedDirectory moves it.
func (r *Runner) SetExpandsCompletedDirectory(on bool) { r.completionExpandsDirectory = on }

// ChecksRunningJobsAtExit reports whether a job that is still *running* holds
// this shell's exit back, the way a stopped one does.
//
// Both shells in the panel that hold an exit at all have a name for this and
// they are the same name — bash's `shopt -s checkjobs` and zsh's
// `setopt checkjobs` — which is the third time a capability has arrived under
// one spelling in two option namespaces, so it is the core's and neither
// dialect's. They start it in different places: measured through a
// pseudo-terminal, bash 5.3.15 leaves at once with `sleep 40 &` in the table
// and zsh 5.9.2 says `you have running jobs.` and stays, so bash's default is
// off and zsh's is on. Each dialect starts it where its shell does.
//
// It also decides whether the sentence is followed by the job table, and that
// is not a second switch because it is not a second name: bash's one word
// asks for both halves of "check the jobs", and measured, the listing appears
// under `shopt -s checkjobs` and not under `shopt -u checkjobs` — for stopped
// jobs as much as for running ones. Whether this shell lists at all is
// Semantics.HeldExitListsTheJobs, since zsh never does.
func (r *Runner) ChecksRunningJobsAtExit() bool { return r.checksRunningJobsAtExit }

// SetChecksRunningJobsAtExit moves it.
func (r *Runner) SetChecksRunningJobsAtExit(on bool) {
	r.checksRunningJobsAtExit = on
	r.MarkOptionsMoved()
}

// ChecksStoppedJobsAtExit reports whether a *stopped* job holds the exit —
// the older half of the same question, and the one Semantics answers by
// default.
//
// It is a switch as well as an axis because one shell lets a session turn it
// off and the other does not. Measured through a pseudo-terminal: zsh 5.9.2
// with `unsetopt checkjobs` and a job suspended with ^Z leaves at the first
// `exit` and says nothing, while bash 5.3.15 with `shopt -u checkjobs` still
// says `There are stopped jobs.` and stays. So zsh's `checkjobs` is the
// master switch over both kinds and bash's governs only the running ones.
//
// The field behind it stores the *deviation*, so a Runner nobody has spoken
// to follows Semantics.StoppedJobsHoldTheExit — which is where dash and ksh93,
// who hold for neither kind, are answered.
func (r *Runner) ChecksStoppedJobsAtExit() bool { return !r.stoppedJobExitCheckOff }

// SetChecksStoppedJobsAtExit moves it, in the positive direction the getter
// reads.
func (r *Runner) SetChecksStoppedJobsAtExit(on bool) {
	r.stoppedJobExitCheckOff = !on
	r.MarkOptionsMoved()
}

// KeepsLastPipelineElement reports whether this session has asked for the last
// element of a pipeline to run in the shell itself, so that `echo x | read v`
// leaves `v` set.
//
// A switch over Semantics.LastPipelineElementInCurrentShell rather than a
// second way of spelling it, and the pair is what the panel needs. Measured
// 2026-09-12 with `echo hi | read x; echo "[$x]"`:
//
//	zsh 5.9.2, ksh93   `[hi]` with nothing said, and no option to say it with
//	dash, bash 3.2.57  `[]`, and no option either
//	bash 5.3.15        `[]` until `shopt -s lastpipe`, then `[hi]`
//
// So the axis is where a shell stands and this is whether a script moved it.
// Storing it as a plain bool rather than as a deviation from the axis is the
// measurement too: the only shell with the name starts it off and the axis
// there is already "a subshell", so on is the only direction it travels.
//
// **It is honored only while the monitor is off**, which is not a detail and
// is the half an implementation is most likely to skip. Measured in bash
// 5.3.15 on the same line: `shopt -s lastpipe; set -m; echo hi | read x`
// answers `[]`, and `set -m; set +m` in front of the pipeline answers `[hi]`
// again. That is why the option reads as a no-op in an interactive session,
// where the monitor is on with nothing said, and why the repro in #2361 spells
// `set +m` out. The condition is enforced in runPipeline rather than in the
// setter, because `set -m` may arrive after `shopt -s lastpipe` and has to
// take effect without the option being written again.
//
// Not an axis of its own, and deliberately: an axis records a disagreement
// between shells, and there is nobody to disagree with. One shell in the panel
// has the option at all.
func (r *Runner) KeepsLastPipelineElement() bool { return r.keepsLastPipelineElement }

// SetKeepsLastPipelineElement moves it, for a dialect naming the capability —
// `shopt -s lastpipe` is the only name the panel has for it.
func (r *Runner) SetKeepsLastPipelineElement(on bool) { r.keepsLastPipelineElement = on }

// ExecFailureLeavesTheShellRunning reports whether an `exec` that could not
// happen is an ordinary failed command rather than the end of the script.
//
// Off with nothing said, because ending the script is what every shell in the
// panel does: `exec nosuchcmd; echo REACHED` prints nothing in any of them.
// One shell lets a script ask for the other answer and calls it
// `shopt -s execfail`.
//
// Measured 2026-09-23 on bash 5.3.15, `bash --norc -c` with the option set:
//
//	exec nosuchcmd42; echo "st=$?"    the complaint, then st=127
//	exec ./notexec;   echo "st=$?"    the complaint, then st=126
//	exec ./adir;      echo "st=$?"    the complaint, then st=126
//
// So the *status* is unchanged — it is the status the shell would have exited
// with — and only the ending goes away. The wording is unchanged too, which
// is why this is read where the script stops rather than where it speaks.
//
// The EXIT trap is untouched here, and that is the half an implementation is
// most likely to get wrong. Two axes decide whether a failed `exec` runs the
// trap on its way out; with this on there is no way out, so the trap is
// neither run nor dropped and fires later at the shell's own end. Measured on
// the same binary: `trap "echo TRAP" EXIT; exec nosuchcmd42; echo "after=$?"`
// prints the complaint, `after=127`, then `TRAP`.
//
// The redirection-only form of the builtin never reaches this — `exec 3>f` is
// silent at 0 with the option either way — because that form is not an exec.
//
// Not an axis, for the reason KeepsLastPipelineElement is not: an axis records
// a disagreement between shells, and here there is nobody to disagree with.
// One shell in the panel has the option at all (#4149).
func (r *Runner) ExecFailureLeavesTheShellRunning() bool { return r.execFailureIsSurvivable }

// SetExecFailureLeavesTheShellRunning moves it, for a dialect naming the
// capability — `shopt -s execfail` is the only name the panel has for it.
func (r *Runner) SetExecFailureLeavesTheShellRunning(on bool) { r.execFailureIsSurvivable = on }

// BareCdOperandCanNameAVariable reports whether a `cd` operand that named no
// directory is looked up as a *variable* whose value names one.
//
// Off with nothing said. One shell in the panel has it and calls it
// `shopt -s cdable_vars`.
//
// Measured 2026-09-23 on bash 5.3.15, each row in its own fresh directory so
// one row's `mkdir` cannot answer the next — which it did on the first pass,
// and three rows read as the option working when they had found a real
// directory instead:
//
//	d=$PWD/target; cd d      moves, and prints `$PWD/target`
//	d=target;      cd d      moves, and prints `target`
//	a real directory `d` also exists   the directory wins, nothing printed
//	CDPATH also finds `d`              CDPATH wins
//	d unset;       cd d      `cd: d: No such file or directory`
//	d=$PWD/afile;  cd d      `cd: d: Not a directory`
//	d=/nosuch;     cd d      `cd: d: No such file or directory`
//	d=;            cd d      an empty line, status 0, and nowhere moved
//	cd ./d, cd d/.           never consulted — a slash names a place
//	cd -- d, cd -P d         consulted
//
// So it is a **last resort**: the ordinary relative lookup and CDPATH both
// run first, and this is what stands between them and the failure. Two
// details an implementation is likely to get wrong, both measured above: the
// announcement is the variable's value *as written* rather than the
// directory arrived at — which is where it differs from CDPATH's, one line
// up — and the failure still names the **operand**, so a value that is not a
// directory is reported against `d` and never against the value.
//
// Not an axis, for the reason KeepsLastPipelineElement is not: an axis
// records a disagreement between shells, and only one shell here has the
// option at all (#4149).
func (r *Runner) BareCdOperandCanNameAVariable() bool { return r.cdOperandCanNameAVariable }

// SetBareCdOperandCanNameAVariable moves it, for a dialect naming the
// capability — `shopt -s cdable_vars` is the only name the panel has for it.
func (r *Runner) SetBareCdOperandCanNameAVariable(on bool) {
	r.cdOperandCanNameAVariable = on
	r.MarkOptionsMoved()
}

// CdResolvesSymlinks reports whether this shell follows symbolic links with
// nobody asking it to: a `cd` given neither `-L` nor `-P` arrives at the
// directory rather than at the name it was reached by, and a bare `pwd`
// prints the resolved path.
//
// Off with nothing said, in all six columns. One shell in the panel can turn
// it on and calls it `setopt chaselinks`.
//
// Measured 2026-09-26 on zsh 5.9.2 (`/opt/homebrew/bin/zsh`, `-f`) in a tree
// holding `t/real/deep`, `t/sub` and a `t/sub/fake` pointing at `../real`,
// built under `$HOME/.cache` rather than under `/tmp`, which is itself a link
// on macOS and would put a `/private` prefix in every row:
//
//	cd sub/fake          $PWD is t/real          with it; t/sub/fake without
//	cd sub/fake; cd ..   $PWD is t               with it; t/sub     without
//	cd -L sub/fake       $PWD is t/sub/fake      with it — the letter wins
//	cd -P sub/fake       $PWD is t/real          without it — likewise
//	OLDPWD               whatever $PWD held, so it follows the rows above
//
// **Two commands read it and they read it at their own moments**, which is
// the half an implementation gets wrong by doing the work once in `cd`:
//
//   - `cd` reads it when it moves, and what it writes into `$PWD` stands.
//     Measured, `setopt chaselinks; cd sub/fake; unsetopt chaselinks` leaves
//     `$PWD` at `t/real` — turning the switch off afterwards does not put the
//     logical name back.
//   - `pwd` reads it when it *prints*. Measured, `unsetopt chaselinks; cd
//     sub/fake; setopt chaselinks` leaves `$PWD` at `t/sub/fake` and `pwd`
//     writes `t/real` all the same, while `pwd -L` writes `t/sub/fake`. So
//     the switch makes a bare `pwd` mean `pwd -P`, and it is not `$PWD` being
//     rewritten behind it.
//
// That pair is what pins the noun. The first row holds the state at the
// `pwd` fixed and moves it at the `cd`; the second holds it at the `cd` and
// moves it at the `pwd`; and both answers follow the command that is running
// rather than the form `$PWD` happens to be in.
//
// Not an axis, for the reason BareCdOperandCanNameAVariable is not: an axis
// records a disagreement between shells, and here every column's default is
// the same. What one of them has is a switch to move it off that default.
func (r *Runner) CdResolvesSymlinks() bool { return r.cdResolvesSymlinks }

// SetCdResolvesSymlinks moves it, for a dialect naming the capability —
// `setopt chaselinks` is the only name the panel has for it.
func (r *Runner) SetCdResolvesSymlinks(on bool) {
	r.cdResolvesSymlinks = on
	r.MarkOptionsMoved()
}

// CdResolvesDotDot reports whether a `..` in a `cd`'s destination is resolved
// against the directory the shell is physically in, rather than canceling
// the component written before it.
//
// Off with nothing said, in all six columns. One shell in the panel can turn
// it on and calls it `setopt chasedots`.
//
// **What it is keyed on is whether the destination holds a `..` at all**, and
// when it does the *whole* destination is resolved — not merely the `..`.
// That is the reading a grid over links alone cannot tell from "the `..` is
// resolved and the rest is left as written", so it was measured against a
// tree where the two part. Measured 2026-09-26 on zsh 5.9.2 (`-f`), in the
// tree above with `t/sub/sub/fake` also pointing at the real directory:
//
//	cd sub/fake/../sub/fake   t/real     with it; t/sub/sub/fake without
//	cd real/../sub/fake       t/real     with it; t/sub/fake      without
//	cd sub/sub/../fake        t/real     with it; t/sub/fake      without
//	cd sub; cd ../sub/fake    t/real     with it; t/sub/fake      without
//	cd sub/fake               t/sub/fake with it — no `..`, nothing happens
//	cd sub/./fake             t/sub/fake with it — a `.` is not a `..`
//
// The first three rows each put a link in the part of the path *after* the
// `..`, where resolving only the `..` would have left `t/sub/fake`; zsh
// resolves that tail too. The fourth is a leading `..` with nothing before it
// to cancel, and it resolves all the same, so it is not "a `..` that would
// cancel something" either. The last two hold the switch on and take the `..`
// away, and the answer goes back to the logical name — which is the pair that
// says the `..` is what it is keyed on and not the link.
//
// Read at the `cd` that holds the `..`, like the switch above and not
// earlier: measured, `setopt chasedots; cd sub/fake; unsetopt chasedots; cd
// ..` lands at `t/sub` while the same pair the other way round lands at `t`.
//
// It does not reach `pwd`. Measured, `setopt chasedots; cd sub/fake` then
// `pwd`, `pwd -L` and `pwd -P` write `t/sub/fake`, `t/sub/fake` and `t/real`
// — the same three a shell with neither switch writes.
//
// A separate switch from CdResolvesSymlinks rather than a weaker form of it,
// because the shell that has them has two names, reports them apart, and
// composes them: with links chased every path is resolved and this one has
// nothing left to add, and with only this one a destination carrying no `..`
// keeps the name it was reached by.
//
// Not an axis, for CdResolvesSymlinks's reason.
func (r *Runner) CdResolvesDotDot() bool { return r.cdResolvesDotDot }

// SetCdResolvesDotDot moves it, for a dialect naming the capability —
// `setopt chasedots` is the only name the panel has for it.
func (r *Runner) SetCdResolvesDotDot(on bool) {
	r.cdResolvesDotDot = on
	r.MarkOptionsMoved()
}

// RefusesABadPatternWhenGlobbing reports whether a word this dialect will not
// compile as a pattern is an error when the shell is generating filenames,
// rather than an ordinary word the shell hands on unchanged.
//
// On with nothing said, which is why the field behind it stores the
// deviation. It can only ever be turned *down*: a dialect whose
// Semantics.UnterminatedBracket is not BracketBadPattern never reaches a
// refusal to withhold, so turning this off there changes nothing. One shell
// in the panel has the switch and calls it `unsetopt badpattern`.
//
// **It governs filename generation and nothing else**, which is the half of
// the grid an implementation that moved Semantics.UnterminatedBracket instead
// would get backwards. Measured 2026-09-26 on zsh 5.9.2
// (`/opt/homebrew/bin/zsh`, `-f`), every row run in **both** states, in a
// directory holding the three files `[a`, `xa` and `x[a`:
//
//	                      switch on              switch off
//	print [a              bad pattern: [a, 1     [a, 0
//	print a[b             bad pattern: a[b, 1    a[b, 0
//	print *[a             bad pattern: *[a, 1    *[a, 0
//	case [a in ([a)       bad pattern: [a        bad pattern: [a
//	[[ '[a' == [a ]]      bad pattern: [a, 2     bad pattern: [a, 2
//	v='[abc'; ${v#[a}     bad pattern: [a, 1     bad pattern: [a, 1
//	v='[a';   ${v:#[a}    bad pattern: [a, 1     bad pattern: [a, 1
//
// So a `case` arm, a `[[ ]]` operand and a parameter expansion's pattern are
// refused whatever the switch says, and only the word on its way to the
// filesystem is spared. That is the pair the rule is pinned by: the *same*
// text, `[a`, moves in the first row and does not move in the fourth.
//
// **Spared means handed back whole, not read with the `[` as a literal**, and
// the third row above is what says so. With the switch off, `*[a` prints
// itself — it does not match the file `x[a`, which a pattern whose `[` had
// become an ordinary character would. No filename generation happens at all,
// so NOMATCH has nothing to complain about and NULL_GLOB has nothing to
// remove: measured, `unsetopt badpattern` with either of those set still
// writes `[a` at status 0.
//
// It is per **word** and not per command. Measured, `print -r -- x* [a` with
// the switch off writes `x[a xa [a` — the first word globbed and the second
// was left alone.
//
// Not an axis, for CdResolvesSymlinks's reason: the columns do not disagree
// about a default here. What one of them has is a name for turning its own
// refusal off, and `emulate sh` and `emulate ksh` reach it with nobody typing
// `setopt` — measured, both leave `[a` standing at status 0.
func (r *Runner) RefusesABadPatternWhenGlobbing() bool {
	return !r.badPatternGlobIsTheWordItself
}

// SetRefusesABadPatternWhenGlobbing moves it, in the positive direction the
// getter reads. A dialect whose name for this is the refusal — zsh's
// `badpattern`, which is on — passes the option's own sense straight through.
func (r *Runner) SetRefusesABadPatternWhenGlobbing(on bool) {
	r.badPatternGlobIsTheWordItself = !on
	r.MarkOptionsMoved()
}

// SendsHangupToJobsAtExit reports whether this shell sends SIGHUP to the jobs
// it still has when it ends.
//
// Off with nothing said. One shell in the panel has it and calls it
// `shopt -s huponexit`.
//
// Measured 2026-09-23 on bash 5.3.15, a backgrounded subshell holding a `HUP`
// trap and the shell holding an `EXIT` trap, so the order is read off which
// line arrived first:
//
//	-l -i, option on    EXIT_TRAP then CHILD_HUP
//	-l -i, option off   EXIT_TRAP alone — nothing is signaled
//	-i, not login, on   EXIT_TRAP alone
//	-l ./s.sh, on       EXIT_TRAP alone
//	-l -c '…', on       EXIT_TRAP alone
//
// So **both** conditions are required: interactive and login. The last two
// rows are the ones that say so, and they had to be run without a terminal to
// mean anything — `script -qec 'bash -l'` gives the shell a pty, which makes
// it interactive by inference, and under it a login shell with no `-i` signals
// too. That row read as "interactive is not required" until `$-` was asked
// directly and answered `IS_INTERACTIVE`.
//
// The EXIT trap runs first, which is why this is read after it rather than
// before.
//
// Not an axis, for the reason KeepsLastPipelineElement is not: one shell in
// the panel has the option at all (#4149).
func (r *Runner) SendsHangupToJobsAtExit() bool { return r.hangUpJobsAtExit }

// SetSendsHangupToJobsAtExit moves it, for a dialect naming the capability —
// `shopt -s huponexit` is the only name the panel has for it.
func (r *Runner) SetSendsHangupToJobsAtExit(on bool) {
	r.hangUpJobsAtExit = on
	r.MarkOptionsMoved()
}

// WarnsAboutAGlobalCreatedInAFunction reports whether this shell writes a
// sentence when an assignment inside a function creates a parameter nothing
// else had — the opt-in lint a script author sets to catch a forgotten
// `local`.
//
// Off with nothing said. One shell in the panel has it and calls it
// `setopt warncreateglobal`. Nothing a script computes moves with it: the
// assignment creates the same global in both states, and what is added is a
// line on standard error. The sentence is Diagnostics.GlobalCreatedInAFunction,
// so a dialect with no wording stays silent however this stands.
//
// See interp/scopewarnings.go for the measured table, including the two rows
// that are measured and deliberately not modeled.
func (r *Runner) WarnsAboutAGlobalCreatedInAFunction() bool {
	return r.warnsGlobalCreatedInAFunction
}

// SetWarnsAboutAGlobalCreatedInAFunction moves it, for a dialect naming the
// capability — `setopt warncreateglobal` is the only name the panel has for
// it.
func (r *Runner) SetWarnsAboutAGlobalCreatedInAFunction(on bool) {
	r.warnsGlobalCreatedInAFunction = on
	r.MarkOptionsMoved()
}

// WarnsAboutAnEnclosingScopeSet reports whether this shell writes a sentence
// when an assignment inside a function reaches a parameter that belongs to a
// scope outside it — a calling function's `local`, or the global scope.
//
// Off with nothing said, and the sibling of the switch above: the name being
// *created* is that one's subject and the name already existing outside this
// call is this one's, so a body that assigns twice to one name draws one of
// each. One shell in the panel has it and calls it `setopt warnnestedvar`.
func (r *Runner) WarnsAboutAnEnclosingScopeSet() bool { return r.warnsEnclosingScopeSet }

// SetWarnsAboutAnEnclosingScopeSet moves it, for a dialect naming the
// capability — `setopt warnnestedvar` is the only name the panel has for it.
func (r *Runner) SetWarnsAboutAnEnclosingScopeSet(on bool) {
	r.warnsEnclosingScopeSet = on
	r.MarkOptionsMoved()
}

// SortsGlobMatchesNumerically reports whether a run of digits inside a
// match's name is read as the number it spells when a pathname expansion's
// matches are put in order, so that `f2` comes before `f10`.
//
// Off with nothing said, which is the order every column in the panel gives.
// One shell has the switch and calls it `setopt numericglobsort`.
//
// **It is not bash's `GLOBSORT=numeric` under another name**, and the two
// must not share a comparator. Measured 2026-09-26 in a directory holding
// `f1`, `f2` and `f10`:
//
//	GLOBSORT=numeric       bash 5.3.20   f1 f10 f2
//	setopt numericglobsort zsh 5.9.2     f1 f2 f10
//
// bash's key compares two names as numbers only where *both whole names* are
// numbers, so `f2` and `f10` are not numbers at all and the name decides;
// this one reads the digit run embedded in the name. The two answers differ
// on exactly that input, which is what says a reuse would have been wrong
// rather than merely untidy — see globSortNumericLess for bash's and
// numericSegmentOrder for this one.
//
// It reaches filename generation and nothing else: measured, `${(o)a}` over
// `f10 f2 f1` is `f1 f10 f2` in both states of the option, because the flag
// that asks for this order at an expansion is `n` and is written there.
func (r *Runner) SortsGlobMatchesNumerically() bool { return r.globSortsNumerically }

// SetSortsGlobMatchesNumerically moves it, for a dialect naming the
// capability — `setopt numericglobsort` is the only name the panel has for
// it.
func (r *Runner) SetSortsGlobMatchesNumerically(on bool) {
	r.globSortsNumerically = on
	r.MarkOptionsMoved()
}

// TracesEachSourcedFile reports whether this shell writes one trace line as
// it enters a file it is sourcing.
//
// Off with nothing said. One shell in the panel has the switch and calls it
// `setopt sourcetrace`, and what it writes is the ordinary trace prefix with
// the literal word `<sourcetrace>` where a traced command's words would go —
// so it is the prefix writer aimed at an event rather than at a command, and
// `PS4` decides it exactly as it decides an `xtrace` line's.
//
// Measured on zsh 5.9.2 (`/opt/homebrew/bin/zsh`, `-f`), 2026-09-26, from a
// script file in a directory holding `lib.zsh`:
//
//	setopt sourcetrace; . ./lib.zsh   +./lib.zsh:1> <sourcetrace>
//	setopt sourcetrace; source lib.zsh  +lib.zsh:1> <sourcetrace>
//	PS4='@%N:%i> ' with it on          @./lib.zsh:1> <sourcetrace>
//	an empty file                      the line is still written
//	a file that does not exist         nothing but the open's own complaint
//	`eval 'print hi'`                  nothing
//	a function call, a subshell        nothing
//	unsetopt sourcetrace               nothing
//
// So the event is a file being **entered**, it is named as the script wrote
// it, and its line is 1 — which the second row is what says: `source
// lib.zsh` with no `./` writes the operand back unchanged rather than a path
// the shell resolved. With `xtrace` on as well the line lands between the
// `. ./lib.zsh` the caller traced and the first command of the file, which is
// the moment it is written here (#4550).
func (r *Runner) TracesEachSourcedFile() bool { return r.tracesEachSourcedFile }

// SetTracesEachSourcedFile moves it, for a dialect naming the capability —
// `setopt sourcetrace` is the only name the panel has for it.
func (r *Runner) SetTracesEachSourcedFile(on bool) {
	r.tracesEachSourcedFile = on
	r.MarkOptionsMoved()
}

// EvalTextHasALocationOfItsOwn reports whether text handed to `eval` is a
// place: its own line numbering, and its own name where the dialect writes
// one.
//
// On with nothing said, which is why the field behind it stores the
// deviation. Every shell in the panel starts here — what one of them has is
// a name for turning it off, `unsetopt evallineno`, and that name reaches
// **both** halves at once rather than the parameter alone. Measured on zsh
// 5.9.2 (`/opt/homebrew/bin/zsh`, `-f`), 2026-09-26, from a script file whose
// `eval` is on line 2 and whose text is two lines:
//
//	                                       switch on      switch off
//	eval $'print $LINENO\nprint $LINENO'   1 then 2       2 then 2
//	a command not found on the text's
//	  second line                          (eval):2:      <script>:2:
//
// The two rows are one fact and not two, and the vendor manual for the option
// says so in as many words: it names `$LINENO`, the `%i` prompt escape and
// the `%N` escape that writes `(eval)` in place of the script's name. So a
// switch that moved only the parameter would leave the shell reporting a
// location its own `$LINENO` disagreed with.
//
// **It is off that is the deviation, and the on state is already right**,
// which is what keeps this narrow: the first column above is what this shell
// already did in every dialect (#4551).
//
// Not an axis, for RefusesABadPatternWhenGlobbing's reason: the columns do
// not disagree about a default here — Semantics.EvalTextContinuesTheCallersLines
// is the axis where they do, and it decides how the text's *own* numbering is
// anchored rather than whether the text has one.
func (r *Runner) EvalTextHasALocationOfItsOwn() bool {
	return !r.evalTextKeepsTheCallersLocation
}

// SetEvalTextHasALocationOfItsOwn moves it, in the positive direction the
// getter reads. A dialect whose name for this is the positive — zsh's
// `evallineno`, which is on — passes the option's own sense straight through.
func (r *Runner) SetEvalTextHasALocationOfItsOwn(on bool) {
	r.evalTextKeepsTheCallersLocation = !on
	r.MarkOptionsMoved()
}

// ErrExitEntersACommandSubstitution reports whether the shell a `$(…)` body
// runs in holds `set -e` — `shopt inherit_errexit` under its bash name.
//
// A read of Semantics.ErrExitEntersACommandSubstitution rather than a second
// piece of state, and that is the measurement rather than a convenience. The
// option and the mode are one thing in bash: `set -o posix` leaves `shopt
// inherit_errexit` reporting `on`, and `set +o posix` leaves it on, so a
// separate bit would have had to be kept in step with the mode in both
// directions and would have drifted in the second.
//
// Unanswered reads as off, which is the reading the getter's own name asks
// for — a shell that has never been told is not a shell that inherits — and
// it is unreachable from the one dialect that has the name anyway.
func (r *Runner) ErrExitEntersACommandSubstitution() bool {
	return r.sem().ErrExitEntersACommandSubstitution == Yes
}

// SetErrExitEntersACommandSubstitution moves it, for a dialect naming the
// switch — `shopt -s inherit_errexit` is the only name the panel has for it,
// and it travels both ways: `shopt -u inherit_errexit` in a bash invoked as
// `sh` puts the shell back where plain bash starts.
func (r *Runner) SetErrExitEntersACommandSubstitution(on bool) {
	a := No
	if on {
		a = Yes
	}
	r.swapSemantics(func(s *Semantics) {
		s.ErrExitEntersACommandSubstitution = a
	})
}

// FdVariableDescriptorOutlivesTheCommand reports whether the descriptor a
// `{name}>file` redirection picked is still open once the command carrying it
// has ended — bash's `varredir_close` read the way round the shell behaves
// rather than the way round the option is named.
//
// One shell in the panel names the question and it names the *closing*:
// `shopt -s varredir_close` asks for the descriptor to be taken back. So the
// table inverts and this does not, for the reason CompletesEmptyCommandWord
// gives — there is exactly one place in the program where the sense of the
// bit is decided.
//
// It is a permission and not a behavior: whether such a descriptor outlives
// its command at all is Semantics.FdVariableOutlivesTheCommand, and this can
// only turn that down. A dialect whose axis already closes the descriptor is
// unaffected by the name being set.
func (r *Runner) FdVariableDescriptorOutlivesTheCommand() bool {
	return !r.fdVarClosedWithTheCommand
}

// SetFdVariableDescriptorOutlivesTheCommand moves it, in the positive
// direction the getter reads.
func (r *Runner) SetFdVariableDescriptorOutlivesTheCommand(on bool) {
	r.fdVarClosedWithTheCommand = !on
}
