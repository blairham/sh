// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Command oracle records what real shells do, and fails when that changes.
//
// It implements no shell behavior; it runs shell binaries over the corpus in
// internal/oracle and writes down what happened. That is what makes the specs
// in docs/spec re-runnable rather than merely asserted.
//
//	oracle              # regenerate the measurements and the golden record
//	oracle -check       # fail if the panel's behavior moved
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/blairham/sh/internal/oracle"
)

const (
	exitOK      = 0
	exitDrift   = 1
	exitFailure = 2
)

func main() { os.Exit(oracleMain()) }

// oracleMain is the program, returning its exit status so that the deferred
// shutdown runs before the process ends.
func oracleMain() int {
	var (
		check  = flag.Bool("check", false, "compare against the golden record instead of rewriting it")
		golden = flag.String("golden", "internal/oracle/testdata/golden.json", "path to the golden record")
		doc    = flag.String("doc", "docs/spec/measurements.md", "path to the generated measurements")
		bin    = flag.String("bin", "", "grade this binary against the panel instead of recording it")
		ref    = flag.String("against", "bash", "which panel shell to grade against")
		vrb    = flag.Bool("v", false, "list the cases that do not match")
		bargs  = flag.String("binargs", "", "space-separated flags the binary needs, before -c")
		gated  = flag.Bool(
			"gated",
			false,
			"run the corpus twice through -bin, with and without a sandbox policy, and report what the policy changed",
		)
		pol = flag.String(
			"policy",
			"",
			"the policy file -gated uses; empty generates one confining writes to the scratch directory",
		)
		drop = flag.Bool(
			"allow-losing-measurements",
			false,
			"write the record even though a column has lost measurements the record already holds",
		)
		only = flag.String(
			"only",
			"",
			"regenerate only these cases, by comma-separated ID, and keep the record for every other; with -bin, grade only these",
		)
		pkg = flag.String(
			"pkg",
			"",
			"with -bin, the package that builds it; required when the reference runs in a container, where ours is cross-compiled and graded beside it",
		)
		base  = flag.String("baseline", "", "with -bin, fail on a case that fails and is not in this list, or passes and is")
		wbase = flag.Bool("write-baseline", false, "with -baseline, rewrite the list from this run instead of checking it")
		recd  = flag.Bool(
			"recorded",
			false,
			"with -bin, grade against the golden record's answers instead of running the reference shell",
		)
	)
	flag.Parse()

	// An -only that was given and names nothing is refused rather than read
	// as "no narrowing". The flag's whole job is to make a run smaller, and
	// its usual caller is a script passing "$IDS": a variable that came up
	// empty turned a one-case grade into the whole corpus — three times in
	// one campaign (#5707) — and would turn a one-case regeneration into a
	// full `make oracle`. Leaving the flag off is how to ask for everything.
	if onlyGivenEmpty(flag.CommandLine, *only) {
		fmt.Fprintln(os.Stderr, "oracle: -only names no case; leave the flag off to mean the whole corpus")
		return exitFailure
	}

	// Whatever routes the panel opened are closed here, however this command
	// returns. A container column is the only one that holds anything, and a
	// stray container on a machine running a dozen sessions is exactly the
	// kind of leftover nobody can tell from live work. Every path here
	// returns its status rather than calling os.Exit, so this runs on all of
	// them; the helpers that do exit close it themselves.
	defer oracle.Shutdown()

	if *gated {
		if err := runGated(*bin, strings.Fields(*bargs), *pol, *vrb); err != nil {
			fmt.Fprintln(os.Stderr, "oracle:", err)
			return exitFailure
		}
		return exitOK
	}

	if *bin != "" {
		cases := oracle.Corpus
		if ids := splitIDs(*only); len(ids) > 0 {
			var err error
			if cases, err = oracle.Select(cases, ids); err != nil {
				fmt.Fprintln(os.Stderr, "oracle:", err)
				return exitFailure
			}
		}
		target := oracle.Target{Path: *bin, Pkg: *pkg, Args: strings.Fields(*bargs)}
		var (
			rep *oracle.Report
			err error
		)
		if *recd {
			var rec *oracle.Run
			if rec, err = oracle.Load(*golden); err == nil {
				rep, err = oracle.GradeRecorded(context.Background(), target, *ref, cases, rec)
			}
		} else {
			rep, err = oracle.RunConformance(context.Background(), target, *ref, cases)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "oracle:", err)
			return exitFailure
		}
		fmt.Print(rep.Summary(*vrb))
		if *base != "" {
			if code := ratchet(rep, *base, *ref, *wbase, len(cases) != len(oracle.Corpus)); code != exitOK {
				return code
			}
		}
		return exitOK
	}

	if err := run(*check, *golden, *doc, *drop, splitIDs(*only)); err != nil {
		fmt.Fprintln(os.Stderr, "oracle:", err)
		return exitFailure
	}
	return exitOK
}

