// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// What a subshell knows about the jobs its parent started.
//
// A real shell forks, and the child gets whatever the parent's job table was
// at that instant or nothing at all, depending on what the shell chooses to
// do on the far side of the fork. We do not fork: a subshell here is a cloned
// Runner in the same process, so the table arrives by simply being copied
// along with everything else. That is the failure mode this file exists for —
// inheriting the parent's jobs is not a decision anything made, it is what
// happens when nobody decides, and `jobs -p | cat` in a script quietly listed
// the wrong thing.
//
// The panel does not agree on the answer, so it is an axis. What it does agree
// on is that a `&` job sees nothing, which is why that boundary is not asked
// about: measured, `sleep 1 & (sleep 0.2; jobs -p) & wait` prints nothing in
// all four.

// SubshellJobTable is what a subshell sees of the jobs its parent started.
type SubshellJobTable int

const (
	// SubshellJobTableUnspecified is no answer, and is refused like any
	// other.
	SubshellJobTableUnspecified SubshellJobTable = iota

	// SubshellJobsCleared gives a subshell none of the parent's jobs,
	// whatever the subshell was made for: dash and zsh.
	//
	// `sleep 1 & jobs -p | cat` and `sleep 1 & (jobs -p)` both print nothing
	// there, and so does `echo "<$(jobs -p)>"`. A job the subshell starts for
	// itself is its own and is listed, which is what says the table is
	// emptied rather than disabled.
	SubshellJobsCleared

	// SubshellJobsKept gives every subshell the parent's jobs: ksh93.
	//
	// Every boundary measured lists them — `( … )`, a pipeline element, a
	// group in a pipeline, a function in a pipeline, `$( … )` and `<( … )`.
	SubshellJobsKept

	// SubshellJobsKeptOutsideACompound keeps them where the subshell was made
	// for a simple command or for a substitution, and clears them where it
	// was made for a compound command: bash.
	//
	//	sleep 1 & jobs -p | cat        → the pid
	//	sleep 1 & echo "<$(jobs -p)>"  → the pid
	//	sleep 1 & cat <(jobs -p)       → the pid
	//	sleep 1 & (jobs -p); echo T    → nothing
	//	sleep 1 & { jobs -p; } | cat   → nothing
	//	sleep 1 & for i in 1; do jobs -p; done | cat → nothing
	//
	// The `; echo T` on the fourth is load-bearing and is why the shape is
	// this and not the reverse: without it dash prints the pid too, because
	// a `( … )` that is the last thing a script does need not be a subshell
	// at all. Measured, `(jobs -p); echo T` is nothing in dash and `(jobs
	// -p)` alone is the pid.
	//
	// Two further rows are measured and deliberately not modeled: bash also
	// clears the table for a *function* and for `eval` used as a pipeline
	// element, both of which are simple commands as far as any syntax can
	// tell. Modeling that would mean the boundary changing kind partway
	// through running the command it was made for, which is a worse thing to
	// own than two rows of a table, and the rows are recorded in
	// docs/spec/semantics.md rather than guessed at.
	SubshellJobsKeptOutsideACompound

	// SubshellJobsKeptUnderTheMonitor keeps them in every subshell of a
	// shell whose monitor is on, and clears them in every subshell of a
	// shell whose monitor is off: zsh.
	//
	// **The monitor is the noun, and it is not the same noun as "an
	// interactive shell".** The bug this value was added for (#4538) was
	// filed as a fact about an interactive shell, and the two agree almost
	// everywhere because zsh turns the monitor on for an interactive shell
	// and refuses `set -m` without a terminal. They are told apart by
	// holding one fixed and moving the other, which is the only way a rule
	// keyed on the wrong one of two nouns is ever caught. Measured
	// 2026-09-25 against zsh 5.9.2 on a pseudo-terminal, `sleep 3 & (jobs);
	// jobs`:
	//
	//	interactive  monitor   `(jobs)`
	//	no           off       nothing
	//	no           **on**    **the row**   zsh -fm script
	//	yes          **off**   **nothing**   zsh -fi, unsetopt monitor
	//	yes          on        the row
	//
	// The answer moves with the monitor in both rows where interactivity is
	// held fixed, and does not move with interactivity in either row where
	// the monitor is. So it is read from Runner.monitor and nothing here
	// asks whether there is a person at the other end.
	//
	// And it is not keyed on the subshell's *shape* either, which is the
	// other candidate noun and the one the three values above are about.
	// Measured the same day with the monitor on, all twelve boundaries list
	// the parent's jobs — `( … )`, `$( … )`, a backquoted substitution,
	// `<( … )`, a simple command and a group and a loop and a function and a
	// nested `( … )` as pipeline elements, a function called in `( … )`, and
	// both spellings of a `&` job's own body. With the monitor off, none of
	// them do. One switch, twelve rows.
	//
	// **A `&` body is included**, which is the one place this value parts
	// from the shape of inheritJobs below: the other three answers clear a
	// background body's table before the axis is reached, on the measured
	// grounds that the panel agreed there. It agrees with the monitor off
	// and not with it on — `sleep 5 & ( jobs ) &` writes the row in zsh 5.9.2
	// under `-fm` and writes nothing in bash 5.3.20, ksh93u+, dash and
	// BusyBox ash under `-m`. So the unanimity was a fact about the shells
	// that do not move, measured in the state where the one that moves has
	// not moved.
	//
	// The jobs are **listed and not manipulable**, which is the same split
	// the issue's own brief drew: measured in a subshell of a `-fm` zsh,
	// `jobs`, `jobs -l`, `jobs -p` and `jobs %2` all write the parent's rows
	// with their numbers, their `+`/`-` markers and their states intact, and
	// `kill -0 %1` succeeds — while `wait %2` and `disown %1` answer
	// `can't manipulate jobs in subshell` at 1, `fg` and `bg` answer
	// `no job control in this shell.` at 1, `wait` alone answers 0 without
	// waiting for anything, and `wait "$pid"` answers `pid N is not a child
	// of this shell` at 127. See Runner.jobsInherited, which is what holds
	// that apart.
	SubshellJobsKeptUnderTheMonitor

	// SubshellJobsKeptForALoneJobsCommand keeps them only where the body the
	// subshell was made for is nothing but one simple command written
	// `jobs`, and clears them everywhere else: BusyBox ash.
	//
	// The noun is the *body*, not the boundary. Measured 2026-10-03 in the
	// pinned image, `sleep 0.4 &` and then:
	//
	//	jobs -p | cat, $(jobs -p), `jobs -p`         the pid
	//	{ jobs -p; } | cat, { { jobs -p; }; } | cat  the pid
	//	x=1 jobs -p 2>/dev/null | cat, jobs -p | cat | cat  the pid
	//	(jobs -p), ( jobs -p ) | cat, jobs -p & …    nothing
	//	f | cat with f running jobs -p                nothing
	//	{ echo a; jobs -p; } | cat, $(echo a; jobs -p)  nothing
	//	$j -p | cat with j=jobs, "jobs" -p | cat     nothing
	//	command jobs -p | cat                        nothing
	//	$(jobs -p | cat), $(echo "$(jobs -p)")       nothing
	//
	// The last row is the same rule one level down: the substitution's body
	// is a pipeline, so the substitution clears the table, and the `jobs`
	// element inside it keeps an empty one. It is the same reading the
	// shell gives a lone `trap` — see Semantics.ALoneTrapCommandKeepsTrapListing
	// and loneCommandNamed, which both answers share.
	SubshellJobsKeptForALoneJobsCommand
)

