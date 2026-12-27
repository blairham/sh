// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package repl

import (
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/blairham/sh/internal/fdset"
)

// Reading a line the way a shell does.
//
// The terminal is in raw mode, so the bytes arrive as they are typed and
// nothing is echoed: this draws the line itself. That is not decoration. The
// moment the cursor can move, the terminal's own echo is wrong — it would
// print an arrow key rather than move — so a shell that offers editing at all
// has to own what is on the screen.
//
// Runes rather than bytes throughout, because a cursor sits between characters
// and not between the halves of one.

// ErrInterrupted is a line the user abandoned with ^C. The line is discarded
// and the prompt comes back; it is not an error the shell should report.
var ErrInterrupted = errors.New("interrupted")

// ErrBroken is a line given up without running: zsh's `send-break`, and a
// widget that ended on an error the line cannot survive (see Line.Broken).
// The prompt comes back with `$?` 1 and nothing recorded — measured
// 2026-10-04 through a pseudo-terminal against zsh 5.9.2, `echo X` then `^G`
// leaves `$?` 1 at the next prompt and `echo X` in no history (#5913).
var ErrBroken = errors.New("broken")

// ErrEndOfInputRefused is a ^D on an empty line that an ignore-EOF setting
// refused, in a dialect that answers a refusal with a fresh prompt: the line
// is ended and the session goes on, after it says so. See
// EditorStyle.IgnoreEndOfInputOption and refuseEndOfInput.
var ErrEndOfInputRefused = errors.New("end of input refused")