// ratchet checks a grade against its committed baseline, or rewrites it.
func ratchet(rep *oracle.Report, path, against string, write, narrowed bool) int {
	if write {
		if narrowed {
			fmt.Fprintln(
				os.Stderr,
				"oracle: -write-baseline over a run narrowed by -only would drop every case it did not grade",
			)
			return exitFailure
		}
		if err := oracle.WriteBaseline(path, against, rep); err != nil {
			fmt.Fprintln(os.Stderr, "oracle:", err)
			return exitFailure
		}
		fmt.Printf("wrote %d cases to %s\n", len(rep.Failing()), path)
		return exitOK
	}
	listed, err := oracle.LoadBaseline(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "oracle:", err)
		return exitFailure
	}
	regressed, fixed := oracle.Ratchet(rep, listed)
	if len(regressed) == 0 && len(fixed) == 0 {
		fmt.Printf("baseline %s holds: %d listed, none moved\n", path, len(listed))
		return exitOK
	}
	if len(regressed) > 0 {
		fmt.Printf("\n%d case(s) fail and are not in %s — a regression, or a case added failing:\n", len(regressed), path)
		for _, id := range regressed {
			fmt.Printf("  + %s\n%s", id, rep.Answers(id))
		}
	}
	if len(fixed) > 0 {
		fmt.Printf("\n%d case(s) pass and are still in %s — delete these lines:\n", len(fixed), path)
		for _, id := range fixed {
			fmt.Printf("  - %s\n", id)
		}
	}
	return exitDrift
}

// onlyGivenEmpty reports whether -only was passed on the command line and
// names no case once its commas and blanks are taken out.
func onlyGivenEmpty(flags *flag.FlagSet, only string) bool {
	given := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "only" {
			given = true
		}
	})
	return given && len(splitIDs(only)) == 0
}