func (t SubshellJobTable) String() string {
	switch t {
	case SubshellJobsCleared:
		return "cleared"
	case SubshellJobsKept:
		return "kept"
	case SubshellJobsKeptOutsideACompound:
		return "kept outside a compound"
	case SubshellJobsKeptUnderTheMonitor:
		return "kept under the monitor"
	case SubshellJobsKeptForALoneJobsCommand:
		return "kept for a lone jobs command"
	}
	return "unspecified"
}

// jobBoundary is what a runner was cloned for, as far as the parent's job
// table is concerned.
//
// A separate question from trapContext, which splits the same clones a
// different way: `( … )` and `$( … )` are one boundary for a trap listing and
// two for a job table, and a pipeline element is its own for both but for
// unrelated reasons. Two names rather than one with two meanings.
type jobBoundary uint8

const (
	// jobBoundaryCompound is `( … )` and any compound command run as a
	// pipeline element — a group, a loop, a conditional, a nested subshell.
	jobBoundaryCompound jobBoundary = iota

	// jobBoundarySimple is a simple command run as a pipeline element.
	jobBoundarySimple

	// jobBoundarySubstitution is `$( … )`, a backquoted substitution, and
	// process substitution.
	jobBoundarySubstitution

	// jobBoundaryBackground is a `&` job or a coprocess, where the panel is
	// unanimous and the axis is not consulted.
	jobBoundaryBackground
)

