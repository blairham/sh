// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/blairham/sh/internal/panicguard"
	"github.com/blairham/sh/internal/tty"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/repl"
	"github.com/blairham/sh/syntax"
)

// Interactive reads and runs commands from a terminal until the input ends.
//
// The same Runner the script path builds, so an interactive shell and a script
// are the same shell: the hooks, the dialect's builtins and its prelude are
// all wired the way they are for a file. What differs is where the lines come
// from and that an unfinished construct asks for more rather than failing.
func Interactive(sh Shell) int { return InteractiveArgs(sh, os.Args) }

// InteractiveArgs is Interactive with the argument vector given rather than
// taken from the process, which is what makes it testable without a
// subprocess — the same split as Main and MainArgs, and for the same reason.
func InteractiveArgs(sh Shell, argv []string) int { return sh.interactive(argv, source{}) }

// interactive is InteractiveArgs with what reading the invocation produced —
// the positional parameters, the set options, and what was said about the
// startup files — which only the front end reading it knows.
//
// The guard here is the backstop and not the working one: repl catches a panic
// per typed line, which is what keeps a session alive, and this catches what
// happens on either side of the loop — the dialect's prelude, the runner being
// built, the EXIT trap at the end. A session that cannot be started is at
// least a session that says why.
func (sh *Shell) interactive(argv []string, in source) (status int) {
	// A copy of its own, on the heap: the Shell is 17 KB, and one held on
	// this frame — the bottom of every interactive session's stack — is
	// paid in stack pages at every start (#6610).
	defaulted := new(Shell)
	*defaulted = *sh
	defaulted.setDefaults(argv)
	sh = defaulted
	if sh.guard().Do(func() { status = sh.session(argv, in) }) {
		return panicguard.Status
	}
	return status
}

