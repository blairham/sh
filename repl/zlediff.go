// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package repl

import "strings"

// Drawing a change the way zsh's editor does: the old row and the new
// compared cell by cell.
//
// The default repaint writes everything from the first changed character to
// the end of the line again. zsh 5.9.2 writes only the cells that differ,
// steps over runs that already match where stepping is cheaper than writing
// them, and closes or opens room with the terminal's delete and insert
// sequences where that is cheaper still. Measured 2026-10-07 through a
// pseudo-terminal, `zsh -f -i`, `PS1='P> '`, 80 columns (#6341):
//
//	                                 xterm                      tvi912 (ich1 \EQ, dch1 \EW)
//	X into `a bb … ffffff ggggggg`   X \e[5Cf \e[6Cg\e[15D       —
//	^T there                         \b e                        —
//	Backspace before a long tail     \b\e[P\e[41C \e[42D         \b\EW, tabs and the tail's
//	                                                             last cells to the end, ' '
//	^W of 3 before `cd efghijklmnopq` \b\b\b\e[3P\e[16C   \e[19D \b\b\b\EW\EW\EW\t\t   \r\t
//	X typed before `cd efghijklmnopq` Xcd efghijklmnopq\e[16D    \EQX\t\tnopq\EW\r\tab X
//	Backspace with `pq` after it     \bpq \b\b\b                 the same
//
// Read off those and the rows that pin their edges:
//
//   - **Writing** goes from the first cell that differs, cell by cell, to the
//     last that does. A run of two or more cells that already hold what they
//     should is moved over the way any move right is made — `\e[2C`, hp2621's
//     `\E&a14C`, or a tab and the run's last cells under vt52 — though it is
//     not always fewer bytes; a single such cell is written.
//   - **Closing room**: at the first differing cell whose neighbor differs
//     too, where the rest of the old line lines up with the rest of the new
//     once the k extra characters are taken out — `dch` with the count, else
//     `dch1` k times (`\e[P` for one, `\e[3P` for three), then the move to
//     the new end and k spaces. Backspace on the X of `Xabc` is `\e[P` at
//     once; on the X of `Xaab`, whose neighbor already matches, it is `a`
//     and then `\e[P` one column on — and where a single matching cell is
//     the same character as the one to go, that one goes instead.
//   - **Opening room** the same way with `ich1` only (xterm, which has `ich`
//     and no `ich1`, writes the cells): k of it and the characters, the move
//     to the new end, and there `dch1` k times or `el`, whichever is shorter
//     — tvi912 writes `\EW` for one and `\ET` for three.
//   - Room opened in front of three characters or more is drawn whatever it
//     costs; in front of fewer the cells are written. Otherwise whichever is fewest
//     bytes, counting the move back to the cursor and a
//     delay as the text of the delay (wy50's `dch1` is `\EW$<1>`: one
//     character is closed with it, three are written), is what is drawn; at
//     a tie, room is closed.
//   - A row left with nothing on it at all is erased with `el`: ^U with an
//     empty prompt is `\r\e[K`.
//
// The first column is still redrawn with the second, as rewritemotion.go
// says, and then the change is drawn from the second.

// repaintAsTheScreenIs is repaint for a shell that draws a change the way the
// comment above says, for a line on one row with nothing styled in it. It
// reports false where it does not apply.
func (e *editor) repaintAsTheScreenIs(m *terminalMotion, prompt drawnPrompt, cols int) bool {
	d := e.drawn
	if d.endRow != 0 || d.right || e.listingBelow || strings.ContainsRune(d.styled, esc) {
		return false
	}
	cur := e.displayed()
	styled := e.styled()
	if styled != string(cur) {
		return false
	}
	old := []rune(d.styled)
	for _, line := range [][]rune{old, cur} {
		for _, r := range line {
			if r < ' ' || isControl(r) || runeWidth(r) != 1 {
				return false
			}
		}
		if prompt.cells+len(line) >= cols {
			return false
		}
	}
	pc := prompt.cells
	row := e.viewOfRow(prompt, cur, cols, 0)
	s := &screenDiff{m: m, old: old, cur: cur, pc: pc, row: row}

	p := 0
	for p < len(old) && p < len(cur) && old[p] == cur[p] {
		p++
	}
	to := pc + e.displayPos()

	var b strings.Builder
	col := d.col
	changed := p < len(old) || p < len(cur)
	if changed && p == 1 && m.left1 != "" {
		// The first column again, and then the change. See
		// rewritemotion.go.
		m.columnAsTheScreenIs(&b, col, pc, row)
		b.WriteRune(cur[0])
		col = pc + 1
	}
	if changed {
		m.columnAsTheScreenIs(&b, col, pc+p, row)
		way := s.cheapest(s.ways(p), to)
		b.WriteString(way.bytes)
		col = way.col
	}
	m.columnAsTheScreenIs(&b, col, to, row)

	e.row = 0
	if b.Len() > 0 {
		e.write(b.String())
	}
	e.drawn = drawnLine{
		valid:  true,
		styled: styled,
		prompt: prompt.text,
		cells:  prompt.cells,
		cols:   cols,
		row:    0, col: to,
		endRow: 0, endCol: pc + len(cur),
	}
	return true
}

