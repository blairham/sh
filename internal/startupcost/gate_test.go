// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package startupcost_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blairham/sh/internal/startupcost"
)

// The performance gate, and the tests that prove it can bite.
//
// #1403 is the requirement: "performance is a must requirement before 0.0.0,
// no dialect can be slower than the original", and "our zsh MUST be faster
// than zsh". Faster, not comparable. The benchmarks in this package report;
// this one fails.

// gateVariable is what turns the gate on.
//
// A separate target rather than part of `go test ./...`, and the reason is the
// same one `make startup` is a separate target for: this spawns several
// thousand processes, takes minutes, and is the one measurement in the tree
// whose answer depends on what else the machine is doing. Wiring it into the
// unit lane would make every unrelated change's build depend on the load
// average, which is how a gate gets deleted.
//
// What makes it a gate rather than a report is that it *fails*, and what keeps
// it honest when nobody is looking is that the three tests below it always
// run: they prove a slower dialect is caught, a refusing one is not scored as
// a pass, and the answer the workload is checked against is the panel's. Those
// need no measurement and cost no time, so the machinery cannot rot unnoticed
// between releases.
const gateVariable = "SH_PERFGATE"

// scopeVariable names the pairs whose losses fail the gate, comma-separated;
// unset gates them all. See startupcost.Scope, and ci.yml for the pairs CI
// gates today (#6459).
const scopeVariable = "SH_PERFGATE_GATED"