// session is interactive once the defaults are filled in and a guard is
// around it.
func (sh *Shell) session(argv []string, in source) int {
	dg := &sh.Diagnostics
	name := sh.Name
	params, opts := in.params, in.opts
	// The three facts the startup files are chosen by, stated here because
	// this route never reaches the place the script routes read them. A
	// prompt is interactive by definition and whether it was reached through
	// `-i` or by finding a terminal, and the other two are argv[0]'s.
	in.interactive = true
	in.login = LoginShell(argv)
	in.posix = PosixNamed(argv)
	sh.emulationFromName(argv, &in)
	// A prompt reads its program from standard input, which is what it is
	// however it was reached: `sh`, `sh -s` and `sh -i` at a terminal all
	// show `s` in `$-` across the panel.
	r := sh.newRunnerAs(name, params, dg, interp.RouteStandardInput, in.invocationEmulation())
	// Before anything runs, as on every route. A prompt is not a start
	// anyone times, so it waits here rather than at its first command.
	awaitTheWatch()
	// A prompt has someone to tell about its jobs, and a script does not:
	// no shell in the panel announces a background job to `sh -c`, and a
	// Runner embedded in another program has nobody to announce one to.
	r.JobControl = true
	// And a prompt is interactive by definition, whether or not `-i` said
	// so: measured, all four shells put `i` in `$-` at a terminal with
	// nothing to run. Set beside JobControl and not folded into it — the two
	// answer different questions, and ksh93 is alone in turning the monitor
	// on for `-i script.sh`.
	r.Interactive = true
	r.MarkOptionsMoved()
	if !sh.KeepProcess {
		// And the watch is told, as on the script routes. See
		// watchWhatTheShellIgnores.
		watchWhatTheShellIgnores(r)
	}
	// And the speed of the terminal it set up, which a dialect padding its
	// terminal's delays reads. See interp.Runner.TerminalSpeed.
	r.TerminalSpeed = tty.OutputSpeed(sh.stdinFile())
	// And the text it runs was typed at a prompt, which is what locates every
	// run-time diagnostic in the session: no shell in the panel writes a line
	// number for one, and every line typed at a prompt is line 1 anyway. Set
	// beside Interactive and not folded into it — that one says what the
	// shell *is*, this one says where its program came from, and they part
	// company inside a sourced file. See interp.Runner.AtPrompt (#2024).
	r.AtPrompt = true
	// And whether it is a **login** shell, which this route was not handing
	// over at all. The script routes set it from the same place for the reason
	// their own comment gives — interp never saw an argument vector, so no
	// `set` letter could have turned login-ness on for it to read — and the
	// prompt route needs it for exactly the same reason.
	//
	// Observable today through `shopt login_shell`, which read `off` in an
	// interactive login shell where bash 5.3.15 reads `on`: measured
	// 2026-09-23 through a pty, `bash --norc --noprofile -l -i`. A
	// non-interactive login shell was right, which is what kept this hidden —
	// the fact was carried on one route of two.
	//
	// It is also the condition `shopt -s huponexit` turns on, so a session's
	// background jobs outlived the session it was set in (#4149).
	r.LoginShell = in.loginShell()
	// And the word the session says as it ends, which an `exit` jobs hold
	// back writes too. See interp.Runner.LeavingWord.
	r.LeavingWord = leavingWord(dg, in.loginShell())
	// Whether the invocation said to read no startup files, handed over here
	// for the reason the three facts above are stated here: the prompt route
	// never reaches the place the script routes carry it. Before
	// applyOptions below, which is where the script route has it too — see
	// Runner.StartupFilesSuppressed (#1864).
	r.StartupFilesSuppressed = in.startup.none
	// And the narrower one, for the reason the line above is here: the
	// prompt route never reaches the place the script routes carry it
	// (#4733).
	r.SystemStartupFilesSuppressed = in.startup.noSystem
	// And an interactive shell runs the monitor. Unanimous with a terminal —
	// bash, dash, ksh93 and zsh all report `monitor on` and put `m` in `$-`
	// — and a prompt has one by definition on every route but `-i` with
	// nothing to read, which is why the question is still asked rather than
	// assumed. One member of the panel does not need one at all.
	r.SetInteractiveMonitor()
	// And a prompt has a history to index, which is what history expansion
	// needs and what a script has not got. Measured 2026-09-15 through a
	// pseudo-terminal with a two-row prompt: bash 5.3, bash 3.2, bash-as-sh
	// and zsh all expand `!!` at a fresh prompt with nothing configured and
	// none of them does so in a script, and ksh93 records but does not
	// expand. Which of those this shell is, is the dialect's — see
	// interp.Semantics.HistoryExpansionAtAPrompt.
	//
	// Before the startup files on purpose: `set +H` in an rc file is how the
	// feature is turned off, and a default applied after the file ran would
	// undo it. The Runner remembers that a script moved the state and this
	// leaves it alone when one has.
	r.StartInteractiveHistory()
	// The theme is built before the prelude rather than with the rest of the
	// front end, because the prelude's `prompt` function is defined only
	// where there is an engine behind it and a startup file may call it. It
	// costs a session that never configures a prompt one struct: nothing is
	// read, no file is opened and no watch is started until something asks
	// the theme a question.
	theme := repl.NewTheme(r.GetVar)
	r.SetPromptEngine(theme.Engine)
	// And whatever the binary attached that supplies segments from outside
	// this process. Consulted below the session's own functions and above
	// the compiled-in segments, which Theme.Consult is what states — see
	// repl/themesegments.go.
	for _, source := range sh.PromptSegments {
		theme.Consult(source)
	}
	if sh.Prelude != "" {
		if code := sh.source(r, name); code != 0 {
			return code
		}
	}
	// And the substrate's own prelude after the dialect's. The order is
	// stated rather than incidental: no dialect defines `prompt` and none
	// should, since the engine is the substrate's, so a dialect that took the
	// name would be a language owning a capability the core provides — the
	// inversion AGENTS.md bars. See promptprelude.go for why there are two
	// preludes at all and why this one is interactive-only.
	if code := sh.sourcePromptPrelude(r, name); code != 0 {
		return code
	}
	// The invocation's options come before the startup files, which is
	// where the panel has them: what `-x` traces includes what the rc file
	// does. And a refused one ends the shell before it prompts — `sh -Q`
	// with a terminal is an error, not a session.
	// And the emulation before them, in the same order and for the same
	// measured reason as on the script routes — see Shell.applyEmulation.
	sh.applyEmulation(r, in)
	// And the home directory a shell seeds for itself where the environment
	// handed it none, which the emulation above is what decides — see
	// interp.Runner.SeedHomeDirectory for why it cannot be done any earlier.
	r.SeedHomeDirectory()
	if code, ok := sh.applyOptions(r, opts); !ok {
		return code
	}
	// The environment's own parameters first, which is measured: with both an
	// unknown name in the inherited option list and an out-of-range
	// `BASH_COMPAT`, bash 5.3.20 writes the **parameter's** complaint before
	// the list's. Both are after the argument vector, since an option the
	// shell does not have has already ended it. See
	// interp.Runner.ApplyInheritedParameters.
	r.ApplyInheritedParameters()
	// And the environment's own option list, in the same place and for the
	// same measured reasons as on the script routes: after the argument
	// vector, before the files. A prompt reads it too — an inherited `xtrace`
	// traces the lines a person types.
	r.ApplyInheritedShellOptions()
	// The prelude is the dialect's own; these are the user's, and come after
	// it so a person's settings win over the shell's defaults.
	// Every shell in the panel expands aliases at a prompt whatever it does
	// in a script, so the base is on here — before the startup files, which
	// may define an alias and use it, and before the mode below, which the
	// base must not overwrite.
	r.SetAliasExpansionBase(true)
	// Inside Emacs the dialect that would select an editing mode selects
	// none, decided from the environment after the invocation's options and
	// before the files. See interp.Runner.TurnEditingOffInsideEmacs.
	r.TurnEditingOffInsideEmacs()
	// The login option folded back in, in the same place and for the same
	// reason as on the script routes — see loginShellOption.
	if code := sh.startup(r, loginShellOption(sh, r, in)); code != 0 {
		return code
	}
	if in.posix {
		// The other fact argv[0] carries, asked here for the reason
		// LoginShell is asked here: the prompt route never reaches the place
		// the script routes read it. Last for the same measured reason — the
		// name wins over the invocation's own options, and the startup files
		// run before the mode is on.
		r.SetPosixMode(true)
	}
	s := sh.frontEndWith(r, name, dg, theme)
	ctx := context.Background()
	status, err := s.Run(ctx)
	if err != nil {
		sh.errf("%s", dg.Report(name, 1, err.Error()+"\n"))
		return usageStatus
	}
	// And the file a login shell reads on its way out, before that trap and
	// for the same reason the script routes read it there: a session ended
	// by `exit` — which is what ^D is at a prompt — is a login shell leaving.
	sh.logoutFile(r, in)
	if r.Exited() {
		// An `exit` in the logout file names the status the session leaves
		// with, at the end of input as much as after an `exit`: measured on
		// zsh 5.9.2, a `.zlogout` of `exit 5` makes both leave 5 (#5996).
		// Where the file said nothing, this is the status `exit` named.
		status = r.ExitStatus()
	}
	// The EXIT trap fires when the session ends, the same as at the end of a
	// script — `trap 'echo bye' EXIT` typed at the prompt has to mean
	// something.
	if code := r.Finish(ctx); code != 0 && status == 0 {
		status = code
	}
	return status
}