// splitIDs reads the -only list. Empty means the whole corpus, which is what
// a regeneration has always been.
func splitIDs(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func run(check bool, goldenPath, docPath string, allowLoss bool, only []string) error {
	// Asked first, and before a shell is run, because it is the half that
	// gives the same answer on every machine: the corpus, the record and the
	// rendered document either agree with each other or they do not. The
	// panel comparison below cannot make that claim — see RecordCheck — so
	// the two are reported apart rather than as one verdict.
	stale := false
	if check {
		bad, err := checkRecord(goldenPath, docPath)
		if err != nil {
			return err
		}
		stale = bad
	}

	// What this run executes, which is the whole corpus unless -only named
	// cases. Refused rather than narrowed silently if a name is not in the
	// corpus: a typo would run nothing, rewrite the record identically and
	// exit 0, which reads as "there was nothing to change".
	run := oracle.Corpus
	if len(only) > 0 {
		if check {
			return fmt.Errorf("-only regenerates; it has nothing to say to -check, " +
				"which grades the whole panel against the whole record")
		}
		sel, err := oracle.Select(oracle.Corpus, only)
		if err != nil {
			return err
		}
		run = sel
	}

	got, err := oracle.Execute(context.Background(), run)
	if err != nil {
		return err
	}

	for _, s := range got.Shells {
		fmt.Printf("  %-12s %s\n", s.Name, s.Version)
	}
	for _, a := range got.Absent {
		// Not a failure. A narrower panel is a weaker claim, and the right
		// response is to say so rather than to pretend or to refuse to run.
		//
		// One line per column, with the reason, rather than a list of names
		// on the end of the panel table. A name in a list beside seven
		// version strings reads as a footnote; `ash  NOT RUN` in the column
		// the versions are in does not, and telling those two apart is the
		// whole of what an honest degradation is. The reason matters as much
		// as the name: "install it" and "start Docker" are different work.
		fmt.Printf("  %-12s NOT RUN — %s\n", a.Name, a.Reason)
	}
	if len(only) > 0 {
		fmt.Printf("  %d of %d cases across %d shells — the record is kept for the rest\n\n",
			len(run), len(oracle.Corpus), len(got.Shells))
	} else {
		fmt.Printf("  %d cases across %d shells\n\n", len(oracle.Corpus), len(got.Shells))
	}

	// Said here, before either branch, because it is true of both and
	// because it is the one result that is neither a measurement nor a
	// refusal to run. A column the panel never had is announced above as
	// NOT RUN; this is the same honesty one cell at a time — the shell was
	// there, the harness reached for it, and what came back was the
	// harness's own complaint.
	//
	// Not a failure, for the reason a narrower panel is not one: the right
	// response to a weaker claim is to say so. What must not happen is the
	// silence, because a cell nobody could measure and a cell that agreed
	// look identical once the run is over — which is how one spent months
	// in the record reading like a shell's behavior (#2752).
	if missed := got.Unmeasured(); len(missed) > 0 {
		fmt.Fprintf(os.Stderr, "%d cell(s) NOT MEASURED — the harness could not reach the shell.\n"+
			"The record says so in the cell rather than holding the complaint below:\n\n", len(missed))
		for _, m := range missed {
			fmt.Fprintln(os.Stderr, "  "+m)
		}
		fmt.Fprintln(os.Stderr)
	}

	if !check {
		// The record is read before it is written: a racing row's cells are
		// one sample of a coin flip, and rewriting them is the only way such
		// a row can move, so they are carried forward. Run.Record owns the
		// order the two artifacts have to be produced in.
		prev, loadErr := oracle.Load(goldenPath)
		switch {
		case loadErr == nil:
		case errors.Is(loadErr, fs.ErrNotExist):
			// The first run on a machine with no record, which is how the
			// file is created. Nothing to carry forward.
			prev = nil
		default:
			return fmt.Errorf("reading %s to carry racing rows forward: %w", goldenPath, loadErr)
		}
		// The partial run becomes a whole one before anything else looks at
		// it, so everything below — the racing rows, the confirmation, the
		// loss refusal, the document — is handed exactly what a whole
		// regeneration hands it. See Run.Merge: it refuses a named case with
		// a column missing from it, and refuses a panel that is not the
		// record's, both of which a whole run cannot get into.
		if len(only) > 0 {
			merged, mergeErr := got.Merge(prev, oracle.IDs(run))
			if mergeErr != nil {
				return mergeErr
			}
			got = merged
		}
		// Pinned before anything is counted or confirmed: a racing row's
		// cells are carried forward here, so asking what changed before
		// this would report every coin that landed the other way.
		got.KeepRacingRows(prev, oracle.Corpus)
		held, dropped, loadErr := got.Confirm(context.Background(), prev, oracle.Corpus, oracle.Execute)
		if loadErr != nil {
			return loadErr
		}
		// Record refuses, before it writes either artifact, if this run
		// would give up a measurement the record already holds — see
		// Run.LostMeasurements. The NOT MEASURED block above has already
		// printed the cells; what that block could not do is stop the
		// write, and printing alone was not enough twice in one day.
		if recordErr := got.Record(prev, oracle.Corpus, docPath, goldenPath, allowLoss); recordErr != nil {
			return recordErr
		}
		fmt.Printf("wrote %s and %s\n\n%s", docPath, goldenPath, oracle.CellChangeReport(held, dropped))
		return nil
	}

	want, err := oracle.Load(goldenPath)
	if err != nil {
		return fmt.Errorf("%w (run `make oracle` to create it)", err)
	}

	if newCases := got.NewCases(want); len(newCases) > 0 {
		fmt.Fprintf(os.Stderr, "%d case(s) not in the golden record:\n", len(newCases))
		for _, id := range newCases {
			fmt.Fprintln(os.Stderr, "  "+id)
		}
		fmt.Fprintln(os.Stderr, "\nRun `make oracle` to record them.")
		oracle.Shutdown()
		os.Exit(exitDrift)
	}

	drifts, unrepeated, err := oracle.ConfirmDrift(context.Background(), got.Compare(want), oracle.Corpus, oracle.Execute)
	if err != nil {
		return err
	}
	if len(unrepeated) > 0 {
		// Said before the verdict rather than after it, because it changes
		// how the verdict should be read: these are the rows that would
		// have sent somebody to look at a shell that never moved.
		fmt.Fprintf(os.Stderr, "%d case(s) differed on the first run and not on the second, so they are\n"+
			"not reported as drift — a measurement that will not repeat is the machine\n"+
			"and not the shell:\n\n", len(unrepeated))
		for _, d := range unrepeated {
			fmt.Fprintln(os.Stderr, "  "+d.String())
		}
		fmt.Fprintln(os.Stderr)
	}
	if len(drifts) == 0 {
		// Qualified by what did not run, and never the bare sentence when
		// something did not. `no drift` over a panel missing a column is the
		// exact misreading this repository already has a scar from — a gate
		// inert on one platform reads as a pass — and it was available here
		// long before ash: bash32 is absent on every Linux machine and the
		// verdict said "the panel behaves as recorded" anyway.
		if silent := notRun(got, want); len(silent) > 0 {
			fmt.Printf("no drift among the %d column(s) that ran — but the record has %d this\n"+
				"machine did not run, so nothing here says anything about %s:\n",
				len(got.Shells), len(silent), strings.Join(silent, ", "))
			for _, a := range got.Absent {
				fmt.Printf("  %-12s NOT RUN — %s\n", a.Name, a.Reason)
			}
		} else {
			fmt.Println("no drift: the panel behaves as recorded.")
		}
		if stale {
			// Said twice on purpose. The record check runs first because it
			// needs no shells, and the panel run that follows takes half a
			// minute and prints six version lines, so the reason this
			// command failed would otherwise have scrolled off the screen
			// before it finished.
			fmt.Fprintln(os.Stderr, "\nbut the committed files still disagree with each other: run `make oracle`.")
			oracle.Shutdown()
			os.Exit(exitDrift)
		}
		return nil
	}

	if stale {
		fmt.Fprint(os.Stderr, "and the committed files disagree with each other, as above.\n\n")
	}
	fmt.Fprintf(os.Stderr, "%d case(s) drifted:\n\n", len(drifts))
	for _, d := range drifts {
		fmt.Fprintln(os.Stderr, "  "+d.String())
	}
	fmt.Fprintln(os.Stderr, "\n  by shell: "+byShell(drifts))
	fmt.Fprint(os.Stderr, `
Drift is not automatically a bug. A shell was upgraded, or a case was
edited, and the recorded behavior is no longer what the panel does.
Decide which, then update docs/spec to match and run `+"`make oracle`"+`.
The spec entries that cite these cases are now the ones to re-read.

This half of the check cannot be the same on two machines, which is why it
is reported rather than enforced in continuous integration: a runner does
not have the same builds of the same shells. Locally, where the panel is
the one that produced the record, it is the gate.
`)
	oracle.Shutdown()
	os.Exit(exitDrift)
	return nil
}

// notRun is the columns the golden record has and this run does not.
//
// It is asked of the *record* rather than of the panel because that is the
// question a reader of the verdict is really asking: the record makes a claim
// about ash, and this machine either re-checked it or did not.
func notRun(got, want *oracle.Run) []string {
	ran := map[string]bool{}
	for _, s := range got.Shells {
		ran[s.Name] = true
	}
	var silent []string
	for _, s := range want.Shells {
		if !ran[s.Name] {
			silent = append(silent, s.Name)
		}
	}
	return silent
}

// checkRecord compares the committed artifacts against each other and reports
// whether they disagree. It is deliberately separate from the panel run: this
// question needs no shells and has one right answer everywhere.
func checkRecord(goldenPath, docPath string) (bool, error) {
	golden, err := oracle.Load(goldenPath)
	if err != nil {
		return false, fmt.Errorf("%w (run `make oracle` to create it)", err)
	}
	doc, err := os.ReadFile(docPath)
	if err != nil {
		return false, err
	}
	rc := oracle.CheckRecord(golden, string(doc), oracle.Corpus)
	if rc.OK() {
		return false, nil
	}
	fmt.Fprint(os.Stderr, rc.String())
	fmt.Fprintln(os.Stderr)
	return true, nil
}

// byShell tallies a drift report by column.
//
// Four hundred lines of drift is not a report anyone reads, and the shape of
// it is the part worth seeing at a glance: drift concentrated in one column
// is a shell that moved, drift spread evenly is a record that did.
func byShell(drifts []oracle.Drift) string {
	n := map[string]int{}
	for _, d := range drifts {
		n[d.Shell]++
	}
	names := make([]string, 0, len(n))
	for name := range n {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if n[names[i]] != n[names[j]] {
			return n[names[i]] > n[names[j]]
		}
		return names[i] < names[j]
	})
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s %d", name, n[name]))
	}
	return strings.Join(parts, ", ")
}

// runGated is the sandbox column: the same corpus, run under a policy, with
// the difference from the unpolicied run reported.
//
// It is not a gate and never exits nonzero for a case that changed. A denial
// is the policy working, and a harness that failed on one would be a harness
// that made the boundary unwatchable — the number is the artifact, and
// somebody reading it is what turns a change in it into work. `make
// conformance` is a report for the same reason and says so.
func runGated(bin string, args []string, policy string, verbose bool) error {
	cleanup := func() {}
	if policy == "" {
		var err error
		policy, cleanup, err = oracle.WriteContainmentPolicy()
		if err != nil {
			return fmt.Errorf("writing the corpus policy: %w", err)
		}
	}
	defer cleanup()

	rep, err := oracle.RunGated(context.Background(), bin, args, policy, oracle.Corpus)
	if err != nil {
		return err
	}
	fmt.Print(rep.Summary(verbose))
	return nil
}