// editor holds the line being typed and the history behind it.
type editor struct {
	in  io.Reader
	out io.Writer

	// line is what has been typed, and pos is where the cursor sits in it —
	// an index *between* runes, so 0 is before the first and len(line) is
	// after the last.
	line []rune
	pos  int

	// operateNext is the history entry the *next* read starts on, which is
	// what `C-o` leaves behind: it accepts the line and says that the one
	// after it is to be offered for editing. See operateAndGetNext.
	//
	// **One more than the index**, so that the zero value means "no key has
	// asked" — which is every line but the one after a `C-o`. The polarity is
	// deliberate and is #4249's lesson: an editor built as a bare literal, as
	// the tests in this package build dozens of them, gets the zero value, and
	// a field whose zero meant "start on the first entry" would put a history
	// entry on every fresh prompt in every one of them.
	operateNext int

	// history is every line accepted so far, oldest first. browsing is where
	// Up and Down have walked to: len(history) means "not browsing, on the
	// line being typed".
	history  []string
	browsing int

	// drafts is what the walk has left behind, keyed by the index it was left
	// at — with len(history) standing for the line that was being typed.
	//
	// Because an entry recalled and then edited keeps the edit for as long as
	// the line lasts. Measured on 2026-09-05 in bash 5.3.15 and zsh 5.9.2
	// alike: recall `ls -la`, type `XX`, press Up and then Down, and `ls
	// -laXX` comes back. Accepting or abandoning the line throws all of them
	// away, which is why they live here and not in history — the entry itself
	// is never edited, and the next line starts from the file again.
	drafts map[int][]rune

	// comp answers what a prefix could become, and lastTab says the previous
	// keystroke was already a Tab — which is what makes the second one list
	// the matches rather than repeat a completion that changed nothing.
	// completedBefore is that same fact rolled forward for *this* keystroke,
	// held on the editor rather than in a local because a completion is now
	// reached from two directions: a key, and a widget of the shell's calling
	// one by name through Actions.Perform. A local could only be read by the
	// first.
	comp            Completer
	lastTab         bool
	completedBefore bool

	// bellsOnAPartialCompletion rings for a completion with several matches
	// even where it put a prefix on the line. False is the other shell's
	// answer and the core's; see
	// EditorStyle.BellRingsOnAnAmbiguousCompletionThatInserts.
	bellsOnAPartialCompletion bool
	// silent is a session whose dialect's bell option is off, where nothing
	// the editor does rings. See EditorStyle.BeepOption.
	silent bool
	// ringsOnAFailedWidget rings after a shell widget a key ran returns
	// non-zero. See EditorStyle.RingsWhenAWidgetFails.
	ringsOnAFailedWidget bool
	// ringsOnNothingToActOn rings for an emacs key whose edit found nothing
	// to act on. See ringUnless and
	// EditorStyle.BellRingsWhenAnEditHasNothingToActOn.
	ringsOnNothingToActOn bool
	// ringsOnAFailedEdit rings for the edits that fail outright. See
	// ringUnlessFailed and EditorStyle.BellRingsWhenAnEditFails.
	ringsOnAFailedEdit bool

	// listsMatches draws the matches on the keystroke that found them
	// ambiguous rather than on a second one. False is the answer of a dialect
	// that has no such option and of one whose person has turned it off; see
	// EditorStyle.ListMatchesWithoutASecondKeyOption for the measurement.
	listsMatches bool

	// layout is how a listing's blocks are arranged, read through the
	// dialect's options on the keystroke, because a person sets them at the
	// prompt. Nil is the plain arrangement. See EditorStyle.ListPackedOption.
	layout func() listLayout

	// liveOptions writes the fields above that a dialect's options decide —
	// listsMatches, silent, unfinishedMark and returnsFirst — from the
	// options as they stand now. Nil leaves the fields as they were set,
	// which is every editor a test builds. See readLiveOptions.
	liveOptions func(*editor)

	// menu is the menu completion in flight, where a run of menu keystrokes
	// is going on. See completemenu.go, which is the whole of it.
	menu menuWalk

	// completionNow and completionBefore are what a completion key left
	// behind — the word still ambiguous, and whether its matches were drawn
	// — for this keystroke and the one before it, rolled in the key loop
	// the way lastTab is. They decide whether a completion starts a menu;
	// see menuReason.
	completionNow, completionBefore completionLeft

	// quietSecondKey is a session in which a second completion key does not
	// list the matches either, because the dialect names an option for that
	// and it is off. autoMenu starts a menu completion on a repeated
	// completion, menuFirst starts one on the first, and bellsOnAMenu rings
	// as one starts. See EditorStyle.ListMatchesOnASecondKeyOption,
	// MenuOnARepeatedCompletionOption, MenuOnTheFirstCompletionOption and
	// BellRingsWhenAMenuStarts.
	quietSecondKey bool
	// fill is what a completion key that fills in what the matches agree on
	// counts as. See fillRule and EditorStyle.FillStandsAsideOption.
	fill         fillRule
	autoMenu     bool
	menuFirst    bool
	bellsOnAMenu bool

	// shellComplete asks the shell's own completion system what a word could
	// become, by the name of the action a key's binding named — see
	// Binding.Candidates. Nil is a session whose front end gave it no such
	// way, which is every dialect but one and every key but a completion one.
	shellComplete func(name string, c Completion) []Candidate

	// workingDir is the shell's own directory, asked when a completion is
	// built rather than held, because `cd` moves it under the editor. Nil is
	// a session with nothing to ask — the editor is usable without a Runner.
	workingDir func() string

	// highlighter colors the line as it is typed, and nil draws it plainly —
	// which is what every real shell does. Asked on every redraw; see
	// highlight.go for why that is affordable and why it is never a plugin.
	highlighter Highlighter

	// interrupt is what marks a line abandoned with ^C. Empty draws nothing,
	// which is what two of the four dialects do.
	interrupt string

	// leaving is what marks a read the end-of-input key ended, and it is the
	// word the session leaves with — the other half of the pair interrupt is
	// one of. Empty draws nothing, which is what four of the five dialects do
	// and what a read a *command* asked for gets whatever the dialect says:
	// `vared` ending on ^D is not the session ending. See readValue, and
	// stopped for the measurement.
	//
	// Given per read by the loop rather than once by newEditor, because it is
	// only the read at a **fresh** prompt that this word belongs to — see the
	// loop in repl.go.
	leaving string

	// wroteLeaving records that the read that just ended wrote it, so that
	// the session does not write it a second time under the row it is
	// already on. Cleared at the top of every read, so it always speaks for
	// the last one and never for an earlier one — a ^D a stopped job held the
	// session through wrote the word and did not end the session, and the
	// line typed after it has not written anything.
	wroteLeaving bool

	// bracketedPaste says this dialect asks the terminal to wrap pasted text
	// in markers, and pastedStyle and pastedStyleEnd are what a run that
	// arrived that way is drawn in. pastedFrom and pastedTo are the run
	// itself, in positions in the line, and are equal when the line holds no
	// paste — which is every line until one arrives and again from the next
	// keystroke on. See paste.go.
	bracketedPaste bool
	// pasteCodes is what asks for the bracketing and what takes it back, read
	// at the start of each line, where the dialect keeps them in a parameter.
	// Nil is the two fixed sequences in paste.go. See
	// EditorStyle.BracketedPasteParameter.
	pasteCodes func() (on, off string)
	// pasteOff is the sequence that takes the bracketing back at the end of
	// the read in hand, still to be written; empty once it has been, and for
	// a read that never asked. See takePasteOff.
	pasteOff string
	// last is the widget the keystroke before this one ran, keyBytes the
	// bytes the keystroke in hand has read so far and keyBinding the binding
	// that claimed it, if one did. See noteLastKey.
	last       LastWidget
	keyBytes   []byte
	keyBinding *Binding
	// count is the prefix argument being typed or about to be spent, and
	// countRepeat how many more times the keystroke that spent it is to be
	// played. See prefixarg.go.
	count       prefixCount
	countRepeat int
	// prefixArgument says ESC and a digit, or ESC and a minus, set a count.
	prefixArgument bool
	// countPrompt, countAsReadline, negativeTypesNothing, countStops,
	// caseBackward, transposeWordsCount, yankCount, killLineSign and
	// transposeNoNegative are EditorStyle.CountPrompt, CountReadAsReadline,
	// NegativeCountTypesNothing, CountStopsWhereItCannotAct,
	// NegativeCaseCountGoesBackward, TransposeWordsCountAsReadline,
	// YankLastArgCountAsReadline, KillLineReadsOnlyTheSign and
	// TransposeCharsTakesNoNegativeCount.
	countPrompt          string
	countAsReadline      bool
	negativeTypesNothing bool
	countStops           bool
	caseBackward         bool
	transposeWordsCount  bool
	yankCount            bool
	killLineSign         bool
	transposeNoNegative  bool
	// countRunning is a counted key being played under countStops, and
	// countActed whether a press of it has acted yet. See ringUnless.
	countRunning, countActed bool
	// countKey says the keystroke in hand was more of a count, read while a
	// binding was being matched, so it spends nothing.
	countKey bool
	// keyNumeric is the count the keystroke in hand spent, handed to a widget
	// of the shell's as Line.Numeric.
	keyNumeric *int
	// transformTermcap is Shell.TransformTermcap bound to the session's
	// context, or nil. See termcaptransform.go.
	transformTermcap func(code, arg string) (string, bool)
	// postdisplay is text drawn after the line's end without being part of
	// the line: an inline suggestion. The shell that has it calls it
	// `POSTDISPLAY`, a widget sets it, and it lives for the rest of the read —
	// see Line.Postdisplay, which carries the measurements (#4217).
	//
	// It is not in e.line and never reaches the shell as a command. What it
	// does reach is every calculation about the *screen*: it is displayed, so
	// it takes cells, moves the end of the drawn text to the right, and is
	// what the cursor has to come back over.
	postdisplay string
	// predisplay is the same thing drawn before the line: `PREDISPLAY`, see
	// Line.Predisplay. It moves every position in the line to the right by
	// its width, which is why geometry asks displayPos and not pos.
	predisplay string
	// specials says the shell has special widgets to ask for at all. See
	// EditorStyle.SpecialWidgets.
	specials bool
	// inShell says one of the shell's own actions is running — a widget, a
	// special widget or a descriptor handler — so a redraw it makes asks for
	// no special widget. See specialwidgets.go.
	inShell bool

	// noTerminal says this session's input is **not** a terminal, which is not
	// the same question as whether there is an editor: the editor reads bytes
	// and a pipe delivers bytes, so a session on a pipe has one (#4249). What
	// the terminal decides is what may be *written* — a paste cannot be
	// bracketed by something that is not a terminal, and a transcript nobody
	// can rewrite does not want redrawing.
	//
	// Negative so that the zero value is a terminal, which is what every
	// editor built without saying is: this field narrows an old behavior
	// rather than turning a new one on, and a default that made a terminal
	// look like a pipe would change what is drawn for every caller that has
	// not heard of it.
	noTerminal bool
	// noMotion says the terminal cannot move the cursor right, so the line
	// is drawn the way nomotion.go says. Asked again for every read, because
	// `$TERM` is a parameter a person can assign.
	noMotion bool
	// motion is the terminal's own sequences for moving and erasing, read
	// for every read like noMotion; nil is ANSI. See terminalmotion.go.
	motion         *terminalMotion
	pastedStyle    string
	pastedStyleEnd string
	// controlStyle and controlStyleEnd are what a control character's caret
	// is drawn between. See EditorStyle.ControlCharacterStyle.
	controlStyle    string
	controlStyleEnd string
	pastedFrom      int
	pastedTo        int
	// pastedStyleNow is Shell.PastedTextStyle, asked when a run is marked;
	// yankIsPasted is EditorStyle.YankIsDrawnAsPasted. See markPasted.
	pastedStyleNow func() (on, off string)
	yankIsPasted   bool

	// killed is what the last kill took off the line, and ^Y puts it back.
	// Kills that follow one another go into it together, which is what
	// killing and killedBefore keep track of. It outlives the line: measured,
	// a word killed on one line yanks back on the next.
	killed                []rune
	killing, killedBefore bool
	// called is whether a widget call has finished since this keystroke
	// began, which is what says whose kill a kill joins: the keystroke's
	// before it for the first call, and the call before it after that. See
	// Actions.WidgetCalled.
	called bool

	// search is the history walk restricted to what the line already said —
	// the state that makes a run of them one walk rather than a new search per
	// keystroke. See browseMatching, which is the whole of it.
	search matchingWalk

	// typedKey is the character this keystroke is about, and selfInsert is
	// what the shell calls putting it in the line — empty for a dialect that
	// does not name it, and then a printable key never leaves this package.
	//
	// The key is held rather than passed because the thing that may need it is
	// several frames away and on the other side of the shell: a widget
	// wrapping `self-insert` reaches the real insertion by calling `zle
	// .self-insert`, which comes back through repl.Actions as
	// WidgetSelfInsert, with nothing in the call that says which key. See
	// widgets.go.
	typedKey   rune
	selfInsert string
	// message is the text a widget's `zle -M` put under the line. See
	// Actions.Message.
	message string
	// tabOnBlank is EditorStyle.TabOnABlankLineTypesItself.
	tabOnBlank bool
	// rowEnded is the line's row having been ended under it — by a
	// diagnostic written while a widget ran, or by a listing the line is
	// drawn again under — so the next draw puts the whole prompt back. See
	// diagnosticrow.go, and list.
	rowEnded bool
	// undoLimit is the change a key's undo stops at, 0 for none. See
	// Actions.UndoLimit.
	undoLimit int
	// sendBreakOnControlG is EditorStyle.SendBreakOnControlG.
	sendBreakOnControlG bool
	// wideEmacsKeymap is EditorStyle.WideEmacsKeymap, and the two words are
	// EditorStyle.WhichCommandWord and RunHelpWord.
	wideEmacsKeymap               bool
	whichCommandWord, runHelpWord string
	// wordKeys, quotedInsertInViInsert, quotedInsertInViCommand,
	// capitalizeFirstCharacter and transposeToLineEnd are the EditorStyle
	// fields of the same names.
	wordKeys                 bool
	quotedInsertInViInsert   bool
	quotedInsertInViCommand  bool
	capitalizeFirstCharacter bool
	transposeToLineEnd       bool
	// zshViInsert is EditorStyle.ZshViInsertKeymap, and viInsertStart is
	// where the stretch of vi insert mode the cursor is in began: the start
	// of the line on a fresh one, and wherever a command-mode key entered
	// insert mode after that. See viinsertkeys.go.
	zshViInsert   bool
	viInsertStart int
	// viInsertTypes is EditorStyle.ViInsertTypesTheseKeys.
	viInsertTypes string
	// readlineViInsert, menuReturns, viUndoReadline and undoRings are
	// EditorStyle.ReadlineViInsertKeymap, MenuReturnsToTheWord,
	// ViUndoAsReadline and UndoRingsWithNothingToUndo. viUndoFrozen says
	// this line has been in command mode, under the third.
	readlineViInsert bool
	menuReturns      bool
	viUndoReadline   bool
	undoRings        bool
	viUndoFrozen     bool
	// viQuotedInsertKey and quotedInsertAbandons are EditorStyle.ViQuotedInsert
	// and QuotedInsertAbandonsOnControlC.
	viQuotedInsertKey    bool
	quotedInsertAbandons bool
	// namedWidgets is Shell.NamedWidgets: every widget a name reaches, for
	// execute-named-cmd. Nil is a session that names none.
	namedWidgets func() map[string]Binding
	// listOnControlD is EditorStyle.ListOnControlD, and
	// continuationListsOnControlD is ControlDAtAContinuationLists.
	listOnControlD              bool
	continuationListsOnControlD bool
	// completionReadsContinuation is
	// EditorStyle.CompletionReadsTheContinuation.
	completionReadsContinuation bool
	// breakRequested is a send-break an action asked for, which the key loop
	// acts on at its top. See keyLoop.
	breakRequested bool
	// breakQuiet is that send-break being one a widget asked for by name,
	// which rings no bell. See sendBreak.
	breakQuiet bool
	// recursive is how many recursive-edits are running, and recursiveBroke
	// whether the innermost one ended other than by accepting. See
	// recursiveEdit.
	recursive      int
	recursiveBroke bool
	// broken is a widget the shell ran having ended on an error the line
	// gives up for. See Line.Broken.
	broken bool
	// partialKey is the first part of a character an action handed in a
	// byte at a time, held until the rest arrives. See adoptKeys.
	partialKey []byte

	// changes is the line as it was before each change, oldest first, and
	// `^_` walks back through it. typing and typedBefore say whether this
	// keystroke and the one before it were characters typed into the line,
	// which is what decides whether a dialect that groups a run of typing
	// puts another entry on the stack. See undo.go.
	changes              []snapshot
	typing, typedBefore  bool
	undoPerKeystroke     bool
	undoRestoresCursor   bool
	lastArg              lastArgWalk
	lastArgStaysOnOldest bool
	// lastWordArguments is EditorStyle.InsertLastWordTakesArguments, and
	// actionArgs the arguments a widget's call of an action named — which
	// only insert-last-word reads. See lastarg.go.
	lastWordArguments bool
	actionArgs        []string
	// performCandidates is the shell completion a widget's call of a
	// completion action named, for the length of that call. See
	// CompletionActions.
	performCandidates string
	// historyCount is how many lines the session has entered, which is what
	// numbers the one being edited — `$HISTNO`. Nil outside a Shell.
	historyCount func() int

	// What this dialect calls a word, and what its kills do with one. See
	// EditorStyle, which is where each of these was measured.
	wordChars                  string
	wholeLineKill              bool
	killBeforeCursorUsesWords  bool
	forwardWordStopsBeforeNext bool
	transposeAtStart           bool

	// What a reverse incremental search is drawn as, and where. See
	// HistoryStyle.
	searchPrompt        string
	searchFailed        string
	searchForward       string
	searchForwardFailed string
	searchBelow         bool
	// searchMatch is the shell's own pattern matcher, which a pattern search
	// reads its query with. Nil reads every query as plain text.
	searchMatch func(pattern, s string) (matched, wellFormed bool)
	// searchInvalid and searchForwardInvalid are the wording for a pattern
	// query the shell will not compile yet. See HistoryStyle.
	searchInvalid        string
	searchForwardInvalid string
	// searchOnControlX puts the two plain searches behind `^X r` and `^X s`
	// as well, which one dialect's default keymap does. See
	// EditorStyle.SearchOnControlX.
	searchOnControlX bool
	// searchSmartCase and searchCaretAnchors are
	// HistoryStyle.SearchIgnoresCaseUnlessTold and
	// HistoryStyle.SearchCaretAnchors.
	searchSmartCase    bool
	searchCaretAnchors bool
	// searchForwardEndsAtMatchEnd is HistoryStyle.SearchForwardCursorAtMatchEnd.
	searchForwardEndsAtMatchEnd bool
	// searchNewlineAccepts is one dialect's answer and the zero value is the
	// other two's, deliberately: a newline ending the search is the search's in
	// bash and ksh93 and accepts the line in zsh, so an editor built as a bare
	// literal takes the majority. See HistoryStyle.SearchNewlineAcceptsTheLine.
	searchNewlineAccepts bool
	// searchInterruptAborts is the same kind of answer about `C-c`: zsh
	// takes it for the search and bash for the line. See
	// HistoryStyle.SearchInterruptAbortsTheSearch.
	searchInterruptAborts bool

	// actionStatus is the status the action just performed ends with, for
	// the few whose ending a widget can see. Zeroed before every action an
	// outside caller asks for; see editorActions.Perform.
	actionStatus int
	// searchKey is the key that ended the last reverse search, or nothing
	// where none did. A widget that ran the search reads it as `$KEYS`
	// afterwards; see editorActions.Perform.
	searchKey []byte

	// pushed is input this editor reads before it reads the terminal: the byte
	// a search mode took and did not want, or characters an action outside the
	// editor put back. First in the slice is read first. See pushBack and
	// pushKeys.
	//
	// A queue rather than the one byte it used to be, because the second
	// source can push more than one at a time and can push again before the
	// first is read — measured, two pushes in one widget are read newest
	// first, each in its own order. One byte could hold neither.
	pushed []byte

	// held is input the terminal has already delivered and this editor has
	// not read yet, and the two indices into it.
	//
	// A reader that took one byte per Read would be correct and would make a
	// *paste* quadratic: a paste arrives as one write, every byte of it
	// redraws the whole line, and redrawing an n-byte line n times is n²
	// bytes back to the terminal — 88KB for a 405-byte line against bash's
	// 410, measured (#1742). Buffering is what lets inputPending answer,
	// which is what lets the drawing wait until the input runs out.
	held [4096]byte

	// oneByte reads a byte at a time and asks the descriptor, rather than
	// held, whether more input is there. It is set for a session whose
	// input is a pipe or a file, where the dialect takes nothing past the
	// line: what comes after the line stays on the descriptor for a `read`
	// typed at the prompt. Measured 2026-10-07, bash 5.3.20 `-i` on a pipe
	// hands `read x` the next line (#6334). The paste cost described above
	// is still avoided, because inputPending asks the descriptor and a
	// paste is input that is already there. See
	// interp.Semantics.PromptReadSize.
	oneByte bool
	heldLen int
	heldPos int

	// pendingDraw records that the line has changed since it was last drawn,
	// because a redraw was skipped while more input was already waiting. Any
	// path that needs the screen to match the line flushes it — see endLine,
	// which is where a line's last draw has to happen whether the input ran
	// out or not.
	pendingDraw bool

	// What to do about output that never ended its line, before the prompt is
	// drawn over it. unfinishedMark is written where the output stopped, and
	// returnsFirst says the cursor goes to the start of the row first — which
	// is also what the marking is built on. See EditorStyle, and freshRow.
	unfinishedMark string
	returnsFirst   bool
	clearBefore    string
	// eraseAfterPrompt is written after the prompt, where the line starts,
	// and pasteAfterPrompt and pasteOffFirst move the bracketed-paste
	// requests. See EditorStyle.EraseAfterThePromptCapability and
	// EditorStyle.PasteModeAfterThePrompt.
	eraseAfterPrompt string
	pasteAfterPrompt bool
	pasteOffFirst    bool
	// pasteOnLater is the bracketed-paste request held for after the prompt.
	pasteOnLater string
	// markShortOfTheEdge pads the unfinished-output mark one column short of
	// the edge. See EditorStyle.MarkPaddingNeedsTheCapability.
	markShortOfTheEdge bool

	// What to ask before printing a large listing, and how to read the
	// answer. See EditorStyle.
	listQuery       string
	listQueryEchoes bool
	listQueryStrict bool
	// listQueryTakesItsRow is EditorStyle.ListQueryAnswerTakesTheQuestionsRow,
	// and listHere is the question having been answered yes under it: the
	// listing starts on the row the cursor is already on.
	listQueryTakesItsRow bool
	listHere             bool
	// returnsToTheLine is whether a listing is followed by the cursor going
	// back up to the line rather than by the line drawn again under it —
	// zsh's ALWAYS_LAST_PROMPT, read on the keystroke. Nil is never. And
	// listingBelow is that a listing is on the screen under the line, so
	// drawing the line must not erase below it until the line is ended.
	// See returnToTheLine.
	returnsToTheLine func() bool
	listingBelow     bool
	// listThreshold is how many matches it takes before the question is
	// asked, read fresh on every completion because it is a parameter a
	// person sets at the prompt — the same shape `bindings` has and for the
	// same reason. Nil where the dialect has no such parameter, which keeps
	// the built-in count. See confirmList and EditorStyle.ListQueryThresholdParameter.
	listThreshold func() (int, bool)

	// listScroll is the prompt a paged listing stops under, and whether
	// listings are paged. See Shell.ListScrollPrompt and listscroll.go.
	listScroll func(ListScrollView) (string, bool)

	// listBack is list's word to returnToTheLine that the listing it just
	// drew ended on its own last row, for the cursor to go back up from.
	listBack bool

	// keyWait is how long to wait for the rest of a multi-character key
	// sequence, and whether to wait indefinitely — read fresh on the key for
	// the reason listThreshold is read fresh on the completion. Nil where the
	// dialect names no such parameter, and then nothing is waited for at all,
	// which is what every dialect did before there was a wait. See
	// escapeIsTheModeSwitch and EditorStyle.KeySequenceWaitParameter.
	keyWait func() (time.Duration, bool)

	// bindings is what a person rebound, asked fresh for every key because
	// `bindkey` is a command run at the prompt as well as in an rc file. Nil,
	// or an empty table, is a session where nothing was rebound and every key
	// reaches the dispatch below. See bindings.go.
	//
	// Asked for the keymap the editor is *in*, which is the whole of what
	// makes a binding written into a command map live: before there was a
	// command mode to be in, the map existed and nothing ever read it.
	bindings func(Keymap) map[string]Binding

	// vi says whether this session edits the vi way, viCommand says it is in
	// command mode right now, and find is the last `f` or `t` for `;` and `,`
	// to repeat. viInsertSkipsBlanks is where `I` puts the cursor, which is a
	// dialect's answer. See vi.go, which is the whole of the mode.
	vi                  func() bool
	viCommand           bool
	viInsertSkipsBlanks bool
	find                viFind

	// runFunc runs one of the shell's own actions over the line, where the
	// front end gave this session a way to. Nil is a session with no such
	// way, and a key bound to one then does nothing — see
	// runShellWidget.
	runFunc func(name string, in Line, ed Actions) (Line, bool)

	// watch is which descriptors the shell wants waited on beside the
	// terminal, descriptorReady is how one that woke is answered, and inFd is
	// the descriptor a key arrives on — negative where the session's input is
	// not one. Nil watch or nil descriptorReady is a session that waits on
	// the terminal alone. See watchfd.go.
	watch           func() []int
	descriptorReady func(fd int, in Line, ed Actions) (Line, bool)
	inFd            func() int

	// wake is a descriptor that becomes readable when something a theme
	// draws has arrived, woke takes that readiness back off it, and rerender
	// draws the prompt again from the facts as they now stand. All three nil
	// in a session whose prompt nothing publishes to, which is every session
	// until a theme has an asynchronous segment in it. See promptasync.go and
	// reprompt.go.
	wake     func() int
	woke     func()
	rerender func(cols int) (drawnPrompt, bool)

	// promptAgain renders the prompt afresh for `zle reset-prompt`, or is nil
	// in an editor with no shell behind it. See Shell.promptAgain.
	promptAgain func(cols int) drawnPrompt

	// promptNow is the prompt drawn in place of the one this read began
	// with, once something has drawn one — a reset-prompt or a re-render.
	// The read loop, the actions a widget calls and the redraws all carry
	// the prompt by value, so each asks live for the one on the screen.
	promptNow *drawnPrompt

	// preRedrawDue is whether the key being handled is still owed its call
	// to the pre-redraw widget. zsh makes that call once per key, before the
	// key's draw, whether or not the key drew anything: measured 2026-10-04
	// against zsh 5.9.2, `ab` in one read is two calls (`B=[a]`, then
	// `B=[ab]`), and a `forward-char` at the end of the line, which moves
	// nothing, is a call too (#5945). Tying the call to the redraw gave one
	// call for the pair and none for the motion.
	preRedrawDue bool

	// answerInterrupt answers a ^C typed during the read, and reports whether
	// the line is kept. Set by the session for the length of a prompt's read
	// and nil otherwise, where a ^C gives the line up as it always has. See
	// Shell.answerInterrupt and keepsTheLineOnInterrupt.
	answerInterrupt func() bool

	// endOfInputRefusals answers how many ^D on an empty line this session
	// refuses before it lets one end it, and whether it refuses any. Set by
	// the session for the length of a prompt's read, and nil otherwise —
	// a ^D that ends a read a *command* asked for is that read's end of
	// input and nothing to refuse. See refuseEndOfInput.
	endOfInputRefusals func() (int, bool)

	// endOfInputRefused is the line a refusal draws, and
	// refusalStaysOnTheLine says how: see
	// EditorStyle.EndOfInputRefusalStaysOnTheLine.
	endOfInputRefused     string
	refusalStaysOnTheLine bool
	// noWordStaysOnTheRow is EditorStyle.EndOfInputWithNoWordStaysOnTheRow.
	noWordStaysOnTheRow bool

	// refusedInARow counts the ^D refused since the session last ran a
	// command, which is what both shells count — the loop sets it back to
	// zero when a line runs. Kept on the editor because the editor outlives
	// every read, and the count has to: an empty line typed between two ^D
	// does not start it again.
	refusedInARow int

	// jobWake is a second descriptor of exactly that shape, and it becomes
	// readable when a background job has *ended*. jobWoke takes the readiness
	// back off it and jobNotices writes what there is to say, reporting
	// whether it said anything. The function it is handed runs just ahead of
	// the first notice and never when there is none. See reportJobs. All three nil in a session whose dialect
	// holds the notice for the next prompt, which is four dialects of five.
	//
	// Separate from wake rather than folded into it because the two are
	// answered differently: a published segment re-renders the prompt in
	// place, and a finished job puts a line of its own above it. One
	// descriptor with a flag beside it would be the same thing written less
	// plainly. See jobnotify.go.
	jobWake func() int
	jobWoke func()

	// resizeWake is the descriptor a window resize pokes, resizeWoke takes
	// the poke back off, and resized is what the session does about the new
	// size before the line is drawn again. See resizeRedraw.
	resizeWake func() int
	resizeWoke func()
	resized    func()
	jobNotices func(before func()) bool

	// width is how many columns the terminal has, asked each time it is
	// needed; nil, or an answer of 0, means it will not say. row is which
	// screen row the last draw left the cursor on, counted from the row the
	// prompt starts in — 0 until the line is long enough to wrap.
	width func() int
	// height is how many rows it has, asked the same way and for one
	// question: whether a completion listing would fit the screen, which is
	// what `LISTMAX=0` asks. See editor.listQueryAsks.
	height func() int

	// transient answers what the prompt collapses to once the line has been
	// accepted, or "" for a prompt that stays as it was drawn. Nil is the
	// same as "". See transientprompt.go.
	transient TransientPrompt
	row       int

	// drawn is what the last redraw put on the screen, and is what lets the
	// next one write only the difference. See repaint.go — including why
	// nothing has to remember to invalidate it.
	drawn drawnLine

	// prebuffer is the lines of the command already entered at a
	// continuation prompt, asked of the session — see Line.Prebuffer.
	prebuffer func() string
	// bufferStack is the lines push-line put aside, the last on the end;
	// editAgain and editAgainText are a push-line-or-edit waiting to end the
	// read. See pushline.go.
	bufferStack   []snapshot
	editAgain     bool
	editAgainText string
	// poppedLine is a read that began from a line taken off bufferStack,
	// which is a change an undo takes back. See popPushedLine.
	poppedLine bool
	// acceptRequested is an action that ends the read as Return would, asked
	// for from inside the key loop rather than by the key that ends it:
	// accept-and-hold. Answered at the top of the loop, where every key's
	// path comes back.
	acceptRequested bool
	// interruptRequested is the same for a ^C an action read for itself,
	// which abandons the line as the key would have. See quotedInsert.
	interruptRequested bool

	// lineStart is the text this read begins from, where a command handed the
	// editor one rather than a prompt asking for a fresh line. Zero is every
	// read at a prompt. See lineread.go, which is the whole of it.
	lineStart lineStart
}

