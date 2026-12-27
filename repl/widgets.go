// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package repl

// What a key can be made to do, and how a dialect says so.
//
// A shell that lets a person rebind keys needs two halves that must not know
// each other. The editor knows *how* to move a word or kill a line and has no
// idea what anyone calls it; the shell's own vocabulary of names —
// `backward-word`, `kill-whole-line`, one shell's spelling and not the other's
// — is the dialect's, and the two shells that have a line editor do not agree
// about it: the key that walks history back is `up-line-or-history` in one and
// `previous-history` in the other.
//
// So the substrate names the *actions* and each dialect maps its own names
// onto them, which is the rule the whole tree is built on — the core defines
// the question and a dialect answers it. Nothing here is a shell's word for
// anything.
//
// The list is deliberately what this editor already does and no more. A widget
// constant with nothing behind it would be a name a dialect could bind and a
// person could press to no effect, which is worse than a name that is not
// offered: an unknown name is refused or ignored in the open, and a known one
// that does nothing looks like a broken key.

// Widget is one editing action a key can be bound to.
type Widget int

// The actions this editor performs. WidgetNone is the zero value and is what a
// binding to nothing means — see Binding below, whose zero value is how a
// removed binding is spelled.
const (
	WidgetNone Widget = iota
	WidgetBeginningOfLine
	WidgetEndOfLine
	WidgetBackwardChar
	WidgetForwardChar
	WidgetBackwardWord
	WidgetForwardWord
	WidgetKillLine
	WidgetKillWholeLine
	WidgetKillWordBefore
	WidgetKillWordAfter
	WidgetYank
	WidgetTransposeChars
	// Putting the character that was typed into the line.
	//
	// **This one is different from every other name here, and the difference
	// is the reason it took a while to arrive.** The rest are actions a key is
	// *bound* to; this is what the key loop does when nothing else claims the
	// key, so for a long time it was not a Widget at all — there was nothing
	// to bind it to and nothing to name.
	//
	// What makes it one is that a shell can redefine it. A syntax highlighter
	// works by wrapping every widget in `$widgets` and re-coloring the line
	// after each one, and the widget it most needs is the one that runs when a
	// person types — so a shell whose table has no `self-insert` is a shell
	// where a highlighter loads, binds nothing that matters, and never sees a
	// keystroke (#2485). Measured when that was found: `${#widgets}` was 386
	// in zsh against 43 here, and `${+widgets[self-insert]}` 1 against 0.
	// The count here has moved since — #4426 gave every name its dotted
	// spelling — so it is the missing *name* that is the point, not the gap.
	//
	// The editor still performs it. What the name buys is that the key loop
	// asks, on a printable key, whether the shell has put something in front
	// of it — see EditorStyle.SelfInsertWidget.
	WidgetSelfInsert

	WidgetPreviousHistory
	WidgetNextHistory

	// The same walk, restricted to entries that begin with what the line
	// already says. A shell with a line editor offers both, and a system
	// startup file may bind the arrows to either — macOS's `/etc/zshrc` binds
	// them to the searching pair, which is how these came to be needed
	// (#2435).
	//
	// **What "begins with" means is measured and is not the obvious guess.**
	// Driven through a pseudo-terminal against zsh 5.9.2 on 2026-09-12, with
	// `echo one`, `ls -la`, `echo two`, `print hello` in history:
	//
	//	typed        pressed      line becomes
	//	echo         Up           echo two      then echo one, then no further
	//	echo zz      Up           echo two      ← the rest of the line is ignored
	//	ec           Up           echo two
	//	echo + ^A    Up           echo two      ← the cursor is not the question
	//	(empty)      Up           print hello   ← a plain walk
	//	zzz          Up           zzz           ← no match leaves the line alone
	//
	// The second row is the discriminating one: no entry begins with `echo
	// zz`, and it matched anyway. So the text searched for is the line's
	// **first word**, not the whole buffer. The fourth rules out the other
	// plausible reading — the text before the cursor — which would have been
	// empty there and given a plain walk.
	//
	// The cursor lands at the end of the recalled line in every row, and
	// walking back down to the bottom brings back what was being typed.
	//
	// One case is recorded rather than implemented, because black-box probing
	// did not explain it: recall an entry, *edit* it, then press the other
	// direction, and zsh leaves the line alone with `$HISTNO` unmoved, where
	// the entry it would walk to is still a match. See browseMatching.
	WidgetPreviousHistoryMatching
	WidgetNextHistoryMatching
	WidgetSearchHistoryBackward
	WidgetClearScreen
	WidgetDeleteChar
	WidgetBackwardDeleteChar
	WidgetComplete

	// The listing on its own key, and the completion that cycles.
	//
	// All four are actions a shell with a line editor names and this editor did
	// not have, so a key bound to one did nothing at all (#3043). What makes
	// them four constants rather than one is that each answers a different
	// question about the same matches: whether to insert, whether to draw, and
	// which way round.
	//
	// Measured 2026-09-18 through a pseudo-terminal against zsh 5.9.2 under
	// `-i` with a scratch rc, in a directory holding `uniq_alpha`, `uniq_beta`,
	// `uniq_gamma` and `zzsolo`, with the widget on a key of its own so that
	// nothing about Tab's own two-keystroke rule could be mistaken for the
	// action:
	//
	//	typed       pressed              what happened
	//	cat uniq    list-choices         the three names listed, the line untouched
	//	cat uniq    list-choices again   listed again — no second-keystroke rule
	//	cat zzs     list-choices         `zzsolo` listed, and still not inserted
	//	cat uniq    menu-complete        `cat uniq_alpha`
	//	            again                `cat uniq_beta`, then gamma, then alpha
	//	cat uniq    reverse-menu-complete `cat uniq_gamma`, then beta
	//	cat zzs     menu-complete        `cat zzsolo ` — one match is an ordinary
	//	                                 completion, trailing space and all
	//
	// The listing a menu draws on the first press is **not** the menu's: with
	// `unsetopt autolist` the same keystroke inserts `uniq_alpha` and draws
	// nothing, while `list-choices` still lists. That is the probe that keeps a
	// menu from being implemented as a completion that also lists.
	WidgetListChoices

	// Deleting the character under the cursor, or listing where there is none —
	// which is one action rather than two keys, and the cursor decides.
	//
	// The empty line is the case worth measuring rather than assuming. This is
	// what a `^D` is bound to in one of the two shells with an editor, and `^D`
	// on an empty line ends the session — so the obvious reading is that the
	// action ends it. It does not: bound to a key that is not `^D`, on an empty
	// line, it listed all 1064 commands (after asking). Ending input is the
	// *key's*, which is why this editor's `^D` is not a binding to this action
	// and why nothing here can end a session.
	WidgetDeleteCharOrList

	// Menu completion: the matches walked one keystroke at a time, in the line.
	//
	// Two constants because the direction is the whole of the difference, and a
	// run of them is one walk — the state is the editor's for as long as the
	// keystrokes are adjacent, exactly as a run of Tabs is. Anything else
	// pressed between them ends it, measured, and the next press starts a fresh
	// completion.
	WidgetMenuComplete
	WidgetMenuCompleteBackward

	WidgetUndo
	WidgetInsertLastWord

	// The three that move between this editor's two states, and the only
	// vi-only actions with a constant here.
	//
	// **The decision, and why it went this way** (#1427). A command mode
	// brings two kinds of new thing: the *motions* — `w`, `b`, `f`, `$` — and
	// the handful of actions that get a person between insert and command
	// mode. Only the second kind is named here, and the split is the same one
	// this file is built on rather than a line drawn to keep the list short.
	//
	// A Widget is **what one key does on its own**. A motion is half of an
	// action: `w` on its own moves the cursor, and the same `w` after `d`
	// names a *range* — from where the cursor was, up to but not including
	// where it landed — and `dw` is one action made of the two. The range is
	// the part a Widget cannot carry, because a Widget answers "what did this
	// key do" and a motion has to answer "how far" to something else. So the
	// motions are a vocabulary of their own beside this list, in vi.go, where
	// the operator grammar that reads them is; a Widget for `w` would be a
	// name a dialect could bind whose meaning changed depending on what was
	// pressed before it, which is not what any other name in this list does.
	//
	// The mode changes are the other way round. Each is complete on one key,
	// each leaves the editor in a state a person can see, and — the part that
	// decides it — **both dialects already name all three and people already
	// bind them.** `bindkey -M viins jk vi-cmd-mode` is the commonest line in
	// a vi user's rc file; `bind -m vi-insert '"jk": vi-movement-mode'` is its
	// counterpart. Leaving them out would put those lines in the same
	// position `vi-command` bindings were in before this change — accepted,
	// stored and inert.
	//
	// There is no Widget for leaving *command* mode by pressing Escape,
	// because Escape in command mode does nothing at all: measured, it is not
	// an action, it is a key with nothing on it.
	WidgetViCommandMode
	WidgetViInsertMode
	WidgetViAppendMode

	// A paste the terminal marked: everything up to the closing marker put in
	// the line as text, newlines and all, and nothing run. See paste.go.
	//
	// **An action and not only a branch of escape.go**, which is what it was
	// until #5865, because a shell names it and people redefine it. zsh lists
	// `"^[[200~" bracketed-paste` in its standard keymap and bash `"\e[200~":
	// bracketed-paste-begin`; and zsh's paste plugins work by `zle -N
	// bracketed-paste their-function`, then reaching the original with `zle
	// .bracketed-paste` from inside it. Measured 2026-10-04 against zsh 5.9.2
	// through a pseudo-terminal, a paste of `echo one⏎echo two`:
	//
	//	zle -N bracketed-paste w   w() { zle .bracketed-paste; BUFFER="<$BUFFER>" }
	//	                           → `<echo one⏎echo two>`, nothing run
	//	                           w() { zle .bracketed-paste P }
	//	                           → the line untouched and P holding the paste
	//	                           w() { : }
	//	                           → the paste is not read, and its text arrives
	//	                             as keystrokes after the widget returns
	//
	// The last row is why the paste is read by the action and not before it:
	// what the key does with the text behind it is the widget's to decide.
	WidgetBracketedPaste

	// The history walk to entries that begin with the text before the
	// cursor, the cursor left where it was. See beginningsearch.go, which
	// carries the measurement and why this is not the matching pair above.
	WidgetHistoryBeginningSearchBackward
	WidgetHistoryBeginningSearchForward

	// A line up or down inside a line that holds more than one. See
	// beginningsearch.go.
	WidgetUpLine
	WidgetDownLine

	// The other three incremental searches beside WidgetSearchHistoryBackward:
	// forward, and both directions with the query read as a pattern. One
	// mechanism with a direction and a matcher; see search.go (#5904).
	WidgetSearchHistoryForward
	WidgetPatternSearchHistoryBackward
	WidgetPatternSearchHistoryForward

	// The prompt rendered again and redrawn, with the line under it — what
	// a widget that changed something the prompt shows asks for. See
	// resetPrompt (#5940).
	WidgetResetPrompt

	// Giving the line up without running it (see ErrBroken), and editing
	// the line in a read loop of its own from inside a widget until it is
	// accepted or broken off (see recursiveEdit). #5913, #5899.
	WidgetSendBreak
	WidgetRecursiveEdit

	// The line put aside for the next prompt, and at a continuation prompt
	// the whole command pulled back into one line to edit. See pushline.go
	// (#5931).
	WidgetPushLine
	WidgetPushLineOrEdit

	// The line back to its start from the cursor, and only that: zsh's
	// `backward-kill-line`, which leaves what is ahead of the cursor where
	// WidgetKillWholeLine, under a dialect whose `^U` is the whole line,
	// takes it too. It reads its own count — see backwardKillLine (#5960).
	WidgetBackwardKillLine

	// A word's case changed from the cursor on, and two words swapped: the
	// emacs keys `M-u`, `M-l`, `M-c` and `M-t`. Each reads its own count,
	// because a count is not "do it again" for any of them — see
	// casewords.go, which has the measurements (#6241).
	WidgetUpCaseWord
	WidgetDownCaseWord
	WidgetCapitalizeWord
	WidgetTransposeWords

	// The line quoted whole, and the line run and then handed back: zsh's
	// `quote-line` and `accept-and-hold`, on `M-'` and `M-a`. See
	// pushline.go for the second, which goes by way of the buffer stack
	// push-line keeps (#6241).
	WidgetQuoteLine
	WidgetAcceptAndHold

	// The next key put in the line as it is, whatever it would have done:
	// zsh's `quoted-insert`, on `^V`. See quotedinsert.go (#6241).
	WidgetQuotedInsert
	// The same in vi insert mode, with a `^` drawn at the cursor while it
	// waits: zsh's `vi-quoted-insert`, on `^V` there (#6251).
	WidgetViQuotedInsert

	// vi insert mode's own deletions, which stop where the stretch of insert
	// mode began, and the whole prompt drawn again: zsh's
	// `vi-backward-delete-char`, `vi-kill-line`, `vi-backward-kill-word` and
	// `redisplay`, on Backspace, `^U`, `^W` and `^R` in its viins keymap. See
	// viinsertkeys.go (#6272).
	WidgetViBackwardDeleteChar
	WidgetViKillLine
	WidgetViBackwardKillWord
	WidgetRedisplay

	// The command the cursor is in, asked about: the line put aside and a
	// command naming it run in its place — zsh's `which-command` and
	// `run-help`, on `M-?` and `M-h`. Which command each runs is the
	// dialect's; see EditorStyle.WhichCommandWord. And a widget run by its
	// name, typed under the line: `execute-named-cmd`, on `M-x`. See
	// commandword.go and namedcmd.go (#6241).
	WidgetWhichCommand
	WidgetRunHelp
	WidgetExecuteNamedCmd

	// The word before the cursor killed, a word being the motion keys' —
	// `M-Delete`. Not WidgetKillWordBefore, which is `^W` and in one dialect
	// kills back to a blank instead: bash's `^W` is readline's
	// `unix-word-rubout` and its `M-Delete` is `backward-kill-word`, and
	// naming both by one widget listed `^W` under the wrong name and bound
	// `backward-kill-word` to the wrong edit (#6284).
	WidgetBackwardKillWord

	// readline's `^W` in vi insert mode. See viUnixWordRubout (#6304).
	WidgetViUnixWordRubout
)