// scopeFrom splits a scopeVariable value into pair names, dropping blanks so
// that a trailing comma is not a pair called "".
func scopeFrom(v string) []string {
	var out []string
	for _, f := range strings.Split(v, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// TestAScopedGateReportsTheRestAndGatesTheNamed is #6459's scope made
// executable. Both halves, because either alone passes with the other broken:
// a slower pair outside the scope must be reported and not fail, and a slower
// pair inside it must still fail. An unmeasured row outside the scope stays
// unmeasured, and a name that matches nothing is an error rather than a scope
// that gates nothing.
func TestAScopedGateReportsTheRestAndGatesTheNamed(t *testing.T) {
	t.Parallel()
	var workload startupcost.Case
	for _, c := range startupcost.Cases() {
		if c.Gating {
			workload = c
		}
	}
	slower := func(name string) startupcost.Comparison {
		return startupcost.Comparison{
			Pair: startupcost.Pair{Name: name},
			Case: workload,
			Ours: startupcost.Result{Best: at(4 * time.Millisecond), Samples: 4},
			Real: startupcost.Result{Best: at(2 * time.Millisecond), Samples: 4},
			Start: &startupcost.Comparison{
				Pair: startupcost.Pair{Name: name},
				Ours: startupcost.Result{Best: at(time.Millisecond), Samples: 4},
				Real: startupcost.Result{Best: at(time.Millisecond), Samples: 4},
			},
		}
	}
	broken := slower("unmeasured-outside")
	broken.Err = errors.New("did not start")
	cs := []startupcost.Comparison{slower("inside"), slower("outside"), broken}

	scoped, err := startupcost.Scope(cs, scopeFrom(" inside, "))
	if err != nil {
		t.Fatal(err)
	}
	gating, reported, unmeasured := startupcost.Failures(scoped)
	if want := []string{"inside/" + workload.Name}; !slices.Equal(gating, want) {
		t.Errorf("gating = %v, want %v: a slower pair the scope names must still fail", gating, want)
	}
	if want := []string{"outside/" + workload.Name}; !slices.Equal(reported, want) {
		t.Errorf("reported = %v, want %v: a slower pair outside the scope is reported, not gated", reported, want)
	}
	if len(unmeasured) != 1 {
		t.Errorf("unmeasured = %v: a row the scope leaves out may not go missing", unmeasured)
	}
	if !cs[1].Gating() {
		t.Error("Scope changed the caller's comparisons rather than a copy")
	}

	// Unscoped, every pair gates: the same three rows fail twice.
	all, err := startupcost.Scope(cs, scopeFrom(""))
	if err != nil {
		t.Fatal(err)
	}
	if gating, _, _ := startupcost.Failures(all); len(gating) != 2 {
		t.Errorf("with no scope, gating = %v, want both slower pairs", gating)
	}

	if _, err := startupcost.Scope(cs, []string{"inside", "bsah"}); err == nil {
		t.Error("a scope naming a pair that was not measured was accepted, so a typo would gate nothing")
	}
}

// TestNoDialectIsSlowerThanItsOriginal is the release gate for v0.0.0.
func TestNoDialectIsSlowerThanItsOriginal(t *testing.T) {
	if os.Getenv(gateVariable) == "" {
		t.Skipf("the performance gate is off; run `make perfgate` (%s=1) to measure it", gateVariable)
	}
	dir := buildDirFor(t)
	pairs := startupcost.Pairs(dir)
	// Enough samples that the minimum is a clean spawn rather than a lucky
	// one, and few enough that the whole gate is minutes and not hours.
	// Spread over batches so the minimum is not drawn from one contiguous
	// window of the machine's day; see startupcost.Measure.
	const batches, per = 5, 20
	got, err := startupcost.Scope(
		startupcost.Measure(pairs, startupcost.Cases(), batches, per),
		scopeFrom(os.Getenv(scopeVariable)),
	)
	if err != nil {
		t.Fatal(err)
	}
	report := startupcost.Report(got)
	t.Logf("\n%s", report)

	slower, notGating, unmeasured := startupcost.Failures(got)
	// An unmeasured comparison is not a pass. A reference shell that is not
	// installed is the only acceptable form of it, and it is reported rather
	// than swallowed so that a gate run on a machine missing half the panel
	// cannot read as a green one.
	for _, u := range unmeasured {
		t.Errorf("not measured, so not passed: %s", u)
	}
	// Logged and not failed. These rows lost, and the reason they do not stop
	// a release is in Cases: the bare case's floor on Linux is the Go
	// runtime's process start, which is not this repository's to win. Printed
	// every run anyway, because a regression in what every subshell pays is
	// worth a reader's attention even when it is not a gate.
	if len(notGating) > 0 {
		t.Logf("slower, reported but not gating (see startupcost.Cases and #2813): %s",
			strings.Join(notGating, ", "))
	}
	// The gating row is graded net of each shell's own bare start (#6496):
	// what it asks is whether the interpreter is slower, and the start it
	// would otherwise pay for twice is the bare row above.
	if len(slower) > 0 {
		t.Errorf(
			"these dialects are slower than the shell they claim to be on the gating case, net of each shell's own start, which #1403 does not allow before v0.0.0: %s\n%s",
			strings.Join(slower, ", "),
			report,
		)
	}
}

// TestTheBareCaseIsMeasuredButDoesNotGate is #2813's decision made executable.
//
// The bar changed shape rather than loosening, and the difference between
// those two is exactly one property: a slower *workload* still fails. So both
// halves are asserted here, on hand-built comparisons that cost no
// measurement — the same reason the rest of the guards in this file run in
// the unit lane. A version of this test that only checked the bare half would
// go on passing if Gating were deleted and nothing gated at all.
func TestTheBareCaseIsMeasuredButDoesNotGate(t *testing.T) {
	t.Parallel()
	// A row that lost. Where the case is graded net of a start, it is given
	// one that is level on both sides, so the loss is in the case itself and
	// survives the subtraction; a row with no start would be unmeasured, which
	// is a different bucket and not what this test is about.
	lost := func(c startupcost.Case) startupcost.Comparison {
		cmp := startupcost.Comparison{
			Pair: startupcost.Pair{Name: "behind"},
			Case: c,
			Ours: startupcost.Result{Best: at(4 * time.Millisecond), Samples: 4},
			Real: startupcost.Result{Best: at(2 * time.Millisecond), Samples: 4},
		}
		if c.NetOf != "" {
			cmp.Start = &startupcost.Comparison{
				Pair: cmp.Pair,
				Case: startupcost.Case{Name: c.NetOf},
				Ours: startupcost.Result{Best: at(time.Millisecond), Samples: 4},
				Real: startupcost.Result{Best: at(time.Millisecond), Samples: 4},
			}
		}
		return cmp
	}
	var bare, workload startupcost.Case
	for _, c := range startupcost.Cases() {
		switch c.Name {
		case "bare":
			bare = c
		case "workload":
			workload = c
		}
	}
	if bare.Name == "" || workload.Name == "" {
		t.Fatalf("Cases() no longer offers both a bare and a workload case: %+v", startupcost.Cases())
	}

	gating, reported, unmeasured := startupcost.Failures([]startupcost.Comparison{lost(bare)})
	if len(gating) != 0 {
		t.Errorf(
			"a slower bare row failed the release gate: %v — #2813 settled that the bare floor on Linux is the Go runtime's process start, not this repository's to win",
			gating,
		)
	}
	if len(reported) != 1 {
		t.Errorf(
			"a slower bare row was not reported at all (%v); not gating means it does not stop a release, not that it may go missing",
			reported,
		)
	}
	if len(unmeasured) != 0 {
		t.Errorf("a measured row was counted as unmeasured: %v", unmeasured)
	}

	gating, reported, _ = startupcost.Failures([]startupcost.Comparison{lost(workload)})
	if len(gating) != 1 {
		t.Errorf(
			"a slower workload row did not fail the release gate (%v), so the bar has no teeth left: the workload is interpreter throughput and is the half #1403 still asks us to win",
			gating,
		)
	}
	if len(reported) != 0 {
		t.Errorf("a slower workload row was demoted to a mere report: %v", reported)
	}

	// The verdict a reader sees has to separate them too. A bare row printing
	// a bare "SLOWER" is what let "perfgate is failing" travel for a week.
	bareRow := startupcost.Report([]startupcost.Comparison{lost(bare)})
	if !strings.Contains(bareRow, "SLOWER (not gating)") {
		t.Errorf("the report does not mark a slower bare row as non-gating, so it reads as a release blocker:\n%s", bareRow)
	}
	workRow := startupcost.Report([]startupcost.Comparison{lost(workload)})
	if strings.Contains(workRow, "not gating") {
		t.Errorf("the report marked a slower workload row as non-gating, which is the one row that does gate:\n%s", workRow)
	}
}

// TestAnUnmeasuredBareRowStillFails is the hole the change above could have
// opened.
//
// "The bare case does not gate" is about a row that was measured and lost. A
// bare row that could not be measured is a different animal — a reference
// shell missing, a refusal, an answer that was not the panel's — and it has
// to keep failing, or a machine with no bash on it reads as green on half the
// table. Failures returns it in its own bucket for that reason, and this says
// so.
func TestAnUnmeasuredBareRowStillFails(t *testing.T) {
	t.Parallel()
	c := startupcost.Comparison{
		Pair: startupcost.Pair{Name: "no-reference"},
		Case: startupcost.Case{Name: "bare", Gating: false},
		Err:  errors.New("the reference shell is not installed here"),
	}
	gating, reported, unmeasured := startupcost.Failures([]startupcost.Comparison{c})
	if len(unmeasured) != 1 {
		t.Errorf(
			"an unmeasurable bare row was not reported as unmeasured (%v); not gating must not swallow a measurement that never happened",
			unmeasured,
		)
	}
	if len(gating) != 0 || len(reported) != 0 {
		t.Errorf("an unmeasurable row was also counted as a timing loss: gating=%v reported=%v", gating, reported)
	}
}

// TestTheGateCatchesADialectThatIsSlower is what says the gate is wired the
// right way round.
//
// A guard nothing has ever tripped is a guard nobody knows the shape of, and
// this package has the scar: a benchmark whose shell *refused* the construct
// it was timing reported no regression at all, three separate times
// (docs/design/startup.md). So the failure is manufactured here on purpose.
//
// The slow half is a **wrapper script** that burns a fixed amount of time and
// then execs the reference shell with the same arguments, so it is the same
// shell reached by a slower road: the answer is identical and only the time
// differs. That needs no second shell installed to make the point.
//
// The delay is paid on the workload and **not** on the bare start, and the
// gate's own two cases are measured. That is what puts the manufactured loss
// where #6496's grading looks: the workload is graded net of each shell's own
// start, so a wrapper that burned its time on every program would be slower
// by the same amount on both rows and the subtraction would take it straight
// back out. A loss the gate is built to subtract is not a loss it is built to
// catch. This one is in the interpretation, and the net row has to see it.
//
// The first draft of this test tried to make one side slower by giving it a
// heavier *program*, and it could not work: Measure hands both halves of a
// pair the same Case.Program, by construction, because a comparison between
// two different programs is not a comparison. It came out at 1.00x — 54.70ms
// against 54.97ms, both sides running the heavy loop — and failed three runs
// in four, which is a flaky test manufacturing false kills rather than a gate
// being checked. What is slow here has to be the subject.
func TestTheGateCatchesADialectThatIsSlower(t *testing.T) {
	t.Parallel()
	reference, ok := anyReference()
	if !ok {
		t.Skip("no reference shell here to compare against itself")
	}
	workload := caseNetOfAStart(t)
	start := caseNamed(t, workload.NetOf)
	slow := reference
	slow.Path = slowWrapper(t, reference.Path, start.Program)
	pair := startupcost.Pair{Name: "deliberately-slow", Ours: slow, Real: reference}
	// A second pair, the reference against itself, and only so that there is
	// a second start in the run: a row handed the wrong pair's start would be
	// graded on a subtraction from somebody else's run.
	level := startupcost.Pair{Name: "level", Ours: reference, Real: reference}
	// And a third case ahead of the start, running the same program under
	// another name, so that a row handed the wrong case of its own pair is
	// seen too: with only two cases, "any other case" and "the start" are
	// the same answer.
	decoy := startupcost.Case{Name: "decoy", Program: start.Program}
	got := startupcost.Measure([]startupcost.Pair{pair, level}, []startupcost.Case{decoy, start, workload}, 1, 3)
	if len(got) != 6 {
		t.Fatalf("measured %d comparisons, want 6", len(got))
	}
	rows := map[string]startupcost.Comparison{}
	for _, c := range got {
		rows[c.Pair.Name+"/"+c.Case.Name] = c
	}
	// Measure has to hand each row the start it measured beside it for the
	// same pair, and not some other start: the subtraction is only honest
	// when both terms came from the same subjects in the same run.
	for _, p := range []string{pair.Name, level.Name} {
		row, startRow := rows[p+"/"+workload.Name], rows[p+"/"+start.Name]
		if err := row.Unmeasured(); err != nil {
			t.Fatalf("%s could not be measured: %v\n%s", p, err, startupcost.Report(got))
		}
		if row.Start == nil {
			t.Fatalf("Measure did not give %s's %s row its %s start, so the net grading never ran",
				p, workload.Name, start.Name)
		}
		if row.Start.Pair.Name != p || row.Start.Case.Name != start.Name ||
			row.Start.Ours.Best != startRow.Ours.Best || row.Start.Real.Best != startRow.Real.Best {
			t.Errorf("%s's %s row was graded net of %s/%s %+v/%+v, which is not the %s row measured beside it (%+v/%+v)",
				p, workload.Name, row.Start.Pair.Name, row.Start.Case.Name, row.Start.Ours.Best, row.Start.Real.Best,
				start.Name, startRow.Ours.Best, startRow.Real.Best)
		}
	}
	row := rows[pair.Name+"/"+workload.Name]
	if row.Passed() {
		t.Errorf(
			"a shell reached by a road that burns tens of milliseconds on the workload was reported as faster than the same shell (net %.2fx), so the gate cannot catch a slow interpreter:\n%s",
			row.NetRatio(),
			startupcost.Report(got),
		)
	}
	gating, _, _ := startupcost.Failures([]startupcost.Comparison{row})
	if len(gating) != 1 {
		t.Errorf("a slower %s row did not fail the gate (%v):\n%s", workload.Name, gating, startupcost.Report(got))
	}
}

// slowWrapper is a shell that is the given shell plus a fixed delay on every
// program except spare.
//
// A busy loop rather than `sleep`, because what is being manufactured is slow
// work and sleep is the one thing a scheduler is free to return from early.
// The count is large enough that the delay is tens of milliseconds — an order
// of magnitude above the spread this package sees at load 30 — so three
// samples settle it and the test does not become the flaky thing it is
// checking for.
//
// It ends in `exec`, so the process the gate times really is the reference
// shell answering the reference shell's answer; nothing about the output can
// differ. The program is the wrapper's second argument, after `-c`.
func slowWrapper(t *testing.T, realPath, spare string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "slow-shell")
	body := "#!/bin/sh\n" +
		"if [ \"$2\" != '" + spare + "' ]; then\n" +
		"\ti=0\n\twhile [ $i -lt 40000 ]; do i=$((i + 1)); done\n" +
		"fi\n" +
		"exec " + realPath + " \"$@\"\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestTheWorkloadIsGradedNetOfItsStart is #6496's decision made executable.
//
// The decision has two halves and a test of either alone would pass with the
// other deleted. A dialect that is slower **only at starting** has to pass the
// workload row, because the start is the bare row's to report; and a dialect
// whose start is level and whose interpretation is slower has to fail it,
// because that is the half the gate is for. Hand-built comparisons, so it
// costs no measurement and runs in the unit lane like the other guards here.
func TestTheWorkloadIsGradedNetOfItsStart(t *testing.T) {
	t.Parallel()
	workload := caseNetOfAStart(t)
	if !workload.Gating {
		t.Fatalf("the case graded net of a start is %q, and it does not gate", workload.Name)
	}
	start := caseNamed(t, workload.NetOf)
	if start.NetOf != "" {
		t.Fatalf("the start %q is itself graded net of %q, so nothing is a start", start.Name, start.NetOf)
	}
	row := func(oursWhole, oursStart, realWhole, realStart time.Duration) startupcost.Comparison {
		pair := startupcost.Pair{Name: "net"}
		return startupcost.Comparison{
			Pair: pair,
			Case: workload,
			Ours: startupcost.Result{Best: at(oursWhole), Samples: 4},
			Real: startupcost.Result{Best: at(realWhole), Samples: 4},
			Start: &startupcost.Comparison{
				Pair: pair,
				Case: start,
				Ours: startupcost.Result{Best: at(oursStart), Samples: 4},
				Real: startupcost.Result{Best: at(realStart), Samples: 4},
			},
		}
	}
	const ms = time.Millisecond

	// Slower on the whole run, and all of it start: 6.0 against 4.0 whole,
	// 3.0 against 3.5 once each start is off. This is the shape every main
	// run has had, and it has to pass.
	startOnly := row(6*ms, 3*ms, 4*ms, ms/2)
	if got := startOnly.Ratio(); got != 1.5 {
		t.Fatalf("the whole-run ratio is %.3f, want 1.500", got)
	}
	if !startOnly.Passed() {
		t.Errorf(
			"a dialect slower only at starting failed the workload row (whole %.2fx, net %.2fx): the start is the bare row's to report, and #6496 took it out of this one",
			startOnly.Ratio(),
			startOnly.NetRatio(),
		)
	}
	gating, reported, unmeasured := startupcost.Failures([]startupcost.Comparison{startOnly})
	if len(gating)+len(reported)+len(unmeasured) != 0 {
		t.Errorf(
			"a row that passes net of its start was sorted as a failure: gating=%v reported=%v unmeasured=%v",
			gating,
			reported,
			unmeasured,
		)
	}
	report := startupcost.Report([]startupcost.Comparison{startOnly})
	for _, want := range []string{"1.50x", "0.86x", "ours net", "orig net", "3.00ms", "3.50ms", "FASTER"} {
		if !strings.Contains(report, want) {
			t.Errorf("the report does not carry %q, so the whole run and the net figure are not both visible:\n%s",
				want, report)
		}
	}

	// Level at starting and slower at the work: 5.0 against 4.0 whole and
	// 4.0 against 3.0 net. This is the loss the gate exists for.
	slowWork := row(5*ms, ms, 4*ms, ms)
	if slowWork.Passed() {
		t.Errorf("a dialect whose interpretation is slower passed the workload row (net %.2fx)", slowWork.NetRatio())
	}
	if gating, _, _ := startupcost.Failures([]startupcost.Comparison{slowWork}); len(gating) != 1 {
		t.Errorf("a slower interpreter did not fail the gate: %v", gating)
	}

	// Faster on the whole run and slower net of start: 3.5 against 4.0
	// whole, 3.0 against 2.5 net. The whole-run ratio alone would pass this.
	fastStartSlowWork := row(3*ms+ms/2, ms/2, 4*ms, ms+ms/2)
	if fastStartSlowWork.Passed() {
		t.Errorf(
			"a dialect whose interpretation is slower passed because its start was faster (whole %.2fx, net %.2fx); the net figure is the graded one",
			fastStartSlowWork.Ratio(),
			fastStartSlowWork.NetRatio(),
		)
	}

	// The requirement's one word still holds net of start: level is not
	// faster, and one nanosecond either side answers.
	if row(4*ms, ms, 5*ms, 2*ms).Passed() {
		t.Error("a net tie was reported as faster; the requirement is faster, not comparable")
	}
	if !row(4*ms-1, ms, 5*ms, 2*ms).Passed() {
		t.Error("a dialect one nanosecond faster net of its start did not pass")
	}
}

// TestANetRowWithNothingToSubtractIsNotMeasured is the hole the subtraction
// could open.
//
// A row graded net of its start is graded on a difference, and a difference
// with a missing or meaningless term is not a smaller number, it is no number.
// If the start was not measured beside it, or could not be, or is not shorter
// than the whole run, the row must be unmeasured — never graded on its whole
// time instead, and never on whatever the subtraction left.
func TestANetRowWithNothingToSubtractIsNotMeasured(t *testing.T) {
	t.Parallel()
	workload := caseNetOfAStart(t)
	start := caseNamed(t, workload.NetOf)
	base := func() startupcost.Comparison {
		return startupcost.Comparison{
			Pair: startupcost.Pair{Name: "no-start"},
			Case: workload,
			// Far faster on the whole run, so a row that fell back to the
			// whole time would pass and the test would see it.
			Ours: startupcost.Result{Best: at(time.Millisecond), Samples: 4},
			Real: startupcost.Result{Best: at(10 * time.Millisecond), Samples: 4},
		}
	}
	missing := base()
	failed := base()
	failed.Start = &startupcost.Comparison{Case: start, Err: errors.New("the reference refused `:`")}
	longer := base()
	longer.Start = &startupcost.Comparison{
		Case: start,
		Ours: startupcost.Result{Best: at(2 * time.Millisecond), Samples: 4},
		Real: startupcost.Result{Best: at(time.Millisecond), Samples: 4},
	}
	for name, c := range map[string]startupcost.Comparison{
		"no start measured":             missing,
		"the start could not be":        failed,
		"the start is longer than work": longer,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if c.Unmeasured() == nil {
				t.Error("a row with nothing honest to subtract was graded")
			}
			if c.Passed() {
				t.Errorf("a row with nothing honest to subtract passed (whole %.2fx)", c.Ratio())
			}
			gating, reported, unmeasured := startupcost.Failures([]startupcost.Comparison{c})
			if len(unmeasured) != 1 || len(gating) != 0 || len(reported) != 0 {
				t.Errorf("sorted as gating=%v reported=%v unmeasured=%v, want it unmeasured alone",
					gating, reported, unmeasured)
			}
			if !strings.Contains(startupcost.Report([]startupcost.Comparison{c}), "NOT MEASURED") {
				t.Errorf("the report does not say the row was not measured:\n%s",
					startupcost.Report([]startupcost.Comparison{c}))
			}
		})
	}
}

