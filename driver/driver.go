// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package driver is the front end a dialect needs in order to be a program.
//
// The three vectors say which shell a thing is; none of them says how it is
// invoked. That part — read `-c` or a script file, name yourself the way a
// shell names itself, word a parse failure the way this dialect words it, exit
// with the status this dialect exits with — is identical for every dialect and
// is not shell-specific at all. Written once per binary it drifts, and it did:
// cmd/sh grew script support and the dialect binaries did not, so the
// conformance harness was grading the drivers rather than the core and
// reported the dialects fourteen cases worse than they are.
//
// It is public rather than internal on purpose. A dialect built outside this
// repository is meant to need nothing but the public API, and it needs a front
// end as much as it needs a semantics vector; putting this under internal/
// would make copying the file the only way to ship a dialect binary, which is
// the situation that caused the drift. cmd/bash exists to prove the core is a
// library rather than a program with options, and that proof is worth
// something only if everything the binary imports is importable by anyone.
//
// Nothing here imports a dialect package or names a shell. A dialect arrives
// as a value, the same way interp takes one.
package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/blairham/sh/internal/event"
	"github.com/blairham/sh/internal/panicguard"
	"github.com/blairham/sh/internal/parsecache"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/repl"
	"github.com/blairham/sh/syntax"
)

// Shell is everything that makes a binary one shell rather than another.
//
// The three vector fields are what a dialect package already exports, so
// filling them in is naming the package three times. Prelude and Register are
// the other two extension points from docs/design.md, in the same value,
// because a binary needs all three and there is no reason to install them by
// three different routes.
type Shell struct {
	// Name is what the shell calls itself when it has no argv[0] to use.
	// A real shell prefers the path it was invoked by, which MainArgs does;
	// this is the fallback, and it is what tests use.
	Name string

	// The three vectors. Zero values are legal and mean the substrate's own
	// answers, which is what cmd/sh's `core` dialect is.
	Dialect     syntax.Dialect
	Semantics   interp.Semantics
	Diagnostics interp.Diagnostics

	// Prelude is the dialect written as shell. It is sourced on the runner
	// before the script, so its functions shadow builtins and external
	// commands for the rest of the run.
	Prelude string

	// PreludeTree is Prelude already parsed, or nil to parse it at start.
	//
	// It must be exactly what syntax.Parse(Prelude, Dialect) returns, and it
	// is shared by every runner this front end sources it on, so nothing may
	// write to it. A dialect that ships one builds it in at compile time —
	// see internal/preludegen — because the text is a constant of the binary
	// and parsing the same six kilobytes on every start was about a quarter
	// of what the start cost above an empty Go program's (#6397). The
	// dialect's TestPreludeTree is the proof that the two are one tree.
	PreludeTree *syntax.File

	// CommandStringParameter is the parameter a `-c` program's own text is
	// stored in before it runs, where the shell keeps one: zsh's
	// `ZSH_EXECUTION_STRING`. An ordinary scalar — measured on zsh 5.9.2, a
	// script may assign it or unset it, an exported one from the
	// environment keeps its export with the program's text in it, and on
	// every other route it is not set at all (#5157). Empty is none.
	CommandStringParameter string

	// SystemStartupDirectory is where this machine keeps the startup files
	// its administrator owns — `/etc` on every Unix anyone runs this on,
	// except for zsh, which is where the field earns its keep. The empty
	// default reads none of them.
	//
	// Which files are read out of it, and in which slot, is the dialect's
	// and is Semantics.SystemStartupFiles. Only *where* is here, because
	// zsh's manual says outright that the files "may be in another
	// directory, depending on the installation", which makes it a fact
	// about the install rather than about the shell — and a vector whose
	// fields are measured disagreements between shells is the wrong place
	// for an answer that differs between two machines running the same one.
	//
	// It is **not** one constant for all five binaries, and reading it as
	// one was #3987: zsh's system directory is chosen when zsh is built,
	// so it is `/etc` on macOS and `/etc/zsh` on Debian, and our `zsh` on
	// Linux read the administrator's files in none of its four slots. Four
	// of the binaries name `/etc` and zsh asks its dialect; see
	// zsh.SystemStartupDirectory.
	//
	// The default is empty rather than `/etc` because these are absolute
	// paths into a real machine. A suite that read them would be measuring
	// whichever runner it happened to be on — the failure internal/testenv
	// exists to prevent, and the one a scratch `HOME` cannot reach, since
	// no environment variable stands between the shell and `/etc/profile`.
	// So a Shell value reaches for nothing until it says otherwise, and the
	// five dialect binaries say so in one line each.
	SystemStartupDirectory string

	// SystemFunctionDirectories is the function library of another
	// installed copy of the shell this dialect imitates, given the `PATH`
	// the shell started with: directories appended to the default function
	// search after this installation's own (#6128). Nil, or nil returned,
	// appends nothing.
	//
	// The same split as SystemStartupDirectory, for the same reason: the
	// answer is absolute paths into a real machine, so a Shell value reaches
	// for none of them until the dialect binary says where to look. It is a
	// function rather than a value because an environment that names the
	// search replaces the default whole, and then nothing is looked for at
	// all. See functiondirs.go.
	SystemFunctionDirectories func(path string) []string

	// PromptStyle is what this dialect does to a prompt parameter's value
	// before it is drawn. The zero value draws it as it stands, which is
	// what a shell without a dialect does.
	PromptStyle repl.PromptStyle

	// EditorStyle is what this dialect draws while a line is being typed —
	// the mark on a line abandoned with ^C. The zero value draws nothing.
	EditorStyle repl.EditorStyle

	// HistoryStyle is how this dialect draws a search of the session's
	// history and what it declines to record in it. The zero value searches
	// in the substrate's own wording and records everything.
	HistoryStyle repl.HistoryStyle

	// HookStyle is what this dialect runs between one command and the next —
	// the prompt hook and the command hook, and the names of any it has and
	// this shell does not fire. The zero value is a dialect with none, which
	// is three of the four.
	HookStyle repl.HookStyle

	// MailStyle is the mailbox check this dialect makes between prompts, and
	// what it says about one holding unread mail. The zero value makes no
	// check, which is every dialect but one. See repl.MailStyle.
	MailStyle repl.MailStyle

	// Highlighter colors the line as an interactive session types it. Nil is
	// every dialect binary, because measured, no real shell colors a line as
	// it is typed.
	//
	// Here for the reason PromptProviders is: this is where a binary composes
	// a shell, and a highlighter is a code path rather than a table of values,
	// so no dialect package can hold one.
	Highlighter repl.Highlighter

	// HighlightLine is the same seam reached from the *dialect* side, where
	// the runs are not this binary's choice but something the session's own
	// shell code asked for — zsh's `region_highlight`, which is how every
	// syntax highlighter in the wild colors a line.
	//
	// Separate from Highlighter rather than folded into it for the reason
	// RunWidget is separate from a plain function: it needs the Runner, and
	// only the moment a session is built knows which one. A binary that sets
	// both gets Highlighter, since that one is the binary's own answer and
	// this one is the dialect's default.
	//
	// The string is what is displayed — any predisplay, the line and then
	// any postdisplay — and the ints are where the line starts and ends in
	// it, in bytes, which are repl.BufferHighlighter's start and end.
	HighlightLine func(*interp.Runner, string, int, int) []repl.Highlight

	// StartLine is what this dialect clears when a new line begins — the
	// other half of HighlightLine, since `region_highlight` is kept for the
	// length of a line and must not colour the next one. Nil is a dialect
	// with nothing to clear.
	StartLine func(*interp.Runner)

	// PastedTextStyle is what a paste or a yank is drawn between, asked each
	// time one is marked, for a dialect that keeps it in a parameter — zsh's
	// `zle_highlight`. Nil is repl.EditorStyle.PastedTextStyle's fixed pair.
	PastedTextStyle func(*interp.Runner) (on, off string)

	// BeforeStartupFiles is called once the invocation's options are applied
	// and before the first startup file is read, for what a dialect's shell
	// has done by then — zsh's line editor has loaded its module, and the
	// module's parameter is there for a startup file to unset. Nil does
	// nothing.
	BeforeStartupFiles func(*interp.Runner)

	// PromptProviders contribute text to every prompt an interactive session
	// draws, before the prompt parameter's own text. Nil is the common case
	// and is what every dialect binary is: a prompt is a prompt parameter.
	//
	// Not a dialect's answer, which is why no dialect package sets one — a
	// provider is a code path and a dialect is a table of values. It is here
	// because this is where a *binary* composes a shell, and it is a binary
	// that knows things a dialect cannot: cmd/sh knows whether the invocation
	// carried a policy, and no shell's grammar has an opinion about that.
	PromptProviders []repl.PromptProvider

	// HistoryRecorders are told every line an interactive session records,
	// besides the history file, which is always told too. HistorySources
	// supply lines such a session can recall, before the file's.
	//
	// Here for the reason PromptProviders is here, and the reason is worth
	// stating because it is what the two halves of #804 were asking for. The
	// seam itself is repl's and has been since the history seam landed, but a
	// seam nothing can reach is a seam a *host program* does not have: the
	// fields were on repl.Shell and this is the type every binary composes, so
	// the only way to attach a history tool was to stop using driver and write
	// a front end — which is the copy this package exists to prevent.
	//
	// Not a dialect's answer, for the same reason a provider is not: a
	// recorder is a code path and a dialect is a table of values. No dialect
	// package sets one, and a binary that attaches a tool is composing a shell
	// rather than describing one.
	//
	// Both are additions and neither is a replacement. repl/historyseam.go
	// carries the rules — what a recorder is told and when, that a line
	// carrying a credential never reaches one, and that a source is asked once
	// before the first prompt.
	HistoryRecorders []repl.HistoryRecorder
	HistorySources   []repl.HistorySource

	// PromptSegments supply prompt elements computed outside this process,
	// which is docs/spec/prompt-theme.md's fourth extension layer and the
	// second user of the publish-and-redraw contract.
	//
	// Here for the reason PromptProviders and HistoryRecorders are here, and
	// not in a dialect package for the same reason either: a source is a code
	// path and a dialect is a table of values. Nil is every dialect binary,
	// and a session with no source costs nothing — the theme consults none,
	// tells none and is told by none.
	//
	// Attached to the session's theme rather than to repl.Shell directly,
	// because the resolution order is fixed and one of its steps is set up
	// inside the theme: a shell function in the session, then one of these,
	// then a segment compiled in.
	PromptSegments []repl.PromptSegmentSource

	// Register adds or removes builtins — the part of a dialect that shell
	// cannot express. Nil means the dialect needs none, which is the common
	// case now that cd, pwd and read live in the core.
	Register func(*interp.Runner)

	// KeyBindings is what a person has rebound in this session, read from the
	// Runner because the command that changes it is a builtin and the Runner
	// is where a builtin's state lives. Nil is a dialect with no way to
	// rebind a key, which is three of the four.
	//
	// It takes the Runner rather than being a table because the table is
	// *state*: it changes while the session runs, and a value collected here
	// would be the one the shell started with.
	//
	// And a keymap, because a shell with vi editing keeps one table per keymap
	// and the editor is the only thing that knows which it is in. See
	// repl.Keymap.
	KeyBindings func(*interp.Runner, repl.Keymap) map[string]repl.Binding

	// ViEditing reports whether this session edits the vi way — whether
	// Escape leaves insert mode for a command mode. Nil is a dialect with no
	// vi editing, which is the two without a line editor.
	//
	// From the Runner, and a dialect's answer rather than this package reading
	// interp's editing mode, because the two shells that have it are asked
	// differently: `set -o vi` is the option in one and `bindkey -v` — which
	// leaves the option off, measured — is the ordinary spelling in the other.
	ViEditing func(*interp.Runner) bool

	// RunWidget runs one of this dialect's own editing actions — what a key
	// bound to something the shell was told about at run time does. Nil is a
	// dialect where a key can only name what the editor already does, which
	// is all four but one.
	//
	// From the Runner for the reason KeyBindings is: the definition is a
	// builtin's state, and so is the line the action is given, since the
	// dialect publishes it under the parameters its own shell names.
	RunWidget func(*interp.Runner, context.Context, string, repl.Line) (repl.Line, bool)

	// NamedWidgets is every widget a name reaches, read from the Runner for
	// the reason KeyBindings is. See repl.Shell.NamedWidgets.
	NamedWidgets func(*interp.Runner) map[string]repl.Binding

	// TransformTermcap is what the line editor writes in place of one of its
	// terminal operations, named by termcap code with its count, where the
	// session installed a transformation; false where it did not. From the
	// Runner for the reason RunWidget is. See repl.Shell.TransformTermcap.
	TransformTermcap func(r *interp.Runner, ctx context.Context, code, arg string) (string, bool)

	// RunCompletion asks this dialect's own completion system what the word
	// under the cursor could become — what a startup file's `compdef` rules
	// and completion widgets have to say about it. Nil is a dialect with no
	// completion system of its own, which is three of the four.
	//
	// From the Runner for the reason RunWidget is: the widget the name refers
	// to is a builtin's state, and so are the parameters the word is
	// published under while the function looks at it.
	//
	// Its answer is asked before the editor's own completion and never
	// instead of it — see repl.Binding.Candidates, which is where the name
	// comes from and why the ordering is the only safe one.
	RunCompletion func(*interp.Runner, context.Context, string, repl.Completion) []repl.Candidate

	// ListScrollPrompt is the line a completion listing too tall for the
	// terminal stops under, a screenful at a time, and whether listings are
	// paged at all — from the Runner, because what decides it is the
	// session's parameters and modules. Nil is a dialect that never pages,
	// which is three of the four. See repl.Shell.ListScrollPrompt.
	ListScrollPrompt func(*interp.Runner, repl.ListScrollView) (string, bool)

	// RunScheduled runs whatever this dialect had set aside for a time that
	// has now passed. It is called at every prompt, before the prompt is
	// drawn. Nil is a dialect with nothing that can be scheduled, which is
	// three of the four.
	//
	// A call rather than a list of commands handed back, because what a
	// scheduled entry *is* differs by shell — a command line in one, and
	// nothing at all in the others — and running one is the dialect's to do.
	// What this package and repl contribute is the moment: between one
	// command and the next is a boundary only the session knows about.
	RunScheduled func(*interp.Runner, context.Context)

	// WatchedDescriptors is which descriptors this dialect wants the line
	// editor to wait on beside the terminal, and DescriptorReady is what it
	// does when one of them becomes readable. Nil is a dialect with no way to
	// arm one, which is three of the four.
	//
	// From the Runner for the reason KeyBindings and RunWidget are: the table
	// is a builtin's state, armed by a command a startup file runs and
	// changed by one a handler runs. And they are two fields rather than one
	// because they are asked at different moments — the list before every
	// wait, the answer only when something woke.
	WatchedDescriptors func(*interp.Runner) []int

	// DescriptorReady runs what this dialect installed for a descriptor that
	// is now readable, and answers with the line as the callback left it.
	// false leaves the line alone and draws nothing, which is what the
	// ordinary spelling of such a callback does — see dialect/zsh.
	DescriptorReady func(*interp.Runner, context.Context, int, repl.Line) (repl.Line, bool)

	// Stdin is where the shell reads from: the lines a person types, and the
	// program itself where the invocation named nothing to run. It is handed
	// to the Runner, so what the front end has not read of a program on it is
	// what the script running on it finds — see program.
	//
	// An io.Reader rather than an *os.File, which is what it was. Two things
	// wanted the widening and only one of them is about descriptors. A front
	// end that answers a protocol has no descriptor to offer: an ACP session's
	// input is a question asked over the connection when a script actually
	// reads, and a reader that performs a round trip is the only shape that
	// fits — see internal/acp. Filling the field with an os.Pipe instead means
	// asking eagerly, because nothing tells the writing end that somebody read
	// the other one.
	//
	// What it costs is stated rather than discovered. A descriptor is needed
	// for exactly two things, and both of them ask rather than assume:
	//
	//   - the terminal checks, hasTerminal and Interactively, which put the
	//     question to the kernel and can only put it to a file. A reader that
	//     is not one is not a terminal, so it draws no prompt and runs no
	//     monitor — the same answers a pipe already got;
	//   - the line editor, which needs raw mode. repl.Shell.In was widened
	//     with this and branches where it already branched: no terminal, no
	//     editor, and the plain prompt loop reads whatever it was given.
	//
	// Nothing else in the front end wants one. The program-on-standard-input
	// reader has taken an io.Reader since it was written and asks the value
	// whether it can be rewound rather than asking its type — see lineReader,
	// where the two answers were already both live.
	//
	// A child still gets a descriptor: interp hands a command the shell's
	// input where it is a file and a pipe it fills where it is not, which is
	// the same choice it already made for a here-document body.
	//
	// Nil is the process's own standard input, unchanged. That is a front
	// end's default and not interp's, where nil is an empty stream — #480.
	Stdin io.Reader

	// ChildStdin is what an external command inherits in place of Stdin.
	// Nil — the default — is inheritance, which is what a shell means.
	//
	// It is the other half of the widening above, and the half that was
	// missing. A front end whose input is a *question* cannot simply put the
	// asking reader in Stdin: interp hands a command the shell's input, and
	// os/exec reads a non-file one on the child's behalf whether or not the
	// child ever reads it — so the question would be put once per external
	// command rather than once per `read`. The tripwire for that is
	// TestAReaderIsReadOnAChildsBehalfWhetherOrNotTheChildReads in this
	// package, and this field is what it is a tripwire for.
	//
	// Carried straight to [interp.Runner.ChildStdin], which is where the
	// rule lives and where the one thing it must not do is written down: it
	// replaces the shell's own input and never a stream a script asked for,
	// so `cat < f` and `echo x | cat` are unaffected. See internal/acp,
	// which is the caller, and docs/design/acp.md (#934).
	ChildStdin io.Reader

	// Stdout and Stderr default to the process's. Tests set them; a binary
	// leaves them alone.
	Stdout, Stderr io.Writer

	// ServeACP serves the Agent Client Protocol on this shell's own streams,
	// and is what `--acp` reaches. Nil in a library and filled in by a binary,
	// exactly as interp's ReplaceProcess and DieBySignal are — and for a
	// sharper reason than those two, which is the import graph: internal/acp
	// takes a Shell, so driver cannot import it back. See driver/acp.go.
	//
	// Nil is not "no protocol by default"; it is a binary that cannot serve
	// one, and `--acp` says so rather than accepting the word silently.
	ServeACP func(Shell) int

	// ServeMCP serves the Model Context Protocol on this shell's own streams,
	// and is what `--mcp` reaches. Nil in a library and filled in by a binary,
	// for every reason ServeACP is — see driver/mcp.go, and #1338 for why a
	// shell speaks a second protocol at all.
	ServeMCP func(Shell) int

	// ConnectACP is the other direction: this shell drives an agent rather
	// than being one, and `--acp-connect` reaches it. Nil for the same reason
	// ServeACP is, and refused the same way.
	//
	// The claim on this side is the stronger one — a policy on the shell
	// reaches the agent it is running, because the file the agent reads is a
	// file we open and the command it runs is a command we start — which is
	// exactly why a dialect binary that could not do it was a gap worth
	// closing rather than a convenience.
	//
	// prompt is `--acp-prompt`: empty for a prompt per line of standard input,
	// otherwise the file whose whole contents are the one prompt, with `-`
	// naming standard input.
	ConnectACP func(sh Shell, allow bool, authMethod, prompt string, argv []string) int

	// Version is what this binary tells a protocol client it is, stamped over
	// by the release build with `-X main.version=`. Empty is a build from a
	// checkout, which says so rather than inventing a number that will be
	// wrong.
	Version string

	// Dir is where the shell starts, and empty means where the process is.
	//
	// A binary leaves it alone: a shell invoked from a command line begins in
	// the directory it was invoked from, which is what the default reads.
	// What it is here for is a front end holding more than one shell at once
	// — an agent protocol gives every session a directory of its own — and
	// there the process's own working directory cannot be the answer for all
	// of them. Chdir-ing between them is the thing the library rule in
	// docs/design.md forbids, one level up: a Runner's directory is r.Dir
	// precisely so that two of them in one process need not agree.
	Dir string

	// Env is the environment the shell starts with, and nil means the
	// process's own.
	//
	// Dir's reasoning, one field over: a binary leaves it alone, because a
	// shell invoked from a command line inherits the environment it was
	// invoked with. A front end holding more than one shell at once is the
	// case it exists for — an agent protocol hands a session variables of its
	// own, and setenv-ing them into this process would be that same library
	// rule broken, since the next shell would inherit them too.
	//
	// Read through env() rather than directly, so that nil reads os.Environ
	// once, here, where the read is visible.
	Env []string

	// Context bounds the run. Nil is context.Background(), which is every
	// binary: a shell started from a command line ends when its input does.
	//
	// A front end that starts a shell on somebody else's behalf needs a way
	// to end it on their behalf too — an agent protocol has terminal/kill,
	// and a request to kill a command that this shell is interpreting has
	// nothing to signal, because the command is not a process of its own.
	// Canceling is what stands in for the signal, and it reaches the same
	// place: the Runner is already given a context and already stops when it
	// is done.
	Context context.Context

	// AxisRemedy is what this binary would have a person do about an axis no
	// dialect answered — "pass -dialect …", for a binary that has such a
	// flag. It is handed to every Runner this front end builds, and it is
	// used for the one refusal the front end makes on its own account: `-c`
	// with `-s`, where the panel splits over which operand is `$0`.
	//
	// Empty is right for a dialect binary. `bash` reaching an unanswered axis
	// is a hole in bash's vector, and telling its user to choose a dialect
	// would be telling them to fix our bug.
	//
	// It is a string this package carries rather than a sentence it composes,
	// because the sentence names a flag this package does not have and shells
	// this package may not name. See interp.Runner.AxisRemedy, which says the
	// same thing one level down.
	AxisRemedy string

	// Gate is asked about every action that leaves the process — an exec, a
	// file open, a stat, a directory read — before it happens. Nil allows
	// everything, which is what a shell without a policy is, and costs
	// nothing: interp's fast path is a nil check.
	//
	// The gate is interpreter-internal by design, because `eval`, `.`,
	// command substitution and subshells all re-enter with their own input
	// and a policy applied out here would be walked around by the first one
	// of them. This field is only how a binary *supplies* the value; what
	// the decision means, and which actions are asked about, is interp's —
	// see interp.Gate and docs/design.md.
	//
	// It is consulted from more than one goroutine: a background job and
	// each half of a pipeline run on their own, so a gate that keeps any
	// state has to guard it.
	Gate interp.Gate

	// Events receives a structured record of what happened — a command
	// starting, its status, a refusal, a failure, a file access. Nil
	// discards them, and costs nothing for the same reason Gate does.
	//
	// This is the attachment point a front end that has to report on a
	// running shell consumes: an agent protocol streaming what a script
	// did, an audit trail, a trace. What a command *wrote* is deliberately
	// not carried here — the streams above are the caller's own writers
	// already.
	//
	// Called from more than one goroutine, exactly as Gate is.
	Events interp.Sink

	// Session identifies this run to everything that records it: the event
	// stream carries it on every record, and so does anything else the front
	// end writes about the same commands.
	//
	// Left empty it is filled in here, once, with a fresh identity. That is
	// the point of it being the front end's: a run has more than one account
	// of itself — an audit stream, and whatever a prompt keeps of what it ran
	// — and those are joinable only if one value reaches both. Generated at
	// the same place the streams and the name are defaulted, because that is
	// the one point every route passes through before anything is built, so
	// the Runner and the prompt cannot end up with different answers.
	//
	// A caller that has its own idea of a session — an agent protocol with
	// several shells behind one connection — sets it and this leaves it alone.
	Session string

	// ScriptDescriptor is the descriptor number a script file is kept open on
	// while it runs, or 0 for a shell that keeps no such descriptor. See
	// holdTheScript. ksh93 keeps it on 10.
	ScriptDescriptor int

	// KeepProcess stops `exec cmd` from replacing this process, which a
	// binary being a shell does not want and a test does.
	//
	// interp defaults to *not* replacing the process, because it is a library
	// and cannot do that behind an embedder's back. A shell binary is exactly
	// the case where it is correct, so this is where the default flips: a
	// driver.Shell replaces its process unless a caller says otherwise. The
	// field is negative for that reason — the zero value is what a binary
	// wants.
	KeepProcess bool
}

// usageStatus is what a shell exits with when it was invoked wrongly, as
// opposed to when the script it was given failed. Every shell in the panel
// uses 2 for this, so unlike a syntax error's status it is not a dialect
// question.
const usageStatus = 2