// inheritJobs settles what this cloned runner may see of the jobs the runner
// it was cloned from had started.
//
// Called at every clone site rather than inside clone, because clone cannot
// know what it is being cloned for and this is exactly that question. The
// answer is read only when the parent had a job to disagree about, which
// keeps a script that never backgrounded anything off the axis entirely.
func (r *Runner) inheritJobs(kind jobBoundary) {
	r.inheritJobsFor(kind, false)
}

// inheritJobsFor is inheritJobs for a boundary whose body may be nothing but
// `jobs`, which one dialect reads: see SubshellJobsKeptForALoneJobsCommand.
func (r *Runner) inheritJobsFor(kind jobBoundary, loneJobs bool) {
	// The memory of the jobs this shell has already waited out is never
	// inherited, whatever the table does. It is not the table — nothing lists
	// it and no `%` spec reaches it — and it answers one question only: a
	// second `wait` for an id *this* shell reaped. A body a real shell would
	// have forked reaped none of them, so it goes before the axis below is
	// even reached, and a shell that never backgrounded anything stays off
	// that axis exactly as it did. See Runner.reaped.
	r.reaped = nil
	// And the dropped ones, for the same reason: a forked body dropped none.
	r.dropped = nil
	// And the listed ones: a forked body listed none.
	r.listed = nil
	if len(r.jobs) == 0 {
		return
	}
	// The field rather than the accessor, and only to ask whether this is the
	// one answer that has something to say about a `&` body. The accessor
	// *complains* where the axis is unanswered, and asking it here would
	// raise that complaint at a boundary the axis has never been consulted
	// at — which is every background job in a shell that has not chosen. See
	// SubshellJobsKeptUnderTheMonitor, which measured the unanimity the early
	// return below rests on and found it was a fact about the shells whose
	// monitor was off, so the one shell that moves has to be let past it.
	if r.sem().SubshellJobTable == SubshellJobsKeptUnderTheMonitor {
		if r.monitor {
			r.jobsInherited = true
			return
		}
		r.jobs, r.jobOrder = nil, nil
		return
	}
	if kind == jobBoundaryBackground {
		r.jobs, r.jobOrder = nil, nil
		return
	}
	switch r.subshellJobTable() {
	case SubshellJobsKept:
	case SubshellJobsKeptOutsideACompound:
		if kind == jobBoundaryCompound {
			r.jobs, r.jobOrder = nil, nil
		}
	case SubshellJobsKeptForALoneJobsCommand:
		if !loneJobs {
			r.jobs, r.jobOrder = nil, nil
		}
	default:
		// Cleared, and the unspecified answer with it: a runner that has
		// already complained must not then go on to show the parent's jobs
		// as though it had been told to.
		r.jobs, r.jobOrder = nil, nil
	}
}

// subshellJobTable resolves the axis, having been asked only where there is a
// job for the subshell to disagree about.
func (r *Runner) subshellJobTable() SubshellJobTable {
	t := r.sem().SubshellJobTable
	if t == SubshellJobTableUnspecified {
		r.errf("%s\n", r.diag().Report(r.name(), r.line,
			r.unanswered("jobs in a subshell")))
		r.status = 2
		r.unspecified = true
	}
	return t
}

// pipelineJobBoundary reads a pipeline element's shape, because one dialect's
// answer turns on it: `jobs -p | cat` lists the parent's jobs where `{ jobs
// -p; } | cat`, `(jobs -p) | cat` and `for i in 1; do jobs -p; done | cat` do
// not, and the only difference between them is that the first is a simple
// command.
func pipelineJobBoundary(cmd syntax.Command) jobBoundary {
	if _, simple := cmd.(*syntax.SimpleCmd); simple {
		return jobBoundarySimple
	}
	return jobBoundaryCompound
}

