// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"cmp"
	"slices"
	"strings"

	"github.com/blairham/sh/syntax"
)

// A declaration inside a compound body traces like the same declaration at
// command position, with every operand name moved into the compound's
// namespace: each operand's assignment on a line of its own, in the order the
// operands were written, and then the declaration's own line over the names.
//
// Measured 2026-12-28 from script files and `-c` alike under `env -i
// PATH=/usr/bin:/bin LC_ALL=C`, five runs each, AT&T ksh93u+ 2012-08-01
// (`/bin/ksh`), each row under `set -x`:
//
//	                                        ksh93u+                                  ours, before
//	typeset c=(typeset -i n=1+1)            `+ c.n=1+1` `+ typeset -i c.n`           neither
//	typeset c=(typeset -i n=1+1 m=2)        `+ c.n=1+1` `+ c.m=2` `+ typeset -i c.n c.m`  neither
//	typeset c=(a=1; typeset -i n=2; b=3)    `+ c.a=1` `+ c.n=2` `+ typeset -i c.n` `+ c.b=3`  the member lines alone
//	typeset c=(typeset -i n)                `+ typeset -i c.n`                       nothing
//	typeset c=(typeset -a arr=(1 2) x=1)    `+ c.arr=( 1 2 )` `+ c.x=1` `+ typeset -a c.arr c.x`  `+ c.arr=( 1 2 )`
//	typeset c=(typeset -A m=([a]=1 [b]=2))  `+ c.m[a]=1` `+ c.m[b]=2` `+ typeset -A c.m`  the elements alone
//	typeset c=(integer n=5)                 `+ c.n=5` `+ typeset -li c.n`            neither
//	typeset c=(float f=1)                   `+ c.f=1` `+ typeset -lE c.f`            neither
//	typeset c=(readonly n=1)                `+ c.n=1` `+ readonly c.n`               neither
//	typeset c=(d=(typeset -i n=1))          `+ c.d.n=1` `+ typeset -i c.d.n`         neither
//	typeset c=(typeset -i n=$(echo 4))      `+ echo 4` `+ c.n=4` `+ typeset -i c.n`  `+ echo 4`
//	c=(typeset -i n=1+1)                    `+ c.n=1+1` `+ typeset -i c.n`           nothing
//
// each followed by the outer command's own line where there is one. So **the
// item decides**: it is a declaration command like any other and traces as
// one, its letters as the item wrote them and its command word as the shell
// spells it — `typeset -li` for `integer`, which is the line `integer n=5`
// writes at command position too. The body's bare assignments were already
// traced as members (see Runner.assignCompoundMember); a declaration item was
// the one shape that wrote nothing.
//
// An array operand's elements are expanded here, ahead of the declaration,
// so its line stands in written order among the scalar ones, and the store
// behind the utility takes what was expanded rather than expanding the list a
// second time — the split interp/arrayoperandorder.go makes for an operand at
// command position. Untraced, the item runs as it always did.
//
// The construct is one column's, so this is a fact and not an axis: the
// dialect that writes a declaration's operands on lines of their own
// (TraceOperandSplitBefore) is the one with a compound.

// bodyOperand is one operand of a body item's declaration where it was
// written: a word of the command line, or an array operand.
type bodyOperand struct {
	at   int32
	word string
	lit  *syntax.Assign
}

