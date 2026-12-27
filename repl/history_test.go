// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package repl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

func vars(m map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) { v, ok := m[name]; return v, ok }
}

// Where the history goes, and how a session is told not to keep one.
func TestWhereTheHistoryLives(t *testing.T) {
	h := historyFrom(vars(nil), "/home/someone", ".sh_history")
	if h.path != filepath.Join("/home/someone", ".sh_history") {
		t.Errorf("default is %q, want one under the home directory", h.path)
	}
	if h.size != defaultHistorySize {
		t.Errorf("default size is %d, want %d", h.size, defaultHistorySize)
	}
	h = historyFrom(vars(map[string]string{"HISTFILE": "/tmp/elsewhere"}), "/home/someone", ".sh_history")
	if h.path != "/tmp/elsewhere" {
		t.Errorf("HISTFILE gave %q", h.path)
	}
	// An empty HISTFILE is how a session says to keep nothing, and is not the
	// same as an unset one.
	if unset := historyFrom(vars(map[string]string{"HISTFILE": ""}), "/home/someone", ".sh_history"); unset.path != "" {
		t.Errorf("empty HISTFILE gave %q, want no history", unset.path)
	}
	// With no home and no HISTFILE there is nowhere to put it.
	if noHome := historyFrom(vars(nil), "", ".sh_history"); noHome.path != "" {
		t.Errorf("no home gave %q, want no history", noHome.path)
	}
	// The two sizes are two questions. HISTSIZE bounds what the session can
	// recall; HISTFILESIZE bounds what the file keeps, and defaults to
	// HISTSIZE's value rather than to the substrate's own.
	h = historyFrom(vars(map[string]string{"HISTSIZE": "5"}), "/home/someone", ".sh_history")
	if h.size != 5 {
		t.Errorf("HISTSIZE gave %d, want 5", h.size)
	}
	if h.file != 5 {
		t.Errorf("HISTFILESIZE defaulted to %d, want HISTSIZE's 5", h.file)
	}
	h = historyFrom(vars(map[string]string{"HISTSIZE": "5", "HISTFILESIZE": "9"}), "/home/someone", ".sh_history")
	if h.size != 5 || h.file != 9 {
		t.Errorf("sizes are %d recalled and %d on disk, want 5 and 9", h.size, h.file)
	}
	// A size that is not a number leaves the default rather than zero, which
	// would quietly turn the history off — and zero is the one value that
	// does, so reading nonsense as zero would be the destructive reading.
	if h := historyFrom(
		vars(map[string]string{"HISTSIZE": "lots"}),
		"/home",
		".sh_history",
	); h.size != defaultHistorySize {
		t.Errorf("a bad HISTSIZE gave %d, want the default", h.size)
	}
	if h := historyFrom(
		vars(map[string]string{"HISTFILESIZE": "-3"}),
		"/home",
		".sh_history",
	); h.file != defaultHistorySize {
		t.Errorf("a negative HISTFILESIZE gave %d, want the default", h.file)
	}
	if h := historyFrom(vars(map[string]string{"HISTSIZE": "0"}), "/home", ".sh_history"); h.size != 0 {
		t.Errorf("HISTSIZE=0 gave %d, want a session that recalls nothing", h.size)
	}
}

// A session reads what earlier ones left and appends only what it added.
func TestHistorySurvivesTheSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hist")
	h := historyFile{path: path, size: 100, file: 100}

	if got := h.load(t.Context()); got != nil {
		t.Errorf("a missing file gave %q, want nothing and no complaint", got)
	}
	if err := h.save(t.Context(), nil, []string{"one", "two"}, nil, false); err != nil {
		t.Fatal(err)
	}
	got := h.load(t.Context())
	if len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("loaded %q", got)
	}
	// The second session appends its own and does not rewrite the file, so
	// two shells open at once both keep what they typed.
	if err := h.save(t.Context(), nil, []string{"three"}, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := h.load(t.Context()); len(got) != 3 || got[2] != "three" {
		t.Errorf("loaded %q, want three lines", got)
	}
	// The file is not readable by everyone: it is a record of what someone
	// typed.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode is %o, want 600", perm)
	}
}

// Only the last HISTSIZE lines reach the session, so a file longer than the
// list a person can walk is trimmed on the way in rather than read whole.
func TestHistoryIsTrimmedToItsSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hist")
	if err := (historyFile{path: path, size: 100, file: 100}).save(
		t.Context(),
		nil,
		[]string{"a", "b", "c", "d"},
		nil,
		false,
	); err != nil {
		t.Fatal(err)
	}
	got := historyFile{path: path, size: 2, file: 2}.load(t.Context())
	if len(got) != 2 || got[0] != "c" || got[1] != "d" {
		t.Errorf("loaded %q, want the last two", got)
	}
}

