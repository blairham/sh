// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package repl is the interactive surface: a prompt, a line editor, and the
// loop between them.
//
// It is the part that makes this a shell someone types into rather than a
// library that runs scripts. Everything it needs from the substrate was
// already there — the parser reports whether input ended part-way through a
// construct, which is what a continuation prompt is, and the interpreter runs
// one statement at a time — so this package is the terminal and the loop, and
// borrows the rest.
package repl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/blairham/sh/internal/blocks"
	"github.com/blairham/sh/internal/boundary"
	"github.com/blairham/sh/internal/histjoin"
	"github.com/blairham/sh/internal/panicguard"
	"github.com/blairham/sh/internal/secret"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// Shell is one interactive session.
type Shell struct {
	// Runner is the interpreter the lines are run in. It carries the state a
	// session accumulates — variables, functions, the working directory — so
	// it is the caller's rather than made here.
	Runner *interp.Runner

	// Dialect is the grammar lines are parsed with where Runner has none.
	// Once a runner with a dialect is attached it is the *runner's* that is
	// followed, as it stands at each parse, since the options that move the
	// grammar move that one. See parseDialect.
	Dialect syntax.Dialect

	// In, Out and Err are the terminal. In has to be one for the editor to
	// work; Run says so rather than guessing otherwise.
	//
	// An io.Reader rather than an *os.File because only the editor needs a
	// descriptor, and Run already parts company over exactly that: without a
	// terminal it takes runPlain, which reads lines and draws prompts and
	// wants nothing a reader cannot do. Widening it costs one type assertion,
	// in the branch that was already there, and it is what lets a front end
	// whose input is not a descriptor at all — driver.Shell.Stdin is an
	// io.Reader for the same reason — still offer `-i`. Handing such a caller
	// a nil descriptor instead would be a prompt that reads nothing, which
	// looks like a shell and is not one.
	In       io.Reader
	Out, Err io.Writer

	// Report renders a parse failure the way this dialect does. Nil prints
	// the error plainly, which is what a caller without a dialect gets.
	Report func(err error) string

	// ParseFailureStatus is what `$?` becomes after a line this dialect's
	// parser refused. Nil leaves the status alone, which is what a caller
	// without a dialect gets — the same fallback Report has, and for the same
	// reason: there is no value that is right for every shell.
	//
	// There is one, per shell, and it is not a constant across them. Measured
	// through a pseudo-terminal and again with `-i` on a pipe, `false`, then a
	// line the parser refuses, then `$?`: 2 in bash 5.3 and in the same bash
	// invoked as sh, 2 in dash, 3 in ksh93, 1 in zsh, and 258 in bash 3.2 —
	// which is the one column that answers a *different* number here than it
	// does as a program's exit status, since 258 cannot be one. The value does
	// not depend on what ran before: `true` in place of `false` moves no cell,
	// so this is a status being set rather than one being left.
	//
	// A function of the error rather than a number, because the dialect
	// already answers it that way for a script and the two routes must not
	// drift: some failures a shell finds while parsing are *run*-time errors
	// to it — a `for` with a name that is not one — and carry a different
	// status from a syntax error. driver hands this the same answer it gives a
	// script, so one table decides both.
	//
	// Ours left `$?` where the last command put it, which is the shape a
	// missing status always has: a refused line reported the status of the
	// command *before* it, so a prompt drawing a failure indicator, and the
	// hooks a prompt hands `$?` to, read "the last thing succeeded" at the
	// exact moment it did not (#1299).
	ParseFailureStatus func(err error) int

	// Remark renders something the parser had to say about input it accepted
	// anyway — the whole line, ready to write, or empty for nothing to say.
	//
	// Nil says nothing, which is what a caller without a dialect gets and
	// what three of the four dialects say about everything. The one remark
	// there is belongs to the end of the input: a here-document whose
	// delimiter never arrived is accepted and run by every shell in the
	// panel, and bash warns about it — at a prompt as well as in a script,
	// measured. The script routes have said it since there were remarks; the
	// prompt had no way to (#1892).
	Remark func(rk syntax.Remark) string

	// AskAgainAfterARefusedToken keeps the continuation prompt for a construct
	// the parser has *refused*, rather than refusing it where it stands.
	//
	// The zero value refuses at once, which is what a caller without a dialect
	// gets and what three of the four panel shells do. It is not a fallback
	// chosen for being safe: a prompt that asks for another line after
	// `if; then` reads the next command as part of the construct it has
	// already refused, so the command a person typed next disappears (#1893).
	//
	// See [Shell.refusedForGood] for the measurement and for which failures
	// this is about — a token the grammar cannot take, never input that has
	// merely not finished.
	AskAgainAfterARefusedToken bool

	// EndOfInputInAConstructEndsTheSession leaves the session once the end
	// of input has finished a construct, rather than going round for one
	// more prompt. The zero value goes round, which is what every shell in
	// the panel but one does. See [Shell.afterTheEndOfInput] and
	// interp.Semantics.EndOfInputInAConstructEndsTheSession.
	EndOfInputInAConstructEndsTheSession bool

	// EndOfInputEndsAContinuedHeredocLine takes the end of input on a line a
	// backslash-newline continued inside an unquoted here-document's body as
	// the end of that line only. See [Shell.endsOnlyTheLine] and
	// interp.Semantics.EndOfInputEndsAContinuedHeredocLine.
	EndOfInputEndsAContinuedHeredocLine bool

	// EndOfInputEndsOneHeredocBody takes the end of input inside a
	// here-document's body as the end of that body only, so a second
	// document queued on the line is read next. See
	// [Shell.endsOnlyTheDocument] and
	// interp.Semantics.EndOfInputEndsOneHeredocBody.
	EndOfInputEndsOneHeredocBody bool

	// CommentsNeedTheOption names the option a `#` typed here has to have on
	// before it opens a comment. Empty is "nothing has to be on", which is
	// what a caller without a dialect gets and what three of the four panel
	// shells say. See interp.Semantics.PromptCommentsNeedTheOption for the
	// measurement and for which shell is the fourth.
	//
	// Asked per accepted line rather than once, for the reason the history
	// rules are read per line: the option is one a person can type, and
	// `setopt interactivecomments` that only took hold in the next session
	// is one they would believe was broken.
	//
	// A name rather than a bool because the state is the *shell's* and not
	// this session's. Answering it here would be a second shell disagreeing
	// with the first about what it was told — the same reason the history
	// rules go through [interp.Runner.DialectOption] rather than reading a
	// variable of their own.
	CommentsNeedTheOption string

	// CountSessionLines numbers each line by how many the session has read,
	// rather than starting every construct's text at line 1.
	//
	// One dialect names a line at a prompt at all, and it counts the session:
	// the second line typed is line 2, whether what it says about it is a
	// parse failure or a command it could not find. The other three name no
	// line there, so the number is invisible to them and the zero value keeps
	// the numbering a construct's own.
	//
	// It is the position the *parser* is given rather than a wording, which
	// is what makes the two routes agree: a diagnostic about the text as
	// written comes from the parse, and one about running it comes from the
	// tree's own positions, and only a number carried in at the parse reaches
	// both (#2022).
	//
	// **Vestigial since #4363, and left standing deliberately.** The parser is
	// told the session's line whatever this says, because the reading behind
	// the gate did not cover the case it was gating: it was measured on the
	// *prefix* of a diagnostic, and bash has a wording that **embeds** a line —
	// an unterminated construct at end of input names where it opened — so
	// every dialect but dash parsed each construct from line 1 and bash
	// reported the wrong place. The two numbers in that panel are two wordings
	// over one base; which of them a dialect writes is
	// Diagnostics.PromptLocation's.
	//
	// So this field now changes nothing, and removing it — and the
	// Diagnostics.PromptCountsTheSessionsLines axis behind it — is a decision
	// about whether those two questions are one, which is not what fixing the
	// base was. It stays until that decision is made, in the shape
	// dialect/bash's `extquote` note keeps.
	CountSessionLines bool

	// NumberEachInputFromOne gives the parser a base of 1 for every construct
	// typed, instead of the session line it began on. ksh93's: measured
	// 2026-10-05 through a pseudo-terminal, `echo $LINENO` typed three times
	// is 1, 1, 1 there and 1, 2, 3 in bash, zsh, dash and BusyBox ash. See
	// interp.Semantics.PromptNumbersEachInputFromOne (#6074).
	NumberEachInputFromOne bool

	// EchoTheLineWithoutATerminal writes each line this session read back to
	// the error stream, behind the prompt it was read at, where the input is
	// not a terminal.
	//
	// A terminal echoes a keystroke itself, so this is never read by the
	// editor's loop — only by the one that reads a pipe or a file, where the
	// line would otherwise never appear at all. The dialect's answer, since
	// the two shells that draw a prompt without a terminal disagree about
	// it: see interp.Semantics.PromptEchoesTheLineWhereThereIsNoTerminal.
	EchoTheLineWithoutATerminal bool

	// RefusedLineIsNotCounted leaves a line this prompt refused out of the
	// count of lines read. See [Shell.take] and
	// interp.Semantics.PromptRefusedLineIsNotCounted.
	RefusedLineIsNotCounted bool

	// ErrorDiscardsTheRestOfTheReadBlock throws away the rest of the block a
	// line was read from when that line is refused or given up over an
	// error, where ReadSize reads in blocks. See
	// interp.Semantics.PromptErrorDiscardsTheRestOfTheReadBlock.
	ErrorDiscardsTheRestOfTheReadBlock bool

	// ReadSize is how many bytes one read of input that is not a terminal
	// asks for, and zero for exactly one line and nothing past it — which is
	// what leaves the rest on the descriptor for a `read` typed at the
	// prompt. The editor a dialect keeps on a pipe answers it too, a byte at
	// a time (#6334). See
	// interp.Semantics.PromptReadSize.
	ReadSize int

	// EndOfInputEndsTheLine writes a newline after the last prompt when the
	// input that is not a terminal runs out. See
	// interp.Semantics.PromptEndOfInputEndsTheLine.
	EndOfInputEndsTheLine bool

	// PromptAgainForAnUnterminatedLine is the prompt drawn once more before
	// running a last line the input ended without a newline. See
	// interp.Semantics.PromptAgainForAnUnterminatedLine.
	PromptAgainForAnUnterminatedLine interp.UnterminatedLinePrompt

	// BackslashTheInputEndsOnIsLiteral parses a last line that the input
	// ended on a backslash as the end of the input, with no newline added,
	// so the dialect's own reading of that backslash applies. See
	// interp.Semantics.PromptBackslashTheInputEndsOnIsLiteral.
	BackslashTheInputEndsOnIsLiteral bool

	// EditorWithoutATerminal gives a session whose input is not a terminal a
	// line editor, so that `C-r`, the arrows and every other binding are read
	// as keys rather than as characters of the line.
	//
	// The dialect's answer, because the panel splits on it: measured, bash
	// 5.3.20 given `-i` on a pipe runs a reverse-i-search on `C-r` where zsh,
	// ksh93 and dash read the byte as text (#4249). See
	// interp.Semantics.EditorReadsKeysWhereThereIsNoTerminal, which is where
	// the transcripts are.
	//
	// What it does *not* turn on is raw mode: there is no terminal to take a
	// mode from, which is the whole of what the terminal was ever needed for.
	EditorWithoutATerminal bool

	// Leaving is what this session writes as it ends, after the last prompt
	// it drew and on the error stream. Empty writes nothing, which is what a
	// caller with no dialect gets and what four of the five panel shells do.
	//
	// Written for either way of ending — the input ran out, or a line ran
	// `exit` — because the shell that has one writes it for both, and both
	// loops do it through [Shell.leaving] so they cannot come to differ.
	Leaving string

	// EndOfInputRefused is what this session says when it refuses ^D on an
	// empty line, which it does only where the dialect names an ignore-EOF
	// setting and the setting is on — see EditorStyle.IgnoreEndOfInputOption.
	// Empty refuses nothing, whatever the setting says.
	EndOfInputRefused string

	// Style is what this dialect does to a prompt parameter's value before
	// it is drawn. The zero value draws it as it stands.
	Style PromptStyle

	// Editor is what this dialect draws while a line is being typed. The
	// zero value draws nothing of its own.
	Editor EditorStyle

	// KeyBindings is what a person has rebound, as a table from the bytes a
	// key sends to what it should do — one of this editor's actions, or the
	// name of one the shell performs itself. Nil — and an empty table — is a
	// session where every key does what the editor does by default, which is
	// what a caller without a `bindkey` gets.
	//
	// A function rather than a value because it is asked per keystroke: the
	// command that changes it is one a person runs at the prompt, and a value
	// read once at the start of a session would take effect on the next
	// shell. See bindings.go for what the editor does with it.
	//
	// **Asked for a keymap, which is what makes a command map live.** Both
	// shells with an editor keep a table per keymap, and both already accepted
	// bindings into the vi command map before this editor had a command mode
	// to read it in — so what was written there was stored and never fired.
	// The editor says which map it is in and the dialect answers for that one;
	// see Keymap, and vi.go for the mode itself.
	KeyBindings func(Keymap) map[string]Binding

	// ViEditing reports whether this session edits the vi way — whether
	// Escape leaves insert mode for a command mode, and whether
	// KeymapViCommand is ever asked for.
	//
	// Nil is a session with no command mode, which is what a front end that
	// has not said gets and what both dialects without a line editor are.
	//
	// **A dialect's answer and not the core's**, although the core has an
	// editing mode of its own. Measured under a pty: `bindkey -v` in zsh 5.9.2
	// turns the command mode on and leaves `set -o` reporting `vi off`, while
	// `set -o vi` in the same shell turns it on and reports it. Two commands,
	// one of which the core knows about, and either is enough — so the shell
	// has to be asked rather than the option read. In bash there is one
	// command and it is the option.
	//
	// A function for the reason KeyBindings is one: both spellings are
	// commands a person runs at the prompt.
	ViEditing func() bool

	// RunWidget runs one of the shell's own editing actions — a key bound to
	// something the shell was told about at run time rather than to one of
	// this editor's Widgets. It is given the line as the editor holds it and
	// answers with the line as the action left it; false is an action this
	// shell will not run, and leaves the line alone.
	//
	// Nil is a session where a key can only be bound to what this editor
	// does, which is what a front end that has not said gets. See
	// shellwidget.go, which carries the split and the two seams deliberately
	// not offered beside it.
	RunWidget func(ctx context.Context, name string, in Line) (Line, bool)

	// NamedWidgets is every widget a name reaches in this session, for
	// execute-named-cmd: the editor's own under the dialect's names for them,
	// and the shell's. A function for the reason KeyBindings is one — `zle
	// -N` is a command a person runs at the prompt. Nil names none.
	NamedWidgets func() map[string]Binding

	// TransformTermcap is what the editor writes in place of one of the
	// terminal-control sequences it would write, where the shell has asked to
	// see them under their termcap names. code is the name — `cd`, `ce`, `le`,
	// `LE` — and arg the count a counted one carries, empty for the others.
	// The second result is false where no transformation is installed, and
	// the sequence is then written as it stands. Nil is a shell with no such
	// seam. See termcaptransform.go.
	TransformTermcap func(ctx context.Context, code, arg string) (string, bool)

	// RunScheduled runs whatever the shell had set aside for a time that has
	// now passed. It is called once at every prompt, before the prompt is
	// drawn, in the terminal's own line discipline — the same place and the
	// same discipline a hook fires in, and for the same reasons. Nil is a
	// session with nothing that can be scheduled.
	//
	// **The moment is what this package contributes, and it is the whole of
	// it.** A shell that can put a command aside until a time needs somewhere
	// to notice that the time has come, and between one command and the next
	// is the only place that has one: a script has no such boundary and a
	// prompt is made of them. What a scheduled entry is, how its time was
	// spelled and what running it means are the dialect's, which is why this
	// hands back nothing and is told nothing.
	//
	// **Not while waiting for a key.** The shell being modeled fires an
	// elapsed entry from the *idle* read, so a command set aside for two
	// seconds runs two seconds later whether or not anybody types; here it
	// runs at the next prompt, which for an idle terminal is later — and for
	// a person who is typing, sooner is impossible either way.
	//
	// The idle read now exists — see WatchedDescriptors — and this still does
	// not use it, which is a decision and not an oversight. The editor waits
	// on more than the terminal only while a descriptor is actually armed, so
	// hanging a timer off that wait would fire a scheduled command on time in
	// a session that happened to have a watcher and late in one that did not.
	// Late in both is the answer a person can predict.
	RunScheduled func(ctx context.Context)

	// WatchedDescriptors is which descriptors, beside the terminal, this
	// editor should wait on while it waits for a key. Nil — and an empty list
	// — is a session that waits on the terminal alone, which is what a front
	// end without a way to arm one gets, and which is read exactly the way a
	// key was read before this seam existed.
	//
	// A function rather than a value for the reason KeyBindings is one: the
	// list is state that changes while the session runs, and a handler that
	// arms the next descriptor before it returns is the ordinary case.
	WatchedDescriptors func() []int

	// DescriptorReady is called when one of WatchedDescriptors has become
	// readable. It is given the line as the editor holds it and answers with
	// the line as it was left; false leaves the line alone and draws nothing.
	//
	// The same round trip RunWidget is, keyed on a descriptor rather than on a
	// key, and false means something different here: not "the shell declined"
	// but "the line is untouched and whatever was printed is the shell's
	// business". Measured, that is the common case — a descriptor callback in
	// the shell being modeled prints where the cursor was and does not redraw
	// — and the spelling that does want the line back is the exception. See
	// watchfd.go for the four measurements that shape this, and dialect/zsh
	// for what a shell calls the command that arms one.
	DescriptorReady func(ctx context.Context, fd int, in Line) (Line, bool)

	// History is how this dialect draws a search of the session's history and
	// what it declines to put in it. The zero value searches in the
	// substrate's own wording and filters nothing.
	History HistoryStyle

	// Hooks are the functions this dialect runs between commands — one
	// before every prompt and one before every line runs. The zero value is
	// a dialect with none, which is three of the four. See hooks.go, which
	// carries the measurement of when each fires, what it is told and what
	// it may not change.
	Hooks HookStyle

	// Mail is the mailbox check this dialect makes between prompts, and what
	// it says about one holding unread mail. The zero value makes no check at
	// all, which is what every dialect had before this one and is why the
	// fields are parameter *names* rather than a flag: a dialect that names
	// none of them watches nothing by having said nothing. See mailcheck.go,
	// which carries the measurement of the condition and the interval.
	Mail MailStyle

	// StartLine is called once before each new line is read, and not before a
	// continuation of one already begun.
	//
	// It exists for state a dialect keeps for the length of a line and must
	// not carry into the next — zsh's `region_highlight`, whose effect the
	// manual says "disappears as soon as the line is accepted". Nil is a
	// dialect with no such state, which is three of the four.
	//
	// Deliberately told nothing and answering nothing. What a line is made of
	// is this package's, and what a dialect keeps about one is the dialect's;
	// the only thing crossing here is the *moment*, which is the same reason
	// RunScheduled is shaped the way it is. Overloading that one instead was
	// the alternative and it would have tied "a command was put aside until a
	// time" to "a line began", which are unrelated facts that happen to share
	// an instant.
	StartLine func()

	// PastedTextStyle is what text a paste put in the line is drawn between,
	// asked fresh each time a paste or a yank marks some: zsh reads it out of
	// `zle_highlight`'s `paste` context, which a person changes at the
	// prompt. Nil is EditorStyle.PastedTextStyle and PastedTextStyleEnd,
	// which is every dialect but one (#6271).
	PastedTextStyle func() (on, off string)

	// Highlighter colors the line as it is typed. Nil draws it plainly, which
	// is what every shell in the panel does and what a front end that has not
	// said gets.
	//
	// **In-process only, and never a plugin.** It is asked on every keystroke,
	// which is the hot-path exclusion docs/design/plugins.md already writes
	// down, one step hotter than completion. See highlight.go, which carries
	// the measurement that decided the seam's shape and the reason this one
	// must not be generalized.
	//
	// Not a dialect's, and this one is not even a close call: measured, none
	// of the four colors a line as it is typed, so there is no disagreement
	// for a dialect field to record. UnclosedQuote is the highlighter this
	// package ships and the front end chooses its color.
	Highlighter Highlighter

	// PromptProviders contribute text to every prompt this session draws, in
	// order, before the prompt parameter's own text. Nil is a session whose
	// prompt is the prompt parameter and nothing else, which is what a front
	// end that has not said gets.
	//
	// Before rather than after, and that is the whole of the placement rule.
	// The prompt parameter is the person's own text and the cursor sits
	// immediately after it, so anything inserted between the two would move
	// the thing they are typing away from the thing they set. A provider that
	// wants a space before the prompt writes one.
	//
	// Not part of a dialect, for the reason Completers is not: a provider is
	// a code path and a dialect is a table of values. What a dialect says
	// about a prompt stays in PromptStyle, which is a table of what its codes
	// mean.
	//
	// Drawn once per command rather than once per keystroke, which is what
	// makes this a plausible plugin role later where completion is not. See
	// promptprovider.go for the cost and failure rules.
	PromptProviders []PromptProvider

	// Theme draws the whole prompt from a configuration rather than from the
	// prompt parameter. Nil is a session whose prompt is the parameter, which
	// is what a front end that has not said gets.
	//
	// It *replaces* rather than contributes: while it is drawing, PS1 is
	// neither read nor written and PromptProviders are not called. See
	// promptprovider.go, which carries why each of those is the way round it
	// is. A theme that answers false is not drawing, and everything below
	// happens exactly as it would with no theme wired.
	Theme PromptTheme

	// Transient is asked, as each line is accepted, what prompt to leave
	// behind in its place. Nil, or an answer of "", leaves the prompt as it
	// was drawn — which is what a front end that has not said gets.
	//
	// The point of it is scrollback: a session's history becomes its output
	// rather than twenty copies of a two-row frame. What decides the answer
	// is the front end's, not this package's, because the settings worth
	// having include one that depends on whether the previous command
	// changed directory — shell state, which repl does not read. See
	// transientprompt.go.
	Transient TransientPrompt

	// Completers are what answers Tab before this shell's own completion
	// does, in order. Nil is a session that completes the way the substrate
	// does, which is what a front end that has not said gets.
	//
	// Consulted in order, and **the first one with anything to say is the
	// whole answer** — the lists are not merged, and this shell's own
	// completer is last. See completers, where the rule is measured against
	// both shells that have a completion system.
	//
	// Not part of a dialect, and that is the substrate rule rather than a
	// preference. A dialect is a table of values, re-read as execution
	// proceeds; a completer is a code path, and a dialect that carried one
	// would be a dialect that could not be written as data. What a dialect
	// *does* say about completion stays where it is and stays a value —
	// EditorStyle.CompletionMatchesHiddenFiles is the shape that question has
	// to take. This field is the front end's, for the same reason `-plugin`
	// is cmd/sh's: it is a program's composition and not a shell's grammar.
	//
	// Called on the keystroke path. Read the note at the top of completer.go
	// before writing one that does I/O.
	Completers []Completer

	// RunCompletion asks this shell's own completion system what the word
	// under the cursor could become, by the name of the action a key's
	// binding named — see Binding.Candidates. Nil is a session whose shell
	// has no completion system of its own, which is three of the four.
	//
	// A dialect's seam and not a value, for the reason RunWidget is one: what
	// running it means is finding a widget's definition, publishing the word
	// under the parameters that shell names, calling the function and reading
	// back what it collected. All of that is the dialect's, and a table of
	// values cannot hold it.
	//
	// Asked **before** Completers and before this shell's own completion, and
	// never instead of either: nothing it returns is merged and nothing it
	// fails to return costs the word its other answers. See completerFor.
	//
	// With one exception: CompletionStopped, the answer of a completion that
	// stopped on an error, after which nothing else is asked and the line is
	// left alone (#6068).
	RunCompletion func(ctx context.Context, name string, c Completion) []Candidate

	// ListScrollPrompt is the line drawn under each page of a completion
	// listing too tall for the terminal, for where the listing stands, and
	// whether listings are paged at all. Paged, a listing is never asked
	// about first, however many matches it has. Nil, or false, is a session
	// whose listings are drawn whole — after asking, where there are enough
	// of them. zsh's is its LISTPROMPT parameter, read while zsh/complist
	// is loaded; see listscroll.go.
	ListScrollPrompt func(ListScrollView) (string, bool)

	// HistoryRecorders are told every line this session records, besides the
	// history file, which is always told too. Nil is a session whose history
	// is the file and nothing else.
	//
	// An addition rather than a replacement, and every one of them is told —
	// a recorder is not answering a question, so there is no winner to pick.
	// See historyseam.go, which carries the reasoning and the rules a line
	// has already passed by the time a recorder sees it.
	HistoryRecorders []HistoryRecorder

	// HistorySources supply lines this session can recall, before the history
	// file's. Nil is a session that recalls the file and nothing else.
	//
	// Asked once, in the order given, before the first prompt; their lines
	// are the older half of the walk. See historyseam.go.
	HistorySources []HistorySource

	// Clock is what a prompt with the time in it reads. Nil is the real one.
	Clock func() time.Time

	// Gate and Events are the session's policy and its observer, carried
	// straight through from the front end and used here for the one file
	// this package opens itself: the history. Both nil is what a shell
	// without a policy is, and costs a nil check.
	//
	// The values are the same ones the Runner holds — a session cannot be
	// gated for what a script does and ungated for what the prompt does, or
	// the boundary has a hole shaped exactly like `HISTFILE=/somewhere`.
	Gate   interp.Gate
	Events interp.Sink

	// Session identifies this run, and is the same string the Runner carries
	// and every event of this run is stamped with.
	//
	// It is here rather than made in this package because it is the *front
	// end's* identity for a run: what a prompt records about a command and
	// what the event stream records about the same command are two accounts of
	// one session, and two identities made independently would leave them
	// looking joinable and not being. Empty is a run the front end gave no
	// identity, which records fine and joins to nothing.
	Session string

	// PanicTrace prints the stack of an interpreter bug caught while running
	// a line, as well as the report that one was caught. The default is off
	// because a trace at a prompt scrolls the session away and buries the
	// line that said what happened.
	//
	// A field rather than an environment variable read here: this package is
	// a library in the same sense interp is, and a library that consults the
	// process is one two of them in one program cannot agree about. The front
	// end reads the variable and says so — see driver's panic.go.
	PanicTrace bool

	// counts are the running totals a prompt can draw. Set by the loops,
	// which are the only things that know a line has been accepted.
	counts *counts

	// hooks is what this session has already said about a hook it will not
	// fire, so it says it once. Set by Run, beside counts and for the same
	// reason: a Shell is copied by value and a notice given by a copy has to
	// count for the session.
	hooks *hookState

	// listSeen is the shell's own history list as this session last left it.
	// A pointer for the reason hooks is one. See historyfollow.go.
	listSeen *listSeen

	// mail is when this session last looked at its mailboxes. A pointer for
	// the reason hooks is one: Shell is copied by value and a check made
	// once has to stay made. See mailcheck.go.
	mail *mailState

	// capture is where the Runner's output goes when this session keeps
	// blocks — the same value the loops are handed, held here because one
	// caller is not in the block path at all. A hook prints through the
	// Runner's streams, which is the far end of a conduit a goroutine
	// forwards, so between a hook and the prompt drawn after it there is
	// something to wait for. See settled.
	capture *outputCapture

	// Name is what the shell calls itself, for a prompt that draws it —
	// bash's `\s`. Empty draws nothing, which is what a caller that has not
	// said gets.
	Name string
}

