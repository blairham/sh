// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package smoke

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/blairham/sh/internal/blocks"
)

// The block-store rows, asked of every shell rather than of the two the suite
// drives.
//
// The suite's own command models bash and zsh in full and drives only those,
// so the two rows grading the block store have never been asked of `sh`. The
// recording lives in repl, which all three binaries share, which means the sh
// column was untested for a reason unrelated to whether it works.
//
// These rows are in an ordinary test rather than only in the smoke command
// because they are the deterministic part of that suite: an `echo`, an exit
// status, and a file. Nothing here suspends a job, resumes one, or depends on
// an external command being on PATH — which is what keeps the rest of the
// suite out of `make check`.

// The shells this asks, built once for the whole run into a directory of their
// own. Built here rather than named in the environment so that the rows run
// wherever the tests do; a variable nobody sets is a row that is green by
// never having been asked.
var (
	probeOnce sync.Once
	probeDir  string
	errProbe  error
	probeLog  string
)

func buildProbeShells() {
	probeDir, errProbe = os.MkdirTemp("", "smoke-blocks")
	if errProbe != nil {
		return
	}
	for bin, pkg := range map[string]string{
		"sh":   "./cmd/sh",
		"bash": "./cmd/bash",
		"zsh":  "./cmd/zsh",
	} {
		cmd := exec.Command("go", "build", "-o", filepath.Join(probeDir, bin), pkg)
		cmd.Dir = "../.."
		if out, err := cmd.CombinedOutput(); err != nil {
			errProbe, probeLog = err, string(out)
			return
		}
	}
}

func probeShell(tb testing.TB, name string) string {
	tb.Helper()
	probeOnce.Do(buildProbeShells)
	if errProbe != nil {
		tb.Skipf("cannot build the shells to drive: %v\n%s", errProbe, probeLog)
	}
	return filepath.Join(probeDir, name)
}

// shDialect is the sh column, and it carries no prompt escapes on purpose.
// These rows do not grade a prompt — an escape this dialect spells differently
// would fail them for a reason that is not theirs — and the session still
// synchronizes, because what it waits on is the anchor both prompts end in.
func shDialect() Dialect {
	return Dialect{Name: "sh", RCFile: ".shrc", DefaultPrompt: "$ "}
}

func TestBlocksEveryShell(t *testing.T) {
	for _, d := range []Dialect{shDialect(), Bash(), Zsh()} {
		t.Run(d.Name, func(t *testing.T) {
			ctx := context.Background()
			dir, err := home(t.TempDir(), d)
			if err != nil {
				t.Fatalf("scratch home: %v", err)
			}
			s := &session{dialect: d, home: dir, bin: probeShell(t, d.Name), path: os.Getenv("PATH")}
			if startErr := s.start(ctx); startErr != nil {
				t.Fatalf("no session: %v\nstartup drew: %s", startErr, s.startupDrawn())
			}
			defer s.stop()

			// The line, the status it succeeded with, and the output it kept.
			if probeErr := s.runProbe(blockProbe); probeErr != nil {
				t.Fatalf("the line to record did not run: %v\nscreen: %s", probeErr, s.drawn())
			}
			r, body, err := s.blockFor(ctx, blockProbe.line)
			if err != nil {
				t.Fatalf("%v", err)
			}
			if r.Status != 0 {
				t.Errorf("recorded status %d for a line that succeeded", r.Status)
			}
			// The body as well as the record: a store that kept the line and
			// lost what it printed is half a feature, and the two halves ship
			// separately by design.
			if !strings.Contains(body, blockProbe.mark) {
				t.Errorf("the record kept no output holding %q: %q", blockProbe.mark, Readable(body))
			}

			// And a failing line carries its own status rather than the
			// session's. Asked in the same session as the succeeding one, so a
			// shell recording a constant fails one of the two.
			if recoverErr := s.recover(); recoverErr != nil {
				t.Fatalf("back to a prompt: %v", recoverErr)
			}
			if probeErr := s.runProbe(blockStatusProbe); probeErr != nil {
				t.Fatalf("the failing line did not run: %v\nscreen: %s", probeErr, s.drawn())
			}
			r2, _, err := s.blockFor(ctx, blockStatusProbe.line)
			if err != nil {
				t.Fatalf("%v", err)
			}
			if r2.Status != blockFailStatus {
				t.Errorf("recorded status %d, and the line exited with %d", r2.Status, blockFailStatus)
			}
		})
	}
}