// keyBindings closes the dialect's answer over this run's Runner, or is nil
// where the dialect has no way to rebind a key.
//
// A nil function rather than one returning an empty table, because repl tells
// the two apart to skip the lookup entirely — see bindings.go.
func (sh *Shell) keyBindings(r *interp.Runner) func(repl.Keymap) map[string]repl.Binding {
	if sh.KeyBindings == nil {
		return nil
	}
	return func(km repl.Keymap) map[string]repl.Binding { return sh.KeyBindings(r, km) }
}

// namedWidgets is the same for the widgets a name reaches.
func (sh *Shell) namedWidgets(r *interp.Runner) func() map[string]repl.Binding {
	if sh.NamedWidgets == nil {
		return nil
	}
	return func() map[string]repl.Binding { return sh.NamedWidgets(r) }
}

// viEditing is the same for whether this session has a command mode at all.
func (sh *Shell) viEditing(r *interp.Runner) func() bool {
	if sh.ViEditing == nil {
		return nil
	}
	return func() bool { return sh.ViEditing(r) }
}

// runWidget and runScheduled do the same for the other two seams a dialect
// reaches the session through, and are nil for the same reason: repl asks
// whether it has one before it does the work of asking one.
//
// What the editor runs for a key, for a completion, for a terminal operation
// or for a descriptor that woke runs between commands: a function it calls
// holds no job number. See interp.Runner.BetweenCommands (#5891).
func (sh *Shell) runWidget(r *interp.Runner) func(context.Context, string, repl.Line) (repl.Line, bool) {
	if sh.RunWidget == nil {
		return nil
	}
	return func(ctx context.Context, name string, in repl.Line) (out repl.Line, ran bool) {
		r.BetweenCommands(func() { out, ran = sh.RunWidget(r, ctx, name, in) })
		return out, ran
	}
}

