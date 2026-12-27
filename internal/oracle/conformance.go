// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package oracle

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Conformance grades an implementation against a reference shell over the
// whole corpus.
//
// This is what the harness was built for. The corpus already records what six
// real shells do with the whole corpus; pointing it at our own binary turns every
// one of them into a conformance test, with no new cases to write and no
// expectations to maintain by hand.
//
// It is deliberately separate from the drift golden. Drift asks whether the
// *panel* still behaves as recorded, and mixing in a column that is expected
// to fail would make that check useless while the implementation is young.

// Match is one case's verdict.
type Match struct {
	CaseID string
	Want   Result
	Got    Result
	OK     bool

	// Relaxed marks a verdict that needed Case.GradedOnRefusal to be a pass:
	// the two sides refused alike and worded it differently, and an exact
	// comparison would have called that a divergence.
	//
	// It is recorded per match rather than only counted, because a reader has
	// to be able to see *which* rows were forgiven. A relaxation nobody can
	// enumerate is indistinguishable from a score that is wrong.
	Relaxed bool
}

// Report is the outcome of a conformance run.
type Report struct {
	Against string
	Matches []Match
	Passed  int
	// WordingOnly counts cases that agree about everything but the words:
	// the same exit status *and* the same standard output, with only standard
	// error differing. Diagnostics are not specified by anything and no two
	// shells word them alike, so an exact-output score understates behavioral
	// agreement and this says by how much.
	//
	// It used to be the status alone, and that counted real divergence as
	// wording. A brace range that did not expand, an `$_` holding the wrong
	// word and a `~-` that stayed literal all exit 0 on both sides, and all
	// three were scored behavioral passes while printing something else on
	// standard output — 312 of the 778 non-exact cases across the five
	// dialect binaries on 2026-10-03. Standard output is behavior; only
	// standard error is wording.
	WordingOnly int

	// Relaxed counts the passes that needed Case.GradedOnRefusal. It is not a
	// second score but a discount on the first one, and it is printed for
	// that reason: a grading relaxation that does not appear in the report is
	// a way to make a diverging case look green, which is the thing this mode
	// must not become.
	Relaxed int

	Total    int
	Missing  []string
	NotBuilt bool
}

// RunConformance runs every case through the binary at path and compares it
// with the named reference shell.
//
// Cases the reference shells reject are skipped: what an implementation does
// with input that is not valid shell is a separate question from whether it
// agrees about input that is.
// graded reports whether a case can grade an implementation.
//
// Only one thing disqualifies a case: a reference that answers differently on
// different runs, which would move the score without the implementation having
// changed.
//
// SyntaxError used to disqualify one too, and should not have. A rejection is
// as deterministic as an acceptance, and its wording is exactly what the
// Diagnostics vector exists for — so excluding those cases left a whole vector
// ungraded and a report of 100% silent about it. Nine real gaps were hiding
// behind it when this was changed.
func graded(c Case) bool { return !c.ReferenceRaces }

// matches reports whether the implementation did what the reference did.
//
// Each stream on its own: matching a merge would let an implementation that
// writes its diagnostics to standard output score as agreeing with a shell
// that writes them to standard error.
//
// And the end, which is a status *or* a signal rather than only a status. A
// process a signal killed has no exit status, so both sides answer -1 for it
// — which made a shell killed by SIGINT, a shell killed by SIGKILL and a
// shell that hung until the harness gave up all score as the same behavior.
func matches(want, got Result) bool {
	return want.Stdout == got.Stdout && want.Stderr == got.Stderr && sameOutcome(want, got)
}

// refused reports whether a run is a refusal: it ended badly, and it said so.
//
// Both halves are required, and the second is the one the merged capture
// could not have asked for. "Exited nonzero" alone is any failure, including
// a script that ran and whose last command was false; a shell that *declined*
// also writes a diagnostic, and a diagnostic belongs on standard error. So
// this is the precise form of a claim the harness could previously only
// approximate — and it is a claim about behavior rather than about wording,
// which is what makes it safe to grade on.
//
// A timeout is not a refusal. A shell that never finished did not decline
// anything; it is the one outcome that must never be forgiven, because the
// case that hangs is the case that has stopped measuring.
func refused(r Result) bool {
	return !r.TimedOut && (r.Status != 0 || r.Signal != 0) && r.Stderr != ""
}

