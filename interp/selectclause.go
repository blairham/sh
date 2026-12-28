// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/blairham/sh/syntax"
)

// `select`, the menu loop.
//
// It is a for-loop's header over a different loop: the words are a menu rather
// than a sequence, the body runs once per *reply* rather than once per word,
// and it ends when the input does rather than when the list does.
//
// Everything the user sees goes to standard error — the menu and the prompt
// both — which is what lets a script's own output be redirected without taking
// the menu with it. That much is unanimous. What the menu looks like is not,
// and it is the widest presentation difference measured anywhere in the panel.

// selectClause runs `select name [in words] do … done`.
func (r *Runner) selectClause(ctx context.Context, c *syntax.SelectClause) error {
	// A `select` moves the register a function definition's refusals read,
	// as `for` and `case` do — and unlike them it does **not** move the
	// reader, which is the split Diagnostics.SelectNameIsLocatedAtTheReader
	// records from the other side. See Runner.constructLine.
	defer r.enterLineConstruct(c.Pos())()
	return r.withRedirs(ctx, c.Redirs, func() error {
		if c.RefusedName != "" {
			// The same answer the `for` spelling gets, inside the
			// redirections for the same measured reason — and it is the same
			// answer in both shells that reach it: re-measured, ksh93 ends
			// the script for `select $n` exactly as it does for `for $n`,
			// which #1110 had recorded the other way.
			r.refuseForName(c.RefusedName, len(c.Redirs) > 0, true)
			return nil
		}
		var items []string
		r.beginHeading()
		if c.HasItems {
			for _, w := range c.Items {
				items = append(items, r.expandWord(w)...)
			}
			// The list is behind us. See headerhandler.go.
			r.holdAHeaderHandlerForACommand()
		} else {
			items = r.Params
		}
		if r.failedHeading() {
			// Before the menu is drawn, which is the whole of it here: a
			// failed heading otherwise printed a numbered menu and then
			// *blocked at the prompt* for a choice among words the shell had
			// said it could not read (#1215).
			return nil
		}
		if r.refuseALoopNameWithNoParent(c.Name) {
			// Before the menu, as `for` refuses before its first pass. See
			// Runner.refuseALoopNameWithNoParent (#6794).
			return nil
		}
		// An empty menu is not an endless prompt: the loop does not run, the
		// status is 0 and nothing is printed. Unanimous, and the alternative
		// would hang.
		if len(items) == 0 {
			r.status = 0
			return nil
		}

		// The header, once, for the dialect that reprints one — and nothing
		// for the other two, which is what the empty name says: bash traces
		// `+ select x in a b` above the menu and prints it no more, where
		// zsh and ksh93 print nothing for the construct at all and zsh's
		// per-iteration assignment line, which a `for` loop gets, has no
		// counterpart here. Measured 2026-09-12 with two replies: one header
		// line and two bodies.
		r.traceForIteration(c.Header, "", "")
		// A loop, the same way `repeat` is one: zsh names `select` among
		// the loops a `break` may be in, and the count is what says so.
		defer r.leavingTheSelectLoop(r.enteringLoop())
		menu := r.selectMenu(items)
		show := true
		for {
			if show {
				r.noticef("%s", menu)
				show = false
			}
			r.selectPrompt()
			line, atEOF := r.readLine(false)
			switch {
			case atEOF && line == "":
				return r.selectEOF()
			case atEOF:
				// A final reply with no newline. bash and ksh93 ignore it
				// and end the loop; zsh takes it. Asked here rather than
				// once at the top, so a script whose input ends properly
				// never needs the answer at all.
				take := r.ask(r.sem().SelectTakesUnterminatedReply,
					"an unterminated final reply to `select`")
				if r.unspecified {
					return nil
				}
				if !take {
					return r.selectEOF()
				}
			}
			if strings.TrimSpace(line) == "" {
				// A blank reply reprints the menu and does not run the body,
				// which is the only way to see it again.
				show = true
				continue
			}
			// The head, for the one reading that repeats a menu loop's head
			// with its replies rather than writing it once for the
			// construct. Here rather than at the top of the loop, because
			// the reply that ends the loop is not a pass: measured, a
			// two-reply `select` writes two heads there and no third one
			// when the input runs out.
			r.debugSelectPass(ctx, c)
			// The skip half of this test cannot arrive, and the reason is
			// worth writing down rather than leaving as an accident: a
			// refused firing is bash's rule alone and bash does not write a
			// per-pass head for a menu loop — measured 2026-09-14, a
			// two-reply `select` fires once for the construct where a
			// two-pass `for` fires once per pass. The reading that repeats
			// this head is ksh93's, which has no `shopt -s extdebug` to turn
			// the rule on with. So this is here to *take the flag away*, not
			// because `return nil` is a measured answer for a refusal; if a
			// column ever reaches it, the list loop's head next door is the
			// one that was measured and it costs a pass rather than the
			// loop.
			if r.debugTrapStopped() {
				return nil
			}
			// REPLY is the line as typed and the name is the item it chose,
			// which are different questions: a reply out of range leaves the
			// name empty and REPLY holding what was typed, and the body still
			// runs. A script tests the name to find out.
			r.setVar("REPLY", line)
			// REPLY is what `read` with no name fills, and it is marked as
			// `read`'s is — by ksh93 too, which leaves the loop's own name
			// alone (#6462).
			r.markForAllexport("REPLY")
			// **A name that will not take the choice ends the loop.** The
			// only way the store can fail here is the reference one: a
			// `select` variable that is a reference with nothing to point at
			// is aimed by the item it chose, and an item that is no possible
			// name aims it nowhere. bash stops there rather than prompting
			// again. Measured 2026-09-24 against bash 5.3.20 and bash
			// 5.3.15, which agree:
			//
			//	declare -n r; select r in /; do :; done <<< 1
			//	  the menu, then `` `/': not a valid identifier ``, and
			//	  **no prompt** — the loop is over
			//	declare -n r; select r in tgt; do echo body; done <<< 1
			//	  the menu, a prompt, `body`, a second prompt, then EOF
			//
			// Here the refusal was reported and the loop went round again,
			// so a second `#? ` reached the script's error stream and the
			// EOF path wrote a line to its output that bash never writes.
			//
			// Read as a delta rather than as the flag's value, because
			// assignFailed is a mark the builtin around a store reads and
			// not a per-store result: a failure earlier in this command
			// would otherwise end the first iteration of every later loop.
			if r.outputParameterIsACycle(c.Name) {
				// A reference into the shell's own cycle ends it too, and
				// at 1, a reply in range or out of it: measured 2026-12-27
				// on bash 5.3.20, `select a in c; do echo body; done <<< 1`
				// over `declare -n a=b b=a` is the menu, a prompt, one
				// warning and 1, the body never run. See
				// Runner.outputParameterIsACycle.
				r.warnAboutACycle(c.Name)
				r.status = 1
				return nil
			}
			failedBefore := r.assignFailed
			if !r.storeTheSelectName(c.Name, selectChoice(items, line)) {
				return nil
			}
			if r.assignFailed && !failedBefore {
				return nil
			}
			r.markAFilledNameForAllexport(c.Name)
			if err := r.runList(ctx, c.Body); err != nil {
				return err
			}
			if stop := r.loopControl(); stop {
				return nil
			}
		}
	})
}