// runCompletion is the same for the dialect's completion system, and is nil
// for the same reason: repl asks whether it has one before a key's binding can
// name anything for it to run.
func (sh *Shell) runCompletion(r *interp.Runner) func(context.Context, string, repl.Completion) []repl.Candidate {
	if sh.RunCompletion == nil {
		return nil
	}
	return func(ctx context.Context, name string, c repl.Completion) (got []repl.Candidate) {
		r.BetweenCommands(func() { got = sh.RunCompletion(r, ctx, name, c) })
		return got
	}
}

// listScrollPrompt is ListScrollPrompt bound to this runner, and nil where the
// dialect has none.
func (sh *Shell) listScrollPrompt(r *interp.Runner) func(repl.ListScrollView) (string, bool) {
	if sh.ListScrollPrompt == nil {
		return nil
	}
	return func(v repl.ListScrollView) (string, bool) { return sh.ListScrollPrompt(r, v) }
}

// highlighter is what colors the line, preferring the binary's own answer to
// the dialect's.
//
// Nil when there is neither, which repl reads as "draw the line plainly" — so
// a dialect that has no coloring costs the redraw nothing, not even a call
// that returns no runs.
func (sh *Shell) highlighter(r *interp.Runner) repl.Highlighter {
	if sh.Highlighter != nil {
		return sh.Highlighter
	}
	if sh.HighlightLine == nil {
		return nil
	}
	return dialectHighlighter{r: r, line: sh.HighlightLine}
}

// dialectHighlighter is HighlightLine bound to a runner. It is a
// repl.BufferHighlighter, so the dialect is told where the line starts and
// ends in what is drawn: `region_highlight` follows the editor's edits to the
// line, and a postdisplay after it is not one (#6412); and its offsets count
// from the line's start, past a predisplay before it (#6414).
type dialectHighlighter struct {
	r    *interp.Runner
	line func(*interp.Runner, string, int, int) []repl.Highlight
}

// Highlight is a displayed text that is all line.
func (h dialectHighlighter) Highlight(line string) []repl.Highlight {
	return h.line(h.r, line, 0, len(line))
}

// HighlightBuffer hands the dialect the displayed text and where the line is
// in it.
func (h dialectHighlighter) HighlightBuffer(displayed string, start, end int) []repl.Highlight {
	return h.line(h.r, displayed, start, end)
}

// transformTermcap binds the dialect's termcap transformation to this runner,
// and is nil for a dialect with none.
func (sh *Shell) transformTermcap(r *interp.Runner) func(context.Context, string, string) (string, bool) {
	if sh.TransformTermcap == nil {
		return nil
	}
	return func(ctx context.Context, code, arg string) (out string, ok bool) {
		r.BetweenCommands(func() { out, ok = sh.TransformTermcap(r, ctx, code, arg) })
		return out, ok
	}
}

// startLine binds the dialect's per-line reset to this runner, and is nil for
// a dialect with none — repl skips the call rather than making an empty one.
func (sh *Shell) startLine(r *interp.Runner) func() {
	if sh.StartLine == nil {
		return nil
	}
	return func() { sh.StartLine(r) }
}

// pastedTextStyle binds the dialect's paste style to this runner, and is nil
// for a dialect with a fixed one.
func (sh *Shell) pastedTextStyle(r *interp.Runner) func() (on, off string) {
	if sh.PastedTextStyle == nil {
		return nil
	}
	// Not through BetweenCommands: it reads a parameter and runs nothing,
	// and a yank a widget makes is asked from inside a command — the same
	// reason highlighter calls straight through.
	return func() (on, off string) { return sh.PastedTextStyle(r) }
}

func (sh *Shell) runScheduled(r *interp.Runner) func(context.Context) {
	if sh.RunScheduled == nil {
		return nil
	}
	return func(ctx context.Context) { sh.RunScheduled(r, ctx) }
}