// atAContinuationListing is whether `^D` on an empty line lists rather than
// ends input: a continuation prompt — some of the command already entered —
// in a dialect that says so. See EditorStyle.ControlDAtAContinuationLists.
func (e *editor) atAContinuationListing() bool {
	return e.continuationListsOnControlD && e.listOnControlD && !e.lineStart.seeded &&
		e.prebuffer != nil && e.prebuffer() != ""
}

// readLine reads one line, drawing it as it is typed.
//
// It returns io.EOF for ^D on an empty line — which is how a shell is told to
// exit — and ErrInterrupted for ^C, which abandons the line without exiting.
func (e *editor) readLine(prompt drawnPrompt) (string, error) {
	e.line, e.pos = e.line[:0], 0
	e.promptNow = nil
	e.preRedrawDue = false
	// Nothing has been written on the way out of this read yet. Here rather
	// than where the word is written, so that the answer belongs to the read
	// being started and not to whichever earlier one last ended in ^D.
	e.wroteLeaving = false
	// A line push-line put aside comes back here, on the main prompt's
	// read only: a continuation prompt is the same command and not the next
	// one. See pushline.go.
	if e.prebuffer == nil || e.prebuffer() == "" {
		e.popPushedLine()
	}
	if e.lineStart.seeded {
		// A command handed over the line rather than asking for a fresh one,
		// so the text it supplied is what is on it and the cursor is after
		// that text. Measured: `vared v` with `v=hello` draws `hello` with
		// the cursor at its end, and typing appends. See lineread.go.
		e.line = append(e.line, []rune(e.lineStart.text)...)
		e.pos = len(e.line)
	}
	e.browsing = len(e.history)
	e.operateAndGetNext()
	// And nothing is drawn after the line yet. Measured: a postdisplay lives
	// for the read that set it and the next one starts with none — the widget
	// asked about it at the following prompt found it empty (#4217).
	e.postdisplay = ""
	e.predisplay = ""
	e.row = 0
	// Fresh for every line: an edit made to a recalled entry lasts as long as
	// the line does and no longer, which is what both shells do — see drafts.
	e.drafts = map[int][]rune{}
	// Nothing to take back yet. Measured, `^_` at a fresh prompt does nothing
	// in both shells however much was edited on the line before it, so the
	// stack belongs to the line rather than to the session.
	e.changes, e.viUndoFrozen = nil, false
	if e.poppedLine {
		// A line taken off the buffer stack is the first change made to
		// this one, and undo takes it back to the empty line. See
		// popPushedLine.
		e.poppedLine = false
		e.changes = append(e.changes, snapshot{})
	}
	e.acceptRequested, e.interruptRequested = false, false
	e.undoLimit = 0
	e.message = ""
	e.lastArg = lastArgWalk{}
	// Every line starts in insert mode, which is measured: Escape leaves
	// command mode nowhere, and a line accepted from it is followed by a
	// prompt that takes typing.
	e.viCommand = false
	e.viInsertStart = 0
	e.find = viFind{}
	// The ground the prompt goes on. The row output stopped part-way along
	// was marked before the prompt hooks ran; this is the return and the
	// erase that follow them. See groundForPrompt and markUnfinished.
	e.groundForPrompt()
	// Nothing is pasted on a line that has not started, and no count is
	// waiting to be spent.
	e.forgetPaste()
	e.count, e.countRepeat = prefixCount{}, 0
	e.countRunning, e.countActed = false, false
	if e.bracketedPaste && !e.noTerminal {
		// The terminal is asked to mark pasted text for the length of this
		// read, and the request is taken back on the way out — where the
		// command about to run wants its own answer, and would otherwise be
		// handed markers it never asked for. Deferred rather than written at
		// each of the ways out, because there are four of them and one of
		// them is the input failing. See paste.go for what the two sequences
		// are and what was measured.
		on, off := pasteModeOn, pasteModeOff
		if e.pasteCodes != nil {
			on, off = e.pasteCodes()
		}
		if e.pasteAfterPrompt {
			// Written after the prompt instead. See pasteOnAfterPrompt.
			e.pasteOnLater = on
		} else {
			e.write(on)
		}
		// Held rather than written by the defer outright, because one way
		// out writes it earlier than the rest: see takePasteOff.
		held := e.pasteOff
		e.pasteOff = off
		defer func() {
			if e.pasteOff != "" {
				e.write(e.pasteOff)
			}
			e.pasteOff = held
		}()
	}
	// The leading rows first and once — every redraw after this rewrites only
	// the last row. See drawnPrompt.
	var opening strings.Builder
	opening.WriteString(prompt.lead)
	opening.WriteString(prompt.text)
	// Then what the dialect writes where the line will start: the erase,
	// before the right prompt it would otherwise take off the row — measured
	// 2026-10-07, zsh 5.9.2 with `RPS1=TIME` under xterm writes `P> \e[K`,
	// then the move to the edge and `TIME`. See
	// EditorStyle.EraseAfterThePromptCapability.
	opening.WriteString(e.eraseAfterPrompt)
	m := e.moves()
	var row *rowView
	if m.asTheScreenIs {
		// Nothing typed yet: the prompt, and blanks after it.
		row = &rowView{
			promptText: prompt.text, promptCells: prompt.cells, promptFixed: prompt.lead != "",
			promptCost: len(prompt.text) + 2*prompt.regions + prompt.counted,
			cells:      make([]string, max(e.cols(), 0)+1),
		}
	}
	if end, ok := m.writeRightPromptOnly(&opening, prompt, 0, e.cols(), row); ok {
		// And back to where the line starts: from the right prompt's end,
		// the way every other move is chosen — `\e[31D` in the measurement
		// above — or, by the fewest bytes, from a carriage return.
		switch {
		case m.asTheScreenIs && end < e.cols():
			m.writeColumn(&opening, end, prompt.cells, nil)
		case m.asTheScreenIs:
			// Against the very edge, where the wrap is still pending and
			// no move left counts from a column the cursor is in: from the
			// row's start, `TIME\r\e[48C` with `ZLE_RPROMPT_INDENT=0`.
			opening.WriteString("\r")
			m.writeColumn(&opening, 0, prompt.cells, row)
		default:
			opening.WriteString("\r")
			opening.WriteString(m.rightBy(prompt.cells))
		}
	}
	// And the bracketed-paste request the dialect holds until here.
	opening.WriteString(e.pasteOnLater)
	e.pasteOnLater = ""
	e.write(opening.String())
	e.promptDrawn(prompt)
	if e.noTerminal {
		// With no terminal, what was just written *is* the whole of the row,
		// so the first draw of the line may write the line alone — see
		// echoedTail. Recorded here only for that session: on a terminal the
		// first keystroke draws the prompt again, which is what it has always
		// done and what the pty instruments are written against.
		e.recordDrawn(prompt, "", 0)
	}
	// The shell's own word on the new line, before any key: what it puts on
	// the line is drawn by the branch below, as a seeded line is.
	e.specialWidget("zle-line-init", prompt)
	if len(e.line) > 0 {
		// A line that starts with something on it has to be drawn before the
		// first key rather than by it — the redraws below are a keystroke's,
		// and a read nobody typed into would otherwise show the prompt and
		// nothing else. Only reachable for a read a command handed text to;
		// a prompt's line is empty here. Measured: `vared v` with `v=hello`
		// draws `hello` at once.
		e.redraw(prompt)
	}

	return e.keyLoop(prompt)
}

// keyLoop reads keys and acts on them until the line ends — the read loop of
// readLine with none of the starting of a line, so that recursive-edit can run
// it again over the line a widget is holding. See recursiveEdit.
func (e *editor) keyLoop(prompt drawnPrompt) (string, error) {
	var buf [1]byte
	for {
		e.readLiveOptions()
		if k := e.requested(prompt); k.ended {
			return k.line, k.err
		}
		// A draw a typed character put off because more input was in hand,
		// and the input has run out without anything drawing it. That is a
		// read that ended on a key which draws nothing — `abc` and an
		// unbound `\e[15~`, `\ez` or an empty paste in one write — and
		// without this the `abc` sits in the line, invisible, until the next
		// keystroke (#5881). Here, before anything waits, because this is
		// the one place every key's path comes back through: zsh 5.9.2 shows
		// `abc` for each of those at once. A count about to replay its key
		// is more input, so it is left to that key's own draw.
		// The prompt on the screen, which a widget the last key ran may have
		// replaced. See promptNow.
		prompt = e.live(prompt)
		e.drawWhatIsOwed(prompt)
		// Whatever the shell asked to be told about goes first, because this
		// is where a session waits and there is nowhere else to notice from.
		// Here rather than inside nextByte, and that is the load-bearing
		// half: nextByte is also how the *rest* of a key sequence arrives —
		// see readByte — and a handler that printed between ESC and the byte
		// after it would print into the middle of a keystroke. Only the wait
		// for a key's *first* byte is an idle moment. It costs nothing in a
		// session with no descriptor armed, which is every session that has
		// not asked; see watchfd.go.
		//
		// The keystroke that spent a count is played again, from the bytes it
		// was read as, before anything else is read — and before the wait
		// for a descriptor, which waits for the terminal unless input is
		// already in hand, and so held the rest of a count's presses back
		// until the next key arrived (#6248). See prefixarg.go.
		e.replayCountedKey()
		prompt = e.serveDescriptors(prompt)
		n, err := e.nextByte(buf[:])
		if err != nil {
			return e.inputEnded(prompt, err)
		}
		if n == 0 {
			continue
		}
		// What the keystroke before this one ran, now that it is over, and
		// the start of this one's record.
		e.noteLastKey()
		// A key has begun, and it is owed one pre-redraw call. See
		// preRedrawDue.
		e.preRedrawDue = true
		e.keyBytes, e.keyBinding = append(e.keyBytes[:0], buf[0]), nil
		// A count typed before this key is spent by it. Some keys spend it
		// here and are done — see spendCount — and the rest are played as
		// many times as it says.
		handled, b := e.spendCount(buf[0], prompt)
		if handled {
			continue
		}
		buf[0] = b
		e.turnOverKeyState()
		if k := e.actOnKey(buf[0], prompt); k.ended {
			return k.line, k.err
		}
	}
}