// inFile is the session's input as a descriptor, or nil where it is not one.
//
// Every question this package asks about the terminal goes through here, and
// each of the three already has an answer for nil: IsTerminal says no,
// terminalWidth says it does not know, and lookupTerminal has no name for it.
// So a reader that is not a file takes runPlain, which is the same route a
// pipe takes and the one this package has always had for it.
func (s Shell) inFile() *os.File {
	f, _ := s.In.(*os.File)
	return f
}

// startHistory loads what earlier sessions typed, for Run, and returns the
// editor's list of it. It sets the session's counts and list bookkeeping on
// the way, which is why it takes the Shell Run is running on by pointer.
func (s *Shell) startHistory(ctx context.Context) []string {
	// What earlier sessions typed. Loaded before the two loops part company,
	// because both of them number their prompts from where it left off:
	// measured, bash given `-i` on a pipe with three lines in HISTFILE draws
	// `!4 #1` at its first prompt, editor or no editor.
	// **Read again when the session ends**, and that is the point of asking
	// for it twice rather than carrying this one to the write: where a
	// session's lines go is decided by HISTFILE as it stands *then*, which a
	// session can have changed at the prompt. Measured 2026-09-23 on bash
	// 5.3.20 with two lines already in the file:
	//
	//	HISTFILE=        on exit the file is untouched — nothing is written
	//	HISTFILE=other   `other` gets this session's lines and the first
	//	                 file is left as it was
	//
	// This shell read the variable once, at startup, so a cleared HISTFILE
	// rewrote the file it used to name — which is a session asking not to be
	// recorded and being recorded anyway, and it is what the suite's inner
	// shells do on every one of their lines (#4177).
	hist := s.historyFile()
	// The file whole, for the dialect's list, and held to HISTSIZE for the
	// editor's. zsh numbers its events by everything it read, so an entry the
	// size dropped on the way in still moves the numbers on: with HISTSIZE=3
	// and a five-line file, `fc -l` lists the newest two as 4 and 5, where
	// seeding the held three numbered them from 1 (#5921, measured
	// 2026-10-04 on zsh 5.9.2). bash's seed counts nothing for what its size
	// drops, so the whole file seeds it to the same list as before.
	earlier, seed := s.starting(ctx, hist)
	if s.Runner != nil && s.Runner.HistorySkipsTheFile() {
		// A dialect whose startup files said not to: the lines read are
		// dropped before anything sees them (#5920). See
		// interp.Runner.SetHistorySkipsTheFile.
		earlier, seed = nil, nil
	}
	// And into the dialect's list, once, before either loop: `history`, `fc`
	// and every `!` reference read that one, and a session whose earlier
	// lines were only in the front end's answered a `history` with nothing
	// while the up arrow walked them (#4177). Seeded rather than recorded —
	// they are already in the file. See interp.Runner.SetHistorySeed.
	if s.Runner != nil {
		s.Runner.SeedHistoryEntries(seed)
		// And that this reader is the one filling that list, which is what
		// lets a builtin drop the line it is written on. Said here rather
		// than derived, exactly as the script's front end says it: the
		// answer is about who is recording, and until this session did, a
		// prompt was the state the flag was *false* for.
		s.Runner.SetHistoryListFilledByTheReader(true)
	}
	s.counts = &counts{history: len(earlier)}
	// Before the startup files' own lines are lost to it: a `.zshrc` that
	// read a second file with `fc -R` put those entries in the shell's list
	// ahead of the ones just seeded, and the editor walks that list rather
	// than the file alone (#5903).
	s.listSeen = &listSeen{}
	return s.startFollowing(earlier)
}

// Run reads, evaluates and prints until the input ends.
//
// It returns the status of the last command, which is what the shell exits
// with — the same thing a script's last command decides.
func (s Shell) Run(ctx context.Context) (int, error) {
	earlier := s.startHistory(ctx)
	s.hooks = &hookState{reported: map[string]bool{}, themeReported: map[string]bool{}}
	// The mail check's baseline is the session's start, not the epoch:
	// measured, mail already sitting unread in the box when the shell starts
	// is never announced. See mailcheck.go.
	s.mail = &mailState{last: time.Now()}
	// Where this session records a command and what came of it. Opened here
	// rather than in either loop so the two cannot disagree about whether a
	// session keeps blocks, which is the mistake beforeReading already
	// documents having been made once with what goes between lines.
	store := s.blocksStore()
	defer func() { _ = store.Close() }()
	// And what it keeps of what those commands printed, when the session asked
	// for it. Nil is the default, and the reason it is the default is that a
	// captured stream is not a terminal to the child on the other end of it —
	// see blocks.Capture.Stream.
	capture := s.captureOutput()
	s.capture = capture
	// Closed on the way out, so that whatever is still in the conduit reaches
	// the terminal before the process does anything else with it.
	defer capture.close()
	// What needs a terminal is **raw mode**, not the editor: the editor reads
	// bytes and a pipe delivers bytes. Measured 2026-09-22, bash 5.3.20 given
	// `--norc -i` with its input on a pipe reads a `C-r` as the search key,
	// draws the search to standard error and runs the line it recalls — so a
	// session on a pipe can have a line editor, and gating the editor on the
	// terminal is what left every editing key unread here (#4249).
	//
	// It is the dialect's answer and not this package's, because the panel
	// splits: the other three read every one of those bytes as text, and a
	// search where the shell prints `command not found: ^Rseeded-one` would be
	// this shell inventing a feature. See Shell.EditorWithoutATerminal.
	onTerminal := IsTerminal(s.inFile())
	if !onTerminal && !s.EditorWithoutATerminal {
		// A prompt without a terminal is not a mistake to refuse: every shell
		// in the panel, given `-i` on a pipe, still prints a prompt and runs
		// the lines — it only says that job control is off. For these three
		// the *editor* is what goes away, and runPlain reads the lines and
		// echoes them where the dialect says to.
		return s.runPlain(ctx, store, capture, earlier)
	}
	// So the terminal question below is about the *mode* alone. A nil state is
	// a session that never made one, and restore takes nil.
	var state *terminalState
	if onTerminal {
		var err error
		// The discipline is **captured and not changed**. Raw mode is taken by
		// the first read that wants a line editor, which is every read in four
		// dialects of five and none at all in a zsh started `+Z`. Taking it
		// here and handing it straight back is what lost a line the driver had
		// already written — see terminalFor (#4472).
		state, err = terminalFor(s.inFile())
		if err != nil {
			return 0, err
		}
		// Deferred rather than restored at each return: a panic here would
		// otherwise leave the terminal with echo off, which is a broken
		// terminal and not merely a crash.
		defer func() { _ = state.restore() }()
		// Raw mode takes the kernel's newline translation with it, so this
		// loop does it — see crlf. On the copy of the Shell this loop runs on,
		// which is what keeps it off the Runner's own streams (those are
		// written with the terminal in its own discipline, where the kernel is
		// still translating) and off the shell the caller handed in.
		//
		// **Only where a mode was taken, and only while it is on.** A pipe
		// never had the kernel's translation to lose, and measured, bash on
		// one writes plain line feeds: translating there would put a carriage
		// return in front of every one of them. The same holds within this
		// session for a read with no editor — the terminal is in its own
		// discipline there and is doing this itself.
		s.Out, s.Err = translatingWhile(s.Out, state.isRaw), translatingWhile(s.Err, state.isRaw)
	}
	// Registered after that, so the word this writes on the way out is
	// written through the same translation every other line of this loop is:
	// raw mode took the kernel's newline handling with it, and a bare line
	// feed would leave the shell's last word starting wherever the prompt
	// ended. After makeRaw too, so a session that never began says nothing.
	//
	// Skipped where the *editor* already wrote it, which is every session a
	// person ends with ^D: measured, the word goes on the row the last
	// prompt is on rather than under it, and the only place with the cursor
	// still on that row is the key that ended the read. See editor.stopped.
	// This is still the one site the word is decided at — the editor is
	// handed the same string — and every other way a session ends comes
	// through here.
	var wroteLeaving, withheld bool
	defer func() {
		if !wroteLeaving && !withheld {
			s.leaving()
		}
	}()

	// A command runs with the terminal back in its own line discipline, so
	// ^C then reaches the foreground process group as a signal — and this
	// shell is in it. Without a handler the shell dies with the command,
	// which is the one failure that would make a prompt unusable.
	//
	// Caught rather than ignored, and the difference matters: an ignored
	// signal is *inherited* across exec, so children would stop dying on ^C
	// too. A handler is reset to the default in a child, so the child still
	// dies and the shell still does not.
	sig, stop := catchInterrupt()
	defer stop()
	// And the interpreter asks the same handler what it heard, because a ^C
	// that arrives while the shell is running a loop of its own arrives *here*
	// — the shell holds the terminal, so the signal is this process's — and
	// interp installs no handlers of its own. Cleared on the way out: the
	// Runner is the caller's, and a hook left pointing at this session's
	// handler would outlive the handler.
	s.Runner.TakeInterrupt = sig.take
	defer func() { s.Runner.TakeInterrupt = nil }()

	// The wake an asynchronous segment publishes on, open for the length of
	// this session and taken down with it. Nothing at all in a session whose
	// theme does not publish, which is every session until one has a segment
	// that computes its answer somewhere else. See promptasync.go.
	signal, stopPublishing := s.publishing()
	defer stopPublishing()

	// And the wake a *finished job* pokes, open on the same terms and for the
	// length of the same session. Nothing at all in a session whose dialect
	// holds the notice until it is about to draw a prompt, which is four
	// dialects of five. See jobnotify.go.
	jobSignal, stopNotifying := s.jobNotifying()
	defer stopNotifying()

	// And the wake a window resize pokes, so the line is drawn at the new
	// width at once rather than at the next key (#5908).
	resizeSignal, stopResizing := resizeWaking()
	defer stopResizing()

	// And the session's own shell functions, reachable as prompt segments for
	// the length of this session. Here rather than where the theme is built,
	// because calling a function needs a context and a front end wiring a
	// theme has no moment with one in it.
	if theme, ok := s.Theme.(*Theme); ok {
		theme.useSession(s.segmentFunctions(ctx))
		defer theme.useSession(nil, nil)
	}

	ed := s.newEditor(ctx, state)
	s.wireWakes(ed, signal, resizeSignal, jobSignal)
	ed.history = earlier
	// And the seam that runs from the shell *to* the editor, which is this
	// one and no other: a command that hands a person a line to edit. Cleared
	// on the way out for the reason TakeInterrupt is — the Runner is the
	// caller's, and a hook left pointing at this session's editor would
	// outlive the editor. See lineread.go.
	s.Runner.EditLine = s.lineReader(ed)
	defer func() { s.Runner.EditLine = nil }()
	// What this session will write, which is not the same list as what it can
	// recall. The two used to be one — the new tail of the editor's history —
	// and they cannot be, because a dialect exists in which an ignored line is
	// still recallable and still not written. Kept here, so that the only
	// thing the file's contents depend on is what went into this slice.
	var added, addedAt []string
	defer func() {
		lines, at := s.toWrite(added, addedAt)
		if err := s.historyFile().save(ctx, earlier, lines, at, s.rewritesHistory()); err != nil {
			s.errf("%v\n", err)
		}
	}()
	record := s.recording(ed, &added, &addedAt)
	var pending strings.Builder
	// And what the editor draws again when the wake fires. After `pending`
	// exists, because a re-render has to know whether it is drawing the
	// prompt for a new command or for the rest of an unfinished one.
	ed.rerender = s.rerender(&pending)
	ed.promptAgain = s.promptAgain(&pending)
	ed.prebuffer = pending.String
	for {
		// Whether this read has a line editor at all, asked once per read
		// because the option that decides it is one a person can type — see
		// EditorStyle.RunsUnderTheOption. Before the mark below as well as
		// before the read: the mark is something the editor draws, and a
		// session without one draws none of it.
		editing := !s.editorIsOff()
		// And the discipline this read wants, taken here rather than held for
		// the session: raw where there is an editor to draw the line, the
		// terminal's own where there is not. Before anything is written,
		// because what the translation above owes depends on it.
		s.holdTerminal(state, editing)
		s.beforeThePrompt(ed, editing, pending.Len() == 0)
		drawn := s.beforeReading(ctx, state, &pending)
		// After the prompt hooks, which may assign `$TERM`, and before the
		// read, which is what asks whether to bracket a paste.
		s.takeUpTheTerminal()
		// And whether it can move the cursor at all. See nomotion.go.
		ed.noMotion = s.cannotMoveTheCursor()
		ed.motion = s.terminalMotion()
		if s.Runner.Exited() {
			// A prompt hook called `exit`. Measured, zsh's session ends
			// there and draws no prompt, so this one does not read a line.
			return s.status(), nil
		}
		// After the prompt hooks, because a hook is a place a list is read
		// into as well — and before the read, which is what walks it.
		s.followTheList(ed)
		line, wrote, err := s.readOne(ctx, ed, state, editing, drawn, sig)
		wroteLeaving = wrote
		// A seed belongs to the read it was set for and to no later one: the
		// next prompt after a verified line is an empty one whichever way
		// this read ended, ^C included. Cleared here rather than on each way
		// out below, because there are five of them.
		ed.lineStart = lineStart{}
		switch {
		case errors.Is(err, ErrEditAgain):
			// The command so far, taken back to be edited as one line at
			// the main prompt. See pushLineOrEdit.
			s.abandon(&pending)
			ed.lineStart = lineStart{seeded: true, text: ed.editAgainText}
			continue
		case errors.Is(err, ErrBroken):
			// A line given up without running, and anything pending with
			// it: the status is 1 whatever it was. See ErrBroken.
			s.Runner.SetExitStatus(1)
			s.abandon(&pending)
			continue
		case errors.Is(err, ErrEndOfInputRefused):
			// ^D refused, the way bash refuses it: what was pending is
			// complained about as the end of input would have complained,
			// and given up, and the refusal is said on a row of its own
			// before a fresh prompt. Measured 2026-10-06, bash 5.3.20 under
			// `set -o ignoreeof`, `for x in 1` then ^D at `> `: the syntax
			// error, then `Use "exit" to leave the shell.`, then the
			// prompt (#6239).
			s.refuseEndOfInput(state, &pending)
			continue
		case errors.Is(err, ErrInterrupted):
			// ^C abandons whatever was half-typed, including the earlier
			// lines of an unfinished construct — which is the whole point of
			// it at a continuation prompt.
			// The status is already settled: the read asked answerInterrupt
			// before it gave the line up.
			s.abandon(&pending)
			continue
		case errors.Is(err, io.EOF):
			again, withhold := s.atEndOfInput(ctx, state, store, capture, &pending)
			if again {
				continue
			}
			withheld = withhold
			return s.status(), nil
		case err != nil:
			return s.status(), err
		}
		// History expansion, before anything has looked at the line: `!!`
		// is the previous command, `!$` its last word, `^old^new^` the
		// previous command with one word changed. Per physical line and not
		// per accepted construct, which is where bash does it — a `!!` on
		// the second line of a `for` loop is expanded when that line is read
		// — and before the parser, because the expansion decides what the
		// parser is given (#3093).
		expanded, outcome := s.expanded(line, ed.history, ed.remember)
		switch outcome {
		case dropLine:
			// A reference nothing matched, or a `:p` that asked to see the
			// expansion and run nothing. Either way the construct in hand is
			// abandoned the way ^C abandons it: measured, bash draws a fresh
			// prompt rather than a continuation one.
			s.abandon(&pending)
			continue
		case verifyLine:
			// `shopt histverify`: the expansion is drawn back on the editing
			// line and the person decides. The construct in hand is **kept**
			// — measured, a `!!` verified inside a half-typed `for` loop is
			// redrawn at `> ` and the loop goes on — so nothing is reset, and
			// the end-of-input key keeps a prompt's meaning rather than a
			// command's, so `^U` then `^D` still ends the session.
			ed.lineStart = lineStart{seeded: true, text: expanded, endOnEndOfInput: true}
			continue
		case runLine:
			line = expanded
		}
		// Counted here rather than per line read. A construct typed over
		// four lines is one entry in the history and one command, which is
		// what bash draws: `: x`, a for loop, `: y` numbered 1, 2, 3 and not
		// 1, 5, 6. accept already keeps the history that way — it remembers
		// the whole accumulated text as one line — and only the numbering
		// disagreed with it.
		stmts, text, ready, perr := s.take(&pending, record, line)
		if !ready {
			continue
		}
		if perr != nil {
			// Remembered but not run, and the two numbers say so: measured,
			// bash draws `!3 #2` at the prompt after a line that would not
			// parse.
			//
			// Not a block either, and for the same reason it is not a command:
			// nothing ran. The store records what a shell did, and a line the
			// parser refused never became something it could do.
			//
			// The status is the refusal's, though, and that is the half this
			// loop used to leave out — see refused.
			s.errf("%s", s.report(perr))
			s.refused(perr)
			continue
		}
		// A command ran, which is what starts the count of refused ^D again
		// in both shells that keep one — and an empty line is not one.
		// See EditorStyle.IgnoreEndOfInputOption.
		if len(stmts) > 0 {
			ed.refusedInARow = 0
		}
		b := s.beginBlock(text)
		done := s.run(ctx, state, text, stmts)
		s.closeBlock(ctx, store, capture, b)
		if s.interrupted(sig) {
			// The terminal echoed `^C` where the cursor was and left it
			// there, so the next prompt would land on top of it.
			s.write("\n")
		}
		if done {
			return s.status(), nil
		}
	}
}

