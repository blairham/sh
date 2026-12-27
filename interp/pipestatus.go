// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// The statuses of the commands a pipeline just ran.
//
// `$?` reports the last one, which is what makes `false | true` succeed and is
// the whole reason this exists: without it a script cannot tell that the first
// half failed. Every shell that has it produces the same values; what differs
// is what it is *called*, so the core keeps the record and a dialect names it
// — bash's PIPESTATUS and zsh's pipestatus, where ksh93 and dash have neither.
//
// It is not only for pipelines, despite the name. A single command records one
// element, and so does a compound one: after `if false | true; then :; fi` the
// record holds the `if`'s own status and not the pipeline inside it, because
// the `if` is the command that just ran.
//
// What does *not* record is the subject of the two axes below. zsh runs a bare
// assignment, `[[ … ]]` and `(( … ))` without making a job, and a job is what
// writes the record; bash writes it for all three. Neither shell is asked
// about a compound command, which records in both.

// SetPipelineStatus exposes the last pipeline's statuses under a name.
//
// A dialect calls it from Apply, the same seam that gives ksh93 `source` and
// takes `local` away. The name is all a dialect supplies; with none, the
// record is unreadable and the axes that govern it are never asked.
func (r *Runner) SetPipelineStatus(name string) { r.pipeStatusName = name }

// SetPromptStatus is the status a prompt sets for a line that ran nothing: a
// line abandoned with ^C, or one the parser refused.
//
// Where the record is written as well is the dialect's answer — see
// Semantics.PromptStatusWritesThePipelineRecord. One method for both callers
// so that the two cannot disagree about it, which they did: the refusal set
// `$?` and left bash's PIPESTATUS holding the pipeline before it.
func (r *Runner) SetPromptStatus(status int) {
	r.status = status
	if (r.pipeStatusName != "" || r.pipeStatusLocal != "") && r.sem().PromptStatusWritesThePipelineRecord {
		r.recordPipeStatus([]int{status})
	}
}

// keptStatus is `$?` and the pipeline record behind it, kept to be put back.
//
// The two are one thing and move together. A hook, a trap's action, any
// commands the shell runs on its own account between the command a person
// typed and the line they read its answer on, set both — so whatever puts
// the status back puts the record back with it, or the next `${PIPESTATUS[@]}`
// reads the hook's pipeline under the command's status. There is one helper
// so that no caller can keep only half: FireChain kept only the status, and
// precmd and PROMPT_COMMAND clobbered the record for it (#5889).
type keptStatus struct {
	status int
	pipe   []int
}

// keepStatus takes the pair as it stands.
func (r *Runner) keepStatus() keptStatus { return keptStatus{r.status, r.pipeStatus} }

// putStatusBack restores a pair keepStatus took. The record is a slice
// recordPipeStatus never writes into, so holding its header is holding it.
func (r *Runner) putStatusBack(k keptStatus) { r.status, r.pipeStatus = k.status, k.pipe }

// recordPipeStatus keeps what a pipeline's elements reported.
//
// Called before `!` inverts anything, which is measured: after
// `! false | true` the record holds 1 and 0 rather than the status the
// pipeline ended up with.
//
// No check that a dialect named the record: keeping one nothing can read is
// invisible, and a guard no test can distinguish is not worth the line. The
// check that matters is in recordSingleStatus, where it stops an axis being
// asked in a shell that could not observe the answer.
// WritePipelineStatus is a script's write to the record, for the dialect whose
// name for it takes one: each value is read as C's atoi reads a number — the
// leading digits, so `1+1` is 1, `x` and the empty string are 0. Measured
// 2026-10-05 on zsh 5.9.2 after `true|false`: `pipestatus[1]=9` is `9 1`,
// `pipestatus[3]=9` is `0 1 9`, `pipestatus[1]=1+1` is `1 1`, `pipestatus=5`
// is `5` and `pipestatus=2*3` is `2` (#6088).
func (r *Runner) WritePipelineStatus(values []string) {
	st := make([]int, len(values))
	for i, v := range values {
		st[i] = leadingNumber(v, false)
	}
	r.recordPipeStatus(st)
}