// The rc line that turns on "a line beginning with a space is not remembered".
//
// A whole line rather than an option name, because the two shells keep the
// rule in different kinds of thing — zsh in an option, bash in a variable —
// and a field holding only the name would have to be read differently per
// dialect anyway. A dialect with no entry has no spelling for the rule and is
// not asked: `sh` has neither, so there is nothing there to honor.
var ignoreSpaceSetting = map[string]string{
	// SAVEHIST too, because the premise below reads the history file and a
	// zsh session with no count writes none (#5902).
	"zsh":  "SAVEHIST=100\nsetopt hist_ignore_space\n",
	"bash": "HISTCONTROL=ignorespace\n",
}

// The line the session is told to forget, and the one typed after it.
//
// Marks that are not in either line, for the reason every probe here needs
// one: a wait on text the line contains is answered by the terminal's echo of
// the keystrokes, so the row would pass for a shell that ran nothing.
//
// hiddenProbe's leading space is the gesture itself and is load-bearing
// whitespace. The store keeps a line exactly as typed, so it is also what the
// lookup afterwards matches on.
var (
	hiddenProbe      = probe{" echo hidden-$((6 * 7))-ran", "hidden-42-ran"}
	afterHiddenProbe = probe{"echo after-$((6 * 7))-recorded", "after-42-recorded"}
)

// A line the session was told to forget is not kept as a block either (#2273).
//
// The gesture is a leading space and it means "run this but do not write it
// down" — the same sentence an empty HISTFILE says about a whole session,
// scoped to one line. The store honored the session-wide version from the
// day it was written and not this one, so a line a person had deliberately
// hidden was kept anyway, with its output, for as long as the store lived.
//
// Three things are asked in one session, and the order is what makes the
// absence mean anything:
//
//   - An ordinary line IS recorded. Without this the row passes on a shell
//     that records nothing at all, which is the same shape "nothing was
//     recorded" has when it is correct.
//   - A line is typed after the hidden one and waited for. The index is
//     append-only, so once that record is there the hidden one is not merely
//     late.
//   - The history file, read after a clean exit, kept the control line and
//     not the hidden one. That is the premise rather than the finding: it
//     says the rule was actually on, so a rc file that failed to apply fails
//     here, where it reads as what it is, instead of silently turning the
//     real assertion into a row that cannot fail.
func TestALineToldToBeForgottenIsNotKeptAsABlock(t *testing.T) {
	for _, d := range []Dialect{Bash(), Zsh()} {
		t.Run(d.Name, func(t *testing.T) {
			setting, ok := ignoreSpaceSetting[d.Name]
			if !ok {
				t.Skipf("%s has no spelling for the rule", d.Name)
			}
			ctx := context.Background()
			dir, err := home(t.TempDir(), d)
			if err != nil {
				t.Fatalf("scratch home: %v", err)
			}
			rc, err := os.OpenFile(filepath.Join(dir, d.RCFile), os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatalf("rc file: %v", err)
			}
			if _, writeErr := rc.WriteString(setting); writeErr != nil {
				t.Fatalf("rc file: %v", writeErr)
			}
			if closeErr := rc.Close(); closeErr != nil {
				t.Fatalf("rc file: %v", closeErr)
			}

			s := &session{dialect: d, home: dir, bin: probeShell(t, d.Name), path: os.Getenv("PATH")}
			if startErr := s.start(ctx); startErr != nil {
				t.Fatalf("no session: %v\nstartup drew: %s", startErr, s.startupDrawn())
			}
			defer s.stop()

			// The control, so a session that records nothing cannot pass.
			if probeErr := s.runProbe(blockProbe); probeErr != nil {
				t.Fatalf("the control line did not run: %v\nscreen: %s", probeErr, s.drawn())
			}
			if _, _, blockErr := s.blockFor(ctx, blockProbe.line); blockErr != nil {
				t.Fatalf("the control line was not recorded, so this session cannot answer the question: %v", blockErr)
			}

			// The line the session was told to forget, and one after it.
			if recoverErr := s.recover(); recoverErr != nil {
				t.Fatalf("back to a prompt: %v", recoverErr)
			}
			if probeErr := s.runProbe(hiddenProbe); probeErr != nil {
				t.Fatalf("the hidden line did not run: %v\nscreen: %s", probeErr, s.drawn())
			}
			if recoverErr := s.recover(); recoverErr != nil {
				t.Fatalf("back to a prompt: %v", recoverErr)
			}
			if probeErr := s.runProbe(afterHiddenProbe); probeErr != nil {
				t.Fatalf("the line after it did not run: %v\nscreen: %s", probeErr, s.drawn())
			}
			if _, _, blockErr := s.blockFor(ctx, afterHiddenProbe.line); blockErr != nil {
				t.Fatalf("the line after the hidden one was not recorded: %v", blockErr)
			}

			if noBlockErr := s.noBlockFor(ctx, hiddenProbe.line); noBlockErr != nil {
				t.Errorf("%v", noBlockErr)
			}

			// And the premise: the rule was on, so the file declined it too.
			if recoverErr := s.recover(); recoverErr != nil {
				t.Fatalf("back to a prompt: %v", recoverErr)
			}
			if typeErr := s.typeLine("exit"); typeErr != nil {
				t.Fatalf("exit: %v", typeErr)
			}
			if _, exitErr := s.waitForExit(); exitErr != nil {
				t.Fatalf("the session did not end: %v", exitErr)
			}
			written, err := os.ReadFile(historyFileIn(dir))
			if err != nil {
				t.Fatalf("history file: %v", err)
			}
			if !strings.Contains(string(written), blockProbe.line) {
				t.Fatalf("the history file kept no ordinary line, so the rule cannot be read from it: %q",
					Readable(string(written)))
			}
			if strings.Contains(string(written), hiddenProbe.mark) ||
				strings.Contains(string(written), strings.TrimPrefix(hiddenProbe.line, " ")) {
				t.Errorf("the history file kept the hidden line, so the rule was never on: %q",
					Readable(string(written)))
			}
		})
	}
}