// selectChoice is the item a reply names, or empty if it names none.
func selectChoice(items []string, line string) string {
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(items) {
		return ""
	}
	return items[n-1]
}

// selectPrompt writes PS3, which is read fresh each iteration because the body
// may have changed it.
func (r *Runner) selectPrompt() {
	// ksh93 prints no prompt at all unless the input is a terminal, which is
	// why a script's transcript has menus and no `#?` in it there and does in
	// the other two.
	if r.ask(r.sem().SelectPromptNeedsTerminal, "the select prompt needing a terminal") && !r.stdinIsTerminal() {
		return
	}
	prompt, ok := r.getVar("PS3")
	if !ok {
		prompt = Wording(r.diag().SelectPrompt, "#? ")
	}
	r.noticef("%s", prompt)
}

// selectEOF ends the loop when the input runs out.
//
// Two newlines and two questions, and no shell answers both the same way.
// zsh closes the prompt line where the prompt was, on standard error; bash
// writes one to standard *output* instead, the only thing this loop ever puts
// there; ksh93 writes neither, having printed no prompt to close.
//
// Splitting the streams to find that out needs care. Measuring it as
// `2>&1 >/dev/null` under zsh reports both newlines on stderr for every shell,
// because zsh's MULTIOS sends the output to both — the same contaminated-probe
// trap docs/spec/oracle.md records, from a shell that was the harness rather
// than the subject.
func (r *Runner) selectEOF() error {
	if r.ask(r.sem().SelectEofEndsPromptLine, "select closing the prompt line when the input ends") {
		r.noticef("\n")
	}
	if r.ask(r.sem().SelectEofPrintsNewline, "select printing a newline on output when the input ends") {
		r.printf("\n")
	}
	if r.ask(r.sem().SelectEofIsSuccess, "the input running out being a success") {
		r.status = 0
		return nil
	}
	r.status = 1
	return nil
}