func (r *Runner) recordPipeStatus(statuses []int) {
	if r.pipeStatusLocal != "" {
		r.recordIntoAPipeStatusLocal(statuses)
	}
	// A fresh slice rather than the old one refilled. A subshell clones the
	// runner by value, which copies the slice header and leaves both sharing
	// one backing array — so two subshells in the same pipeline, running at
	// once, each recorded their own status over the other's. The race
	// detector found it; the reuse was saving one allocation per pipeline.
	//
	// A record of one ordinary status is shared rather than built: every
	// command a script runs writes one, so building it was an allocation per
	// command (#6353), and a shared record is safe for the reason a fresh one
	// was needed above — nothing writes into the record once it is made.
	if len(statuses) == 1 && statuses[0] >= 0 && statuses[0] < len(singleStatusRecords) {
		r.pipeStatus = singleStatusRecords[statuses[0]][:]
		return
	}
	r.pipeStatus = append([]int(nil), statuses...)
}

// recordIntoAPipeStatusLocal writes a record into the local standing over the
// record's name, where that local is an indexed array — see
// ProducedDeclaration.LocalArrayTakesTheRecord for the measurement. A
// valueless `local -a` holds no array yet and is not written; neither is a
// scalar or a table.
func (r *Runner) recordIntoAPipeStatusLocal(statuses []int) {
	held, ok := r.arraysLookup(r.pipeStatusLocal)
	if !ok || r.assocDeclared(r.pipeStatusLocal) {
		return
	}
	out := NewArray(len(statuses))
	i := 0
	for pos := range held.All() {
		if i == len(statuses) {
			break
		}
		out.Set(pos, Scalar(itoa(statuses[i])))
		i++
	}
	for ; i < len(statuses); i++ {
		out.Set(i, Scalar(itoa(statuses[i])))
	}
	r.arraysPut(r.pipeStatusLocal, out)
}

// singleStatusRecords is the record of a pipeline of one, for every status a
// command can exit with. Read only: see recordPipeStatus.
var singleStatusRecords = func() (t [256][1]int) {
	for i := range t {
		t[i][0] = i
	}
	return t
}()

// recordSingleStatus is recordPipeStatus for a pipeline of one.
//
// The name check is load-bearing rather than thrift: without it the axes
// below would be asked for every `x=1` in a shell that has no name for the
// record, and the bare core would refuse an assignment over a difference
// nothing in that shell could see.
//
// A leading `!` records whatever the answer, and the status it records is the
// one from before the inversion — `! x=1` and `! [[ a = a ]]` both leave a
// one-element record holding 0 in zsh, where the un-negated forms leave the
// pipeline's elements alone. Measured, and it is the same reason a
// redirection records: `!` makes a pipeline of the thing, and zsh writes the
// record for a pipeline.
//
// This is one function and not three because the three constructs share the
// escape hatch, not only the shape of the question. Splitting them is how a
// `[[ … ]]` helper would come to know about `!` while the assignment it was
// copied from did not.
func (r *Runner) recordSingleStatus(p *syntax.Pipeline) {
	if r.pipeStatusName == "" && r.pipeStatusLocal == "" {
		return
	}
	if !p.Negated && !r.countsForPipelineStatus(p.Cmds[0]) {
		return
	}
	r.recordPipeStatus([]int{r.singleStatusRecorded(p)})
}

// singleStatusRecorded is the status a pipeline of one writes down, which is
// not always the one it reported.
//
// The pre-inversion status in general — `! false` records 1 in both shells
// that keep a record — and the post-inversion one for the two constructs one
// dialect writes the record *after* negating. See
// Semantics.NegatedTestRecordsThePostNegationStatus, where the panel is
// measured.
//
// Asked only where the answer could differ: a pipeline with no `!` in front
// of it, and one whose command is anything but those two constructs, has one
// status and not two.
func (r *Runner) singleStatusRecorded(p *syntax.Pipeline) int {
	if !p.Negated || !isTestOrArithmetic(p.Cmds[0]) {
		return r.status
	}
	if !r.ask(r.sem().NegatedTestRecordsThePostNegationStatus,
		"a negated `[[ … ]]` recording the status after the negation") {
		return r.status
	}
	if r.status == 0 {
		return 1
	}
	return 0
}

// isTestOrArithmetic reports whether this command is one of the two the axis
// above is about. A redirection does not take it out of the pair, which is
// measured and is the difference from countsForPipelineStatus below: the
// record is written after the negation there whether or not the construct
// made a job.
func isTestOrArithmetic(c syntax.Command) bool {
	switch c.(type) {
	case *syntax.TestClause, *syntax.ArithCmdClause:
		return true
	}
	return false
}