// caseNetOfAStart is the gate's case that is graded net of another, read out
// of Cases so these tests cannot drift from what the gate runs.
func caseNetOfAStart(tb testing.TB) startupcost.Case {
	tb.Helper()
	for _, c := range startupcost.Cases() {
		if c.NetOf != "" {
			return c
		}
	}
	tb.Fatal("no case of the gate is graded net of a start, so the workload is graded on a start it pays twice (#6496)")
	return startupcost.Case{}
}

// caseNamed is the gate's case of that name.
func caseNamed(tb testing.TB, name string) startupcost.Case {
	tb.Helper()
	for _, c := range startupcost.Cases() {
		if c.Name == name {
			return c
		}
	}
	tb.Fatalf("the gate has no case named %q", name)
	return startupcost.Case{}
}

// TestAComparisonThatCouldNotBeMeasuredNeverPasses is the assertion the
// refusal test below cannot make.
//
// It is here because the obvious probe does not discriminate. When Measure
// gives up on a subject it leaves that side with no samples and a zero time,
// so `ours < original` is `0 < 0` and Passed answers false whether or not it
// consults Err — which means the refusal test would go on passing with the
// Err check deleted. The dangerous case is a subject that answered for a
// while and then stopped: real times on both sides, a real Err, and a
// comparison that would read as a pass. Built by hand, because Measure cannot
// be made to produce it on demand.
func TestAComparisonThatCouldNotBeMeasuredNeverPasses(t *testing.T) {
	t.Parallel()
	c := startupcost.Comparison{
		Pair: startupcost.Pair{Name: "stopped-halfway"},
		Case: startupcost.Case{Name: "workload"},
		Ours: startupcost.Result{Best: at(time.Millisecond), Samples: 4},
		Real: startupcost.Result{Best: at(10 * time.Millisecond), Samples: 4},
		Err:  errors.New("stopped answering partway through"),
	}
	if c.Passed() {
		t.Error(
			"a comparison carrying an error was reported as a pass on the strength of its times, so a shell that stopped working halfway through would clear the gate",
		)
	}
	if !strings.Contains(startupcost.Report([]startupcost.Comparison{c}), "NOT MEASURED") {
		t.Error("the report does not mark a comparison that carries an error as unmeasured")
	}
}

