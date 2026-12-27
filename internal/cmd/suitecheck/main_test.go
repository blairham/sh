// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/blairham/sh/internal/suite"
)

// A header is read by people deciding what to work on, so every line of it
// has to be true without qualification. This one was not: it said a whole-file
// parse was what the shell did and that a refused one forfeited a file, and
// the instrument's own per-file results disprove both on every run (#2381).
// The claim was repeated into three briefs before anyone measured it.

func refusedReport() suite.Report {
	return suite.Report{
		Suite:     suite.Suite{Name: "bash", Version: "5.3", Ext: ".tests"},
		Reference: "/bin/bash",
		Ours:      "build/suite-bash",
		Files:     10,
		Parsed:    7,
		Scored:    10,
		Strict:    4,
		Common:    84,
		Longest:   100,
		Refused: suite.Band{
			Files: 3, Scored: 3, Strict: 1, Common: 42, Longest: 50,
		},
		ReferenceRefuses: 2,
		Causes: []suite.Cause{
			{Reason: `unexpected "("`, Files: 2, ReferenceRefuses: 2},
			{Reason: `unmatched "'"`, Files: 1},
		},
	}
}

func render(rep suite.Report) string {
	var buf bytes.Buffer
	printReport(&buf, rep)
	return buf.String()
}

// TestTheReportStatesWhatARefusalCostInsteadOfClaimingIt.
//
// The numbers are in the Report already; the old header asserted their
// meaning instead of printing them. Every string below is a number the run
// measured, so a rendering that dropped the band, or that went back to
// describing the cost, fails here rather than in somebody's brief.
func TestTheReportStatesWhatARefusalCostInsteadOfClaimingIt(t *testing.T) {
	out := render(refusedReport())
	for _, want := range []string{
		"of the 3 files the static read refused",
		"ran and were scored anyway, at 1/3 strict and 84.0% line agreement",
		"parses incrementally",
		"2  the reference's own -n refuses too",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q:\n%s", want, out)
		}
	}
	for _, deny := range []string{
		"reads a file whole before running",
		"forfeits a file that",
		"Parsed explains both",
	} {
		if strings.Contains(out, deny) {
			t.Errorf("the report is back to claiming %q, which its own band disproves", deny)
		}
	}
}

// TestTheStaticReadColumnDoesNotClaimToBeTheShellsRoute. The label is the
// half a reader takes away, so it carries the qualification rather than
// leaving it to a paragraph four lines down.
func TestTheStaticReadColumnDoesNotClaimToBeTheShellsRoute(t *testing.T) {
	out := render(refusedReport())
	for _, want := range []string{
		"static read     7/10       70.0%",
		"a read the shell itself never performs",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the static-read column does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "our parser read the whole file\n") {
		t.Error("the column is back to describing a whole-file read as what happens")
	}
}

// TestStrictSaysWhatItCompared. It is not every byte: each shell's own path
// appears in its own diagnostics and the two runs get different temp
// directories, so both are taken out before the comparison. A header that
// says "every byte" overstates the column by exactly the two substitutions
// that make it usable at all.
func TestStrictSaysWhatItCompared(t *testing.T) {
	out := render(refusedReport())
	if !strings.Contains(out, "path and the run's temp directory are taken out") {
		t.Errorf("strict does not say what was normalized away:\n%s", out)
	}
	if strings.Contains(out, "every byte and the status identical") {
		t.Error("strict is back to claiming every byte, which normalization already changed")
	}
	if !strings.Contains(out, "over the longer side, scored files only") {
		t.Errorf("line agreement does not say its denominator or its population:\n%s", out)
	}
}

// TestARunWithNothingRefusedPrintsNoBand: a band over zero files would print
// a strict rate of 0/0 and a line agreement of 0.0%, which reads as a column
// that failed rather than as one with nothing in it.
func TestARunWithNothingRefusedPrintsNoBand(t *testing.T) {
	rep := refusedReport()
	rep.Parsed, rep.Refused, rep.ReferenceRefuses, rep.Causes = rep.Files, suite.Band{}, 0, nil
	out := render(rep)
	if strings.Contains(out, "the static read refused") {
		t.Errorf("a run with no refusals printed a refused band:\n%s", out)
	}
	if !strings.Contains(out, "nothing was refused by the static read") {
		t.Errorf("a run with no refusals does not say so:\n%s", out)
	}
}