// declined is the weaker claim: it complained and it produced nothing, but it
// did not say so in its exit status.
//
// It is not a grading rule and must not become one — nothing in this file
// calls it, and matchesRefusal deliberately still demands refused() on both
// sides. It exists because the panel stopped being unanimous about the
// *shape* of a refusal when ash joined: BusyBox answers an unknown `-o` name
// with a diagnostic, no output, and status 0. See
// TestGradedOnRefusalCasesAreActuallyRefused, which is the one caller, for
// the measurement and for why the guard may take this reading where the
// grade may not.
func declined(r Result) bool {
	return !r.TimedOut && r.Stdout == "" && r.Stderr != ""
}

// matchesRefusal grades a case on the refusal rather than on its wording.
//
// It forgives exactly one thing: the words of the diagnostic. Everything the
// exact comparison asks for is still asked for — the same outcome, and the
// same standard output, byte for byte — and two requirements are *added* that
// the exact comparison does not make, namely that both sides actually refused.
//
// That is what keeps it from becoming a way to make a divergence look green.
// The mode is not "compare less"; it is "compare a different, still-falsifiable
// thing". Three ways it fails where a loose reading of "graded on the refusal"
// would pass:
//
//   - The reference did not refuse. Then the flag is on a case that is not a
//     refusal at all, and the verdict is a failure rather than a free pass —
//     a misused flag has to be louder than a correct one, not quieter.
//   - We did not refuse. Running what a shell declined to run is the whole
//     bug this mode exists to pin, so it cannot be the thing the mode hides.
//   - We refused silently. Saying nothing is not a wording difference, and an
//     implementation that exits 2 with an empty standard error has not
//     diagnosed anything.
//
// Standard output stays exact deliberately, and it costs something: bash
// answers `-cecho hi` by writing its whole `set -o` table to standard output,
// so a case pinning that shape reports a real gap against a bash reference
// until we write the table too. That is the right answer. Dropping the stream
// would forgive a shell that *ran* the command string, which is precisely the
// divergence the case was written to catch.
func matchesRefusal(want, got Result) bool {
	return refused(want) && refused(got) && sameOutcome(want, got) && want.Stdout == got.Stdout
}

// verdict grades one case, which is the only place the grading mode is read.
//
// It reports whether the two agreed and whether the agreement needed the
// relaxation. A case that matches exactly is never counted as relaxed, even
// when it carries the flag: the count has to mean "this much is currently
// being forgiven", or it measures the corpus's labeling instead of the
// implementation's agreement.
func verdict(c Case, want, got Result) (ok, relaxed bool) {
	if matches(want, got) {
		return true, false
	}
	if c.GradedOnRefusal && matchesRefusal(want, got) {
		return true, true
	}
	return false, false
}

// Verdict is verdict, for an instrument outside this package that has to
// grade exactly the way RunConformance does.
//
// Exported rather than reimplemented. The axis sweep (#2031) grades the same
// corpus against the same recorded answers, and a second copy of "did the
// implementation agree" is a second answer to one question — the one that
// would eventually be wrong is the copy nobody runs the corpus through.
//
// Graded reports whether a case can grade an implementation at all, for the
// same reason: an instrument that picked its own subset would be measuring a
// different corpus than the score everyone quotes.
func Verdict(c Case, want, got Result) (ok, relaxed bool) { return verdict(c, want, got) }

// Graded reports whether a case can grade an implementation. See graded.
func Graded(c Case) bool { return graded(c) }

// sameOutcome reports whether two runs ended the same way, ignoring what they
// printed. It is what "agreed about what happened but not about the wording"
// means, and no two shells word a diagnostic alike.
func sameOutcome(want, got Result) bool {
	return want.Status == got.Status && want.Signal == got.Signal && want.TimedOut == got.TimedOut
}

// wordingOnly reports whether two runs differ in nothing a script can act on:
// the same outcome and the same standard output, so that what is left is the
// wording of a diagnostic. See Report.WordingOnly.
func wordingOnly(want, got Result) bool {
	return want.Stdout == got.Stdout && sameOutcome(want, got)
}