// wireWakes hands Run's editor the three wakes it waits on beside the
// keyboard. Any of them may be nil, for a session that has no such wake.
func (s *Shell) wireWakes(ed *editor, signal, resizeSignal *promptSignal, jobSignal *jobWake) {
	if signal != nil {
		ed.wake, ed.woke = signal.fd, signal.drain
	}
	if resizeSignal != nil {
		ed.resizeWake, ed.resizeWoke = resizeSignal.fd, resizeSignal.drain
		ed.resized = func() {
			// `$COLUMNS` and `$LINES` follow the window, as they do at a
			// prompt, before the prompt that may read them is rendered.
			s.trackWindowSize()
		}
	}
	if jobSignal != nil {
		ed.jobWake, ed.jobWoke = jobSignal.fd, jobSignal.drain
		ed.jobNotices = s.reportingFinishedJobs()
	}
}

// beforeThePrompt is what Run does to the editor ahead of each prompt's
// hooks: mark unfinished output and decide the word ^D leaves with. fresh
// says the prompt is for a new command rather than a continuation.
func (s Shell) beforeThePrompt(ed *editor, editing, fresh bool) {
	if fresh {
		// The last thing done about the previous command's output, and
		// done before the prompt hooks rather than after them — measured;
		// see markUnfinished. A continuation prompt marks nothing: the
		// newline the terminal echoed already ended the row.
		if editing || s.Editor.MarksUnfinishedOutputWithoutTheEditor {
			// And with no editor too, in the shell that marks then. See
			// EditorStyle.MarksUnfinishedOutputWithoutTheEditor.
			ed.markUnfinished()
		}
		// And the word this session leaves with is this read's to write,
		// because ^D here is the end of the session.
		ed.leaving = s.Leaving
	} else {
		// At a continuation prompt it is not. Measured 2026-09-21,
		// `PS1='P> '` and `PS2='> '`, `for i in 1` and then ^D: bash
		// 5.3.20 writes the complaint about the construct the input ran
		// out inside first and the word after it, so the word is not
		// what ends this row.
		ed.leaving = ""
	}
}

// readOne is one read at Run's prompt, with or without the line editor, and
// whether it wrote the word the session leaves with.
func (s *Shell) readOne(
	ctx context.Context, ed *editor, state *terminalState, editing bool, drawn drawnPrompt, sig *interrupts,
) (line string, wroteLeaving bool, err error) {
	// A ^C during this read is the prompt's, and is answered for the
	// length of the read only: the same editor serves a command that
	// asks a person for a line, and that read is not a prompt.
	ed.answerInterrupt = func() bool { return s.answerInterrupt(ctx, state, editing) }
	// And a ^D on an empty line is the prompt's to refuse, for the same
	// length and the same reason.
	ed.endOfInputRefusals = s.endOfInputRefusals()
	if editing {
		line, err = ed.readLine(drawn)
		// Whether that read wrote the word this session leaves with, which
		// is the end-of-input key and nothing else. Taken per read rather
		// than accumulated: a ^D a stopped job held the session through
		// wrote it and left the session running, and the `exit` typed
		// afterwards has its own word to write.
		wroteLeaving = ed.wroteLeaving
	} else {
		line, err = s.readWithoutTheEditor(state, ed, drawn, sig)
		// And a read with no editor in it wrote nothing on its way out,
		// whatever the read before it did. Said rather than left over:
		// a ^D held back for a stopped job sets the flag and leaves the
		// session running, so the value does not belong to the session.
		wroteLeaving = false
	}
	ed.answerInterrupt = nil
	ed.endOfInputRefusals = nil
	return line, wroteLeaving, err
}

// atEndOfInput answers the end of input at Run's prompt. again means the
// session goes on reading; otherwise it ends, and withhold says the word it
// leaves with is not written.
func (s *Shell) atEndOfInput(
	ctx context.Context, state *terminalState, store *blocks.Store, capture *outputCapture, pending *strings.Builder,
) (again, withhold bool) {
	if s.heldForJobsAtExit(state) {
		// The end of input is a request to leave, and a shell with a
		// stopped job answers it the way it answers `exit`: it says so
		// and stays. The session goes on rather than returning, so a
		// second ^D is what actually ends it.
		return true, false
	}
	if s.endsOnlyTheLine(pending) || s.endsOnlyTheDocument(pending) {
		return true, false
	}
	unfinished := strings.TrimSpace(pending.String()) != ""
	stmts, text, heredoc, perr := s.endOfInputHow(pending)
	switch {
	case perr != nil:
		s.errf("%s", s.report(perr))
		s.refused(perr)
	case len(stmts) > 0:
		b := s.beginBlock(text)
		s.run(ctx, state, text, stmts)
		s.closeBlock(ctx, store, capture, b)
	}
	if unfinished && !s.Runner.Exited() {
		ends, word := s.afterTheEndOfInput(perr != nil, heredoc)
		if !ends {
			return true, false
		}
		return false, !word
	}
	return false, false
}

// run executes the statements of one accepted line, reporting whether the
// shell should stop.
//
// The terminal goes back to its own line discipline first. A command is not
// the editor: it may want echo, it may want ^C to interrupt it, and it will
// print lines that need the terminal translating them.
func (s Shell) run(ctx context.Context, state *terminalState, typed string, stmts []*syntax.File) bool {
	// An interrupt still pending when a typed line starts belongs to the line
	// before it — interrupted drops what is left when that line ends, and
	// this drops what arrived after: the signal a dying foreground program
	// shared with the shell reaches the interpreter's flag through two
	// goroutines, and on a loaded machine that can be after the program has
	// been reaped and the line is over (#5923). A ^C typed at the prompt is
	// never one of these: the editor reads it as a byte, and the read without
	// an editor has the terminal hand it over as one.
	if s.Runner.TakeInterrupt != nil {
		s.Runner.TakeInterrupt()
	}
	var done bool
	s.inLineDiscipline(state, func() { done = s.runStmts(ctx, typed, stmts) })
	return done
}

// inLineDiscipline runs f with the terminal in its own line discipline, and
// puts raw mode back afterwards.
//
// Three things need it and they need exactly the same thing: a command, the
// interpreter's warning about stopped jobs, and a hook — each is the shell
// speaking to the person or handing the terminal to something that will,
// rather than the editor drawing a line. Raw mode has OPOST off, so a newline
// written under it is a line feed and nothing else, and the next thing drawn
// starts wherever the last one ended.
//
// One helper rather than three copies, because the copies were the bug: the
// second one existed before this and the third would have been written without
// the restore, which is precisely the failure it prevents.
//
// A nil state is a session with no terminal to hand back — runPlain's — and
// there f simply runs.
func (s Shell) inLineDiscipline(state *terminalState, f func()) {
	if state == nil {
		f()
		return
	}
	// Only where the discipline is actually off. A read with no editor behind
	// it has already handed the terminal over, and a restore-and-retake around
	// f there would be this loop taking raw mode for the length of a hook —
	// which is the state the session is deliberately not in.
	raw := state.isRaw()
	if raw {
		if err := state.restore(); err != nil {
			s.errf("%v\n", err)
		}
	}
	signaled, stopped := s.unsettledEnds()
	defer func() {
		// **Nothing may still be on its way to the terminal when OPOST goes
		// off again.** A command's output does not always go straight to the
		// terminal: under a block store it goes through a pseudo-terminal
		// whose own output discipline is off, and a goroutine copies that to
		// the real one. So the command returning is not the same event as its
		// last bytes arriving, and re-entering raw mode between the two sends
		// the tail out with the newline translation already gone — a bare
		// line feed, and the next prompt drawn wherever the output ended.
		//
		// That is the failure this helper exists to prevent, arriving by the
		// one path the restore alone did not cover. The wait is here rather
		// than in a fourth copy of the helper because the other two callers
		// already do it inside their own f — a hook's output is waited for
		// by settled, before the terminal is handed back — and the command's
		// own output was the one nobody waited for. It was waited for, in
		// closeBlock, a few instructions after this defer had already put
		// raw mode back.
		//
		// It waits on the conduit's in-band mark rather than for quiet, so
		// it is proof and not a pause, and it keeps what was captured: the
		// block that records the output is read after this, and draining by
		// emptying would lose every command's body from the store.
		s.drained()
		// And whatever these streams last wrote is no longer what the
		// terminal last saw, because f is precisely the window in which
		// something else was writing to it — see crlf.forget.
		s.forgetWhatTheTerminalSaw()
		// The settings f left behind become the ones handed back from now
		// on, or the old ones go back now. See settleTerminal.
		s.settleTerminal(state, signaled, stopped)
		if raw {
			if err := state.takeRaw(s.flowControl()); err != nil {
				s.errf("%v\n", err)
			}
		}
	}()
	f()
}

// settleTerminal decides what happens to the terminal settings something
// left behind while it had the terminal: they are kept, or the settings from
// before it are put back. signaled and stopped are Runner.UnsettledEnds from
// before it ran.
//
// Kept unless the terminal is frozen (zsh's `ttyctl -f`), a command was
// suspended by a stop, or a command was ended by a signal in a dialect that
// does not keep what a signal left. See EditorStyle.KeptCanonical for the
// measurements (#6105).
func (s Shell) settleTerminal(state *terminalState, signaled, stopped int) {
	if state == nil || s.Runner == nil {
		return
	}
	nowSignaled, nowStopped := s.Runner.UnsettledEnds()
	keep := !s.Runner.TerminalFrozen && nowStopped == stopped &&
		(nowSignaled == signaled || s.Editor.KeepsWhatASignalLeft)
	var err error
	if keep {
		err = state.keep(s.Editor.KeptCanonical, s.Editor.KeptEcho)
	} else if !state.isRaw() {
		err = state.mode.Restore()
	}
	if err != nil {
		s.errf("%v\n", err)
	}
}

// unsettledEnds is the runner's counts, or none with no runner.
func (s Shell) unsettledEnds() (signaled, stopped int) {
	if s.Runner == nil {
		return 0, 0
	}
	return s.Runner.UnsettledEnds()
}

// holdTerminal puts the terminal into the discipline the next read wants.
//
// One call rather than a restore here and a makeRaw there, because the two
// directions are the same decision and a session that took only one of them
// would be a shell whose editor came back on and never got its terminal.
// Nothing at all for a session with no terminal, and nothing where the mode is
// already the one asked for.
func (s Shell) holdTerminal(state *terminalState, raw bool) {
	if state == nil || state.isRaw() == raw {
		return
	}
	var err error
	if raw {
		err = state.takeRaw(s.flowControl())
	} else {
		err = state.restore()
	}
	if err != nil {
		s.errf("%v\n", err)
	}
}

// interrupted reports whether the line that just ran was ended by a ^C, which
// is what the next prompt has to start on a line of its own for.
//
// Two questions rather than one, and the second is the load-bearing half. The
// shell only *hears* the signal while it still holds the terminal — a builtin,
// a loop of its own. An external command runs in a process group the ^C goes
// to instead, and this shell is not in it, so there the interrupt is visible
// only in what the command died of. Asking the first question alone put the
// prompt on top of the `^C` for every real command from the moment job control
// started handing the terminal over.
//
// And whatever the interpreter was offered and did not take is dropped here,
// because the line it arrived during is over. With job control off a
// foreground program runs in the shell's own process group, so a ^C that ends
// it reaches the shell as well; nothing in the line is left to ask for it,
// and left pending it ended the *next* line's first command instead — which
// printed nothing and left 130 (#5923). Measured 2026-10-04 through a pty,
// `/bin/sleep 5` and ^C with `unsetopt monitor` (zsh 5.9.2) and `set +m`
// (bash 5.3.20): the next line runs and reads 130.
func (s Shell) interrupted(sig *interrupts) bool {
	sig.take()
	return sig.took() || s.Runner.LastCommandWasInterrupted()
}

// heldForJobsAtExit asks the interpreter whether the end of input should end
// the session, with the terminal in its own line discipline while it answers.
//
// The discipline is the whole reason this is not the call written inline. The
// warning is the interpreter's to word and to write, and it writes it to the
// session's error stream — which here is a terminal in raw mode, where OPOST
// is off and a newline is a line feed and nothing else. The next prompt then
// starts wherever the message ended, twenty-three columns in. Restoring for
// the length of it is the same thing running a command does, and for the same
// reason: this is the shell speaking to the person rather than drawing a line.
func (s Shell) heldForJobsAtExit(state *terminalState) bool {
	var held bool
	s.inLineDiscipline(state, func() { held = s.Runner.HoldsExitForJobs() })
	return held
}

// refuseEndOfInput is the session's half of a refused ^D: anything pending is
// reported the way the end of input reports it and then dropped, and the
// refusal is written on the error stream. In the terminal's own line
// discipline, for the reason heldForJobsAtExit is.
func (s Shell) refuseEndOfInput(state *terminalState, pending *strings.Builder) {
	s.inLineDiscipline(state, func() {
		if pending.Len() > 0 {
			if _, _, perr := s.endOfInput(pending); perr != nil {
				s.errf("%s", s.report(perr))
				s.refused(perr)
			}
		}
		s.errf("%s\n", s.EndOfInputRefused)
	})
	s.abandon(pending)
}

// endOfInputRefusals is the live reading of the dialect's ignore-EOF setting:
// how many ^D on an empty line it refuses, and whether it refuses any. Nil
// where the session has nothing to say or no setting to read.
//
// A closure for the reason listQueryThreshold is one: `IGNOREEOF=3` typed at
// the prompt takes effect on the next ^D.
func (s Shell) endOfInputRefusals() func() (int, bool) {
	if s.EndOfInputRefused == "" || s.Runner == nil {
		return nil
	}
	if name := s.Editor.IgnoreEndOfInputParameter; name != "" {
		return func() (int, bool) {
			value, ok := s.Runner.GetVar(name)
			if !ok {
				return 0, false
			}
			return endOfInputCount(value, s.Editor.EndOfInputRefusals), true
		}
	}
	if name := s.Editor.IgnoreEndOfInputOption; name != "" {
		return func() (int, bool) {
			return s.Editor.EndOfInputRefusals, s.dialectOption(name)
		}
	}
	return nil
}