// TestTheDifferingLinesAreSplitIntoTheirTwoSides.
//
// The figure a burndown moves is the longer side less the common lines, and
// on its own it cannot be read: a column printing far too much and a column
// answering far too little wear the same number. Both halves are printed, so
// nobody estimates a file as missing answers when what it has is excess
// output.
func TestTheDifferingLinesAreSplitIntoTheirTwoSides(t *testing.T) {
	rep := refusedReport()
	rep.Missing, rep.Excess = 12, 16
	out := render(rep)
	for _, want := range []string{
		"differing lines      16",
		"12   the reference printed and we did not",
		"16   we printed and the reference never asked for",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "quoting its own") {
		t.Error("a column that was never asked for its documentation reported a discount anyway")
	}
}

// TestTheDocumentationDiscountIsPrintedWhereItWasAsked.
//
// A shell answering a command with its own manual puts every line of it in
// the differing count, and none of those lines may be reproduced here —
// CLEANROOM.md's red list covers another project's text. The report says how
// much of the figure that is, because the alternative is an estimate made
// from a number two thirds of which was never available.
func TestTheDocumentationDiscountIsPrintedWhereItWasAsked(t *testing.T) {
	rep := refusedReport()
	rep.Suite.SelfDoc = "help"
	rep.Missing, rep.Excess, rep.Prose = 12, 3, 9
	out := render(rep)
	for _, want := range []string{
		"9   of the first, the reference quoting its own",
		"Not work — matching it means copying",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q\n%s", want, out)
		}
	}
}

// TestOurOwnDiagnosticsAreRankedWithoutQuotingTheFile.
//
// The runtime half of a disagreement was a table of exit statuses and nothing
// else, on the reasoning that a diagnostic of ours quotes the file back. That
// is true of a whole line and false of the catalog it is built from, and
// the difference is the one the static read's causes have always been printed
// under.
func TestOurOwnDiagnosticsAreRankedWithoutQuotingTheFile(t *testing.T) {
	rep := refusedReport()
	rep.Excuses = []suite.Excuse{
		{Phrase: "not implemented yet", Lines: 11},
		{Phrase: "readonly variable", Lines: 5},
	}
	out := render(rep)
	for _, want := range []string{
		"what we said and the reference did not, by lines",
		"11  not implemented yet",
		"5  readonly variable",
		"these phrases are ours",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q\n%s", want, out)
		}
	}
}

// TestAColumnGradedAgainstADifferentBuildSaysSoBesideItsReference.
//
// The header names the shell every number below it was compared against, and
// until #3135 it could name a refusal instead: this package's version probe
// printed `Usage: ksh [ options ] [arg ...]` for ksh, which reads like a
// build string, so nobody noticed that CI's ksh is the ksh93u+m fork rather
// than the AT&T 93u+ the dialect is written against. The notice has to stand
// next to the reference line, because a caveat printed after the numbers is
// one the reader has already formed an opinion without.
func TestAColumnGradedAgainstADifferentBuildSaysSoBesideItsReference(t *testing.T) {
	rep := refusedReport()
	rep.Suite.Against = "AT&T ksh93 93u+ 2012-08-01"
	rep.Suite.AgainstReport = "93u+ 2012-08-01"
	rep.Reference = "/bin/ksh"
	rep.ReferenceVersion = suite.Build{Version: "Version AJM 93u+m/1.0.8 2024-01-01", Known: true}

	out := render(rep)
	if !strings.Contains(out, "WRONG BUILD") {
		t.Fatalf("a column graded against another lineage printed no notice:\n%s", out)
	}
	for _, want := range []string{"AT&T ksh93 93u+ 2012-08-01", "93u+m/1.0.8"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the notice does not name %q, so a reader cannot tell which build "+
				"produced the numbers:\n%s", want, out)
		}
	}
	head := out[:strings.Index(out, "static read")]
	if !strings.Contains(head, "WRONG BUILD") {
		t.Fatalf("the notice is printed after the numbers it is about:\n%s", out)
	}

	// The build it is written against is silent. A notice printed on every
	// run is one nobody reads on the run that matters.
	rep.ReferenceVersion = suite.Build{Version: "Version AJM 93u+ 2012-08-01", Known: true}
	if rendered := render(rep); strings.Contains(rendered, "WRONG BUILD") {
		t.Fatalf("the right build was reported as the wrong one:\n%s", rendered)
	}

	// A shell that would not say what it is is not the same finding and is
	// not a clean one either.
	rep.ReferenceVersion = suite.Build{}
	out = render(rep)
	if !strings.Contains(out, "UNIDENTIFIED") {
		t.Fatalf("an unidentified reference passed silently:\n%s", out)
	}
	if !strings.Contains(out, "could not determine") {
		t.Fatalf("the reference line does not say the probe failed:\n%s", out)
	}
}