// refuseAJobThisShellDidNotStart is what the verbs that would *act* on a job
// answer in a subshell holding nothing but its parent's.
//
// Listing and acting are different surfaces and they part exactly here. The
// one dialect that inherits a job table into a subshell does not hand the
// subshell any power over it — measured 2026-09-25 in a subshell of a zsh
// 5.9.2 started `-fm`, `wait %2` and `disown %1` both answer
// `<script>:wait:N: can't manipulate jobs in subshell` at 1 where `jobs %2`
// on the same line writes the row.
//
// It matters here more than it does there, and for a reason no measurement
// shows: a real shell forked, so the worst its subshell could do to the
// parent's jobs was nothing. A subshell here is a cloned Runner in the same
// process and the *Job values are the parent's own, so a `wait` that got
// through would reap the parent's job out from under it and a `fg` would
// resume it and wait it out. Measured on a branch that kept the table and
// left these verbs open: `( wait %2 )` and `( fg %1 )` in a shell with three
// running jobs left the parent listing one.
func (r *Runner) refuseAJobThisShellDidNotStart(name string) int {
	d := r.diag()
	r.diagf("%s\n", Wording(d.JobsNotManipulableInASubshell,
		"%[1]s: can't manipulate jobs in subshell", name))
	return orDefault(d.JobsNotManipulableInASubshellStatus, 1)
}

// runAsItsOwnJob arms the one dialect's reading of a `( … )`: the subshell
// holds a job number itself, so the jobs it starts are numbered from two, and
// it never moves the current-job marker — the `+` and `-` stay on the numbers
// the parent's were on.
//
// Called on the *clone*, with the runner it was cloned from, and called
// unconditionally rather than from inheritJobs: it holds for a subshell whose
// parent had no job at all, which is exactly the case inheritJobs returns
// early on. Measured, `( sleep 2 & print ${(kv)jobstates} )` in a shell with
// no other job numbers that job 2.
//
// Only where the body really is parentheses. The boundaries that number from
// two are `( … )`, `( … ) | cat`, `$( … )`, a backquoted substitution,
// `<( … )` and `( … ) &`; `{ … } | cat` and `{ … } &` number from one. See
// Semantics.SubshellIsAJobInItsOwnTable, which carries both grids.
func (r *Runner) runAsItsOwnJob(parent *Runner) {
	if parent.sem().SubshellIsAJobInItsOwnTable != Yes {
		return
	}
	r.ownJobsStartAtTwo = true
	r.subshellSelfWaited = false
	r.inheritMarksAsNumbers(parent)
}

// inheritMarksAsNumbers takes the parent's `+` and `-` as the numbers they
// were on at the fork, which is all a forked body knows of them: nothing it
// does moves them. See Semantics.SubshellIsAJobInItsOwnTable.
func (r *Runner) inheritMarksAsNumbers(parent *Runner) {
	// The marks, as numbers. Taken from the parent because the rows
	// themselves may be about to go: which job was current is a fact about
	// the fork, and it outlives the table it was read from.
	current, previous := parent.markedJobs()
	if current != nil {
		r.inheritedCurrentJob = current.num
	}
	if previous != nil {
		r.inheritedPreviousJob = previous.num
	}
	if parent.marksByNumber {
		// The numbers themselves, where a marker is on a number no job
		// holds — which markedJobs answers as the empty slot, numbered
		// nothing. Measured 2026-10-02 on zsh 5.9.2: after `f() { sleep 0 &
		// wait }; f` leaves the `+` on f's number, a later `( wait %% )` is
		// 0, where with no history it is `no current job`.
		r.inheritedCurrentJob, r.inheritedPreviousJob = parent.markCurrent, parent.markPrevious
	}
}

