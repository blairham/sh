// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// The written-arm reading where a choice stands in front of an alternation.
//
// interp/trimarm.go resolves every alternation to one arm, in written order,
// and takes the longest match of the first resolved pattern that matches.
// That is the whole of the rule while the arms are the first choices the
// pattern makes. It is not the rule once a closure stands in front of a
// group, or the group itself repeats, because then the shell that reads the
// written arm decides the closure **before** it reaches the arms.
//
// **What decides is the order the choices are written in.** The match is the
// first one a search finds when it makes each choice left to right — a
// closure longest first, an alternation's arms in written order, a quantified
// group one more repetition before it stops — and nothing pins the end of the
// match. Measured 2026-12-25 on zsh 5.9.3 with `zsh -f`, q=foobazbarqux:
//
//	${q##foo*(baz|qux)}     empty    the `*` is decided first, longest
//	${q##foo*(qux|baz)}     empty    so the arm order cannot move it
//	${q##*(baz|ba)}         rqux     the longest `*` that leaves an arm a match
//	${q/foo*(baz|qux)/X}    X        the substitution reads it the same way
//
// and with `setopt kshglob`, a=abcbcab:
//
//	${a##+(a|ab)}           bcbcab   the first arm, and no second repetition
//	${a##+(a|bc)}           b        a, bc, bc, a: another round before stopping
//	${a##?(a|ab)}           bcbcab   taking the group before leaving it out
//
// bash 5.3.20 with `extglob` and ksh93u+ take the longest match on every one
// of those rows, which is why this is reached only through
// Semantics.LongestMatchTakesTheWrittenArm, as the variant reading is.
//
// The variant reading and this one agree wherever no choice precedes an
// alternation, and the variant reading is the one with the end analyses that
// keep a substitution over a prompt affordable — so this program is built
// only for a pattern where the two can differ (prioCompiler.matters), and
// only from the constructs it can speak for; anything else keeps the variant
// reading.
//
// It runs as a breadth-first simulation with the threads kept in priority
// order, which finds the first match a backtracking search would without the
// backtracking: each position of the subject is visited once, and a thread
// that reaches the end of the pattern cuts every thread of lower priority.

// prioOp is one instruction of a prioProgram.
type prioOp uint8

const (
	// prioLiteral, prioEscape and prioBracket consume one unit matching the
	// instruction's atom.
	prioLiteral prioOp = iota
	prioEscape
	prioBracket
	// prioAny consumes any one unit: a `?`, or one round of a `*`.
	prioAny
	// prioSplit continues at x first and at y second.
	prioSplit
	prioJmp
	prioMatch
)

type prioInst struct {
	op   prioOp
	atom string
	x, y int
}

// prioProgram is a pattern compiled for the priority search.
type prioProgram struct {
	insts []prioInst
}

// prioCompiler builds a prioProgram.
type prioCompiler struct {
	insts []prioInst
	// sawChoice is whether a closure or a repeating group has been compiled
	// yet, in the order the pattern is written.
	sawChoice bool
	// matters is whether an alternation is reached behind a choice, or
	// repeats — the patterns where the variant reading is not this one.
	matters bool
}

// compilePriority compiles pattern for the priority search, or reports that
// there is no need to: the pattern holds a construct the program does not
// speak for, or one where the variant reading already gives this answer.
func compilePriority(pattern string, o patternOpts) (*prioProgram, bool) {
	if o.tilde || o.tildeFold || o.classEscapes || o.period {
		return nil, false
	}
	o.where = nil
	c := &prioCompiler{}
	ok := false
	if o.topGroup {
		if arms, _ := topAlternatives(pattern, o.emptyBracket, o.bareParenIsText); len(arms) > 1 {
			ok = c.alt(arms, o)
		} else {
			ok = c.seq(pattern, o)
		}
	} else {
		ok = c.seq(pattern, o)
	}
	if !ok || !c.matters {
		return nil, false
	}
	c.emit(prioInst{op: prioMatch})
	return &prioProgram{insts: c.insts}, true
}