// Main is the whole of a dialect binary's main:
//
//	func main() { os.Exit(driver.Main(driver.Shell{...})) }
//
// It reads the conventional invocations — `-c COMMAND`, a script path, or
// standard input — and returns the status to exit with rather than exiting, so
// that it is testable.
func Main(sh Shell) int {
	// The collector's threshold, which only a binary may set — see
	// collector.go for the measurement and for why MainArgs does not.
	TuneCollector()
	// And the watch for fatal signals from outside, kept for as long as the
	// process lasts, for the same reason. See fatalsignal.go.
	KeepFatalSignalWatch()
	return sh.mainArgs(os.Args)
}

// MainArgs is Main with the argument vector given rather than taken from the
// process, which is what makes it testable without a subprocess.
//
// argv includes argv[0]. An argv with nothing in it is treated as bare, since
// a shell that cannot name itself still has to produce diagnostics.
//
// It leaves the process as it found it in one more way than that: the watch
// for fatal signals a run sets up is taken down as the run returns, unless a
// main has kept it with [KeepFatalSignalWatch]. A test binary that calls this
// is not the process the shell owns once the call is over (#7370).
func MainArgs(sh Shell, argv []string) int {
	letGo := keepTheWatch()
	defer letGo()
	return sh.mainArgs(argv)
}

// mainArgs is MainArgs on a Shell its caller owns. Main hands over its own
// rather than a copy: the start's stack is measured from here, and a copy of a
// 17 KB struct at its bottom is the same depth under every frame above it
// (#6491).
func (sh *Shell) mainArgs(argv []string) int {
	sh.setDefaults(argv)
	if heldProcessGroup(argv) {
		// Not a shell at all this time: a placeholder leading a process group
		// for the shell that started it. Read before any route is chosen —
		// before a startup file, before a line is parsed, before `$0` exists
		// — because the whole contract is that it does nothing. See
		// procanchor.go.
		//
		// After withDefaults and not before it, so that the stream it reads
		// is the *Shell's* rather than the process's. That is the rule the
		// rest of this package keeps and it is not ceremony here either: a
		// placeholder that reached past its Shell for os.Stdin would be
		// unusable by anything embedding this front end, and its own test
		// would silently read the test binary's input.
		return holdProcessGroup(sh.Stdin)
	}
	in, closer, err := sh.input(argv)
	if closer != nil {
		// The audit file, when the invocation named one. Deferred here and
		// not inside input, because the shell has not run yet when input
		// returns — and closed rather than left to the kernel because a file
		// a process holds open until it exits is untidy in the way that
		// later reads as a leak. Nothing is lost if `exec` replaces this
		// process before it runs: every record is written straight through.
		defer func() { _ = closer.Close() }()
	}
	if err != nil {
		return sh.invocationFailure(err)
	}
	if in.help {
		// Before the version, which is the order measured: `bash --version
		// --help` and `bash --help --version` both write the help, so the
		// two are read and the help wins rather than the first one standing.
		// (What this front end cannot reproduce is the first of those, since
		// the version ends its own reading here — see Semantics.HelpOption.)
		return sh.announceHelp()
	}
	if in.version {
		// Before the prompt and before any route: the invocation asked the
		// shell to name itself and there is nothing to run.
		return sh.announceVersion()
	}
	if in.acpConnect {
		return sh.runConnectACP(in)
	}
	if in.acp {
		// Before the prompt and before any route, for the reason above and one
		// more: standard input is the protocol's, so a shell that decided to
		// prompt on it would be reading the client's messages as keystrokes.
		return sh.runACP()
	}
	if in.mcp {
		// The second protocol, on the same footing and for the same reasons.
		return sh.runMCP()
	}
	if in.prompt {
		// A prompt rather than a script, and reached from here so that every
		// binary built on this front end has one. It was in a single binary's
		// main once, which is how `sh` learned to prompt and `bash` did not.
		//
		// With whatever parameters the invocation supplied: `sh -s one two`
		// sets `$1` at a prompt in all four.
		return sh.interactive(argv, in)
	}
	// Asked here rather than inside the option loop: both are facts about
	// argv[0], which is the one word that loop never looks at. The prompt
	// route above asks the same questions of the same vector for itself.
	in.login = LoginShell(argv)
	in.posix = PosixNamed(argv)
	sh.emulationFromName(argv, &in)
	return sh.run(in)
}

// invocationFailure reports an argument vector input could not read and
// answers the status the shell exits with.
//
// Its own function rather than a branch of MainArgs, because MainArgs is at
// the bottom of every start's stack and this branch's table lookups copy
// the shell's 10 KB of diagnostics onto whichever frame makes them (#6491).
func (sh *Shell) invocationFailure(err error) int {
	var se *scriptError
	if errors.As(err, &se) {
		// A script operand that would not open is the shell failing to
		// reach a program rather than failing to understand its own
		// argument vector, and the panel numbers it that way: 127 for a
		// path that is not there and 126 for one that will not open, in
		// the shells that tell them apart. Named the way
		// Shell.reportScriptError says: the shell itself, since nothing
		// has been read and there is no `$0` yet — unless this dialect
		// had the file open before it failed.
		return sh.reportScriptError(se)
	}
	var er *emulationRefusalError
	if errors.As(err, &er) {
		// The dialect's sentence and the dialect's status, which is the
		// whole reason this is a type of its own: the word was placed
		// and then refused, so neither the usage block below nor this
		// front end's usage status is the answer.
		sh.errf("%s: %s\n", sh.Name, er.text)
		return er.status
	}
	var vr *verbatimRefusalError
	if errors.As(err, &vr) {
		sh.errf("%s\n", vr.text)
		return vr.status
	}
	var me *missingArgumentError
	if errors.As(err, &me) {
		// The dialect's status rather than this front end's usage
		// status, which one column does not use for it. See
		// Diagnostics.InvocationMissingOptionArgumentStatus.
		sh.errf("%s: %s\n", sh.Name, me.text)
		return sh.Diagnostics.MissingOptionArgumentStatus()
	}
	var oe *optionError
	if errors.As(err, &oe) {
		// An option word this front end could not place. The dialect's
		// own sentence where it has one, and its usage block under that
		// where it writes one — measured, `bash --badopt` writes the
		// same twenty-two lines `bash -q` does, and dash and BusyBox ash
		// write one line each.
		//
		// The status is not asked for: the three columns that reach here
		// all answer 2, which is this front end's usage status already.
		// The two whose namespace takes a `--name` never arrive — their
		// word travels to the runner, which carries their status with it.
		if text := sh.Diagnostics.InvocationOptionDiagnostic(sh.Name, oe.word); text != "" {
			sh.errf("%s", text)
			return usageStatus
		}
	}
	sh.errf("%s: %v\n", sh.Name, err)
	return usageStatus
}

// Run parses and executes src, returning the status to exit with.
//
// It is exported because a binary with argument handling of its own — cmd/sh
// has -tokens, -parse and -dialect — still wants this half, and this is the
// half that has to agree across every driver.
func Run(sh Shell, src, name string) int {
	sh.setDefaults(nil)
	if name == "" {
		name = sh.Name
	}
	return sh.run(source{src: src, name: name, dg: sh.diagnosticsFor(shellDiagnostics)})
}

// RunCommand is Run for a `-c` command string, which is not the same as
// running its text: the origin is labeled `-c` in a parse failure's location,
// one dialect parses the whole string before running any of it, and the first
// operand is `$0` with the rest the positional parameters.
//
// It exists because a front end with options of its own — `sh` has `-tokens`,
// `-parse` and `-dialect`, which are not shell conventions — still has to
// reach the same `-c` as everyone else. Reaching past it instead is what left
// `sh -dialect bash` printing a location without the `-c` in it and running
// `-c 'echo $1' a b` with no parameters at all.
func RunCommand(sh Shell, src string, operands []string) int {
	sh.setDefaults(nil)
	return sh.run(commandSource(&sh, src, operands))
}

// RunStdin is Run for a script arriving on standard input, where there is
// no $0 to name — two dialects change the shape of their prefixes on that
// route rather than substituting a name.
//
// It takes the text rather than the descriptor, so it is the *diagnostics* of
// that route and not the whole of it: a caller that has already read the
// program has nothing left on the descriptor for the script to share, which is
// the other half of what MainArgs does here. See program.
func RunStdin(sh Shell, src string) int {
	sh.setDefaults(nil)
	return sh.run(source{src: src, name: sh.Name, dg: sh.diagnosticsFor(stdinDiagnostics)})
}

// RunScript is Run for input that came from a file, which selects the
// script-form diagnostics and names the script rather than the shell.
func RunScript(sh Shell, src, path string) int {
	sh.setDefaults(nil)
	return sh.run(source{src: src, name: path, file: path, dg: sh.diagnosticsFor(scriptDiagnostics)})
}

// errf writes to the shell's error stream.
//
// One place, so the ignored error is ignored once and on purpose: there is
// nothing a shell can usefully do about a failed write to stderr except try to
// report it to stderr. interp's own errf exists for the same reason.
// reportFinishedJobs writes what has ended since it was last asked, which is
// the same notice a prompt writes before drawing itself and is worded in the
// same place — interp holds the rendering because it holds the wording.
//
// To the error stream, which is where two of the panel put it: measured on
// `-i script.sh` with the two writable streams separated, dash and ksh93 both
// write the `Done` row to standard error and neither writes anything to
// standard output. The same stream the prompt route already uses.
//
// Nothing at all in the dialect that keeps the row back until there is a
// prompt to write it before, which is Semantics.FinishedJobNoticeNeedsAPrompt
// and is bash alone. This loop is the routes that never draw one — `-i -c` and
// `-i script.sh` — so a shell that answers Yes there says nothing about a job
// ending, and the notices stay owed rather than being written to nobody. The
// question is the front end's because *when* a notice is written is, which is
// the rule Runner.FinishedJobNotices is built on.
func (sh *Shell) reportFinishedJobs(r *interp.Runner) {
	if sh.Semantics.FinishedJobNoticeNeedsAPrompt == interp.Yes {
		return
	}
	for _, line := range r.FinishedJobNotices() {
		sh.errf("%s\n", line)
	}
}

// env is the environment a Runner is built with: the caller's, or the
// process's when the caller did not say. os.Environ answers for the whole
// process, and a library Runner must take the environment it is handed rather
// than reach for shared state; this binary *is* the process, so the read is
// made here, where it is visible.
func (sh *Shell) env() []string {
	if sh.Env != nil {
		return sh.Env
	}
	return os.Environ()
}

// inheritedZeroName is the name an inherited parameter puts in `$0`, applied
// to a route that named none of its own.
//
// Given the name the route settled on, and it answers with that name unless
// two things hold: the dialect names such a parameter, and the route left the
// shell's own name standing. That second test is the whole of "the invocation
// named no `$0`" — a script operand and a `-c` name operand both write one
// here, and both are measured to win. See Semantics.DollarZeroFromEnvironment.
func (sh *Shell) inheritedZeroName(name string) string {
	if name != sh.Name || sh.Semantics.DollarZeroFromEnvironment == "" {
		return name
	}
	if value, ok := lookupEnv(sh.env(), sh.Semantics.DollarZeroFromEnvironment); ok {
		return value
	}
	return name
}

