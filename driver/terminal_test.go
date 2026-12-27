// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blairham/sh/driver"
	"github.com/blairham/sh/internal/pty"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/repl"
)

// The prompt decision is "is this a terminal", and a character device is not
// the same question.
//
// `sh < /dev/null` is the cron, systemd, CI and harness invocation, and the
// whole point of redirecting there is that the shell waits for nobody. The
// null device is a character device, so the mode-bit test said terminal, the
// line editor asked it for raw mode, the ioctl answered ENOTTY, and every
// binary in the tree exited 2 with
//
//	sh: operation not supported by device
//
// Measured across the panel — see docs/spec/invocation.md — not one of the
// four prompts on the null device, on a regular file, on a pipe or on a closed
// descriptor. The grid is unanimous, so this is a fact about shells rather
// than an axis.
func TestNoStdinShortOfATerminalIsAPrompt(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func(t *testing.T) *os.File
	}{
		{
			// The one in the issue, and the one every harness hands a child.
			name: "the null device",
			open: func(t *testing.T) *os.File { t.Helper(); return openFile(t, os.DevNull) },
		},
		{
			// A second character device, to show the fix is not a special
			// case for one path. Opened and never read: it is endless, and
			// what a shell does with an endless script is a different
			// question from whether it prompts.
			name: "another character device",
			open: func(t *testing.T) *os.File { t.Helper(); return openFile(t, "/dev/zero") },
		},
		{
			name: "a regular file",
			open: func(t *testing.T) *os.File {
				t.Helper()
				path := filepath.Join(t.TempDir(), "in.sh")
				if err := os.WriteFile(path, []byte("echo hello\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return openFile(t, path)
			},
		},
		{
			name: "a pipe",
			open: func(t *testing.T) *os.File { t.Helper(); return pipeWith(t, "echo hello\n") },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sh := shell()
			sh.Stdin = tc.open(t)
			if driver.Interactively(sh, false) {
				t.Errorf("Interactively = true, want false for %s", tc.name)
			}
		})
	}
}

// The whole of the reported bug, through the front end rather than at the
// seam: a shell handed the null device and nothing to do reads no commands,
// says nothing and exits 0.
func TestTheNullDeviceIsAnEmptyScriptAndNotAPrompt(t *testing.T) {
	sh := shell()
	sh.Stdin = openFile(t, os.DevNull)
	out, errs, code := runArgs(t, sh, "testsh")
	if code != 0 {
		t.Errorf("status = %d, want 0", code)
	}
	if out != "" || errs != "" {
		t.Errorf("out = %q, err = %q, want both empty", out, errs)
	}
}

// And the half that only a terminal can prove.
//
// Everything above is a negative, and a test made only of negatives passes
// just as well for a shell that never prompts at all — which is the failure
// on the other side of this fix and is no better than the one being fixed.
// So: a real pseudo-terminal, and the same call the front end makes.
func TestATerminalOnStandardInputIsAPrompt(t *testing.T) {
	_, tty := terminal(t)
	sh := shell()
	sh.Stdin = tty
	if !driver.Interactively(sh, false) {
		t.Error("Interactively = false with a terminal on standard input, want true")
	}
	// The other half of the rule: something to run wins over the terminal.
	// `sh script.sh` at a terminal runs the script and does not prompt, in
	// all four.
	if driver.Interactively(sh, true) {
		t.Error("Interactively = true with work to do, want false")
	}
}

// The prompt reaches a real terminal, end to end.
//
// The seam test above proves the decision; this proves what the decision buys.
// It is the only shape that exercises the line editor at all — the editor
// exists only where there is a terminal, so every other test in this package
// runs the plain loop instead — and it is what would have caught the reported
// bug from the other direction, since the editor is what asked the null device
// for raw mode and failed.
func TestAPromptAtATerminalReadsAndRunsALine(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // history and startup files, never the user's

	control, tty := terminal(t)
	sh := shell()
	// All three streams on the terminal, which is what a session has and
	// what lets this wait on what the shell drew rather than on a clock.
	sh.Stdin, sh.Stdout, sh.Stderr = tty, tty, tty

	drawn := watch(t, control, defaultPrompt)
	done := make(chan int, 1)
	go func() { done <- driver.MainArgs(sh, []string{"testsh"}) }()

	// Wait for the prompt before typing. Bytes written into a terminal
	// before the shell has put it in raw mode are read under the line
	// discipline instead, and ^D there is consumed as an end-of-file marker
	// rather than delivered as the byte the editor reads.
	drawn.awaitReadyForInput(t)
	// Typed as an expression so that the echo of the line and the output of
	// running it are different text: waiting for `mark-42` cannot be
	// satisfied by the shell merely drawing back what was typed.
	write(t, control, "echo mark-$((6 * 7))\r")
	drawn.await(t, "mark-42")
	// And the same rule again on the way out: the output says the command
	// ran, the *next prompt* says the shell is reading.
	drawn.endSession(t, control)

	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("status = %d, want 0", code)
		}
	case <-time.After(sessionBudget):
		_ = control.Close() // unblock the read the shell is sitting in
		t.Fatalf("the session did not end; drawn so far: %q", drawn.text())
	}
}