func (c *prioCompiler) emit(in prioInst) int {
	c.insts = append(c.insts, in)
	return len(c.insts) - 1
}

// alt compiles the arms of an alternation, the first written first.
func (c *prioCompiler) alt(arms []string, o patternOpts) bool {
	if len(arms) > 1 && c.sawChoice {
		c.matters = true
	}
	var jumps []int
	for i, a := range arms {
		last := i == len(arms)-1
		split := -1
		if !last {
			split = c.emit(prioInst{op: prioSplit})
			c.insts[split].x = len(c.insts)
		}
		if !c.seq(a, o) {
			return false
		}
		if !last {
			jumps = append(jumps, c.emit(prioInst{op: prioJmp}))
			c.insts[split].y = len(c.insts)
		}
	}
	for _, j := range jumps {
		c.insts[j].x = len(c.insts)
	}
	return true
}

// repeat compiles body taken between lo and hi times, greedily: another
// repetition is tried before stopping. Only the four bounds a quantifier or
// a closure spells without a count are spoken for.
func (c *prioCompiler) repeat(lo, hi int, body func() bool) bool {
	if lo == 1 && hi == 1 {
		return body()
	}
	c.sawChoice = true
	switch {
	case lo == 0 && hi == 1:
		split := c.emit(prioInst{op: prioSplit})
		c.insts[split].x = len(c.insts)
		if !body() {
			return false
		}
		c.insts[split].y = len(c.insts)
	case lo == 0 && hi == unboundedRepeat:
		split := c.emit(prioInst{op: prioSplit})
		c.insts[split].x = len(c.insts)
		if !body() {
			return false
		}
		c.emit(prioInst{op: prioJmp, x: split})
		c.insts[split].y = len(c.insts)
	case lo == 1 && hi == unboundedRepeat:
		top := len(c.insts)
		if !body() {
			return false
		}
		split := c.emit(prioInst{op: prioSplit, x: top})
		c.insts[split].y = len(c.insts)
	default:
		return false
	}
	return true
}

// group compiles a group and its quantifier.
func (c *prioCompiler) group(body string, quant byte, o patternOpts) bool {
	armOpts := o
	armOpts.noBareGroup = false
	arms := alternatives(body, o.emptyBracket)
	inner := func() bool { return c.alt(arms, armOpts) }
	switch quant {
	case 0, '@':
		return inner()
	case '?':
		return c.repeat(0, 1, inner)
	case '*':
		return c.repeat(0, unboundedRepeat, inner)
	case '+':
		return c.repeat(1, unboundedRepeat, inner)
	}
	return false
}

// seq compiles one branch, reading it in the order matchBranch does and
// refusing what this program does not speak for: an exclusion, a negation,
// a flag group, a count, a numeric range and a negated group.
func (c *prioCompiler) seq(p string, o patternOpts) bool {
	for len(p) > 0 {
		if o.extended {
			if _, _, ok := splitExclusion(p, &o); ok {
				return false
			}
			if p[0] == '^' {
				return false
			}
			if _, _, ok := splitPatternFlags(p, o.emptyBracket); ok {
				return false
			}
			if item, rest, ok := splitClosableItem(p, -1, &o); ok {
				if lo, hi, after, isClosure := closureBounds(rest, &o); isClosure {
					if !c.repeat(lo, hi, func() bool { return c.seq(item, o) }) {
						return false
					}
					p = after
					continue
				}
			}
		}
		if _, ok := splitCountedGroup(p, -1, &o); ok {
			return false
		}
		if body, quant, rest, ok := splitGroup(p, -1, &o); ok {
			if !c.group(body, quant, o) {
				return false
			}
			o.noBareGroup = !o.group && !o.operandParens && !o.armParens
			p = rest
			continue
		}
		if _, _, _, ok := splitNumericRange(p, &o); ok {
			return false
		}
		switch p[0] {
		case '*':
			p = p[1:]
			for len(p) > 0 && p[0] == '*' && !quantifierOpensAGroup(p, o) {
				p = p[1:]
			}
			c.repeat(0, unboundedRepeat, func() bool {
				c.emit(prioInst{op: prioAny})
				return true
			})
		case '?':
			c.emit(prioInst{op: prioAny})
			p = p[1:]
		case '[':
			end, ok := bracketEnd(p, 0, o.emptyBracket)
			if !ok {
				return false
			}
			c.emit(prioInst{op: prioBracket, atom: p[:end+1]})
			p = p[end+1:]
		case '\\':
			if len(p) < 2 || !o.escapeReaches(p[1]) {
				return false
			}
			c.emit(prioInst{op: prioEscape, atom: p[:2]})
			p = p[2:]
		default:
			w := o.unitWidth(p)
			c.emit(prioInst{op: prioLiteral, atom: p[:w]})
			p = p[w:]
		}
	}
	return true
}