// takesItsCount is whether the action reads the count itself, so that a key
// pressed with one is performed once and not played again as many times.
func (w Widget) takesItsCount() bool {
	switch w {
	case WidgetBackwardKillLine, WidgetHistoryBeginningSearchBackward, WidgetHistoryBeginningSearchForward,
		WidgetUpCaseWord, WidgetDownCaseWord, WidgetCapitalizeWord, WidgetTransposeWords,
		WidgetQuotedInsert, WidgetViQuotedInsert:
		return true
	}
	return false
}

// countOrOne is the count the keystroke or the call carries, and one where
// there is none or it is nought — the count an action that reads its own
// takes, for the actions where nought means once.
func (e *editor) countOrOne() int {
	if e.keyNumeric == nil || *e.keyNumeric == 0 {
		return 1
	}
	return *e.keyNumeric
}

// IsIncrementalSearch is whether the action is one of the four searches,
// which read their own keys and end with a status and a `$KEYS` of their own
// — see searchEnd.status.
func (w Widget) IsIncrementalSearch() bool {
	switch w {
	case WidgetSearchHistoryBackward, WidgetSearchHistoryForward,
		WidgetPatternSearchHistoryBackward, WidgetPatternSearchHistoryForward:
		return true
	}
	return false
}

// UsesCandidates reports whether an action asks a completer what the word
// under the cursor could become.
//
// The five that do are the completion widgets, and the question is the core's
// rather than a dialect's: a dialect knows that `zle -C w menu-complete f`
// named a source of candidates, and it has to ask somebody whether the action
// it resolved that to is one that will use them. Without this it asked
// `== WidgetComplete`, which was right while WidgetComplete was the only
// completion this editor had and silently dropped a completion function the
// moment there were four more (#3043).
func (w Widget) UsesCandidates() bool {
	switch w {
	case WidgetComplete, WidgetListChoices, WidgetDeleteCharOrList,
		WidgetMenuComplete, WidgetMenuCompleteBackward:
		return true
	}
	return false
}