// TestATieIsNotAPass pins the one word the requirement turns on.
//
// "No dialect can be slower than the original" and "our zsh MUST be faster
// than zsh" — faster, not comparable. So the comparison is strict, with no
// tolerance and no epsilon, and this is what says so: a `<=` in Passed would
// let a dialect that merely drew level clear a gate that asks it to win.
//
// Not hypothetical. Measured the day this landed, ours-zsh came in at 4.26ms
// against real zsh's 4.28ms on the bare case, which is a tie dressed as a
// 1.00x win — exactly the reading this refuses, and the reason the figure was
// reported as a tie rather than claimed.
func TestATieIsNotAPass(t *testing.T) {
	t.Parallel()
	tie := func(ours, theirs time.Duration) startupcost.Comparison {
		return startupcost.Comparison{
			Pair: startupcost.Pair{Name: "level"},
			Case: startupcost.Case{Name: "bare"},
			Ours: startupcost.Result{Best: at(ours), Samples: 4},
			Real: startupcost.Result{Best: at(theirs), Samples: 4},
		}
	}
	if tie(3*time.Millisecond, 3*time.Millisecond).Passed() {
		t.Error(
			"a dialect exactly level with the shell it claims to be was reported as faster; the requirement is faster, not comparable",
		)
	}
	// The neighbors, so that this pins the boundary rather than merely
	// disliking equality: one nanosecond either side has to answer.
	if !tie(3*time.Millisecond-1, 3*time.Millisecond).Passed() {
		t.Error(
			"a dialect one nanosecond faster than the original did not pass, so the comparison is not strict but backwards",
		)
	}
	if tie(3*time.Millisecond+1, 3*time.Millisecond).Passed() {
		t.Error("a dialect one nanosecond slower than the original passed")
	}
}