// A history turned off reads and writes nothing at all.
func TestHistoryTurnedOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hist")
	h := historyFile{path: path, size: 0, file: 0}
	if err := h.save(t.Context(), nil, []string{"one"}, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("wrote a file for a history that is off")
	}
	if got := (historyFile{}).load(t.Context()); got != nil {
		t.Errorf("loaded %q with no path", got)
	}
	// And a history with nowhere to go saves nothing, quietly. An empty
	// HISTFILE means "keep none", not "fail on the way out" — the error
	// would arrive as the shell exits, which is the worst moment for one.
	if err := (historyFile{size: defaultHistorySize, file: defaultHistorySize}).save(
		t.Context(),
		nil,
		[]string{"one"},
		nil,
		false,
	); err != nil {
		t.Errorf("saving with no path gave %v, want it quietly skipped", err)
	}
}

// Empty lines are not kept — they are what a history is most often cluttered
// with and are never worth walking back through. A line of *whitespace* is
// kept, which is not a hair being split: bash lists one, and the reader used
// to trim before testing and so dropped an entry bash keeps (#4024).
//
// Which of the two a shell wants is EmptyLinesAreEntries, and this is the
// session read taking the same answer a script's `history -r` takes, out of
// one decoder.
func TestHistorySkipsBlankLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hist")
	if err := os.WriteFile(path, []byte("one\n\n   \ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := historyFile{path: path, size: 100, file: 100}.load(t.Context())
	if want := []string{"one", "   ", "two"}; !slices.Equal(got, want) {
		t.Errorf("loaded %q, want %q", got, want)
	}
	// And the shell that says an empty line is an entry gets all four.
	h := historyFile{path: path, size: 100, file: 100, style: HistoryStyle{EmptyLinesAreEntries: true}}
	if want := []string{"one", "", "   ", "two"}; !slices.Equal(h.load(t.Context()), want) {
		t.Errorf("loaded %q, want %q", h.load(t.Context()), want)
	}
}

// A very long line is kept rather than losing the file: a pasted command can
// be far longer than a scanner's default.
func TestHistoryKeepsALongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hist")
	long := "echo " + strings.Repeat("x", 200000)
	if err := (historyFile{path: path, size: 10, file: 10}).save(
		t.Context(),
		nil,
		[]string{long, "after"},
		nil,
		false,
	); err != nil {
		t.Fatal(err)
	}
	got := historyFile{path: path, size: 10, file: 10}.load(t.Context())
	if len(got) != 2 || got[0] != long || got[1] != "after" {
		t.Errorf("loaded %d lines, want the long one and the next", len(got))
	}
}

// A multi-line construct is one entry, not one per line.
//
// Recalling `do echo $i` on its own is recalling something that cannot run,
// and a `for` loop appearing four times over is a history nobody can walk
// back through.
func TestAMultiLineCommandIsOneEntry(t *testing.T) {
	e := &editor{}
	sh := Shell{Runner: newTestRunner(nil), Dialect: syntax.Core()}
	var pending strings.Builder
	// Typed as it would be at a prompt: the first two lines leave the
	// construct unfinished and the third completes it.
	for _, line := range []string{"for i in 1 2", "do echo n=$i", "done"} {
		_, _, _, ready := sh.accept(&pending, e.remember, line)
		if ready != (line == "done") {
			t.Fatalf("%q: ready=%v", line, ready)
		}
	}
	if len(e.history) != 1 {
		t.Fatalf("history is %q, want one entry", e.history)
	}
	if !strings.Contains(e.history[0], "for i in 1 2") ||
		!strings.Contains(e.history[0], "done") {
		t.Errorf("the entry is %q, want the whole construct", e.history[0])
	}
	// A one-line command is remembered too, and the pending text does not
	// leak into it.
	if _, _, _, ready := sh.accept(&pending, e.remember, "echo after"); !ready {
		t.Fatal("a complete line was not ready")
	}
	if len(e.history) != 2 || e.history[1] != "echo after" {
		t.Errorf("history is %q, want the second entry alone", e.history)
	}
	// And it survives a round trip through the file, newlines and all... it
	// does not: the file is a line per entry, so a multi-line command comes
	// back as several. Stated rather than asserted the other way, because it
	// is a real limit of the format and not a thing this test wants.
	path := filepath.Join(t.TempDir(), "hist")
	h := historyFile{path: path, size: 100, file: 100}
	if err := h.save(t.Context(), nil, e.history, nil, false); err != nil {
		t.Fatal(err)
	}
	// Three lines from the loop and one from the command after it.
	if got := h.load(t.Context()); len(got) != 4 {
		t.Errorf("loaded %q, want the four lines a line-per-entry file gives back", got)
	}
}