// keyResult is what acting on one key came to: whether the key was dealt
// with, and whether it ended the read and with what.
type keyResult struct {
	handled bool
	ended   bool
	line    string
	err     error
}

// keyHandled is a key dealt with, the read going on.
var keyHandled = keyResult{handled: true}

// keyEnds is a key that ended the read with line and err.
func keyEnds(line string, err error) keyResult {
	return keyResult{handled: true, ended: true, line: line, err: err}
}

// interrupted is a ^C's answer: the line kept where the session keeps it,
// and abandoned otherwise.
func (e *editor) interrupted(prompt drawnPrompt) keyResult {
	if e.keepsTheLineOnInterrupt(prompt) {
		return keyHandled
	}
	return keyEnds(e.abandon(prompt))
}

// endOfInputOr is end of input on an empty line, unless the session refuses
// it. See refuseEndOfInput (#6239).
func (e *editor) endOfInputOr(prompt drawnPrompt) keyResult {
	if refused, err := e.refuseEndOfInput(prompt); refused {
		if err != nil {
			return keyEnds("", err)
		}
		return keyHandled
	}
	return keyEnds(e.stopped(prompt))
}

// requested ends the read where an action asked it to. A send-break an action
// asked for — `zle send-break` from a widget, or a key bound to it — ends the
// read here, the one place every key's path comes back through.
func (e *editor) requested(prompt drawnPrompt) keyResult {
	if e.editAgain {
		return keyEnds(e.editTheWholeCommand(prompt))
	}
	if e.acceptRequested {
		e.acceptRequested = false
		return keyEnds(e.accepted(prompt), nil)
	}
	if e.interruptRequested {
		// A ^C an action read as the key after its own — quoted-insert's.
		e.interruptRequested = false
		if k := e.interrupted(prompt); k.ended {
			return k
		}
	}
	if e.breakRequested {
		e.breakRequested = false
		quiet := e.breakQuiet
		e.breakQuiet = false
		return keyEnds(e.sendBreak(prompt, !quiet))
	}
	return keyResult{}
}

// drawWhatIsOwed makes the draws the last key owes and did not make.
//
// The pre-redraw call the key just handled is owed and did not get,
// because it drew nothing — a motion that could not move — or put
// its draw off behind more input. zsh calls it once per key whatever
// the key drew. What the widget changed is drawn now, or with the
// rest of the input.
func (e *editor) drawWhatIsOwed(prompt drawnPrompt) {
	if e.preRedrawDue && e.countRepeat <= 0 {
		e.preRedrawDue = false
		if e.specialWidget("zle-line-pre-redraw", prompt) {
			if e.inputPending() {
				e.pendingDraw = true
			} else {
				e.redraw(prompt)
			}
		}
	}
	if e.pendingDraw && !e.inputPending() && e.countRepeat <= 0 {
		e.redraw(prompt)
	}
}

// inputEnded is the read's answer to input that failed with err.
func (e *editor) inputEnded(prompt drawnPrompt, err error) (string, error) {
	if e.noTerminal && len(e.line) > 0 {
		// The input ended part-way along a line, which is a thing only
		// a pipe or a file can do — a terminal delivers ^D, and ^D
		// with something typed is a delete and not an end. Measured
		// 2026-09-22, bash 5.3.20 given `--norc -i` on a pipe holding
		// `echo hi` with no newline after it runs the line and then
		// meets the end at the next prompt, which is the same reading
		// the loop without an editor already had for it (#4249, and
		// TestAnEchoedLineGetsTheNewlineTheReadDidNotFind for the
		// other loop).
		//
		// Through the accept path rather than beside it, so the line
		// is ended, recorded and drawn exactly as a carriage return
		// would have ended it.
		return e.accepted(prompt), nil
	}
	return "", err
}

// turnOverKeyState moves what the keystroke before this one left into the
// "before" fields this one reads, and clears the "now" fields it may set.
func (e *editor) turnOverKeyState() {
	e.completedBefore, e.lastTab = e.lastTab, false
	// And whether the keystroke before this one was a menu completion,
	// which is what decides between stepping the walk it started and
	// beginning a fresh one. The same shape as the line above and for the
	// same reason — see completemenu.go.
	e.menu.before, e.menu.now = e.menu.now, false
	e.completionBefore, e.completionNow = e.completionNow, completionLeftNothing
	// Whether the keystroke before this one was a kill, which is what
	// decides between joining onto what ^Y holds and replacing it.
	//
	// Nothing carries this across an accepted line: only a kill sets it,
	// no kill returns from here, and the next keystroke read is the next
	// line's first. So the text a kill took survives the line it came off
	// — measured — and the joining does not.
	e.killedBefore, e.killing, e.called = e.killing, false, false
	// The same for whether the keystroke before this one typed a
	// character into the line, and whether it was `M-.`. Both decide what
	// this keystroke does rather than what it is: a run of typing is one
	// change to undo, and a second `M-.` walks the history rather than
	// inserting a second copy.
	e.typedBefore, e.typing = e.typing, false
	e.lastArg.walkingBefore, e.lastArg.walking = e.lastArg.walking, false
	// And whether the keystroke before this one was a history walk
	// restricted to what the line already said, which is what decides
	// between *continuing* that walk and starting a new one. See
	// browseMatching, and the measurement that requires it: on an empty
	// line the first Up walks plainly, and so must the second, though by
	// then the line holds an entry with a first word of its own.
	e.search.before, e.search.now = e.search.now, false
	// And the run the last paste left marked, which comes off on the next
	// keystroke whatever that keystroke is — measured in both shells that
	// mark one. Before the key acts, so that whatever this key draws
	// draws it plainly; a paste is the only thing that sets it again.
	e.forgetPaste()
}

// actOnKey does what the key c says: what a person bound first, then the vi
// keymaps, then the editor's own keys.
func (e *editor) actOnKey(c byte, prompt drawnPrompt) keyResult {
	// What a person rebound comes first, and only for a byte that starts
	// something they bound: a session with no bindings reaches the switch
	// having asked one question of an empty map. It is after the bookkeeping
	// in turnOverKeyState and not before it, because that is about the
	// keystroke that came *last* and holds whatever this one turns out to be.
	// See bindings.go.
	if k := e.boundKey(c, prompt); k.handled {
		return k
	}
	if k := e.viKeys(c, prompt); k.handled {
		return k
	}
	return e.emacsKey(c, prompt)
}

// boundKey acts on a key a person bound, and answers not handled where c
// starts nothing they bound.
func (e *editor) boundKey(c byte, prompt drawnPrompt) keyResult {
	switch b, claimed, got := e.matchBinding(c); {
	case got == keyAbandoned:
		return e.interrupted(prompt)
	case claimed && b.Function != "":
		e.keyBinding = &b
		e.spendCountOnBinding(b)
		// An action of the shell's own rather than one of this editor's.
		// See shellwidget.go. A widget that asked for the line to be
		// committed gets the same ending a typed Return gets — which is
		// the whole of how a plugin's wrapper around `accept-line` works,
		// since the wrapper is what the key is bound to (#2082).
		if _, accept := e.runShellWidget(b.Function, prompt); accept {
			return keyEnds(e.accepted(prompt), nil)
		}
		if e.broken {
			return keyEnds(e.giveUp(prompt))
		}
		return keyHandled
	case claimed:
		// Completion goes through runWidget like everything else, which
		// it did not until #3043. It is the one action this editor
		// performs over *two* keystrokes — the second Tab is what lists —
		// and runWidget knew only about the key in hand, so a rebound key
		// needed a case here to list at all (#2776). What removed the
		// case is completedBefore: the fact the second keystroke needs is
		// on the editor now, so the one implementation serves the key and
		// the widget that calls the action by name alike.
		e.keyBinding = &b
		e.spendCountOnBinding(b)
		if _, counted := countedActions[b.Widget]; counted && e.keyNumeric != nil {
			e.runCountedAction(b.Widget, prompt)
			return keyHandled
		}
		if b.Widget == WidgetSelfInsert {
			// A key bound to self-insert types itself, whatever it is:
			// measured 2026-10-05 against zsh 5.9.2, `bindkey '^T'
			// self-insert` puts `^T` in the line. The character came from
			// the binding's own keys rather than from the typing path,
			// which is the only one that set it, so this typed whatever
			// was typed before it (#5972).
			e.adoptKeys(string(e.keyBytes))
		}
		e.runWidget(b, prompt)
		return keyHandled
	}
	return keyResult{}
}

// runCountedAction performs widget the count says, the number of times it
// says.
//
// An action a count turns the other way when it is negative
// is performed here, the way it is from a widget, rather
// than played again by its key: replaying the key loses the
// sign. Measured 2026-10-05 against zsh 5.9.2 with `^F`
// rebound to backward-char, `ESC - ESC 2 ^F` from the start
// of `abcdef` moves the cursor to 2 (#6031).
func (e *editor) runCountedAction(widget Widget, prompt drawnPrompt) {
	w, times := countedAction(widget, e.keyNumeric)
	e.countRepeat = 0
	for i := range times {
		if i > 0 && e.killing {
			e.killedBefore = true
		}
		e.runWidget(Binding{Widget: w}, prompt)
	}
}

// viKeys acts on c through the vi keymaps, and answers not handled where no
// vi keymap takes it.
func (e *editor) viKeys(c byte, prompt drawnPrompt) keyResult {
	if e.viCommand {
		// A second state, and a whole grammar of its own — see vi.go. It
		// is after the override layer above and not before it, because a
		// key written into the command keymap has to win over what this
		// editor does with the same key, which is the same order the
		// insert map is read in.
		switch e.viKey(c, prompt) {
		case viAccepted:
			return keyEnds(e.accepted(prompt), nil)
		case viAbandoned:
			return e.interrupted(prompt)
		case viStopped:
			return e.endOfInputOr(prompt)
		}
		return keyHandled
	}
	if c < 0x20 && strings.IndexByte(e.viInsertTypes, c) >= 0 && e.viEditing() && !e.viCommand {
		// A control key vi insert mode types as it is. See
		// EditorStyle.ViInsertTypesTheseKeys (#6301).
		e.typeCounted(rune(c), 1, prompt)
		return keyHandled
	}
	if handled, accept := e.readlineViInsertKey(c, prompt); handled {
		// readline's vi insert keymap. See readlineviinsert.go (#6304).
		if accept {
			return keyEnds(e.accepted(prompt), nil)
		}
		return keyHandled
	}
	if e.zshViInsertKey(c, prompt) {
		// zsh's vi insert keymap, which is not its emacs one. See
		// viinsertkeys.go (#6272).
		return keyHandled
	}
	return keyResult{}
}

// controlD is ^D.
func (e *editor) controlD(prompt drawnPrompt) keyResult {
	if len(e.line) == 0 && e.atAContinuationListing() {
		// Not end of input in a dialect whose continuation prompt
		// reads on: the listing the key is everywhere else. See
		// EditorStyle.ControlDAtAContinuationLists (#6242).
		e.deleteCharOrList(e.comp, prompt)
		return keyHandled
	}
	if len(e.line) == 0 && (!e.lineStart.seeded || e.lineStart.endOnEndOfInput) {
		// End of input on an empty line, which ends a session and —
		// only where the command that handed over the line asked for
		// it — ends that read. A read the command did *not* ask it of
		// falls through to the delete below, which on an empty line
		// does nothing; see lineStart.endOnEndOfInput for what the
		// shell being modeled does there instead.
		//
		// Unless the session refuses it, which is the ignore-EOF
		// setting's to say. See refuseEndOfInput (#6239).
		return e.endOfInputOr(prompt)
	}
	// With something typed, ^D deletes forwards instead — which is
	// what it means everywhere but on an empty line — and in a
	// dialect that says so lists where there is nothing under the
	// cursor to delete. Through the same actions the named widgets
	// run, which is what draws the result: this case used to make
	// the change and draw nothing, so the deleted character stayed
	// on the screen until the next keystroke drew the line (#6233).
	if e.listOnControlD {
		e.deleteCharOrList(e.comp, prompt)
		return keyHandled
	}
	e.changeOrRing(e.deleteForward)
	e.redraw(prompt)
	return keyHandled
}