// at is a Timing whose two clocks agree, for the tests that are about the
// comparison rather than about which clock it reads.
//
// CPU set as well as wall rather than left zero, deliberately: a zero CPU
// figure means "the kernel gave no accounting for this run" elsewhere in the
// package, and a fixture that quietly relied on that would be asserting
// something other than what it says.
func at(d time.Duration) startupcost.Timing { return startupcost.Timing{Wall: d, CPU: d} }

// TestTheReportSaysWhetherARedRowIsWorkOrLoad is what makes the CPU column
// worth printing rather than merely present.
//
// The two kinds of red are the whole reason this package was hard to read: a
// dialect that really does more work, and a run that spent its time waiting
// behind something else on the machine. #1403's closing run recorded zsh/bare
// as FASTER at load 26 and SLOWER at load 60 on the same tree, which is the
// second kind wearing the first kind's verdict — and "perfgate is failing"
// was then passed on for a week with nobody able to say which it was.
//
// Both rows here are SLOWER on the wall clock. What separates them is the CPU
// ratio, so the assertion is that the report carries it.
func TestTheReportSaysWhetherARedRowIsWorkOrLoad(t *testing.T) {
	t.Parallel()
	row := func(name string, ours, theirs startupcost.Timing) startupcost.Comparison {
		return startupcost.Comparison{
			Pair: startupcost.Pair{Name: name},
			Case: startupcost.Case{Name: "bare"},
			Ours: startupcost.Result{Best: ours, Samples: 4},
			Real: startupcost.Result{Best: theirs, Samples: 4},
		}
	}
	doesMoreWork := row("works-harder",
		startupcost.Timing{Wall: 4 * time.Millisecond, CPU: 4 * time.Millisecond},
		startupcost.Timing{Wall: 2 * time.Millisecond, CPU: 2 * time.Millisecond})
	waitedBehindTheMachine := row("waited",
		startupcost.Timing{Wall: 4 * time.Millisecond, CPU: time.Millisecond},
		startupcost.Timing{Wall: 2 * time.Millisecond, CPU: 2 * time.Millisecond})

	if doesMoreWork.Passed() || waitedBehindTheMachine.Passed() {
		t.Fatal(
			"both rows are meant to be slower on the wall clock, which is what makes the CPU column the thing that tells them apart",
		)
	}
	if got := doesMoreWork.CPURatio(); got != 2 {
		t.Errorf("a dialect burning twice the CPU reports a CPU ratio of %.2f, want 2.00", got)
	}
	if got := waitedBehindTheMachine.CPURatio(); got != 0.5 {
		t.Errorf("a dialect burning half the CPU reports a CPU ratio of %.2f, want 0.50", got)
	}
	report := startupcost.Report([]startupcost.Comparison{doesMoreWork, waitedBehindTheMachine})
	for _, want := range []string{"2.00x", "0.50x", "ours cpu", "orig cpu"} {
		if !strings.Contains(report, want) {
			t.Errorf(
				"the report does not carry %q, so a reader cannot tell a slow dialect from a busy machine:\n%s",
				want,
				report,
			)
		}
	}
}