// countsForPipelineStatus reports whether this command writes the record.
//
// A compound is answered from Runner.pipeCounts where it can be: see
// countsKeptForACompound. Everything else is read on the spot, because it is
// read from the command alone.
func (r *Runner) countsForPipelineStatus(c syntax.Command) bool {
	switch c.(type) {
	case *syntax.SimpleCmd, *syntax.TestClause, *syntax.ArithCmdClause, *syntax.FuncDecl:
		return r.countsForPipelineStatusRead(c)
	}
	return r.countsKeptForACompound(c)
}

// countsKeptForACompound is countsForPipelineStatusRead for a compound,
// kept per command for as long as the answers it was read under hold.
//
// In the dialect that reads a compound's body for the answer
// (CompoundPipelineStatusFromTheBody), a compound counts when anything in its
// body counts, and every compound the shell runs asked that again of its
// whole body each time it finished — a fact about the text and three answers
// of the vector, and the same every time. F-Sy-H's highlighter runs an `if`
// whose branches span six hundred lines, made mostly of `[[ … ]]`, `(( … ))`
// and bare assignments, none of which count there, so every word of every
// keystroke walked all of it again (#6423).
//
// Kept only where reading it says nothing: the body-reading policy, and the
// three axes it consults each answered Yes or No. An unanswered axis is
// refused out loud by Runner.ask every time it is reached, so a compound read
// under one is read every time, exactly as before. The table is this
// runner's and starts again when the answers move, when it is full, and in a
// copy of the runner — see clone.
func (r *Runner) countsKeptForACompound(c syntax.Command) bool {
	s := r.sem()
	if s.CompoundPipelineStatusRecord != CompoundPipelineStatusFromTheBody ||
		!answered(s.AssignmentUpdatesPipelineStatus) || !answered(s.ArrayAssignmentUpdatesPipelineStatus) ||
		!answered(s.TestAndArithmeticUpdatePipelineStatus) {
		return r.countsForPipelineStatusRead(c)
	}
	under := pipeCountsAnswers{
		assignment:      s.AssignmentUpdatesPipelineStatus,
		arrayAssignment: s.ArrayAssignmentUpdatesPipelineStatus,
		testAndArith:    s.TestAndArithmeticUpdatePipelineStatus,
	}
	if r.pipeCounts == nil || r.pipeCountsUnder != under || len(r.pipeCounts) >= pipeCountsKept {
		r.pipeCounts = make(map[syntax.Command]bool, 64)
		r.pipeCountsUnder = under
	}
	if counts, ok := r.pipeCounts[c]; ok {
		return counts
	}
	counts := r.countsForPipelineStatusRead(c)
	r.pipeCounts[c] = counts
	return counts
}

// answered reports whether an axis holds an answer rather than Unspecified.
func answered(a Answer) bool { return a == Yes || a == No }

// pipeCountsAnswers is the three axes a compound's answer was read under.
type pipeCountsAnswers struct {
	assignment, arrayAssignment, testAndArith Answer
}

// pipeCountsKept bounds Runner.pipeCounts. A program's compounds are a few
// hundred; text read again at run time — `eval` in a loop — is new commands
// every time, and would grow the table forever.
const pipeCountsKept = 4096