// prioVM is the simulation's working memory, made once per search and
// reused at every position a substitution asks about.
type prioVM struct {
	cur, next []int32
	mark      []uint32
	gen       uint32
}

func newPrioVM(n int) *prioVM {
	return &prioVM{cur: make([]int32, 0, n), next: make([]int32, 0, n), mark: make([]uint32, n)}
}

// add puts the thread at pc on list, following splits and jumps in priority
// order. A pc already on the list this step is not added again, which is
// what ends a repetition whose body matched nothing.
func (m *prioVM) add(prog []prioInst, list []int32, pc int) []int32 {
	if m.mark[pc] == m.gen {
		return list
	}
	m.mark[pc] = m.gen
	switch in := &prog[pc]; in.op {
	case prioJmp:
		return m.add(prog, list, in.x)
	case prioSplit:
		list = m.add(prog, list, in.x)
		return m.add(prog, list, in.y)
	}
	return append(list, int32(pc))
}

// step advances the generation that marks a list as built.
func (m *prioVM) step() {
	m.gen++
	if m.gen == 0 {
		clear(m.mark)
		m.gen = 1
	}
}

// end is where the first match found by the priority search, beginning at
// stops[from], ends — searching no further than stops[top].
func (m *prioVM) end(p *prioProgram, value string, stops []int, from, top int, o *patternOpts) (int, bool) {
	prog := p.insts
	best := -1
	m.step()
	cur := m.add(prog, m.cur[:0], 0)
	next := m.next[:0]
	for k := from; ; k++ {
		pos := stops[k]
		m.step()
		next = next[:0]
	threads:
		for _, pc := range cur {
			in := &prog[pc]
			switch in.op {
			case prioMatch:
				// Every thread after this one is of lower priority.
				best = pos
				break threads
			default:
				if k < top && prioUnitMatches(in, value, pos, stops[k+1], o) {
					next = m.add(prog, next, int(pc)+1)
				}
			}
		}
		cur, next = next, cur
		if len(cur) == 0 || k >= top {
			break
		}
	}
	m.cur, m.next = cur[:0], next[:0]
	return best, best >= 0
}

// prioUnitMatches is whether the unit value[at:end] matches in's atom.
func prioUnitMatches(in *prioInst, value string, at, end int, o *patternOpts) bool {
	unit := value[at:end]
	if in.op != prioLiteral && in.op != prioEscape && o.periodHere(value[at:], at) {
		return false
	}
	switch in.op {
	case prioAny:
		return true
	case prioLiteral:
		_, sw, ok := o.eqPatternHere(in.atom, unit)
		return ok && sw == len(unit)
	case prioEscape:
		return len(unit) == 1 && o.eqPatternByte(in.atom[1], unit[0])
	case prioBracket:
		_, ok := matchBracket(in.atom, unit, o)
		return ok
	}
	return false
}