// And the two the editor waits on something other than the terminal through.
// Nil for the same reason again: repl skips the wait entirely rather than
// waiting on an empty list, which is what keeps a keystroke in a session with
// nothing armed exactly as cheap as it was.
func (sh *Shell) watchedDescriptors(r *interp.Runner) func() []int {
	if sh.WatchedDescriptors == nil {
		return nil
	}
	return func() []int { return sh.WatchedDescriptors(r) }
}

func (sh *Shell) descriptorReady(r *interp.Runner) func(context.Context, int, repl.Line) (repl.Line, bool) {
	if sh.DescriptorReady == nil {
		return nil
	}
	return func(ctx context.Context, fd int, in repl.Line) (out repl.Line, ran bool) {
		r.BetweenCommands(func() { out, ran = sh.DescriptorReady(r, ctx, fd, in) })
		return out, ran
	}
}

// hasTerminal reports whether any of this shell's three standard streams is a
// terminal, which is what an interactive shell reads to decide whether to run
// the monitor.
//
// Any of the three, and that is measured rather than chosen: a pseudo-terminal
// on standard input alone, on standard output alone, or on standard error
// alone all make bash 5.3.15, dash and zsh 5.9.2 report `monitor on` under
// `-i script.sh`. A *controlling* terminal with all three redirected
// elsewhere does not — all three report it off — so the question is about the
// descriptors this front end was handed and not about the process's terminal,
// which is the question interp could not have asked anyway.
//
// Different from Interactively, which asks only about standard input: that one
// decides whether to draw a prompt, and a prompt is drawn on the stream the
// lines come from.
func (sh *Shell) hasTerminal() bool {
	if repl.IsTerminal(sh.stdinFile()) {
		return true
	}
	for _, w := range []io.Writer{sh.Stdout, sh.Stderr} {
		if f, ok := w.(*os.File); ok && repl.IsTerminal(f) {
			return true
		}
	}
	return false
}

// Interactively reports whether this shell should offer a prompt: nothing to
// run was named, and the input is a terminal.
//
// Both halves matter. `sh < script.sh` has no argument either and must not
// prompt, and `echo x | sh` must read the pipe rather than wait for a
// keystroke that will never come.
//
// "A terminal" is an ioctl the kernel answers, not the mode bits. It was the
// mode bits, and `sh < /dev/null` — the canonical cron, systemd, CI and
// harness invocation, whose whole purpose is that the shell waits for nobody —
// took the prompt route, asked the null device for raw mode, was told ENOTTY
// and exited 2 with `operation not supported by device`. The null device is a
// character device; so are `/dev/zero` and `/dev/random`. Measured, no shell
// in the panel prompts on any of them, and none prompts on a regular file, a
// pipe or a closed descriptor either — `docs/spec/invocation.md` has the
// grid. Only `-i`, which is `forcePrompt` and never reaches here, overrides
// it.
//
// It is not the same question as whether the shell is *interactive*, and the
// two were once one field. `sh -i script.sh` runs the script and does not
// prompt afterwards — three of the four panel shells exit there — but it is
// interactive while it does, which `$-` reports and which decides whether
// aliases expand. That fact is `source.interactive`; this is only whether to
// draw a prompt.
func Interactively(sh Shell, hasWork bool) bool { return sh.interactively(hasWork) }

// interactively is Interactively for a Shell this package holds by pointer,
// which asks without copying it: a Shell is 17 KB and route, which asks, is on
// the way to every start (#6491).
func (sh *Shell) interactively(hasWork bool) bool {
	if hasWork {
		return false
	}
	in := sh.Stdin
	if in == nil {
		in = os.Stdin
	}
	// repl owns the termios calls, so the ioctl lives there and there is one
	// of it. The decision is still the front end's: this function is what
	// says a terminal plus no operands means a person.
	f, _ := in.(*os.File)
	return repl.IsTerminal(f)
}