// countsForPipelineStatusRead is countsForPipelineStatus read from the command.
//
// Everything not named here does, in every shell that keeps a record at all,
// so nothing is asked about it. The three that are named are the three zsh
// runs without making a job; a redirection on any of them makes one, which is
// why each checks for that before it asks anything.
func (r *Runner) countsForPipelineStatusRead(c syntax.Command) bool {
	switch x := c.(type) {
	case *syntax.SimpleCmd:
		if len(x.Args) > 0 || len(x.Assigns) == 0 || len(x.Redirs) > 0 {
			return true
		}
		if r.ask(r.sem().AssignmentUpdatesPipelineStatus,
			"a bare assignment counting as a command for the pipeline status") {
			return true
		}
		// And the one kind of bare assignment the shell that says no to
		// the rest counts all the same. See
		// Semantics.ArrayAssignmentUpdatesPipelineStatus.
		for _, as := range x.Assigns {
			if as.IsArray {
				return r.ask(r.sem().ArrayAssignmentUpdatesPipelineStatus,
					"a bare array assignment counting as a command for the pipeline status")
			}
		}
		return false
	case *syntax.TestClause:
		if len(x.Redirs) > 0 {
			return true
		}
		return r.ask(r.sem().TestAndArithmeticUpdatePipelineStatus,
			"`[[ … ]]` counting as a command for the pipeline status")
	case *syntax.ArithCmdClause:
		if len(x.Redirs) > 0 {
			return true
		}
		return r.ask(r.sem().TestAndArithmeticUpdatePipelineStatus,
			"`(( … ))` counting as a command for the pipeline status")
	case *syntax.Group:
		return r.compoundCounts(x.Redirs, x.List)
	case *syntax.NamespaceClause:
		return r.compoundCounts(x.Redirs, x.List)
	case *syntax.IfClause:
		// The branches are read where they stand rather than gathered into a
		// list first, which was an allocation for every `if` with an `elif`.
		if decided, counts := r.compoundDecidedWithoutTheBody(); decided {
			return counts
		}
		if len(x.Redirs) > 0 {
			return true
		}
		if r.listCountsForPipelineStatus(x.Cond) || r.listCountsForPipelineStatus(x.Then) ||
			r.listCountsForPipelineStatus(x.Else) {
			return true
		}
		for _, e := range x.Elifs {
			if r.listCountsForPipelineStatus(e.Cond) || r.listCountsForPipelineStatus(e.Then) {
				return true
			}
		}
		return false
	case *syntax.LoopClause:
		return r.compoundCounts(x.Redirs, x.Cond, x.Body)
	case *syntax.ForClause:
		return r.compoundCounts(x.Redirs, x.Body)
	case *syntax.ForArithClause:
		return r.compoundCounts(x.Redirs, x.Body)
	case *syntax.RepeatClause:
		return r.compoundCounts(x.Redirs, x.Body)
	case *syntax.CaseClause:
		// The arms where they stand, for the `if`'s reason above.
		if decided, counts := r.compoundDecidedWithoutTheBody(); decided {
			return counts
		}
		if len(x.Redirs) > 0 {
			return true
		}
		for _, it := range x.Items {
			if r.listCountsForPipelineStatus(it.Body) {
				return true
			}
		}
		return false
	case *syntax.TryClause:
		return r.compoundCounts(x.Redirs, x.Try, x.Always)
	case *syntax.AnonFunc:
		// The body is one command rather than a list, and it is a *call*:
		// `() { :; }` runs where it stands, so its body is body here where a
		// named definition's is not.
		decided, counts := r.compoundDecidedWithoutTheBody()
		if decided {
			return counts
		}
		if len(x.Redirs) > 0 {
			return true
		}
		return x.Body != nil && r.countsForPipelineStatus(x.Body)
	case *syntax.FuncDecl:
		// A definition runs nothing, and **both** shells that keep a record
		// leave it alone for one: measured 2026-09-11, `false | true;
		// f() { :; }` is `1 0` in bash 5.3.15 and in zsh 5.9.2 alike. So this
		// is not the axis below — there is nothing for a dialect to answer —
		// and the body is not read either, which is the discriminating half:
		// `{ f() { :; }; }` leaves the record where `{ :; }` replaces it.
		return false
	}
	return true
}

// compoundCounts answers countsForPipelineStatus for a compound command,
// whose body is the answer where the dialect reads it.
//
// The redirection check comes first and is the same rule the bare assignment
// and the two tests follow: a redirection makes the job, so the record is
// written whatever the body holds.
func (r *Runner) compoundCounts(redirs []*syntax.Redirect, lists ...[]*syntax.Stmt) bool {
	if decided, counts := r.compoundDecidedWithoutTheBody(); decided {
		return counts
	}
	if len(redirs) > 0 {
		return true
	}
	for _, l := range lists {
		if r.listCountsForPipelineStatus(l) {
			return true
		}
	}
	return false
}

// compoundDecidedWithoutTheBody answers for the compound where the dialect
// needs no look at its body: the first result says the question is settled and
// the second is the answer.
//
// One place rather than at each call site, so a construct added to the switch
// above cannot ask the question a different way. It is asked **before** the
// redirection check, which is a change from when the axis had two values:
// a redirection made the job and so wrote the record under either answer, and
// under this one it does not — measured, `if false; then :; fi >/dev/null`
// leaves the condition's 1 rather than the `if`'s status. So the redirection
// is now the body-reading mechanism's rule rather than the axis's, and asking
// first is what lets the other mechanism say so.
func (r *Runner) compoundDecidedWithoutTheBody() (decided, counts bool) {
	switch r.compoundPipelineStatus() {
	case CompoundPipelineStatusFromWhatRan:
		// Nothing is written for the compound, so the record it leaves is
		// whatever ran inside it — which needs no cooperation here, since
		// every pipeline inside wrote its own as it ran.
		return true, false
	case CompoundPipelineStatusUnspecified:
		// Already reported. The safe direction is the one that writes.
		return true, true
	}
	return false, false
}