// traceABodyDeclaration writes a body item's declaration as the trace has it,
// and hands back the array operands it expanded on the way, for the store.
// held is the declaration's own line where it waits for a nested compound's
// members, which are written as that compound is stored. ok is false where an
// element list failed, which ends the item.
func (r *Runner) traceABodyDeclaration(
	prefix string,
	item *syntax.SimpleCmd,
	argv []string,
) (expanded map[*syntax.Assign]*expandedAssign, held string, ok bool) {
	if !r.tracing() {
		return nil, "", true
	}
	d := r.diag()
	if d.TraceDeclarationOperand != TraceOperandSplitBefore ||
		d.TraceDeclarationArrayOperand != TraceOperandSplitBefore {
		return nil, "", true
	}
	holds := false
	ops := bodyOperandsInWrittenOrder(item, argv)
	table := tableLetterAmongTheOptions(argv)
	line := bodyDeclarationHead(item.Args[0].Literal())
	for _, op := range ops {
		word := op.word
		switch {
		case op.lit != nil && op.lit.Members != nil:
			// A nested compound writes its members as it is stored, behind
			// the utility, so the declaration's line waits for it.
			holds = true
			word = prefix + strings.TrimPrefix(op.lit.Name, memberSep)
		case op.lit != nil:
			e, ok := r.expandABodyItemsLiteral(prefix, op.lit, table)
			if !ok {
				return nil, "", false
			}
			if expanded == nil {
				expanded = map[*syntax.Assign]*expandedAssign{}
			}
			expanded[op.lit] = e
			r.writeArrayOperandLines(arrayOperand{assign: e.assign, expanded: e}, table, d)
			word = e.assign.Name
		case strings.HasPrefix(word, "-"), strings.HasPrefix(word, "+"):
		default:
			if assigned, ok := r.traceAssignmentOperand(word, d); ok {
				r.awaitTraceTurn()
				r.traceLine(assigned, d)
				r.releaseTraceTurn()
			}
			word = traceOperandCommandWord(word)
		}
		line += " " + r.traceQuote(word, d.TraceQuoting, d.TraceMetacharacters)
	}
	if holds {
		return expanded, line, true
	}
	r.writeABodyDeclarationLine(line)
	return expanded, "", true
}

// writeABodyDeclarationLine writes a body item's declaration line.
func (r *Runner) writeABodyDeclarationLine(line string) {
	r.awaitTraceTurn()
	r.traceLine(line, r.diag())
	r.releaseTraceTurn()
}

// bodyOperandsInWrittenOrder pairs a body item's words with the line
// compoundDeclarationArgv built from them — the command word and any letters
// it maps to first, one word per written word, and the array operands' names
// last — and sorts them back into the order they were written.
func bodyOperandsInWrittenOrder(item *syntax.SimpleCmd, argv []string) []bodyOperand {
	ops := make([]bodyOperand, 0, len(item.Args)+len(item.Assigns))
	lits := 0
	for _, m := range item.Assigns {
		if m.Operand {
			ops = append(ops, bodyOperand{at: m.Pos().Offset, lit: m})
			lits++
		}
	}
	words := argv[len(argv)-lits-(len(item.Args)-1) : len(argv)-lits]
	for i, w := range item.Args[1:] {
		ops = append(ops, bodyOperand{at: w.Pos().Offset, word: words[i]})
	}
	slices.SortStableFunc(ops, func(a, b bodyOperand) int { return cmp.Compare(a.at, b.at) })
	return ops
}

// bodyDeclarationHead is a body item's command word as the trace spells it:
// the declaration commands that are `typeset` under another name are written
// as that with their letters, as they are at command position.
func bodyDeclarationHead(word string) string {
	switch word {
	case "integer":
		return "typeset -li"
	case "float":
		return "typeset -lE"
	case "compound":
		return "typeset -C"
	case "nameref":
		return "typeset -n"
	case "export", "readonly":
		return word
	}
	return "typeset"
}

// expandABodyItemsLiteral expands one array operand of a body item under its
// name in the compound's namespace, as an operand at command position is
// expanded ahead of its line.
func (r *Runner) expandABodyItemsLiteral(prefix string, m *syntax.Assign, table bool) (*expandedAssign, bool) {
	cp := *m
	cp.Name = prefix + strings.TrimPrefix(m.Name, memberSep)
	cp.Operand = false
	e := &expandedAssign{assign: &cp, elemsAreOperands: true}
	if len(cp.Elems) > 0 {
		parsed, ok := r.literalElems(cp.Elems,
			r.literalReadsSubscripts(cp.Name, cp.Elems, cp.Append),
			r.bareLiteralElementIsOneValue(cp.Name, cp.Elems, table))
		if !ok {
			return nil, false
		}
		e.elems = parsed
	}
	e.elemsSet = true
	return e, true
}