// stdinFile is this shell's input as a descriptor, or nil where it is not one.
//
// The whole cost of Stdin being an io.Reader, in one place. A terminal is a
// question for the kernel about an open file, so a reader that is not a file
// cannot be one — and that is an answer rather than a gap: a front end holding
// a protocol, a test holding a strings.Reader and an embedder holding a
// network connection all want the same no, and it is the same no a pipe has
// always got.
//
// Not IsTerminal's own job. It is exported for this front end to ask, and
// widening it to take an any would make every caller's mistake — passing
// something that could never be a terminal — look like a question rather than
// like the type error it is.
func (sh *Shell) stdinFile() *os.File {
	f, _ := sh.Stdin.(*os.File)
	return f
}

// frontEnd is the interactive shell this dialect asks for, as a value.
//
// Assembled here rather than inline so that what a dialect says reaches the
// prompt is something a test can look at. Two mutations of this wiring
// survived everything when it was inline: the editor exists only with a
// terminal, so no test could reach the fields being carried across, and a
// dialect's answer dropped on the floor here looks exactly like a dialect
// that did not answer.
func (sh *Shell) frontEnd(r *interp.Runner, name string, dg *interp.Diagnostics) repl.Shell {
	return sh.frontEndWith(r, name, dg, repl.NewTheme(r.GetVar))
}