// emacsKey acts on c as the editor's own keymap says. Every key is handled
// here: a control key the keymap has no use for is ignored.
func (e *editor) emacsKey(c byte, prompt drawnPrompt) keyResult {
	switch c {
	case ctrlC:
		return e.interrupted(prompt)
	case ctrlD:
		return e.controlD(prompt)
	case '\r', '\n':
		return keyEnds(e.accepted(prompt), nil)
	case ctrlA:
		e.moveTo(0, prompt)
	case ctrlE:
		e.moveTo(len(e.line), prompt)
	case ctrlB:
		e.ringUnless(e.moveTo(e.pos-1, prompt))
	case ctrlF:
		e.ringUnless(e.moveTo(e.pos+1, prompt))
	case ctrlK:
		e.change(false, func() { e.killForwardTo(len(e.line)) })
		e.redraw(prompt)
	case ctrlU:
		e.changeOrRing(e.killToStart)
		e.redraw(prompt)
	case ctrlW:
		e.changeOrRing(func() bool { return e.killTo(e.wordStartBeforeCursor()) })
		e.redraw(prompt)
	case ctrlY:
		e.yankKey()
		e.redraw(prompt)
	case ctrlT:
		e.changeOrRingFailed(e.transpose)
		e.redraw(prompt)
	case ctrlG:
		// send-break in a dialect whose emacs keymap has it on `^G`:
		// zsh's does and its vi keymaps do not, measured with `bindkey`
		// on zsh 5.9.2. Anywhere else the key is ignored, as every
		// unbound control key is.
		if e.sendBreakOnControlG && !e.viEditing() {
			return keyEnds(e.sendBreak(prompt, true))
		}
	case ctrlUnderscore:
		e.undo()
		e.redraw(prompt)
	case ctrlL:
		// Clear the screen and put the line back at the top of it.
		e.clearScreen(prompt)
	case ctrlO:
		// `operate-and-get-next`: accept this line and offer the entry
		// after it at the next prompt. See operateAndGetNext.
		e.operateNext = e.browsing + 2
		return keyEnds(e.accepted(prompt), nil)
	case ctrlP:
		e.browseOrRing(-1, prompt)
	case ctrlN:
		e.browseOrRing(+1, prompt)
	case ctrlR:
		e.incrementalSearch(prompt, searchBackward, false)
	case ctrlS:
		e.incrementalSearch(prompt, searchForward, false)
	case backspace, del:
		e.changeOrRing(e.deleteBackward)
		e.redraw(prompt)
	case tab:
		e.completeKey(e.comp, true, e.completedBefore, prompt)
	case esc:
		return e.escapeKey(prompt)
	case ctrlX:
		return e.controlX(prompt)
	default:
		return e.typeKey(c, prompt)
	}
	return keyHandled
}

// escapeKey is Escape: the vi mode switch, or the start of a sequence.
func (e *editor) escapeKey(prompt drawnPrompt) keyResult {
	if e.viEditing() && e.escapeIsTheModeSwitch() {
		// In vi mode Escape is how a person leaves insert, and it is
		// also the first byte of every arrow key. See
		// escapeIsTheModeSwitch for how the two are told apart and
		// what it costs.
		e.enterViCommand(prompt)
		return keyHandled
	}
	if e.zshViEscape(prompt) {
		return keyHandled
	}
	if e.escape(prompt) == keyAbandoned {
		return e.interrupted(prompt)
	}
	return keyHandled
}

// controlX is the ^X prefix.
//
// The other prefix, and the only sequence behind it that this
// acts on is `^X^U`, which is a second spelling of `^_`. The byte
// after it is read whatever it is, for the same reason an escape
// sequence is read to its end: measured, `^X` then `q` puts
// nothing in the line in either shell, and a prefix that gave the
// byte back would type the `q`.
func (e *editor) controlX(prompt drawnPrompt) keyResult {
	b, got := e.readByte()
	switch {
	case got == keyAbandoned:
		return e.interrupted(prompt)
	case got != keyContinues:
	case b == ctrlU:
		e.undo()
		e.redraw(prompt)
	default:
		// A dialect's own keys behind the prefix — the two searches,
		// where EditorStyle.SearchOnControlX says so — through the
		// same table the override layer falls back on, so a key a
		// person bound beside them cannot take them away.
		if w, ok := e.defaultKey(string([]byte{ctrlX, b})); ok {
			e.runWidget(Binding{Widget: w}, prompt)
		}
	}
	return keyHandled
}

// typeKey is every key the switch in emacsKey does not name: a control key
// a dialect's keymap has, one ignored, or a character typed into the line.
func (e *editor) typeKey(c byte, prompt drawnPrompt) keyResult {
	if w, ok := e.defaultKey(string([]byte{c})); ok && c < 0x20 {
		// A control key one dialect's keymap has and the shared table
		// does not — `^V`. See wideEmacsKeys and viInsertKeys.
		e.keyBinding = &Binding{Widget: w}
		e.runWidget(*e.keyBinding, prompt)
		return keyHandled
	}
	if c < 0x20 {
		// Any other control character is ignored rather than
		// inserted: a shell that put a raw byte in the line would
		// hand the parser something no one typed.
		return keyHandled
	}
	r, err := e.readTypedRune(c)
	if err != nil {
		return keyEnds("", err)
	}
	// The shell first, where it has put something in front of typing.
	// A syntax highlighter is the case this exists for: it wraps
	// `self-insert` and recolors the line after the insertion, so a
	// key that went straight into the line would never reach it
	// (#2485).
	//
	// Asked per keystroke, and it costs a lookup by name in the
	// shell's widget table — not the table itself; see the dialect's
	// widgetDefinitionOf, which was a map built per call until this
	// made it a scan. A session with nothing wrapping `self-insert`
	// gets false and the ordinary path below, including the drawing
	// that makes a paste cost the line rather than the line squared.
	//
	// A session that *has* one pays a redraw per character, which is
	// what the shell being imitated pays for the same reason: the
	// widget is opaque, so there is no telling what it did to the
	// line.
	e.typedKey = r
	if e.selfInsert != "" {
		if ran, accept := e.runShellWidget(e.selfInsert, prompt); ran {
			if e.broken {
				return keyEnds(e.giveUp(prompt))
			}
			if accept {
				// A wrapper that committed the line while handling a
				// printable key. Unlikely and not ours to refuse.
				return keyEnds(e.accepted(prompt), nil)
			}
			return keyHandled
		}
	}
	e.change(e.typedBefore, func() { e.insert(r) })
	e.typing = true
	if e.inputPending() {
		// More input is already in hand, so this draw would be
		// overwritten before anybody saw it. Drawing once when the
		// input runs out is what makes a paste cost the line rather
		// than the line squared, and the screen ends up identical:
		// the whole line is drawn either way, which is redraw's own
		// documented choice and is not changed here.
		e.pendingDraw = true
		return keyHandled
	}
	e.redraw(prompt)
	return keyHandled
}

// nextByte is the next byte of input, which is whatever was pushed back before
// the byte the terminal has.
//
// Two things push. A mode that ends on a key which still means something has
// to leave that key where the ordinary switch will see it — that is pushBack,
// and it is one byte. And an action outside the editor can put characters
// back for the editor to read as though they were typed — that is pushKeys,
// and it is however many the action had.
func (e *editor) nextByte(buf []byte) (int, error) {
	if len(e.pushed) > 0 {
		buf[0], e.pushed = e.pushed[0], e.pushed[1:]
		return 1, nil
	}
	if e.heldPos == e.heldLen {
		n, err := e.in.Read(e.readInto())
		if n <= 0 {
			return n, err
		}
		e.heldPos, e.heldLen = 0, n
		// The error is dropped when bytes came with it, and the next call
		// reports it: a reader is allowed to return data *and* io.EOF
		// together, and handing both back here would throw away input this
		// editor has already been given.
	}
	buf[0] = e.held[e.heldPos]
	e.heldPos++
	return 1, nil
}

// inputPending reports that the terminal has already delivered more input.
//
// Only what is in hand — this never asks the descriptor, so it cannot block
// and cannot be wrong about a byte still in flight. That is the right question
// for the drawing: input already buffered will be read before anybody could
// look at the screen, so drawing for it is work nobody sees. A byte that has
// not arrived yet is one a person may be about to look at, and answering
// false is what puts the line on the screen.
//
// Two other places have to ask it, and both are the same mistake in different
// clothing — reading past this buffer to the descriptor underneath. See
// serveDescriptors in watchfd.go, and the reads in search.go and complete.go.
func (e *editor) inputPending() bool {
	if len(e.pushed) > 0 || e.heldPos < e.heldLen {
		return true
	}
	return e.oneByte && e.descriptorHasInput()
}

// pendingBytes is how many bytes the terminal has delivered that no key has
// read yet: what this editor already holds and what the descriptor would
// still hand over. It is zsh's `$PENDING`, which counts typed input and not
// what an action pushed back (that is `$KEYS_QUEUED_COUNT`), so pushed is not
// in it. Measured 2026-10-15 on zsh 5.9.2 through a pseudo-terminal, `abcdef`
// typed in one write into a self-insert wrapper: `$PENDING` reads 5, 4, 3, 2,
// 1, 0 across the six keys, and a key typed on its own reads 0 (#6363).
func (e *editor) pendingBytes() int {
	n := e.heldLen - e.heldPos
	if e.inFd != nil {
		n += fdset.Pending(e.inFd())
	}
	return n
}

// descriptorHasInput asks the descriptor underneath whether a byte can be read
// without waiting, which is what held answers when the editor reads ahead.
// Nothing is read: a byte taken here could be the first one after the line,
// which belongs to whatever reads the descriptor next.
func (e *editor) descriptorHasInput() bool {
	if e.inFd == nil {
		return false
	}
	fd := e.inFd()
	return fd >= 0 && fdset.ReadableNow(fd)
}

// readInto is where the next read of input goes: all of held, or its first
// byte where the editor takes nothing past what it uses.
func (e *editor) readInto() []byte {
	if e.oneByte {
		return e.held[:1]
	}
	return e.held[:]
}

// keepsTheLineOnInterrupt asks whether a ^C keeps the line rather than giving
// it up, which only a trap can make it do: zsh keeps the line under one, and
// both shells keep it under `trap "" INT`. Kept, the line is drawn again,
// since the trap's action may have written over it.
func (e *editor) keepsTheLineOnInterrupt(prompt drawnPrompt) bool {
	if e.answerInterrupt == nil || !e.answerInterrupt() {
		return false
	}
	e.redraw(prompt)
	return true
}

// abandon ends a line the person gave up on with ^C.
//
// The line is discarded, not run. The newline is ours to print: the terminal
// echoes nothing in raw mode, so without it the next prompt would land on top
// of what was typed.
func (e *editor) abandon(prompt drawnPrompt) (string, error) {
	if e.recursive > 0 {
		// ^C ends a recursive-edit and not the line under it, at status 1
		// with `$KEYS` empty — measured against zsh 5.9.2 (#5899).
		e.keyBytes = e.keyBytes[:0]
		e.recursiveBroke = true
		return "", ErrInterrupted
	}
	e.endLine(prompt, e.interrupt)
	return "", ErrInterrupted
}

// giveUp ends a read whose widget broke on an error: a bell, and the line
// ended where it stands, neither run nor recorded — see Line.Broken. The
// same way out of the read as ^C, because the session answers the two
// alike, but with no interrupt mark and with the status the error left
// rather than an interrupt's, which the shell has already set.
func (e *editor) giveUp(prompt drawnPrompt) (string, error) {
	e.broken = false
	if e.recursive > 0 {
		// Inside recursive-edit, the error ends that edit and not the line.
		e.write(e.bell())
		e.recursiveBroke = true
		return "", ErrBroken
	}
	// The diagnostic went out through the shell's streams and left the
	// cursor on a row of its own, so the line is drawn there whole once
	// more before it is ended — zsh's own screen, measured: the message,
	// the bell, and the prompt with the line on the row under it. The bell
	// goes through write, which is what tells the draw after it that the
	// screen is no longer the one it last drew.
	e.write(e.bell())
	e.redraw(prompt)
	e.endLine(prompt, "")
	return "", ErrBroken
}

// sendBreak gives the line up the way zsh's `send-break` does: a bell, and
// the line ended where it stands, neither run nor recorded, with `$?` 1.
// Inside recursive-edit it ends that edit instead, at status 1, and the line
// goes on (#5899).
//
// The bell is a key's: measured, `^G` rings it and `zle send-break` from a
// widget does not, and the rest of that widget does not run either — which is
// the shell's to stop, see dialect/zsh's callBuiltinWidget.
func (e *editor) sendBreak(prompt drawnPrompt, bell bool) (string, error) {
	if bell {
		e.write(e.bell())
	}
	if e.recursive > 0 {
		e.recursiveBroke = true
		return "", ErrBroken
	}
	e.endLine(prompt, "")
	return "", ErrBroken
}

// stopped ends a read the end-of-input key ended, with the word the session
// leaves with on the row the prompt is on.
//
// The same shape as abandon above, and that is the whole of the argument: ^C
// puts its mark on the row it abandons rather than on the row below, and the
// other way out of a read is not different. It was, and only here — the piped
// loop, which has no editor and writes the prompt itself, has always put the
// word on the last prompt's row.
//
// Measured 2026-09-21 through a pseudo-terminal, `env -i`, `PS1='P> '`, one
// `echo 1` and then ^D:
//
//	bash 5.3.20  'P> echo 1\r\n1\r\nP> exit\r\n'
//	this editor  '…P> echo 1\r\n…1\r\n…P> \r\n…exit\r\n'
//
// So a person leaving a session saw an empty-looking prompt and then a word
// on a row of its own with nothing on the screen attaching it to the prompt
// above (#4011). Invisible to the suite, every file of which runs without a
// terminal.
//
// A dialect with no word ends the row exactly as before, which is measured
// too: dash and ksh93 end it on ^D, and so does zsh, which has an editor and
// no word.
func (e *editor) stopped(prompt drawnPrompt) (string, error) {
	if off := e.takePasteOff(); off != "" {
		// With the bracketing on, the word goes on a row of its own: the
		// sequence taking it back is written first, at the end of the
		// prompt, and the row is ended after it — see takePasteOff.
		e.endLine(prompt, off)
		if e.leaving != "" {
			e.write(e.leaving + e.newline())
		}
	} else if e.leaving != "" || !e.noWordStaysOnTheRow {
		e.endLine(prompt, e.leaving)
	}
	e.wroteLeaving = e.leaving != ""
	return "", io.EOF
}