// endOfInputCount reads an ignore-EOF parameter's value as a count: a value
// of digits alone is that count, and anything else — empty, signed, padded,
// with a letter in it — is the dialect's default. Measured; see
// EditorStyle.IgnoreEndOfInputOption.
func endOfInputCount(value string, otherwise int) int {
	if value == "" {
		return otherwise
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return otherwise
		}
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		// Digits past what an int holds: more than anybody could press.
		return math.MaxInt
	}
	return n
}

// leaving writes the dialect's word for the end of a prompt session, on the
// error stream and after the last prompt the session drew.
//
// One function for both loops, deferred in each, because the two ways a
// session ends are not two answers: measured, the shell that writes a word
// here writes the same one whether the input ran out or a line ran `exit`.
// Writing it at each return instead would be five sites in one loop and four
// in the other, and the first one anybody forgot would be a session that
// ended quietly for a reason nobody could see from the code.
//
// Nothing at all for a dialect with no word for it, which is four of the five
// and the zero value — so a caller with no dialect pays a compare.
func (s Shell) leaving() {
	if s.Leaving == "" || (s.Runner != nil && s.Runner.LeavingWordWithheld()) {
		// The second: a builtin that ends the shell and says nothing, which
		// is bash's `logout`. See interp.Runner.WithholdLeavingWord.
		return
	}
	s.errf("%s\n", s.Leaving)
}

// runStmts executes the statements of one accepted line, reporting whether the
// shell should stop. Without a terminal there is nothing to hand back, which
// is the only difference between this and run.
//
// This is where a session survives an interpreter bug, and the unit is the
// line because the line is what a person typed: one bad line costs that line
// and the shell keeps its variables, its functions, its jobs and its
// directory. Here rather than in either loop, so that the editor's loop and
// the piped one cannot disagree about it — and inside run's restore, so the
// report is written with the terminal in its own line discipline, exactly as a
// command's own output is. interp goes on panicking, which is correct for a
// library; see internal/panicguard.
func (s Shell) runStmts(ctx context.Context, typed string, stmts []*syntax.File) (done bool) {
	done, _ = s.runStmtsGivingUp(ctx, typed, stmts)
	return done
}

// runStmtsGivingUp is runStmts, saying as well whether the line was given up
// over an error, which the loop without an editor needs to know: see
// interp.Semantics.PromptErrorDiscardsTheRestOfTheReadBlock.
func (s Shell) runStmtsGivingUp(ctx context.Context, typed string, stmts []*syntax.File) (done, gaveUp bool) {
	// The command hook fires here: after the line was read and before any of
	// it runs, which is what it is for, and inside run's restore so that what
	// it prints reaches a terminal in its own line discipline. Nothing fires
	// for a line with nothing in it — measured, an empty line draws a prompt
	// and runs no `preexec` — and nothing fires for a line the parser
	// refused, which never reaches here at all.
	if len(stmts) > 0 {
		s.fireBeforeCommand(ctx, typed, stmts)
		s.settled()
		if s.Runner.Exited() {
			return true, false
		}
	}
	if s.guard().Do(func() { done, gaveUp = s.runEach(ctx, stmts) }) {
		// The line never finished, so it has no status of its own and must
		// not keep the one before it: `$?` says it failed, and the `&&` on
		// the next line reads it the way it reads any other failure.
		s.Runner.SetExitStatus(panicguard.Status)
		return false, false
	}
	return done, gaveUp
}

// guard is what a typed line is run behind.
func (s Shell) guard() panicguard.Guard {
	return panicguard.Guard{Name: s.Name, Err: s.Err, Trace: s.PanicTrace}
}

// runEach is runStmts without the guard around it.
//
// **A fatal error in what was typed costs the line and not the session.** A
// prompt is a boundary in the same sense a file is: the text a person just
// gave the shell is one unit of input, and an error in it ends *that* and asks
// for the next line. Measured through a pseudo-terminal, one keystroke at a
// time, with `set -u` and `echo X${NOPE}`: bash 5.3, zsh 5.9.2, ksh93u+ **and
// dash** all print the diagnostic and draw the next prompt, and so does every
// other fatal expansion asked — `${x?word}`, `${x:?word}`, a division by
// zero, a substitution that will not read, a readonly reassignment where the
// dialect calls one fatal. This shell ended the session for all of them, in
// all four dialects, so one mistyped variable name under `set -u` closed the
// terminal (#1124).
//
// The **third site** of the boundary #1104 built, and the same mechanism:
// `.` and `eval` are the first — see Semantics.FatalErrorEndsBorrowedTextOnly
// — and a startup file the second, in driver.startup. Not a new one, which is
// what made this a call rather than a design: interp.Runner.GiveUpTheLine.
//
// The axis it answers differently is `${x?word}`. Two dialects document that
// operand as ending the shell and do end it in a script; at a prompt all four
// draw the next prompt, so this site asks nothing where the other two ask
// (#1122). Whether the *borrowed text* boundary caught it first is beside the
// point here: an error that reached this line ends the line whichever
// dialect it is.
//
// It deliberately catches only an *error*. `exit` is not one: `exit`, `exit 7`
// and `eval 'exit 7'` all end the session in every shell measured, and so does
// errexit firing — `set -e` then `false` is a session gone in all four —
// which is exactly what these calls do not catch.
//
// gaveUp says the line ended at such an error.
func (s Shell) runEach(ctx context.Context, stmts []*syntax.File) (done, gaveUp bool) {
	for _, st := range stmts {
		if err := s.Runner.RunPart(ctx, st); err != nil {
			// Refused rather than silently skipped, the same way the script
			// driver does it.
			s.errf("%v\n", err)
			return false, false
		}
		if s.Runner.EndTheTypedLineOnAReturn() {
			// A `return` with nothing to return from: the rest of the line
			// goes, and either the session or nothing else does. See
			// interp.Runner.EndTheTypedLineOnAReturn (#6717).
			return s.Runner.Exited(), false
		}
		if s.Runner.GiveUpTheLine() {
			// An error the line gave up over. The status it left behind is
			// the line's status, exactly as a command's own failure would
			// be, and the statements after it in the same line are not run:
			// what a person typed is the unit, and the unit is over.
			return false, true
		}
		if s.Runner.Exited() {
			return true, false
		}
	}
	return false, false
}

// beforeReading is everything that happens between one line and the next: what
// to say about the jobs, and what to prompt with.
//
// One place, used by both loops. They differ in how a line is read and in
// nothing else that happens first, and having written this twice is how the
// editor's copy came to be the one nothing exercised.
//
// A drawnPrompt rather than the text, and here rather than in the editor,
// because both loops write it: the markers a dialect's non-printing codes
// leave behind have to come out whether or not there is a terminal to draw on,
// and a second place that turned a rendered prompt into bytes would be a
// second place to forget.
//
// PS2 is read exactly as PS1 is, which is measured rather than assumed: with
// PS2 set to a prompt of codes, bash 5.3.15 and 3.2.57 drew the user, the
// directory, the privilege character and a bracketed color at the
// continuation prompt, zsh 5.9.2 drew the same from its own language, and both
// re-ran a command substitution in it.
func (s Shell) beforeReading(ctx context.Context, state *terminalState, pending *strings.Builder) drawnPrompt {
	continuing := pending.Len() > 0
	// Before anything else, and not on a continuation: what this clears is
	// kept for the length of a line, and a construct still asking for more
	// text is the same line.
	if !continuing && s.StartLine != nil {
		s.StartLine()
	}
	// Before anything is drawn, because the prompt itself may be written
	// against $COLUMNS — a right-aligned segment is the usual reason a
	// startup file asks for this at all — and a prompt drawn from last
	// window's width is the one visible symptom the option exists to stop.
	_, cols := s.trackWindowSize()
	s.reportFinishedJobs(continuing)
	// After the notices and before the prompt is expanded, which is the
	// order measured — see hooks.go. In the terminal's own line discipline,
	// for the reason heldForJobsAtExit is: a hook is a shell function and
	// its output goes to the Runner's streams, which nothing here translates,
	// so a newline written in raw mode would leave the next line where the
	// last one ended.
	s.inLineDiscipline(state, func() {
		s.reportUnfiredHooks()
		s.reportThemeProblems()
		s.runElapsed(ctx)
		s.fireBeforePrompt(ctx, continuing)
		s.settled()
	})
	// The contributions and the parameter are rendered and then measured
	// together, in one drawPrompt, because the markers that say "none of this
	// is a column" have to be taken out of both and the count has to cover
	// both. Two drawnPrompts added together would be a text of two halves and
	// a width of one.
	return s.promptHalf(continuing, cols)
}

// promptHalf is the prompt itself: what the theme draws, or the parameters
// rendered and measured, with no hook fired and no window asked about.
//
// The part of beforeReading that `zle reset-prompt` runs again part-way
// through a line — see Shell.promptAgain.
func (s Shell) promptHalf(continuing bool, cols int) drawnPrompt {
	if drawn, drawing := s.themedPrompt(continuing, cols); drawing {
		return drawn
	}
	var drawn drawnPrompt
	if continuing {
		drawn = drawPrompt(s.contributed(true, cols) + s.prompt("PS2", or(s.Style.DefaultContinued, "> ")))
	} else {
		drawn = drawPrompt(s.contributed(false, cols) + s.prompt("PS1", or(s.Style.Default, "$ ")))
	}
	s.parameterRight(&drawn, continuing)
	return drawn
}

// parameterRight fills in the right half of a prompt drawn from the
// parameters, from the ones the dialect names for it.
//
// zsh's `RPS1` and `RPROMPT`, and `RPS2` and `RPROMPT2` at a continuation —
// see interp.PromptStyle.RightPrompt. Read and rendered exactly as PS1 is,
// because it is: measured against zsh 5.9.2, `%F{red}%n%f`, `%{…%}` and
// `%h` in `RPS1` draw what they draw on the left, and the `%{ %}` is what
// keeps the escapes out of the width it is placed by. Until #5893 nothing
// read these at all, and only a theme ever filled the right half.
//
// Unlike the theme, a continuation line has one: measured, `RPS2` is drawn
// beside `dquote> ` and nothing is drawn there when only `RPS1` is set.
func (s Shell) parameterRight(drawn *drawnPrompt, continuing bool) {
	if s.Runner == nil || !s.rightPromptReachable() {
		return
	}
	names := s.Style.RightPrompt
	if continuing {
		names = s.Style.RightContinued
	}
	for _, name := range names {
		if v, ok := s.Runner.GetVar(name); ok && v != "" {
			drawn.setRight(s.render(v), s.rightIndent())
			return
		}
	}
}

// rightIndent is how many columns a right prompt keeps clear of the
// right-hand edge: the dialect's parameter for it if that is set, and 1
// otherwise. See interp.PromptStyle.RightIndent.
//
// Measured against zsh 5.9.2: `ZLE_RPROMPT_INDENT=0` draws into the last
// column, 3 leaves three empty, and -2 draws as 0 does.
func (s Shell) rightIndent() int {
	if s.Runner == nil || s.Style.RightIndent == "" {
		return 1
	}
	v, ok := s.Runner.GetVar(s.Style.RightIndent)
	if !ok {
		return 1
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 1
	}
	return max(n, 0)
}

// themedPrompt is the prompt half of beforeReading: what the theme draws,
// measured, with no hook fired and no window asked about.
//
// Split out because it is also what an asynchronous segment's arrival needs.
// A prompt redrawn because something published must not fire a person's
// `precmd` a second time — the hooks belong to the prompt *line* and this
// belongs to the prompt — so the two halves of beforeReading had to stop
// being one function before a redraw could use the second on its own. See
// Shell.rerender and reprompt.go.
func (s Shell) themedPrompt(continuing bool, cols int) (drawnPrompt, bool) {
	themed, right, drawing := s.themed(continuing, cols)
	if !drawing {
		return drawnPrompt{}, false
	}
	// The whole prompt, so neither the parameter nor a contribution is
	// consulted. One drawPrompt all the same: the markers still have to come
	// out and the width still has to be counted.
	drawn := drawPrompt(themed)
	if right != "" && s.rightPromptReachable() {
		// Measured the way the left one is; see setRight.
		drawn.setRight(right, s.rightIndent())
	}
	return drawn, true
}

// rerender is how the editor draws the prompt again part-way through a line,
// or nil in a session with no theme to draw one.
//
// It reads `pending` for the same reason beforeReading does — a construct
// still asking for more text is a continuation and a theme draws something
// else for one — and it is handed the width by the editor rather than asking
// the terminal again: the editor already knows, and `trackWindowSize` writes
// `$COLUMNS`, which is a prompt-line event and not a redraw one.
//
// The one thing it shares with beforeReading that looks like state is
// promptInfo's record of the previous directory, and it is idempotent
// part-way through a line: the working directory cannot move while somebody
// is typing, so a re-render writes back the value beforeReading already
// wrote.
// promptAgain is how the editor renders the prompt afresh when a widget asks
// for it with `zle reset-prompt`: the prompt half of beforeReading, theme or
// parameters, and never the hooks. Measured 2026-10-04 against zsh 5.9.2, a
// widget that assigns PS1 and runs `zle reset-prompt` has the new prompt
// drawn at once, and the call answers 0 (#5940).
//
// Unlike rerender it is never nil: a prompt written in the parameters is
// what reset-prompt is mostly for.
func (s Shell) promptAgain(pending *strings.Builder) func(cols int) drawnPrompt {
	return func(cols int) drawnPrompt { return s.promptHalf(pending.Len() > 0, cols) }
}

func (s Shell) rerender(pending *strings.Builder) func(cols int) (drawnPrompt, bool) {
	if s.Theme == nil {
		return nil
	}
	return func(cols int) (drawnPrompt, bool) {
		return s.themedPrompt(pending.Len() > 0, cols)
	}
}

// themed is what this session's theme draws, if it is drawing.
//
// Behind the same guard a contribution runs behind, and for the same reason:
// the process is the session, and a prompt that took a shell down with it
// would end a session that has been open for hours over a segment somebody
// wanted for decoration. A guarded panic leaves the theme not drawing, so the
// parameter is what appears and the session keeps its prompt.
func (s Shell) themed(continuing bool, cols int) (text, right string, drawing bool) {
	if s.Theme == nil {
		return "", "", false
	}
	var prompt ThemedPrompt
	if s.guard().Do(func() { prompt, drawing = s.Theme.DrawPrompt(s.promptInfo(continuing, cols)) }) {
		// It panicked. The report has already been written, and the prompt
		// falls back to the parameter rather than to nothing.
		return "", "", false
	}
	if !drawing {
		return "", "", false
	}
	if continuing {
		// No right prompt on a continuation line. What is being typed there
		// is the middle of a construct, and a right half beside it would be
		// decoration next to something half-finished — which is the same
		// reasoning a segment uses to decline on a continued prompt.
		return prompt.Cont, "", true
	}
	return prompt.Text, prompt.Right, true
}

// trackWindowSize puts the terminal's size in $LINES and $COLUMNS, where the
// shell has said it wants that.
//
// bash's `checkwinsize`, and only the naming of it is bash's: the shell holds
// the permission (interp.Runner.TracksWindowSize) and this holds the ioctl,
// because a Runner has no terminal and a script has no window. zsh reaches the
// same behavior with no option name at all, which is the other reason the
// switch is not in either dialect.
//
// Once per prompt, which is what the option promises — the size is checked
// after each command — and it is also what makes the *first* prompt right:
// bash 5.3.15 driven through a pseudo-terminal reports `COLUMNS=80 LINES=24`
// before anything has been typed, so a session that only updated on a change
// would start with both unset and a startup file reading `$COLUMNS` would read
// nothing.
//
// Nothing is written for a size the terminal will not give: a pipe, a closed
// terminal or a kernel that declines all answer zero, and assigning `0` would
// be worse than assigning nothing — a prompt that divides by it, or wraps at
// it, is broken in a way an unset variable is not. Measured the same way:
// bash with `-i` on a pipe leaves both unset.
//
// Set rather than exported. bash does not export either name — `export -p`
// shows no COLUMNS in a session where `$COLUMNS` is 80 — so a child gets the
// terminal's size from the terminal, exactly as this shell does.
// It answers what it measured as well as recording it, because a prompt drawn
// from a configuration needs the width and asking the terminal twice for one
// number is two system calls where the prompt already knows the answer. The
// size is measured whether or not the shell wants it in a variable: the
// option governs the *variables*, and a theme is not one.
func (s Shell) trackWindowSize() (rows, cols int) {
	rows, cols = terminalSize(s.inFile())
	if s.Runner == nil || !s.Runner.TracksWindowSize() {
		return rows, cols
	}
	if cols > 0 {
		s.Runner.SetVar("COLUMNS", strconv.Itoa(cols))
	}
	if rows > 0 {
		s.Runner.SetVar("LINES", strconv.Itoa(rows))
	}
	return rows, cols
}

// contributed is what this session's prompt providers add, in order.
//
// Each behind the panic guard a typed line already runs behind, and separately
// rather than all of them together, so that one provider with a bug costs its
// own segment and not everybody else's. The reason to guard at all is the
// reason the line is guarded: the process is the session, and a prompt that
// took a shell down with it would end a session that has been open for hours
// over a segment somebody wanted for decoration.
//
// A guarded panic leaves the segment empty and the diagnostic goes where every
// other one does, so the person sees which shell complained and the prompt
// still arrives.
func (s Shell) contributed(continuing bool, cols int) string {
	if len(s.PromptProviders) == 0 {
		return ""
	}
	info := s.promptInfo(continuing, cols)
	guard := s.guard()
	var b strings.Builder
	for _, p := range s.PromptProviders {
		if p == nil {
			continue
		}
		var text string
		if guard.Do(func() { text = p.Prompt(info) }) {
			// It panicked. The report has already been written; the segment
			// is whatever it managed before it did, which is nothing.
			continue
		}
		b.WriteString(text)
	}
	return b.String()
}

// promptInfo is what every provider on one prompt is told.
//
// Built once and shared, rather than per provider, so that two providers on
// the same prompt cannot disagree about what the last command was — which they
// could, since a job finishing between them changes the count.
func (s Shell) promptInfo(continuing bool, cols int) PromptInfo {
	state := s.counted()
	dir := s.workingDir()
	info := PromptInfo{
		Continued: continuing,
		Dir:       dir,
		PrevDir:   state.prevDir,
		Command:   state.last.command,
		Status:    s.exitStatus(),
		Duration:  state.last.duration,
		Jobs:      s.liveJobs(),
		Columns:   cols,
		Root:      os.Geteuid() == 0,
		Remote:    s.remote(),
	}
	// Recorded after it is read, so the first prompt of a session reports no
	// previous directory rather than its own — the difference a person cares
	// about is the one the last command made.
	state.prevDir = dir
	return info
}

// toWrite is what the session writes to its history file as it ends: the
// lines it recorded, or — in the dialect that keeps its own count of what is
// still unwritten — the newest entries that count covers.
//
// The two differ wherever something other than a typed line moved the list.
// Measured 2026-10-05 on bash 5.3.20, interactive on a pipe, a HISTFILE of
// `echo h1`, `echo h2`, and the program after the arrow:
//
//	.bashrc               typed                      appended
//	history -s 'echo hs'  echo t1; exit              echo hs, echo t1, exit
//	history -s 'echo hs'  exit                       echo hs, exit
//	history -s 'echo hs'  history -c; echo t1; exit  echo t1, exit
//	history -s 'echo hs'  history -a; echo t1; exit  (-a wrote echo hs and
//	                                                 history -a) echo t1, exit
//
// where this shell appended only what it had recorded, so the first two lost
// `echo hs`, the third kept the `history -c` the clearing took back, and the
// fourth wrote `history -a` a second time (#5967). See
// interp.Runner.SetHistoryUnwritten.
func (s Shell) toWrite(added, at []string) ([]string, []string) {
	if s.Runner == nil {
		return added, at
	}
	if lines, times, ok := s.Runner.HistoryUnwritten(); ok {
		return lines, times
	}
	return added, at
}

