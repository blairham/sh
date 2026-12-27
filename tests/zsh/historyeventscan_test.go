// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/dialect/zsh"
	"github.com/blairham/sh/interp"
)

// The four axes where this shell's expander reads a character differently from
// the other two, asserted as preset values.
//
// The values rather than the behavior, for the reason
// TestZshAnswersNoToHistoryExpansionInAScript gives: zsh has no `set -o
// history`, so a zsh script can never turn the list on and no transcript this
// package can run reaches the engine at all. The behavior each value produces
// is pinned in internal/histexpand, where the engine takes the vector
// directly — TestAQuoteAfterTheEventCharacter,
// TestAnEventCharacterInsideAnEventName, TestABracedEventReference and
// TestTheLastWordEndsTheDesignator.
//
// Measured 2026-09-18 on zsh 5.9.2 through a pseudo-terminal with a two-row
// prompt, against a one-line list:
//
//	echo "T!'x E"        T!'x E                  the `!` is text
//	printf %s T!`echo z`E  T!zE                  and before a backquote too
//	X!ab!cdY             event not found: ab!    the name stops after the `!`
//	!{x}                 event not found: x      the braced form
//	!!:$-3               no such word in event   a `$` does not end it
//	!!:$-                no such word in event
//
// bash 5.3.20 in a script and ksh93u+ at a prompt answer the opposite of every
// one, which is what makes each of them an axis rather than the engine's.
func TestZshReadsAnEventNameItsOwnWay(t *testing.T) {
	t.Parallel()
	s := zsh.Semantics()
	for _, c := range []struct {
		name string
		got  interp.Answer
		want interp.Answer
	}{
		{"HistoryQuoteEndsAnEventReference", s.HistoryQuoteEndsAnEventReference, interp.Yes},
		{"HistoryEventCharClosesAnEventName", s.HistoryEventCharClosesAnEventName, interp.Yes},
		{"HistoryBracedEventReference", s.HistoryBracedEventReference, interp.Yes},
		{"HistoryLastWordEndsTheDesignator", s.HistoryLastWordEndsTheDesignator, interp.No},
	} {
		if c.got != c.want {
			t.Errorf("%s is %v, want %v", c.name, c.got, c.want)
		}
	}
	// And the two this shell shares with one of the others, so that a preset
	// moved for a different column does not quietly take zsh with it.
	if got := s.HistoryFirstWordEndsARange; got != interp.Yes {
		t.Errorf("HistoryFirstWordEndsARange is %v, want Yes — `!!:1-^` is `a` here as it is in bash", got)
	}
	if got := s.HistoryWordwiseSubstitutionModifier; got != interp.No {
		t.Errorf("HistoryWordwiseSubstitutionModifier is %v, want No — `:G` is `illegal modifier: G` here", got)
	}
}

// A backslash in a history substitution's replacement escapes what follows
// it, and it happens **twice**.
//
// See Semantics.HistorySubstitutionUnescapesTheReplacement for the panel.
// Measured 2026-09-30 at a prompt: `!!:s/o/\\\\X/` written with four
// backslashes comes back with one, where bash 5.3.20 and 3.2.57 come back
// with four.
//
// **The expansion is run and not only the axis read**, which is what a
// surviving mutant asked for: the engine's own tests build their
// histexpand.Chars by hand, so an axis that was never wired into
// Runner.HistoryChars passed every one of them. This row goes through the
// runner, which is the only place the answer and the expander meet.
func TestZshSubstitutionUnescapesTheReplacementTwice(t *testing.T) {
	t.Parallel()
	if got := zsh.Semantics().HistorySubstitutionUnescapesTheReplacement; got != interp.Yes {
		t.Errorf("HistorySubstitutionUnescapesTheReplacement is %v, want Yes", got)
	}
	sem, diag, d := zsh.Semantics(), zsh.Diagnostics(), zsh.Dialect()
	r := &interp.Runner{
		Semantics: &sem, Diagnostics: &diag, Name: "zsh",
		// Set because the guard in internal/dialecttest asks for it: a nil
		// Dialect is the core, so any nested parse would run as a shell this
		// row is not about.
		Dialect: &d,
	}
	zsh.Apply(r)
	// Always, not the route-gated entry point: zsh does not expand history
	// in a script, so the gated one returns the line untouched and the row
	// would pass whatever the rule did.
	res, err := r.ExpandHistoryAlways(`echo !!:s/o/\\\\X/`, []string{"echo one two one"}, 1)
	if err != nil {
		t.Fatalf("expanding: %v", err)
	}
	if want := `echo ech\X one two one`; res.Line != want {
		t.Errorf("expanded to %q, want %q", res.Line, want)
	}
}