// takePasteOff is the sequence that takes the bracketing back, for a read
// that the end-of-input key ended, and empty where the read never asked for
// it. Taken, so the way out of readLine does not write it a second time.
//
// **The end-of-input key writes it before the row is ended, where an
// accepted line writes it after.** Measured 2026-10-06 through a
// pseudo-terminal with `TERM=xterm` and `PS1=$'top\nP> '`, at the empty
// second row:
//
//	bash 5.3.20, Return on `true`   true\r\n\e[?2004l\r
//	bash 5.3.20, ^D                 \e[?2004l\r\r\nexit\r\n
//	bash 5.3.20, ^D, paste off      exit\r\n
//	bash 5.3.20, ^D, ignoreeof      \e[?2004l\r\r\nUse "exit" to leave the shell.\r\n
//	zsh 5.9.2,   ^D                 \e[?2004l\r\r\n
//
// So with the bracketing on, the word bash leaves with is on a row of its own
// under the prompt, and with it off the word is on the prompt's row (#4011,
// #6243). What decides the row is the setting, not the dialect: zsh ends the
// row the same way and simply has no word to put after it.
func (e *editor) takePasteOff() string {
	off := e.pasteOff
	e.pasteOff = ""
	return off
}

// refuseEndOfInput answers a ^D on an empty line under an ignore-EOF setting,
// and reports whether it was refused. Refused, err is ErrEndOfInputRefused
// where the read ends for a fresh prompt and nil where it goes on.
//
// Measured 2026-10-06 through a pseudo-terminal with a two-row prompt
// (`top`, `P> `), `^D` at the empty second row:
//
//	zsh 5.9.2   \r\r\n\azsh: use 'exit' to exit.\r\e[A, the line redrawn
//	bash 5.3.20 \r\r\nUse "exit" to leave the shell.\r\n, a fresh prompt
//
// zsh draws the same line on the tenth `^D` and then leaves, and the second
// and later refusals clear under the line first (`\r\r\n\e[J\a…`), which is
// the one the line left there last time. See
// EditorStyle.IgnoreEndOfInputOption for the counts.
func (e *editor) refuseEndOfInput(prompt drawnPrompt) (bool, error) {
	if e.endOfInputRefusals == nil || e.endOfInputRefused == "" {
		return false, nil
	}
	limit, on := e.endOfInputRefusals()
	if !on {
		return false, nil
	}
	e.refusedInARow++
	refused := e.refusedInARow <= limit
	if e.refusalStaysOnTheLine {
		e.refusalUnderTheLine(prompt)
		return refused, nil
	}
	if !refused {
		return false, nil
	}
	e.endLine(prompt, e.takePasteOff())
	return true, ErrEndOfInputRefused
}

// refusalUnderTheLine draws a refusal zsh's way: a bell and the refusal on
// the row under the line, and the cursor back where it was.
func (e *editor) refusalUnderTheLine(prompt drawnPrompt) {
	text := e.bell() + e.endOfInputRefused
	if e.cols() <= 0 {
		// No width, so no row under the line to come back from: the
		// refusal on rows of its own and the prompt drawn again under it,
		// whole.
		e.write(e.newline() + text + e.newline())
		e.rowEnded = true
		e.redraw(prompt)
		return
	}
	e.below(e.live(prompt), e.moves().eraseToScreenEnd()+text)
	// And it stays there while the line is typed, the way a listing the
	// cursor came back from does, until the line ends: measured, zsh's
	// keystrokes after a refusal leave it and the accepted line clears it
	// (`\r\r\n\e[J`). See returnToTheLine.
	e.listingBelow = true
}

// readRune completes a UTF-8 sequence whose first byte has arrived.
//
// The terminal delivers bytes, and a character outside ASCII arrives as
// several. Inserting them one at a time would put half a rune in the line and
// draw a cursor between the halves.
func (e *editor) readRune(first byte) (rune, error) {
	r, _, err := e.readRuneBytes(first)
	return r, err
}

// readTypedRune is readRune for a character that is the keystroke itself, so
// the rest of its bytes belong in the keystroke's record as well as in the
// line: `$KEYS` in a widget the key runs is the whole character, measured
// 2026-10-04 against zsh 5.9.2 in a UTF-8 locale — typing `é` runs a
// `self-insert` widget once with `${#KEYS}` of 1 and two bytes in it, where
// this shell handed over the first byte alone (#5900).
func (e *editor) readTypedRune(first byte) (rune, error) {
	r, buf, err := e.readRuneBytes(first)
	if err == nil && len(e.keyBytes) > 0 {
		e.keyBytes = append(e.keyBytes, buf[1:]...)
	}
	return r, err
}

// readRuneBytes is readRune with the bytes the character arrived as.
func (e *editor) readRuneBytes(first byte) (rune, []byte, error) {
	buf := []byte{first}
	for !utf8.FullRune(buf) && len(buf) < utf8.UTFMax {
		var next [1]byte
		// Through nextByte and not the reader, for the reason readByte gives:
		// the rest of a rune arrives the same way the rest of a key sequence
		// does, and a read that went straight to the descriptor would step
		// over whatever is already buffered — putting the second half of a
		// pasted `日` after the bytes that followed it.
		n, err := e.nextByte(next[:])
		if err != nil {
			return 0, nil, err
		}
		if n == 0 {
			continue
		}
		buf = append(buf, next[0])
	}
	r, _ := utf8.DecodeRune(buf)
	return r, buf, nil
}

// browse walks the history. -1 is older, +1 is newer.
//
// Whatever is on the screen is left behind at the step it was on, so nothing
// the walk passes over is lost: the half-written line comes back when the walk
// reaches the end again, and an entry that was recalled and then edited comes
// back edited. Measured — both shells do the second as well as the first, and
// doing only the first makes a typo fixed on the way past a reason to retype
// the whole command.
// operateAndGetNext starts this read on the entry after the one `C-o` accepted,
// and does nothing where the key before it was anything else.
//
// `C-o` is how a run of history is replayed a line at a time: it accepts what
// is on the line and fetches the *next* entry for editing, so holding it down
// walks forward through the list running each entry as it goes. The state has
// to outlive the read that set it, because the two halves are one key's
// meaning split across the accept and the prompt that follows.
//
// Measured 2026-09-23 against bash 5.3.20, with `echo 0`, `echo 1`, `echo 2`
// and `echo 3` in the history file and no terminal on any stream:
//
//	C-r 0 C-o C-o <newline>      0 1 2
//	Up Up C-o C-o <newline>      2 3 2
//
// The second row is the one that pins *which* entry is next. `Up Up` lands on
// `echo 2`; `C-o` runs it and offers `echo 3`; the second `C-o` runs that and
// offers — because running `echo 2` appended it — the entry now sitting where
// the walk had got to, which is `echo 2` again. So the index is into the list
// as it stands at each prompt, and not a cursor that moves with the additions.
//
// An index past the end offers nothing, which is what `C-o` at a fresh prompt
// does: there is no current line for a next one to be relative to.
func (e *editor) operateAndGetNext() {
	at := e.operateNext - 1
	e.operateNext = 0
	if at < 0 || at >= len(e.history) {
		return
	}
	e.line = []rune(e.history[at])
	e.pos = len(e.line)
	e.browsing = at
}

// browse steps dir entries through the history, and reports whether there
// was an entry there to step to.
func (e *editor) browse(dir int, prompt drawnPrompt) bool {
	if len(e.history) == 0 {
		return false
	}
	to := e.browsing + dir
	if to < 0 || to > len(e.history) {
		return false
	}
	// Copied rather than kept by reference, and no test can tell: every path
	// out of here reassigns e.line, so the array just stored is never written
	// through again. Left as a copy because the map outlives the assignment
	// and insert grows the line in place — a later branch that kept e.line
	// where it was would hand the map a live buffer, and that failure would
	// show up as history entries changing under the walk rather than as
	// anything a reader would look for here.
	e.drafts[e.browsing] = append([]rune(nil), e.line...)
	e.browsing = to
	if draft, kept := e.drafts[to]; kept {
		e.line = append([]rune(nil), draft...)
	} else {
		e.line = []rune(e.history[to])
	}
	e.pos = len(e.line)
	e.redraw(prompt)
	return true
}

// remember adds an accepted line to the history.
//
// A blank line is not kept, which every shell in the panel agrees about: a
// bare newline at the prompt is nothing happening.
//
// An immediate repeat *is* kept, which is measured rather than obvious.
// `echo a` twice in a row leaves two entries in bash 5.3.15 and in zsh 5.9.2
// alike, because dropping the second is what `HISTCONTROL=ignoredups` and
// `setopt HIST_IGNORE_DUPS` are for and neither is on by default. Doing it
// unconditionally here made the knob unobservable and the default wrong; see
// historyRules.
func (e *editor) remember(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	e.history = append(e.history, line)
}

// replace puts down the shell's list in place of the one this editor kept.
// Between reads only: a read starts its walk from the end of whatever is
// here, and a `C-o` pointing past the end is dropped where it is read.
func (e *editor) replace(lines []string) { e.history = lines }

// newest is the last line remembered, or nothing at all.
//
// What "a duplicate" is measured against, and it is the list rather than the
// file: in the dialect that keeps ignored lines, an ignored line is the one a
// duplicate is compared with, and in the dialect that drops them it is the
// last one kept. Reading the list gets both without asking which dialect this
// is.
func (e *editor) newest() string {
	if len(e.history) == 0 {
		return ""
	}
	return e.history[len(e.history)-1]
}

func (e *editor) insert(r rune) {
	e.line = append(e.line, 0)
	copy(e.line[e.pos+1:], e.line[e.pos:])
	e.line[e.pos] = r
	e.pos++
}

// deleteBackward, deleteForward and moveTo report whether they found anything
// to act on: a character behind or under the cursor, a place on the line to
// go to. One dialect rings when they did not — see ringUnless.
func (e *editor) deleteBackward() bool {
	if e.pos == 0 {
		return false
	}
	e.line = append(e.line[:e.pos-1], e.line[e.pos:]...)
	e.pos--
	return true
}

func (e *editor) deleteForward() bool {
	if e.pos >= len(e.line) {
		return false
	}
	e.line = append(e.line[:e.pos], e.line[e.pos+1:]...)
	return true
}

func (e *editor) moveTo(pos int, prompt drawnPrompt) bool {
	if pos < 0 || pos > len(e.line) {
		return false
	}
	e.pos = pos
	e.redraw(prompt)
	return true
}

// ringUnless rings the bell for an emacs key whose edit found nothing to act
// on, in a dialect that says so — EditorStyle.BellRingsWhenAnEditHasNothingToActOn,
// where the measurement is. acted is what the edit reported.
//
// Which keys ask is the caller's, because it is not the edit that decides:
// bash rings for `^W` at the start of the line and not for `M-Delete` there,
// though both are a kill of nothing behind the cursor, and rings for `^U` and
// not for `^K` at the two ends. So each key that rings says so where it is
// read, and the primitives only report.
//
// Not in vi mode, whose insert keys ring for none of this: measured with `set
// -o vi`, Backspace at the start and `^D` at the end are silent in bash 5.3.20.
//
// A press of a counted key under EditorStyle.CountStopsWhereItCannotAct
// reports here too, and a press with nothing to act on ends the run: see
// countRunsOut for whether it rings.
func (e *editor) ringUnless(acted bool) {
	if e.countRunning {
		if acted {
			e.countActed = true
			return
		}
		if !e.countRunsOut() {
			return
		}
	}
	if acted || !e.ringsOnNothingToActOn || e.viEditing() {
		return
	}
	e.ring()
}

// ringUnlessFailed is ringUnless for the edits that fail outright when they
// find nothing to act on — transpose-chars with fewer than two characters,
// yank with nothing killed, delete-char at the end — which ring in a dialect
// whose bell is for a failure rather than for a key with nothing to do. See
// EditorStyle.BellRingsWhenAnEditFails. Not in vi mode, as ringUnless.
func (e *editor) ringUnlessFailed(acted bool) {
	if !acted && e.ringsOnAFailedEdit && !e.viEditing() {
		e.ring()
		return
	}
	e.ringUnless(acted)
}

// changeOrRingFailed is changeOrRing through ringUnlessFailed.
func (e *editor) changeOrRingFailed(edit func() bool) {
	acted := true
	e.change(false, func() { acted = edit() })
	e.ringUnlessFailed(acted)
}

// changeOrRingInVi is changeOrRing for a vi insert key that rings, in a
// dialect whose edits ring, though ringUnless is silent in vi editing.
func (e *editor) changeOrRingInVi(edit func() bool) {
	acted := true
	e.change(false, func() { acted = edit() })
	if !acted && e.ringsOnNothingToActOn {
		e.ring()
	}
}

// changeOrRing is a change made through change by an edit that reports
// whether it acted, ringing where it did not. See ringUnless.
func (e *editor) changeOrRing(edit func() bool) {
	acted := true
	e.change(false, func() { acted = edit() })
	e.ringUnless(acted)
}

// browseOrRing is a key's step through the history, ringing at either end of
// it. With no history at all only the step forward rings: measured, bash
// 5.3.20 is silent for Up and `^P` on an empty history and rings for Down and
// `^N` there, and rings for Up on the oldest entry once there is one.
func (e *editor) browseOrRing(dir int, prompt drawnPrompt) {
	e.ringUnless(e.browse(dir, prompt) || (dir < 0 && len(e.history) == 0))
}