// remote reports whether this session arrived over a network.
//
// Out of the shell's own variables rather than the process environment, the
// rule the rest of this reads by, and by the two names every remote shell in
// use sets: `SSH_CONNECTION` is set by the server for the session and
// `SSH_TTY` for an interactive one, and neither is set by a local login.
// A shell reached some other way is not reported as remote, which is the
// honest answer rather than a guess from the terminal's name.
func (s Shell) remote() bool {
	if s.Runner == nil {
		return false
	}
	for _, name := range [...]string{"SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		if v, ok := s.Runner.GetVar(name); ok && v != "" {
			return true
		}
	}
	return false
}

// exitStatus is `$?`, and zero for a shell with no Runner.
func (s Shell) exitStatus() int {
	if s.Runner == nil {
		return 0
	}
	return s.Runner.ExitStatus()
}

// reportFinishedJobs says what ended while the last command was running.
//
// Before the prompt rather than the moment the job ends, which is what every
// shell in the panel does and is the only place it can go: a line arriving
// half-typed-over would be unreadable, and the shell is inside the editor for
// all of the time between one command and the next.
//
// Not at a continuation prompt. The line being typed is unfinished, and
// putting a notice in the middle of it says the same thing about the display
// that arriving mid-line does.
func (s Shell) reportFinishedJobs(continuing bool) {
	if continuing {
		return
	}
	for _, line := range s.Runner.FinishedJobNotices() {
		s.errf("%s\n", line)
	}
}

// runPlain reads lines from something that is not a terminal.
//
// No editor, so no cursor movement, no completion and no history — there is
// nothing to edit on. What remains is what makes it a shell rather than a
// script runner: a prompt before each line, and a continuation prompt for a
// construct that has not finished. That is what the panel does with `-i` on a
// pipe, and it is also the only way to drive a prompt from a test.
//
// The prompt goes to the error stream, where a shell always puts it: the
// output of `sh -i < script > out` is the commands' output and nothing else.
//
// **The whole prompt**, which is the half this loop was missing. drawnPrompt
// is split at its last newline because the *editor* needs the two halves at
// different times — the rows above are written once and the last row is
// rewritten at every keystroke — and this loop, which redraws nothing, wrote
// only the half the editor redraws. So `PS1=$'A1\nA2\nA3> '` on a pipe drew
// `A3> ` and dropped the two rows carrying the directory, the branch and the
// status, leaving the one character that looks the same in every shell (#3222).
//
// Measured 2026-09-16 with that prompt and `echo T` on a pipe: bash 5.3.20,
// bash as `sh`, bash 3.2.57, zsh 5.9.2, ksh93u+ 2012, dash 0.5.12 and BusyBox
// ash 1.37.0 all write every row, at the first prompt and at the second. The
// continuation prompt is the same: with `PS2=$'B1\nB2> '`, zsh writes both of
// its rows before each continued line and this wrote `B2> `.
func (s Shell) runPlain(
	ctx context.Context, store *blocks.Store, capture *outputCapture,
	earlier []string,
) (int, error) {
	withheld := false
	defer func() {
		if !withheld {
			s.leaving()
		}
	}()
	// This loop keeps a history too, and until #4007 it kept none at all.
	// The list and the file are the editor's in the other loop, so an
	// editor-less session recalled nothing, recorded nothing and wrote
	// nothing — and the one that showed it is the shape a test suite uses:
	// `shell -i` on a here-document, whose HISTFILE the next command reads.
	// There is no editor here to hold the list, so the list is its own type
	// and the recorder, the rules and the file are the same ones (#2298).
	recall := &lineList{lines: earlier}
	var added, addedAt []string
	defer func() {
		lines, at := s.toWrite(added, addedAt)
		if err := s.historyFile().save(ctx, earlier, lines, at, s.rewritesHistory()); err != nil {
			s.errf("%v\n", err)
		}
	}()
	record := s.recording(recall, &added, &addedAt)
	in := s.plainInput()
	var pending strings.Builder
	var seeded string
	for {
		drawn := s.beforeReading(ctx, nil, &pending)
		if s.Runner.Exited() {
			// A prompt hook called `exit`, exactly as in the other loop:
			// measured, zsh's session ends there and draws no prompt, so
			// the prompt this had ready is not written either.
			return s.status(), nil
		}
		s.followTheList(recall)
		s.errf("%s", drawn.lead+drawn.text)

		line, err := in.ReadString('\n')
		if line != "" && err != nil {
			s.promptAgainForAnUnterminatedLine(&pending)
		}
		// And the line itself, where the dialect writes one. Only this loop
		// ever does: the editor's input is a terminal, which echoes a
		// keystroke on its own. Before anything looks at the line, because
		// what is being reproduced is a read and not a decision — a line that
		// does not parse, one that is only a comment and one that finishes a
		// construct all appear the same way.
		if line != "" && s.EchoTheLineWithoutATerminal {
			// With the newline the read may not have found: the input ending
			// without one still gave the shell a line, and a line written
			// back without its ending would put the next thing on it.
			s.errf("%s\n", strings.TrimSuffix(line, "\n"))
		}
		if line != "" && err != nil && s.BackslashTheInputEndsOnIsLiteral &&
			endsWithContinuation(pending.String()+line) {
			// The input ended on a backslash. Parsed as the end of the input
			// and not as a line, so the backslash is read as it is at the end
			// of a command string rather than continued onto a newline this
			// loop would otherwise add. See
			// interp.Semantics.PromptBackslashTheInputEndsOnIsLiteral.
			pending.WriteString(line)
			stmts, text, _, perr := s.endOfInputHow(&pending)
			switch {
			case perr != nil:
				s.errf("%s", s.report(perr))
				s.refused(perr)
			case len(stmts) > 0:
				b := s.beginBlock(text)
				done := s.runStmts(ctx, text, stmts)
				s.closeBlock(ctx, store, capture, b)
				if done {
					return s.status(), nil
				}
			}
			continue
		}
		if line == "" && err != nil {
			// End of input ends the session, exactly as ^D does at a
			// terminal. A final line without a newline is still a line,
			// which is why this asks about the text and not only the error.
			if s.Runner.HoldsExitForJobs() {
				// And it is held back for a job that would be abandoned
				// exactly as ^D is —
				// the same call in both loops, so they cannot disagree about
				// it. Once: the hold records that it said so, so the next
				// read, which ends at once, leaves.
				continue
			}
			if s.endsOnlyTheLine(&pending) || s.endsOnlyTheDocument(&pending) {
				continue
			}
			unfinished := strings.TrimSpace(pending.String()) != ""
			stmts, text, heredoc, perr := s.endOfInputHow(&pending)
			switch {
			case perr != nil:
				s.errf("%s", s.report(perr))
				s.refused(perr)
			case len(stmts) > 0:
				b := s.beginBlock(text)
				s.runStmts(ctx, text, stmts)
				s.closeBlock(ctx, store, capture, b)
			}
			// The same decision as the editor's loop, from the same call.
			if unfinished && !s.Runner.Exited() {
				ends, word := s.afterTheEndOfInput(perr != nil, heredoc)
				if !ends {
					continue
				}
				withheld = !word
			}
			if s.EndOfInputEndsTheLine && !s.Runner.Exited() {
				// The line the last prompt was drawn on, ended. Not after an
				// `exit` the input ended on, which writes nothing. See
				// interp.Semantics.PromptEndOfInputEndsTheLine.
				s.errf("\n")
			}
			return s.status(), nil
		}
		line = strings.TrimSuffix(line, "\n")
		// What a `histverify` expansion left for this read to be added to.
		// There is no editing line here to draw it on, so it is carried and
		// joined to what comes next — which is what the real shell does on
		// this route too: measured 2026-09-22, `shopt -s histverify`, `echo
		// hello`, `!!`, `echo done` on a pipe runs `echo helloecho done`,
		// because the line buffer the expansion was put back into was still
		// holding it when the next line arrived.
		line, seeded = seeded+line, ""

		// History expansion, before anything has looked at the line, exactly
		// as the editor's loop does it and for the reason written there. It
		// was missing here entirely: this loop kept a list from #4007 and
		// never consulted it, so `!!` on a pipe reached the parser as two
		// characters nobody could run (#4177).
		expanded, outcome := s.expanded(line, recall.lines, recall.remember)
		switch outcome {
		case dropLine:
			// The whole construct, as the other loop gives it up: the text
			// and what was being kept beside it. See abandon.
			s.abandon(&pending)
			continue
		case verifyLine:
			seeded = expanded
			continue
		case runLine:
			line = expanded
		}

		stmts, text, ready, perr := s.take(&pending, record, line)
		if !ready {
			// Nothing to run yet. take returns no statements and no error in
			// that case, so this guard cannot change an outcome — it says
			// what the loop is doing, and the contract it relies on is
			// asserted in TestAcceptReturnsNothingUntilTheConstructIsDone.
			continue
		}
		if perr != nil {
			s.errf("%s", s.report(perr))
			s.refused(perr)
			// And the rest of what was read with the line goes with it,
			// where the dialect reads in blocks. See
			// interp.Semantics.PromptErrorDiscardsTheRestOfTheReadBlock.
			s.discardTheRestOfTheBlock(in)
			continue
		}
		b := s.beginBlock(text)
		done, gaveUp := s.runStmtsGivingUp(ctx, text, stmts)
		s.closeBlock(ctx, store, capture, b)
		if done {
			return s.status(), nil
		}
		if gaveUp {
			// The same for a line given up as it ran.
			s.discardTheRestOfTheBlock(in)
		}
	}
}

// promptAgainForAnUnterminatedLine draws the prompt the dialect draws once
// more when the input ends partway through a line. See
// interp.Semantics.PromptAgainForAnUnterminatedLine.
func (s Shell) promptAgainForAnUnterminatedLine(pending *strings.Builder) {
	var continuing bool
	switch s.PromptAgainForAnUnterminatedLine {
	case interp.SamePromptForAnUnterminatedLine:
		continuing = pending.Len() > 0
	case interp.ContinuationPromptForAnUnterminatedLine:
		continuing = true
	default:
		return
	}
	_, cols := s.trackWindowSize()
	drawn := s.promptHalf(continuing, cols)
	s.errf("%s", drawn.lead+drawn.text)
}

// accept adds a typed line to what is pending and says whether it is a command
// yet.
//
// Not ready means the construct has not finished and the next line continues
// it — the one thing an interactive shell needs from a parser that a script
// runner does not, and it was already there.
//
// The history is written here rather than by the caller, because *when* is the
// whole of the rule: only the finished construct is remembered, and only once.
// Remembering each continuation line as it was typed put a `for` loop in the
// history four times over — once per line and once entire — and left
// `do echo $i` there as something that can be recalled and cannot be run.
// The accumulated text is returned as well as the statements, because two
// things want it and only this function has it. The history wants the finished
// construct, which is what remember is handed; the block store wants the same
// text for a different reason — a block records the line *as typed*, before
// expansion, and an event cannot supply that, since what an event carries for
// an exec is argv after expansion. `echo $HOME` is a block whose command is
// `echo $HOME`.
func (s Shell) accept(
	pending *strings.Builder,
	remember func(string),
	line string,
) ([]*syntax.File, string, bool, error) {
	first := s.countLine(pending.Len() == 0)
	c := s.counted()
	// The same physical line, into the collector that will make one history
	// entry of it — with what the parser was inside when the *previous* line
	// was taken, which is what the parse below leaves behind for the next one.
	c.entry.Add(line, c.entryAt)
	pending.WriteString(line)
	pending.WriteString("\n")
	text := pending.String()

	p := syntax.NewParserAt(text, s.parseDialect(), s.parseBase(first))
	// Where the end of input has already ended a here-document's body, so
	// that the lines typed since go to the next document rather than back
	// into that one. See endsOnlyTheDocument.
	p.EndsOfInputAt(c.ends)
	// The hook goes on unconditionally, unlike the script path: every shell
	// in the panel expands aliases at a prompt, and the dialect's answer is
	// only about a *non-interactive* one. This is the place that knows there
	// is a person at the keyboard, and the front end has already told the
	// runner so. Through ExpandingAlias rather than the table directly, so
	// that `shopt -u expand_aliases` typed at the prompt is honored.
	if s.Runner != nil {
		p.Aliases = s.Runner.ExpandingAlias
		p.GlobalAliases = s.Runner.ExpandingGlobalAlias
		p.SuffixAliases = s.Runner.ExpandingSuffixAlias
	}
	stmts, err := collect(p)
	// Incomplete rather than incomplete-and-failed: input can be unfinished
	// without being wrong, and a here-document with no delimiter yet is
	// exactly that — the parser takes what it has and says there may be
	// more, which is an error to a script and a question to a prompt.
	//
	// And unfinished is not the only thing input can be. A construct the
	// parser has *refused* is asked about first: it is unfinished as well, and
	// no line that follows it can mend it, so a prompt that asked for one
	// would be asking for something it is going to throw away.
	if !s.refusedForGood(err) && (p.Incomplete() || endsWithContinuation(text)) {
		// Kept for the continuation prompt: what the next line goes on with
		// is what the parser is still inside, and this is the only place it
		// is known.
		c.open = p.Open()
		// And the narrower half of the same answer, for the collector: the
		// quote or here-document the next physical line begins inside, which
		// decides whether the newline before it is a separator or text.
		c.entryAt = histjoin.At{
			Open:           p.OpenQuote(),
			HeredocExpands: p.OpenHeredocExpands(),
			Dialect:        s.parseDialect(),
		}
		return nil, "", false, nil
	}
	// What the parser had to say about the construct, now that it is whole or
	// refused for good — here and not above, because an unfinished one is
	// parsed again with the next line and would say it again each time. Before
	// the caller reports a failure and before anything runs, which is the
	// order both references keep: zsh's `defining function based on alias`
	// comes ahead of its parse error, and bash's here-document warning ahead
	// of what the command prints (#5239).
	s.sayRemarks(p.Remarks())
	pending.Reset()
	// The construct is whole, so nothing is waiting on the next line.
	c.open = nil
	c.entryAt = histjoin.At{}
	c.ends = nil
	// The lines before Take, which empties the collector: a dialect that keeps
	// one entry per typed line needs them, and asking afterwards would ask an
	// empty entry.
	typed := c.entry.Lines()
	joined := c.entry.Take()
	text = strings.TrimSuffix(text, "\n")
	if remember != nil && s.splitsHistoryLines() && len(typed) > 1 {
		// One entry per physical line, for the dialect that asks — bash's
		// `shopt -u cmdhist`. The lines as typed, with nothing between them:
		// the separators exist to join and this is the road that does not.
		//
		// Before the joined form below rather than beside it, because the two
		// are alternatives and a site that did both would record the command
		// five times. See interp.Runner.HistoryKeepsATypedCommandWhole.
		for _, line := range typed {
			remember(line)
		}
	} else if remember != nil {
		// Nil where there is nothing to recall with: a session without an
		// editor has no way to reach a history and no reason to keep one.
		//
		// The *entry* rather than the text, where this dialect joins a
		// command typed over several lines into one — the two are the same
		// string for the single-line command almost every command is. The
		// block store and the runner are still given the text as typed,
		// which is what they are for; only the history holds the joined
		// form. See interp.Runner.HistoryJoinsATypedCommand.
		remember(s.historyEntry(joined, text))
	}
	return stmts, text, true, err
}

// splitsHistoryLines is the dialect's answer about how many entries a command
// typed over several lines makes, read at the moment the entry is recorded for
// the reason rewritesHistory is read when the file is written: `shopt -u
// cmdhist` in an rc file and one typed at the prompt have to mean the same
// thing. See interp.Runner.HistoryKeepsATypedCommandWhole.
func (s Shell) splitsHistoryLines() bool {
	return s.Runner != nil && !s.Runner.HistoryKeepsATypedCommandWhole()
}

// rewritesHistory is the dialect's answer about the file at exit, read at the
// moment it is written rather than when the session began — `shopt -u
// histappend` in an rc file and one typed at the prompt have to mean the same
// thing. See interp.Runner.RewritesTheHistoryFile.
func (s Shell) rewritesHistory() bool {
	return s.Runner != nil && s.Runner.RewritesTheHistoryFile()
}

// historyEntry is what the history keeps for a command whose text is text and
// whose collected lines joined to joined.
//
// The two differ only for a command typed over more than one physical line,
// and which of them is kept is the dialect's answer rather than this
// package's: bash joins with nothing said and keeps the lines under
// `shopt -s lithist`, and a shell with no such option keeps them.
func (s Shell) historyEntry(joined, text string) string {
	if s.Runner == nil || !s.Runner.HistoryJoinsATypedCommand() {
		return text
	}
	return joined
}

// abandon throws away a half-typed construct: the text, and the history entry
// its lines were being collected into.
//
// One function rather than a pair of statements at each of the three places
// that give up on a line, because the pair is exactly the shape that goes out
// of step — the collector was added after the resets were written, and a site
// that reset only the text would carry the abandoned lines into the next
// command's entry.
func (s Shell) abandon(pending *strings.Builder) {
	pending.Reset()
	c := s.counted()
	c.entry = histjoin.Entry{}
	c.entryAt = histjoin.At{}
	c.ends = nil
}

// countLine records that one more line has been read and answers the line
// number the text now accumulating begins at.
//
// The count runs whatever the dialect says, so that turning the numbering on
// is one branch here rather than a second accounting nothing keeps in step;
// what the dialect decides is only whether the parser is told about it. See
// Shell.CountSessionLines.
func (s Shell) countLine(startsPending bool) int {
	c := s.counted()
	if startsPending {
		c.pendingLine = c.line + 1
	}
	c.line++
	return s.pendingLine()
}

// pendingLine is the session line the text now accumulating began on.
//
// **Told to the parser whatever the dialect says about its prefix**, which is
// the correction #4363 is: the base is where the *text* is, and a wording that
// embeds a line reads it whether or not the prefix carries one. Gating it on
// Shell.CountSessionLines gave every dialect but one a base of 1, so a bash
// session reported the wrong place for a construct it was still waiting to
// finish — measured 2026-09-24 from a pipe under `-i`, three assignments and
// then `{ echo a` on line 4:
//
//	bash 5.3.20   syntax error: unexpected end of file from `{' command on line 4
//	here          the same wording, `on line 1`
//	dash 0.5.12   `5: Syntax error: end of file unexpected (expecting "}")`
//	zsh, ksh93    no line anywhere in either wording
//
// So the two numbers in that table are two *wordings* over one base: bash names
// where the construct opened and dash's prefix names where the failure was
// noticed. Which of them a dialect writes is Diagnostics.PromptLocation's, and
// what neither of them is is a reason to give the parser a position that is not
// where the text is.
// parseBase is the line the parser numbers the accumulating text from: the
// session line it began on, or 1 in the dialect that numbers each input from
// its own first line. See Shell.NumberEachInputFromOne.
func (s Shell) parseBase(session int) int {
	if s.NumberEachInputFromOne {
		return 1
	}
	return session
}

func (s Shell) pendingLine() int {
	if n := s.counted().pendingLine; n > 0 {
		return n
	}
	return 1
}

// endOfInput is what becomes of a half-typed construct when there is no more
// input coming.
//
// At a prompt an unfinished construct asks for another line; at end of input
// there is no other line, so the text is read as the whole of it — the same
// reading a script file's last line gets. It is then either a command or a
// failure, and both halves are measured and unanimous across the panel:
//
//	echo one \        every shell runs it and prints `one`
//	cat <<EOT / body  every shell runs it and prints `body`
//	x='never closed   every shell says what it was waiting for
//	if true; then     every shell says what it was waiting for
//
// We did neither. The pending text was dropped without a word, so a person who
// typed a quote by accident and pressed ^D was told nothing at all about why
// their line had vanished (#1467).
//
// What happens *next* is where the panel divides — bash ends the session and
// the other three prompt again — and that is deliberately not answered here:
// this loop was already leaving at end of input, so it keeps doing so.
func (s Shell) endOfInput(pending *strings.Builder) ([]*syntax.File, string, error) {
	stmts, text, _, err := s.endOfInputHow(pending)
	return stmts, text, err
}