// A colored prompt reaches the terminal as color, and the markers that said
// which part of it was color do not reach it at all.
//
// The only place this can be asked. The bytes a session puts on the wire are
// what a person sees, and every other test in this package reads a pipe, where
// the editor does not exist: a prompt that drew its non-printing markers
// literally would put two control characters on the screen at every prompt and
// pass every one of them.
//
// Measured against real bash through a pty, one code per prompt: `\[X\]` drew
// X and neither bracket, `\e` drew a single 1b, and `PS1=$'\001\033[31m\002X'`
// drew the color and the X with neither marker byte on the wire.
func TestAColoredPromptDrawsColorAndNoMarkers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	control, tty := terminal(t)
	sh := shell()
	// The shape of every colored prompt there is: a bracketed sequence, some
	// text, and a bracketed sequence turning it off again.
	sh.PromptStyle = repl.PromptStyle{
		Expand: interp.PromptExpandsAlways,
		Escape: '\\',
		Codes: map[rune]repl.PromptField{
			'[': repl.FieldNonPrintingStart,
			']': repl.FieldNonPrintingEnd,
		},
		Sequences: map[rune]string{'e': "\x1b"},
		Unknown:   repl.KeepBoth,
	}
	sh.Stdin, sh.Stdout, sh.Stderr = tty, tty, tty

	drawn := watch(t, control, defaultPrompt)
	done := make(chan int, 1)
	go func() { done <- driver.MainArgs(sh, []string{"testsh"}) }()

	drawn.awaitReadyForInput(t)
	write(t, control, `PS1='\[\e[32m\]green> \[\e[0m\]'`+"\r")
	// The color is the mark: it is drawn only by the prompt that follows the
	// assignment, and the echo of the line holds the codes rather than the
	// sequences they draw.
	drawn.await(t, "\x1b[32mgreen> \x1b[0m")

	write(t, control, "\x04") // ^D at the prompt this test just waited for
	select {
	case <-done:
	case <-time.After(sessionBudget):
		_ = control.Close()
		t.Fatalf("the session did not end; drawn so far: %q", drawn.text())
	}
	// Everything the session drew, including the prompt above: not one marker
	// character in any of it.
	if got := drawn.text(); strings.ContainsAny(got, "\x01\x02") {
		t.Errorf("a non-printing marker reached the terminal: %q", got)
	}
}

// terminal is a pseudo-terminal pair, or a skip where the platform has none.
func terminal(t *testing.T) (control, tty *os.File) {
	t.Helper()
	control, tty, err := pty.Open()
	if errors.Is(err, pty.ErrUnsupported) {
		t.Skip("no pseudo-terminal on this platform")
	}
	if err != nil {
		t.Fatalf("opening a pseudo-terminal: %v", err)
	}
	t.Cleanup(func() {
		_ = tty.Close()
		_ = control.Close()
	})
	return control, tty
}