// redraw puts the line back on the screen.
//
// Only the part of it that changed, where the editor can account for what is
// on the screen already — see repaint.go, which is that and the measurements
// behind it. The whole line otherwise, which is what this always used to do
// and is what every case below falls back to.
func (e *editor) redraw(prompt drawnPrompt) {
	if e.message != "" {
		// The row a widget's `zle -M` put under the line goes back under it
		// after every draw, which is what keeps it there while the line is
		// edited. Deferred, so that whichever of the draws below happens,
		// the line is on the screen first.
		defer func() {
			if e.cols() > 0 {
				e.below(prompt, e.message)
			}
		}()
	}
	prompt = e.promptForCount(e.live(prompt))
	// A diagnostic ended the row the line was on, so this draw starts on a
	// row of its own and has the leading rows to put back. See
	// diagnosticrow.go.
	e.redrawAfterAnEndedRow(prompt)
	// Once for the key being handled, before the draw it makes — see
	// preRedrawDue. A key that draws nothing gets its call at the top of
	// the read loop instead.
	if e.preRedrawDue && !e.inShell {
		e.preRedrawDue = false
		e.specialWidget("zle-line-pre-redraw", prompt)
	}
	e.pendingDraw = false
	cols := e.cols()
	if cols <= 0 {
		if tail, ok := e.echoedTail(prompt); ok {
			// Nothing to redraw *for*: with no terminal the transcript is the
			// record, and rewriting the line would put its earlier state in
			// that record beside the new one. So the characters are written as
			// they arrive, which is what the shell this is measured against
			// does — bash 5.3.20 given `--norc -i` on a pipe writes the prompt
			// and then the line, and nothing else (#4249).
			e.row = 0
			e.write(tail)
			e.recordDrawn(prompt, e.styled(), 0)
			return
		}
		// Nothing known about the terminal, so the line is assumed to fit on
		// the row it started on. Wrong for a long line, and the best that can
		// be done without a width: guessing one would be wrong for every
		// line rather than only the long ones.
		var b strings.Builder
		b.WriteString("\r\x1b[K")
		b.WriteString(prompt.text)
		styled := e.styled()
		shown := e.displayed()
		b.WriteString(e.spell(styled, prompt.cells, 0))
		// Cells to come back over, not characters: the cursor moves by
		// columns, and one `日` to the right of it is two of them. Over the
		// *displayed* text, so a postdisplay is come back over too — measured,
		// zsh moves left by the rest of the line plus the whole of it (#4217).
		if back := cells(shown[e.displayPos():]); back > 0 {
			b.WriteString("\x1b[")
			b.WriteString(itoa(back))
			b.WriteString("D")
		}
		e.row = 0
		e.write(b.String())
		e.recordDrawn(prompt, styled, 0)
		return
	}

	if e.noMotion {
		e.redrawWithoutMotion(prompt, cols)
		return
	}
	if e.repaint(prompt, cols) {
		return
	}

	// A line wider than the terminal occupies several screen rows, and the
	// cursor is somewhere among them. `\r` returns to the start of the row it
	// is on and not to the start of the line, so getting back to the prompt
	// means going up as far as the last draw came down.
	var b strings.Builder
	m := e.moves()
	b.WriteString("\r")
	if e.row > 0 {
		b.WriteString(m.upBy(e.row))
	}
	// Erase to the end of the *screen* rather than the end of the row: what
	// is being replaced may be several rows of it, and clearing only the
	// first leaves the rest of the old line below the new one.
	// Not under a listing the line was returned to, which stays on the
	// screen until the line ends; there the line's own rows are cleared as
	// they are written over. See returnToTheLine.
	if e.listingBelow {
		b.WriteString(m.eraseToRowEnd())
	} else {
		b.WriteString(m.eraseToScreenEnd())
	}
	b.WriteString(prompt.text)
	styled := e.styled()
	b.WriteString(e.spell(styled, prompt.cells, cols))
	if e.listingBelow {
		b.WriteString(m.eraseToRowEnd())
	}

	// After the line and before the cursor is placed, because it is drawn
	// from where the line ends and the placement below counts from column
	// zero — which is where the carriage return inside it leaves the cursor.
	// It draws nothing when it does not fit, and the erase above has already
	// taken off whatever was there.
	shown := e.displayed()
	lineCells := cells(shown)
	var rowNow *rowView
	if m.asTheScreenIs {
		rowNow = e.viewOfRow(prompt, shown, cols, 0)
	}
	drewRight := m.writeRightPrompt(&b, prompt, lineCells, cols, rowNow)

	curRow, curCol, endRow, endCol := place(prompt.cells, shown, e.displayPos(), cols)
	if endCol == cols {
		// The line ends exactly at the right-hand edge. A terminal does not
		// move to the next row until there is something to put there, so the
		// cursor is still on the old row and every count from here would be
		// one row out. A space makes it wrap, and the carriage return undoes
		// the space.
		b.WriteString(" \r")
		endRow, endCol = endRow+1, 0
	}
	if curCol == cols {
		// The cursor is at the edge with more line after it, so the terminal
		// has already wrapped and it is at the start of the next row.
		curRow, curCol = curRow+1, 0
	}
	if endRow > curRow {
		b.WriteString(m.upBy(endRow - curRow))
	}
	b.WriteString("\r")
	var row *rowView
	if m.asTheScreenIs {
		row = e.viewOfRow(prompt, shown, cols, curRow)
	}
	m.writeColumn(&b, 0, curCol, row)
	e.row = curRow
	e.write(b.String())
	e.drawn = drawnLine{
		valid:  true,
		styled: styled,
		prompt: prompt.text,
		cells:  prompt.cells,
		cols:   cols,
		right:  drewRight,
		row:    curRow, col: curCol,
		endRow: endRow, endCol: endCol,
	}
}

// rows is the terminal's height, or 0 when there is nothing to ask.
func (e *editor) rows() int {
	if e.height == nil {
		return 0
	}
	return e.height()
}

// cols is the terminal's width, or 0 when there is nothing to ask.
func (e *editor) cols() int {
	if e.width == nil {
		return 0
	}
	return e.width()
}

// toLastRow puts the cursor below everything drawn, so what comes next starts
// on a clean row.
//
// The cursor sits wherever it was left, which for a wrapped line is usually
// not the last row of it. A newline from there scrolls the rest of the line
// out of the way of nothing and the next thing printed lands on top of it.
func (e *editor) toLastRow(prompt drawnPrompt) {
	cols := e.cols()
	if cols <= 0 {
		return
	}
	_, _, endRow, endCol := place(prompt.cells, e.displayed(), e.displayPos(), cols)
	if endCol == cols {
		// Sitting at the right-hand edge with the wrap still pending is being
		// on the row already, not below it.
		endRow++
	}
	if endRow > e.row {
		e.write(e.moves().downBy(endRow - e.row))
	}
}

// endLine finishes the line on the screen: down past the last row of it, then
// a newline, and the next draw starts from the top again.
func (e *editor) endLine(prompt drawnPrompt, before string) {
	prompt = e.live(prompt)
	if e.pendingDraw {
		// A line accepted straight out of a paste was never drawn — the
		// newline was in the same write as the text, so the input never ran
		// out. It goes on the screen before the shell moves past it, which is
		// what every shell shows and what toLastRow below needs anyway: the
		// row it counts from is only accurate once the line has been drawn.
		e.redraw(prompt)
	}
	// Off the row before anything else touches it, so a right prompt is not
	// left in scrollback. This is the one thing zsh does that we do not, and
	// rightprompt.go says why.
	//
	// **Before the trim rather than after**, and the ordering is the whole of
	// the interaction between the two. A transient prompt erases to the end
	// of the screen from the top of the prompt, so when one is configured it
	// takes the right prompt with it and this writes a handful of redundant
	// bytes on an accepted line. Doing it the other way round would be
	// correct only for as long as trimPrompt keeps returning a prompt with no
	// right half of its own — an implicit coupling between two features that
	// have no other reason to know about each other. The bytes are the
	// cheaper half of that trade.
	if cols := e.cols(); cols > 0 {
		shown := e.displayed()
		_, curCol, _, _ := place(prompt.cells, shown, e.displayPos(), cols)
		var erase strings.Builder
		e.moves().rightPromptErase(&erase, prompt, cells(shown), cols, curCol)
		if erase.Len() > 0 {
			e.write(erase.String())
		}
	}
	// The trim goes here: in front of toLastRow, and never between toLastRow
	// and the mark that may follow it — markUnfinished pads a partial row
	// with `cols - mark` spaces and depends on where the cursor is, so a
	// repaint between the two would be padding against a row that had moved.
	prompt = e.trimPrompt(prompt)
	e.toLastRow(prompt)
	e.write(before + e.newline())
	if e.listingBelow {
		// The listing the line was returned to goes when the line does:
		// measured, zsh ends a line under one with `\r\r\n\e[J`.
		e.listingBelow = false
		if e.message == "" {
			e.write(e.moves().eraseToScreenEnd())
		}
	}
	if e.message != "" {
		// The message row is the row the line's end just moved to, so it
		// is cleared rather than left for the command's output to land on,
		// as zsh clears it. The next line starts without one.
		e.message = ""
		e.write(e.moves().eraseToScreenEnd())
	}
	e.row = 0
}

// echoedTail is what to write for a line that has only *grown* since the last
// draw, and whether this session may write that rather than the whole line.
//
// Only a session with no terminal: a screen is redrawn because what is on it
// can be replaced, and a transcript cannot be — a pipe keeps every byte, so a
// second copy of the line is a second copy in the record. Measured 2026-09-22,
// bash 5.3.20 on a pipe writes `bash-5.3$ echo hi` and a newline for a typed
// line, where this editor wrote the prompt, then a carriage return, an erase,
// the prompt again and the line (#4249).
//
// Three things have to hold, and each is a way the tail would be wrong: the
// last draw has to be one this editor knows the shape of, the prompt has to be
// the one it was drawn under, and the cursor has to be at the end of the line
// — a cursor that has moved back needs the move written, which is a redraw.
func (e *editor) echoedTail(prompt drawnPrompt) (string, bool) {
	if !e.noTerminal || !e.drawn.valid || e.drawn.prompt != prompt.text {
		return "", false
	}
	if e.pos != len(e.line) {
		return "", false
	}
	styled := e.styled()
	if !strings.HasPrefix(styled, e.drawn.styled) {
		return "", false
	}
	// From where the last draw ended, which with no terminal is the prompt
	// and everything drawn after it on one unbroken row.
	_, col := spellFrom(e.drawn.styled, e.drawn.cells, 0, "", "")
	return e.spell(styled[len(e.drawn.styled):], col, 0), true
}

// recordDrawn says what is on the screen after a draw that did not go through
// the incremental path, so that the next one can reason about it. See
// drawnLine, and repaint.go for the reasoning itself.
func (e *editor) recordDrawn(prompt drawnPrompt, styled string, cols int) {
	e.drawn = drawnLine{
		valid: true, styled: styled,
		prompt: prompt.text, cells: prompt.cells, cols: cols,
	}
}

// displayed is the text on the row: whatever a widget asked to be shown before
// the line, the line, and then whatever it asked to be shown after it.
//
// Every geometry question the editor asks is about this and not about the
// line — where the drawn text ends, how many rows it takes, how far the cursor
// has to come back — because a predisplay or a postdisplay occupies cells like
// anything else. The *cursor* is an offset into the line, so it is asked of
// this through displayPos, which moves it past the predisplay: a position in
// e.pos's units handed to place with this text is wrong by the predisplay's
// length, and was right only while there was none (#6414).
func (e *editor) displayed() []rune {
	if e.postdisplay == "" && e.predisplay == "" {
		return e.line
	}
	pre := []rune(e.predisplay)
	out := make([]rune, 0, len(pre)+len(e.line)+len(e.postdisplay))
	return append(append(append(out, pre...), e.line...), []rune(e.postdisplay)...)
}

// displayPos is the cursor as a position in displayed: e.pos, moved past what
// is drawn before the line. See displayed.
func (e *editor) displayPos() int {
	if e.predisplay == "" {
		return e.pos
	}
	return utf8.RuneCountInString(e.predisplay) + e.pos
}