// RunConformance runs cases through the binary t and through the reference
// shell named against, and reports how the two compare. A target with no
// path reports that it was not built.
func RunConformance(ctx context.Context, t Target, against string, cases []Case) (*Report, error) {
	if t.Path == "" {
		return &Report{NotBuilt: true}, nil
	}
	if _, err := os.Stat(t.Path); err != nil {
		return nil, fmt.Errorf("no binary at %s: %w", t.Path, err)
	}

	found, absent := Resolve(ctx)
	var ref Found
	for _, f := range found {
		if f.Name == against {
			ref = f
		}
	}
	if ref.Path == "" {
		// Which reason is the difference between "install it" and "start
		// Docker", and a bare "not installed" was wrong for the ash column
		// from the day it existed.
		for _, a := range absent {
			if a.Name == against {
				return nil, fmt.Errorf("reference shell %q cannot be reached here: %s", against, a.Reason)
			}
		}
		return nil, fmt.Errorf("reference shell %q is not in the panel", against)
	}

	ours, err := t.place(ctx, ref)
	if err != nil {
		return nil, err
	}

	rep := &Report{Against: against, Missing: Names(absent)}
	for _, c := range cases {
		if !graded(c) {
			continue
		}
		want := Exec(ctx, ref, c)
		got := Exec(ctx, ours, c)
		rep.add(c, want, got)
	}
	sort.Slice(rep.Matches, func(i, j int) bool { return rep.Matches[i].CaseID < rep.Matches[j].CaseID })
	return rep, nil
}

// Target is the implementation under test: the binary, the flags it needs to
// be the shell it is graded against, and the package it was built from.
//
// Pkg matters only when the reference is reached through a container. Ours is
// then cross-compiled from it and graded inside that same container, so that
// both sides see one kernel, one libc-free userland and one /tmp. Graded on
// the host beside a contained reference instead, every case touching the
// platform differed for reasons that were not the shell's — BusyBox od's
// trailing blank, macOS's /private/tmp — 62+ cases of the ash column on
// 2026-10-03 (#5709).
type Target struct {
	Path string
	Pkg  string
	Args []string
}

// place makes the implementation under test a panel member on the same route
// as ref, refusing rather than grading across two platforms.
func (t Target) place(ctx context.Context, ref Found) (Found, error) {
	ours := oursFor(t.Path, t.Args, ref.SelfName)
	if ref.sess == nil {
		return ours, nil
	}
	if t.Pkg == "" {
		return Found{}, fmt.Errorf("%s is graded inside its container, so ours has to run there too: "+
			"name the package that builds %s (oracle -pkg)", ref.Name, t.Path)
	}
	if ref.sess.carry == nil {
		return Found{}, fmt.Errorf("the route %s takes cannot carry a binary in", ref.Name)
	}
	stage, err := os.MkdirTemp("", "oracle-ours-")
	if err != nil {
		return Found{}, err
	}
	// The binary keeps the name it has here, because the harness erases a
	// shell's own basename from what it prints and that name has to be the
	// same one on both routes.
	base := filepath.Base(t.Path)
	bin := filepath.Join(stage, base)
	if err := BuildForContainer(ctx, t.Pkg, bin); err != nil {
		_ = os.RemoveAll(stage)
		return Found{}, err
	}
	dst := "/" + base
	if err := ref.sess.carry(ctx, bin, dst); err != nil {
		_ = os.RemoveAll(stage)
		return Found{}, err
	}
	ours.Path = dst
	ours.sess = ref.sess
	return ours, nil
}

// oursFor is the implementation under test as a panel member, so that it is
// measured by the same Exec as the shell it is graded against.
//
// The path is made absolute because every case runs in a scratch directory of
// its own: a relative -bin names a file that is not there, and every case
// grades as a harness error.
func oursFor(path string, args []string, selfName string) Found {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return Found{
		Shell: Shell{
			Name: "ours",
			// Whatever flags the binary needs to be the shell it is being
			// graded against. The core driver takes -dialect; a dialect
			// binary already is one and takes nothing.
			Args: args,
			// The same rule as the reference, because it is the same fact.
			// A shell being graded against zsh is claiming to be zsh, and
			// zsh names itself with a fixed word rather than by argv[0], so
			// the word is the shell's own name on both sides and normalize
			// must erase it on both sides. Taking it from the reference
			// rather than declaring it here keeps one statement of the fact:
			// a panel entry says how the shell it names writes its own name.
			//
			// This does not let a wrong name pass. Which *word* the
			// implementation picks is not gradable here at all and never
			// was — the harness already rewrites the binary's own basename,
			// so a shell naming itself by argv[0] and a shell naming itself
			// by a constant reach this comparison spelled alike. The claim
			// is pinned where it can be: driver.TestSelfNameNamesTheShellAnd
			// NotTheScript and dialect/zsh's selfname_test.
			SelfName: selfName,
			Why:      "the implementation under test",
		},
		Path: path,
	}
}

// add grades one case into the report. It is the whole of the tally, so that
// a test of the counts is a test of the counts RunConformance reports.
func (r *Report) add(c Case, want, got Result) {
	ok, relaxed := verdict(c, want, got)
	r.Matches = append(r.Matches, Match{CaseID: c.ID, Want: want, Got: got, OK: ok, Relaxed: relaxed})
	r.Total++
	switch {
	case ok:
		r.Passed++
		if relaxed {
			r.Relaxed++
		}
	case wordingOnly(want, got):
		r.WordingOnly++
	}
}