// TestAMissingCPUAccountingIsNotTheFastestShellInTheTable is the same refusal
// the rest of this package makes about a shell that will not do the work.
//
// A run the kernel gave no accounting for comes back with a CPU of zero, and
// zero is the smallest number there is: taken as a sample it would become the
// minimum and the dialect would be reported as costing nothing at all. That
// is the failure this package has already been caught making three times in
// another guise (docs/design/startup.md), so the ratio has to answer 0 —
// "nothing to compare" — rather than a very good number.
func TestAMissingCPUAccountingIsNotTheFastestShellInTheTable(t *testing.T) {
	t.Parallel()
	c := startupcost.Comparison{
		Pair: startupcost.Pair{Name: "unaccounted"},
		Case: startupcost.Case{Name: "bare"},
		Ours: startupcost.Result{Best: startupcost.Timing{Wall: time.Millisecond}, Samples: 4},
		Real: startupcost.Result{Best: startupcost.Timing{Wall: 2 * time.Millisecond}, Samples: 4},
	}
	if got := c.CPURatio(); got != 0 {
		t.Errorf(
			"a comparison with no CPU accounting on either side reports a CPU ratio of %.2f, want 0 for `nothing to compare`",
			got,
		)
	}
}

// TestTheGateRefusesAShellThatWillNotDoTheWork is the other half, and it is
// the one the history of this package demands.
//
// A shell that cannot run the program is the fastest shell in any table. Here
// the subject exits without running anything, which is exactly the shape of a
// refused construct: the clock is perfectly happy and the answer never comes.
// The gate must report that as unmeasured, and Passed must be false for it
// whatever the times say.
func TestTheGateRefusesAShellThatWillNotDoTheWork(t *testing.T) {
	t.Parallel()
	reference, ok := anyReference()
	if !ok {
		t.Skip("no reference shell here to compare against")
	}
	if _, err := os.Stat("/usr/bin/true"); err != nil {
		t.Skipf("no /usr/bin/true here: %v", err)
	}
	// `true` takes the arguments and ignores them, which is a shell that
	// accepted `-c` and ran nothing — and it starts faster than any shell.
	refusing := startupcost.Subject{Path: "/usr/bin/true", CommandArgs: []string{"-c"}}
	pair := startupcost.Pair{Name: "will-not-work", Ours: refusing, Real: reference}
	got := startupcost.Measure([]startupcost.Pair{pair}, []startupcost.Case{{
		Name:    "workload",
		Program: workloadProgramFor(t),
		Answer:  workloadAnswerFor(t),
	}}, 1, 2)
	if len(got) != 1 {
		t.Fatalf("measured %d comparisons, want 1", len(got))
	}
	if got[0].Err == nil {
		t.Fatalf("a program that ran nothing was measured rather than refused, so the gate can be passed by not working:\n%s",
			startupcost.Report(got))
	}
	if got[0].Passed() {
		t.Error("a comparison that could not be measured was reported as a pass")
	}
	if !strings.Contains(startupcost.Report(got), "NOT MEASURED") {
		t.Errorf("the report does not say the comparison was not measured:\n%s", startupcost.Report(got))
	}
}