// stdinIsTerminal reports whether the shell's input is a terminal.
func (r *Runner) stdinIsTerminal() bool { return inputIsTerminal(r.Stdin) }

// selectMenu lays the items out the way the dialect does.
//
// Three engines, and the difference is not cosmetic detail that could be
// averaged: the same nine items are nine lines in two shells and one line in
// the third.
func (r *Runner) selectMenu(items []string) string {
	switch r.sem().SelectLayout {
	case SelectMenuColumns:
		return columnMenu(items, r.selectWidth(), spacePad)
	case SelectMenuVerticalThenColumns:
		width := r.selectWidth()
		if cells := numberedCells(items, false); fits(cells, tabPad, width) {
			return verticalMenu(items)
		}
		return columnMenu(items, width, tabPad)
	default:
		// Vertical and nothing else. ksh93 columnizes too, but on the
		// terminal's *height* rather than its width — measured and not built,
		// because a menu long enough to reach it cannot be graded by the
		// corpus, whose cases do not control LINES.
		return verticalMenu(items)
	}
}

const tabStop = 8

// verticalMenu is one item per line with the numbers right-aligned, which is
// what makes `9)` and `10)` line up their parentheses.
func verticalMenu(items []string) string {
	var b strings.Builder
	digits := len(strconv.Itoa(len(items)))
	for i, it := range items {
		fmt.Fprintf(&b, "%*d) %s\n", digits, i+1, it)
	}
	return b.String()
}

// numberedCells renders each entry. Right-aligning the number is the vertical
// layout's rule and, oddly, a columnized layout's rule for every column but
// the first — measured, and reproduced rather than explained.
func numberedCells(items []string, align bool) []string {
	digits := len(strconv.Itoa(len(items)))
	cells := make([]string, len(items))
	for i, it := range items {
		if align {
			cells[i] = fmt.Sprintf("%*d) %s", digits, i+1, it)
			continue
		}
		cells[i] = fmt.Sprintf("%d) %s", i+1, it)
	}
	return cells
}

// fits reports whether the whole list would go on one line.
//
// It is the same question in both columnizing layouts and they do opposite
// things with the answer: the tab layout falls back to *vertical* when the
// list fits, and the space layout puts it all on the one line.
func fits(cells []string, pad padder, width int) bool {
	return len(cells)*cellWidth(cells, pad) <= width
}

// cellWidth is the width one entry occupies under a layout's own rule.
func cellWidth(cells []string, pad padder) int {
	longest := 0
	for _, c := range cells {
		longest = max(longest, len(c))
	}
	return pad.width(longest)
}

type padder struct {
	// width is the space one entry occupies, which the two layouts compute
	// differently: the tab layout rounds up to a tab stop, and the space
	// layout adds a two-space gutter and then spreads the columns.
	width func(longest int) int
	// join renders one row from its cells.
	join func(cells []string, width int) string
	// spreads says the columns share out the width of the line between
	// them rather than standing at the width of their widest entry. See
	// spreadColumns.
	spreads bool
}