// displayWidth is how many columns a string takes on the screen.
//
// Escape sequences are skipped: they instruct the terminal rather than
// putting anything in a cell, and counting them would push every calculation
// here to the right by however many bytes it took to say "in green". One cell
// per rune otherwise — which is not true of a character the terminal draws
// double width, and is the remaining gap in this arithmetic.
func displayWidth(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if s[i] == esc {
			i++
			if i < len(s) && s[i] == '[' {
				i++
				for i < len(s) && (s[i] < '@' || s[i] > '~') {
					i++
				}
			}
			if i < len(s) {
				i++
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		// Cells, not runes: a terminal draws `日` in two and a combining
		// mark in none, and every calculation built on this — which row the
		// cursor lands on, which row a redraw comes back up to, whether the
		// line wrapped at all — is wrong by however many of those are to the
		// left of it.
		n += runeWidth(r)
	}
	return n
}

// cells is how many columns the line takes on the screen.
//
// Separate from displayWidth because a line carries no escape sequences, so
// there is nothing to skip, and this runs on every keystroke. A control
// character in it is drawn the way controlglyph.go says: a caret in two cells,
// and a tab to the next stop counted from the start of this text — which is
// the answer for the one question asked of a whole line, how much room it
// takes on a row it starts.
func cells(rs []rune) int {
	n := 0
	for _, r := range rs {
		switch {
		case r == '\t':
			n += tabWidth(n, 0)
		case isControl(r):
			n += 2
		default:
			n += runeWidth(r)
		}
	}
	return n
}

// place reports where the cursor and the end of the line land on the screen,
// counted in rows from the row the prompt starts on.
//
// It walks the line rather than dividing its width by the terminal's, and the
// reason is the wide characters: a terminal will not split `日` across the
// right-hand edge, so it wraps early and leaves the last cell of that row
// blank. Dividing counts that blank cell as used, and from the first wrapped
// line onwards every row this returns is wrong — the redraw comes back up to
// the wrong row and paints the prompt into the middle of the line.
//
// A column of `cols` is the cursor at the edge with the wrap still pending: a
// terminal stays on the row it filled until there is another character to put
// somewhere. The caller decides what to do about it, because the answer
// differs between the end of the line and the cursor.
//
// The cursor is recorded before the character it sits in front of is laid
// down, which is where writing the line up to that point would leave a
// terminal. In front of a wide character the wrap skipped over, that is the
// blank cell at the end of the row above rather than the character itself.
func place(promptWidth int, line []rune, pos, cols int) (curRow, curCol, endRow, endCol int) {
	row, col := promptWidth/cols, promptWidth%cols
	for i, r := range line {
		if i == pos {
			curRow, curCol = row, col
		}
		if r == '\n' {
			// A line ending inside the line itself, which only a bracketed
			// paste puts there (see paste.go). It occupies no cell and ends
			// the row: everything after it starts at the left margin of the
			// row below, and a draw spells it `\r\n` for exactly that
			// reason — see onScreen.
			row, col = row+1, 0
			continue
		}
		if isControl(r) {
			// Drawn by controlglyph.go, which is where the measurements
			// are: a tab runs to its stop and never past the edge, and a
			// caret is two cells that wrap between them like any two
			// characters would.
			if col >= cols {
				row, col = row+1, 0
			}
			if r == '\t' {
				col += tabWidth(col, cols)
				continue
			}
			col++
			if col >= cols {
				row, col = row+1, 0
			}
			col++
			continue
		}
		w := runeWidth(r)
		if col+w > cols {
			row, col = row+1, 0
		}
		col += w
		if col > cols {
			// A character wider than the whole terminal. Nothing sensible is
			// on the screen at that point; keeping the count inside the row
			// at least keeps the arithmetic after it honest.
			col = cols
		}
	}
	if pos >= len(line) {
		curRow, curCol = row, col
	}
	return curRow, curCol, row, col
}

// list prints the matches above the line, the way a shell does — the line is
// then drawn again below them, because it is still being typed.
//
// In columns, filled downwards. The note here used to say one per line was
// honest and never wrong, because columns need the terminal's width and
// asking for it meant an ioctl and a resize signal to keep it current. The
// width arrived with the wrapped redraw and needs neither, and one per line
// was never what a shell does: a directory of a hundred files became a
// hundred rows and scrolled the prompt away.
//
// Measured, bash and zsh lay them out the same way — as many columns as fit,
// each as wide as the longest match plus two, filled down one column before
// starting the next, so that reading in sorted order means reading downwards.
func (e *editor) list(matches []Candidate, prompt drawnPrompt) int {
	// The rows the line takes, counted before it is ended: the last row of
	// the prompt and what the line wraps onto. See listPage.
	lineRows := 1
	if cols := e.cols(); cols > 0 {
		_, _, endRow, endCol := place(e.live(prompt).cells, e.displayed(), e.displayPos(), cols)
		if endCol == cols {
			endRow++
		}
		lineRows = endRow + 1
	}
	if e.listHere {
		// A question answered yes has already taken the line's row away and
		// cleared its own. See confirmList.
		e.listHere = false
	} else {
		e.endLine(prompt, "")
	}
	// Through listingRows rather than straight to columns: a listing is one
	// block or several, and which rows share an arrangement is the
	// completer's answer rather than this editor's. See completelist.go.
	attributes := false
	laid := layOutListing(matches, e.cols(), e.listLayout())
	rows := laid.rows
	if page := e.listPage(len(rows), lineRows); page > 0 {
		// Too tall for the terminal, in a session that pages: see
		// listscroll.go, which draws it and says how many rows it drew.
		shown := e.scrollListing(laid, page)
		for _, row := range rows[:shown] {
			attributes = attributes || strings.ContainsRune(row, '\x1b')
		}
		if attributes {
			e.write("\x1b[0m")
		}
		return shown
	}
	// A listing the cursor will go back up over ends on its own last row:
	// measured on zsh 5.9.2, the row is followed by `\e[A` and no newline,
	// so a listing that exactly fills the terminal under the line scrolls
	// nothing — 39 rows under a one-row line on forty, and 38 under a
	// two-row prompt — where a newline after it pushed the top row off and
	// the line was then drawn again under the listing (#6153). See
	// returnToTheLine.
	back := e.listComesBack(len(rows), lineRows)
	for i, row := range rows {
		e.write(row)
		if !back || i+1 < len(rows) {
			e.write(e.newline())
		}
		attributes = attributes || strings.ContainsRune(row, '\x1b')
	}
	if attributes {
		// A heading may leave an attribute on — a format style ending
		// `%1F` does — and zsh ends every listing by switching them all
		// off, so the line redrawn under it is not painted. Only here,
		// where something could have been left on, so a plain listing's
		// bytes are what they were.
		e.write("\x1b[0m")
	}
	e.listBack = back && len(rows) > 0
	if !e.listBack && len(rows) > 0 {
		// The line is drawn again under the listing, and it is drawn as a
		// fresh prompt is — the ground and every row of the prompt, not
		// only the row the line is on. Measured 2026-10-06 through a
		// pseudo-terminal under `PS1=$'R1\nP> '`, `ls x` Tab over three
		// matches: zsh 5.9.2 with ALWAYS_LAST_PROMPT off, or under a
		// listing too tall to come back over, writes `\r\n`, the ground
		// and `R1\r\nP> ls x`, and bash 5.3 writes `R1\r\nP> ls x` under
		// its listing. This drew `P> ls x` alone, so the upper row was
		// left behind above the listing (#6209). See
		// redrawAfterAnEndedRow, which the next draw goes through.
		e.rowEnded = true
	}
	// The prompt and the line are not written back here: the caller redraws,
	// and the redraw now knows it is starting from a fresh row — or, where
	// the cursor goes back up to the line, from that row.
	return len(rows)
}

// drawsTheLineAgainBelow reports whether this session draws the line again
// under what a completion key wrote, rather than going back up to it: where
// the dialect names an option for going back and it is off. See
// returnToTheLine.
func (e *editor) drawsTheLineAgainBelow() bool {
	return e.returnsToTheLine != nil && !e.returnsToTheLine()
}

// listComesBack reports whether a listing of this many rows, drawn under a
// line of lineRows rows, is one the cursor goes back up over: where the
// dialect asks for it, and where the two fit on the terminal together.
func (e *editor) listComesBack(rows, lineRows int) bool {
	if e.returnsToTheLine == nil || !e.returnsToTheLine() {
		return false
	}
	cols, height := e.cols(), e.rows()
	return cols > 0 && height > 0 && rows+lineRows <= height
}

// returnToTheLine puts the cursor back on the line a listing was drawn under,
// where a dialect asks for it — zsh's ALWAYS_LAST_PROMPT, on by default.
// Measured 2026-10-05 through a pseudo-terminal against zsh 5.9.2, with a
// two-row prompt and `ls x` Tab over three matches: the listing is drawn,
// the cursor goes up past it (`\e[A`) and the line is drawn again on its own
// row, and the listing stays on the screen while the line is edited — `b`,
// two Backspaces and `yy` leave it — until the line is ended, which erases it
// (#6129). With the option off, or a listing too tall to come back over, the
// line is drawn again under the listing as it was before.
//
// The rows were written by list, which left the cursor on the last of them
// rather than on a fresh row under it — see listComesBack — so the line's own
// last row is that many rows up, and from there the draw goes up to where the
// line starts the way backToTheLine's does. Whether to come back is list's
// decision, made before it drew, because it decides whether the last row is
// ended.
func (e *editor) returnToTheLine(listed int, prompt drawnPrompt) {
	back := e.listBack
	e.listBack = false
	if !back || listed <= 0 {
		return
	}
	cols := e.cols()
	_, _, endRow, endCol := place(e.live(prompt).cells, e.displayed(), e.displayPos(), cols)
	if endCol == cols {
		endRow++
	}
	// From the listing's last row, which list did not end: as many rows up
	// as it drew is the line's last row.
	e.write("\r" + e.moves().upBy(listed))
	e.row = endRow
	e.drawn = drawnLine{}
	e.listingBelow = true
}

// readLiveOptions brings the option-decided fields up to the options as they
// stand, which is what makes `setopt` at the prompt reach the editor (#6167).
//
// Read before every key and before the prompt is grounded, because the editor
// is built once and outlives every line of the session: measured 2026-10-05
// against zsh 5.9.2 through a pseudo-terminal, `unsetopt autolist beep` typed
// at the prompt makes the next ambiguous Tab neither ring nor list,
// `unsetopt promptsp` makes `printf y` end in `y` and a return with no `%`
// mark, and `unsetopt promptcr` then drops the return too. All four were
// taken when the session started here, so only a line in the rc file moved
// them.
func (e *editor) readLiveOptions() {
	if e.liveOptions != nil {
		e.liveOptions(e)
	}
}

// listLayout is the arrangement a listing drawn now is in.
func (e *editor) listLayout() listLayout {
	if e.layout == nil {
		return listLayout{}
	}
	return e.layout()
}

// columns arranges the matches into the rows to print.
//
// Down each column rather than across each row: sorted matches read in order
// down the first column, then the second. Both shells with a line editor do
// it this way, and reading across would put `b` beside `a` and `z` below it.
//
// A width of zero is a terminal that will not say how wide it is, and one
// match per row is the only arrangement that cannot be wrong on it. One block
// on its own, unpacked; see arrange for the rest.
func columns(matches []string, width int) []string {
	return arrange(matches, width, 0, listLayout{})
}

// write puts bytes on the terminal, and is the one place that does.
//
// It forgets what the last redraw drew, which is what makes the incremental
// redraw safe: a completion listing, a search line, a fresh prompt and a
// cleared screen all move the screen out from under the line, and all of them
// arrive here. A redraw records the screen again immediately after its own
// call. See repaint.go.
func (e *editor) write(s string) {
	e.drawn.valid = false
	if e.transformTermcap != nil {
		s = transformTermcapSequences(s, e.transformTermcap)
	}
	_, _ = io.WriteString(e.out, s)
}

// spell is the styled line as the terminal has to be given it, from column
// col of a row cols wide. See controlglyph.go.
func (e *editor) spell(styled string, col, cols int) string {
	return spell(styled, col, cols, e.controlStyle, e.controlStyleEnd)
}

// newline is how this session ends a row it writes itself.
//
// `\r\n` at a terminal, whose mode this loop took and whose kernel is
// therefore no longer returning the carriage for a line feed — see crlf. A
// plain `\n` where there is no terminal: nothing took a mode there, so nothing
// owes the translation, and measured, bash 5.3.20 on a pipe writes bare line
// feeds around the line it read (#4249).
func (e *editor) newline() string {
	if e.noTerminal {
		return "\n"
	}
	return "\r\n"
}

// ring sounds the bell, and is the one thing written to a terminal that does
// not invalidate what is drawn.
//
// Nothing is printed and no cursor moves, so a redraw after one would rewrite
// a row that is already right. Measured 2026-09-19 through a pseudo-terminal:
// a word that matches nothing answers a completion key with `\a` and **nothing
// else** in both shells with a line editor, so a redraw beside it is bytes
// this editor would be alone in sending.
func (e *editor) ring() {
	_, _ = io.WriteString(e.out, e.bell())
}

// bell is the bell, or nothing in a session whose bell option is off. A
// caller that must also invalidate what is drawn writes it through write.
func (e *editor) bell() string {
	if e.silent {
		return ""
	}
	return bell
}

// itoa without importing strconv for one call on the keystroke path.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// The control bytes this editor acts on, named so the switch above reads as
// what it does rather than as a table of numbers.
const (
	ctrlA     = 0x01
	ctrlB     = 0x02
	ctrlC     = 0x03
	ctrlD     = 0x04
	ctrlE     = 0x05
	ctrlF     = 0x06
	ctrlG     = 0x07
	ctrlK     = 0x0b
	ctrlL     = 0x0c
	ctrlN     = 0x0e
	ctrlO     = 0x0f
	ctrlP     = 0x10
	ctrlR     = 0x12
	ctrlT     = 0x14
	ctrlU     = 0x15
	ctrlW     = 0x17
	ctrlX     = 0x18
	ctrlS     = 0x13
	ctrlY     = 0x19
	tab       = 0x09
	esc       = 0x1b
	backspace = 0x08
	del       = 0x7f
	// `^_` is what a terminal sends for Ctrl and the underscore key, which on
	// most layouts is Ctrl-Shift-minus. `^X^U` is the same command spelled
	// with two keystrokes, for a keyboard where the first is awkward.
	ctrlUnderscore = 0x1f
)

// noteLastKey records the keystroke that has just finished as the last
// widget, where it can say what that was — see finishedKey — and starts the
// next keystroke's record.
func (e *editor) noteLastKey() {
	e.last = e.finishedKey()
	e.keyBytes, e.keyBinding = e.keyBytes[:0], nil
}

// finishedKey is what the keystroke in hand ran, as the last widget: the
// binding that claimed it, the action the default keymap gives its bytes, or
// the typing of a character. A key it cannot name, or no key at all, leaves
// the record as it was.
//
// Asked on its own, without moving the record, by what runs *after* a
// keystroke and before the next one is read — the pre-redraw widget and a
// descriptor handler — because the record moves only when the next key
// arrives, and to them the key in hand is already the last one. Measured
// 2026-10-04 against zsh 5.9.2 through a pseudo-terminal: typing `e`, the
// pre-redraw widget reads `LASTWIDGET` as `self-insert`, and a `zle -F`
// handler armed by a key bound to `arm` hands `arm` to the widget it calls
// (#5875).
func (e *editor) finishedKey() LastWidget {
	switch {
	case e.keyBinding != nil:
		return LastWidget{Widget: e.keyBinding.Widget, Function: e.keyBinding.Function, Known: true}
	case len(e.keyBytes) == 0:
		return e.last
	}
	if w, ok := e.defaultKey(string(e.keyBytes)); ok {
		return LastWidget{Widget: w, Known: true}
	}
	if c := e.keyBytes[0]; c >= 0x20 && c != del {
		return LastWidget{Widget: WidgetSelfInsert, Known: true}
	}
	return e.last
}

// giveFinished is give with the key in hand as the last widget. See
// finishedKey.
func (e *editor) giveFinished() Line {
	in := e.give()
	in.Last = e.finishedKey()
	return in
}