// endOfInputHow is endOfInput, and says as well whether a here-document was
// what the input ran out inside — which is the one thing bash goes on past.
// See afterTheEndOfInput.
func (s Shell) endOfInputHow(pending *strings.Builder) ([]*syntax.File, string, bool, error) {
	text := pending.String()
	// The ends of input that have already ended a here-document's body, which
	// abandon is about to forget and the parse below still needs.
	ends := s.counted().ends
	// The collector goes with it. What is read here is read whole rather than
	// a line at a time, so the entry it would have made is not this one's —
	// and a session ends here, so nothing is left that could reach it anyway.
	s.abandon(pending)
	if strings.TrimSpace(text) == "" {
		return nil, "", false, nil
	}
	p := syntax.NewParserAt(text, s.parseDialect(), s.parseBase(s.pendingLine()))
	p.EndsOfInputAt(ends)
	// The same alias table the accepted lines were parsed with: a construct
	// half of which was typed through an alias must not finish differently
	// for having been finished here.
	if s.Runner != nil {
		p.Aliases = s.Runner.ExpandingAlias
		p.GlobalAliases = s.Runner.ExpandingGlobalAlias
		p.SuffixAliases = s.Runner.ExpandingSuffixAlias
	}
	stmts, err := collect(p)
	// Before the failure and whether or not there is one, which is the order
	// the script route already writes them in and is measured: a here
	// document with neither its delimiter nor its enclosing `}` produces both,
	// the warning first.
	s.sayRemarks(p.Remarks())
	heredoc := false
	for _, rk := range p.Remarks() {
		// Not a body an earlier end of input ended: that one was over before
		// this end arrived, and what this one met is the rest of the command.
		// Measured 2026-10-07, bash 5.3.20 at a terminal: `if true; then cat
		// <<E1`, `a`, ^D, ^D refuses the `if` and leaves with `exit`, as an
		// `if` with no document in it does (#6287).
		heredoc = heredoc || rk.Kind == syntax.RemarkHeredocAtEOF && rk.EndOfInput == 0
	}
	if err != nil {
		return nil, "", heredoc, err
	}
	return stmts, strings.TrimSuffix(text, "\n"), heredoc, nil
}

// endsOnlyTheLine reports whether the end of input that has just arrived
// finishes the here-document body line a backslash-newline continued, rather
// than the input — and finishes it, so that the read goes on at a fresh
// continuation prompt. See interp.Semantics.EndOfInputEndsAContinuedHeredocLine
// (#6273).
func (s Shell) endsOnlyTheLine(pending *strings.Builder) bool {
	if !s.EndOfInputEndsAContinuedHeredocLine || !endsWithContinuation(pending.String()) {
		return false
	}
	if at := s.counted().entryAt; at.Open != "<<" || !at.HeredocExpands {
		return false
	}
	pending.WriteString("\n")
	return true
}

// endsOnlyTheDocument reports whether the end of input that has just arrived
// ends a here-document's body and leaves something else of the command still
// to be read — a second document queued on the same line, or the rest of a
// construct the documents sit in — so that the read goes on at a continuation
// prompt. The warning for the body it ended is written now, which is when the
// one shell that reads it this way writes it.
//
// Asked by parsing the pending text with this end of input marked at its end,
// beside the ones before it. The text is not changed: a delimiter typed for
// the first document instead would be a line, and every `at line N` after it
// would move by one. See interp.Semantics.EndOfInputEndsOneHeredocBody
// (#6287).
func (s Shell) endsOnlyTheDocument(pending *strings.Builder) bool {
	if !s.EndOfInputEndsOneHeredocBody {
		return false
	}
	text := pending.String()
	if strings.TrimSpace(text) == "" {
		return false
	}
	c := s.counted()
	ends := append(slices.Clip(c.ends), len(text))
	p := syntax.NewParserAt(text, s.parseDialect(), s.parseBase(s.pendingLine()))
	p.EndsOfInputAt(ends)
	if s.Runner != nil {
		p.Aliases = s.Runner.ExpandingAlias
		p.GlobalAliases = s.Runner.ExpandingGlobalAlias
		p.SuffixAliases = s.Runner.ExpandingSuffixAlias
	}
	_, err := collect(p)
	if p.EndsOfInputTaken() < len(ends) {
		// No body reached it: the input ended outside any here-document,
		// which is the end of input every dialect already reads.
		return false
	}
	if s.refusedForGood(err) || !p.Incomplete() {
		// The body it ended was the last thing the command was waiting on,
		// so the command is whole and the ordinary end of input runs it.
		return false
	}
	c.ends = ends
	if s.Remark != nil {
		for _, rk := range p.Remarks() {
			if rk.EndOfInput == len(ends) {
				if line := s.Remark(rk); line != "" {
					s.errf("%s", line)
				}
			}
		}
	}
	// What the next line goes on inside, as accept leaves it after a line
	// that did not finish the command: the continuation prompt and the
	// history collector both read it.
	c.open = p.Open()
	c.entryAt = histjoin.At{
		Open:           p.OpenQuote(),
		HeredocExpands: p.OpenHeredocExpands(),
		Dialect:        s.parseDialect(),
	}
	return true
}

// afterTheEndOfInput says what becomes of the session once the end of input
// has met a construct that was still being typed and that construct has been
// run or refused: whether the session ends, and if it does, whether it says
// the word it leaves with.
//
// Every shell in the panel but bash goes round for one more prompt — at a
// terminal the session carries on, and on a pipe that prompt meets the end of
// input again, which ends it the ordinary way. bash ends the session, without
// its word when the construct ran and with it when it was refused, and goes
// round only when a here-document was what the input ran out inside. See
// interp.Semantics.EndOfInputInAConstructEndsTheSession for the measurements
// (#6263).
func (s Shell) afterTheEndOfInput(refused, heredoc bool) (ends, word bool) {
	if !s.EndOfInputInAConstructEndsTheSession || heredoc {
		return false, false
	}
	return true, refused
}

// sayRemarks writes what the parser had to say about input it accepted anyway.
//
// From both places a prompt parses: each construct accept finishes, and what is
// left over at the end of the input.
//
// It was the second alone, on the reasoning that the one remark the panel had
// was a here-document delimited by the end of the input — which no running
// session reaches, since there is always another line. That stopped being the
// whole panel and nothing here moved with it (#5239). Measured 2026-09-30 at
// the prompt, each a line typed and then the next: zsh 5.9.2 writes `defining
// function based on alias 'ga'` ahead of its parse error for `ga () { :; }`,
// and bash 5.3.20 writes its here-document warning when a `$(cat <<EOF`
// finishes on the line after its body. Both went unsaid here.
func (s Shell) sayRemarks(rs []syntax.Remark) {
	if s.Remark == nil {
		return
	}
	for _, rk := range rs {
		if rk.EndOfInput > 0 {
			// About a here-document an earlier end of input ended, and said
			// when that end arrived. See endsOnlyTheDocument.
			continue
		}
		if line := s.Remark(rk); line != "" {
			s.errf("%s", line)
		}
	}
}

// endsWithContinuation reports whether the text ends with a backslash joining
// it to a line that has not been typed yet.
//
// The parser cannot answer this, and is right not to. `echo one \` at the end
// of a *file* is a finished command — the continuation joins it to nothing and
// the shells all print `one`. At a terminal the same text is a promise, and
// every shell in the panel gives a continuation prompt rather than running it.
// The difference is not in the text, so it belongs here, where the difference
// lives.
//
// Counted rather than looked for: `echo \\` ends with a backslash that is
// itself escaped, and is a finished command that prints one.
//
// The counting is syntax's, because a prompt is no longer the only reader that
// has to ask: a shell taking its program off a descriptor a line at a time
// meets the same half-written command, and two answers to one question is how
// they come to differ.
func endsWithContinuation(text string) bool { return syntax.EndsWithContinuation(text) }

// collect reads every statement the parser can make of the text.
//
// The error is returned rather than reported, because the caller has to ask
// whether the input was merely unfinished before deciding it was wrong.
func collect(p *syntax.Parser) ([]*syntax.File, error) {
	var stmts []*syntax.File
	for {
		line, ok := p.NextLine()
		if !ok {
			return stmts, p.Err()
		}
		if err := p.Err(); err != nil {
			return nil, err
		}
		if line.Refused != nil {
			// A construct the reader gave up on, which ends the line and not
			// the shell — see syntax.File.Refused. A prompt has no next line
			// of its own to go on to: the person types one. So the refusal
			// is handed back as the failure of this input, which is what the
			// caller reports and what keeps a line nobody can run from
			// running silently.
			return nil, line.Refused
		}
		stmts = append(stmts, line)
	}
}

// prompt reads one of the prompt parameters, falling back to the usual text.
//
// Through GetVar rather than out of Vars, because Vars holds what this session
// assigned and the environment is a second source underneath it. A shell
// started from another shell is handed its prompt that way — `PS1='> ' sh` —
// and reading only the map dropped it: every one of the four uses an exported
// PS1, and we printed the default over the top of it.
//
// An empty value is a prompt of nothing rather than a missing one. `PS1=`
// silences the prompt in all four, and treating empty as absent made the one
// thing a person does to turn it off do the opposite.
func (s Shell) prompt(name, fallback string) string {
	if s.Runner == nil {
		return fallback
	}
	if v, ok := s.Runner.GetVar(name); ok {
		return s.render(v)
	}
	return s.render(fallback)
}

// render turns a prompt parameter's value into the text to draw.
//
// Each time it is drawn rather than once when it is set. That is the whole
// point of expanding it: a prompt holding `$PWD` is expected to follow the
// directory, and one holding a command substitution to run the command again.
func (s Shell) render(value string) string {
	if value == "" {
		return value
	}
	// Three passes: the dialect's table of codes, the expansion, and the
	// character that stands for the history number. The first two are
	// interp.RenderPromptValue, which runs them in the order the *dialect*
	// draws them — see PromptStyle.ExpandBeforeEscapes, which is measured in
	// both directions and is what decides whether an escape a parameter
	// produced is one the table ever sees. The same call answers `PS4` in
	// front of a trace line and bash's `${v@P}`, so the three readers of a
	// prompt value cannot drift apart.
	//
	// The refusal this drawer never sees is dropped rather than reported: its
	// resolvers answer every code, so ok is always true here.
	value, _, _ = interp.RenderPromptValue(s.Style, s.Runner, value, s.promptField, s.promptQuantity)
	return s.history(value)
}

// historyFile is where this session reads and records its lines.
//
// HISTFILE and HISTFILESIZE come from the shell's own variables rather than
// from the process environment, because a session can set them at the prompt
// and mean it.
func (s Shell) historyFile() historyFile {
	if s.Runner == nil {
		return historyFile{}
	}
	home, _ := s.Runner.GetVar("HOME")
	// The dialect's own default file name, for a session that has not set
	// HISTFILE — see HistoryStyle.DefaultFile, and note that an empty one is
	// a shell that records nothing rather than one that records somewhere
	// standard.
	h := historyFrom(s.Runner.GetVar, home, s.History.DefaultFile).savedBy(s.Runner.GetVar, s.History.SaveCountVariable)
	// The session's boundary, so an open this package makes is asked about
	// the same way one the interpreter makes is.
	h.bound = boundary.Boundary{Gate: s.Gate, Events: s.Events, Session: s.Session}
	// How this shell's file spells an entry, which is the dialect's answer —
	// see HistoryStyle, and decodeEntries for what is done with it.
	//
	// The style and a way to read this shell's variables, rather than an
	// encoding settled here: one of the style's answers is a variable's, and
	// a session sets that variable at the prompt, so the question is put at
	// each read and each write instead of once when the session was built.
	h.style, h.vars = s.History, s.Runner.GetVar
	return h
}

// completer answers Tab from this shell: whatever the caller contributed, and
// then this shell's own builtins, functions, PATH and files.
//
// The shell's own goes last, which is the whole of what "extending completion"
// means here — a caller that answers takes the word, and one that does not
// leaves the substrate's answer standing. Nothing is merged; see completers.
//
// Built once per session rather than per keystroke for the names, which do not
// move; PATH and the directory are read each time because `cd` and an
// assignment both change them under it.
func (s Shell) completer(ctx context.Context) Completer {
	var all completers
	all = append(all, s.Completers...)
	if s.Runner != nil {
		var listTypes func() bool
		if name := s.Editor.ListTypesOption; name != "" {
			listTypes = func() bool { return s.dialectOption(name) }
		}
		all = append(all, runnerCompleter{
			r: s.Runner, hidden: s.Editor.CompletionMatchesHiddenFiles,
			symlinkMarkedWhenWhole: s.Editor.SymlinkedDirectoryMarkedWhenNamedWhole,
			listTypes:              listTypes,
			// The session's boundary and the session's context, so a
			// directory listed to answer Tab is asked about the same way one
			// listed by a glob is. The history file above is handed the same
			// pair for the same reason.
			bound: boundary.Boundary{Gate: s.Gate, Events: s.Events, Session: s.Session},
			ctx:   ctx,
		})
	}
	if len(all) == 0 {
		// A nil interface rather than an empty list, because the editor's
		// check is against nil and a typed nil would pass it.
		return nil
	}
	return all
}

// runnerCompleter reads the shell's state at the moment Tab is pressed.
type runnerCompleter struct {
	r *interp.Runner
	// hidden is the dialect's answer and not the shell's, so it is settled
	// once when the session starts rather than read again per keystroke.
	// symlinkMarkedWhenWhole is the same kind of answer.
	hidden                 bool
	symlinkMarkedWhenWhole bool
	// listTypes reads the dialect's ListTypesOption at the keystroke, or is
	// nil where it names none.
	listTypes func() bool

	// bound and ctx are the session's gate, sink and context. Held here
	// because the Completer seam carries neither and cannot be widened to;
	// shellCompleter.ctx has the argument.
	bound boundary.Boundary
	ctx   context.Context
}

func (c runnerCompleter) names() []string {
	names := append(c.r.BuiltinNames(), c.r.FuncNames()...)
	// The reserved words are commands too — `if` and `while` are what a line
	// most often starts with, and a completer that offered every builtin but
	// not those would feel broken.
	return append(names, reservedWords...)
}

func (c runnerCompleter) shell() shellCompleter {
	path, _ := c.r.GetVar("PATH")
	// HOME from the shell's own variables rather than from the process's
	// environment, for the same reason the directory is the Runner's: a
	// Runner holds both, and a line that says `HOME=/tmp` means it.
	home, _ := c.r.GetVar("HOME")
	return shellCompleter{
		names: c.names(), path: path, dir: c.r.Dir,
		home: home, hidden: c.hidden, symlinkMarkedWhenWhole: c.symlinkMarkedWhenWhole,
		listTypes: c.listTypes,
		// Asked per keystroke rather than settled with hidden, because this
		// one moves during a session: `shopt -s no_empty_cmd_completion` is a
		// line a person types, and a completer built once at startup would
		// take effect on the next shell.
		emptyWordOffersNothing: !c.r.CompletesEmptyCommandWord(),
		// The pair behind `dirspell` and `direxpand`, read here for the same
		// reason: both are lines a person types at the prompt. The corrector
		// is handed over as a method value rather than as a bool because it
		// reads its own option — see interp.Runner.CorrectedDirectory — so
		// the switch is consulted at the keystroke and in one place.
		correctDir:       c.r.CorrectedDirectory,
		expandsDirectory: c.r.ExpandsCompletedDirectory(),
		// Handed over as a method value for the same reason the corrector is:
		// what a parameter expands to is the shell's own state, and it moves
		// between keystrokes.
		expandParams: c.r.ExpandParametersOnly,
		bound:        c.bound, ctx: c.ctx,
	}
}

// Complete answers the word this shell would answer with, which is a command
// where a command belongs and a filename everywhere else.
//
// The branch is on the request rather than on the line, because where a word
// sits is the editor's rule and this is one of two callers of it. See
// Completion.Command.
func (c runnerCompleter) Complete(req Completion) []Candidate { return c.shell().Complete(req) }

// reservedWords is the grammar's own vocabulary, which no builtin table holds.
var reservedWords = []string{
	"case", "do", "done", "elif", "else", "esac", "fi", "for",
	"function", "if", "in", "select", "then", "until", "while",
}

// workingDir is the shell's directory, as a completer is told it.
//
// Nil-safe and a method rather than a closure over the Runner, so a Shell
// without one still builds an editor: the editor asks per keystroke and a
// session with nothing to ask gets the empty answer rather than a panic.
func (s Shell) workingDir() string {
	if s.Runner == nil {
		return ""
	}
	return s.Runner.Dir
}

func (s Shell) status() int { return s.Runner.ExitStatus() }

// refused sets the status a line the parser would not read leaves behind.
//
// Both loops call it, immediately after the complaint and in place of running
// anything, because a refused line is a failure the shell has to be able to
// report and the complaint alone is not that: a status left unchanged is
// undetectable to everything downstream of it — `$?` on the next line, the
// prompt's failure indicator, and the hooks the prompt hands the status to,
// which is where this was found (#1299).
//
// Nothing else about the line moves. It is not remembered as a block and it is
// not a command, so nothing here begins one; only the number changes.
func (s Shell) refused(err error) {
	if s.ParseFailureStatus == nil {
		return
	}
	s.Runner.SetPromptStatus(s.ParseFailureStatus(err))
}

// answerInterrupt answers a ^C typed at the prompt, and reports whether the
// line being typed is kept. Every route that reads a prompt's line comes
// here — the editor's key and the byte a terminal with no editor hands over —
// and interp.Runner.InterruptAtThePrompt is the one place the answer is made.
//
// With no trap the line is given up and the status is 128 plus the signal's
// number, as though the line had been a command the signal ended.
//
// Measured 2026-10-04 through a pseudo-terminal against bash 5.3.20 and zsh
// 5.9.2, no startup files: on an empty line, a half-typed one and a
// continuation prompt alike, `$?` is 130 afterwards whatever it was before,
// a second ^C leaves it 130, the prompt hooks — precmd, PROMPT_COMMAND — run
// and see 130, and an `exit` with no operand leaves with it. This loop used
// to abandon the line and leave the previous command's status in place, so a
// prompt that draws the status drew nothing for a ^C (#5867).
//
// Under `trap "" INT` both keep the line and leave the status alone, and a
// trap with a body runs — what then happens to the line is the dialect's
// answer (#5888). See interp.Semantics.PromptInterruptTrap.
//
// In the terminal's own discipline where a trap's action is about to run,
// because it is commands and writes like any other — and only there: handing
// the terminal over and taking it back is a window in which a key typed
// straight after the ^C can be caught between two disciplines, and an ignore
// or a line with no trap runs nothing that needs it.
//
// editing is whether this read has a line editor; without one the terminal is
// gathering the line, and a trap's answer is the terminal's shape rather than
// the editor's — see interp.Runner.InterruptInATerminalRead.
func (s Shell) answerInterrupt(ctx context.Context, state *terminalState, editing bool) (keep bool) {
	answer := s.Runner.InterruptAtThePrompt
	if !editing {
		answer = s.Runner.InterruptInATerminalRead
	}
	if !s.Runner.TrapsSignal()(syscall.SIGINT) || s.Runner.IgnoresSignal(syscall.SIGINT) {
		return answer(ctx)
	}
	s.inLineDiscipline(state, func() { keep = answer(ctx) })
	return keep
}