// runAsAForkedBody arms any other body the one dialect forks — a pipeline
// element, a `&` job's body — that is not parentheses. Its markers are the
// parent's numbers and never move, as a `( … )`'s are; what differs is the
// numbering, which turns on whether the parent holds a job numbered one.
// Measured 2026-10-02 on zsh 5.9.2 under `-f -c`, `J` standing for `sleep
// 0.3 & sleep 0.3 & print ${(kv)jobstates}` and n for the parent's running `&`
// jobs before the element:
//
//	                          n=0           n≥1
//	{ J } | cat, { J } & …    2 ::, 3 ::    1, 2, marked where the parent's
//	f | cat (f's body is J)   the same      +/- numbers fall
//	if true; then J; fi | cat 2, 3          2, 3
//	{ if true; then J; fi } | cat
//	                          3, 4          2, 3
//
// and with the parent holding job 2 alone — 1 ended and noticed — the body
// numbers 2 and 3 as for n=0, while with job 1 alone it numbers 1 and 2. So
// where the parent has no job one, the body is a job of its own exactly as
// parentheses are: it holds number one itself, `jobs %1` and `wait %1` pass
// over it at 0, and its own command takes no further slot. Where the parent
// has one, the body holds nothing and a command in it takes a slot only where
// it would inside parentheses (an `if`, not a brace group or a call).
func (r *Runner) runAsAForkedBody(parent *Runner, body syntax.Command) {
	if parent.sem().SubshellIsAJobInItsOwnTable != Yes {
		return
	}
	if _, simple := body.(*syntax.SimpleCmd); simple {
		// A simple command is not a job of its own: what holds number one,
		// where the parent has none, is the command — a function call or an
		// `eval` takes it as it would in the shell, and a builtin takes
		// nothing. `f | cat` numbers f's job 2 and `jobs %1` in f is 0,
		// where `jobs %1 | cat` is `%1: no such job`, and `eval "sleep 1 &
		// jobs" | cat` is [2]. See Runner.bodySlotLookup.
		r.marksFrozen = true
		r.subshellSelfWaited = false
		r.inheritMarksAsNumbers(parent)
		if parent.jobByNumber(1) == nil {
			r.commandSlotHeld, r.slotOneIsTheBody = false, true
		}
		return
	}
	if parent.jobByNumber(1) == nil {
		r.runAsItsOwnJob(parent)
		r.bodyHoldsNoSlot = body
		return
	}
	r.marksFrozen = true
	r.subshellSelfWaited = false
	r.inheritMarksAsNumbers(parent)
}

// forkedBodyOf is the command a `&` job's fork runs as itself, where there is
// one: a pipeline of one, not negated.
func forkedBodyOf(st *syntax.Stmt) syntax.Command {
	p, single := st.Expr.(*syntax.Pipeline)
	if !single || p.Negated || len(p.Cmds) != 1 {
		return nil
	}
	return p.Cmds[0]
}

// settleFrozenMarks moves a forked body's inherited `+` off a number no job
// holds, where the body has a job for it to go to — which the shell does when
// something reads the table: a listing, or a spec looked up by `jobs`,
// `wait`, `kill` and the rest. `${jobstates}` reads the marks as they stand.
//
// The `+` goes to the `-` where that is a job, and to the highest job
// otherwise; the `-` then goes to the highest other job, or — in parentheses,
// which are a job of their own — to the parentheses themselves. Measured
// 2026-10-02 on zsh 5.9.2 under `-f -c`, the parent holding n `sleep 2 &`
// jobs and the body k of its own, `${(kv)jobstates}` before and after the
// read (#5429):
//
//	( … ), n=3 k=1   2 -        → 2 +          and `jobs %-` is 0
//	( … ), n=4 k=1   2          → 2 +          and `jobs %-` is 0
//	( … ), n=4 k=2   2, 3 -     → 2 -, 3 +
//	( … ), n=5 k=2   2, 3       → 2 -, 3 +
//	( … ), n=5 k=3   2, 3, 4 -  → 3 -, 4 +
//	{ … } | cat, n=2 k=1   1 -  → 1 +          and `jobs %-` is no previous job
//	{ … } | cat, n=3 k=2   1, 2 - → 1 -, 2 +
//
// for `jobs`, `jobs %%`, `jobs %-`, `jobs %2` and `kill -0 %%` alike, where
// a `:` moves nothing.
func (r *Runner) settleFrozenMarks() {
	if !r.ownJobsStartAtTwo && !r.marksFrozen {
		return
	}
	if len(r.jobs) == 0 || r.inheritedCurrentJob == 0 || r.jobByNumber(r.inheritedCurrentJob) != nil {
		// No `+` to move, or one on a job.
		return
	}
	if r.ownJobsStartAtTwo && r.inheritedCurrentJob == 1 {
		// Or one on the parentheses themselves: `sleep 2 & ( sleep 1 &
		// jobs ) | cat` lists the body's job unmarked.
		return
	}
	current := r.inheritedPreviousJob
	if r.jobByNumber(current) == nil {
		current = r.highestJobBut(0, false)
	}
	previous := r.highestJobBut(current, false)
	if previous == 0 && r.ownJobsStartAtTwo {
		// The parentheses, which `%-` then passes over at 0.
		previous = 1
	}
	r.inheritedCurrentJob, r.inheritedPreviousJob = current, previous
}