// HISTFILESIZE is a bound on the file rather than a suggestion.
//
// Measured on 2026-09-05: bash 5.3.15 with four lines in the file, HISTFILESIZE=3
// and two lines typed leaves exactly the last three. The append is still the
// ordinary path; the rewrite happens only when the file is over the bound.
func TestTheFileIsBroughtBackUnderItsBound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hist")
	h := historyFile{path: path, size: 100, file: 3}
	if err := h.save(t.Context(), nil, []string{"a", "b", "c", "d"}, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := h.load(t.Context()); strings.Join(got, "|") != "b|c|d" {
		t.Errorf("the file holds %q, want the last three", got)
	}
	// A second session appends and is trimmed again, so the bound holds
	// across sessions rather than only within one.
	if err := h.save(t.Context(), nil, []string{"e"}, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := h.load(t.Context()); strings.Join(got, "|") != "c|d|e" {
		t.Errorf("the file holds %q, want the last three after a second session", got)
	}
	// Still not readable by everyone. The rewrite goes through a temporary
	// file, and a temporary file created carelessly is how a private file
	// becomes a public one.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode after a rewrite is %o, want 600", perm)
	}
	// And nothing is left behind beside it.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the directory holds %d files, want only the history", len(entries))
	}
}

// A file already under the bound is left exactly as it was, rather than
// rewritten for the sake of it: the append is the normal path, and two shells
// exiting at once both keep their lines because of it.
func TestAFileUnderItsBoundIsNotRewritten(t *testing.T) {
	// Landing exactly on the bound rather than under it, which is where an
	// off-by-one would put the rewrite: two lines, then a third, in a file
	// allowed three.
	path := filepath.Join(t.TempDir(), "hist")
	h := historyFile{path: path, size: 100, file: 3}
	if err := h.save(t.Context(), nil, []string{"a", "b"}, nil, false); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if saveErr := h.save(t.Context(), nil, []string{"c"}, nil, false); saveErr != nil {
		t.Fatal(saveErr)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Sys() == nil || after.Sys() == nil {
		t.Skip("no file identity to compare on this platform")
	}
	if !os.SameFile(before, after) {
		t.Error("an append replaced the file, which is what loses another shell's lines")
	}
	if got := h.load(t.Context()); strings.Join(got, "|") != "a|b|c" {
		t.Errorf("the file holds %q, want all three", got)
	}
}

// The two zeros are different answers, which they did not used to be.
//
// HISTSIZE=0 is the history turned off and leaves no file at all.
// HISTFILESIZE=0 is a file that keeps nothing, and a file that keeps nothing
// is **emptied** — made where it was not there, and truncated where it was,
// so a session told to keep nothing does not leave the last one's lines
// behind. Measured 2026-09-22 on bash 5.3.20, one variable at a time, with
// lines to write and with none.
func TestZeroTurnsTheWritingOff(t *testing.T) {
	for _, tc := range []struct {
		name  string
		h     historyFile
		wrote bool
	}{
		{name: "HISTSIZE=0", h: historyFile{size: 0, file: 100}},
		{name: "HISTFILESIZE=0", h: historyFile{size: 100, file: 0}, wrote: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.h.path = filepath.Join(t.TempDir(), "hist")
			if err := os.WriteFile(tc.h.path, []byte("earlier\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := tc.h.save(t.Context(), nil, []string{"one"}, nil, false); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(tc.h.path)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wrote && len(data) != 0 {
				t.Errorf("the file holds %q, want nothing at all", data)
			}
			if !tc.wrote && string(data) != "earlier\n" {
				t.Errorf("the file holds %q, want the earlier session's line untouched", data)
			}
		})
	}
	// And the one a session told to keep nothing did not find: it is made
	// rather than left absent, which is the half a truncation alone misses.
	h := historyFile{size: 100, file: 0, path: filepath.Join(t.TempDir(), "hist")}
	if err := h.save(t.Context(), nil, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.path); err != nil {
		t.Errorf("no file was left behind: %v", err)
	}
}

// A dialect with **no default file** records nothing when `HISTFILE` is unset,
// which is not the same as recording somewhere standard.
//
// The substrate used to default every dialect to `.sh_history` — ksh's name
// and nobody else's — so a zsh that had run no rc file read and wrote a file
// real zsh does not have. It was invisible in ordinary use because each
// dialect's rc sets the variable, and it appeared exactly where an rc does
// not run: `-f`, which is how a suite starts a shell.
//
// Measured 2026-09-30, empty home, no rc, interactive on a pipe: zsh 5.9.2
// and dash write nothing, bash 5.3.20 and 3.2.57 write `.bash_history`,
// ksh93u+ 1.0.8 writes `.sh_history`, and BusyBox ash 1.37 names
// `.ash_history` in `$HISTFILE`.
func TestADialectWithNoDefaultFileRecordsNothing(t *testing.T) {
	t.Parallel()
	if h := historyFrom(vars(nil), "/home/someone", ""); h.path != "" {
		t.Errorf("with no default the path is %q, want none", h.path)
	}
	// And the name is the dialect's, not one this package chooses.
	if h := historyFrom(vars(nil), "/home/someone", ".bash_history"); h.path != "/home/someone/.bash_history" {
		t.Errorf("path is %q, want the dialect's own name under the home", h.path)
	}
	// HISTFILE still wins over both, which is the rule the default sits under
	// rather than beside: a session that names a file means it even in a
	// dialect that would otherwise record nothing.
	h := historyFrom(vars(map[string]string{"HISTFILE": "/tmp/named"}), "/home/someone", "")
	if h.path != "/tmp/named" {
		t.Errorf("HISTFILE gave %q under a dialect with no default", h.path)
	}
}

// And the **wiring**: a Shell's history file comes from its dialect's style.
//
// The row a surviving mutant asked for. Every other test here calls
// historyFrom directly, so passing a hardcoded name at the one call site —
// exactly the bug being fixed, one layer up — changed nothing any of them
// could see. This one goes through the Shell, which is the only place the
// style and the file meet.
func TestTheSessionTakesItsDefaultFileFromTheDialect(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	shellWith := func(style HistoryStyle) Shell {
		r := (&interp.Runner{}).SeedVars(map[string]string{"HOME": home})
		return Shell{Runner: r, History: style}
	}
	if got := shellWith(
		HistoryStyle{DefaultFile: ".bash_history"},
	).historyFile().
		path; got != filepath.Join(
		home,
		".bash_history",
	) {
		t.Errorf("the session's file is %q, want the dialect's name under the home", got)
	}
	// And a dialect with none records nowhere, which is the half a hardcoded
	// name at the call site would quietly undo.
	if got := shellWith(HistoryStyle{}).historyFile().path; got != "" {
		t.Errorf("a dialect with no default gave %q, want none", got)
	}
}

// A dialect that names its own count reads it as zsh reads `SAVEHIST`: zero
// leaves the file exactly as it was, where bash's `HISTFILESIZE=0` empties it,
// and the count does not default to `HISTSIZE`. And the bound is enforced at
// the end of a session that added nothing, which both shells do. Measured
// 2026-10-04 on zsh 5.9.2 and bash 5.3; the table is on savedBy (#5902).
func TestADialectsOwnCountDecidesWhetherTheFileIsWritten(t *testing.T) {
	t.Parallel()
	saved := func(set map[string]string) historyFile {
		return historyFile{size: 100}.savedBy(vars(set), "SAVEHIST")
	}
	for _, tc := range []struct {
		name  string
		h     historyFile
		added []string
		want  string
	}{
		{name: "zero", h: saved(map[string]string{"SAVEHIST": "0"}), added: []string{"c"}, want: "a\nb\nx\n"},
		{name: "unset, under a HISTSIZE", h: saved(map[string]string{"HISTSIZE": "5"}), added: []string{"c"}, want: "a\nb\nx\n"},
		{name: "two", h: saved(map[string]string{"SAVEHIST": "2"}), added: []string{"c"}, want: "x\nc\n"},
		{name: "two, nothing added", h: saved(map[string]string{"SAVEHIST": "2"}), want: "b\nx\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.h.path = filepath.Join(t.TempDir(), "hist")
			if err := os.WriteFile(tc.h.path, []byte("a\nb\nx\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := tc.h.save(t.Context(), nil, tc.added, nil, false); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(tc.h.path)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != tc.want {
				t.Errorf("the file holds %q, want %q", data, tc.want)
			}
		})
	}
	// And a session that names no count is bash's, untouched.
	if h := (historyFile{file: 7}).savedBy(
		vars(map[string]string{"SAVEHIST": "0"}),
		"",
	); h.file != 7 ||
		h.zeroWritesNothing {
		t.Errorf("no count named gave %+v, want the file's own bound", h)
	}
}