// runnerEnv is the environment the interpreter is built with: the process's,
// less the one variable this front end *consumed* on the way in.
//
// A name a dialect takes for `$0` is read once and not passed on — measured,
// `env` inside `BASH_ARGV0=x bash -c …` does not list it — so a rename
// reaches the one shell it was aimed at rather than every shell started under
// it. Dropped whether or not the route used it, which is the same
// measurement: a script operand overrides it and it is gone from the child's
// environment all the same.
func (sh *Shell) runnerEnv() []string {
	name := sh.Semantics.DollarZeroFromEnvironment
	if name == "" {
		return sh.env()
	}
	env := sh.env()
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		if _, ok := strings.CutPrefix(entry, name+"="); ok {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

// parseCache is where this shell keeps the trees of the files it sources
// between runs (#6424), or nil for none.
//
// None under a policy: the cache is a file this shell writes on its own
// account, and a shell told where it may write does not decide to write
// somewhere else. None when SH_NO_PARSE_CACHE is set to anything but empty
// or 0, and none where the cache's parent directory does not already exist —
// see parsecache.Dir.
func (sh *Shell) parseCache() interp.ParseCache {
	if sh.Gate != nil {
		return nil
	}
	env := sh.env()
	if v, ok := lookupEnv(env, "SH_NO_PARSE_CACHE"); ok && v != "" && v != "0" {
		return nil
	}
	dir, ok := parsecache.Dir(func(name string) (string, bool) { return lookupEnv(env, name) })
	if !ok {
		return nil
	}
	return parsecache.Open(dir, parsecache.BuildIdentity(), parsecache.DefaultLimit, parsecache.DefaultBudget)
}

// lookupEnv reads one variable out of an environment, last assignment
// winning, the way the environment a process is handed is read everywhere
// else.
func lookupEnv(env []string, name string) (string, bool) {
	value, found := "", false
	for _, entry := range env {
		if rest, ok := strings.CutPrefix(entry, name+"="); ok {
			value, found = rest, true
		}
	}
	return value, found
}

// context is what bounds the run, and nil means nothing does.
func (sh *Shell) context() context.Context {
	if sh.Context != nil {
		return sh.Context
	}
	return context.Background()
}

// announceVersion writes what this dialect says when asked for its version,
// and answers with the status it exits.
//
// Which stream and which status are the dialect's, not this front end's — see
// Semantics.VersionOption, where the panel disagrees about both.
func (sh *Shell) announceVersion() int {
	v := sh.Semantics.VersionOption
	w := sh.Stdout
	if v.ToStandardError {
		w = sh.Stderr
	}
	_, _ = fmt.Fprintln(w, v.Text)
	return v.Status
}

// announceHelp writes what this dialect says when asked to describe itself,
// and answers with the status it exits.
//
// Three pieces and the middle one is not this value's: a version line, the
// usage block Diagnostics already holds — the same block a refused option
// gets, measured byte-for-byte — and a trailer. Drawing the block from the
// one place keeps the help and the refusal from drifting, which is exactly
// what a second copy of twenty-two lines would do.
func (sh *Shell) announceHelp() int {
	h := sh.Semantics.HelpOption
	w := sh.Stdout
	if h.ToStandardError {
		w = sh.Stderr
	}
	if h.Text != "" {
		_, _ = fmt.Fprintln(w, h.Text)
	}
	if block := sh.Diagnostics.InvocationHelpBlock(sh.Name); block != "" {
		_, _ = fmt.Fprintln(w, block)
	}
	if h.Trailer != "" {
		_, _ = fmt.Fprintln(w, interp.Wording(h.Trailer, h.Trailer, sh.Name))
	}
	return h.Status
}

// listProgram answers every invocation option that asks for the program
// instead of a run of it, and returns the status the invocation ends on.
//
// One function and one parse, because the options **compose**: asked for both
// the marked strings and the program, the shell being modeled writes the
// strings, then the program, then one diagnostic if the input would not parse.
// Measured 2026-09-19 — `--dump-strings --pretty-print` and the reverse both
// write both, in that order.
//
// What the program listing writes is a canonical form and not the author's
// text: the tree holds no comments, so the shebang and every comment in the
// file are gone from the output. That is a fact about the option and not a
// shortcoming of this front end — the shell being modeled writes the same
// blank where a comment stood, measured — and it is why the arrangement is a
// syntax.Layout and not the formatter's syntax.Style.
//
// A parse failure is not silence. Everything read before it is listed, then
// the ordinary parse diagnostic in the ordinary wording. The status is the
// dialect's ScriptListingOption.ParseFailureStatus where the program was
// asked for — measured 1, against the 2 a *run* of the same script exits —
// and the ordinary parse status where only the strings were.
func (sh *Shell) listProgram(in source, r *interp.Runner, src string) int {
	if in.onStdin {
		// The program is on the descriptor and there is no run to read it a
		// block at a time, so it is read whole. Nothing reads the descriptor
		// afterwards: the listing ends the invocation.
		b, err := io.ReadAll(sh.Stdin)
		if err != nil {
			sh.errf("%s: %v\n", sh.Name, err)
			return 1
		}
		src = string(b)
	}
	d := sh.Dialect.On(in.programRoute())
	// The listing is a parse like any other and reads the same characters the
	// run would. The runner is a parameter here, so it can be asked.
	d.CharacterWidth = r.CharacterWidth
	d.NameTakesALetterPastASCII = r.NameTakesALetterPastASCII
	d.CharacterLength = r.CharacterLength
	p := syntax.NewParser(src, d)
	f := p.Parse()
	err := p.Err()
	if in.stringCatalog || in.stringCatalogPortable {
		sh.writeMarkedStrings(in, f)
	}
	if in.scriptListing {
		l := r.ScriptListingLayout()
		if err != nil {
			// The blank line at the end belongs to reaching the end of the
			// input, which this did not: measured, the same script lists
			// with a trailing blank line when it parses and without one when
			// it does not.
			l.TrailingBlankLine = false
		}
		_, _ = fmt.Fprint(sh.Stdout, syntax.PrintFileWith(f, l))
	}
	if err == nil {
		return 0
	}
	sh.sayRemarks(in.remarkDiagnostics(r), in.remarkName(r), p.Remarks(), 0, true)
	sh.errf("%s", in.parseDiagnostic(r, err, src, 0))
	if in.scriptListing {
		return sh.Semantics.ScriptListingOption.ParseFailureStatus
	}
	return in.diag().StatusForParseError(err)
}

// writeMarkedStrings lists the strings the program marked for translation.
//
// Nothing is translated and no message catalog is consulted — see
// Semantics.StringCatalogOption, and syntax.Span.Translated, which is what
// records the mark. The option lists what a translator would be given.
func (sh *Shell) writeMarkedStrings(in source, f *syntax.File) {
	for _, m := range syntax.TranslatedStrings(f) {
		if in.stringCatalogPortable {
			// The portable form wins wherever both were written, in either
			// order — measured, and the reason the two are separate flags.
			_, _ = fmt.Fprintf(sh.Stdout, "#: %s:%d\n%s\nmsgstr \"\"\n",
				sh.markedStringOrigin(in), m.Line, portableObjectMsgid(m.Text))
			continue
		}
		// The text back inside the quotes it was written in, and nothing
		// else: it is already a double-quoted body, so anything that escaped
		// it again would be showing a string the script does not hold.
		_, _ = fmt.Fprintf(sh.Stdout, "%s%s%s\n", `"`, m.Text, `"`)
	}
}

// markedStringOrigin is what a catalog entry calls the file the string came
// from, which differs by route: a script is named by its path, a command
// string by the front end's label for it, and standard input by the shell
// itself. Measured on all three.
func (sh *Shell) markedStringOrigin(in source) string {
	switch {
	case in.file != "":
		return in.file
	case in.input != "":
		return in.input
	}
	return sh.Name
}

// portableObjectMsgid writes one catalog entry's `msgid`.
//
// A string holding no newline is written on the keyword's own line. One that
// holds a newline is written as an empty `msgid` followed by a quoted piece
// per line, each but the last ending in `\n` — so a string ending in a
// newline finishes with an empty piece. Measured on the shell that writes
// these, which is the only reason the shape is this and not another.
func portableObjectMsgid(text string) string {
	if !strings.Contains(text, "\n") {
		return `msgid "` + portableObjectEscape(text) + `"`
	}
	lines := strings.Split(text, "\n")
	var b strings.Builder
	b.WriteString(`msgid ""`)
	for i, line := range lines {
		b.WriteString("\n\"" + portableObjectEscape(line))
		if i < len(lines)-1 {
			b.WriteString(`\n`)
		}
		b.WriteString(`"`)
	}
	return b.String()
}

// portableObjectEscape protects the two characters a catalog string may not
// hold bare. The newline is not one of them — it is the line split above.
func portableObjectEscape(text string) string {
	text = strings.ReplaceAll(text, `\`, `\\`)
	return strings.ReplaceAll(text, `"`, `\"`)
}

func (sh *Shell) errf(format string, args ...any) {
	_, _ = fmt.Fprintf(sh.Stderr, format, args...)
}

func (sh Shell) withDefaults(argv []string) Shell {
	sh.setDefaults(argv)
	return sh
}

// setDefaults is withDefaults on a Shell the caller owns, filled in where it
// stands. The entry points hold their Shell by value already, and building a
// second one to assign back over the first put two more copies of a 17 KB
// struct on the frame at the bottom of every start (#6491).
func (sh *Shell) setDefaults(argv []string) {
	// The axis sweep's hook, and the identity in every build but its own —
	// see driver/axissweep_off.go. It is here because this is the one gate
	// every route passes through, and because the front end reads the vector
	// for questions that never reach interp's own hook.
	sh.Semantics = axisMutate(sh.Semantics)
	if sh.Stdin == nil {
		sh.Stdin = os.Stdin
	}
	if sh.Stdout == nil {
		sh.Stdout = os.Stdout
	}
	if sh.Stderr == nil {
		sh.Stderr = os.Stderr
	}
	// A real shell names itself by the path it was invoked by — dash reports
	// "/bin/dash: 1: …" — so argv[0] wins over the configured name, which is
	// left as the fallback for an argv with nothing in it.
	//
	// An empty argv[0] is a name and not the absence of one: measured
	// 2026-10-02, `exec -a '' sh -c 'echo "x${0}x"'` writes `xx` in zsh
	// 5.9.2, bash 5.3.20, ksh93u+ and dash alike. The three that name
	// themselves in a diagnostic then name nothing — `: line 1: …`.
	if len(argv) > 0 {
		sh.Name = argv[0]
		// And a diagnostic names it too, empty or not. See
		// interp.Diagnostics.NamedByAnEmptyWord (#5373).
		sh.Diagnostics.NamedByAnEmptyWord = argv[0] == ""
	}
	if sh.Session == "" {
		// One identity for the run, made here so that everything built from
		// this Shell shares it. A shell that recorded its commands under one
		// id and its accesses under another would produce two accounts of one
		// session that look joinable and are not, which is worse than two that
		// do not claim to be.
		sh.Session = event.NewID(time.Now())
	}
}

// input decides what to run and what to call it.
//
// The answers differ in more than where the bytes came from. A script is named
// by its own path in every diagnostic and takes the script-form diagnostics,
// because some behavior differs between a script and `-c`; `-c` and standard
// input are named after the shell.
// source is where a shell's script came from: the text, what to call it in a
// diagnostic, and how the dialect words one about it.
// commandStringLabel is source.input for a `-c` string, which is what a
// dialect that names the route in a diagnostic writes.
const commandStringLabel = "-c"

type source struct {
	src  string
	name string
	// acp is the invocation asking for the protocol rather than a script. It
	// travels here, beside version, because both end the invocation: there is
	// nothing to parse and nothing to run.
	acp bool
	// mcp is the same for the Model Context Protocol, and travels beside acp
	// because it ends the invocation the same way.
	mcp bool
	// acpConnect and its companions are the client direction, carried the
	// same way and for the same reason.
	acpConnect bool
	acpArgv    []string
	acpAllow   bool
	acpAuth    string
	acpPrompt  string
	// input is the front end's label for the origin — "-c", and empty for a
	// file or for standard input. One dialect names it in a parse failure's
	// location and nowhere else, which is why it travels beside the name
	// rather than being folded into it.
	input string
	// params are the positional parameters the invocation supplies, which is
	// everything after whichever operand became the name. Unanimous across
	// the panel: a script's path is `$0` and the operands after it are `$1`
	// onward; `-c` takes the *first* operand after the command as `$0` and
	// the rest as parameters; and reading standard input leaves `$0` as the
	// shell and makes every operand a parameter.
	params []string
	// opts are the set options the invocation asked for — `sh -e`, `+x`,
	// `-o pipefail` — held as text until the runner they apply to exists.
	// They are `set` options, not the front end's own: every shell in the
	// panel hands them to the same machinery `set` uses, which is why `$-`
	// reflects them and `set +e` can undo them.
	opts []optionSpec
	// prompt says there is nothing to run and a person at a keyboard, so the
	// shell should prompt rather than read a script. It travels on the
	// source because deciding it is part of reading the invocation: `-i`,
	// or no operands and a terminal on standard input.
	prompt bool
	// interactive says the shell *is* an interactive one, which is a wider
	// question than whether it prompts and is why the two are separate
	// fields. `-i` with a script operand runs the script — the panel splits
	// only over whether a prompt follows it, and the core follows the three
	// that exit — but the shell it runs the script in is interactive all the
	// same: measured, `i` is in `$-` for `-i` on every route in all four,
	// and all four expand aliases there even where they would not in a
	// script. Conflating the two dropped `-i` outright whenever an operand
	// was given (#472).
	interactive bool
	// zero is what `$0` answers with where that is not the name a diagnostic
	// uses, and empty where the two are the same thing.
	//
	// One route parts them: a script operand found along PATH is named by
	// what the search resolved in every diagnostic and by the word that was
	// typed in `$0`. Measured — `bash zeroprobe` reports `$0` of `zeroprobe`
	// and writes `/…/pdir/zeroprobe: line 1: …` about a failure inside it.
	zero string
	// file is the path the input was read from, or empty where there was no
	// file — `-c`, or standard input. It is the floor of the call stack: a
	// script asking where it is means this, and only the front end knows.
	file string
	// version says the invocation asked this shell to name its version and
	// there is nothing to run. It travels on the source because the option
	// loop is where it was read and because it beats every route: see
	// Semantics.VersionOption.
	version bool
	// emulation and emulating are `--emulate`'s mode word and whether it was
	// written, carried past the route for the reason startup is: the mode is
	// applied once the runner exists and every route has one.
	emulation string
	emulating bool
	// scriptErr is a script operand that would not open, held until the
	// invocation's own options have been applied — which is the order every
	// shell in the panel has. See route, where it is carried instead of
	// returned, and runInput, where it is raised.
	scriptErr *scriptError
	// missingCommand is `-c` with no operand to be the command string, held
	// until the options have been judged for the reason scriptErr is. See
	// route.
	missingCommand bool
	// help says the invocation asked this shell to describe itself and there
	// is nothing to run. Beside version and for its reasons, and it beats it
	// where both were written: see Semantics.HelpOption.
	help bool
	// scriptListing says the invocation asked for the program written back
	// rather than run. It travels here rather than on the invocation alone
	// because the route decides whether it applies: measured, a command
	// string wins over the option and is simply run.
	//
	// The prompt route is the one this is deliberately not set on, and it is
	// the one row of the option nobody has measured: there is no script to
	// list until a person has typed one and ended it.
	scriptListing bool
	// stringCatalog and stringCatalogPortable are the invocation asking for
	// the marked strings rather than a run, carried here beside the rest of
	// what an invocation decided. Every route answers them — unlike an option
	// that writes the whole program back, a command string does not win over
	// these, measured.
	stringCatalog         bool
	stringCatalogPortable bool
	// wholeFirst parses the whole input before running any of it, which one
	// dialect does for a command string and no dialect does for a script.
	wholeFirst bool
	// readAsAPrompt is an interactive shell reading this program as it reads
	// a prompt, each input numbered from 1 — see runInput — which words a
	// parse failure the way the prompt does too.
	readAsAPrompt bool
	// drawsPrompts is a script file read a line at a time with the prompt
	// drawn for each — see scriptReadAtAPrompt — which ends the line at the
	// end of the input as a prompt does.
	drawsPrompts bool
	// login says argv[0] began with a dash, the convention by which `login`
	// and every terminal emulator's "run as a login shell" tell a shell what
	// it is. It travels on the source for the same reason interactive does:
	// deciding it is part of reading the invocation, and the routes that run
	// a script are reached without an argv.
	//
	// It is only ever set from an argument vector, so a caller reaching Run,
	// RunCommand, RunScript or RunStdin directly is never a login shell —
	// which is right, because a program embedding a runner has an invocation
	// of its own and this shell is not it.
	login bool
	// posix says argv[0] named the shell `sh`, so it starts in POSIX mode.
	// The other fact read off the same word, carried for the same reason and
	// set from the same two places, and it is only ever set from an argument
	// vector for the reason login is: a caller reaching Run or RunCommand
	// directly has an invocation of its own.
	posix bool
	// onStdin says the program itself arrives on standard input, so it is
	// read as it runs rather than handed over as text. The shell holds one
	// descriptor: what it has not read yet is still there for the script's
	// own `read`, for a command the script runs, and for an `exec 0<` that
	// points the descriptor somewhere else entirely.
	onStdin bool
	// stdinOption says the invocation wrote `-s`, which is nearly the same
	// fact as onStdin and separate for the one spelling where it is not:
	// `sh -s -c cmd` runs the command string and still shows `s` in `$-`,
	// unanimously across the panel.
	stdinOption bool
	// thenStdin says this is a command string that standard input follows:
	// `-c` and `-s` together, in the one dialect that reads `-s` as still
	// meaning "and then read standard input". See
	// Semantics.StdinOptionSurvivesTheCommandString.
	thenStdin bool
	// startup is what the invocation said about which startup files to read:
	// `-l`, `--norc`, `--noprofile`, `--rcfile FILE`, `-f`. Carried here for
	// the reason login and posix are — deciding it is part of reading an
	// argument vector, and a caller reaching Run or RunCommand directly has
	// an invocation of its own and none of these.
	startup startupFlags
	// dg is how this input's shell words its diagnostics, held by pointer
	// because a source is passed by value through every step of a start and
	// the table is about 10 KB: carried inline, each of those frames held its
	// own copy, and the stack a script file's start reached was deep enough
	// to grow twice more than it needed to (#6491). Never written through —
	// a change makes a new table, see diag — so two copies of one source
	// still cannot see each other's.
	dg *interp.Diagnostics
}

// loginShell reports whether this invocation is a login shell, by either of
// the two routes there are: a dashed argv[0], which is what `login` and every
// terminal emulator's "run as a login shell" does, or an explicit option,
// which is the only way a person at a keyboard can say it.
//
// The two are the same fact for *which* files are read and differ for whether
// a shell with a script to run reads them at all; see readsLoginProfile.
func (s source) loginShell() bool { return s.login || s.startup.login }

// diag is the table this input's diagnostics are worded from: the one the
// route that built it chose, or none — every field zero — for a source made
// without one, which is what the field held before it was a pointer.
func (s *source) diag() *interp.Diagnostics {
	if s.dg == nil {
		return &noDiagnostics
	}
	return s.dg
}

// noDiagnostics is the zero table diag answers for a source built without
// one. Read and never written: a change to a source's table replaces it.
var noDiagnostics interp.Diagnostics

// diagnosticsKind is which of this shell's three wordings a source carries:
// its own, the one for a program read from standard input, or the one for a
// script file.
type diagnosticsKind int

const (
	shellDiagnostics diagnosticsKind = iota
	stdinDiagnostics
	scriptDiagnostics
)

// diagnosticsFor is a new table of a source's own, so that nothing done to the
// shell's reaches it.
//
// Built here and not at each route that makes a source, because a table is
// about 10 KB and one built in place is a temporary on the frame of the
// function that builds it: route built seven, and every start's stack was
// deeper by all seven whichever one it took (#6491).
func (sh *Shell) diagnosticsFor(kind diagnosticsKind) *interp.Diagnostics {
	switch kind {
	case stdinDiagnostics:
		return sh.Diagnostics.ForStdin()
	case scriptDiagnostics:
		return sh.Diagnostics.ForScript()
	default:
		return sh.Diagnostics.Clone()
	}
}

// invocationRoute is which of the three routes the program came by, for the
// runner. The same three cases programRoute splits on and the same reason: a
// fact about the invocation rather than about the language.
//
// A prompt is not among them, and not because it has no route — it is the
// standard-input route with a person on the other end — but because it never
// reaches here. The prompt branch hands off to interactive before run is
// called, and session says so itself, beside the two other facts it states
// diagName is what a diagnostic about this input calls the shell.
//
// The same question interp's own answers for a diagnostic raised while
// running, asked here because a parse failure is raised before there is a
// runner to ask. One dialect names itself rather than the path it was invoked
// by, and the two have to agree or the same shell gives two names depending on
// whether the script got as far as running.
//
// Only where the shell is what is being named: a script is named by its own
// path in every shell in the panel, and `file` is exactly the routes that have
// one. `$0` is s.name either way — the dialect that shortens its diagnostic
// still reports the whole path there, which is why this is a separate answer
// and not a change to the name.
func (s *source) diagName() string {
	if s.file == "" && s.diag().SelfName != "" {
		return s.diag().SelfName
	}
	return s.name
}

// speaksAsAtAPrompt is the interactive shell of the dialect that words what
// it says the way it words a line typed at its prompt, on a route other than
// the prompt's: `-i -c` and `-i script`. See
// interp.Diagnostics.InteractiveShellSpeaksAsAtAPrompt.
func (s *source) speaksAsAtAPrompt(r *interp.Runner) bool {
	return s.interactive && s.diag().InteractiveShellSpeaksAsAtAPrompt && r != nil && r.Interactive
}

// parseDiagnostic is the whole of what a parse failure in the program says.
// reached is the line the program had got to, or nought; see
// interp.Diagnostics.ParseDiagnosticAfter.
//
// An interactive bash words it two ways, by route, and neither is the
// non-interactive one. Measured 2026-10-06 on bash 5.3.20, started as
// `links/foo --norc -i`, with a script `s2.sh` of `true` and `fi`:
//
//	-c 'fi'      foo: syntax error near unexpected token `fi'
//	-c $'echo a\nfor x in 1'
//	             foo: syntax error: unexpected end of file from `for' command on line 2
//	-c 'echo $(' foo: unexpected EOF while looking for matching `)'
//	s2.sh        foo: s2.sh: line 2: syntax error near unexpected token `fi'
//	             foo: s2.sh: line 2: `fi'
//
// So the string is worded as a line typed at the prompt is, with no `-c` and
// no echo, and the file keeps its location and echo with the shell's name in
// front of each line, as a startup file does (#6008, #6262).
func (s source) parseDiagnostic(r *interp.Runner, err error, src string, reached int) string {
	// Rendered by the runner in the one dialect that writes the script's text
	// visibly, because what a byte past ASCII is depends on the locale and
	// only the runner knows it. See interp.Runner.VisibleDiagnostic (#6786).
	return r.VisibleDiagnostic(s.parseDiagnosticText(r, err, src, reached))
}

// parseDiagnosticText is parseDiagnostic before the runner renders it.
func (s source) parseDiagnosticText(r *interp.Runner, err error, src string, reached int) string {
	if s.readAsAPrompt {
		// Read as a prompt reads, so worded as a prompt words it: the
		// sentence that carried the line is replaced and nothing locates
		// it. Measured 2026-10-15 on ksh93u+ 2012-08-01 with `echo a` ⏎ `if
		// true` ⏎ `then )` ⏎ `fi`: `ksh -c` is `syntax error at line 3: `)'
		// unexpected`, and `ksh -i -c` is `ksh: syntax error: `)' unexpected`,
		// as `ksh -i t.sh` is `t.sh: syntax error: …` (#6597).
		return s.diag().ForPrompt().ParseDiagnostic(s.diagName(), "", err, "")
	}
	if !s.speaksAsAtAPrompt(r) {
		return s.diag().ParseDiagnosticAfter(s.diagName(), s.input, err, src, reached)
	}
	name := r.DiagnosticName()
	if s.file == "" {
		return s.diag().ForPrompt().ParseDiagnostic(name, "", err, "")
	}
	msg := s.diag().ParseDiagnosticAfter(s.diagName(), s.input, err, src, reached)
	lead := name + ": "
	return lead + strings.ReplaceAll(strings.TrimSuffix(msg, "\n"), "\n", "\n"+lead) + "\n"
}

// parseStatus is the status a parse failure in the program ends it with,
// where status is the dialect's ordinary answer for it.
//
// It differs in one place: an interactive shell running a `-c` string, for
// a refusal raised while reading a substitution's body — one the input ran
// out inside, or one that would not parse. See
// interp.Diagnostics.SubstitutionParseFailureStatusFromAnInteractiveCommandString
// for the rows (#6267).
//
// And one more for the same string run without a terminal: a body the input
// ran out inside that had already refused a token — `echo $(case`, `echo
// $(echo a; fi`, `echo <(fi` — is the refused body #4697 measured, and costs
// what a body that closed and would not parse costs there, 127 in bash
// (measured 2026-10-06; `echo $(if`, which refused nothing, is 2, and the
// same text from a file or standard input is 2).
func (s source) parseStatus(r *interp.Runner, err error, src string, status int) int {
	if s.file != "" || s.onStdin || r == nil {
		return status
	}
	if !s.interactive || !r.Interactive {
		if n := s.diag().SubstitutionParseFailureStatusFromCommandString; n != 0 && bodyRefusedAToken(err) {
			return n
		}
		return status
	}
	if n := s.diag().SubstitutionParseFailureStatusFromAnInteractiveCommandString; n != 0 &&
		refusedInASubstitutionBody(err, src) {
		return n
	}
	return status
}

// bodyRefusedAToken is whether err is a program-holding substitution the
// input ran out inside whose body had already refused a token.
func bodyRefusedAToken(err error) bool {
	var se *syntax.Error
	if !errors.As(err, &se) || se.BodyRefusal == nil || se.BodyRefusal.Kind != syntax.ErrUnexpected {
		return false
	}
	switch se.Token {
	case "$(", "<(", ">(":
		return true
	case "${":
		// The `${` that holds a program, whose body refuses the same way
		// (#6280).
		return se.HoldsProgram
	}
	return false
}

// refusedInASubstitutionBody is whether err was raised reading the body of a
// substitution that holds a program: `$(`, `<(`, `>(`, and the `${` that
// opens one — a blank, a newline or a `|` after the brace, or nothing at all.
// What ran out *inside* such a body — a quote, a nested `$((` — is that
// thing's refusal and not the body's, and is answered by the opener the
// error names.
func refusedInASubstitutionBody(err error, src string) bool {
	var se *syntax.Error
	if !errors.As(err, &se) {
		return false
	}
	switch se.Token {
	case "$(", "<(", ">(":
		return true
	case "${":
		at := int(se.Pos.Offset) + len("${")
		if at < 0 || at > len(src) || !strings.HasPrefix(src[int(se.Pos.Offset):], "${") {
			return false
		}
		if at == len(src) {
			return true
		}
		switch src[at] {
		case ' ', '\t', '\n', '|':
			return true
		}
	}
	return false
}

// remarkDiagnostics and remarkName are what a remark about the program is
// worded and named by. For an interactive bash it is the prompt's on every
// route — measured 2026-10-06, a here-document the input ended in `-i -c`
// and in `-i s5.sh` alike is `foo: warning: here-document at line 1
// delimited by end-of-file (wanted `EOF')`, with no file and no line in
// front, where the same script without `-i` is `s5.sh: line 2: warning: …`.
func (s *source) remarkDiagnostics(r *interp.Runner) *interp.Diagnostics {
	if s.speaksAsAtAPrompt(r) {
		return s.diag().ForPrompt()
	}
	return s.diag()
}

func (s *source) remarkName(r *interp.Runner) string {
	if s.speaksAsAtAPrompt(r) {
		return r.DiagnosticName()
	}
	return s.diagName()
}

// about a session.
func (s *source) invocationRoute() interp.Route {
	switch {
	case s.onStdin:
		return interp.RouteStandardInput
	case s.file != "":
		return interp.RouteScriptFile
	}
	return interp.RouteCommandString
}

// programRoute is which of the three non-interactive routes this program
// arrived by, for the grammar questions that differ between them.
//
// It lives here because only the front end knows: `syntax` asks whether a
// dialect expands an alias on this route, and whether it closes an
// unterminated quote at the end of one, and the route is what reading an
// invocation produced. The same three cases `$0` already splits on, and the
// same reason — a fact about the invocation rather than about the language.
// invocationEmulation is the emulation the invocation asked for, or nothing.
func (s source) invocationEmulation() string {
	if !s.emulating {
		return ""
	}
	return s.emulation
}

func (s *source) programRoute() syntax.ProgramRoutes {
	switch {
	case s.onStdin:
		return syntax.RouteOnStandardInput
	case s.file != "":
		return syntax.RouteFromScriptFile
	}
	return syntax.RouteFromCommandString
}

// optionSpec is one run of set options the invocation asked for: the letters
// of `-eu`, or the name after `-o`. Text rather than applied state, because
// the runner the options belong to does not exist while the argument vector
// is being read.
type optionSpec struct {
	// spec is the option letters, or the long name where isName is set.
	spec string
	// isName says spec is a `-o`/`+o` name rather than letters, which an
	// empty spec cannot: `sh -o ''` names an option called nothing, and
	// three of the panel refuse it rather than ignoring it.
	isName bool
	// long says spec is a whole `--name` word, dashes already off, whose
	// direction is inside it rather than in a sign — `--noglob` is glob off.
	// Implies isName. See Semantics.LongOptionNamesASetOption.
	long bool
	// shell says spec is a name in the dialect's *second* option namespace —
	// the one bash's `shopt` keeps beside `set -o` — rather than a `set`
	// letter or a `set -o` name. The two tables share no name, so which one
	// a word belongs to is decided by the letter that introduced it and
	// cannot be worked out from the name.
	shell bool
	// shellListing is that same letter written with **no word after it at
	// all**, which lists the namespace instead of moving anything: `bash -O`
	// is `shopt` and `bash +O` is `shopt -p`. A flag of its own rather than
	// an empty spec, because an empty *word* is a different request — `bash
	// -O ''` is `: invalid shell option name` at status 2, measured — and a
	// spec string cannot tell "no word" from "an empty one".
	shellListing bool
	// listing is the `-o` letter with no word after it, in the dialect that
	// reads that as the `set -o` listing. See
	// Semantics.InvocationBareOListsTheOptions.
	listing bool
	// on is `-` rather than `+`. Both signs work on every option, which is
	// measured and unanimous: `sh +x script` is how xtrace is kept *off*
	// regardless of what the parent had.
	on bool
}

// invocation is the state the option loop accumulates: how to read the words
// that are not operands, gathered before anything decides what to run.
type invocation struct {
	// interactive is the invocation's own last word about whether this shell
	// is interactive, and interactiveWritten whether anything said so at all.
	//
	// Two spellings compete for it and the panel reads them as one last-wins
	// sequence: the `-i` letter, and — in the shells that have a name for it
	// — `-o <name>` in the dialect's own option namespace. Measured
	// 2026-09-16 on zsh 5.9.2 with a program on a pipe, so nothing but the
	// invocation could make it interactive: `zsh -i +o interactive` draws no
	// prompt and `zsh +o interactive -i` draws one, and `-o interactive`
	// alone draws one and reads `~/.zshrc` exactly as `-i` does. ksh93u+ and
	// dash 0.5.12 prompt for `-o interactive` too; bash 5.3.20 and BusyBox
	// ash 1.37.0 have no such name and refuse it.
	//
	// A pair rather than one bool because "nothing was said" is a third state
	// and is the ordinary one: with neither spelling written the route asks
	// the descriptor instead. See Shell.invocationPrompts (#3195).
	interactive        bool
	interactiveWritten bool
	// scriptSearch is the dialect's option for looking a script operand up
	// along PATH, written on the invocation. See
	// Semantics.ScriptSearchOptionName.
	scriptSearch bool
	// scriptSearchWritten is whether the invocation named that option at
	// all, under either sign. Unwritten, the emulation decides — see
	// Shell.searchesForTheScript.
	scriptSearchWritten bool
	// namedEmulation is the emulation argv[0] names, read before the
	// operands for the one question that needs it then.
	namedEmulation string
	// fromStdin is `-s`: the script arrives on standard input and every
	// operand is a parameter, none of them a path. An option like any
	// other, not a terminator — measured, all four shells still read
	// options after it: `sh -s -e arg` sets errexit and makes `arg` `$1`.
	fromStdin bool
	// sawC is `-c`: the script is a command string taken from the first
	// operand rather than read from a file or from standard input. A flag
	// rather than the string itself, because the letter and its operand are
	// read at different times — `sh -ce cmd` says `c` in the middle of a
	// bundle and the string is still two letters away, and `sh -c -x cmd`
	// puts a whole other option word between them. Measured and unanimous:
	// all four shells keep reading options after the `c` and take the
	// command string from the first operand, whichever sign the word had.
	sawC bool
	// endOptions says a letter in the word just read ends the option
	// reading: everything after that word is an operand, the way it is after
	// `--`. One dialect has such a letter and no other does; see
	// Semantics.EndOfOptionsInvocationLetter.
	//
	// Recorded rather than acted on where the letter is found, because the
	// rest of the *word* is still option letters — measured, `zsh -bx
	// script` traces the script — so what ends is the loop over words and
	// not the loop over letters.
	endOptions bool
	// acp is `--acp`: hand the process to the protocol server rather than
	// running anything. Recorded here rather than acted on immediately
	// because the boundary the same line may have asked for has to be
	// installed first — a policy governs every session the client opens.
	acp bool
	// mcp is `--mcp`, recorded and acted on later for the same reason: a
	// policy on the same line governs every command a client asks for.
	mcp bool
	// acpConnect is `--acp-connect`, and acpArgv is the command that starts
	// the agent: every word after the flag, which is why the flag ends option
	// reading. acpAllow, acpAuth and acpPrompt are `--acp-allow`,
	// `--acp-auth` and `--acp-prompt`, and so must be written before it.
	acpConnect bool
	acpArgv    []string
	acpAllow   bool
	acpAuth    string
	acpPrompt  string
	// plusC is that letter written with a plus — `+c`, `+ce`. Both signs
	// select the command string, which is unanimous and is what sawC
	// records; the sign is kept because one shell then names the operands
	// differently, and the sign of the word the letter was in is the whole
	// of the question. See Semantics.PlusSignedCommandStringIsDollarZero.
	plusC bool
	// emulation is the mode word `--emulate` was given and emulating whether
	// the option was written at all — a pair rather than one string because
	// the empty word is a mode like any other, and a measured one: `zsh
	// --emulate "" -c emulate` is silent at 0 with the mode unchanged,
	// exactly as `--emulate fish` is. sawOption is what makes the option's
	// position a fact rather than a guess; see Semantics.EmulationOption.
	emulation string
	emulating bool
	sawOption bool
	// startup is what the startup-file options said, accumulated the same
	// way the rest is and read off the dialect's own spellings; see
	// Semantics.StartupFileOptions.
	startup startupFlags
	// version is the dialect's version option — `--version`. It ends the
	// invocation where it stands: measured, all three shells in the panel
	// that have one print their version for `--version -c 'echo hi'` and
	// never run the command.
	version bool
	// help is the dialect's `--help`, and it is recorded rather than
	// answered where it stands. The column that has one reads the whole run
	// of long options before answering any of it: `bash --help --badopt` is
	// the refusal and not the help, measured 2026-09-18, so a word that
	// ended the reading would answer what the reference refuses. See
	// Semantics.HelpOption.
	help bool
	// scriptListing is the dialect's option asking for the program written
	// back rather than run — bash's `--pretty-print`. Recorded here and
	// answered after the operands have been read, because which route the
	// invocation named decides whether it applies: measured, a command string
	// wins over the option outright. See Semantics.ScriptListingOption.
	scriptListing bool
	// stringCatalog and stringCatalogPortable are the dialect's options
	// asking for the strings the program marked for translation rather than
	// a run of it — bash's `-D`/`--dump-strings` and `--dump-po-strings`.
	// Two flags because both may be written and the portable form wins
	// whichever order they came in, measured. See
	// Semantics.StringCatalogOption.
	stringCatalog         bool
	stringCatalogPortable bool
	// policy names a policy file and audit names where the event stream goes
	// — `--policy FILE`, `--audit FILE`, long form only. They are the one
	// pair of options here that no real shell has, and they are here anyway
	// because every real shell *refuses* them, measured; see sandbox.go for
	// the rows and for the decision they rest on (#1826, #1334).
	policy string
	audit  string
	opts   []optionSpec
}

// namesStartupOption reports whether this dialect spells a startup-file option
// this way, which the letter loop has to know *before* it decides the letter
// is a set option's rather than this front end's.
//
// Separate from startupOption because that one has a side effect and this
// question is asked in a switch's condition. The two read the same four lists,
// which is why neither takes an opinion about what a spelling means.
func (sh *Shell) namesStartupOption(spelling string, borrowed bool) bool {
	o := sh.Semantics.StartupFileOptions
	return spelt(o.Login, spelling) ||
		sh.speltHere(o.SuppressAll, spelling, borrowed) ||
		sh.speltHere(o.SuppressSystem, spelling, borrowed) ||
		spelt(o.SuppressLogin, spelling) ||
		spelt(o.SuppressInteractive, spelling) ||
		spelt(o.NameInteractive, spelling)
}

// lettersAreBorrowed reports whether the emulation this invocation named
// re-points the shell's option letters at another shell's, so that the
// one-letter spellings of the two suppression options are not this shell's
// any more. See StartupFileOptions.LettersBorrowedUnderEmulation.
//
// The mode word is read rather than the option it turns on, because there is
// no runner yet to ask: the letters are judged as the command line is read,
// and the dialect's own table is installed on a shell that does not exist at
// that point. The order is what makes it possible at all — this shell refuses
// an `--emulate` that another option word came before.
func (sh *Shell) lettersAreBorrowed(inv *invocation) bool {
	mode := inv.emulation
	if !inv.emulating {
		// The mode argv[0] names, which borrows the letters as `--emulate`
		// does: measured 2026-10-02 on zsh 5.9.2, a link named `sh` given
		// `-fc 'print $-'` writes `f`, the noglob letter (#5336).
		mode = inv.namedEmulation
	}
	return mode != "" &&
		spelt(sh.Semantics.StartupFileOptions.LettersBorrowedUnderEmulation, mode)
}

// speltHere is spelt with the borrowed-letter rule applied: a one-letter
// spelling is not this shell's while another shell's letter set is in force,
// and a long spelling always is.
func (sh *Shell) speltHere(list, spelling string, borrowed bool) bool {
	if borrowed && len(spelling) == 2 && spelling[0] == '-' {
		return false
	}
	return spelt(list, spelling)
}

// spelt reports whether a whitespace-separated list of option spellings holds
// this one. The lists are two or three words long, so they are read on demand
// rather than split once and kept — the vector is a value a caller may still
// be editing, and a cache of it would be a second answer to the same question.
func spelt(list, spelling string) bool {
	return slices.Contains(strings.Fields(list), spelling)
}

// startupOption applies a startup-file option this dialect spells `spelling`,
// reporting whether it was one at all and what arguments are left.
//
// The spellings are the dialect's rather than this front end's, which is the
// whole reason they are data: `-f` is "read no startup files" in zsh and "turn
// globbing off" in every other shell in the panel, so a front end with an
// opinion about the letter would have to hold both. A dialect that names none
// of them — dash and ksh93 name none — is a shell whose startup files cannot
// be skipped, which is measured and is what those two do.
func (sh *Shell) startupOption(
	spelling string,
	args []string,
	inv *invocation,
) (rest []string, matched bool, err error) {
	o := sh.Semantics.StartupFileOptions
	borrowed := sh.lettersAreBorrowed(inv)
	switch {
	case spelt(o.Login, spelling):
		inv.startup.login = true
	case sh.speltHere(o.SuppressAll, spelling, borrowed):
		inv.startup.none = true
	case sh.speltHere(o.SuppressSystem, spelling, borrowed):
		inv.startup.noSystem = true
	case spelt(o.SuppressLogin, spelling):
		inv.startup.noLogin = true
	case spelt(o.SuppressInteractive, spelling):
		inv.startup.noInteractive = true
	case spelt(o.NameInteractive, spelling):
		// The file is the next word. Refused rather than ignored when there
		// is none: an invocation that named a startup file and did not say
		// which is not one a shell can guess at, and every other option here
		// that takes an argument is refused the same way.
		if len(args) < 1 {
			return nil, true, &missingArgumentError{text: sh.Diagnostics.MissingOptionArgument(spelling)}
		}
		inv.startup.file = args[0]
		return args[1:], true, nil
	default:
		return args, false, nil
	}
	return args, true, nil
}

// emulationOption reads `--emulate MODE`, reporting whether the word was one
// at all and what arguments are left.
//
// Beside startupOption rather than folded into it because the two differ in
// every part but the shape: this one is refused for its *position*, its
// missing-argument sentence and status are the dialect's rather than this
// front end's, and what it records is applied by a builtin once a runner
// exists. See Semantics.EmulationOption for the measurements.
//
// The next word is taken unconditionally, which is measured and is the point:
// `zsh --emulate -- sh` reads `--` as the mode and then fails to open `sh`,
// and `zsh --emulate -c 'echo ran'` reads `-c` as the mode and then fails to
// open `echo ran`. A front end that claimed either word back would be
// answering a command line real zsh does not.
func (sh *Shell) emulationOption(
	spelling string,
	args []string,
	inv *invocation,
) (rest []string, matched bool, err error) {
	e := sh.Semantics.EmulationOption
	if e.Spellings == "" || !spelt(e.Spellings, spelling) {
		return args, false, nil
	}
	if inv.sawOption && e.OutOfOrder != "" {
		return nil, true, &emulationRefusalError{
			text:   interp.Wording(e.OutOfOrder, e.OutOfOrder, spelling),
			status: e.Status,
		}
	}
	if len(args) < 1 {
		return nil, true, &emulationRefusalError{
			text:   interp.Wording(e.MissingArgument, e.MissingArgument, spelling),
			status: e.Status,
		}
	}
	// Last one wins, which is measured: `--emulate ksh --emulate sh` starts
	// under sh. Nothing is applied here — the mode is a word until a runner
	// exists for the builtin to be asked for.
	inv.emulation, inv.emulating = args[0], true
	return args[1:], true, nil
}

// emulationRefusalError is an emulation option this front end placed and then
// refused on the dialect's own terms.
//
// Its own type for the reason optionError is one, plus a second: the *status*
// is the dialect's and this front end's usage status is not it. zsh answers 1
// to both of its refusals where a word this front end could not place is 2,
// so returning a plain error would have exited the wrong number while
// printing the right sentence — the shape #483 records one level up.
// verbatimRefusalError is an invocation word answered with a line of the
// dialect's own and nothing around it: no shell name in front and no usage
// block under it. See Diagnostics.InvocationPosixWordWritesTheOptionString.
type verbatimRefusalError struct {
	text   string
	status int
}

func (e *verbatimRefusalError) Error() string { return e.text }

type emulationRefusalError struct {
	text   string
	status int
}

func (e *emulationRefusalError) Error() string { return e.text }

// input reads the whole argument vector: the options, then the operands.
//
// It fills in the Shell it is called on as well as returning the source,
// because reading an invocation can *change* the shell it is being read for: `--policy` installs a gate and
// `--audit` a sink, and both have to be in place before the operands are
// read, since a script operand is opened through the gate. The closer is the
// audit file when the invocation named one — returned rather than deferred
// here, because a binary's main ends with os.Exit.
func (sh *Shell) input(argv []string) (source, io.Closer, error) {
	args := argv
	if len(args) > 0 {
		args = args[1:]
	}
	// The mode argv[0] names, which the option words and the operand's
	// search both need before the emulation itself is applied — see
	// Shell.lettersAreBorrowed and Shell.searchesForTheScript.
	rest, inv, err := sh.options(args, EmulationNamed(argv, sh.Semantics.EmulationOption))
	if err != nil {
		return source{}, nil, err
	}
	if inv.version || inv.help {
		// Nothing after it is read and nothing before it runs, so no gate is
		// installed either: the route the rest of the vector would have
		// chosen is never decided.
		return source{version: inv.version, help: inv.help}, nil, nil
	}
	if inv.acpPrompt != "" && !inv.acpConnect {
		// Refused rather than ignored: without an agent to send it to, the
		// line would otherwise go on to run a shell — reading standard input
		// as a script where somebody meant it as a prompt.
		return source{}, nil, fmt.Errorf("--acp-prompt is only read with --acp-connect")
	}
	closer, err := sh.installSandbox(inv)
	if err != nil {
		return source{}, nil, err
	}
	if inv.acpConnect {
		// The words after the flag are the agent's command, not a shell
		// invocation, so nothing here reads them as operands. The gate is
		// already installed, which is the point: a policy governs what the
		// agent asks this shell to do exactly as it governs a script.
		return source{
			acpConnect: true, acpArgv: inv.acpArgv,
			acpAllow: inv.acpAllow, acpAuth: inv.acpAuth, acpPrompt: inv.acpPrompt,
		}, closer, nil
	}
	if inv.acp {
		// After the gate and before the operands, which is the whole of why
		// it is here: a policy on the same line governs every session the
		// client opens. There are no operands to read — a session's directory
		// and its program both arrive as messages — so any word left over is
		// somebody expecting something to run, and is refused rather than
		// dropped.
		if len(rest) > 0 {
			if closer != nil {
				_ = closer.Close()
			}
			return source{}, nil, fmt.Errorf("--acp takes no operands: %v", rest)
		}
		return source{acp: true}, closer, nil
	}
	if inv.mcp {
		// The same place and the same rule: after the gate, before the
		// operands, and any word left over is somebody expecting something to
		// run. A tool call names its own command and its own directory, so
		// there is nothing on the line for the protocol to read.
		if len(rest) > 0 {
			if closer != nil {
				_ = closer.Close()
			}
			return source{}, nil, fmt.Errorf("--mcp takes no operands: %v", rest)
		}
		return source{mcp: true}, closer, nil
	}
	in, err := sh.operands(rest, inv)
	if err != nil {
		if closer != nil {
			_ = closer.Close()
		}
		return source{}, nil, err
	}
	return in, closer, nil
}

// options reads the words before the first operand, and returns the operands
// with what the options said about them.
//
// Hand-parsed rather than with the flag package, because a shell's
// conventions are not Go's: options stop at the first operand, `-c` says the
// first operand is a command string rather than a path, a `+` turns an option
// off, and the words after a command string must not be claimed as more
// flags.
//
// Separate from input so that the two halves happen in that order and with
// something between them. There is exactly one thing between them — the
// boundary the options may have asked for — and it has to be installed before
// an operand is read rather than at each of the places an operand is read,
// which is the shape of #472 one level up.
func (sh *Shell) options(args []string, namedEmulation string) ([]string, invocation, error) {
	inv := invocation{namedEmulation: namedEmulation}
	for len(args) > 0 {
		a := args[0]
		switch {
		case a == "--", a == "-":
			// Both end the options. A lone `-` does not mean "read standard
			// input": every shell in the panel treats `sh - a b` as running
			// the script `a`, and only a `-` with nothing after it falls
			// through to standard input.
			return args[1:], inv, nil
		case len(a) >= 2 && (a[0] == '-' || a[0] == '+'):
			rest, err := sh.optionWord(a, args[1:], &inv)
			if err != nil {
				return nil, inv, err
			}
			if inv.version {
				return nil, inv, nil
			}
			if inv.endOptions {
				// A letter in that word said the reading stops here. The
				// word itself was read whole first, which is why this is
				// after optionWord rather than inside it.
				return rest, inv, nil
			}
			args = rest
		default:
			return args, inv, nil
		}
	}
	return nil, inv, nil
}

// optionWord reads one word of options — a single letter, a bundle, either
// sign — recording what it finds on inv. It returns the arguments still to
// read.
//
// No letter ends the option loop. `-c` in particular does not: it records
// that the command string is coming and reading continues, because the panel
// is unanimous that `sh -c -x cmd` sets xtrace and runs `cmd`, and that
// `sh -c -- cmd` runs `cmd` too. What ends the loop is an operand.
//
// The letters this front end owns are the ones that say where the script
// comes from — `c`, `i`, `s` — plus whichever the dialect spends on its
// startup files, and they bundle with the rest: `sh -ec cmd` is unanimous
// across the panel. Every other letter is a `set` option and stays text here;
// whether the shell has it is the dialect's question, answered by the same
// machinery `set` uses once the runner exists.
func (sh *Shell) optionWord(a string, args []string, inv *invocation) (rest []string, err error) {
	on := a[0] == '-'
	body := a[1:]
	// A double-dash word is a whole spelling and never a bundle, so it is
	// matched before the letters are read — `--` itself never reaches here,
	// having ended the options one level up.
	//
	// One this dialect does not name is refused rather than read as letters,
	// which is measured and unanimous: every shell in the panel refuses an
	// unknown long option outright. Reading it as a bundle is not merely a
	// worse diagnostic — the letters of `--rcfile` include a `c`, so a shell
	// without that option would have taken the *next word* as a command
	// string and run it.
	// The emulation option before everything, including the bookkeeping
	// below, because its whole rule is about what came before it: any other
	// option word makes it a refusal, so the word that grants it must be the
	// one word that does not count as one. Measured — `zsh -x --emulate sh`
	// and `zsh -o xtrace --emulate sh` are both `--emulate: must precede
	// other options` at 1, while `zsh --emulate ksh --emulate sh` is granted
	// and the last one wins. See Semantics.EmulationOption.
	if rest, matched, emuErr := sh.emulationOption(a, args, inv); matched {
		return rest, emuErr
	}
	inv.sawOption = true
	if strings.HasPrefix(a, "--") {
		return sh.longOptionWord(a, inv, args, on)
	}
	letters := ""
	flush := func() {
		if letters != "" {
			inv.opts = append(inv.opts, optionSpec{spec: letters, on: on})
			letters = ""
		}
	}
	for k := 0; k < len(body); k++ {
		switch ch := body[k]; {
		case ch == 'c':
			// The command string comes from the first *operand*, and this
			// letter only records that it is coming. The rest of the word is
			// more option letters, not the string: no shell in the panel
			// accepts an attached `-c<string>` — bash reads the tail as
			// letters and refuses the space in `-cecho hi`, and dash, ksh93
			// and zsh each refuse it in their own words. So `sh -ce cmd` and
			// `sh -ec cmd` are the same invocation, and both are errexit
			// plus a command string, which is what all four do.
			//
			// Both signs, and that is measured rather than assumed: all four
			// run the command for `sh +c cmd`. Reading `+c` as a set letter
			// instead opened the command string as a script file.
			inv.sawC = true
			// Which sign it was written with, for the one shell that
			// reads a plus-signed command string as its own `$0`.
			inv.plusC = !on
		case ch == 'i' && on:
			inv.interactive, inv.interactiveWritten = true, true
		case ch == 'i' && sh.Semantics.PlusSignedInteractiveLetterStillPrompts != interp.Unspecified:
			// The plus spelling, which was the half missing from the letter
			// above: this front end read only the minus and let `+i` fall
			// through to the runner as a `set` letter, where ksh93 answered
			// `+i: unknown option`, bash printed its whole usage, dash said
			// `+i is not implemented yet` and zsh gave the letter away to
			// another option — four dialects refusing or mistaking a letter
			// every shell in the panel takes (#3221).
			//
			// Which way it is taken is the dialect's, because one column
			// does not read the sign — see
			// Semantics.PlusSignedInteractiveLetterStillPrompts. Written as
			// the same pair the minus writes for the same reason the `-o`
			// name is: the letter and the name are one last-wins sequence,
			// so `-i +i` is not interactive where the sign is read, and
			// `+i -i` is interactive everywhere.
			inv.interactive, inv.interactiveWritten =
				sh.Semantics.PlusSignedInteractiveLetterStillPrompts == interp.Yes, true
		case sh.Semantics.EndOfOptionsInvocationLetter != "" &&
			string(ch) == sh.Semantics.EndOfOptionsInvocationLetter:
			// The letter that ends the option reading at the end of this
			// word, which one dialect has and no other does. Both signs
			// carry it and nothing else about it is a sign's question, so
			// `on` is not read. See Semantics.EndOfOptionsInvocationLetter.
			inv.endOptions = true
		case spelt(sh.Semantics.StringCatalogOption.PortableObjectSpellings, "-"+string(ch)):
			inv.stringCatalogPortable = true
		case spelt(sh.Semantics.StringCatalogOption.Spellings, "-"+string(ch)):
			// A letter spelling of the same option. The sign is not read,
			// which is measured rather than assumed: `+D` lists the strings
			// exactly as `-D` does.
			inv.stringCatalog = true
		case ch == 's' && on:
			inv.fromStdin = true
		case on && sh.namesStartupOption("-"+string(ch), sh.lettersAreBorrowed(inv)):
			// A startup-file option written as one letter, which bundles
			// like any other: `zsh -if` is `-i` and `-f`. Only the minus
			// spelling — no shell in the panel gives `+f` a meaning, and a
			// plus-signed letter here is a set option's the way it always
			// was.
			//
			// Handled before the default arm so the letter never reaches the
			// runner as a set option. It is the same letter POSIX gives to
			// globbing, and one dialect spends it on this instead.
			if args, _, err = sh.startupOption("-"+string(ch), args, inv); err != nil {
				return nil, err
			}
		case sh.Semantics.ShellOptionInvocationLetter != "" &&
			string(ch) == sh.Semantics.ShellOptionInvocationLetter:
			// The letter that reaches the dialect's *second* option
			// namespace, whose name is the next word — bash's `-O`, and
			// bash's alone. See Semantics.ShellOptionInvocationLetter.
			//
			// The word is taken wherever the letter sits in the bundle and
			// the rest of the bundle goes on being read, which is measured
			// and is not how `-o` behaves in two of the columns: `bash -Ox
			// checkhash -c cmd` is xtrace plus `checkhash`, and so is `bash
			// -xO checkhash -c cmd`. Nothing attaches — `bash -Ocheckhash`
			// takes the *next* word too, and reads `checkhash` as more
			// letters.
			//
			// Whatever the word looks like, including a word that is itself
			// an option: `bash -O -c 'echo hi'` refuses `-c` as an option
			// name and runs nothing.
			flush()
			if len(args) == 0 {
				// The letter with nothing behind it lists the namespace, at
				// status 0, and the shell goes on to run what it was given.
				inv.opts = append(inv.opts, optionSpec{shellListing: true, on: on})
				continue
			}
			inv.opts = append(inv.opts, optionSpec{spec: args[0], shell: true, on: on})
			args = args[1:]
		case ch == 'o':
			// The long spelling, whose name is the next word — read at the
			// end of a bundle exactly as `set` reads it, so `sh -euo
			// pipefail script` works the way the line at the top of so many
			// scripts does.
			//
			// Elsewhere in a word it used to be refused outright, on the
			// grounds that the panel splits over `-oNAME` and the core takes
			// neither side. It does split, and the dialect answers it:
			// Semantics.SetOLetterAttachesItsName, measured on this route as
			// well as on the builtin's. ksh93 and zsh read the rest of the
			// word as the name, so `ksh -oerrexit -c cmd` is errexit and a
			// command string; the other five give `-o` the **next word**
			// regardless and read the rest as more letters, so the same line
			// refuses `-c` as an option name. The core still answers neither
			// and still refuses the word.
			rest := body[k+1:]
			if rest != "" {
				switch sh.Semantics.SetOLetterAttachesItsName {
				case interp.Yes:
					flush()
					inv.opts = append(inv.opts, optionSpec{spec: rest, isName: true, on: on})
					sh.noteNamedOption(inv, rest, on)
					return args, nil
				case interp.Unspecified:
					return nil, fmt.Errorf("unknown option %q", a)
				}
			}
			flush()
			if len(args) < 1 {
				// With no name at all three of the four print the option
				// table and read on, and zsh refuses with "string expected
				// after -o" — so it is the dialect's, and the refusal is
				// what a dialect that has not answered gets. Whatever was
				// welded behind the `o` is still more letters, read next.
				// See Semantics.InvocationBareOListsTheOptions.
				if sh.Semantics.InvocationBareOListsTheOptions == interp.Yes {
					inv.opts = append(inv.opts, optionSpec{listing: true, on: on})
					continue
				}
				return nil, &missingArgumentError{text: sh.Diagnostics.MissingOptionArgument(a)}
			}
			inv.opts = append(inv.opts, optionSpec{spec: args[0], isName: true, on: on})
			// Read here as well as carried, because *where* it was written
			// decides it: the name and the `-i` letter are one last-wins
			// sequence, and the option list alone has lost the letter's place
			// in it. See invocation.interactive.
			sh.noteNamedOption(inv, args[0], on)
			args = args[1:]
			// Whatever was welded behind the `o` is more option letters, and
			// the loop reads them next. They land in a spec of their own,
			// after the name's, because that is the order the shells apply
			// them in.
		default:
			// A set option's letter, ours to carry and the dialect's to
			// judge. An unknown one is refused before anything runs, just
			// not here: the front end has no option table of its own, so
			// `sh -Q` is refused by the runner the way `set -Q` would be.
			letters += string(ch)
		}
	}
	flush()
	return args, nil
}

// longOptionWord reads one double-dash invocation word for optionWord.
func (sh *Shell) longOptionWord(a string, inv *invocation, args []string, on bool) ([]string, error) {
	// The version option first, because it answers rather than records:
	// nothing after it is read, so there is no interaction with the rest
	// for an order to decide. A dialect that names no spelling — dash
	// names none — falls through to the refusal below, which is what
	// dash does with the word.
	if spelt(sh.Semantics.VersionOption.Spellings, a) {
		inv.version = true
		return nil, nil
	}
	// And the option that asks the shell to describe itself, recorded
	// and not answered: the reading goes on, so a refused word behind it
	// still wins. Before the startup-file options for the reason the
	// version is — a dialect naming the same spelling for something of
	// its own would be a collision to notice rather than to arbitrate,
	// and none does.
	if spelt(sh.Semantics.HelpOption.Spellings, a) {
		inv.help = true
		return args, nil
	}
	// And the option that asks for the program written back, recorded
	// the same way and for the same reason: the reading goes on, so a
	// refused word behind it still wins, and which route was named is
	// not known until the operands have been read.
	if spelt(sh.Semantics.ScriptListingOption.Spellings, a) {
		inv.scriptListing = true
		return args, nil
	}
	// And the options that ask for the strings the program marked for
	// translation. Both are recorded rather than answered, for help's
	// reason: the reading goes on, so a refused word behind either still
	// wins. The portable form is asked first because it wins where both
	// were written, which is measured and is true in either order.
	if spelt(sh.Semantics.StringCatalogOption.PortableObjectSpellings, a) {
		inv.stringCatalogPortable = true
		return args, nil
	}
	if spelt(sh.Semantics.StringCatalogOption.Spellings, a) {
		inv.stringCatalog = true
		return args, nil
	}
	rest, matched, optErr := sh.startupOption(a, args, inv)
	if matched {
		return rest, optErr
	}
	// The two this front end has that no shell does. Last, so that a
	// dialect naming either spelling for something of its own would win
	// it — none does — and before the refusal, because the whole point
	// of them being here is that they reach every binary.
	if rest, matched, optErr = sandboxOption(a, args, inv); matched {
		return rest, optErr
	}
	if rest, matched, optErr = acpOption(a, args, inv); matched {
		return rest, optErr
	}
	if rest, matched, optErr = mcpOption(a, args, inv); matched {
		return rest, optErr
	}
	if rest, matched, optErr = connectOption(a, args, inv); matched {
		return rest, optErr
	}
	// A dialect where every `set -o` name is also a `--name` invocation
	// word, which is a whole second spelling for the option namespace
	// rather than a table of long options to match against. Last of the
	// long spellings, so that the ones above — `--version`, the startup
	// files, ours — keep the words they already own: ksh93's own roster
	// has no name any of them spell, so nothing is shadowed.
	//
	// Which option a word asks for is the runner's to read and not this
	// front end's: the roster, the `no` fallback and the `=value` are
	// all the dialect's, and this front end has no option table at all.
	// So the word travels whole, the way a `-o` name does.
	if name := a[2:]; on && slices.Contains(strings.Fields(sh.Semantics.LongOptionsNamingSetOptions), name) {
		// One of the few `--name` words a dialect takes for a `set -o`
		// name without taking the whole spelling — bash's `--posix`.
		// See Semantics.LongOptionsNamingSetOptions.
		inv.opts = append(inv.opts, optionSpec{spec: name, isName: true, on: true})
		sh.noteNamedOption(inv, name, true)
		return args, nil
	}
	if text := sh.Diagnostics.InvocationPosixWordWritesTheOptionString; text != "" &&
		len(a) > 2 && strings.HasPrefix("posix", a[2:]) { //nolint:gocritic // an abbreviation of "posix"
		// The one name that shell answers with its option string rather
		// than with a refusal. See the field.
		return nil, &verbatimRefusalError{text: text, status: usageStatus}
	}
	if sh.Semantics.LongOptionNamesASetOption == interp.Yes {
		inv.opts = append(inv.opts,
			optionSpec{spec: a[2:], isName: true, long: true, on: on})
		sh.noteNamedOption(inv, a[2:], on)
		return args, nil
	}
	// A word this front end could not place, and the last thing that can
	// happen to one. Carried as its own type so that the one place which
	// knows the invocation went wrong can still say the dialect's own
	// sentence about it, the way a script operand that would not open
	// already does. See optionError and Diagnostics.InvocationBadLongOption.
	return nil, &optionError{word: a}
}

// reportScriptError writes the diagnostic a script operand that would not run
// draws, and returns the status to exit with.
//
// One helper for both routes it is reached by — the front end's own refusal
// and the one carried past the option words — because the two are the same
// report, and a name rule written at one of them would have been missing from
// the other.
//
// Which name stands in front of it is the dialect's: three of the four name
// themselves whatever happened, since nothing has been read and there is no
// `$0` yet, and bash names the operand once it has the file *open* — see
// Diagnostics.ScriptOperandNamedByItselfOnceOpened.
func (sh *Shell) reportScriptError(se *scriptError) int {
	name := sh.Name
	if sh.Diagnostics.ScriptOperandNamesItself(se.err) {
		name = se.path
	}
	sh.errf("%s", sh.Diagnostics.ScriptDiagnostic(name, se.path, se.err))
	return sh.Diagnostics.ScriptStatus(se.err)
}

// missingArgumentError is an option word that takes an argument and was the
// last word of the invocation, carried as its own type so that the status it
// exits with can be the dialect's. text is the dialect's sentence, with no
// name in front of it.
type missingArgumentError struct{ text string }

func (e *missingArgumentError) Error() string { return e.text }

// scriptError is a script operand the shell could not read, carried as its own
// type so that the one place which knows an invocation went wrong can still
// tell *which* way it went wrong.
//
// The path travels beside the error because a diagnostic names the operand as
// it was written, and Go's own message would name it a second time in its own
// words — "open nosuch.sh: no such file or directory" reads like a Go program
// and not like a shell.
type scriptError struct {
	path string
	err  error
}

func (e *scriptError) Error() string { return e.err.Error() }
func (e *scriptError) Unwrap() error { return e.err }

// optionError is an option word this front end could not place, carried as
// its own type for the reason scriptError is: what a shell *says* about it is
// the dialect's, and the sentence differs per shell in every part — the verb,
// whether the word appears at all, and whether the shell's usage block
// follows.
//
// Its own Error is what a dialect naming no sentence still writes, which is
// the core: `unknown option "--badopt"`, the wording this front end had for
// every shell before the dialects were asked (#2298).
type optionError struct{ word string }

func (e *optionError) Error() string { return fmt.Sprintf("unknown option %q", e.word) }

// operands handles what is left once the options are gone: the command string
// for `-c`, a script path, or nothing at all, which means standard input.
//
// Choosing the route is route's; carrying `-i` past it is this function's, in
// one place and after the fact rather than at each of the four returns.
// Deciding it per route is how it came to be decided in exactly one of them —
// `sh -i script.sh` ran the script with `-i` dropped on the floor, because
// the only branch that consulted the flag was the one with nothing to run
// (#472). A fifth route added below would inherit the answer rather than have
// to remember it.
func (sh *Shell) operands(args []string, inv invocation) (source, error) {
	in, err := sh.route(args, inv)
	if err != nil {
		return source{}, err
	}
	// The one name a route can be *given* rather than decide. Applied here,
	// once, above every route, because the question it asks is the same on
	// all of them — did this invocation name a `$0`? — and the answer is
	// read off the name the route settled on. See Shell.inheritedZeroName.
	in.name = sh.inheritedZeroName(in.name)
	// Either half makes the shell interactive: the invocation says so
	// outright on every route — by the `-i` letter or by the dialect's own
	// `-o` name — and a prompt is interactive whether or not anything was
	// written. Measured, all four shells agree on both.
	in.interactive = (inv.interactiveWritten && inv.interactive) || in.prompt
	if in.interactive && !in.prompt && in.invocationRoute() == interp.RouteCommandString &&
		in.diag().InteractiveCommandStringIsLocatedAsAPrompt {
		// See Diagnostics.InteractiveCommandStringIsLocatedAsAPrompt. On a
		// table of this source's own, never through the one it was handed.
		located := *in.diag()
		located.LocateCommandStringAsAPrompt()
		in.dg = &located
	}
	if in.interactive && !in.prompt && in.invocationRoute() == interp.RouteScriptFile &&
		in.diag().InteractiveScriptIsLocatedAsAPrompt {
		// See Diagnostics.InteractiveScriptIsLocatedAsAPrompt, and the
		// numbering it goes with in runInput.
		located := in.diag().Clone()
		located.LocateScriptAsAPrompt(&sh.Diagnostics)
		in.dg = located
	}
	// `-s` as written, carried here for the same reason and in the same
	// place: it survives a route that overrode it, and `sh -s -c cmd` shows
	// `s` in `$-` in all four shells while running the command string.
	in.stdinOption = inv.fromStdin
	// And what the invocation said about its startup files, carried past the
	// route for the reason `-i` is: every route reads at least one of them,
	// so deciding it per route is how one of them would come to be forgotten.
	in.startup = inv.startup
	// And the emulation, for the same reason again: it is applied against a
	// runner, and which route built that runner does not change the mode.
	in.emulation, in.emulating = inv.emulation, inv.emulating
	// Whether the program is to be written back rather than run, which is the
	// one invocation fact here that a *route* can overrule. Measured on bash
	// 5.3.20: `--pretty-print -c 'echo hi'` writes `hi`, so a command string
	// wins outright; a prompt has nothing to list yet and is left alone.
	in.scriptListing = inv.scriptListing && !in.prompt && in.input != commandStringLabel
	// And whether the invocation asked for the strings the program marked
	// for translation rather than a run of it. Every route answers it — a
	// command string does not win over these, measured — so only a prompt is
	// left out, which has nothing to list until somebody has typed it.
	in.stringCatalog = inv.stringCatalog && !in.prompt
	in.stringCatalogPortable = inv.stringCatalogPortable && !in.prompt
	return in, nil
}

// noteNamedOption records what a `-o <name>` just said about being
// interactive, or about looking for the script along PATH, where the dialect
// has a name for either. Both are decided before a runner exists — the one
// picks the route and the other finds the program — so the option list,
// which is applied to a runner, is too late for them.
//
// The name is matched rather than resolved, because this front end has no
// option table: which spellings mean this is the dialect's to declare, and
// both senses are declared so that the `no`-prefixed spelling one namespace
// carries does not have to be reconstructed here. The sign composes with the
// sense, which is measured — on zsh 5.9.2 with a program on a pipe, `-o
// interactive` and `+o nointeractive` each draw a prompt and `+o interactive`
// and `-o nointeractive` each draw none, all four at status 0.
//
// A dialect that declares neither reaches nothing here, which is bash 5.3.20
// and BusyBox ash 1.37.0: both refuse the name outright, so a front end acting
// on the spelling alone would act on a word those shells never grant.
func (sh *Shell) noteNamedOption(inv *invocation, name string, on bool) {
	if sh.Semantics.OptionNamesFoldCaseAndUnderscores {
		name = strings.ReplaceAll(strings.ToLower(name), "_", "")
	}
	switch {
	case sh.Semantics.ScriptSearchOptionName != "" && name == sh.Semantics.ScriptSearchOptionName:
		inv.scriptSearch, inv.scriptSearchWritten = on, true
	case sh.Semantics.ScriptSearchOptionName != "" && name == "no"+sh.Semantics.ScriptSearchOptionName:
		inv.scriptSearch, inv.scriptSearchWritten = !on, true
	case sh.Semantics.InteractiveOptionName != "" && name == sh.Semantics.InteractiveOptionName:
		inv.interactive, inv.interactiveWritten = on, true
	case sh.Semantics.NonInteractiveOptionName != "" && name == sh.Semantics.NonInteractiveOptionName:
		inv.interactive, inv.interactiveWritten = !on, true
	}
}

// invocationPrompts decides the standard-input route: a prompt, or the program
// on the descriptor.
//
// The invocation wins where it said anything, and the descriptor answers where
// it did not. That order is the whole of #3195: the option namespace already
// set the *state* — `$-` gained `i`, `[[ -o interactive ]]` was true and `set
// -o` listed the row on — while this decision was taken from the letter loop
// alone, before the invocation's `-o` options had reached the runner. So the
// two spellings of one request parted company here and nowhere else, and the
// shell reported itself interactive and drew no prompt.
//
// Both directions, which is what makes it the invocation's word rather than a
// second way to say `-i`: `zsh -f +o interactive` on a terminal draws no
// prompt, measured through a pseudo-terminal.
func (sh *Shell) invocationPrompts(inv invocation) bool {
	if inv.interactiveWritten {
		if inv.interactive && sh.stdinIsReadAsAScript() {
			return false
		}
		return inv.interactive
	}
	return sh.interactively(false)
}

// stdinIsReadAsAScript reports whether an interactive shell reads its standard
// input as a script rather than at a prompt: in the dialect that does, when the
// descriptor is one it can rewind and is not a terminal. See
// interp.Semantics.InteractiveRewindableStdinIsAScript.
//
// Seek is the question because it is the property: a regular file and
// `/dev/null` answer it, and a pipe, a FIFO and a socket refuse it. The
// terminal is asked first because some systems let a terminal answer it too,
// and a terminal is a person.
func (sh *Shell) stdinIsReadAsAScript() bool {
	if sh.Semantics.InteractiveRewindableStdinIsAScript != interp.Yes {
		return false
	}
	f := sh.stdinFile()
	if f == nil && sh.Stdin == nil {
		f = os.Stdin
	}
	if f == nil || repl.IsTerminal(f) {
		return false
	}
	_, err := f.Seek(0, io.SeekCurrent)
	return err == nil
}

// route is operands without the part that is the same for every route: which
// of the four the invocation named, and what the shell is to run.
func (sh *Shell) route(args []string, inv invocation) (source, error) {
	if inv.sawC {
		// `-c` wins over both of the other routes, which is measured rather
		// than a precedence invented here: all four shells run the command
		// for `sh -cs cmd` and for `sh -ci cmd` — neither reading standard
		// input nor prompting — and take the string from the first operand.
		if len(args) == 0 {
			// Carried rather than returned, for the reason a script operand
			// that will not open is: every shell in the panel judges the
			// option words first. Measured 2026-10-03 — `-cq` names the
			// letter in bash 5.3.20, zsh 5.9.2, ksh93u+ and dash alike, and
			// `-c -o nosuch` names the option, where ours complained that
			// the command string was missing. And `bash -co` writes the
			// option table before it says so, which only applying the
			// options first can reproduce.
			return source{
				missingCommand: true,
				name:           sh.Name, dg: sh.diagnosticsFor(shellDiagnostics),
				opts: inv.opts,
			}, nil
		}
		if inv.fromStdin && len(args) > 1 {
			// The operand question, and the standard-input half below is
			// answered inside it for the same invocation.
			// Both routes were named, and there is an operand for them to
			// disagree about. Which route the *program* comes from is
			// settled above and is unanimous; which route's rule names the
			// operands is not. With no operand past the command string the
			// two rules name the same nothing, so the question is not
			// raised and every dialect runs it.
			return sh.commandWithStdinOption(args[0], args[1:], inv)
		}
		s := commandSource(sh, args[0], args[1:])
		s.thenStdin = inv.fromStdin && sh.Semantics.StdinOptionSurvivesTheCommandString
		if inv.plusC && sh.Semantics.PlusSignedCommandStringIsDollarZero {
			// The plus spelling keeps `$0` for the command string, so no
			// operand is named by it and every one is a parameter. Applied
			// after commandSource rather than instead of it: everything
			// else about the route — the `-c` label in a location, the
			// dialect's diagnostics — is the same invocation.
			s.name, s.params = args[0], args[1:]
		}
		s.opts = inv.opts
		return s, nil
	}
	if inv.fromStdin || len(args) == 0 {
		// Standard input, and standard input from a terminal is a person:
		// all four prompt for `sh -s` there and read a script for `echo x |
		// sh -s`. Reading it as a script either way meant waiting for an
		// end-of-file nobody was going to type, which does not look like a
		// shell waiting for a decision — it looks like a hang.
		//
		// With `-s` every operand is a parameter and none of them is `$0`,
		// at a prompt as much as in a script: all four answer `sh -s one
		// two` with `$1` set. Without it there are no operands at all.
		if sh.invocationPrompts(inv) {
			// Nothing to run and someone at a keyboard. Asked before
			// reading, not after: reading standard input from a terminal
			// waits for an end-of-file that a person has not typed yet.
			return source{
				prompt: true,
				name:   sh.Name,
				params: args,
				dg:     sh.diagnosticsFor(shellDiagnostics),
				opts:   inv.opts,
			}, nil
		}
		// Not read here. The program is on the same descriptor everything
		// else the script does reads from, so how much of it the shell takes
		// is a behavior rather than plumbing, and it is taken as the script
		// runs — see program and Semantics.StdinProgramReadSize. Reading
		// it all here is what handed `read x` end of input and then ran the
		// data line as a command.
		return source{
			onStdin: true,
			name:    sh.Name,
			params:  args,
			dg:      sh.diagnosticsFor(stdinDiagnostics),
			opts:    inv.opts,
		}, nil
	}
	path := args[0]
	// A slash-less operand is looked for along PATH in the dialects that do
	// that, exactly as a command word is: `bash ls` runs into `/bin/ls`. The
	// word that was typed stays `$0` and the path the search resolved is what
	// a diagnostic names — see Shell.scriptOnPath and the two names it
	// returns.
	read, zero, b, found := sh.scriptOnPath(path, sh.searchesForTheScript(inv))
	var err error
	if !found {
		// Through the gate: the program a shell was pointed at is an access
		// chosen by whoever invoked it, so a policy hiding a path hides it
		// from `sh /that/path` too — and an audit trail that recorded every
		// file a script opened and not the script itself was missing the
		// first one. The search above reads through the same gate, so a
		// candidate it took is already in hand.
		b, err = sh.readFile(read)
	}
	if err != nil {
		// Not a usage error. Every shell in the panel tells this apart from
		// being invoked wrongly, and three of the four tell the two ways it
		// fails apart from each other as well — so the error is wrapped
		// rather than returned bare, and the dialect words it and numbers it.
		//
		// Carried on the source rather than returned, because **every shell
		// in the panel judges its option words before it looks at the
		// operand behind them** and a returned error ends the invocation
		// here — which is before a runner exists, and so before any option
		// has been applied. Measured 2026-09-18 against a path that is not
		// there, with standard input on /dev/null: `-o nosuchoption
		// /nope/x.sh` names the option in bash 5.3.20, zsh 5.9.2, ksh93u+,
		// dash 0.5.12 and BusyBox ash 1.37.0 alike, and `-q /nope/x.sh`
		// names the letter in all five. Ours named the file, at 127, in
		// every one of them.
		//
		// Unanimous, so it is a rule and not an axis — there is nothing for
		// a dialect to disagree about. What it costs is resolving the
		// operand lazily: this front end applies a `set` option through the
		// machinery `set` uses, which needs a runner, and the runner is
		// built after the source has been resolved. See runInput for where
		// the carried error is raised instead (#3284).
		// Named after the *shell* and reported in the plain form, not the
		// script's: nothing has been read, so there is no `$0` and no line
		// of a script for a location to count against. Measured — `bash -o
		// nosuchname /nope/x.sh` is `bash: line 0: bash: nosuchname:
		// invalid option name`, word for word what the same option draws
		// with no operand at all.
		return source{ //nolint:nilerr // Carried on the source and raised in runInput; see above.
			scriptErr: &scriptError{path: read, err: err},
			name:      sh.Name, dg: sh.diagnosticsFor(shellDiagnostics),
			params: args[1:], opts: inv.opts,
		}, nil
	}
	if sh.Diagnostics.ScriptBinaryContent != "" &&
		sh.Semantics.BinaryContentIsNotRunAsAScript == interp.Yes &&
		interp.BinaryScriptContent(b) {
		// Read, and then declined: the file is not shell text. Carried as a
		// script error like every other refusal of the operand, so it is
		// numbered and named where they are — 126, and under the path the
		// search resolved, which is what the shell had open.
		return source{
			scriptErr: &scriptError{path: read, err: interp.ErrBinaryScript},
			name:      sh.Name, dg: sh.diagnosticsFor(shellDiagnostics),
			params: args[1:], opts: inv.opts,
		}, nil
	}
	// A shell running a script names the *script* in `$0` and in every
	// diagnostic, not itself, and reports in the script form — ksh93 also
	// changes how it names the line.
	return source{
		src: string(b), name: read, file: read, zero: zero,
		params: args[1:], dg: sh.diagnosticsFor(scriptDiagnostics), opts: inv.opts,
	}, nil
}

// searchesForTheScript is whether a slash-less script operand is looked for
// along PATH by the dialect's option: as the invocation wrote it, and where it
// wrote nothing, as the emulation the shell starts in has it. The mode is the
// `--emulate` word or argv[0]'s, whichever named one — see
// Semantics.ScriptSearchUnderEmulation.
func (sh *Shell) searchesForTheScript(inv invocation) bool {
	if inv.scriptSearchWritten {
		return inv.scriptSearch
	}
	mode := inv.emulation
	if !inv.emulating {
		mode = inv.namedEmulation
	}
	return mode != "" && spelt(sh.Semantics.ScriptSearchUnderEmulation, mode)
}

// scriptOnPath resolves a script operand, answering with the path to read and
// with the word `$0` should keep where the two differ.
//
// Only a slash-less operand is looked for, and only in a dialect that looks;
// everything else comes back as it was written, with no second name. See
// Semantics.ScriptOperandSearchedOnPath for the panel's row and for why the
// candidate has to be readable — a mode-000 file on PATH is passed over and
// the search goes on.
//
// **The current directory comes first** in every column that searches: with
// a file of the name both here and on PATH, `bash name`, `ksh name` and `zsh
// -o pathscript name` all run the one here, measured 2026-10-02. What counts
// as being here is where they part — see Semantics.ScriptSearchTakesTheFirstFile.
func (sh *Shell) scriptOnPath(operand string, optionSaysSearch bool) (read, zero string, body []byte, found bool) {
	if !sh.Semantics.ScriptOperandSearchedOnPath && !optionSaysSearch || strings.ContainsRune(operand, '/') {
		return operand, "", nil, false
	}
	if sh.Semantics.ScriptSearchTakesTheFirstFile {
		return sh.firstScriptFile(operand)
	}
	if _, err := sh.readFile(operand); !errors.Is(err, fs.ErrNotExist) {
		// Anything here at all, readable or not: bash 5.3.20 names a
		// directory here `Is a directory` and a mode-000 file here
		// `Permission denied`, both at 126, though PATH holds a script of
		// the name. Read again, and worded, by the caller.
		return operand, "", nil, false
	}
	list, _ := lookupEnv(sh.env(), "PATH")
	for _, dir := range filepath.SplitList(list) {
		if dir == "" {
			// An empty entry is the current directory, which is what every
			// PATH search in this tree already reads it as.
			dir = "."
		}
		candidate := filepath.Join(dir, operand)
		// Read rather than asked about, which is both the measured rule and
		// the one that keeps this inside the gate: a directory and a file
		// this shell may not read both fail the read and are passed over, and
		// the search ends at "no such file" rather than at either of them. A
		// policy that hides a candidate hides it here too, exactly as it does
		// for an operand spelled as a path.
		b, err := sh.readFile(candidate)
		if err != nil {
			continue
		}
		return candidate, operand, b, true
	}
	// Nothing on the list. Reported as the operand was written, and as a file
	// that is not there rather than as a search that failed — measured, `bash
	// nosuchname` is the same sentence `bash ./nosuchname` gets.
	return operand, "", nil, false
}

// firstScriptFile is the search that stops at the first entry of the name
// that is not a directory, here and then along PATH, and reads it or fails.
// See Semantics.ScriptSearchTakesTheFirstFile.
//
// A failure is reported as the operand was written: zsh 5.9.2 says `can't
// open input file: name` for a mode-000 file on PATH as it does for nothing
// anywhere, so the read of the operand below, which finds nothing or the
// same refusal here, words it.
func (sh *Shell) firstScriptFile(operand string) (read, zero string, body []byte, found bool) {
	list, _ := lookupEnv(sh.env(), "PATH")
	dirs := filepath.SplitList(list)
	candidates := make([]string, 0, 1+len(dirs))
	candidates = append(candidates, operand)
	for _, dir := range dirs {
		if dir == "" {
			dir = "."
		}
		candidates = append(candidates, filepath.Join(dir, operand))
	}
	for _, candidate := range candidates {
		b, err := sh.readFile(candidate)
		if err == nil {
			// The typed word as `$0` either way: for the file here it is the
			// path that was read as well.
			return candidate, operand, b, true
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.EISDIR) {
			continue
		}
		break
	}
	return operand, "", nil, false
}

// commandWithStdinOption is `-c` and `-s` together, where the two routes have
// different rules for naming operands and the panel is split 2-2 over which
// of them applies.
//
// The command string wins about where the program comes from — all four run
// it, and neither read standard input nor prompt — so the only question left
// is whether the first operand becomes `$0` or whether every operand is a
// positional parameter and `$0` stays the shell. See
// Semantics.StdinOptionNamesTheOperands, which is the whole of it: nothing
// else about the invocation changes.
func (sh *Shell) commandWithStdinOption(cmd string, operands []string, inv invocation) (source, error) {
	survives := sh.Semantics.StdinOptionSurvivesTheCommandString
	switch sh.Semantics.StdinOptionNamesTheOperands {
	case interp.Yes:
		// The standard-input rule: no operand is `$0`.
		s := commandSource(sh, cmd, nil)
		s.params, s.opts, s.thenStdin = operands, inv.opts, survives
		return s, nil
	case interp.No:
		s := commandSource(sh, cmd, operands)
		s.opts, s.thenStdin = inv.opts, survives
		return s, nil
	}
	// Refused rather than given one side's answer, the way an unanswered
	// axis is refused everywhere else. A usage error, because what could not
	// be understood is the argument vector.
	return source{}, errors.New(sh.unanswered("`-c` with `-s`, and which operand is $0"))
}

// unanswered is the refusal of an axis nothing answered, worded the way interp
// words the twenty-odd it refuses — the same sentence, and the same remedy
// appended where the binary supplied one.
//
// Spelled here as well as there because this is the one such refusal the front
// end makes on its own account: whether `-c` with `-s` names its operands is a
// question about the *invocation*, and there is no runner yet to ask.
func (sh *Shell) unanswered(what string) string {
	msg := what + ": the shells disagree here and no dialect was chosen"
	if sh.AxisRemedy != "" {
		msg += "; " + sh.AxisRemedy
	}
	return msg
}

// inputLabelFor is what a location calls a route, which is a label for `-c`
// alone: a script file is named by its path where the dialect names one, and
// standard input has nothing to be called.
func inputLabelFor(route interp.Route) string {
	if route == interp.RouteCommandString {
		return commandStringLabel
	}
	return ""
}

// commandSource is the source for `-c`, whose operands are named differently
// from every other route: the first is `$0` and only the rest are parameters,
// so `sh -c 'echo $0' name a` prints `name`. With no operands at all the shell
// keeps its own name and there are no parameters.
func commandSource(sh *Shell, src string, operands []string) source {
	in := source{
		src: src, name: sh.Name, input: commandStringLabel,
		wholeFirst: sh.Diagnostics.CommandStringParsedWhole,
		dg:         sh.diagnosticsFor(shellDiagnostics),
	}
	if len(operands) > 0 {
		in.name, in.params = operands[0], operands[1:]
	}
	return in
}

// run parses and executes src. input is what the front end calls where the
// script came from — "-c", or empty for a file or standard input — which one
// dialect names in a parse failure's location.
// newRunner builds the interpreter a shell runs in.
//
// Shared by the script path and the interactive one, which have to agree
// about every hook: an interactive shell that could not `exec`, or whose
// `umask` did nothing, would be a different shell from the one that runs the
// same lines from a file. It sets no positional parameters and builds for the
// command-string route; newRunnerAs is the one that takes both.
func (sh *Shell) newRunner(name string, dg *interp.Diagnostics) *interp.Runner {
	return sh.newRunnerAs(name, nil, dg, interp.RouteCommandString, "")
}

// newRunnerAs is newRunner for a shell started in an emulation — see
// interp.Runner.InvocationEmulation.
func (sh *Shell) newRunnerAs(
	name string,
	params []string,
	dg *interp.Diagnostics,
	route interp.Route,
	emulation string,
) *interp.Runner {
	// The runner's own copies of the vector and the semantics, because a
	// script moves both — `shopt -s extglob` is a field of the one and
	// `inherit_errexit` of the other — and the Shell they came from is the
	// one every later runner of this process is built from.
	dialect, semantics := sh.Dialect, sh.Semantics
	r := &interp.Runner{
		// The emulation the invocation named, which the dialect reads as it
		// registers. See interp.Runner.InvocationEmulation.
		InvocationEmulation: emulation,
		// Where the program came from. Three things read it: the status one
		// dialect gives a failed expansion, the fatality another gives a
		// readonly reassignment, and the route letters in `$-`.
		Route: route,
		// And what this front end calls that route, which the same dialect
		// writes into the location of a parse failure. The front end's to
		// say, and it is the same string the parse path hands
		// Diagnostics.ParseDiagnostic — carried on the runner so a body
		// parsed at *run* time can name the route a failure the front end
		// saw itself would have named. See Runner.InputName.
		InputName:   inputLabelFor(route),
		Dialect:     &dialect,
		Semantics:   &semantics,
		Diagnostics: dg.Clone(),
		Name:        name,
		// argv[0], which is a different fact from Name and is the one the
		// startup `$_` follows. withDefaults has already preferred the real
		// argv[0] over the configured fallback, so this is the word the
		// process was executed as wherever there was one.
		Invocation: sh.Name,
		// What to tell a person who has just met an axis nothing answered.
		// Carried rather than composed, here and in interp both: naming the
		// remedy means naming a flag and the shells it takes, and neither
		// package may name a shell.
		AxisRemedy: sh.AxisRemedy,
		// `$1` onward. A nil slice and an empty one mean the same thing to
		// the interpreter, so nothing distinguishes "no operands" from
		// "operands that were all consumed as the name".
		Params: params,
		// The process's environment, read here and not in interp: os.Environ
		// answers for the whole process, and a library Runner must take the
		// environment it is handed rather than reach for shared state. This
		// binary *is* the process, so the read is made once, where it is
		// visible — the same split as ReplaceProcess below.
		Env: sh.runnerEnv(),
		// Whether this shell has a terminal, which is the fact `set -m`
		// turns on and which no route is exempt from: measured on a
		// pseudo-terminal, every shell in the panel grants `set -m` inside a
		// plain `-c` string and refuses or declines it on a pipe. Read here
		// rather than at the two interactive call sites for that reason —
		// the question is about the process's descriptors and not about
		// whether anybody is typing, and asking it only where somebody was
		// gave every script with a terminal the answer for one without
		// (#1720).
		Terminal: sh.hasTerminal(),
		// The shell's own descriptor rather than the process's, for the
		// reason the other two are the caller's: a front end that reaches
		// past its Shell is not usable by anything embedding it, and its own
		// tests silently read the *test binary's* input instead. It matters
		// twice over on the standard-input route, where this descriptor is
		// also where the rest of the program is coming from.
		Stdin:      sh.Stdin,
		ChildStdin: sh.ChildStdin,
		Stdout:     sh.Stdout,
		Stderr:     sh.Stderr,
		// The policy and the observer, carried straight through. Both are
		// nil for every shell that has not asked for one, which is the
		// behavior every binary had before this field existed and costs a
		// nil check on interp's side.
		//
		// Here rather than at either call site, because this is the one
		// place a Runner is built: an interactive shell whose gate was not
		// installed would be a hole in the boundary shaped exactly like a
		// shell that works, which is the failure this whole seam exists to
		// make impossible.
		Gate:   sh.Gate,
		Events: sh.Events,
		// And which run this is, so every event it emits says so. Set beside
		// the sink because it is only meaningful to something reading one.
		Session: sh.Session,
		// And the guard, for the goroutines a shell runs beside itself.
		// Outside the KeepProcess block below, because this is not a
		// process hook: it changes nothing about the process and is the
		// same decision the guard around every route already makes — that
		// an interpreter bug is a diagnostic and a status rather than a
		// crash. An embedder that has told this front end to keep the
		// process is exactly the caller who most wants it.
		GuardConcurrent: sh.guardConcurrent(),
		// And the parse cache, which is this binary deciding to keep files
		// between runs. See parseCache.
		ParseCache: sh.parseCache(),
	}
	// The prompt-escape table, so the interpreter answers `${(%)…}` and
	// `print -P` from the *same* table the prompt drawer is handed below.
	//
	// One value, one type: repl.PromptStyle is an alias for
	// interp.PromptStyle rather than a copy of it, and this front end is the
	// one place that hands it to both readers. A dialect's Apply installs it
	// too, for an embedder that never builds a Shell; the two agree because
	// they are the same function's result.
	r.SetPromptStyle(sh.PromptStyle)
	r.Dir = sh.Dir
	if r.Dir == "" {
		if wd, err := os.Getwd(); err == nil {
			// And where the process is, for the same reason: interp treats an
			// empty Dir as "stay relative" and never calls os.Getwd itself. A
			// failed Getwd — the directory was deleted under the process —
			// leaves Dir empty, which is that relative reading and the best
			// available.
			r.Dir = wd
		}
	}
	// A job this shell started is this shell's to signal, whatever else the
	// front end is — which is why this stands outside the block below rather
	// than in it.
	//
	// The block is about *this process*: not being replaced by `exec`, not
	// dying of a signal a script raised, not having its umask or its limits
	// changed under a program that is more than a shell. A process group a
	// job leads is none of those. It is a group this shell made, holding
	// children this shell started, and reaching it cannot reach the front end
	// — a job that shares this shell's group is not `ownGroup` and is
	// signaled as a process instead.
	//
	// Gating it here made the same script behave differently by route: with
	// the monitor on, `cmd & kill %1` signaled the job under `-c` and
	// answered `No such process` in an ACP session, for a job `jobs` had just
	// listed. That is a front-end difference of exactly the kind this package
	// exists to prevent (#1814).
	//
	// Foreground stays below, and the asymmetry is the answer to the wider
	// question: handing over the *terminal* is reaching outside this shell at
	// a front end that may have no terminal at all, where signaling a group
	// is not. So a session has no `fg`, no `bg` and no ^Z — they have no
	// meaning without one — and still has the signals a script writes.
	r.SignalGroup = signalGroup
	// And it answers `~user`, which means reading the system's user
	// database. interp will not do that for itself — it is a library, and a
	// Runner embedded in some other program has no business opening a
	// password file on that program's behalf — so the hook is wired here,
	// in the binary, where reaching outside the shell is the job. Not under
	// KeepProcess: this reads system state rather than changing the
	// process's, exactly as a PATH walk does (#2191).
	r.UserHomeDir = userHomeDir
	// And whether the process has a controlling terminal, for the same
	// reason: it is read by opening `/dev/tty`, which is a question about
	// the process rather than the shell. See controllingterminal.go.
	r.ControllingTerminal = controllingTerminalName
	// And where a character ends, which the *parser* asks and only the runner
	// can answer: the locale is its state and whether the reader decodes it at
	// all is its dialect's answer. Written into the dialect the runner carries
	// rather than kept beside it, so that the one parser the front end rebuilt
	// for the next line is told by the loop that already hands the runner's
	// dialect over. A `LC_ALL=zh_TW.Big5` on line 1 is therefore in force when
	// line 2 is read. See syntax.Dialect.CharacterWidth (#4235).
	r.Dialect.CharacterWidth = r.CharacterWidth
	// And the letters a name may hold past ASCII, for the same reason: the
	// locale a line sets is in force for the next. See
	// syntax.Dialect.NameTakesALetterPastASCII.
	r.Dialect.NameTakesALetterPastASCII = r.NameTakesALetterPastASCII
	r.Dialect.CharacterLength = r.CharacterLength
	r.MarkOptionsMoved()
	if !sh.KeepProcess {
		// This is a shell, so `exec` may really replace it. interp will not
		// reach for syscall.Exec itself — it is a library, and a Runner
		// embedded in some other program must not replace that program — so
		// the decision is made here, in the binary, where it is visible.
		r.ReplaceProcess = replaceProcess
		// And which numbers it cannot place, so that a script naming one hears
		// about it rather than finding it missing. See lowfds_unix.go.
		r.UnplaceableDescriptor = heldByTheRuntime
		// And for the same reason it may really die: a script that signals
		// the shell fatally ends the process rather than the script.
		r.DieBySignal = dieBySignal
		// And for the same reason again, `umask` may really change the mask
		// this process creates files with. A Runner embedded in some other
		// program would be changing *its* mask for everything it writes
		// afterwards, so the decision belongs here rather than in interp.
		r.SetUmask = setUmask
		// And who it runs as, for the same reason again: `EUID=1` as root
		// really is a different process afterwards. See identity.go.
		r.ChangeIdentity = changeIdentity
		// And whether the C library would load a locale a script names,
		// which is the machine's locale data rather than the name's spelling.
		// See localecharset.go.
		r.LocaleCharset = hostLocaleCharset
		// And for the same reason again, `suspend` may really stop it. A
		// Runner embedded in some other program that could stop that program
		// until somebody found it and continued it is a library that can be
		// told to hang its caller; a binary that *is* a shell is the one
		// place the system call is right. See stop.go.
		r.StopThisProcess = stopThisProcess
		// And the limits it runs under, for the same reason again — a limit
		// outlives the command that set it.
		r.GetRlimit, r.SetRlimit = getRlimit, setRlimit
		// And it says which limits this kernel has at all, so that
		// `ulimit -a` lists the rows that exist here rather than failing on
		// the first one that does not.
		r.HasRlimit = hasRlimit
		// And in what order it numbers them, for the one table that is laid
		// out in the kernel's sequence rather than in the shell's own.
		r.RlimitOrder = rlimitOrder()
		// And it waits for its own children, which is the only way to be
		// told that one *stopped* rather than finished.
		r.WaitForCommand = waitForCommand
		// And it asks after the ones nothing is waiting for — what `bg` let
		// go of — which is reaping just as much and so belongs here too.
		r.PollCommand = pollCommand
		// And it hands the terminal to whatever it is running, which is what
		// makes ^C and ^Z reach the command rather than the shell.
		r.Foreground = foreground
		// And the descriptors it was started holding: `sh 3<&0 script` opens
		// 3 for the script, and a script can neither open one nor find out
		// that it has one. Here for the reason everything else in this block
		// is here — finding them means reading the *process's* open
		// descriptors, and a Runner embedded in another program would be
		// publishing that program's own files to a script it was handed.
		// interp takes the answer; only a binary that is the shell goes
		// looking for it.
		r.InheritedFiles = inheritedFiles()
		// And it may start a copy of itself to lead a process group, which is
		// what gives a process substitution's body the one thing a goroutine
		// cannot have: a group of its own, that a script may signal without
		// reaching this shell. Here for the reason the rest of this block is
		// here — finding this program on disk is reading a fact about the
		// process, and a Runner embedded in another program would be starting
		// copies of *that* program. See procanchor.go and interp's.
		r.ProcessAnchor = processAnchor()
		// And it dies of a fatal signal that arrives from *outside*, which
		// dieBySignal alone does not cover: that puts the disposition back
		// before a raise this shell makes itself, and a signal from another
		// process never reaches it. The runtime's handler answers those, and
		// for the throwing class it answers with a goroutine dump where every
		// shell in the panel prints nothing. See fatalsignal.go.
		watchFatalSignals(r)
		// And the fork's half of what a command inherits of its signal
		// dispositions — a subshell's ignores, an asynchronous list's INT and
		// QUIT — which only the process's owner may set. See
		// childdispositions.go.
		r.StartWithDispositions = startWithDispositions
		// And the process's half of a top-level `trap`: an ignore set on the
		// process, which is the only kind a child inherits. See
		// signaldisposition.go.
		r.SetSignalDisposition = setSignalDisposition
		// And what the process was started ignoring, which a shell that is
		// not interactive keeps in most dialects whatever `trap` says. Read
		// by watchFatalSignals above, for the signals the runtime lets an
		// inherited ignore stand for. See interp/ignoreonentry.go.
		r.IgnoredOnEntry = ignoredOnEntry
		// And the signals the runtime would end the process with where they
		// land, heard by the watch once the shell has an EXIT trap to run
		// before dying of one. See fatalsignal.go.
		r.ListenForFatalSignals = listenForFatalSignals
		// And the process's half of a top-level `trap` with a body, for the
		// one signal that half is not os/signal's: PROF, which Linux keeps at
		// the kernel's default until the shell arranges something for it.
		// See signalobserver_linux.go.
		r.HandleSignal = handleSignal
	}
	// The part of composing a shell that is not a field, applied here and
	// *remembered*, because interp has one shell of its own to build: the
	// fresh one a file the kernel would not start is run in, which is not a
	// subshell and so cannot be a clone. See interp.Runner.SetUp.
	r.SetUp = sh.setUpFreshShell
	sh.setUpRunner(r)
	return r
}

// setUpFreshShell makes a Runner nobody else has touched into a shell of this
// front end's kind — everything this package does to one on the way up,
// including the prelude, which is the dialect written as shell.
//
// It is what interp calls for the one shell it has to build itself: the fresh
// one a file the kernel would not start is run in. That shell is not a
// subshell, so it cannot be a clone, and built from the exported fields alone
// it was fresh in a sense no real shell is — no `$BASH_VERSION`, none of the
// functions the prelude defines, none of the builtins a dialect registers,
// where an execve of this same binary would have run every one of those on
// the way up.
//
// The prelude is here and not in setUpRunner because the ordinary route
// sources it later, at its own point in runInput and after the parser's alias
// tables are wired; calling it from both would source it twice.
func (sh *Shell) setUpFreshShell(r *interp.Runner) {
	// The vector this front end composed, not the one the calling shell is
	// holding. interp builds the child from the caller's exported fields, and
	// two of those carry state a *script* has moved: `shopt -s extglob` lives
	// in syntax.Dialect.ExtendedPattern, and `inherit_errexit` and
	// `localvar_unset` in interp.Semantics. Copied across, they made a
	// shebang-less script inherit option changes a fresh shell has no way to
	// know about.
	//
	// Measured 2026-09-23 on bash 5.3.15, an executable file holding
	// `shopt extglob` and no shebang, run from a shell that had just set it:
	//
	//	bash   extglob off — a fresh shell, the parent's set does not carry
	//	ours   extglob on
	//
	// And the leak was exactly this narrow: variables, functions and `set -e`
	// were all correctly fresh in the same run, because those are not carried
	// on a field. Reset here rather than in interp because the pristine vector
	// is the front end's — interp only has the one the caller is holding, and
	// this hook is already the place that turns a Runner nobody has touched
	// into a shell of this kind (#4149).
	d := sh.Dialect
	sem := sh.Semantics
	r.Dialect, r.Semantics = &d, &sem
	r.MarkOptionsMoved()
	sh.setUpRunner(r)
	if sh.Prelude != "" {
		// A prelude that fails is the dialect being broken, which `source`
		// already reports plainly. The status is dropped rather than carried:
		// the shell it belongs to is the script's, and a script that ran is
		// answered by the script.
		_ = sh.source(r, sh.Name)
	}
}

// setUpRunner is everything a Runner this front end built needs past its
// fields, in one function so that the shell interp builds for itself gets the
// same two steps in the same order rather than a second copy of them.
func (sh *Shell) setUpRunner(r *interp.Runner) {
	if sh.Register != nil {
		// The dialect's own adjustment: what it adds to or removes from the
		// substrate's builtins, which is neither grammar nor semantics.
		sh.Register(r)
	}
	// And the one parameter a shell arrives with a value in that no dialect
	// can hold, because the value is where this binary was installed rather
	// than anything about the language. After Register, which is where a
	// dialect installs the tie the value has to reach. See functiondirs.go.
	sh.seedFunctionSearch(r)
}

// run parses and executes one whole invocation, guarding it against an
// interpreter bug.
//
// The route is the unit here, and that is the difference from a prompt. A
// script has control flow a panic has already broken — the line after the one
// that failed is not a fresh start, it is the middle of something — and there
// is no session to keep, so the run ends. What the guard buys is that it ends
// the way a shell ends: a diagnostic on stderr and a status, rather than a Go
// stack trace and whatever the runtime exits with.
func (sh *Shell) run(in source) (status int) {
	if sh.guard().Do(func() { status = sh.runInput(in) }) {
		return panicguard.Status
	}
	return status
}

func (sh *Shell) runInput(in source) int {
	// `name` is `$0` — the path the shell was invoked by — and not what a
	// diagnostic calls the shell, which one dialect answers with a fixed name
	// instead (source.diagName). Folding the two together shortened `$0`
	// along with the diagnostic, which is a thing no shell in the panel does.
	src, name, dg := in.src, in.name, in.diag()
	r := sh.newRunnerAs(name, in.params, dg, in.invocationRoute(), in.invocationEmulation())
	sh.holdTheScript(r, in)
	if in.zero != "" {
		// `$0` where it is not the name diagnostics use — see source.zero.
		// Through the rename seam rather than through Runner.Name, which is
		// exactly the split that seam exists for.
		r.SetDollarZeroName(in.zero)
	}
	// `-s` as written, which `$-` shows even where `-c` supplied the
	// program instead.
	r.StandardInputOption = in.stdinOption
	// What the invocation decided, handed to the runner rather than looked
	// up by it: interp is a library and has no standing to ask the process
	// whether anyone is watching. `$-` reports it as `i`, which is measured
	// unanimous for `-i` on every route.
	r.Interactive = in.interactive
	r.MarkOptionsMoved()
	if !sh.KeepProcess {
		// And the watch is told, because what an interactive shell ignores
		// is more than what any other does. See watchWhatTheShellIgnores.
		watchWhatTheShellIgnores(r)
	}
	// And the other invocation fact `$-` reports, by either of the two
	// routes there are — a dashed argv[0] or an explicit `-l`. Handed over
	// for the same reason: interp never saw an argument vector, and no
	// `set` letter turns login-ness on for it to have written (#1034).
	//
	// loginShell() rather than in.startup.login, because the letter is
	// measured on both routes: `exec -a -ksh ksh -c` puts it in `$-` with
	// no option written at all. The two routes differ over which startup
	// files are read, which is readsLoginProfile's question and not this
	// one.
	r.LoginShell = in.loginShell()
	// And the word an `exit` says on the way out on this route, which the
	// runner writes itself only when jobs hold the exit back. See
	// interp.Runner.LeavingWord and sayLeaving.
	if in.interactive && in.diag().LeavingIsAlsoSaidOnTheseRoutes.Has(in.programRoute()) {
		r.LeavingWord = leavingWord(in.diag(), in.loginShell())
	}
	// And the third invocation fact an option namespace publishes: whether
	// this shell was told to read none of its startup files. Carried over
	// for the reason the two above are, and *before* the invocation's own
	// options below, so that a `-f` followed by `-o rcs` is the option
	// moving off a base the front end already set rather than the other way
	// round — measured, `zsh -f -o rcs` answers `rcs` on (#1864).
	r.StartupFilesSuppressed = in.startup.none
	// And the narrower one beside it, which suppresses the machine's files
	// and leaves the person's. Carried over for the same reason and at the
	// same moment, so that `-d -o globalrcs` is the option moving off the
	// base the front end set — measured, `zsh -d -o globalrcs` answers
	// `globalrcs` on (#4733).
	r.SystemStartupFilesSuppressed = in.startup.noSystem
	if in.interactive {
		// `sh -i script.sh` is interactive while it runs, and an interactive
		// shell runs the monitor: measured, bash 5.3.15, dash, ksh93u+ and
		// zsh 5.9.2 all report `monitor on` and put `m` in `$-` on this
		// route with a terminal. With none, ksh93 alone still does, which is
		// Semantics.InteractiveMonitorNeedsATerminal and the whole of what
		// the panel disagrees about here.
		//
		// The monitor and not JobControl. They answer different questions —
		// that one says there is somebody to *announce* a job to — and the
		// panel splits on the second where it agrees on the first: with a
		// terminal on this route ksh93 and zsh announce a background job and
		// bash and dash do not, though bash announces one at a prompt. So
		// turning both on here would give bash an announcement no bash
		// makes.
		r.SetInteractiveMonitor()
		// And whether there is anybody to *tell* about a job, which splits
		// where the monitor does not: measured through a pseudo-terminal on
		// `-i script.sh`, ksh93 and zsh announce a job starting and ending,
		// dash announces only the ending, and all three bash members say
		// nothing at all. So this is asked and the monitor is not, and the
		// answer is Semantics.InteractiveScriptAnnouncesJobs.
		//
		// bash's silence is about the route and not about the terminal:
		// `bash -i < script`, with the program on a pipe and no terminal to
		// read commands from, announces both. Only a named script file is
		// quiet.
		//
		// `-i -c` reaches the same call and reads a *second* axis,
		// Semantics.InteractiveCommandStringAnnouncesJobs, because the two
		// columns disagree: bash is the only shell quiet on a named script
		// and dash and ash are the only two quiet on a command string.
		r.SetInteractiveJobNotices()
	}
	r.SetScriptFile(in.file)
	if sh.CommandStringParameter != "" && in.input == commandStringLabel {
		r.SetVar(sh.CommandStringParameter, in.src)
	}
	// On the route the program arrived by, because one grammar answer
	// depends on it: the shell that ends an unterminated quote at the end of
	// a command string refuses the same text in a file.
	pr := wholeProgram(src, r.ParsingDialect(sh.Dialect.On(in.programRoute())))
	// An interactive shell in the dialect that numbers each input typed at
	// its prompt from 1 numbers each input of a `-c` string or a script file
	// the same way: it reads them as it reads a prompt, a logical line at a
	// time, and the line count starts again with each. Measured 2026-10-15
	// on ksh93u+ 2012-08-01, `:` ⏎ `:` ⏎ `echo A=$LINENO` ⏎ `if true` ⏎ `then
	// echo B=$LINENO; fi`:
	//
	//	ksh -c, ksh t.sh                A=3 B=5
	//	ksh -i -c, ksh -i t.sh          A=1 B=2
	//	bash, zsh, dash -i -c           A=3 B=5
	//
	// so the noun is the shell being interactive, not the route: the three
	// routes agree under `-i` and part without it (#6597). See
	// interp.Semantics.PromptNumbersEachInputFromOne.
	//
	// Standard input is read the same way where the dialect reads a
	// rewindable one as a script under `-i` (#6659), which is the only way an
	// interactive shell reaches this route rather than a prompt.
	pr.eachLineFromOne = in.interactive && sh.Semantics.PromptNumbersEachInputFromOne == interp.Yes &&
		(!in.onStdin || sh.Semantics.InteractiveRewindableStdinIsAScript == interp.Yes)
	in.readAsAPrompt = pr.eachLineFromOne
	r.AtPrompt = in.readAsAPrompt
	if in.interactive && in.invocationRoute() == interp.RouteScriptFile && sh.Semantics.InteractiveScriptIsReadAtAPrompt {
		// The file is read a line at a time with the prompt drawn before
		// each, which is the one route dash draws one on without a person to
		// read it. See interp.Semantics.InteractiveScriptIsReadAtAPrompt.
		pr = scriptReadAtAPrompt(r, src, pr)
		in.drawsPrompts = true
	}
	if in.onStdin {
		// The program is on the descriptor rather than in hand, so it is read
		// as it runs. How much at a time is the dialect's answer, and it is
		// the whole of what this route disagrees about.
		pr.more = stdinProgram(r, sh.Semantics.StdinProgramReadSize)
	}
	// Aliases are expanded when a line is *parsed*, and the table is the
	// runner's, so the front end is the only place the two can be joined.
	// This works because execute reads a line at a time: the `alias` on one
	// line has run by the time the next is read, which is exactly the rule
	// every shell has — an alias is never expanded on the line that defines
	// it.
	//
	// **Two questions, and they were one field until #2109.** Whether this
	// shell expands aliases at all is the option, and it is the whole gate on
	// every text the runner reads later — `eval`'s string, a substitution's,
	// a sourced file's, a trap body's. Whether *this program's own text*
	// expands is the route, and one dialect answers it differently from the
	// option: zsh reads a `-c` string whole, so an `alias` on line 1 has not
	// run when line 2 is parsed, and nothing on the string can expand — while
	// every `eval` and `$( )` inside that same string does. Deriving the
	// runner's answer from the route turned the table off for all of them.
	//
	// An interactive shell expands them whatever the dialect says, which is
	// measured unanimous: all four expand an alias in `sh -i script.sh`, and
	// bash is the one that would not have in `sh script.sh`.
	//
	// The option goes to the runner rather than being resolved here, because
	// the switch has to be movable from inside the script: `shopt -s
	// expand_aliases` and POSIX mode both turn it on partway through. See
	// Runner.ExpandingAlias.
	r.SetAliasExpansionBase(sh.Dialect.AliasesExpandUnlessTold || in.interactive)
	if sh.Dialect.ExpandAliasesInProgramText.Has(in.programRoute()) || in.interactive {
		// Left nil where the route says no, which is what a parser reads as
		// "there is no table" — and it stays nil for the whole run, because
		// the route is a fact about how this program arrived rather than
		// state a line of it can move.
		pr.aliases = r.ExpandingAlias
		pr.globalAliases = r.ExpandingGlobalAlias
		pr.suffixAliases = r.ExpandingSuffixAlias
	} else if in.wholeFirst {
		// The one route in the panel that declines, and it declines because
		// this dialect reads the program's text *whole* rather than because
		// it does not expand. Those are different facts and the route set
		// stands in for the second, so a nil table here was one-sided: it
		// also declined an alias that was in the table before the text
		// arrived, which the reference expands.
		//
		// A frozen copy is the shape that says both at once — a name the
		// shell already had is substituted, and nothing the text itself
		// writes reaches the parse, because none of it has run. See
		// interp.Runner.AliasesReadWhole for the measured rows and for why
		// the copy is taken at the first read rather than here (#4747).
		pr.aliases, pr.globalAliases, pr.suffixAliases = r.AliasesReadWhole()
	}
	if sh.Prelude != "" {
		if code := sh.source(r, name); code != 0 {
			return code
		}
	}
	// The invocation's own options, in effect before the script's first line
	// the way the panel has them — `sh -e script.sh` fails on the first
	// failing command, and `$-` says so from the start. After the prelude,
	// which is the dialect's plumbing rather than the user's text: tracing
	// it under `-x` or killing it under `-e` would be reporting on machinery
	// nobody wrote.
	// The emulation the invocation asked for, before those options and for a
	// measured reason: an emulation resets the option table to that mode's
	// defaults, so `--emulate sh -x` applied the other way round would have
	// put out the trace it was given. See Shell.applyEmulation.
	sh.applyEmulation(r, in)
	// And the home directory a shell seeds for itself where the environment
	// handed it none, which the emulation above is what decides — see
	// interp.Runner.SeedHomeDirectory for why it cannot be done any earlier.
	r.SeedHomeDirectory()
	if code, ok := sh.applyOptions(r, in.opts); !ok {
		return code
	}
	// The environment's own parameters first, which is measured: with both an
	// unknown name in the inherited option list and an out-of-range
	// `BASH_COMPAT`, bash 5.3.20 writes the **parameter's** complaint before
	// the list's. Both are after the argument vector, since an option the
	// shell does not have has already ended it. See
	// interp.Runner.ApplyInheritedParameters.
	r.ApplyInheritedParameters()
	// The environment's own option list, after the argument vector and before
	// the files — both measured. An inherited `xtrace` beats the invocation's
	// own `+x`, so the environment is read second; and the startup files below
	// are traced by it, so it is read before them.
	r.ApplyInheritedShellOptions()
	if in.scriptErr != nil {
		// The operand, now that every option word has been judged. After the
		// environment's list as well as the argument vector's, which is
		// measured: `SHELLOPTS=nosuchoption bash /nope/x.sh` writes the
		// option's complaint *and* the file's, in that order, and exits 127.
		// Named exactly as it is when this is answered in the front end,
		// through the one helper both routes report from.
		return sh.reportScriptError(in.scriptErr)
	}
	if in.missingCommand {
		// The same place and for the same reason: the options have all been
		// judged, and none of them refused.
		sh.errf("%s: %s\n", sh.Name, sh.Diagnostics.MissingOptionArgument("-c"))
		return sh.Diagnostics.MissingOptionArgumentStatus()
	}
	if in.scriptListing || in.stringCatalog || in.stringCatalogPortable {
		// The invocation asked for the program rather than a run of it, so
		// nothing below this happens: no startup file is read and no line is
		// executed. Here rather than earlier because everything above it is
		// judged first — a file that will not open is the ordinary 127 and
		// there is nothing to list, measured — and after the runner is built
		// because one of the arrangements needs one, for the field that
		// decodes a `$'…'`. See Runner.ScriptListingLayout.
		return sh.listProgram(in, r, src)
	}
	// The startup files, before the script. After the options, which is where
	// the panel has them: `-x` given to the invocation traces the profile's
	// own lines in dash, ksh93 and zsh alike. After the runner is built rather
	// than before, because they are run *by* this shell and see what it sees —
	// measured, `$0` and `$#` inside ~/.profile are the script's in dash and
	// ksh93.
	//
	// The same call the prompt route makes, which is what it took to make
	// `sh -i script.sh` read a person's run-commands file: measured, `bash -i
	// -c cmd` reads `~/.bashrc`, and one shell reads a file on *every*
	// invocation whether or not there is anyone to prompt.
	// Inside Emacs the dialect that would select an editing mode selects
	// none, decided from the environment after the invocation's options and
	// before the files. See interp.Runner.TurnEditingOffInsideEmacs.
	r.TurnEditingOffInsideEmacs()
	// The first of the person's commands is next — a startup file, then the
	// script — so the watch must hold every subscription before it: a signal
	// sent once anything has run ends the shell as it always did. Here and
	// not where the watch is set up, so its round trips overlap the prelude
	// and the rest above instead of adding to them (#7263). See
	// fatalsignal.go.
	awaitTheWatch()
	if code := sh.startup(r, loginShellOption(r, in)); code != 0 {
		return code
	}
	if r.Exited() {
		// A startup file ended the shell, which is measured: `exit 3` in it
		// exits 3 and the script never runs, in all three of the shells that
		// read one. Through Finish, so an EXIT trap it set still fires.
		return r.Finish(context.Background())
	}
	if in.posix {
		// Called `sh`, so the shell starts in POSIX mode however the program
		// arrived — measured on the command string, on a script operand and
		// on standard input alike.
		//
		// Last, and both halves of that are measured. It is after the
		// invocation's own options because the name wins over them: `sh +o
		// posix -c …` still stops on a failed redirection where `bash +o
		// posix -c …` does not, while `+o errexit` on the same invocation is
		// honored, so this is the one option the name overrides rather than
		// the option loop being ignored. And it is after the profile because
		// the profile sees the mode *off* — `set -o` in a `~/.profile` read
		// by `-sh -l` reports `posix off`, and the script that follows it
		// stops all the same.
		//
		// Through the runner's own knob rather than by writing the axis,
		// because the mode has to be leavable: a script's `set +o posix` puts
		// back the answer this recorded on the way in, and an axis written
		// here directly would leave it nothing to find.
		r.SetPosixMode(true)
	}
	// Before the file below, which is the composition of the two: POSIX mode
	// suppresses that file, measured, and being called `sh` is one of the two
	// ways into the mode.
	if code := sh.nonInteractiveStartupFile(r, in); code != 0 {
		return code
	}
	if r.Exited() {
		// The file ended the shell, which is measured: `exit 3` in it exits 3
		// and the script never runs. Through Finish, so an EXIT trap it set
		// still fires — the same shape the profile above has.
		return r.Finish(context.Background())
	}

	return sh.execute(r, pr, in)
}

// applyEmulation hands the mode `--emulate` named to the builtin that
// implements it, once the runner that builtin acts on exists.
//
// The front end reads the option and the *dialect* applies it, which is the
// same split `-o <name>` already has: what an emulation means is a question
// only the shell being emulated can answer, and this front end has no option
// table at all. So the value carries the builtin's name and the runner is
// asked for it, exactly as `emulate -c` asks for `eval`.
//
// A mode the builtin does not know is the builtin's silence and not an error
// here, which is measured: `zsh --emulate fish -c 'echo ran'` runs the
// command and leaves the mode alone. What is *not* silent is a dialect that
// names a spelling and no builtin — it would read the word and apply nothing,
// which reads as a working option — so that pair is asserted where the value
// is written rather than defended here.
func (sh *Shell) applyEmulation(r *interp.Runner, in source) {
	if !in.emulating {
		return
	}
	b, ok := r.Builtin(sh.Semantics.EmulationOption.Builtin)
	if !ok {
		return
	}
	// Behind an end-of-options marker, because the word was taken
	// unconditionally and a mode is not a command line: real zsh reads
	// `--emulate -c` and `--emulate --` as mode words — zsh, by their first
	// letter (#5254) — where a builtin handed the bare word would read the
	// letters.
	// The marker is the builtin's own — every shell's convention — so this
	// is the front end saying "operand" and not knowing anything more.
	_ = b(r, sh.context(), []string{"--", in.emulation})
}

// loginOption folds an option that made this a login shell back into the
// invocation, so that the startup sequence reads it.
//
// `-o login_shell` is the third route into being one, and it is the only route
// that arrives *after* the invocation has been read: the letter and a dashed
// argv[0] are both words this front end saw, while the name goes to the option
// namespace and lands in Runner.LoginShell. So the runner is asked once the
// options have been applied, and the answer is written back where
// readsLoginProfile already looks.
//
// Only where the invocation did not already say so, which is what keeps this
// from being a change of meaning rather than an addition: `startup.login` is
// the *explicit* route, and readsLoginProfile reads a profile for it even in a
// shell that is not interactive. A dashed argv[0] is the inferred route and
// must stay inferred, since one dialect reads no profile for it.
//
// Measured 2026-09-18 on ksh93u+ 2012-08-01 with a `~/.profile` that announces
// itself: `ksh -o login_shell -c 'echo $-'` runs the profile and reports
// `chsBl`, byte for byte with `ksh -l -c`.
func loginShellOption(r *interp.Runner, in source) source {
	if r.LoginShell && !in.loginShell() {
		in.startup.login = true
	}
	return in
}

// applyOptions installs the set options the invocation named, once the
// runner they apply to exists. A refusal — an unknown letter, a name the
// dialect does not have — has already been reported by the same machinery
// `set` uses, and stops the shell before anything runs, which is measured
// and unanimous.
//
// *What it exits with* is not unanimous, and the two spellings are read the
// same way here for that reason: the status is the dialect's on both. It was
// the front end's own `usageStatus` for a letter, so `zsh -q` exited 2 where
// zsh exits 1 while `zsh -o nosuchoption` already exited 1 — one question
// answered two ways because only one of the paths could carry an answer
// (#483).
func (sh *Shell) applyOptions(r *interp.Runner, opts []optionSpec) (int, bool) {
	// The *second* namespace last, whatever order the words were written in.
	// The one shell with that letter judges every `set` letter and every
	// `set -o` name before it looks at a `shopt` name, and the two tables
	// share no name — so nothing can be observed to move in the wrong order
	// by it. Measured 2026-09-18 on bash 5.3.20 with `-c :` behind each:
	//
	//	-O nosuchopt -q              -q: invalid option
	//	-q -O nosuchopt              -q: invalid option
	//	-O nosuchopt -o nosuchname   nosuchname: invalid option name
	//	-o nosuchname -O nosuchopt   nosuchname: invalid option name
	//	-O nosuchopt -Z              -Z: invalid option
	//	-x -O nosuchopt              nosuchopt: invalid shell option name
	//
	// Four of those six are the row `cmd/bash/tests/shoptinvocation_test.go` held
	// out: written either way round the letter is named, where this front
	// end named whichever word came first (#3284). The `set -o` names are
	// **not** reordered, and that is measured in the same run: `-o
	// nosuchoption -q` names the option and `-q -o nosuchoption` names the
	// letter, in every column.
	ordered := make([]optionSpec, 0, len(opts))
	var shell []optionSpec
	for _, o := range opts {
		if o.shell || o.shellListing {
			shell = append(shell, o)
			continue
		}
		ordered = append(ordered, o)
	}
	for _, o := range append(ordered, shell...) {
		apply := r.SetOptionLetters
		switch {
		case o.shellListing:
			// The listing is not a request that can fail, so it answers 0
			// and the direction picks the form rather than a direction:
			// minus is the two-column listing and plus the re-inputtable
			// one.
			apply = func(_ string, on bool) int { r.ListShellOptions(!on); return 0 }
		case o.listing:
			// The same for the `set` namespace, and for the same reason:
			// it cannot fail, and the sign picks the form.
			apply = func(_ string, on bool) int { r.ListSetOptions(!on); return 0 }
		case o.shell:
			apply = r.SetShellOption
		case o.long:
			// The direction is inside the word, so the sign the loop
			// recorded says nothing here and is not passed on.
			apply = func(spec string, _ bool) int { return r.SetLongOption(spec) }
		case o.isName:
			apply = r.SetNamedOption
		}
		if code := apply(o.spec, o.on); code != 0 {
			if o.isName && sh.Semantics.BadSetOptionNameAtInvocationExitsZero == interp.Yes {
				// One shell declines the option, refuses to run what it was
				// given, and then reports **success**. The `false` is what
				// makes that two facts rather than one: nothing runs, and
				// the status is 0 anyway. See the axis for the measurement
				// and for why the status field could not hold it (#2639).
				return 0, false
			}
			return code, false
		}
	}
	return 0, true
}

// execute reads and runs the script a line at a time.
//
// A shell runs what it has read rather than reading everything first, so
// `echo one` on line 1 runs before line 3 fails to parse. The line is the
// unit and not the statement: with `echo one; { fi; }` on one line nothing
// runs, so a whole line is parsed before any of it is.
//
// However the run ended, the EXIT trap fires, which is why every ending
// returns through Finish rather than around it. The refusal used to return
// around it and was the only ending that did — a silent exception to the rule
// beside it, and one no input in the corpus reaches, so nothing said so. The
// library had it right all along: interp's own Run runs the EXIT trap on the
// same error, and only this front end disagreed.
func (sh *Shell) execute(r *interp.Runner, pr *program, in source) int {
	ctx := sh.context()
	status, how := sh.executeLines(ctx, r, pr, in)
	if sh.goesOnToAPrompt(r, in, how) {
		// A line that would not parse hands back its own status; an error
		// inside one left it on the runner. See Shell.promptAfterTheString.
		if how != endingParseFailure {
			status = r.ExitStatus()
		}
		return sh.promptAfterTheString(r, in, status)
	}
	if how == endingRanOut && in.thenStdin && !r.Exited() {
		// `-c` with `-s`, in the one dialect that goes on to read standard
		// input as a program once the command string has run. See
		// Semantics.StdinOptionSurvivesTheCommandString.
		//
		// The same runner, which is measured rather than convenient: a
		// variable, an alias, a function, a `cd` and a `set -e` from the
		// command string are all in effect here, `$0` and the positional
		// parameters are the ones it was given, and the EXIT trap fires once
		// at the end of both.
		status, how = sh.executeLines(ctx, r, sh.stdinAfterCommandString(r), in.asStandardInput(sh))
	}
	if how == endingParseFailure && pr.prompt != nil {
		// A file read at a prompt goes on to the next read after a line
		// that will not parse, as the prompt does, and dash's next read
		// finds nothing: the rest of the file came in the block the failed
		// line was read from, and a prompt's error discards that block
		// (Semantics.PromptErrorDiscardsTheRestOfTheReadBlock). Measured,
		// `echo a` ⏎ `)` ⏎ `echo b` under `dash -i` is `a`, the diagnostic,
		// one more prompt and the closing newline, at 2 (#6805).
		pr.prompt(false)
	}
	// An interactive shell that read this program as it reads a prompt ends
	// the line at the end of it, as the prompt does. Before the EXIT trap,
	// which is measured. See Shell.endTheLine.
	sh.endTheLine(r, in, how)
	// Before Finish, which is measured: `-i -c 'trap "echo BYE" EXIT; exit
	// 3'` writes the word and then the trap's output, so the word belongs to
	// the `exit` that was run and not to the end of the process.
	sh.sayLeaving(r, in)
	// And the file a login shell reads on its way out, after that word and
	// before the EXIT trap Finish runs — both measured. See Shell.logoutFile.
	sh.logoutFile(r, in)
	switch how {
	case endingParseFailure, endingRefused:
		// The EXIT trap fires even when the last thing read would not parse,
		// which is unanimous across the panel — and equally when the front
		// end refused to run what it was given. A script's cleanup is not
		// conditional on why the script stopped, and the refusal used to be
		// the one ending that skipped it. The status is the failure's rather
		// than the trap's, in both.
		r.Finish(ctx)
		return status
	}
	return r.Finish(ctx)
}

// goesOnToAPrompt reports whether an interactive `-i -c` string that has just
// ended goes on to a prompt on standard input, in the dialect that does: when
// it ended at an error the shell reported and gave up over — a line that
// would not parse, or a fatal error inside one — and not at a stop the
// script asked for. See interp.Semantics.InteractiveCommandStringErrorGoesOnToAPrompt.
func (sh *Shell) goesOnToAPrompt(r *interp.Runner, in source, how ending) bool {
	if !sh.Semantics.InteractiveCommandStringErrorGoesOnToAPrompt || !in.interactive ||
		in.invocationRoute() != interp.RouteCommandString {
		return false
	}
	return how == endingParseFailure || r.GaveUpOverAnError()
}

// promptAfterTheString is the session that follows a `-i -c` string an error
// ended, in the dialect that goes on: the same runner, its variables,
// functions and `$0` and the positional parameters the string had, reading
// standard input at a prompt with the error's status as `$?`, and ending as
// a session ends — the status of its last command, and the EXIT trap. See
// interp.Semantics.InteractiveCommandStringErrorGoesOnToAPrompt (#6693).
func (sh *Shell) promptAfterTheString(r *interp.Runner, in source, status int) int {
	r.ResumeAfterExit()
	r.SetExitStatus(status)
	r.AtPrompt = true
	dg := in.diag()
	s := sh.frontEndWith(r, in.name, dg, repl.NewTheme(r.GetVar))
	ctx := sh.context()
	st, err := s.Run(ctx)
	if err != nil {
		sh.errf("%s", dg.Report(in.name, 1, err.Error()+"\n"))
		return usageStatus
	}
	if r.Exited() {
		st = r.ExitStatus()
	}
	if code := r.Finish(ctx); code != 0 && st == 0 {
		st = code
	}
	return st
}

// endTheLine writes the newline an interactive shell ends its input with, on
// the routes that read a program as a prompt is read: `-i -c` and `-i
// script`, in the dialect that does. Measured 2026-10-15 on ksh93u+
// 2012-08-01, standard error alone (#6654):
//
//	program                  ksh -i -c                   ksh -i script
//	true, false, echo hi     \n                          \n
//	cd /nonexist             the diagnostic, \n          the diagnostic, \n
//	echo $(fi), echo a; )    the diagnostic, \n          the diagnostic, \n
//	nosuch; :                the diagnostic, \n          the diagnostic, \n
//	nosuch                   the diagnostic, no \n       the diagnostic, \n
//	exit 3, set -e; false    nothing                     nothing
//	trap "echo T>&2" EXIT    \n then T                   \n then T
//	exec 2>/dev/null         nothing                     nothing
//
// So it is the newline the prompt writes when its input ends
// (Semantics.PromptEndOfInputEndsTheLine), and it belongs to the *end of the
// input*: an `exit` reached before it writes none, and neither does a command
// string whose last command is the program the shell becomes, even where it
// could not become it (Runner.TailReached). It goes to descriptor 2 as the script left it, and
// before the EXIT trap. A refusal by the front end ran nothing and draws
// nothing.
func (sh *Shell) endTheLine(r *interp.Runner, in source, how ending) {
	asAPrompt := (in.readAsAPrompt || in.drawsPrompts) && sh.Semantics.PromptEndOfInputEndsTheLine
	// And the one dialect that ends an interactive script's file this way
	// without reading it as a prompt. See
	// interp.Semantics.InteractiveScriptEndOfInputEndsTheLine.
	asAFile := in.interactive && in.invocationRoute() == interp.RouteScriptFile &&
		sh.Semantics.InteractiveScriptEndOfInputEndsTheLine
	if !asAPrompt && !asAFile || how == endingRefused {
		return
	}
	if r.ReturnEnded() || r.TailReached() {
		return
	}
	// Ended before its input ran out, which writes none — except a fatal
	// error on the file's route, which BusyBox ends with the newline all the
	// same: `: ${zz?b}; echo after` writes the diagnostic and then it.
	if r.Exited() && (!asAFile || r.ExitRan() || r.ErrExitEnded()) {
		return
	}
	_, _ = io.WriteString(r.Err(), "\n")
}

// sayLeaving writes the word an interactive shell says on its way out, on the
// routes that say it without ever drawing a prompt.
//
// The prompt's own routes are not reached from here — a session hands off to
// interactive long before run is called, and repl writes the word there for
// both ways a session can end. This is the route that is interactive and
// draws no prompt, which is `-i -c`: measured, bash writes `exit` for it and
// nothing at all for `-i script.sh` whose script runs the same `exit`, so the
// split is by route and the dialect names the routes rather than this front
// end reading "was it interactive" (#4008).
//
// Three questions and all three have to hold. The word is the dialect's and
// is bash's alone; the route is the dialect's too, since nothing derives one
// shell's split from the other four's silence; and *this shell ran `exit`,
// outside any file it was reading* is the runner's, because `-i -c true` says
// nothing and neither does an `exit` in a sourced file. See
// Diagnostics.LeavingIsAlsoSaidOnTheseRoutes and Runner.ExitRanOutsideAFile,
// which carry what was measured for each.
func (sh *Shell) sayLeaving(r *interp.Runner, in source) {
	word := leavingWord(in.diag(), in.loginShell())
	if !in.interactive || word == "" || r.LeavingWordWithheld() {
		return
	}
	if !in.diag().LeavingIsAlsoSaidOnTheseRoutes.Has(in.programRoute()) {
		return
	}
	if !r.ExitRanOutsideAFile() {
		return
	}
	sh.errf("%s\n", word)
}

// leavingWord is the word a shell says as an interactive session ends: the
// login shell's where the dialect has one. One function for the prompt's
// route and the command string's, so the two cannot disagree. See
// Diagnostics.LeavingALoginSession.
func leavingWord(dg *interp.Diagnostics, login bool) string {
	if login && dg.LeavingALoginSession != "" {
		return dg.LeavingALoginSession
	}
	return dg.LeavingAPromptSession
}

// endOfInputRefused is what a shell says when it refuses ^D at a prompt: the
// login shell's line where the dialect has one. See
// Diagnostics.EndOfInputRefusedInALoginSession.
func endOfInputRefused(dg *interp.Diagnostics, login bool) string {
	if login && dg.EndOfInputRefusedInALoginSession != "" {
		return dg.EndOfInputRefusedInALoginSession
	}
	return dg.EndOfInputRefused
}

// stdinAfterCommandString is the program the standard-input half reads, which
// is the ordinary standard-input route and not a third way of running one.
//
// Measured: the half numbers its own lines from 1, reports through the
// standard-input diagnostics, and takes its input in whatever size this
// dialect's StdinProgramReadSize says — so a `read` in it finds what a
// `read` on a plain `sh -s` would.
func (sh *Shell) stdinAfterCommandString(r *interp.Runner) *program {
	pr := wholeProgram("", r.ParsingDialect(sh.Dialect.On(syntax.RouteOnStandardInput)))
	pr.more = stdinProgram(r, sh.Semantics.StdinProgramReadSize)
	if sh.Dialect.ExpandAliasesInProgramText.Has(syntax.RouteOnStandardInput) {
		pr.aliases = r.ExpandingAlias
		pr.globalAliases = r.ExpandingGlobalAlias
		pr.suffixAliases = r.ExpandingSuffixAlias
	}
	return pr
}

// asStandardInput is this source relabeled as the standard-input half that
// follows it: the same shell and the same parameters, reported the way the
// standard-input route reports.
func (s source) asStandardInput(sh *Shell) source {
	s.src, s.input, s.wholeFirst = "", "", false
	s.onStdin, s.thenStdin = true, false
	s.dg = sh.diagnosticsFor(stdinDiagnostics)
	return s
}

// ending is how a run of lines stopped, which decides what the caller owes the
// shell afterwards. Split out from execute so that a front end holding a shell
// open across several inputs — a prompt, an agent protocol session — can run
// one input without ending the shell, and can still say what just happened.
//
// Three endings and **two** answers: a run that read everything exits with
// the shell's own status, and one that stopped on something exits with that
// something's — and either way the shell ends through Finish. The refusal
// used to be a third answer, which was the bug. What still tells it from a
// parse failure is which diagnostic executeLines wrote, not what it leaves
// the caller to do, so a switch that separates the two here is describing a
// difference that no longer exists.
type ending int

const (
	// endingRanOut is the ordinary case: the input was all read and run.
	endingRanOut ending = iota
	// endingParseFailure is a parse failure that ended the run.
	endingParseFailure
	// endingRefused is the front end declining to run it at all, which is a
	// usage error rather than anything the script did.
	//
	// It is reached: a builtin this shell must answer itself and cannot —
	// `enable -n umask` and then `umask 077` — comes back from RunPart as an
	// error rather than as a status, because it is the interpreter saying it
	// has nothing to run and not a command that failed. It ends the shell
	// like any other ending, EXIT trap included.
	endingRefused
)

// executeLines runs the program a line at a time, and never ends the shell.
//
// A shell runs what it has read rather than reading everything first, so
// `echo one` on line 1 runs before line 3 fails to parse. The line is the
// unit and not the statement: with `echo one; { fi; }` on one line nothing
// runs, so a whole line is parsed before any of it is.
func (sh *Shell) executeLines(
	ctx context.Context, r *interp.Runner, pr *program, in source,
) (int, ending) {
	shown := 0
	var echoed verbosePos
	// say writes back the lines the shell has read, up to and including upTo,
	// and then whatever the parser had to say about them.
	//
	// In that order, and it is one rule rather than three: **the shell writes
	// back what it read before it says anything about it**. A line it could
	// not parse is echoed and then complained about; a here-document the
	// input ran out inside is echoed and then remarked on; and the tail after
	// the last command is echoed before either. Measured unanimous across the
	// panel from a script file, with the two streams captured apart and
	// joined (#772) — the echo used to be driven by the lines the parser
	// handed *back*, so a line the parser refused was never written at all.
	//
	// toTheEnd is the bound for input with no line to stop at.
	say := func(upTo int) {
		if upTo == toTheEnd {
			sh.sayVerboseRest(r.Err(), pr.text(), echoed, r.Verbose())
		} else {
			echoed = sh.sayVerbose(r.Err(), pr.text(), upTo, echoed, r.Verbose())
		}
		// Only when there is a remark it has not said. The diagnostics go by
		// value and are kilobytes, and this runs once a line: copying them to
		// say nothing was a measurable share of reading a long script (#6354).
		if rs := pr.remarks(); len(rs) != shown {
			shown = sh.sayRemarks(in.remarkDiagnostics(r), in.remarkName(r), rs, shown, !r.NoExec())
		}
	}
	// A builtin can change the grammar for the lines after it — a run-time
	// option can decide whether a quantified group is a group. The runner
	// says so by replacing its Dialect, never by writing through it, so a
	// changed pointer is the whole signal; the front end is the only place
	// the runner and the parser meet, exactly as it is for aliases.
	//
	// Started at nil rather than at what the runner holds now, so the first
	// turn of the loop always hands the parser the runner's dialect. The
	// program was built from the *shell's* dialect before a line of the
	// startup sequence ran, and that sequence can move the grammar: `sh` and
	// `-o posix` enter POSIX mode, which decides whether an alias may stand
	// in for a reserved word. Seeded with the runner's pointer instead, the
	// two were already equal and the mode reached every later line and not
	// the program's own.
	//
	// Except for a text read whole, where only that first turn hands it over.
	// The whole of the text has been read by then, so a grammar option one
	// of its lines sets reaches nothing later in it — only what is read after
	// it, an `eval`'s string or a sourced file. Measured 2026-10-02 on zsh
	// 5.9.2 (`/opt/homebrew/bin/zsh -f`), each pair as `-c` and then as the
	// same two lines in a file (#5420):
	//
	//	setopt rcquotes / print -r -- 'a''b'          ab           a'b
	//	unsetopt shortloops / for i in 1; print $i    1            parse error
	//	setopt shglob / print @(a|b)                  no matches   parse error
	//
	// and an option a startup file sets does reach the text, because the
	// file runs before the text is read: `.zshenv` holding `setopt rcquotes`
	// makes the same `-c` print `a'b`, and `unsetopt rcquotes` on the
	// string's first line then leaves it at that.
	var dialect *syntax.Dialect
	handed := false
	for {
		if r.Dialect != dialect && r.Dialect != nil && (!in.wholeFirst || !handed) {
			dialect = r.Dialect
			// Still this program, so still this route. The replacement is
			// a *language*, which does not carry how the text got here, and
			// taking it as written would have turned the route's answer off
			// half way down a file the moment a builtin changed the grammar.
			pr.setDialect(r.ParsingDialect(dialect.On(in.programRoute())))
		}
		if in.wholeFirst && !handed {
			// The read itself: the whole text, in the grammar just handed
			// over and with the aliases the program's parser will be given,
			// before a line of it runs. Here rather than before the runner
			// exists, because the startup files run first — measured on zsh
			// 5.9.2, a `.zshenv` that echoes is heard before the string's
			// parse error, an EXIT trap it set fires after it, `-x` traces
			// it, an option it sets is the grammar the string is read in, and
			// a refused `-o nosuchopt` is reported instead of the error.
			//
			// And `-v` writes back what was read, which is all of it at once:
			// the whole text and then one newline, added whether or not the
			// text ended in one, before a line of it runs and before a refusal
			// of it. So nothing is echoed a line at a time after this, and a
			// `set -v` on the string's own first line echoes nothing — the
			// read it would have reported has already happened. Measured
			// 2026-10-02 on zsh 5.9.2 (`-fv -c`, through `sed -n l`, #5428):
			//
			//	echo a⏎echo b       echo a, echo b, a, b
			//	echo a              echo a, a
			//	echo a⏎             echo a, an empty line, a
			//	echo a⏎if; then     echo a, if; then, the parse error
			//	set -v⏎echo a       a
			//	set +v⏎echo a       set +v, echo a, a
			//	''                  an empty line
			if r.Verbose() {
				_, _ = io.WriteString(r.Err(), pr.text()+"\n")
			}
			echoed = verbosePos{line: math.MaxInt, off: len(pr.text()) + 1}
			p := syntax.NewParser(pr.text(), pr.dialect)
			p.Aliases, p.GlobalAliases, p.SuffixAliases = pr.aliases, pr.globalAliases, pr.suffixAliases
			p.Parse()
			if err := p.Err(); err != nil {
				// Input that ends unfinished is a syntax error rather than a
				// prompt when it did not come from a terminal. The whole
				// diagnostic is the dialect's. A remark can accompany a fatal
				// failure, which is measured — a here document with neither
				// its delimiter nor its enclosing `}` produces both, warning
				// first.
				sh.sayRemarks(in.remarkDiagnostics(r), in.remarkName(r), p.Remarks(), 0, true)
				sh.errf("%s", in.parseDiagnostic(r, err, pr.text(), 0))
				return in.parseStatus(r, err, pr.text(), in.diag().StatusForParseError(err)), endingParseFailure
			}
		}
		handed = true
		// The shell is about to read the next unit of its program, which is
		// one of the two moments a held signal waits for — and once more for
		// the read that finds the end, which is why this is above the break
		// rather than beside the run below. See
		// interp.Runner.ReadingTheNextUnitOfInput.
		r.ReadingTheNextUnitOfInput()
		line, ok := pr.nextLine()
		// And a killed program's notice the shell held for this read is
		// written: before the line runs, or, at the end of a program not
		// given by `-c`, as the read finds the end. Measured 2026-12-25 on GNU
		// bash 5.3.20: `shopt -s lastpipe; : | K` as the last line of a
		// script writes the notice, and as the whole of `-c` writes none. See
		// interp/lastpipenotice.go (#7617).
		if ok || in.invocationRoute() != interp.RouteCommandString {
			r.WriteHeldNotices()
		}
		if !ok {
			if err := pr.err(); err != nil {
				// The input ended part-way through something. Reported here
				// rather than below, because a program read as it runs has no
				// line to hand back when the last of it is unfinished.
				// No readOn here, and it is not an oversight: this branch
				// is reached when the parser could return nothing at all,
				// which on this route means the input ran out part-way
				// through a construct. There is nothing left to read on to,
				// so the shell that reads on and the shell that stops end
				// the same way — measured, an unterminated quote piped in
				// is one complaint and status 1 in all four.
				say(pr.verboseUpTo(err))
				sh.errf("%s", in.parseDiagnostic(r, err, pr.text(), r.LineReached()))
				return in.parseStatus(
					r,
					err,
					pr.text(),
					in.diag().StatusForParseErrorAfter(err, r.ExitStatus()),
				), endingParseFailure
			}
			// Whatever is left once the last line has been handed out is
			// still input the shell read, and `set -v` writes back what it
			// reads. Blank lines and comments *between* commands come out
			// with the line after them; the ones after the last command have
			// no line after them and were dropped outright.
			say(toTheEnd)
			break
		}
		if err := pr.err(); err != nil {
			// The line did not parse, so none of it runs — not even the
			// statements before the failure, which is measured.
			say(pr.verboseUpTo(err))
			sh.errf("%s", in.parseDiagnostic(r, err, pr.text(), r.LineReached()))
			if sh.readOn(r, pr, in, err) {
				continue
			}
			return in.parseStatus(r, err, pr.text(), in.diag().StatusForParseErrorAfter(err, r.ExitStatus())), endingParseFailure
		}
		if line.Refused != nil {
			// A construct inside the line did not read, and only the line
			// goes with it — see syntax.File.Refused. The shell writes back
			// what it read, says what was wrong, leaves the status a failed
			// command leaves, and goes on to the next line without running
			// any of this one.
			say(pr.verboseUpTo(line.Refused))
			sh.errf("%s", in.parseDiagnostic(r, line.Refused, pr.text(), 0))
			if r.ErrExit() {
				// `set -e` makes it the file's after all: measured, bash 5.3
				// stops at the refused line and exits at the parse-failure
				// status rather than carrying on at 1.
				return in.diag().StatusForParseError(line.Refused), endingParseFailure
			}
			r.SetExitStatus(1)
			continue
		}
		// `set -v` — the input written back as it is read. The front end is
		// the one holding the raw text, which is why the echo lives here: the
		// runner only says whether the option is on. Accounted for up to the
		// line the parser has consumed, so a here-document's body goes out
		// with the line that owns it, and never twice.
		//
		// Passed over rather than skipped when the option is off, because the
		// position has to keep up either way: lines read while it is off are
		// spent, not saved — the line that says `set -v` is not echoed by the
		// shell it turns on — and the line after it can only be found once
		// every line before it has been walked past.
		say(pr.physicalLine(line.Last))
		// The command joins the history list **before** it runs, which is
		// measured and is not a detail: `history` written in a script lists
		// itself, and `history -s planted` followed by `!!` recalls what it
		// planted rather than the `history -s` that planted it — the line was
		// already in the list when the builtin appended to it. Nothing at all
		// where the program has no gate, which is every script that never
		// wrote `set -o history`.
		pr.recordHistory()
		// And the text it came from, which a diagnostic raised while the line
		// runs may have to quote — see interp.Runner.SetProgramText.
		// Not where each line is numbered from 1, which reads the text as a
		// prompt does: the lines a diagnostic would find in it by number are
		// the logical line's, not the text's, and a prompt sets none either.
		if !pr.eachLineFromOne {
			r.SetProgramText(pr.text())
		}
		// And whether anything follows it, which the one dialect that does
		// not fork the last command of a command string needs to know. See
		// interp.Runner.LastPart.
		r.LastPart = in.invocationRoute() == interp.RouteCommandString && pr.nothingAfter(line)
		if err := r.RunPart(ctx, line); err != nil {
			// Refused rather than silently doing nothing: a shell that
			// quietly skips what it cannot do is worse than one that says so.
			sh.errf("%s", in.diag().Report(in.diagName(), 1, err.Error()+"\n"))
			return usageStatus, endingRefused
		}
		// An interactive shell's program may cost only its line over a fatal
		// error, and the next line runs. See
		// interp.Runner.GiveUpTheProgramLine.
		r.GiveUpTheProgramLine(in.programRoute() == syntax.RouteFromScriptFile)
		// What ended while that line was running, said before the next line
		// starts. That is where the panel puts it and it is measured rather
		// than assumed: on `-i script.sh` dash, ksh93 and zsh all write the
		// `Done` row between the command the job outlived and the command
		// after it — and all three write it after the *last* command too,
		// when there is no command after it, which is why this is here
		// rather than at the top of the loop.
		//
		// Nothing at all for a shell with nobody to tell. This is the route
		// a plain script takes as well, and FinishedJobNotices answers with
		// nothing while JobControl is off — which is every route but the
		// interactive one, in every dialect but the three that announce.
		//
		// And nothing for the one dialect that has somebody to tell and
		// waits for a prompt to tell them: bash under `-i -c` announces the
		// job's start and never its end. See reportFinishedJobs.
		sh.reportFinishedJobs(r)
		// And the line may have asked for a history list, which is what
		// turns this route into a per-physical-line read. Asked after the
		// line has run, because that is the semantics: measured, `set -H;
		// echo !!` written on one line expands nothing, since the whole line
		// was read before any of it ran.
		//
		// The list is the gate on both halves rather than the expander,
		// because in bash they arrive in that order — `set -o history`
		// starts the list and `set -H` starts expanding against it — and a
		// shell that began expanding without having recorded anything would
		// resolve every reference against an empty list. Measured: `set -o
		// history` alone records, and bash's own `history` reads the list
		// back with `set -H` never written.
		//
		// echoed.off is where the `set -v` echo has walked to, which is the
		// end of the line that just ran. Reusing it rather than computing a
		// second answer: the position has to keep up whether the option is
		// on or off, which is exactly what makes it the right bound here.
		if pr.gate == nil && r.HistoryRecording() && r.HistoryExpansionInAScript() {
			pr.handOver(&histGate{
				r:      r,
				report: func(line int, msg string) string { return in.diag().Report(in.diagName(), line, msg) },
			}, echoed.off)
			// And the list now holds the line a builtin is written on, which
			// is the state `history -s` and `history -p` each drop one entry
			// for. Told rather than derived: a prompt records into the
			// editor's history and not into this list.
			r.SetHistoryListFilledByTheReader(true)
		}
		if r.Exited() {
			break
		}
		// `set -t`: the line that asked has finished, so nothing more is
		// read. Here rather than in the runner because the option stops the
		// *reading*, and here rather than before the line because the line
		// that sets it still runs — measured, `set -t; echo B` on one line
		// of a script writes B and then stops, and a `set +t` on that same
		// line cancels the stop outright.
		//
		// Whether a `-c` string is exempt is the *dialect's*, and it is the
		// one route the two shells that have the option disagree about:
		// measured, `-c $'echo A\nset -o onecmd\necho B\necho C'` writes
		// all three under bash, where the same four lines in a *file* stop
		// after the second — and ksh93 given that same string stops after the
		// second line there too. So the question is asked of the runner
		// rather than answered here, where it was one shell's answer standing
		// for every dialect that reads this loop (#1716). See
		// interp.Runner.OneCommand.
		if r.OneCommand() {
			break
		}
	}
	// The status of a run that read everything is the shell's own, which the
	// caller reads once it has decided whether to end the shell.
	return 0, endingRanOut
}

// verbosePos is how far `set -v` has walked through the input: the physical
// lines already accounted for, and the byte just after them.
//
// The offset is the whole of the type and the reason it is a type. Without it
// the only record of where the echo has got to is a line *number*, and finding
// the text of a line from its number means splitting the program on newlines —
// so an n-line script split an n-line string n times, allocating a slice of
// every line in the program for every line it echoed. `set -v` on 8 000 lines
// cost 0.57 s where the same script without it cost 0.011 s, and doubling the
// script quadrupled that: the shell was at its slowest exactly when it was
// being asked to explain itself (#580). A byte offset carried alongside the
// number makes the whole echo one pass over the text.
type verbosePos struct {
	// line is how many physical lines have been passed, and off the byte in
	// the program text where the next one starts. off runs one past the end
	// of the text once the piece after the final newline has been passed,
	// which is a position strings.Split has and a byte offset otherwise
	// cannot distinguish from resting on it.
	line int
	off  int
}

// sayVerbose accounts for the physical lines up to and including upTo,
// resuming where it left off and reporting how far it got. It writes them when
// echo says to and passes over them silently when it does not.
//
// w is descriptor 2 **as the script has pointed it** rather than the front
// end's own stream, which is the whole of #771: `set -v` writes to the
// shell's standard error, and a script that has moved it takes the echo with
// it. Measured unanimous across the panel — after `exec 2>&1` the echo joins
// the output, after `exec 2>/dev/null` it disappears, and `exec 2>&3` brings
// it back.
//
// Read afresh at each call, and that is what makes the line holding the
// redirection come out on the *old* descriptor: the echo happens when the
// line is read and the `exec` has not run yet. A per-command redirect never
// captures it at all, for the same reason and without needing a rule.
func (sh *Shell) sayVerbose(w io.Writer, src string, upTo int, at verbosePos, echo bool) verbosePos {
	if upTo <= at.line {
		return at
	}
	for at.line < upTo && at.off <= len(src) {
		rest := src[at.off:]
		text := rest
		ended := false
		if i := strings.IndexByte(rest, '\n'); i >= 0 {
			text, at.off, ended = rest[:i], at.off+i+1, true
		} else {
			// The piece after the last newline, which the input may yet
			// continue but which is a line of its own for as long as this is
			// all there is. One past the end says it has been taken.
			at.off = len(src) + 1
		}
		if echo {
			sh.echoLine(w, text, ended)
		}
		at.line++
	}
	// Where the text ran out before upTo did, the lines that are not there are
	// counted anyway rather than echoed again when more arrives.
	at.line = upTo
	return at
}

// sayVerboseRest accounts for the physical lines left over once the last
// logical line has been handed out, which is the tail of the input: the blank
// lines and comments after the final command, and a program that is nothing
// but those.
//
// It walks to the end of the text rather than to a line number, because there
// is no line to name — a line number is what the parser hands back for input
// it turned into a command, and this is exactly the input it did not. The end
// of the text is the only bound there is.
//
// Not called where the shell stopped early. A script that runs `exit` is done
// reading, and three of the four echo nothing after it; a line that failed to
// parse is a separate question with its own answer.
func (sh *Shell) sayVerboseRest(w io.Writer, src string, at verbosePos, echo bool) {
	for at.off < len(src) {
		rest := src[at.off:]
		text := rest
		ended := false
		if i := strings.IndexByte(rest, '\n'); i >= 0 {
			text, at.off, ended = rest[:i], at.off+i+1, true
		} else {
			// The piece after the last newline. One past the end says it has
			// been taken, which is the same convention sayVerbose keeps.
			at.off = len(src) + 1
		}
		if echo {
			sh.echoLine(w, text, ended)
		}
	}
}

// toTheEnd is the bound for an echo that has no line to stop at: the tail of
// the input, where the parser has handed back everything it is going to.
const toTheEnd = -1

// verboseUpTo is how far the echo goes once a parse has failed: the last
// physical line the parser read, bounded by the text in hand.
//
// Not the line the *dialect* blames, which is a different question with four
// answers. bash puts an unterminated quote on the line it was opened on and
// dash on the line after the input ended, and both of them write back every
// line they read — measured, `echo one` / `cat "abc` / `echo three` echoes all
// three in bash, dash and zsh alike while bash's complaint names line 2. The
// bound is where the *reader* stopped, so it comes from the error's positions
// rather than from the wording.
//
// Bounded by the text because those positions can run past it in two ways: a
// dialect that counts the end of input as the line after the last, and an
// alias body that added to the numbering while belonging to no text at all.
//
// One shell echoes more than this and is deliberately not modeled: ksh93 reads
// ahead in blocks and writes back everything it had taken, so a line *after*
// the offending one comes out too. The amount is a property of its buffer
// rather than of the language; docs/spec/invocation.md records it.
func verboseUpTo(text string, err error) int {
	end := linesIn(text)
	var se *syntax.Error
	if !errors.As(err, &se) {
		return end
	}
	return min(max(int(se.Pos.Line), se.EndLine, se.EofLine), end)
}

// linesIn counts the physical lines of text the way the echo walks them: the
// piece after the last newline is a line for as long as it is the last of the
// text.
func linesIn(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

// echoLine writes one line of the input back, for `set -v`.
//
// Not Shell.errf, and the difference is the point rather than a detail: errf
// holds the front end's own stream, which is where a *diagnostic* goes however
// the script has arranged its descriptors, and this goes to the descriptor the
// script has arranged. The ignored error is ignored for the same reason errf
// ignores its own — there is nowhere left to report a failed write to standard
// error.
//
// ended says the input really ended the line. Where it did not — the last
// line of a `-c` string, or of a file with no final newline — one column
// writes the newline anyway and the rest leave the echo and the first byte
// the script writes on the same line. See
// interp.Semantics.VerboseEchoAddsAMissingNewline.
func (sh *Shell) echoLine(w io.Writer, text string, ended bool) {
	if !ended && sh.Semantics.VerboseEchoAddsAMissingNewline == interp.No {
		_, _ = io.WriteString(w, text)
		return
	}
	_, _ = fmt.Fprintf(w, "%s\n", text)
}

// source runs the prelude on an existing runner, which is how a prelude is
// installed: no special entry point, just the same interpreter the script gets.
//
// A prelude that fails is the dialect being broken rather than the script, so
// it is reported plainly and never through the dialect's script wording.
//
// **RunPart and not Run, because the prelude is a chunk and not a session.**
// Run ends the shell — it calls Finish, which is where a shell's teardown
// lives — so installing the dialect this way tore the shell down before the
// script had run a line. Nothing showed it while the only two things Finish
// did were the EXIT trap and the temporary directories: a prelude sets no
// trap and makes no process substitution, so both were no-ops. The third
// thing, zsh's `zshexit` hook, is not a no-op — it reads the control flag —
// and it turned every `zsh -c` into a shell that had already exited before
// its first command. That is exactly the split RunPart's own comment
// describes, and this was the one caller on the wrong side of it. #2111.
func (sh *Shell) source(r *interp.Runner, name string) int {
	// What follows is the dialect rather than a script, and the runner has to
	// know: a function defined here speaks for the shell, so its refusals
	// carry the location and the name a builtin's would. See
	// interp.Runner.SourcingPrelude.
	r.SourcingPrelude(true)
	defer r.SourcingPrelude(false)
	f, err := sh.PreludeTree, error(nil)
	if f == nil {
		f, err = syntax.Parse(sh.Prelude, sh.Dialect)
	}
	if err == nil {
		err = r.RunPart(context.Background(), f)
		// The prelude is the dialect's plumbing and not a command the
		// script ran, so what it leaves in `$_` is not an answer about the
		// script. Without this the parameter arrived at the script's first
		// line already moved — empty, after the assignment bash's prelude
		// ends on — and the startup value was unreachable through any
		// binary that has a prelude at all.
		r.ForgetLastArgument()
	}
	if err != nil {
		sh.errf("%s: prelude: %v\n", name, err)
		return usageStatus
	}
	sh.nameTheInvocation(r)
	return 0
}

// nameTheInvocation writes the name the shell was invoked as into the
// dialect's parameter for it, over whatever its prelude wrote there: the base
// name of argv[0], a login shell's leading `-` taken off. See
// interp.Semantics.InvocationNameParameter.
func (sh *Shell) nameTheInvocation(r *interp.Runner) {
	param := sh.Semantics.InvocationNameParameter
	if param == "" || r.Invocation == "" {
		return
	}
	if name := strings.TrimPrefix(filepath.Base(r.Invocation), "-"); name != "" {
		r.SetVar(param, name)
	}
}

// sayRemarks writes what the parser had to say about input it accepted
// anyway, and reports how many have been written.
//
// The count is carried because a parser produces these as it reads, and the
// loop asks after every line: without it the first remark would be repeated
// for every line after the one that raised it.
func (sh *Shell) sayRemarks(dg *interp.Diagnostics, name string, rs []syntax.Remark, shown int, running bool) int {
	for _, rk := range rs[min(shown, len(rs)):] {
		if running && interp.RemarkOnlyWhenNotRunning(rk.Kind) {
			// A remark the shell keeps to itself once it is going to run the
			// program. The count still advances, so a line read again is not
			// remarked on twice if the option changes under it.
			continue
		}
		if msg := dg.Remark(rk); msg != "" {
			loc := dg
			if dg.RemarkNamesItsOwnLine {
				// The wording says where it was, so the location says only
				// who — the same split ParseDiagnostic makes for a parse
				// failure in the one dialect that words it that way.
				loc.Location = interp.LocationNone
			}
			sh.errf("%s", loc.Report(name, int(rk.Pos.Line), msg+"\n"))
		}
	}
	return len(rs)
}

// readOn settles whether a line that did not parse ends the shell, and leaves
// the reader ready for the next line where it does not.
//
// One dialect carries on, and only where the program itself arrived on
// standard input: the same lines in a file stop it. The route is the whole of
// the condition, which is why this is asked here rather than folded into the
// parse failure's status — see Diagnostics.StdinProgramSurvivesAParseFailure
// for the measurement.
//
// The status is recorded rather than returned. What runs after the failure
// reports as it always would, so `false` on the line after a bad one still
// exits 1 and `exit 7` still exits 7; the parse status is what is left when
// nothing runs after it at all, which is the same shell exiting 1 for a
// program whose last line is the bad one.
//
// The failed text has to be retired before reading on, because the parser
// keeps its error until the pending text is replaced — otherwise the next turn
// of the loop would find the same failure and report it again forever.
func (sh *Shell) readOn(r *interp.Runner, pr *program, in source, err error) bool {
	if !in.onStdin || !in.diag().StdinProgramSurvivesAParseFailure {
		return false
	}
	r.SetExitStatus(in.diag().StatusForParseErrorAfter(err, r.ExitStatus()))
	return pr.fill(true)
}