// Keymap is which table of bindings the editor reads.
//
// One editor, two states, and a dialect that keeps a table per keymap has to
// be told which one to answer for. Before there was a command mode this
// question had one answer and was not asked: both dialects' binding builtins
// already kept a `vi-command` — `vicmd` in the other's spelling — table, and
// what was written into it was stored and never read, because nothing could
// make it current. See bindings.go and Shell.KeyBindings.
type Keymap int

const (
	// KeymapMain is the table for typing a line: the emacs keymap, or vi's
	// insert keymap, whichever this session selected. The two are one table
	// here — what an editing mode changes is the *command* map and whether
	// Escape reaches it.
	KeymapMain Keymap = iota

	// KeymapViCommand is the table vi command mode reads. A session that is
	// not editing the vi way never asks for it.
	KeymapViCommand
)

// Binding is what a key sequence was rebound to.
//
// The *action* is one of two things, and never both: an action this editor
// performs, or the name of an action the *shell* performs — see
// shellwidget.go, and Function there for why a name and not a callable. The
// zero value is a key bound to nothing, which is how a removed binding is
// spelled.
//
// Candidates is a third field rather than a third alternative, because the
// shell it describes really does say both things at once. zsh's `zle -C name
// completer function` makes two claims about one key — that it behaves like
// the builtin completion widget `completer`, and that `function` is what
// produces the candidates — and a binding that could carry only one of them
// had to drop one. #2770 dropped the second, which kept Tab working on a
// real startup file and left the startup file's own completions unrun; this
// field is how both survive.
//
// A struct rather than the Widget alone because the two cannot be one value: a
// shell action has no constant, since it is code the shell was handed at run
// time and there is nothing for this package to enumerate. Both live in one
// table rather than two, because the table is read by *prefix* — a key that
// begins a longer sequence is waited for — and two tables would be two
// answers to "does anything start with this byte" with no way to be sure they
// agreed.
type Binding struct {
	// Widget is the editor's own action, where the key names one.
	Widget Widget

	// Function is the name of an action the shell performs, where the key
	// names one of those instead. Empty is the ordinary case.
	//
	// A name rather than a function value, and that is the seam rather than a
	// convenience: what running it means — finding the definition, giving it
	// the line under whatever this shell calls the line, putting the shell's
	// status back afterwards — is the dialect's, and Shell.RunWidget is where
	// the dialect is asked. A callable here would have made this package the
	// one holding a shell's idea of a call.
	Function string

	// Candidates is the name of a shell action that supplies what this
	// editor's completion offers, where the key names a completion the shell
	// has configured. Empty is the ordinary case, and every key whose Widget
	// does not answer [Widget.UsesCandidates].
	//
	// Asked **before** this editor's own completion and never instead of it:
	// an action that offers nothing leaves the editor completing exactly what
	// it completes with no such action at all — unless it answers that it
	// has nothing, which is CompletionOfferedNothing. That ordering is the
	// whole of why this is safe to wire to a startup file's completion
	// system — the failure mode a startup file had before it, a Tab that
	// diagnosed and completed nothing, cannot be reached from here.
	//
	// A name, for Function's reason: producing the candidates means calling
	// a function of the shell's, and Shell.RunCompletion is where the dialect
	// is asked.
	Candidates string
}