func openFile(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func write(t *testing.T, f *os.File, s string) {
	t.Helper()
	if _, err := f.WriteString(s); err != nil {
		t.Fatalf("writing %q to the terminal: %v", s, err)
	}
}

// sessionBudget bounds a wait on a pseudo-terminal.
//
// It is there to turn a hang into a failure, and it is deliberately not
// tuned to what the work costs: the work costs a hundredth of a second, and
// nothing that happens on a loaded runner turns that into ten. Measured on
// Linux under `-race`, one core and eight spinning processes, 1000 runs of
// the prompt tests: 995 finished between 0.01s and 0.11s, and the five that
// did not were at 10.01s — the deadline exactly, with the shell's own output
// already on the screen. That is the shape of a lost keystroke and not of a
// slow machine, so raising the number would only make each failure cost more
// and would fix none of them.
//
// One constant, in one place, so the next person changing it has this
// paragraph in front of them rather than a literal in three tests.
const sessionBudget = 10 * time.Second

// screen collects everything the shell draws, so a test can wait on a mark in
// it rather than on a duration.
//
// It never forgets anything: text() is what a failure prints, and a buffer
// that had been cleared between waits would report a screen nobody saw. What
// moves instead is a cursor — see await.
type screen struct {
	mu   sync.Mutex
	buf  strings.Builder
	seen int
	// prompt is the whole text the session under test draws when it is
	// ready to be typed at. It is a property of that session and not of
	// this file, which is why watch is handed it — see seekPrompt.
	prompt string
}

// defaultPrompt is what repl draws when the style names no default, so it is
// the prompt of every session here that leaves PromptStyle.Default empty. A
// session that sets one hands watch that one instead.
const defaultPrompt = "$ "

// watch drains a stream into a screen. It takes an io.Reader rather than the
// pseudo-terminal itself so that the waiting can be tested without one, and
// the session's prompt because a wait for "the shell is reading" has to be a
// wait for the text that session actually draws.
func watch(t *testing.T, control io.Reader, prompt string) *screen {
	t.Helper()
	if prompt == "" {
		t.Fatal("a screen needs the prompt its session draws")
	}
	s := &screen{prompt: prompt}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := control.Read(b)
			if n > 0 {
				s.mu.Lock()
				s.buf.Write(b[:n])
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *screen) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// seek reports whether the mark has been drawn *since the last one was*, and
// moves the cursor past it if so.
//
// The cursor is the whole point. A session draws the same prompt again after
// every line, so a plain search of everything drawn answers "yes" from the
// first prompt forever, and a test meaning "the shell is prompting again" is
// told so before the line it typed has even run. Advancing past each mark as
// it is found is how a wait stays a wait; clearing the buffer would do the
// same job and take the failure message with it.
func (s *screen) seek(mark string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := strings.Index(s.buf.String()[s.seen:], mark)
	if i < 0 {
		return false
	}
	s.seen += i + len(mark)
	return true
}

// seekPrompt reports whether the prompt has been drawn since the cursor last
// moved, and moves the cursor past it if so.
//
// It is seek with one more condition — the prompt must *begin a line* — and
// that condition is the whole of #2760. The mark used to be a bare "$ ", which
// a session's own output holds as readily as its prompt does: the rc file in
// promptdefaultspty_test.go prints `SAW-PS1[${PS1-unset}]`, so the screen
// carries
//
//	SAW-PS1[ptyPS1$ ]
//
// before the first prompt exists. A wait answered there returns while the
// shell is still reading its startup file, and the ^D that follows is written
// into a terminal nobody is reading yet — which the kernel drops when the line
// discipline changes back, so the session never ends and the test fails at its
// deadline. On an idle machine the shell has usually reached its read by then
// and it passes, which is what made this look like a flake.
//
// Waiting for the prompt's *whole* text is not enough by itself, and that is
// worth writing down because it is the obvious fix: `ptyPS1$ ` appears
// verbatim inside `SAW-PS1[ptyPS1$ ]` too. What separates the prompt from an
// echo of its text is position. A shell draws its prompt at column zero and
// nothing it echoes can put text there, so "at the start of a line" is a
// property of being a prompt rather than of the characters in one, and it
// holds for every prompt any session here draws. Measured through the
// pseudo-terminal: the first prompt is the first thing on the screen, and
// every later one follows a "\r\n" with nothing in between.
func (s *screen) seekPrompt() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	drawn := s.buf.String()
	for at := s.seen; at <= len(drawn); {
		i := strings.Index(drawn[at:], s.prompt)
		if i < 0 {
			return false
		}
		start := at + i
		// A terminal returns to column zero on either byte of "\r\n", so
		// either one means what follows it begins a line.
		if start == 0 || drawn[start-1] == '\n' || drawn[start-1] == '\r' {
			s.seen = start + len(s.prompt)
			return true
		}
		at = start + 1
	}
	return false
}

// await blocks until the mark has been drawn, and fails rather than hanging
// if it never is.
func (s *screen) await(t *testing.T, mark string) {
	t.Helper()
	s.waitFor(t, strconv.Quote(mark), func() bool { return s.seek(mark) })
}

// waitFor polls one of the seeks until it finds what it is after, so that both
// kinds of wait share a deadline and a diagnostic rather than drifting apart.
func (s *screen) waitFor(t *testing.T, what string, found func() bool) {
	t.Helper()
	deadline := time.Now().Add(sessionBudget)
	for time.Now().Before(deadline) {
		if found() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("waited for %s; drawn so far: %q", what, s.text())
}

// awaitReadyForInput waits until the session is back at a prompt, which is
// the only moment at which it is safe to type at it.
//
// A shell puts the terminal back in its own line discipline to run a command
// and takes it into raw mode again afterwards, and the kernel drops whatever
// is queued but unread when the discipline changes. So a byte written between
// the command's output appearing and the next prompt being drawn is simply
// gone: ^D sent there is swallowed, the editor goes on waiting for input that
// will never come, and the test fails at its deadline with the shell's own
// output already on the screen and the session still alive. That is exactly
// how it failed on the runner (#635).
//
// The prompt is the mark to wait on because the shell draws it after raw mode
// is restored and immediately before it reads — the two events cannot be
// reordered, which is what makes this a synchronization rather than a guess.
//
// Which is only true of the prompt itself. The mark has to be the session's
// own prompt, whole, at the start of a line; a mark that some other output can
// also satisfy is answered by that output and synchronizes with nothing. See
// seekPrompt, and #2760 for the session this was wrong for.
func (s *screen) awaitReadyForInput(t *testing.T) {
	t.Helper()
	s.waitFor(t, "the prompt "+strconv.Quote(s.prompt)+" at the start of a line", s.seekPrompt)
}

// endSession types the ^D that ends a session, once the shell is reading.
//
// The wait belongs in here rather than at each call site: three tests end a
// session and every one of them had the wait missing, so the way to keep a
// fourth from repeating it is to leave no way to type the byte without it.
//
// This is the oldest of the three session helpers and the rule the other two
// were settled onto by #1018: wait for the next prompt before sending a key,
// and the *helper* does the waiting. `repl` has the other two — capturingSession
// and promptSession, both in package repl, which cannot reach this one because
// driver imports repl and the reuse would be a cycle. So the rule is shared
// and the code is not, and each of the three says so where it is owned.
//
// The difference worth knowing before adding a call site: the two in repl
// track whether the prompt has already been consumed, and this one does not.
// screen carries the same cursor theirs does — awaitReadyForInput is await,
// and await calls seek — so a caller that waits for the prompt itself and then
// calls this hangs on a prompt that is never drawn again, exactly as it does
// there. Nothing here prevents that; what keeps it from happening is that all
// three callers wait for their command's *output* and leave the prompt to this
// method, which is the convention #685 established and is a convention rather
// than a guarantee. If a fourth caller ever needs the prompt for an assertion
// of its own, give screen the flag promptSession has rather than adding a
// second wait here.
func (s *screen) endSession(t *testing.T, control *os.File) {
	t.Helper()
	s.awaitReadyForInput(t)
	write(t, control, "\x04") // ^D on an empty line ends the session
}

// TestAWaitIsNotSatisfiedByAMarkItAlreadySaw is the fix, stated where it can
// be checked without a race.
//
// A session draws the same prompt after every line, so "wait for the prompt"
// searched over everything drawn is answered by the *first* one for the rest
// of the run. A test that then types is typing at a shell that may still be
// running the previous command, with the terminal in its own line discipline
// and nothing reading — and the kernel drops what is queued but unread when
// the discipline changes back. That is how ^D went missing on the runner, and
// it is why this is about a cursor rather than about a longer deadline.
func TestAWaitIsNotSatisfiedByAMarkItAlreadySaw(t *testing.T) {
	drawn := &screen{prompt: defaultPrompt}
	drawn.buf.WriteString("$ ")

	if !drawn.seek("$ ") {
		t.Fatal("the first prompt was not found at all")
	}
	if drawn.seek("$ ") {
		t.Error("the same prompt answered twice, so a later wait would not wait")
	}

	// The line is echoed, it runs, and the shell prompts again.
	drawn.buf.WriteString("echo mark-42\r\nmark-42\r\n$ ")
	if !drawn.seek("mark-42") {
		t.Error("the echo of the line was not found")
	}
	if !drawn.seek("mark-42") {
		t.Error("the output of the line was not found; the echo hid it")
	}
	if !drawn.seek("$ ") {
		t.Error("the second prompt was not found")
	}
	if drawn.seek("$ ") {
		t.Error("a third prompt was found where only two were drawn")
	}

	// And nothing is forgotten: the whole screen is what a failure prints,
	// which a buffer cleared between waits could not report.
	if got := drawn.text(); !strings.Contains(got, "echo mark-42") {
		t.Errorf("the screen is %q, want everything drawn kept for the diagnostic", got)
	}
}

// TestAPromptWaitIsNotAnsweredByOutputHoldingThePromptsText is #2760, stated
// where it can be checked without a race.
//
// The session in promptdefaultspty_test.go echoes its own `$PS1` from an rc
// file, so the prompt's text is on the screen before any prompt is. A wait
// answered there returns while the shell is still reading its startup file,
// and endSession then writes ^D into a terminal nobody is reading — which the
// kernel drops when the line discipline changes back. The session never ends
// and the test fails at its deadline, on a loaded runner, looking like a flake.
//
// The bytes below are what that session draws, read off the pseudo-terminal.
func TestAPromptWaitIsNotAnsweredByOutputHoldingThePromptsText(t *testing.T) {
	const rcOutput = "SAW-INTERACTIVE\r\nSAW-PS1[" + ptyPrompt + "]\r\nSAW-PS2[" + ptyContinued + "]\r\n"

	// Both of the marks this could have waited on are in there: the bare
	// `$ ` it did wait on, and the whole prompt that is the obvious fix for
	// it. Neither is the prompt, because neither begins a line — which is
	// what the assertion below is actually about, so it is worth failing
	// loudly if a later edit to that rc file takes the collision away.
	if !strings.Contains(rcOutput, "$ ") || !strings.Contains(rcOutput, ptyPrompt) {
		t.Fatal("the rc output no longer holds the prompt's text, so this proves nothing")
	}

	drawn := &screen{prompt: ptyPrompt}
	drawn.buf.WriteString(rcOutput)
	if drawn.seekPrompt() {
		t.Error(
			"the session's own output answered a wait for its prompt, so ^D would be typed at a shell that is not reading",
		)
	}

	// And the prompt, drawn where a shell draws one, does answer it — once.
	drawn.buf.WriteString(ptyPrompt)
	if !drawn.seekPrompt() {
		t.Fatal("the prompt was drawn and the wait did not see it")
	}
	if drawn.seekPrompt() {
		t.Error("the same prompt answered twice, so a later wait would not wait")
	}
}

// TestAPromptWaitBlocksWhileOnlyTheEchoOfItsTextIsDrawn is the same fact
// asserted on awaitReadyForInput rather than on the seek beneath it.
//
// Which seek that helper calls is precisely what #2760 got wrong, so a test
// that exercised only seekPrompt would pass with the helper still calling the
// other one — and the session test would pass too, on any machine where the
// shell happens to reach its read in time. This one cannot: the prompt is
// arranged to arrive late and the assertion is on the lower bound, which load
// can only lengthen.
func TestAPromptWaitBlocksWhileOnlyTheEchoOfItsTextIsDrawn(t *testing.T) {
	const late = 50 * time.Millisecond

	drawn := &screen{prompt: ptyPrompt}
	drawn.buf.WriteString("SAW-PS1[" + ptyPrompt + "]\r\n")

	go func() {
		time.Sleep(late)
		drawn.mu.Lock()
		drawn.buf.WriteString(ptyPrompt)
		drawn.mu.Unlock()
	}()

	start := time.Now()
	drawn.awaitReadyForInput(t)
	if waited := time.Since(start); waited < late {
		t.Errorf(
			"the wait returned after %v, answered by the session's own output before the prompt was drawn at %v",
			waited,
			late,
		)
	}
}

// TestTheFirstPromptOnAScreenBeginsALine: the start of the screen is a line
// start, which an implementation written as a search for a newline and then
// the prompt would miss — and it would miss it in every session that says
// nothing before prompting, which is most of them here.
func TestTheFirstPromptOnAScreenBeginsALine(t *testing.T) {
	drawn := &screen{prompt: defaultPrompt}
	drawn.buf.WriteString(defaultPrompt)
	if !drawn.seekPrompt() {
		t.Error("a session whose first prompt is the first thing it drew never becomes ready")
	}
}

// TestAWaitReadsWhatArrivesAfterIt: the cursor must not make a wait miss text
// that had not been drawn when the wait began, which is every real use of it.
func TestAWaitReadsWhatArrivesAfterIt(t *testing.T) {
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	drawn := watch(t, pr, defaultPrompt)

	go func() {
		for _, part := range []string{"$ ", "echo mark-42\r\n", "mark-42\r\n", "$ "} {
			time.Sleep(time.Millisecond)
			if _, err := io.WriteString(pw, part); err != nil {
				return
			}
		}
	}()

	drawn.awaitReadyForInput(t)
	drawn.await(t, "mark-42")
	drawn.await(t, "mark-42")
	drawn.awaitReadyForInput(t)
}

// TestAWaitBlocksUntilTheMarkIsDrawnAgain: the cursor is what await is built
// on, so the wait itself is checked and not only the search under it.
//
// The second prompt is arranged to arrive late, and the assertion is on the
// lower bound: a wait satisfied by the prompt it had already seen returns
// before that prompt exists. Load can only make the elapsed time longer,
// which is the direction that keeps this from being a flake of its own.
func TestAWaitBlocksUntilTheMarkIsDrawnAgain(t *testing.T) {
	const late = 50 * time.Millisecond

	drawn := &screen{prompt: defaultPrompt}
	drawn.buf.WriteString("$ ")
	drawn.awaitReadyForInput(t)

	go func() {
		time.Sleep(late)
		drawn.mu.Lock()
		drawn.buf.WriteString("mark-42\r\n$ ")
		drawn.mu.Unlock()
	}()

	start := time.Now()
	drawn.awaitReadyForInput(t)
	if waited := time.Since(start); waited < late {
		t.Errorf("the wait returned after %v, before the second prompt was drawn at %v", waited, late)
	}
}

// A color prompt code reaches the terminal as the terminal's own bytes, with
// the arithmetic that turned an argument into them done once for both readers.
//
// The other place this can be asked is a script — `print -P '%F{196}…'` — and
// that is the whole of #1090: the escape table used to be two tables, and the
// one a script could reach carried four escapes while the one a prompt was
// drawn from carried about forty. They are one table and one walker now, so
// the sequence this test watches go out on the wire is produced by the same
// code a script's expansion runs. What this half adds is that it *goes out on
// the wire*: a test reading a pipe has no editor in it, and a test that
// stripped the escape sequences would pass with the color wrong.
//
// The table is written here rather than taken from a dialect, because it is a
// statement about the arithmetic and not about a shell: 196 is above the first
// sixteen, so it is the terminal's 256-color index form, and `%f` is the same
// default the dialect names as a fixed sequence.
func TestAColorCodesArgumentReachesTheTerminalAsBytes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	control, tty := terminal(t)
	sh := shell()
	sh.PromptStyle = repl.PromptStyle{
		Escape:    '%',
		Colors:    map[rune]repl.PromptColor{'F': repl.Foreground, 'K': repl.Background},
		Sequences: map[rune]string{'f': "\x1b[39m", 'k': "\x1b[49m"},
		Unknown:   repl.DropBoth,
	}
	sh.Stdin, sh.Stdout, sh.Stderr = tty, tty, tty

	drawn := watch(t, control, defaultPrompt)
	done := make(chan int, 1)
	go func() { done <- driver.MainArgs(sh, []string{"testsh"}) }()

	drawn.awaitReadyForInput(t)
	// Three shapes in one prompt, and each takes a different branch of the
	// arithmetic: a name, an index above the bright eight, and a background.
	write(t, control, `PS1='%F{red}r%f%F{196}i%f%K{blue}b%k> '`+"\r")
	drawn.await(t, "\x1b[31mr\x1b[39m\x1b[38;5;196mi\x1b[39m\x1b[44mb\x1b[49m> ")

	write(t, control, "\x04") // ^D at the prompt this test just waited for
	select {
	case <-done:
	case <-time.After(sessionBudget):
		_ = control.Close()
		t.Fatalf("the session did not end; drawn so far: %q", drawn.text())
	}
}

// The prompt boundary does not move with what standard input is.
//
// A prompt is a boundary for a fatal error — the unit is the line, not the
// session — and this asks the question the boundary was never asked: whether
// the answer depends on the *kind* of thing standard input is, rather than on
// the front end having decided this is a session.
//
// It is a question because one column answers it differently. Measured
// 2026-09-19 with `set -u; echo X${NOPE}` under `-i`, each shell reached three
// ways — a pipe, a regular file, and a real pseudo-terminal typed one paced
// line at a time:
//
//	                  a terminal   a pipe or a file
//	bash 5.3.20       carries on   carries on
//	bash 3.2.57       carries on   carries on
//	bash as sh        carries on   carries on
//	ksh93u+           carries on   carries on
//	zsh 5.9.2         carries on   carries on
//	BusyBox ash       carries on   carries on
//	dash 0.5.12       carries on   the session ends
//
// So one of the seven reads *interactive* for this rule as `isatty(0)` and the
// other six read the flag. The route is the same one on both sides for that
// shell: a regular file abandons exactly as a pipe does, on the same
// controlling terminal, which is what says the descriptor and not the session
// is what it asks about (#1165).
//
// This shell reads the flag, in every dialect, and that is a decision rather
// than an oversight: the axis would be answered `Yes` by one shell alone, and
// its entire observable surface is a route no person takes and every harness
// does — `internal/smoke`, the pty fixtures and every `-i`-through-a-pipe test
// here drive a shell whose standard input is not a terminal. Reading the
// descriptor at the boundary would also put an opinion about descriptors into
// `interp`, which is the coupling [interp.Runner.GiveUpTheLine] was made a
// call rather than a flag to avoid.
//
// The third arm is what keeps the other two from passing for a shell that
// never abandons anything: the same three lines in a *script* must stop at the
// failure. Without it a shell with no boundary at all scores perfectly here.
func TestThePromptBoundaryDoesNotMoveWithWhatStandardInputIs(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // history and startup files, never the user's

	// Written as an expression, so that waiting for `mark-42` cannot be
	// satisfied by a terminal echoing back what was typed.
	const (
		guard = "set -u"
		fails = "echo X${NOPE}"
		mark  = "echo mark-$((6 * 7))"
		want  = "mark-42"
	)

	t.Run("a pipe on standard input", func(t *testing.T) {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = read.Close() })
		go func() {
			_, _ = io.WriteString(write, guard+"\n"+fails+"\n"+mark+"\n")
			_ = write.Close()
		}()

		sh := shell()
		sh.Stdin = read
		out, errs, _ := runArgs(t, sh, "testsh", "-i")
		if !strings.Contains(out, want) {
			t.Errorf("the session ended at the failure: out = %q, err = %q", out, errs)
		}
	})

	t.Run("a regular file on standard input", func(t *testing.T) {
		sh := shell()
		sh.Stdin = openFile(t, writeScript(t, guard+"\n"+fails+"\n"+mark+"\n"))
		out, errs, _ := runArgs(t, sh, "testsh", "-i")
		if !strings.Contains(out, want) {
			t.Errorf("the session ended at the failure: out = %q, err = %q", out, errs)
		}
	})

	t.Run("a terminal on standard input", func(t *testing.T) {
		control, tty := terminal(t)
		sh := shell()
		sh.Stdin, sh.Stdout, sh.Stderr = tty, tty, tty

		drawn := watch(t, control, defaultPrompt)
		done := make(chan int, 1)
		go func() { done <- driver.MainArgs(sh, []string{"testsh"}) }()

		// Paced: a line is typed only once the shell has drawn the prompt
		// asking for it. Bytes written ahead of that are read under the line
		// discipline instead of by the editor, and the lost keystroke reads
		// as a shell that ran nothing.
		for _, line := range []string{guard, fails} {
			drawn.awaitReadyForInput(t)
			write(t, control, line+"\r")
		}
		drawn.awaitReadyForInput(t)
		write(t, control, mark+"\r")
		drawn.await(t, want)
		drawn.endSession(t, control)

		select {
		case <-done:
		case <-time.After(sessionBudget):
			_ = control.Close() // unblock the read the shell is sitting in
			t.Fatalf("the session did not end; drawn so far: %q", drawn.text())
		}
	})

	// The control. A script has no prompt to give the line back to, so the
	// same failure stops the file — which is what makes the three arms above
	// a statement about the boundary rather than about a shell that survives
	// everything.
	t.Run("and a script still stops at the failure", func(t *testing.T) {
		out, _, code := runArgs(t, shell(), "testsh", writeScript(t, guard+"\n"+fails+"\n"+mark+"\n"))
		if strings.Contains(out, want) {
			t.Errorf("the script ran past the failure: out = %q", out)
		}
		if code == 0 {
			t.Error("status = 0 after an unset parameter under set -u, want nonzero")
		}
	})
}