// screenDiff is the comparison repaintAsTheScreenIs draws from: the line on
// the screen, the line to draw, the prompt's width in cells and the row both
// stand on.
type screenDiff struct {
	m        *terminalMotion
	old, cur []rune
	pc       int
	row      *rowView
}

// diffWay is one way of drawing the change: its bytes and the column the
// cursor is left at.
type diffWay struct {
	bytes string
	col   int
	// extra is what the way costs beyond its bytes: a delay in a
	// sequence counts as the text of the delay, not the NULs it
	// is written as. Measured, wy50's `dch1` is `\EW$<1>`, and
	// zsh closes one character with it in front of a long tail
	// but writes the tail again for three, where tvi912, whose
	// `\EW` carries no delay, closes all three.
	extra int
}

// newAt is the cell i of the new line. A cell past the end of the new line is
// to be blank; one past the end of the old line holds nothing known (oldAt),
// so a space typed there is written rather than stepped over.
func (s *screenDiff) newAt(i int) rune {
	if i < len(s.cur) {
		return s.cur[i]
	}
	return ' '
}

// oldAt is the cell i of the old line; see newAt.
func (s *screenDiff) oldAt(i int) rune {
	if i < len(s.old) {
		return s.old[i]
	}
	return 0
}

// same says a cell already holds what it should. Past the new end
// a terminal that cannot step right writes over every cell, blank
// or not: under dumb, ^U on `echo ` writes five spaces.
func (s *screenDiff) same(i int) bool {
	if i >= len(s.cur) && !s.m.canMoveRight() {
		return false
	}
	return s.newAt(i) == s.oldAt(i)
}

// scan writes the cells from i up to stop and answers where the
// cursor is and how many cells before stop it left unwritten: a
// single matching cell just before stop is left, so that what
// happens at stop can happen there instead where that is the same.
//
// A run that already holds what it should is stepped over, two cells
// or more of it — measured, `\e[2C` over two under xterm and
// `\E&a14C` under hp2621, though neither is fewer bytes, and a tab
// and the run's last cells under vt52 — and written where it is one.
func (s *screenDiff) scan(w *strings.Builder, i, stop int) (int, int) {
	for i < stop {
		if !s.same(i) {
			w.WriteRune(s.newAt(i))
			i++
			continue
		}
		j := i
		for j < stop && s.same(j) {
			j++
		}
		switch {
		case j-i >= 2:
			s.m.columnAsTheScreenIs(w, s.pc+i, s.pc+j, s.row)
		case j == stop:
			return s.pc + i, j - i
		default:
			w.WriteRune(s.newAt(i))
		}
		i = j
	}
	return s.pc + i, 0
}

// ways lists the ways of drawing the change from its first cell, p.
func (s *screenDiff) ways(p int) []diffWay {
	ways := []diffWay{s.writeCells(p)}
	at, k := s.roomAt(p), len(s.old)-len(s.cur)
	if at >= 0 && k > 0 && s.m.canDelete() {
		ways = append(ways, s.closeRoom(p, at, k))
	}
	if at >= 0 && k < 0 && s.m.insert1 != "" && len(s.old)-at >= 3 {
		// Only in front of three characters or more: measured under
		// tvi912, `X` typed at the start of `ab` writes `Xab`, and at
		// the start of `abc` opens room.
		if ins, ok := s.openRoom(p, at, -k); ok {
			// Opening room is not weighed against writing the cells:
			// measured, `X` typed at the start of `abc` under tvi912 is
			// `\EQXabc\EW`, eight bytes where `Xabc` is four.
			ways = append(ways[:0], ins)
		}
	}
	return ways
}