// runWidget performs one action and redraws where the action changed the line.
//
// Every branch draws exactly once, which is why the redraw is here rather than
// in the actions: an action that moved the cursor and one that changed the
// text both leave the screen wrong, and the two kinds are told apart by which
// call is made and not by anything the action reports.
//
//nolint:funlen // dispatch table: one case per widget
func (e *editor) runWidget(b Binding, prompt drawnPrompt) {
	switch b.Widget {
	case WidgetNone:
		// A key bound to nothing. Doing nothing is the whole of it, and it is
		// how a removed binding stops the editor's own default from running.
	case WidgetBeginningOfLine:
		e.moveTo(0, prompt)
	case WidgetEndOfLine:
		e.moveTo(len(e.line), prompt)
	case WidgetBackwardChar:
		e.ringUnless(e.moveTo(e.pos-1, prompt))
	case WidgetForwardChar:
		e.ringUnless(e.moveTo(e.pos+1, prompt))
	case WidgetBackwardWord:
		e.moveTo(e.backwardWord(), prompt)
	case WidgetForwardWord:
		e.moveTo(e.forwardWord(), prompt)
	case WidgetKillLine:
		e.killForwardTo(len(e.line))
		e.redraw(prompt)
	case WidgetKillWholeLine:
		e.ringUnless(e.killToStart())
		e.redraw(prompt)
	case WidgetBackwardKillLine:
		n := 1
		if e.keyNumeric != nil {
			n = *e.keyNumeric
		}
		e.backwardKillLine(n)
		e.redraw(prompt)
	case WidgetKillWordBefore:
		e.killTo(e.wordStartBeforeCursor())
		e.redraw(prompt)
	case WidgetKillWordAfter:
		e.killForwardTo(e.endOfWord())
		e.redraw(prompt)
	case WidgetViUnixWordRubout:
		e.changeOrRingInVi(e.viUnixWordRubout)
		e.redraw(prompt)
	case WidgetBackwardKillWord:
		e.change(false, func() { e.killTo(e.backwardWord()) })
		e.redraw(prompt)
	case WidgetYank:
		e.ringUnlessFailed(e.yankMarked())
		e.redraw(prompt)
	case WidgetTransposeChars:
		e.ringUnlessFailed(e.transpose())
		e.redraw(prompt)
	case WidgetUpCaseWord:
		e.change(false, func() { e.caseWords(e.countAsGiven(), upperCase) })
		e.redraw(prompt)
	case WidgetDownCaseWord:
		e.change(false, func() { e.caseWords(e.countAsGiven(), lowerCase) })
		e.redraw(prompt)
	case WidgetCapitalizeWord:
		e.change(false, func() { e.caseWords(e.countAsGiven(), capitalCase) })
		e.redraw(prompt)
	case WidgetTransposeWords:
		e.changeOrRing(func() bool { return e.transposeWords(e.countAsGiven()) })
		e.redraw(prompt)
	case WidgetQuoteLine:
		e.change(false, e.quoteLine)
		e.redraw(prompt)
	case WidgetAcceptAndHold:
		e.acceptAndHold()
	case WidgetQuotedInsert:
		e.quotedInsert(prompt)
	case WidgetViQuotedInsert:
		e.viQuotedInsert(prompt)
	case WidgetViBackwardDeleteChar:
		// Rings where this stretch of insert mode began, measured, in vi
		// editing too — unlike the emacs keys' bells. See viinsertkeys.go.
		acted := true
		e.change(false, func() { acted = e.viBackwardDeleteChar() })
		if !acted {
			e.ring()
		}
		e.redraw(prompt)
	case WidgetViKillLine:
		e.change(false, e.viKillLine)
		e.redraw(prompt)
	case WidgetViBackwardKillWord:
		e.change(false, e.viBackwardKillWord)
		e.redraw(prompt)
	case WidgetRedisplay:
		e.redisplay(prompt)
	case WidgetWhichCommand:
		e.askAboutTheCommand(e.whichCommandWord, prompt)
	case WidgetRunHelp:
		e.askAboutTheCommand(e.runHelpWord, prompt)
	case WidgetExecuteNamedCmd:
		e.executeNamedCmd(prompt)
	case WidgetSelfInsert:
		// The key this keystroke is about — see editor.typedKey, which is
		// what makes `zle .self-insert` from inside a wrapper insert the
		// character the person actually pressed.
		if e.typedKey != 0 {
			e.change(e.typedBefore, func() { e.insert(e.typedKey) })
			e.typing = true
		}
		e.redraw(prompt)
	case WidgetPreviousHistory:
		e.browseOrRing(-1, prompt)
	case WidgetNextHistory:
		e.browseOrRing(+1, prompt)
	case WidgetPreviousHistoryMatching:
		e.browseMatching(-1, prompt)
	case WidgetNextHistoryMatching:
		e.browseMatching(+1, prompt)
	case WidgetSearchHistoryBackward:
		// How it ended is what a widget that called it by name is answered
		// with; see searchEnd.status. A key pressed has no one to tell.
		e.actionStatus = e.incrementalSearch(prompt, searchBackward, false).status()
	case WidgetSearchHistoryForward:
		e.actionStatus = e.incrementalSearch(prompt, searchForward, false).status()
	case WidgetPatternSearchHistoryBackward:
		e.actionStatus = e.incrementalSearch(prompt, searchBackward, true).status()
	case WidgetPatternSearchHistoryForward:
		e.actionStatus = e.incrementalSearch(prompt, searchForward, true).status()
	case WidgetClearScreen:
		e.clearScreen(prompt)
	case WidgetDeleteChar:
		e.ringUnlessFailed(e.deleteForward())
		e.redraw(prompt)
	case WidgetBackwardDeleteChar:
		e.ringUnless(e.deleteBackward())
		e.redraw(prompt)
	case WidgetComplete:
		// Through completeKey, which is the whole of what a completion key
		// does including the part that takes two keystrokes. It used to be
		// e.complete alone here, which dropped the matches on the floor and
		// could never list — the bug the key loop worked around with a case
		// of its own, and which this editor's own seam still had (#3043).
		e.completeKey(e.completerFor(b.Candidates), e.ownCompletion(b.Candidates), e.completedBefore, prompt)
	case WidgetListChoices:
		e.listChoices(e.completerFor(b.Candidates), prompt)
	case WidgetDeleteCharOrList:
		e.deleteCharOrList(e.completerFor(b.Candidates), prompt)
	case WidgetMenuComplete:
		e.menuComplete(e.completerFor(b.Candidates), e.ownCompletion(b.Candidates), +1, prompt)
	case WidgetMenuCompleteBackward:
		e.menuComplete(e.completerFor(b.Candidates), e.ownCompletion(b.Candidates), -1, prompt)
	case WidgetUndo:
		e.undo()
		e.redraw(prompt)
	case WidgetInsertLastWord:
		// The one action that draws itself, because walking the history for a
		// second copy is part of what it does — see lastarg.go.
		e.insertLastArg(prompt)
	case WidgetViCommandMode:
		e.enterViCommand(prompt)
	case WidgetViInsertMode:
		e.leaveViCommand(e.pos, prompt)
	case WidgetViAppendMode:
		e.leaveViCommand(e.pos+1, prompt)
	case WidgetHistoryBeginningSearchBackward:
		e.actionStatus = e.beginningSearch(-e.countOrOne(), prompt)
	case WidgetHistoryBeginningSearchForward:
		e.actionStatus = e.beginningSearch(e.countOrOne(), prompt)
	case WidgetResetPrompt:
		e.resetPrompt(prompt)
	case WidgetSendBreak:
		e.breakRequested = true
	case WidgetRecursiveEdit:
		e.actionStatus = e.recursiveEdit(prompt)
	case WidgetPushLine:
		e.pushLine(prompt)
	case WidgetPushLineOrEdit:
		e.pushLineOrEdit(prompt)
	case WidgetUpLine:
		e.actionStatus = e.lineMotion(-1, prompt)
	case WidgetDownLine:
		e.actionStatus = e.lineMotion(+1, prompt)
	case WidgetBracketedPaste:
		// The same reader escape.go reaches for the same marker, which is the
		// point: a key bound by name and a key nobody bound are one paste.
		// What it reports about the input is not this action's to act on —
		// an input that ended mid-paste ends at the next read either way.
		e.insertPaste(prompt)
	}
}

// clearScreen clears the screen and draws the prompt and the line again at
// the top of it, on the ground a fresh prompt is drawn on.
//
// The ground is the half that was missing. Measured 2026-10-02 on zsh 5.9.2
// through a pseudo-terminal, `^L` on the line `ab` under `PS1='P> '`:
//
//	ESC[H ESC[2J  ESC[0m ESC[27m ESC[24m ESC[J  P> ab  ESC[K
//
// — the clear, then exactly what goes before every prompt (see
// EditorStyle.ClearBeforeThePrompt), then the prompt and the line.
func (e *editor) clearScreen(prompt drawnPrompt) {
	e.write(e.moves().clearScreen() + e.clearBefore)
	e.row = 0
	e.redraw(prompt)
}

// clearScreenSequence moves the cursor home and erases the whole screen.
const clearScreenSequence = "\x1b[H\x1b[2J"