// TestTheWorkloadAnswerIsThePanelsOwn keeps the gate's checked answer honest.
//
// The workload's whole value is that a refusal cannot pass it, and that rests
// entirely on the expected answer being what the real shells actually print.
// An answer that had drifted — or been updated to match ours — would turn the
// check into a tautology, so it is verified against every reference shell
// installed here rather than trusted.
func TestTheWorkloadAnswerIsThePanelsOwn(t *testing.T) {
	t.Parallel()
	var checked int
	for _, p := range startupcost.Pairs(t.TempDir()) {
		if p.Real.Path == "" {
			continue
		}
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()
			_, got, err := startupcost.RunProgram(p.Real, workloadProgramFor(t))
			if err != nil {
				t.Fatalf("%s refused the gate's workload: %v", p.Name, err)
			}
			if got != workloadAnswerFor(t) {
				t.Errorf(
					"%s answers %q for the gate's workload where the gate expects %q, so the gate is checking against the wrong answer",
					p.Name,
					got,
					workloadAnswerFor(t),
				)
			}
		})
		checked++
	}
	if checked == 0 {
		t.Skip("no reference shells here to check the answer against")
	}
}

// TestEveryDialectHasAReferenceToBeGradedAgainst keeps the gate from quietly
// covering fewer dialects than it claims.
//
// The four binaries this repository builds are the four the requirement names.
// A pair that lost its reference — a renamed path, a dialect added without one
// — would be skipped by Measure with an Err, which the gate reports; but a
// dialect missing from Pairs altogether would be silently ungraded, and
// nothing else in the tree would notice.
func TestEveryDialectHasAReferenceToBeGradedAgainst(t *testing.T) {
	t.Parallel()
	want := map[string]bool{"bash": false, "zsh": false, "ksh": false, "dash": false}
	for _, p := range startupcost.Pairs("/nonexistent") {
		if _, ok := want[p.Name]; !ok {
			t.Errorf("the gate grades %q, which is not one of the four dialects", p.Name)
			continue
		}
		want[p.Name] = true
		if p.Ours.Path == "" {
			t.Errorf("%s has no binary of ours to grade", p.Name)
		}
		if len(p.Ours.CommandArgs) == 0 {
			t.Errorf("%s has no `-c` route, so the gate cannot time it", p.Name)
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("%s is not graded by the performance gate at all", name)
		}
	}
}