// A session nobody told to keep blocks keeps none (#2274).
//
// The row the flip needed and did not have. Every other block row — these and
// the two in the suite's own table — names SH_BLOCKS_DIR in the environment,
// which is right for asking whether a session *records* and useless for asking
// whether it records when unasked: they would all stay green if the default
// came back, because none of them is ever in the state the default governs.
//
// So this one takes the variable out of the environment rather than emptying
// it. Emptying it is a session that was told "no store"; removing it is a
// session that was told nothing, and only the second is what a person who has
// never heard of the feature is in. The old fallback resolved to
// $XDG_STATE_HOME/sh/blocks and then $HOME/.local/state/sh/blocks, and HOME
// here is the scratch directory — so if the fallback ever returns, an index
// appears underneath it and this fails.
//
// The line is run and waited for first. A session that never reached a prompt
// also writes no index, and that is the reading this has to be unable to
// mistake for the finding.
func TestNoStoreUnlessOneWasAskedFor(t *testing.T) {
	for _, d := range []Dialect{shDialect(), Bash(), Zsh()} {
		t.Run(d.Name, func(t *testing.T) {
			ctx := context.Background()
			dir, err := home(t.TempDir(), d)
			if err != nil {
				t.Fatalf("scratch home: %v", err)
			}
			s := &session{
				dialect: d, home: dir, bin: probeShell(t, d.Name),
				path: os.Getenv("PATH"), unnamedStore: true,
			}
			if err := s.start(ctx); err != nil {
				t.Fatalf("no session: %v\nstartup drew: %s", err, s.startupDrawn())
			}
			defer s.stop()

			// It ran, so silence below is a decision and not a dead shell.
			if err := s.runProbe(blockProbe); err != nil {
				t.Fatalf("the line did not run: %v\nscreen: %s", err, s.drawn())
			}
			// Ended cleanly, so anything written at exit has been written.
			if err := s.recover(); err != nil {
				t.Fatalf("back to a prompt: %v", err)
			}
			if err := s.typeLine("exit"); err != nil {
				t.Fatalf("exit: %v", err)
			}
			if _, err := s.waitForExit(); err != nil {
				t.Fatalf("the session did not end: %v", err)
			}

			var found []string
			if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !entry.IsDir() && isIndexFile(path, entry.Name()) {
					found = append(found, path)
				}
				return nil
			}); err != nil {
				t.Fatalf("walking the scratch home: %v", err)
			}
			if len(found) > 0 {
				t.Errorf("a session that was told nothing wrote a store: %v", found)
			}
		})
	}
}

// isIndexFile reports whether a path is an index the store would have written.
//
// Two shapes, because a store can hold both: the dated shards written since
// #2275, and the flat `index.jsonl` an older store left behind. Matching only
// the flat name would make the assertion above vacuous — no session writes
// that file any more, so "a session that was told nothing wrote a store" would
// hold for a session that wrote one.
func isIndexFile(path, name string) bool {
	if name == blocks.IndexName {
		return true
	}
	return strings.HasSuffix(name, ".jsonl") &&
		slices.Contains(strings.Split(filepath.ToSlash(path), "/"), blocks.IndexDir)
}