// writeCells is the way that writes the cells from p.
func (s *screenDiff) writeCells(p int) diffWay {
	m, old, cur, pc := s.m, s.old, s.cur, s.pc
	// What is left of the old line past the new end, up to its last
	// cell that is not blank already — on a terminal that can step
	// right; one that cannot covers all of it.
	end := len(old)
	if m.canMoveRight() {
		for end > len(cur) && old[end-1] == ' ' {
			end--
		}
	}
	end = max(end, len(cur))

	var w strings.Builder
	if el := m.eraseToRowEnd(); pc == 0 && len(cur) == 0 && p == 0 && el != "" {
		// A row with nothing left on it at all is erased rather than
		// covered: measured, ^U with an empty prompt is `\r\e[K`
		// under xterm and `\r\eK` under vt52.
		w.WriteString(el)
		return diffWay{w.String(), pc, 0}
	}
	// The cells written to the end, with the matching runs at the
	// end left as they are.
	last := end
	for last > p && s.same(last-1) {
		last--
	}
	c, left := s.scan(&w, p, last)
	return diffWay{w.String(), c + left, 0}
}

// roomAt is the cell closing or opening room is tried at, or -1.
//
// It is the first cell, from the front, where the rest of the old line lines
// up with the rest of the new once the difference in their lengths is taken
// out — and not a cell whose neighbor already holds what it should, which is
// written instead: measured, Backspace on the X of `Xabc` is `\e[P`, and on
// the X of `Xaab` it is `a` and then `\e[P` one column on.
func (s *screenDiff) roomAt(p int) int {
	old, cur := s.old, s.cur
	k := len(old) - len(cur)
	for x := p; x < len(old) && x < len(cur)+max(0, -k); x++ {
		if s.same(x) {
			continue
		}
		if x+1 < len(cur) && x+1 < len(old) && s.same(x+1) {
			continue
		}
		if k > 0 && string(old[x+k:]) == string(cur[x:]) ||
			k < 0 && x-k <= len(cur) && string(cur[x-k:]) == string(old[x:]) {
			return x
		}
		return -1
	}
	return -1
}

// closeRoom is the way that closes k cells of room at at.
func (s *screenDiff) closeRoom(p, at, k int) diffWay {
	m, old, cur, pc := s.m, s.old, s.cur, s.pc
	var del strings.Builder
	c, left := s.scan(&del, p, at)
	if left == 1 && old[at-1] == old[at-1+k] {
		// The one matching cell left is the same character as the
		// one to go, so it goes instead, where the cursor is.
		c = pc + at - 1
	} else if left == 1 {
		del.WriteRune(s.newAt(at - 1))
		c = pc + at
	}
	var raw string
	before := del.Len()
	if one := m.repeated(m.delete1, k); one != "" && (m.delete == "" || len(one) <= len(m.counted(m.delete, k))) {
		// One step at a time where that is no longer: `\e[P` for
		// one, `\e[3P` for three.
		del.WriteString(one)
		raw = strings.Repeat(m.delete1, k)
	} else {
		m.closeUp(&del, k)
		raw = ParameterizedString(m.delete, []int{k})
	}
	extra := len(raw) - (del.Len() - before)
	m.columnAsTheScreenIs(&del, c, pc+len(cur), s.row)
	del.WriteString(strings.Repeat(" ", k))
	return diffWay{del.String(), pc + len(cur) + k, extra}
}

// openRoom is the way that opens n cells of room at at, where the terminal
// has a way to drop the cells pushed off the end.
func (s *screenDiff) openRoom(p, at, n int) (diffWay, bool) {
	m, cur, pc := s.m, s.cur, s.pc
	drop := m.repeated(m.delete1, n)
	if el := m.eraseToRowEnd(); el != "" && (drop == "" || len(el) < len(drop)) {
		drop = el
	}
	if drop == "" {
		return diffWay{}, false
	}
	var ins strings.Builder
	c, left := s.scan(&ins, p, at)
	from := at
	switch {
	case left == 1 && cur[at-1] == cur[at-1+n]:
		// Opened in front of the one matching cell instead,
		// which comes to the same: `X` before `aa` under
		// tvi912 is `X\EQa`.
		from = at - 1
	case left == 1:
		ins.WriteRune(s.newAt(at - 1))
		c = pc + at
	}
	ins.WriteString(m.repeated(m.insert1, n))
	ins.WriteString(string(cur[from : from+n]))
	m.columnAsTheScreenIs(&ins, c+n, pc+len(cur), s.row)
	ins.WriteString(drop)
	return diffWay{ins.String(), pc + len(cur), 0}, true
}

// cheapest is the way that costs fewest bytes, counting the move back to to.
func (s *screenDiff) cheapest(ways []diffWay, to int) diffWay {
	best, bestCost := 0, -1
	for k, wy := range ways {
		var back strings.Builder
		s.m.columnAsTheScreenIs(&back, wy.col, to, s.row)
		// At a tie the room is closed or opened: measured, wy50
		// closes one character with `\EW` where writing the cells
		// costs the same.
		if c := len(wy.bytes) + wy.extra + back.Len(); bestCost < 0 || c <= bestCost {
			best, bestCost = k, c
		}
	}
	return ways[best]
}