// listCountsForPipelineStatus reports whether anything in a list would write
// the record, by the same rules the list's statements would be judged by if
// each stood alone.
//
// Static: the list is read rather than run, which is the whole of #1931. An
// `if` whose condition is false still counts for what stands inside its
// `then`.
func (r *Runner) listCountsForPipelineStatus(list []*syntax.Stmt) bool {
	for _, st := range list {
		if st.Background {
			// Backgrounding makes a job of whatever it is, the same way a
			// redirection does.
			return true
		}
		if r.exprCountsForPipelineStatus(st.Expr) {
			return true
		}
	}
	return false
}

// exprCountsForPipelineStatus is listCountsForPipelineStatus for one
// and-or expression.
//
// A pipeline of more than one command, and one with a `!` in front of it,
// count whatever they hold: both are jobs in the shell this models, which is
// the same reading recordSingleStatus gives a negated pipeline standing alone.
func (r *Runner) exprCountsForPipelineStatus(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.BinaryExpr:
		return r.exprCountsForPipelineStatus(x.X) || r.exprCountsForPipelineStatus(x.Y)
	case *syntax.Pipeline:
		if x.Negated || len(x.Cmds) != 1 {
			return true
		}
		return r.countsForPipelineStatus(x.Cmds[0])
	}
	// A timed pipeline reports, and an expression this does not know is
	// counted rather than assumed away: the safe direction is the one that
	// writes the record, which is what every dialect but one does anyway.
	return true
}

// pipelineStatuses produces the record when the dialect's name is read.
//
// The second result says whether the name is produced at all, so a shell
// without one sees an ordinary — and absent — variable.
func (r *Runner) pipelineStatuses(name string) ([]string, bool) {
	if !r.namesTheProducedPipelineStatus(name) {
		return nil, false
	}
	out := make([]string, len(r.pipeStatus))
	for i, st := range r.pipeStatus {
		out[i] = itoa(st)
	}
	return out, true
}

// namesTheProducedPipelineStatus reports whether a name is the one this
// dialect calls the record, and whether the record is still reachable through
// it.
//
// Split out of [Runner.pipelineStatuses] rather than written a second time.
// The record is a **produced parameter** and it is the fourth kind: `Dynamic`,
// `DynamicArrays` and `DynamicAssocs` are the other three and are what
// [Runner.DynamicParameter], [Runner.ParameterIsNamed] and
// [Runner.ParameterNames] used to be the whole of. This one is held on a field
// of its own because the *record* is the core's and only the name is the
// dialect's, and those three unions did not know about it — so a shell could
// expand `$pipestatus`, answer `${+pipestatus}` with 1, and describe the same
// name as one it does not have (#4865). Two readings of one question
// disagreeing inside one shell is what said the gap was here and not in the
// description.
//
// `unset` is the axis, and it is asked here for the reason it was asked in the
// producer: in bash the producer outlives the removal and the next pipeline
// fills the name again; in zsh the name is gone for good. That is the opposite
// of what a produced *scalar* does, where unset ends it in both.
func (r *Runner) namesTheProducedPipelineStatus(name string) bool {
	if name == "" || name != r.pipeStatusName {
		return false
	}
	if r.attrHas(name, attrRemoved) &&
		r.ask(r.sem().UnsetEndsTheProducedPipelineStatus, "`unset` ending the produced pipeline status") {
		return false
	}
	return true
}

// removedForDescription reports whether `unset` has taken a name away *as far
// as a description is concerned*.
//
// One predicate and not five copies of `r.removed[name]`, which is what these
// sites were. Every one of them opened by answering "no such parameter" for a
// removed name, in front of anything that could ask a producer — and that is
// right for every producer in this engine but one. `unset RANDOM` and `unset
// LINENO` really do end those names, measured on bash 5.3.20 and matched here
// exactly; the pipeline record is the single exception, and whether it is one
// is [Semantics.UnsetEndsTheProducedPipelineStatus], which this asks. Five
// spellings of the same test is how the exception came to be missing from all
// five (#4877).
//
// The *read* already went through [Runner.pipelineStatuses] and was right
// throughout, which is what said the gap was in the description rather than
// in the producer.
func (r *Runner) removedForDescription(name string) bool {
	return r.attrHas(name, attrRemoved) && !r.namesTheProducedPipelineStatus(name)
}