// A `:h` or `:t` takes a count of components to keep, and the refusal past
// the end carries this shell's wording.
//
// See Semantics.HistoryHeadAndTailTakeACount. **The expansion is run and not
// only the axis read**: this is the third front in a row where the survivor
// said nothing exercised the wiring, because the engine's own tests build
// their histexpand.Chars by hand and never go through Runner.HistoryChars.
func TestZshHeadAndTailTakeACount(t *testing.T) {
	t.Parallel()
	if got := zsh.Semantics().HistoryHeadAndTailTakeACount; got != interp.Yes {
		t.Errorf("HistoryHeadAndTailTakeACount is %v, want Yes", got)
	}
	sem, diag, d := zsh.Semantics(), zsh.Diagnostics(), zsh.Dialect()
	r := &interp.Runner{
		Semantics: &sem, Diagnostics: &diag, Name: "zsh",
		// See the guard in internal/dialecttest: a nil Dialect is the core.
		Dialect: &d,
	}
	zsh.Apply(r)
	for _, c := range []struct{ in, want string }{
		{"echo !1:1:h2", "echo /my"},
		{"echo !1:1:t2", "echo for/testing"},
		{"echo !1:1:h0", "echo /my/path/for"},
	} {
		res, err := r.ExpandHistoryAlways(c.in, []string{"echo /my/path/for/testing"}, 1)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if res.Line != c.want {
			t.Errorf("%s expanded to %q, want %q", c.in, res.Line, c.want)
		}
	}
	// And the refusal, through the shell's own wording rather than the
	// engine's Go text — `zsh: modifier failed: t`, measured.
	_, err := r.ExpandHistoryAlways("echo !1:1:t3", []string{"echo a/b/c"}, 1)
	if err == nil {
		t.Fatal("an over-counted tail was accepted")
	}
	if got, want := r.HistoryExpansionRefusal(err), "modifier failed: t"; got != want {
		t.Errorf("the refusal reads %q, want %q", got, want)
	}
	// And the substrate's own fallback, which the row above cannot reach: a
	// dialect supplying a wording never uses it, and this is the only
	// dialect that can raise the error at all. Asserted with the wording
	// cleared, because otherwise the fallback is unreachable text that any
	// sentence would satisfy — a mutant on it survived until this row.
	bare := zsh.Diagnostics()
	bare.HistoryModifierFailed = ""
	r2 := &interp.Runner{Semantics: &sem, Diagnostics: &bare, Name: "zsh", Dialect: &d}
	zsh.Apply(r2)
	if _, err2 := r2.ExpandHistoryAlways("echo !1:1:t3", []string{"echo a/b/c"}, 1); err2 == nil {
		t.Error("an over-counted tail was accepted with the wording cleared")
	} else if got, want := r2.HistoryExpansionRefusal(err2), "modifier failed: t"; got != want {
		t.Errorf("the fallback reads %q, want %q", got, want)
	}
}

// `:P` makes the word an absolute, resolved path, and bash has no such
// modifier.
//
// See Semantics.HistoryAbsolutePathModifier. The expansion is run through the
// runner, which is the only place the axis, the modifier and the resolver
// meet — and the resolver is the reason this row matters beyond the axis
// read: a nil one makes `:P` the identity, which passes the suite chunk.
func TestZshAbsolutePathModifier(t *testing.T) {
	t.Parallel()
	if got := zsh.Semantics().HistoryAbsolutePathModifier; got != interp.Yes {
		t.Errorf("HistoryAbsolutePathModifier is %v, want Yes", got)
	}
	base := t.TempDir()
	resolved, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatalf("resolving the temp directory: %v", err)
	}
	if mkErr := os.MkdirAll(filepath.Join(resolved, "real", "dir"), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	if linkErr := os.Symlink("real", filepath.Join(resolved, "link")); linkErr != nil {
		t.Fatal(linkErr)
	}
	sem, diag, d := zsh.Semantics(), zsh.Diagnostics(), zsh.Dialect()
	r := &interp.Runner{
		Semantics: &sem, Diagnostics: &diag, Name: "zsh",
		// See the guard in internal/dialecttest: a nil Dialect is the core.
		Dialect: &d,
		Dir:     resolved,
	}
	zsh.Apply(r)
	// A link and a missing tail in one word, so the row fails for an
	// identity resolver and for a strict one alike.
	res, err := r.ExpandHistoryAlways("echo !1:1:P", []string{"echo link/nope"}, 1)
	if err != nil {
		t.Fatalf("expanding: %v", err)
	}
	if want := "echo " + resolved + "/real/nope"; res.Line != want {
		t.Errorf("expanded to %q, want %q", res.Line, want)
	}
}