// frontEndWith is frontEnd with the session's theme supplied, which the
// session route does because it built one before the prelude — the `prompt`
// function is defined only where there is an engine behind it, and a startup
// file may call it. Everything else builds a theme here and never touches it
// again, which is what a session that configures no prompt costs.
func (sh *Shell) frontEndWith(r *interp.Runner, name string, dg *interp.Diagnostics, theme *repl.Theme) repl.Shell {
	return repl.Shell{
		Runner:  r,
		Dialect: sh.Dialect,
		In:      sh.Stdin,
		Out:     sh.Stdout,
		Err:     sh.Stderr,
		// A parse failure is worded by the dialect the way it words one at a
		// **prompt**, which is its own route and not the script one: three of
		// the four name no line there, where every one of them names a line
		// for the same failure in a file (#1892). Minus the line echo either
		// way — the line is still on the screen above the complaint, having
		// just been typed.
		//
		// Named the way the session's run-time failures are, by asking the
		// Runner, and not by the name the shell was started as: measured
		// 2026-10-06, bash 5.3.20 started as `/opt/homebrew/bin/bash -i`,
		// `./links/foo -i` and `exec -a /x/zork … -i` writes `bash:`, `foo:`
		// and `zork:` for a line that will not parse, and `-bash:` as a
		// login; zsh writes `zsh:` under any name; dash and ksh93 write the
		// whole of argv[0] — each exactly what it writes for `cd /nope` on
		// the next line (#6244).
		Report: func(err error) string {
			said := r.VisibleDiagnostic(dg.ForPrompt().ParseDiagnostic(r.DiagnosticName(), "", err, ""))
			// A substitution still open whose body refused a token, which
			// the prompt now refuses as the token is read: the one shell
			// that words its interactive refusals as the prompt's follows the
			// sentence with a bare one, exactly as it does when the body is
			// refused as the line runs. Measured 2026-10-07, bash 5.3.20,
			// `echo $(` / `fi`: `syntax error near unexpected token `fi'
			// while looking for matching `)'` and then `bash: syntax error`
			// (#6319). See interp.Runner.interactiveSubstRefusal.
			var se *syntax.Error
			if dg.InteractiveShellSpeaksAsAtAPrompt && errors.As(err, &se) && se.BodyRefusal != nil {
				said += r.DiagnosticName() + ": syntax error\n"
			}
			return said
		},
		// And it leaves the same status behind that it would as a script,
		// from the same table: what a shell answers `$?` with after a refused
		// line is the number it would have exited with. Measured on five of
		// the six panel columns; bash 3.2 alone answers 258 at a prompt where
		// it exits 2, and 258 is not a number a process can exit with.
		//
		// Handing over the dialect's own function rather than a number keeps
		// the two routes from drifting: a `for` whose name is not one is a
		// parse failure to us and a run-time failure to bash, and it carries
		// bash's run-time status through here for the same reason it does
		// through a script.
		// The status the last command left goes in, which one dialect keeps
		// over a line that will not parse — see
		// interp.Diagnostics.ParseFailureKeepsAFailingStatus.
		ParseFailureStatus: func(err error) int { return dg.StatusForParseErrorAfter(err, r.ExitStatus()) },
		// And what it says about input it accepted anyway, worded by the same
		// route: one dialect warns about a here-document the input ran out
		// inside, at a prompt exactly as in a script, and the prompt had no
		// path to say it at all.
		Remark: func(rk syntax.Remark) string {
			// A prompt is always running, so a remark the shell keeps to
			// itself while it runs is never said here — ksh93's obsolete
			// backquote and its unseparated operators, which it writes under
			// `-n` alone. The script route asks the same question of the
			// same function; see Shell.sayRemarks. Measured, `ksh -i` with a
			// backquote typed says nothing.
			if interp.RemarkOnlyWhenNotRunning(rk.Kind) {
				return ""
			}
			pdg := dg.ForPrompt()
			msg := pdg.Remark(rk)
			if msg == "" {
				return ""
			}
			// Named as Report above names a failure, and measured the same
			// way: `cat <<EOF` ended by the input is `foo: warning: …`
			// from bash started as `./links/foo -i`.
			return pdg.Report(r.DiagnosticName(), int(rk.Pos.Line), msg+"\n")
		},
		// And whether a construct it refused still asks for another line,
		// which one of the four does — see
		// Semantics.PromptAsksAgainAfterARefusedToken. Carried rather than
		// decided here: the prompt is where the difference shows and the
		// dialect is where the answer lives.
		AskAgainAfterARefusedToken: sh.Semantics.PromptAsksAgainAfterARefusedToken,
		// And whether a `#` typed here opens a comment at all, which one of
		// the four leaves to an option that is off until somebody sets it.
		// Carried as the option's *name* for the reason the name is what the
		// dialect holds: the state moves while the session runs, so the
		// session asks the shell per line rather than being told once here.
		// See Semantics.PromptCommentsNeedTheOption.
		CommentsNeedTheOption: sh.Semantics.PromptCommentsNeedTheOption,
		// And whether the line a diagnostic names is counted from the start
		// of the *session* rather than from the start of the construct being
		// typed, which is the one dialect that names a line at a prompt at
		// all. See Diagnostics.PromptCountsTheSessionsLines.
		CountSessionLines: dg.PromptCountsTheSessionsLines,
		// See Semantics.PromptNumbersEachInputFromOne.
		NumberEachInputFromOne: sh.Semantics.PromptNumbersEachInputFromOne == interp.Yes,
		// And whether a line read from something that is not a terminal is
		// written back, which nothing but the shell can do there and which
		// one of the five does. Carried rather than decided here, for the
		// reason AskAgainAfterARefusedToken above is.
		// See Semantics.PromptEchoesTheLineWhereThereIsNoTerminal.
		EchoTheLineWithoutATerminal: sh.Semantics.PromptEchoesTheLineWhereThereIsNoTerminal,
		// See Semantics.PromptRefusedLineIsNotCounted.
		RefusedLineIsNotCounted: sh.Semantics.PromptRefusedLineIsNotCounted,
		// See Semantics.PromptErrorDiscardsTheRestOfTheReadBlock.
		ErrorDiscardsTheRestOfTheReadBlock: sh.Semantics.PromptErrorDiscardsTheRestOfTheReadBlock,
		// See Semantics.PromptReadSize.
		ReadSize: sh.Semantics.PromptReadSize.Bytes(),
		// See Semantics.PromptEndOfInputEndsTheLine.
		EndOfInputEndsTheLine: sh.Semantics.PromptEndOfInputEndsTheLine,
		// See Semantics.PromptAgainForAnUnterminatedLine.
		PromptAgainForAnUnterminatedLine: sh.Semantics.PromptAgainForAnUnterminatedLine,
		// See Semantics.PromptBackslashTheInputEndsOnIsLiteral.
		BackslashTheInputEndsOnIsLiteral: sh.Semantics.PromptBackslashTheInputEndsOnIsLiteral,
		// See Semantics.EndOfInputInAConstructEndsTheSession.
		EndOfInputInAConstructEndsTheSession: sh.Semantics.EndOfInputInAConstructEndsTheSession,
		// See Semantics.EndOfInputEndsAContinuedHeredocLine.
		EndOfInputEndsAContinuedHeredocLine: sh.Semantics.EndOfInputEndsAContinuedHeredocLine,
		// See Semantics.EndOfInputEndsOneHeredocBody.
		EndOfInputEndsOneHeredocBody: sh.Semantics.EndOfInputEndsOneHeredocBody,
		// And whether the same session reads the editing *keys* there, which
		// is the other half of the same dialect answer and the one that
		// decides which loop reads at all.
		// See Semantics.EditorReadsKeysWhereThereIsNoTerminal.
		EditorWithoutATerminal: sh.Semantics.EditorReadsKeysWhereThereIsNoTerminal,
		// And what it says instead of leaving, under an ignore-EOF setting.
		// See Diagnostics.EndOfInputRefused.
		EndOfInputRefused: endOfInputRefused(dg, r != nil && r.LoginShell),
		// And what it writes as the session ends, which is one word in one
		// dialect and nothing at all in the rest.
		// See Diagnostics.LeavingAPromptSession.
		Leaving: leavingWord(dg, r != nil && r.LoginShell),
		Style:   sh.PromptStyle,
		Editor:  sh.EditorStyle,
		History: sh.HistoryStyle,
		// And what it runs between commands, which is one dialect's `precmd`
		// and `preexec` and nothing at all for the other three.
		Hooks: sh.HookStyle,
		Mail:  sh.MailStyle,
		// What this binary adds to every prompt, which is nothing for a
		// dialect binary and the sandbox marker for cmd/sh under a policy.
		PromptProviders: sh.PromptProviders,
		// And the theme, which draws the whole prompt from a configuration
		// instead of from the prompt parameter — every dialect, because it is
		// a capability of the substrate rather than of a language. It reads
		// the *runner's* variables, so a person configures it at the prompt
		// and in an rc file like everything else, and it draws nothing until
		// something is configured. That is what makes wiring it here cost a
		// session that never configures one exactly nothing.
		Theme: theme,
		// And what else keeps this session's history, which is nothing unless
		// the binary attached a tool. The file is told either way.
		HistoryRecorders: sh.HistoryRecorders,
		HistorySources:   sh.HistorySources,
		// And what colors the line while it is typed, which is nothing
		// unless the binary asked for it.
		Highlighter: sh.highlighter(r),
		// Bound to *this* runner and read per keystroke, so a `bindkey` typed
		// at the prompt takes effect on the next line rather than the next
		// shell.
		KeyBindings: sh.keyBindings(r),
		ViEditing:   sh.viEditing(r),
		// And how a key bound to one of the dialect's own actions runs, and
		// what it had set aside for a time that has passed. Both bound to
		// this runner, for the reason the bindings are.
		StartLine:       sh.startLine(r),
		PastedTextStyle: sh.pastedTextStyle(r),
		RunWidget:       sh.runWidget(r),
		// And what a widget's name reaches, for execute-named-cmd.
		NamedWidgets: sh.namedWidgets(r),
		// And what stands in for the editor's terminal operations, bound to
		// this runner for the same reason.
		TransformTermcap: sh.transformTermcap(r),
		// And how a key whose binding named a completion of the shell's own
		// asks for the candidates. Bound to this runner for the reason the
		// bindings are: the widget table is this session's.
		RunCompletion: sh.runCompletion(r),
		// And whether a long completion listing is paged, and under what,
		// bound to this runner because the parameter and the module are
		// this session's.
		ListScrollPrompt: sh.listScrollPrompt(r),
		RunScheduled:     sh.runScheduled(r),
		// And what it wants waited on beside the terminal while it waits for
		// a key, and what it does when one of those wakes. Bound to this
		// runner too, because the table a handler arms is this session's.
		WatchedDescriptors: sh.watchedDescriptors(r),
		DescriptorReady:    sh.descriptorReady(r),
		Name:               name,
		// The same policy and observer the Runner is given, because a
		// session gated for what a script does and ungated for what the
		// prompt does has a hole shaped exactly like `HISTFILE=/somewhere`.
		Gate:   sh.Gate,
		Events: sh.Events,
		// And the run's identity, so what the prompt records about a command
		// and what the event stream records about the same command name the
		// same session.
		Session: sh.Session,
		// Whether a panic caught on a typed line prints its stack. Decided
		// here because it is read from the process's environment, which is
		// this package's to read and not repl's — see panic.go.
		PanicTrace: panicTrace(),
	}
}