// TestTheGateHasBothCases guards the pair of programs.
//
// The bare case cannot check its own work and the workload can; a gate left
// with only the first would be back to timing whatever a shell felt like
// doing, which is the trap docs/design/startup.md records three instances of.
func TestTheGateHasBothCases(t *testing.T) {
	t.Parallel()
	cases := startupcost.Cases()
	if len(cases) != 2 {
		t.Fatalf("the gate has %d cases, want a bare one and a checked workload", len(cases))
	}
	var checked int
	for _, c := range cases {
		if c.Program == "" {
			t.Errorf("case %q has no program", c.Name)
		}
		if c.Answer != "" {
			checked++
		}
	}
	if checked == 0 {
		t.Error("no case checks what it printed, so the gate would score a refusal as the fastest shell in the table")
	}
}

// anyReference is a reference shell installed on this machine, for the tests
// that need *a* real shell rather than a particular one.
func anyReference() (startupcost.Subject, bool) {
	for _, p := range startupcost.Pairs("/nonexistent") {
		if p.Real.Path != "" {
			return p.Real, true
		}
	}
	return startupcost.Subject{}, false
}

// workloadProgramFor and workloadAnswerFor read the gate's own program and
// answer back out of it, so that these tests cannot drift from what the gate
// actually runs. Taken from Cases rather than copied, because a copy is how a
// test comes to prove something about text nothing uses.
func workloadProgramFor(tb testing.TB) string {
	tb.Helper()
	for _, c := range startupcost.Cases() {
		if c.Answer != "" {
			return c.Program
		}
	}
	tb.Fatal("the gate has no case that checks its answer")
	return ""
}

func workloadAnswerFor(tb testing.TB) string {
	tb.Helper()
	for _, c := range startupcost.Cases() {
		if c.Answer != "" {
			return c.Answer
		}
	}
	tb.Fatal("the gate has no case that checks its answer")
	return ""
}