// Summary renders the report.
//
// It lists what does *not* match rather than what does, because the passing
// set is a number and the failing set is the work.
func (r *Report) Summary(verbose bool) string {
	if r.NotBuilt {
		return "no binary under test; build one and pass -bin\n"
	}
	var b strings.Builder
	pct := 0.0
	if r.Total > 0 {
		pct = 100 * float64(r.Passed) / float64(r.Total)
	}
	fmt.Fprintf(&b, "conformance against %s: %d/%d (%.1f%%)\n", r.Against, r.Passed, r.Total, pct)
	if r.WordingOnly > 0 {
		behav := 100 * float64(r.Passed+r.WordingOnly) / float64(r.Total)
		fmt.Fprintf(&b, "  plus %d agreeing on the status and standard output but not the wording — %.1f%% behavioral\n",
			r.WordingOnly, behav)
	}
	if r.Relaxed > 0 {
		// Said in the summary and not only under -v, because this is the part
		// of the score that was not earned by an exact match. A reader who
		// sees only the percentage should still be told how much of it rests
		// on a relaxation, and which cases those are is one flag away.
		fmt.Fprintf(&b, "  of which %d passed on the refusal rather than the wording (-v lists them)\n", r.Relaxed)
	}
	if len(r.Missing) > 0 {
		fmt.Fprintf(&b, "panel members absent here: %s\n", strings.Join(r.Missing, ", "))
	}
	if !verbose {
		return b.String()
	}
	if r.Relaxed > 0 {
		b.WriteString("\ngraded on the refusal, not the wording:\n")
		for _, m := range r.Matches {
			if m.Relaxed {
				fmt.Fprintf(&b, "  %s\n    want %s\n    got  %s\n", m.CaseID, describe(m.Want), describe(m.Got))
			}
		}
	}
	b.WriteString("\nnot matching:\n")
	for _, m := range r.Matches {
		if m.OK {
			continue
		}
		fmt.Fprintf(&b, "  %s\n    want %s\n    got  %s\n", m.CaseID, describe(m.Want), describe(m.Got))
	}
	return b.String()
}

// GradeRecorded grades a binary against the answers the golden record holds
// for against, rather than against a live run of that shell.
//
// It needs no reference shell on the machine at all, which is what lets it
// run where the panel cannot be installed and cost what running ours alone
// costs: the five dialect binaries over the whole corpus is under a minute,
// where the live grade is twice the processes plus a container. It reads the
// record RunConformance's answers were written into, so the two agree for as
// long as the record is current — which TestTheCommittedRecordAndDocumentAgree
// and the Oracle job already watch.
//
// A case the record has no answer for in that column is an error, not a
// skip: a column that silently grades fewer cases reports a higher number.
func GradeRecorded(ctx context.Context, t Target, against string, cases []Case, rec *Run) (*Report, error) {
	if t.Path == "" {
		return &Report{NotBuilt: true}, nil
	}
	if _, err := os.Stat(t.Path); err != nil {
		return nil, fmt.Errorf("no binary at %s: %w", t.Path, err)
	}
	var panel *Shell
	for i := range Panel {
		if Panel[i].Name == against {
			panel = &Panel[i]
		}
	}
	if panel == nil {
		return nil, fmt.Errorf("reference shell %q is not in the panel", against)
	}
	// The reference is not run, but where it was run still matters: a
	// column recorded inside a container is graded with ours inside the same
	// container, and opening the route is what makes that possible.
	ref := Found{Shell: *panel}
	if c, ok := panel.Via.(*ContainerReach); ok {
		var err error
		if ref, err = c.open(ctx, *panel); err != nil {
			return nil, fmt.Errorf("reference shell %q cannot be reached here: %w", against, err)
		}
	}
	ours, err := t.place(ctx, ref)
	if err != nil {
		return nil, err
	}

	rep := &Report{Against: against + " (recorded)"}
	for _, c := range cases {
		if !graded(c) {
			continue
		}
		want, ok := rec.Results[c.ID][against]
		if !ok {
			return nil, fmt.Errorf("the record has no %s answer for %s; regenerate it with make oracle", against, c.ID)
		}
		rep.add(c, want, Exec(ctx, ours, c))
	}
	sort.Slice(rep.Matches, func(i, j int) bool { return rep.Matches[i].CaseID < rep.Matches[j].CaseID })
	return rep, nil
}