// refusedForGood reports whether a parse failure is one no further line could
// mend, so that a prompt refuses it where it stands.
//
// `if; then` is the shape. The `if` has been opened and not closed, so the
// parser says the input is incomplete and says so truthfully — but the `;`
// after the keyword is a token the grammar does not want, and typing more will
// not change that. "Unfinished" and "wrong" are two answers, and a prompt is
// where the difference shows.
//
// The distinction is the error's own: this is syntax.ErrUnexpected at the `;`
// rather than syntax.ErrUnterminated at the `if`, and the parser had told them
// apart all along. What was missing is that the prompt asked only whether more
// input was possible.
//
// Measured 2026-09-11, `printf 'echo one\nif; then\necho three\n'` into each
// shell under `-i` with PS1 and PS2 set:
//
//	bash 5.3.15  refuses at once, no continuation prompt, then runs `echo three`
//	ksh93u+      the same
//	dash         the same
//	zsh 5.9.2    draws PS2 and waits — and the typed `echo three` is swallowed
//
// So three of the four refuse *before* the next line is read, and the fourth
// really does continue: interp.Semantics.PromptAsksAgainAfterARefusedToken,
// carried here as a field. False — the zero value, and what a caller without a
// dialect gets — refuses at once, which is the majority answer and the one
// that does not eat a typed command (#1893).
func (s Shell) refusedForGood(err error) bool {
	var se *syntax.Error
	if !errors.As(err, &se) {
		return false
	}
	// And a substitution still open whose body has already refused a token.
	// No line typed after it can take the token back, so the line is refused
	// where it stands rather than when the `)` arrives. Measured 2026-10-07
	// through a pseudo-terminal, `echo $(` / `fi` / `)` / `echo after`:
	//
	//	bash 5.3.20     refuses at `fi`, then refuses `)` as a line of its own
	//	dash, ash       the same
	//	zsh 5.9.2       the same at `fi`, `esac` and `| x`
	//	ksh93u+         reads the `)` first, as this did everywhere
	//
	// zsh included, though it is the shell that asks again after a refused
	// token at the top of a line: inside a substitution it does not, and the
	// shapes it goes on reading there — `if; then`, `echo a &&;`, `echo a; ;`
	// — are ones its grammar takes, so nothing is refused to begin with
	// (#6319).
	if body := se.BodyRefusal; body != nil {
		return body.Kind == syntax.ErrUnexpected
	}
	if s.AskAgainAfterARefusedToken {
		return false
	}
	return se.Kind == syntax.ErrUnexpected
}

func (s Shell) report(err error) string {
	if s.Report != nil {
		return s.Report(err)
	}
	return err.Error() + "\n"
}

// forgetWhatTheTerminalSaw clears the newline translation's memory on the two
// streams this loop wrapped, which is the bookkeeping handing the terminal
// over invalidates.
//
// A type assertion rather than a field, because the wrapping is this loop's
// own and a session without a terminal never does it: Run replaces its copy's
// streams on the way into the editor loop and nowhere else, so a stream that
// is not a crlf is one that was never translating and has nothing to forget.
func (s Shell) forgetWhatTheTerminalSaw() {
	for _, w := range [...]io.Writer{s.Out, s.Err} {
		if c, ok := w.(*crlf); ok {
			c.forget()
		}
	}
}

func (s Shell) write(text string) {
	if s.Out != nil {
		_, _ = io.WriteString(s.Out, text)
	}
}

func (s Shell) errf(format string, a ...any) {
	if s.Err == nil {
		return
	}
	_, _ = fmt.Fprintf(s.Err, format, a...)
}

// or is the first of two that has something in it.
//
// For a default a dialect may or may not have said anything about: an empty
// one means it has not said, and the substrate's own text stands.
func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// take adds one line to what is pending and says what became of it: nothing
// yet, something that would not parse, or statements to run.
//
// The counting is here because this is where the decision already is, and
// because writing it in both loops is how the terminal one came to have a
// copy that nothing exercised — which the note on beforeReading warned about,
// having already happened once with what goes between lines.
func (s Shell) take(
	pending *strings.Builder,
	remember func(string),
	line string,
) ([]*syntax.File, string, bool, error) {
	blank := strings.TrimSpace(pending.String()+line) == ""
	stmts, text, ready, perr := s.accept(pending, remember, line)
	if !ready {
		return nil, "", false, nil
	}
	s.counted().accepted(blank, perr == nil)
	if perr != nil && s.RefusedLineIsNotCounted {
		// The line that was refused is given back, so the next one is
		// numbered as it was. See interp.Semantics.PromptRefusedLineIsNotCounted.
		s.counted().line--
	}
	return stmts, text, true, perr
}

// recording is what an accepted line goes into the session's history
// through, and it is where a credential is noticed.
//
// The check is on the way *in* rather than on the way out, because the notice
// is the whole difference between a feature and a shell that has lost your
// line: printed here it lands directly under what was typed, while the file
// is written as the shell exits, which is the worst moment there is for
// something a person is meant to read. The file itself is guarded separately,
// in withoutCredentials, so the invariant does not depend on this.
//
// The line is still remembered, and that is the interesting half. Measured on
// 2026-09-05: bash 5.3.15 given `HISTIGNORE='*SECRET*'` drops a matching line
// from the history list entirely — its own `history` builtin cannot see it —
// while zsh 5.9.2 given `HISTORY_IGNORE='*SECRET*'` keeps it in the list and
// leaves it out of the file. zsh's is the answer taken here, for a reason
// that is about this feature rather than about zsh: a line that was refused
// is very often a line about to be retyped — the token had a character
// missing — and a scrubber that also takes away the up arrow is one people
// work around by turning it off. Nothing that was on the screen anyway is
// being protected by forgetting it.
//
// The rest of what it does is the panel's own knobs, and they part company at
// exactly one point: a line the *pattern* knob rejected is left out of the
// file by both shells, and bash also drops it from the list where zsh keeps
// it. A line rejected for a leading blank or for repeating the one before it
// is gone from the list in both, which is measured rather than assumed — see
// HistoryStyle.PatternIgnoredStaysInSession. Which answer this session gives
// is the rules' to say, and the credential rule above takes zsh's answer for
// its own reasons — so the two paths look alike here and are decided
// separately, which is why they are written separately rather than folded
// together.
func (s Shell) recording(recall recalls, added, at *[]string) func(string) {
	if recall == nil {
		return nil
	}
	return func(line string) {
		// Reported on **every** path out of this function, because a builtin
		// asking whether its own line is the last entry has no other way to
		// know: see interp.Runner.SetHistoryOwnLineIgnored.
		kept := false
		defer func() {
			if s.Runner != nil {
				s.Runner.SetHistoryOwnLineIgnored(!kept)
			}
		}()
		if strings.TrimSpace(line) == "" {
			// A bare newline at the prompt is nothing happening, which every
			// shell in the panel agrees about. Checked here as well as in
			// remember, because these are two lists now: remember drops it
			// from what can be recalled, and this drops it from what is
			// written. It was one list once, and splitting them put a blank
			// line in the file for every time somebody pressed return —
			// invisible from inside the session, because load skips blank
			// lines on the way back in, and the file grew anyway.
			return
		}
		rules := s.historyRules()
		if rule, found := secret.Default().Match(line); found {
			s.errf("%s: history: not saving this line (matched %s)\n", or(s.Name, "sh"), rule)
			recall.remember(line)
			return
		}
		if ignored, recallable := rules.ignored(line, recall.newest()); ignored {
			if recallable {
				recall.remember(line)
			}
			return
		}
		recall.remember(line)
		// Past every rule the file's contents depend on, so this is exactly
		// what the session will write — which is what makes a recorder
		// protected by the credential check above rather than obliged to
		// repeat it.
		s.recorded(sessionRecorder{added: added, at: at}, line)
		// And into the *dialect's* list, which is the one `history`, `fc`
		// and every `!` reference read. The two lists are not one — see
		// interp.Runner.SetHistoryStore for why the dialect keeps its own —
		// and until this the session's went only into the front end's, so a
		// shell at a prompt drew a line back with the up arrow that its own
		// `history` could not see (#4177).
		if s.Runner != nil {
			s.Runner.RecordHistoryEntry(line)
		}
		// And this is the session's own change to that list, so it is not
		// one for the next prompt to follow.
		s.sawTheList()
		kept = true
	}
}

// recalls is where a session puts a line it will be able to recall, and what
// it reads back to decide whether the next one repeats it.
//
// An interface with two methods and two implementations, because there are
// two loops and only one of them has an editor. It exists so that the rules
// above run once: a second copy of them for the editor-less loop is exactly
// the shape this tree keeps finding — a helper beside a helper, one of them
// missing a fix the other carries.
type recalls interface {
	// remember adds a line to what can be recalled.
	remember(line string)
	// newest is the last line remembered, or nothing at all. What "a
	// duplicate" is measured against; see (*editor).newest for why it is the
	// list rather than the file.
	newest() string
	// replace puts down a whole list in place of the one remembered, which
	// is what a command that changed the shell's own list asks for. See
	// historyfollow.go.
	replace(lines []string)
}

// lineList is [recalls] for a session with no editor: the list and nothing
// else, since nothing here draws it.
//
// Seeded with what earlier sessions wrote, exactly as the editor's is, so
// that a duplicate of the last line in the file is judged the same way in
// both loops.
type lineList struct{ lines []string }

func (l *lineList) remember(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	l.lines = append(l.lines, line)
}

func (l *lineList) replace(lines []string) { l.lines = lines }

func (l *lineList) newest() string {
	if len(l.lines) == 0 {
		return ""
	}
	return l.lines[len(l.lines)-1]
}

// sessionRecorder is the substrate's own: what this session will write to its
// history file.
//
// It is the history seam's first implementation and it is production code
// rather than a test's, which is the point of it being written this way. The
// file's contents are what this collects and nothing else, so a recorder added
// beside it cannot change them and cannot be forgotten by them.
type sessionRecorder struct {
	added *[]string
	at    *[]string
}

// Record adds the line, and when it was accepted, to what the session will
// write. The time is kept beside the line rather than derived at the write,
// because the file is written as the shell exits and a session is long.
// Every line, with no question asked about whether this session was told to
// record times: measured 2026-09-22, a shell at a prompt stamps what it reads
// whether HISTTIMEFORMAT was ever set or not, and the variable decides only
// whether the stamps are *written*. The other reader — a script's, in the one
// dialect that has one — gates the stamp on the variable instead, and the two
// disagreeing is the measurement rather than a gap here.
func (r sessionRecorder) Record(e HistoryEntry) {
	*r.added = append(*r.added, e.Command)
	*r.at = append(*r.at, strconv.FormatInt(e.At.Unix(), 10))
}

// recorded tells the file and then every recorder the front end contributed.
//
// The file first, so the thing that is always there is never behind a
// contributed recorder that misbehaves. Each behind the panic guard, and
// separately: a recorder is not answering a question, so one that fails costs
// its own record and nobody else's — the same shape a prompt provider has, for
// the same reason. Guarded at all because this runs between commands, where a
// diagnostic has somewhere to go; the seams that run while a line is being
// drawn are not, because there a complaint lands on top of the line.
func (s Shell) recorded(own HistoryRecorder, line string) {
	entry := HistoryEntry{
		Command: line,
		Dir:     s.workingDir(),
		At:      s.now(),
		Session: s.Session,
	}
	own.Record(entry)
	if len(s.HistoryRecorders) == 0 {
		return
	}
	guard := s.guard()
	for _, r := range s.HistoryRecorders {
		if r == nil {
			continue
		}
		guard.Do(func() { r.Record(entry) })
	}
}

// recalled is the list this session can walk: what the front end's sources
// supply, and then what the history file holds. See starting.
func (s Shell) recalled(ctx context.Context, hist historyFile) []string {
	earlier, _ := s.starting(ctx, hist)
	return earlier
}

// starting is what a session starts from twice over: the list the editor
// walks, with the file held to HISTSIZE, and the list the dialect is seeded
// with, with the file whole. Both put the sources first.
func (s Shell) starting(ctx context.Context, hist historyFile) (earlier, seed []string) {
	sourced := s.sourcedLines(ctx)
	wholeFile := hist.whole(ctx)
	earlier = append(append([]string(nil), sourced...), hist.within(wholeFile)...)
	seed = append(append([]string(nil), sourced...), wholeFile...)
	return earlier, seed
}

// sourcedLines is what the front end's sources supply, which a session puts
// ahead of what the history file holds.
//
// The file last, so it is the recent end of the walk — the up arrow reaches
// this machine's own tail before it reaches a tool's longer memory. Each
// source behind the panic guard, for the reason a recorder is: this happens
// before the first prompt, where there is somewhere to put a complaint, and a
// session that would not start because a history tool has a bug is worse than
// a session that starts without it.
func (s Shell) sourcedLines(ctx context.Context) []string {
	if len(s.HistorySources) == 0 {
		return nil
	}
	guard := s.guard()
	var lines []string
	for _, src := range s.HistorySources {
		if src == nil {
			continue
		}
		var got []string
		if guard.Do(func() { got = src.Lines(ctx) }) {
			continue
		}
		lines = append(lines, got...)
	}
	return lines
}

// historyRules is what this session was told to leave out, read from the
// variables this dialect keeps it in.
//
// Read per accepted line rather than once at startup, for the reason HISTFILE
// is read from the shell's own variables and not the process environment: a
// person who types `HISTCONTROL=ignorespace` at the prompt means it from the
// next line on, and a setting that only takes hold in the next session is one
// they will believe is broken. Two variable lookups and a split is nothing
// beside running the command that was typed.
func (s Shell) historyRules() historyRules {
	if s.Runner == nil {
		return historyRules{}
	}
	// Three seams into the same shell, because the settings live in three
	// places: a variable, an option, and the pattern rules a `case` uses. A
	// session that answered any of them itself would be a second shell
	// disagreeing with the first about what it was told.
	return historyRulesFrom(s.History, s.Runner.GetVar, s.Runner.DialectOption, s.Runner.MatchPattern)
}

// flowControl reports whether the editor leaves the terminal's XON/XOFF on —
// everywhere, unless the dialect names an option for it and that option is
// unset. See EditorStyle.FlowControlOption.
func (s Shell) flowControl() bool {
	name := s.Editor.FlowControlOption
	return name == "" || s.dialectOption(name)
}

// dialectOption answers whether a named option is on in this session, and
// false for a dialect that named none. See optionOn, which is the same
// question asked for the history rules.
func (s Shell) dialectOption(name string) bool {
	if s.Runner == nil {
		return false
	}
	return optionOn(s.Runner.DialectOption, name)
}

// parseDialect is the grammar the line just typed is read with: the
// runner's, as it stands now, plus what the *shell* says about reading a `#`
// right now.
//
// The runner's rather than this session's copy, because an option that moves
// the grammar moves the runner's: `setopt aliasfuncdef`, `posixaliases`,
// `nomultifuncdef` and `noshortloops` each replace Runner.Dialect with a
// copy that has one field written, and so does the same option given on the
// command line before the first prompt. The copy this session was handed at
// startup never saw any of them, so every line typed afterwards was read with
// the startup grammar — measured 2026-09-30 against zsh 5.9.2 under `-fi`,
// all four set at the prompt and three on the command line, each doing on the
// script route what it failed to do here (#5241). This function predates
// every one of those options reaching the grammar, which is how nothing here
// followed them. Where there is no runner, or it has no dialect, the
// session's own is what there is.
//
// The comments rule stays this function's own, on top of whichever grammar
// that is, because it is not the runner's to hold: it is a rule about a line
// a *person typed*, and `-c`, `eval` and `.` read a `#` as a comment with the
// option off (#2563). Written into the runner's dialect it would reach those
// routes too.
//
// Built per parse rather than held, because both halves move while the
// session runs: `setopt interactivecomments` typed at the prompt is a person
// saying what the next line means. The dialect is a value, so a copy with one
// field written is the whole of it and nothing here is shared.
//
// It has to be settled before the parser is built and not after. The parser
// reads its first token in its constructor, and the first token of a typed
// line is exactly where this shows: a line that *is* a `#` has no other
// token, and one set afterwards would have skipped it already.
func (s Shell) parseDialect() syntax.Dialect {
	d := s.Dialect
	if s.Runner != nil && s.Runner.Dialect != nil {
		d = *s.Runner.Dialect
	}
	if s.commentsAreOff() {
		d.Comments = syntax.CommentsOrdinaryText
	}
	return d
}

// commentsAreOff reports whether the named option is one this shell has and is
// not on, which is the only state that changes how a line is read.
//
// A name the shell has never heard of is **not** a name that is off, and the
// difference is the one [interp.Runner.DialectOption]'s second result exists
// for. Reading an unknown name as off would let a dialect naming an option it
// never installed silently change the grammar of every line typed into it —
// the failure would be a `#` that stopped working, in a shell whose option
// table has nothing to say about `#` at all.
func (s Shell) commentsAreOff() bool {
	if s.CommentsNeedTheOption == "" || s.Runner == nil {
		return false
	}
	on, known := s.Runner.DialectOption(s.CommentsNeedTheOption)
	return known && !on
}

// markIfAsked is what to write where unfinished output stopped, and empty
// where this session is not to mark it.
//
// Two options have to be on: the marking's own, and the return it is built on
// — measured, `setopt nopromptcr` stops the mark being written though the
// marking option is still set. The return is checked beside this rather than
// here, because it also stands alone.
// readEditorOptions writes the editor fields a dialect's options decide from
// the options as they stand: whether a listing comes on the first Tab
// (EditorStyle.ListMatchesWithoutASecondKeyOption), whether anything rings
// (BeepOption), and what is done about output that never ended its line
// (MarkUnfinishedOutputOption, ReturnBeforeThePromptOption) — the return
// being the outer of the two, so a person who cleared it gets neither. See
// freshRow. One place for all four, called when the editor is built and on
// every key and prompt after, so the session's first answer and its later
// ones cannot be worked out two ways.
func (s Shell) readEditorOptions(e *editor) {
	e.listsMatches = s.dialectOption(s.Editor.ListMatchesWithoutASecondKeyOption)
	e.quietSecondKey = false
	if name := s.Editor.ListMatchesOnASecondKeyOption; name != "" {
		// The second key's option takes the first key's listing away
		// where it is on, and leaves no key listing where it is off. See
		// editor.listsOn for the measurement.
		if s.dialectOption(name) {
			e.listsMatches = false
		} else {
			e.quietSecondKey = true
		}
	}
	e.fill = fillFirstOfARow
	if name := s.Editor.FillStandsAsideOption; name != "" {
		// Only while some key lists at all: the option is about what lists,
		// and with nothing listing a fill is a first key like any other.
		// See fillRule.
		lists := s.dialectOption(s.Editor.ListMatchesWithoutASecondKeyOption) ||
			s.Editor.ListMatchesOnASecondKeyOption != "" && s.dialectOption(s.Editor.ListMatchesOnASecondKeyOption)
		if s.dialectOption(name) && lists {
			e.fill = fillStandsAside
		} else {
			e.fill = fillIsAFirstKey
		}
	}
	e.autoMenu = s.dialectOption(s.Editor.MenuOnARepeatedCompletionOption)
	e.menuFirst = s.dialectOption(s.Editor.MenuOnTheFirstCompletionOption)
	e.silent = s.Editor.BeepOption != "" && !s.dialectOption(s.Editor.BeepOption)
	e.unfinishedMark = s.markIfAsked()
	e.returnsFirst = s.dialectOption(s.Editor.ReturnBeforeThePromptOption)
	if caps := s.Editor.ClearBeforeThePromptCapabilities; caps != nil {
		// Read from the terminal's description, at every prompt. See
		// EditorStyle.ClearBeforeThePromptCapabilities.
		var b strings.Builder
		for _, code := range caps {
			b.WriteString(s.terminalCapability(code))
		}
		e.clearBefore = b.String()
	}
	if code := s.Editor.EraseAfterThePromptCapability; code != "" {
		e.eraseAfterPrompt = s.terminalCapability(code)
	}
	if code := s.Editor.MarkPaddingNeedsTheCapability; code != "" {
		// A boolean reads `yes` where the description has it.
		e.markShortOfTheEdge = s.terminalCapability(code) != "yes"
	}
}