// spreadColumns is the space layout's rule against a known width: as many
// columns as the widest entry and its gutter fit into the line short of its
// last character, each then widened to an equal share of that. Measured
// 2026-10-02 on zsh 5.9.2 under COLUMNS=80, a lone entry of 5 to 14
// characters takes 11, 11, 13, 13, 15, 15, 19, 19, 19, 19 columns — 79
// shared between 7, 7, 6, 6, 5, 5, 4, 4, 4 and 4 — and `one two three` is
// `1) one` and five spaces, where the bare gutter would leave four (#5138).
//
// It answers false when not even one column fits, and zsh then writes the
// entries one to a line with no padding at all: an entry of 100 characters
// beside `b` is a line of 103 and a line of `2) b`, and so is every entry
// under COLUMNS=1.
//
// With no limit the share comes back as the gutter alone, which is what an
// unset COLUMNS measured to — so that case needs no rule of its own.
func spreadColumns(width, cw int) (perRow, colWidth int, ok bool) {
	usable := width - 1
	perRow = usable / cw
	if perRow == 0 {
		return 0, 0, false
	}
	return perRow, usable / perRow, true
}

// tabPad separates entries with a tab and does not align them. The columns in
// this layout only look aligned when the entries happen to be the same width.
var tabPad = padder{
	width: func(longest int) int { return (longest/tabStop + 1) * tabStop },
	join: func(cells []string, _ int) string {
		return strings.Join(cells, "\t")
	},
}

// spacePad pads every entry to the column width, the last one included — so a
// row ends in trailing spaces.
var spacePad = padder{
	width: func(longest int) int { return longest + 2 },
	join: func(cells []string, width int) string {
		var b strings.Builder
		for _, c := range cells {
			b.WriteString(c)
			b.WriteString(strings.Repeat(" ", width-len(c)))
		}
		return b.String()
	},
	spreads: true,
}

// aligns reports whether this layout right-aligns the numbers in every column
// but the first, which the tab layout does and the space layout does not.
func (p padder) aligns() bool { return p.width(0) == tabStop }

// columnMenu fills column-major: reading *down* the first column gives 1, 2, 3.
func columnMenu(items []string, width int, pad padder) string {
	// The space layout does not right-align at all, and the tab layout aligns
	// every column but the first — so the cells are rendered both ways and
	// each column takes the one it wants.
	plain, aligned := numberedCells(items, false), numberedCells(items, true)
	cw := cellWidth(plain, pad)
	perRow := max(1, width/cw)
	if pad.spreads {
		var ok bool
		if perRow, cw, ok = spreadColumns(width, cw); !ok {
			return strings.Join(plain, "\n") + "\n"
		}
	}
	rows := (len(items) + perRow - 1) / perRow
	cols := (len(items) + rows - 1) / rows

	var b strings.Builder
	for row := range rows {
		var line []string
		for col := range cols {
			i := col*rows + row
			if i >= len(items) {
				continue
			}
			if pad.aligns() && col > 0 {
				line = append(line, aligned[i])
				continue
			}
			line = append(line, plain[i])
		}
		b.WriteString(pad.join(line, cw))
		b.WriteString("\n")
	}
	return b.String()
}

// selectWidth is the terminal width the layout works to.
//
// COLUMNS when it is set, because that is what a shell reads and what a Runner
// can be told. What to do when it is not is the axis: bash works to 80 and
// zsh, with no terminal to ask, works to no limit at all and puts forty items
// on one line. Only the layouts that use a width ask, so the shell whose menu
// is always vertical never has to answer.
func (r *Runner) selectWidth() int {
	if v, ok := r.getVar("COLUMNS"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return n
		}
	}
	if r.ask(r.sem().SelectAssumesUnboundedWidth, "an unset COLUMNS meaning no limit") {
		return math.MaxInt32
	}
	return 80
}

// leavingTheSelectLoop is enteringLoop's leave for a `select` loop: the same,
// except where the loop's own refused store kept the status it found, which
// the loop's boundary then leaves alone. A loop around the `select` still sets
// the fatal status as the error unwinds out of it — measured 2026-12-27 on zsh
// 5.9.3, `readonly v=x; for i in 1; do (exit 3); select v in a b; do :;
// done; done` ends at 1 from `-c` and a file, and the same line without the
// `for` at 3 (#7942). See Semantics.SelectRefusedStoreKeepsTheStatus.
func (r *Runner) leavingTheSelectLoop(leave func()) {
	if !r.selectStoreKeptTheStatus {
		leave()
		return
	}
	r.selectStoreKeptTheStatus = false
	owed := r.fatalStatusOwed
	r.fatalStatusOwed = false
	leave()
	r.fatalStatusOwed = owed
}