// terminalCapability is what the terminal's description holds under a
// termcap code, through the dialect's reader. See
// interp.Runner.TerminalCapability.
func (s Shell) terminalCapability(code string) string {
	if s.Runner == nil {
		return ""
	}
	return s.Runner.TerminalCapability(code)
}

func (s Shell) markIfAsked() string {
	if !s.dialectOption(s.Editor.MarkUnfinishedOutputOption) {
		return ""
	}
	if mark := s.Editor.UnfinishedOutputMarkPrompt; mark != "" {
		// A prompt string, from the parameter a script sets it with where it
		// has, and drawn by the prompt's own escapes. See
		// EditorStyle.UnfinishedOutputMarkPrompt.
		if name := s.Editor.UnfinishedOutputMarkParameter; name != "" && s.Runner != nil {
			if v, ok := s.Runner.GetVar(name); ok {
				mark = v
			}
		}
		return s.render(mark)
	}
	return s.Editor.UnfinishedOutputMark
}

// editorStream is where the editor draws.
//
// The session's output at a terminal, where both streams are the same terminal
// and the question has never been asked. The **error** stream where there is
// none, which is measured and is not a detail: bash 5.3.20 given `-i` on a
// pipe writes the prompt, the line it echoes and a `C-r` search to standard
// error and leaves standard output for what the commands print, so a suite
// file that keeps the two apart sees the prompt on the stream it looks for it
// on (#4249). Ours wrote all of it to standard output, which at a terminal is
// the same file and on a pipe is the wrong one.
func (s Shell) editorStream(state *terminalState) io.Writer {
	if state == nil {
		return s.Err
	}
	return s.Out
}

// newEditor is the line editor this shell types into.
//
// A method rather than a literal in the loop so that what a dialect says
// reaches the editor is something a test can look at: a dialect's answer
// dropped on the way looks exactly like a dialect that did not answer.
//
// state is nil for a session whose input is not a terminal, which is a session
// that still has an editor — see Shell.Run — and the editor is told, because
// two of the things it writes are the terminal's and not the line's.
//
// The context is the session's and is here for one reason: completion reads
// directories, those reads go through the gate, and the seam a completer
// answers through carries no context to consult it with. See
// shellCompleter.ctx.
func (s Shell) newEditor(ctx context.Context, state *terminalState) *editor {
	ed := &editor{
		in: s.In, out: s.editorStream(state), comp: s.completer(ctx),
		// What to collapse the prompt to once the line is accepted, which is
		// nothing unless the front end said otherwise.
		transient: s.Transient,
		// The shell's directory, not the process's, and asked fresh: a
		// completer is handed it in every Completion and `cd` moves it
		// between one keystroke and the next.
		workingDir: s.workingDir,
		// What colors the line while it is typed, which is nothing unless the
		// front end said otherwise.
		highlighter: s.Highlighter,
		// And what stands in for its own control sequences, where the shell
		// installed something to. Bound to the context the session runs in,
		// because it calls the shell.
		transformTermcap: s.termcapTransform(ctx),
		// What this dialect marks an abandoned line with, which is `^C` in
		// two of the four and nothing in the other two.
		interrupt:       s.Editor.Interrupt,
		listQuery:       s.Editor.ListQuery,
		listQueryEchoes: s.Editor.ListQueryEchoesTheKey,
		// And the threshold that question turns on, where this dialect
		// keeps one in a parameter. Read on the keystroke rather than taken
		// here, because a person sets it at the prompt.
		listThreshold: s.listQueryThreshold(),
		// And whether a long listing is paged, read on the keystroke for
		// the same reason: the parameter is a person's to set.
		listScroll: s.ListScrollPrompt,
		// And how long a half-typed key sequence is waited on, where this
		// dialect keeps that in a parameter. Read on the keystroke for the
		// same reason the threshold above is.
		keyWait: s.keySequenceWait(),
		// And how a listing is arranged, which two options decide. Read on
		// the keystroke, because a person sets them at the prompt and this
		// editor outlives every line of the session.
		// And whether a listing returns the cursor to the line, read on the
		// keystroke for the same reason.
		returnsToTheLine: func() bool {
			return s.Editor.ListReturnsToTheLineOption != "" && s.dialectOption(s.Editor.ListReturnsToTheLineOption)
		},
		layout: func() listLayout {
			return listLayout{
				packed:    s.dialectOption(s.Editor.ListPackedOption),
				rowsFirst: s.dialectOption(s.Editor.ListRowsFirstOption),
			}
		},
		// And whether an ambiguous completion rings even while it fills a
		// prefix in, which is one shell's answer and not the other's.
		bellsOnAPartialCompletion: s.Editor.BellRingsOnAnAmbiguousCompletionThatInserts,
		// And whether the keystroke that starts a menu completion rings.
		bellsOnAMenu: s.Editor.BellRingsWhenAMenuStarts,
		// And whether a failing widget rings the bell.
		ringsOnAFailedWidget: s.Editor.RingsWhenAWidgetFails,
		// And whether a key with nothing to act on rings.
		ringsOnNothingToActOn: s.Editor.BellRingsWhenAnEditHasNothingToActOn,
		ringsOnAFailedEdit:    s.Editor.BellRingsWhenAnEditFails,
		// Whether to ask the terminal to mark a paste, and how a marked one
		// is drawn. Two of the four ask and ksh93 does not; see paste.go.
		// And whether there is a terminal to ask at all. Measured 2026-09-22,
		// bash 5.3.20 given `--norc -i` on a pipe writes no `\e[?2004h` and no
		// `\e[?2004l` around a line, where the same shell at a terminal writes
		// both: a paste is something a terminal does, so the offer is the
		// terminal's to receive.
		noTerminal: state == nil,
		// And, on a descriptor that is not a terminal, taking nothing past
		// the line where the dialect takes nothing past it. See
		// Shell.ReadSize.
		oneByte:        state == nil && s.ReadSize == 0 && s.inFile() != nil,
		bracketedPaste: s.Editor.BracketedPaste,
		pasteCodes:     s.bracketedPasteCodes(),
		prefixArgument: s.Editor.PrefixArgument,

		// And how a count is typed, drawn and spent, where readline's
		// answers are not zsh's (#6248).
		countPrompt:          s.Editor.CountPrompt,
		countAsReadline:      s.Editor.CountReadAsReadline,
		negativeTypesNothing: s.Editor.NegativeCountTypesNothing,
		countStops:           s.Editor.CountStopsWhereItCannotAct,
		caseBackward:         s.Editor.NegativeCaseCountGoesBackward,
		transposeWordsCount:  s.Editor.TransposeWordsCountAsReadline,
		yankCount:            s.Editor.YankLastArgCountAsReadline,
		killLineSign:         s.Editor.KillLineReadsOnlyTheSign,
		transposeNoNegative:  s.Editor.TransposeCharsTakesNoNegativeCount,

		pastedStyle:    s.Editor.PastedTextStyle,
		pastedStyleEnd: s.Editor.PastedTextStyleEnd,
		pastedStyleNow: s.PastedTextStyle,
		yankIsPasted:   s.Editor.YankIsDrawnAsPasted,
		// And a control character's caret. See controlglyph.go.
		controlStyle:         s.Editor.ControlCharacterStyle,
		controlStyleEnd:      s.Editor.ControlCharacterStyleEnd,
		selfInsert:           s.Editor.SelfInsertWidget,
		tabOnBlank:           s.Editor.TabOnABlankLineTypesItself,
		specials:             s.Editor.SpecialWidgets,
		clearBefore:          s.Editor.ClearBeforeThePrompt,
		pasteAfterPrompt:     s.Editor.PasteModeAfterThePrompt,
		pasteOffFirst:        s.Editor.PasteModeOffBeforeTheNewline,
		listQueryStrict:      s.Editor.ListQueryAcceptsOnlyYesOrNo,
		listQueryTakesItsRow: s.Editor.ListQueryAnswerTakesTheQuestionsRow,
		// What this dialect calls a word, and what its kills do with one.
		wordChars:                  s.Editor.WordCharacters,
		wholeLineKill:              s.Editor.KillToStartOfLineTakesTheWholeLine,
		killBeforeCursorUsesWords:  s.Editor.KillWordBeforeCursorUsesWordCharacters,
		forwardWordStopsBeforeNext: s.Editor.ForwardWordStopsBeforeTheNextWord,
		transposeAtStart:           s.Editor.TransposeAtTheStartSwapsTheFirstTwo,
		// And what a reverse search looks like, which the two shells with a
		// line editor disagree about in wording and in placement alike.
		searchPrompt:                s.History.SearchPrompt,
		searchFailed:                s.History.SearchFailedPrompt,
		searchForward:               s.History.SearchForwardPrompt,
		searchForwardFailed:         s.History.SearchForwardFailedPrompt,
		searchBelow:                 s.History.SearchBelowTheLine,
		searchMatch:                 s.searchMatcher(),
		searchInvalid:               s.History.SearchInvalidPrompt,
		searchForwardInvalid:        s.History.SearchForwardInvalidPrompt,
		searchOnControlX:            s.Editor.SearchOnControlX,
		sendBreakOnControlG:         s.Editor.SendBreakOnControlG,
		wideEmacsKeymap:             s.Editor.WideEmacsKeymap,
		viQuotedInsertKey:           s.Editor.ViQuotedInsert,
		quotedInsertAbandons:        s.Editor.QuotedInsertAbandonsOnControlC,
		zshViInsert:                 s.Editor.ZshViInsertKeymap,
		viInsertTypes:               s.Editor.ViInsertTypesTheseKeys,
		readlineViInsert:            s.Editor.ReadlineViInsertKeymap,
		menuReturns:                 s.Editor.MenuReturnsToTheWord,
		viUndoReadline:              s.Editor.ViUndoAsReadline,
		undoRings:                   s.Editor.UndoRingsWithNothingToUndo,
		whichCommandWord:            s.Editor.WhichCommandWord,
		runHelpWord:                 s.Editor.RunHelpWord,
		namedWidgets:                s.NamedWidgets,
		listOnControlD:              s.Editor.ListOnControlD,
		continuationListsOnControlD: s.Editor.ControlDAtAContinuationLists,
		completionReadsContinuation: s.Editor.CompletionReadsTheContinuation,
		// And the part of the wide keymap readline has, with readline's
		// words (#6250).
		wordKeys:                 s.Editor.WordKeys,
		quotedInsertInViInsert:   s.Editor.QuotedInsertInViInsert,
		quotedInsertInViCommand:  s.Editor.QuotedInsertInViCommand,
		capitalizeFirstCharacter: s.Editor.CapitalizeTakesTheFirstCharacter,
		transposeToLineEnd:       s.Editor.TransposeWordsReachesTheLineEnd,
		// And what a refused ^D says, and where. See refuseEndOfInput.
		endOfInputRefused:     s.EndOfInputRefused,
		refusalStaysOnTheLine: s.Editor.EndOfInputRefusalStaysOnTheLine,
		noWordStaysOnTheRow:   s.Editor.EndOfInputWithNoWordStaysOnTheRow,
		searchSmartCase:       s.History.SearchIgnoresCaseUnlessTold,
		searchCaretAnchors:    s.History.SearchCaretAnchors,
		// And where a forward match leaves the cursor.
		searchForwardEndsAtMatchEnd: s.History.SearchForwardCursorAtMatchEnd,
		// Whether the newline that ends a search also accepts the line. One
		// dialect's answer; see HistoryStyle.SearchNewlineAcceptsTheLine.
		searchNewlineAccepts: s.History.SearchNewlineAcceptsTheLine,
		// And whether `C-c` is the search's or the line's.
		searchInterruptAborts: s.History.SearchInterruptAbortsTheSearch,
		// How much of the line one `^_` takes back, where it leaves the
		// cursor, and what `M-.` does past the oldest line it can reach.
		undoPerKeystroke:     s.Editor.UndoTakesBackOneKeystrokeAtATime,
		undoRestoresCursor:   s.Editor.UndoRestoresTheCursorToWhereItWas,
		lastArgStaysOnOldest: s.Editor.LastArgumentStaysOnTheOldestLine,
		lastWordArguments:    s.Editor.InsertLastWordTakesArguments,
		historyCount:         func() int { return s.counted().history },
		// And what a person rebound, asked fresh for every key.
		bindings: s.KeyBindings,
		vi:       s.ViEditing,

		viInsertSkipsBlanks: s.Editor.ViInsertAtStartOfLineSkipsLeadingBlanks,
		// And how one of the shell's own actions is run, with this session's
		// context closed over.
		runFunc: s.shellWidgets(ctx, state),
		// And how the shell's own completion system is asked, with the same
		// context closed over for the same reason. Nil where the front end
		// named none, which is what makes a key's Candidates cost nothing.
		shellComplete: s.shellCompletion(ctx, state),
		// What the shell wants waited on beside the terminal, how it answers
		// a descriptor that woke, and which descriptor a key arrives on. All
		// three nil-or-negative in a session with nothing armed, which is
		// what makes the wait skipped entirely — see watchfd.go.
		watch:           s.watchedDescriptors(),
		descriptorReady: s.descriptorHandlers(ctx, state),
		inFd: func() int {
			f := s.inFile()
			if f == nil {
				return -1
			}
			return int(f.Fd())
		},
		// The width comes from the input, which is the terminal; the output
		// may be a file the session was started with, and its size is not the
		// screen's.
		width: func() int { return terminalWidth(s.inFile()) },
		// And how tall it is, which one completion question turns on. See
		// editor.listQueryAsks.
		height: func() int { return terminalHeight(s.inFile()) },
	}
	// Whether the matches are drawn on the keystroke that found them
	// ambiguous, whether the bell rings at all, and what to do about output
	// that never ended its line: four fields the dialect's options decide,
	// read now and again on every key and every prompt, because a person sets
	// each of them at the prompt. A session with no shell behind it has no
	// options to read and keeps what it was given. See readEditorOptions.
	s.readEditorOptions(ed)
	if s.Runner != nil {
		ed.liveOptions = s.readEditorOptions
	}
	return ed
}

// listQueryThreshold is the live reading of the parameter that says how many
// matches it takes before the editor asks rather than printing.
//
// A closure rather than a number, for the reason the key bindings are one:
// `LISTMAX=5` typed at the prompt takes effect on the next completion, and a
// value read once at startup would have been the value an rc file left.
//
// Nil where the dialect names no such parameter, which is every dialect but
// one — see EditorStyle.ListQueryThresholdParameter.
func (s *Shell) listQueryThreshold() func() (int, bool) {
	name := s.Editor.ListQueryThresholdParameter
	if name == "" || s.Runner == nil {
		return nil
	}
	return func() (int, bool) {
		value, ok := s.Runner.GetVar(name)
		if !ok {
			return 0, false
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return 0, false
		}
		return n, true
	}
}

// keySequenceWait is the live reading of the parameter that says how long the
// editor waits for the rest of a multi-character key sequence.
//
// The second result is **wait indefinitely**, which is what the reference does
// for zero and for every negative — measured, and the opposite of the obvious
// reading. See EditorStyle.KeySequenceWaitParameter, which carries the grid.
//
// A closure rather than a number, for the reason listQueryThreshold above is
// one: `KEYTIMEOUT=200` typed at the prompt takes effect on the next key, and
// a value read once at startup would have been the value an rc file left.
//
// Nil where the dialect names no such parameter, which is every dialect but
// one, and **a nil wait waits no time at all** — the behavior every dialect
// that ignores this already had, so nothing inherits a new default.
// takeUpTheTerminal is the line editor noticing which terminal it is on: the
// first time it reads a line, and each time `$TERM` has changed since. A
// terminal that cannot take a paste's markers turns the dialect's setting for
// them off. See EditorStyle.BracketedPasteOffForTerminals.
func (s Shell) takeUpTheTerminal() {
	setting := s.Editor.BracketedPasteSetting
	if setting == "" || s.Runner == nil ||
		(len(s.Editor.BracketedPasteOffForTerminals) == 0 && !s.Editor.BracketedPasteOffWithoutADescription) {
		return
	}
	c := s.counted()
	term, set := s.Runner.GetVar("TERM")
	first := !c.termTaken
	if !first && term == c.term && set == c.termSet {
		return
	}
	c.term, c.termSet, c.termTaken = term, set, true
	if _, decided := s.Runner.GetVar(setting); first && decided {
		// Decided before any line was read — a `bind` in a startup file,
		// which takes the terminal up itself and then sets the variable.
		return
	}
	if s.cannotTakeThePasteMarkers(term) {
		s.Runner.SetVar(setting, "off")
	}
}

// cannotTakeThePasteMarkers is the dialect's list of terminal names, and a
// name with no description where the dialect counts that too.
func (s Shell) cannotTakeThePasteMarkers(term string) bool {
	if slices.Contains(s.Editor.BracketedPasteOffForTerminals, term) {
		return true
	}
	if !s.Editor.BracketedPasteOffWithoutADescription {
		return false
	}
	return !terminalIsUsable(TerminalCapabilities(func(name string) string {
		v, _ := s.Runner.GetVar(name)
		return v
	}))
}

// bracketedPasteCodes reads the bracketing's two sequences out of the
// parameter the dialect keeps them in, or is nil where it keeps none. See
// EditorStyle.BracketedPasteParameter for the rule and the measurement.
func (s *Shell) bracketedPasteCodes() func() (on, off string) {
	if setting := s.Editor.BracketedPasteSetting; setting != "" && s.Runner != nil {
		// See EditorStyle.BracketedPasteSetting.
		return func() (on, off string) {
			if v, _ := s.Runner.GetVar(setting); v == "off" {
				return "", ""
			}
			return pasteModeOn, pasteModeOff
		}
	}
	name := s.Editor.BracketedPasteParameter
	if name == "" || s.Runner == nil {
		return nil
	}
	return func() (on, off string) {
		codes, ok := s.Runner.GetArray(name)
		if !ok || len(codes) != 2 {
			return "", ""
		}
		off = codes[1]
		if off != "" {
			// The return the fixed sequence carries, which belongs to the end
			// of the line rather than to the code. See pasteModeOff.
			off += "\r"
		}
		return codes[0], off
	}
}

func (s *Shell) keySequenceWait() func() (time.Duration, bool) {
	name := s.Editor.KeySequenceWaitParameter
	if name == "" || s.Runner == nil {
		return nil
	}
	return func() (time.Duration, bool) {
		value, ok := s.Runner.GetVar(name)
		if !ok {
			// An unset parameter is not the same as one holding zero: the
			// dialect named it and the session has not got it, so there is
			// no instruction to follow and the editor waits no time.
			return 0, false
		}
		// A value that is not a number is zero, which is the reference's own
		// arithmetic: it declares the name `integer`, so the assignment
		// stores 0 — and zero waits indefinitely.
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n <= 0 {
			return 0, true
		}
		// Hundredths of a second, which is the unit the grid measured: 200
		// waits through a one-second gap and not through a three-second one.
		return time.Duration(n) * 10 * time.Millisecond, false
	}
}

// searchMatcher is the shell's own pattern matcher for a pattern search, or
// nil where there is no shell to ask.
func (s Shell) searchMatcher() func(pattern, text string) (matched, wellFormed bool) {
	if s.Runner == nil {
		return nil
	}
	return s.Runner.MatchPatternQuietly
}
