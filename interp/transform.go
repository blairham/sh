// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/blairham/sh/syntax"
)

// The `${x@Q}` transformation family. One grammar has it — the flag
// syntax.Dialect.ParamTransformations gates the parse — so everything here is
// measured against the shell that answers, and recorded in
// docs/spec/grammar/parameter-expansion.md.

// transformParam applies e.Transform to a single value: a scalar, one array
// element named by its subscript, or the target of an indirection. name is
// the name the value came from, which is not e.Name after `${!x@a}` — the
// attributes reported are the target's, measured.
func (r *Runner) transformParam(e *syntax.ParamExpr, name, value string, set bool) string {
	switch e.Transform {
	case 'Q', 'K', 'k':
		// @K and @k differ from @Q only over a stored array, which
		// transformElems answers; a scalar is the quoted value in all three.
		if !set {
			// Unset is empty, not `''`: there is no value to quote.
			return ""
		}
		return quoteForInput(value)
	case 'E':
		return r.expandDollarSingle(value)
	case 'P':
		return r.promptTransform(e, value)
	case 'A':
		return r.assignmentStatement(r.attributeSource(name), value, set)
	case 'a':
		return r.attributeLettersOfTheCellRead(name)
	case 'L':
		return strings.ToLower(value)
	case 'U':
		return strings.ToUpper(value)
	case 'u':
		return upperFirst(value)
	}
	return ""
}

// transformElems distributes a transformation over a whole array — the
// elements of `${a[@]…}` and `${a[*]…}`, or the positional parameters for
// `${@…}` and `${*…}`. What comes back is the field list before quoting and
// joining, so the two subscript spellings share it: `[@]` keeps the fields
// and `[*]` joins them, exactly as they do with no operator at all.
func (r *Runner) transformElems(e *syntax.ParamExpr, elems []string) []string {
	switch e.Transform {
	case 'K', 'k':
		return r.keysAndValues(e, elems)
	case 'A':
		return r.assignmentWords(r.attributeSource(e.Name), elems)
	case 'a':
		// The attributes belong to the name, so every element answers with
		// the same letters — measured `a a` for a two-element array.
		letters := r.attributeLettersOfTheCellRead(e.Name)
		if len(elems) == 0 && letters != "" && r.cellReadHoldsNoValue(e.Name) {
			// A name declared with no value at all answers once, where an
			// empty list answers with nothing. Measured 2026-12-28 on bash
			// 5.3.20, `-c`, five runs a row, every run identical:
			//
			//	declare -a a;    "${a[@]@a}"  one field, a
			//	declare -a a=(); "${a[@]@a}"  no field
			//	declare -i c;    "${c[@]@a}"  one field, i
			//	export d;        "${d[@]@a}"  one field, x
			//	declare z;       "${z[@]@a}"  no field: no letters to give
			//
			// So whether the name holds a value decides, and not whether it
			// has elements: both of the first two have none (#7982).
			return []string{letters}
		}
		out := make([]string, len(elems))
		for i := range out {
			out[i] = letters
		}
		return out
	}
	out := make([]string, 0, len(elems))
	for _, el := range elems {
		out = append(out, r.transformParam(e, e.Name, el, true))
	}
	return out
}

// promptTransform is @P: the value read as a prompt, which is `\u`, `\w` and
// the rest of the escape table, and then the expansion a prompt goes through
// each time it is drawn.
//
// It is the *whole* prompt transformation and not only the table, measured:
// with `d='$(echo cmd)'`, `${d@P}` is `cmd`, so the expansion really runs; and
// with `c='\u'` and `v='X${c}Y'`, `${v@P}` is `X\uY`, so the `\u` that came
// out of a parameter is not decoded — which is [PromptStyle.ExpandBeforeEscapes]
// being false for this dialect, the same order a drawn prompt uses. Both
// passes and their order are [RenderPromptValue], which the prompt drawer and
// `PS4` call too: this is the third reader of one rule, and writing the order
// out a third time is how the three would drift.
//
// The resolver is the script's rather than a drawer's, which is the same
// split `${(%)…}` is on the other side of — the two are one shell's spelling
// and another's of the same question. So an escape naming a fact a Runner has
// not got is refused by name rather than drawn as a plausible zero: `\!` is
// the history number, `\#` is how many commands this session has run, `\l`
// is the terminal's name, and a script has no session to ask. bash answers `1`
// and `1` for the first two in a non-interactive shell, which is a value it
// has because its prompt machinery is present whether or not a prompt is ever
// drawn; the choice here is to keep one promise across both spellings rather
// than to make `@P` the one place that invents a session fact (#1912).
//
// An unset name is the empty string at status 0 — measured — which falls out
// of the empty value having no escape in it rather than being a case here.
func (r *Runner) promptTransform(e *syntax.ParamExpr, value string) string {
	out, code, ok := RenderPromptValue(r.promptStyle, r, value, r.promptField, r.promptQuantity)
	if !ok {
		// Named as the script wrote it. e.Src is the flag route's spelling
		// and is empty here, so the construct is rebuilt from the parts the
		// node has.
		r.refusePromptEscape(e.Name+"@"+string(e.Transform), code)
		return ""
	}
	return out
}

// quoteForInput is @Q: the value spelled so that reading it back as input
// yields the value. Two spellings, picked by content — single quotes while
// every character is printable, an embedded quote closing the run and coming
// back backslashed, and `$'…'` once anything needs an escape. Measured:
// `a b'c` becomes `'a b'` + `\'` + `'c'`, `has\backslash` stays
// single-quoted, and a tab switches the whole value.
func quoteForInput(v string) string {
	if needsDollarQuoting(v) {
		return dollarQuotedForInput(v)
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// needsDollarQuoting reports whether the value holds anything single quotes
// cannot carry readably: a control character, or a byte that is not
// character-shaped at all. Printable multibyte text does not count — `café`
// stays as written, measured.
func needsDollarQuoting(v string) bool {
	for i := 0; i < len(v); {
		c, size := utf8.DecodeRuneInString(v[i:])
		if (c == utf8.RuneError && size == 1) || unicode.IsControl(c) {
			return true
		}
		i += size
	}
	return false
}

// dollarQuotedForInput spells a value as `$'…'` the way @Q does — a richer
// set than the listings' dollarQuoted, which never meets most of these. The
// escapes measured: `\a \b \t \n \v \f \r` by name, ESC as `\E`, the quote
// and the backslash escaped, `"` kept plain, and anything else unprintable as
// three-digit octal per *byte* — DEL is `\177` and U+0085 is `\302\205`.
func dollarQuotedForInput(v string) string {
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(v); {
		switch c := v[i]; c {
		case '\a':
			b.WriteString(`\a`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\v':
			b.WriteString(`\v`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		case 0x1b:
			b.WriteString(`\E`)
		case '\'':
			b.WriteString(`\'`)
		case '\\':
			b.WriteString(`\\`)
		default:
			c2, size := utf8.DecodeRuneInString(v[i:])
			if (c2 == utf8.RuneError && size == 1) || unicode.IsControl(c2) {
				for j := range size {
					b.WriteString(octalByte(v[i+j]))
				}
			} else {
				b.WriteString(v[i : i+size])
			}
			i += size
			continue
		}
		i++
	}
	b.WriteByte('\'')
	return b.String()
}

// octalByte is one byte as `\NNN`, always three digits — measured `\001`.
func octalByte(c byte) string {
	return string([]byte{'\\', '0' + (c>>6)&7, '0' + (c>>3)&7, '0' + c&7})
}

// doubleQuotedForInput is how @K and @A spell an element's value: the
// listings' doubleQuoted — backslash, backquote, dollar and the quote
// escaped — until a control character forces the `$'…'` spelling, exactly as
// @Q switches. Measured: `0 "t w"`, `0 "say \"hi\""`, `0 $'tab\there'`.
func doubleQuotedForInput(v string) string {
	if needsDollarQuoting(v) {
		return dollarQuotedForInput(v)
	}
	return doubleQuoted(v)
}

// attributeLettersOfTheCellRead is @a's letters for the cell the read lands
// on: through a reference that resolves outward that is the shell's own, so
// `x=(ab 78); g(){ declare -n x=y y=x; echo "${x@a}"; }; g` says `a` in bash
// 5.3.20 and `declare -A x` then `A`, where here the call's reference
// answered with nothing (#7975).
func (r *Runner) attributeLettersOfTheCellRead(name string) string {
	defer r.liftWhereOutward(name)()
	return r.attributeLetters(r.attributeSource(name))
}

// attributeSource is the name whose cell the transformations that describe a
// name — @a, @A, @K and @k — describe: the target a reference is aimed at,
// and the name itself where it is no reference, is aimed at nothing, or is
// in a cycle. The reference's own cell never answers. Measured 2026-12-28 on
// bash 5.3.20, `-c`, five runs a row, every run identical:
//
//	export y=1; declare -n x=y;  ${x@a}       x
//	declare -i y=3; declare -n x=y;  ${x@A}   declare -i y='3'
//	y=(1 2); declare -n x=y;  ${x[@]@A}       declare -a y=([0]="1" [1]="2")
//	export x=e; h(){ declare -n x=y; ${x@a}; }  empty: y is unset, and the
//	                                          local x is `-nx`
//
// where this read the reference's own cell — nothing at the shell's level,
// and the export letter a local reference inherits in a function (#7982).
// The walk is namerefWalk's, which warns about nothing: the read that warns
// has already happened by the time a transformation is applied.
func (r *Runner) attributeSource(name string) string {
	if target, cycle, aimed := r.namerefWalk(name); aimed && !cycle {
		return target
	}
	return name
}

// cellReadHoldsNoValue reports whether the cell a read of name lands on holds
// no value at all: a list a declaration made and nothing has written to, or a
// name that is no list and whose scalar is unset. An emptied list holds a
// value — the empty one. Asked of the same cell attributeLettersOfTheCellRead
// answers for.
func (r *Runner) cellReadHoldsNoValue(name string) bool {
	defer r.liftWhereOutward(name)()
	name = r.attributeSource(name)
	if r.attrHas(name, attrDeclaredOnlyCompound) {
		return true
	}
	if r.nameIsAList(name) {
		return false
	}
	_, set := r.getVar(name)
	return !set
}

// attributeLetters is @a: one letter per attribute the name carries, in the
// order the letters were measured to arrive — `ar`, `Ai`, `ix`, `irx`. A name
// with none, and a parameter that is not a name at all, answer empty.
//
// A list a local declaration made with nothing in it is hidden and still
// declared a list, which is how a call's `local -a q` is kept, so its letter
// is given: `f(){ local -a q; echo "${q@a}"; }` is `a` in bash 5.3.20, and
// `local -A t` is `A`, measured 2026-12-28, where this answered nothing
// (#7982).
func (r *Runner) attributeLetters(name string) string {
	var b strings.Builder
	listed := !r.attrHas(name, attrRemoved) || r.attrHas(name, attrDeclaredOnlyCompound)
	if _, ok := r.arraysLookup(name); ok && listed {
		b.WriteByte('a')
	}
	if ok := r.assocDeclared(name); ok && listed {
		b.WriteByte('A')
	}
	if r.attrHas(name, attrInteger) {
		b.WriteByte('i')
	}
	if r.attrHas(name, attrReadonly) {
		b.WriteByte('r')
	}
	if r.exportedAt(name) {
		b.WriteByte('x')
	}
	return b.String()
}

// assignmentStatement is @A for a scalar view: the statement that would
// reproduce the name and its value. Measured shapes: `x='a b'` bare,
// `declare -irx v='1'` once any attribute needs declaring, `declare -A h`
// when the scalar view holds no value, and empty when there is neither a
// value nor an attribute — or no name to assign to at all, which is what a
// positional parameter is: `${1@A}` is empty.
func (r *Runner) assignmentStatement(name, value string, set bool) string {
	if !isNameLike(name) {
		return ""
	}
	attrs := r.attributeLetters(name)
	if attrs == "" && !set {
		return ""
	}
	var b strings.Builder
	if attrs != "" {
		b.WriteString("declare -")
		b.WriteString(attrs)
		b.WriteByte(' ')
	}
	b.WriteString(name)
	if set {
		b.WriteByte('=')
		b.WriteString(quoteForInput(value))
	}
	return b.String()
}

// listedTransformKey spells a key inside the `@A` and `@K` listings, which is
// the same spelling the clustered declaration listing uses.
//
// The same helper rather than a second one beside it: `@A` is documented as
// the assignment that would reproduce the name, so a key it writes bare where
// `declare -p` quotes it is not that assignment — `${a[@]@A}` with a key of
// `"` produced `(["]="v" )`, which cannot be read back at all. Both routes
// printed the key raw before this (#2298).
//
// An indexed array's keys are its subscripts, which are digits and bare under
// any rule; the flag keeps the two cases visible rather than resting on that.
func (r *Runner) listedTransformKey(k string, assoc bool) string {
	if !assoc {
		return k
	}
	return r.clusteredKey(k)
}

// assignmentWords is @A over a whole array: the *words* of the statement that
// would reproduce it — `declare` `-a` `a=([0]="1" [1]="x y")`, measured as
// three fields. The positional parameters have no name and come back as a
// `set --` command, one word per parameter, and nothing at all when there
// are none. A scalar read as `${x[@]}` answers as the subscript-less form
// does, over the value its one-element view holds.
func (r *Runner) assignmentWords(name string, elems []string) []string {
	if name == "@" || name == "*" {
		if len(elems) == 0 {
			return nil
		}
		out := []string{"set", "--"}
		for _, el := range elems {
			out = append(out, quoteForInput(el))
		}
		return out
	}
	if len(elems) == 0 && r.attrHas(name, attrDeclaredOnlyCompound) {
		// A list a declaration made and nothing has written to is written
		// as the declaration alone, still three words: `declare -A h;
		// "${h[@]@A}"` is `declare` `-A` `h` in bash 5.3.20, and so is a
		// call's `local -A h`, where `declare -A h=()` ends in `h=()`.
		// Measured 2026-12-28, five runs a row, every run identical (#7982).
		if letters := r.attributeLetters(name); letters != "" {
			return []string{"declare", "-" + letters, name}
		}
	}
	keys, vals, assoc, stored := r.arrayPairs(name)
	if !stored {
		value, set := "", false
		if len(elems) > 0 {
			value, set = elems[0], true
		}
		st := r.assignmentStatement(name, value, set)
		if st == "" {
			return nil
		}
		return []string{st}
	}
	var b strings.Builder
	b.WriteString(name)
	b.WriteString("=(")
	for i, k := range keys {
		if i > 0 && !assoc {
			b.WriteByte(' ')
		}
		b.WriteString("[")
		b.WriteString(r.listedTransformKey(k, assoc))
		b.WriteString("]=")
		b.WriteString(doubleQuotedForInput(vals[i]))
		if assoc {
			// The associative list carries a space after every pair rather
			// than between pairs, measured: `h=([k]="v 1" )`.
			b.WriteByte(' ')
		}
	}
	b.WriteString(")")
	return []string{"declare", "-" + r.attributeLetters(name), b.String()}
}

// keysAndValues is @K and @k over a whole array. A stored array answers with
// its pairs — @k as separate words, key then value, and @K as one word with
// the values double-quoted. Anything else — a scalar read as `${x[@]}`, the
// positional parameters — answers exactly as @Q does: quoted values and no
// keys at all, measured.
func (r *Runner) keysAndValues(e *syntax.ParamExpr, elems []string) []string {
	keys, vals, assoc, stored := r.arrayPairs(r.attributeSource(e.Name))
	if !stored {
		out := make([]string, 0, len(elems))
		for _, el := range elems {
			out = append(out, quoteForInput(el))
		}
		return out
	}
	if e.Transform == 'k' {
		out := make([]string, 0, 2*len(keys))
		for i, k := range keys {
			out = append(out, k, vals[i])
		}
		return out
	}
	var b strings.Builder
	for i, k := range keys {
		if i > 0 && !assoc {
			b.WriteByte(' ')
		}
		b.WriteString(r.listedTransformKey(k, assoc))
		b.WriteByte(' ')
		b.WriteString(doubleQuotedForInput(vals[i]))
		if assoc {
			// The same trailing-space quirk the @A list has, measured:
			// `k "v 1" ` for one pair.
			b.WriteByte(' ')
		}
	}
	return []string{b.String()}
}

// arrayPairs is the keys and values of a stored array, in the order this
// implementation keeps everywhere: subscript order for an indexed array, the
// keys sorted for an associative one — the shells promise no order there.
func (r *Runner) arrayPairs(name string) (keys, vals []string, assoc, stored bool) {
	if a, ok := r.assocFor(name); ok && !r.attrHas(name, attrRemoved) {
		ks := a.keys()
		vs := make([]string, len(ks))
		for i, k := range ks {
			vs[i] = a[k].scalar()
		}
		return ks, vs, true, true
	}
	if a, ok := r.arraysLookup(name); ok && !r.attrHas(name, attrRemoved) {
		base := r.arrayBase()
		ks := make([]string, 0, a.Len())
		vs := make([]string, 0, a.Len())
		for _, k := range r.arrayKeys(a) {
			// Positions are stored from zero and subscripts are written from
			// wherever the dialect counts, the same edge subscriptsOf walks.
			ks = append(ks, itoa(k+base))
			vs = append(vs, a.Get(k).scalar())
		}
		return ks, vs, false, true
	}
	return nil, nil, false, false
}

// upperFirst is @u: the first character upper-cased, the rest untouched —
// `abC dEf` → `AbC dEf`, measured.
func upperFirst(v string) string {
	if v == "" {
		return v
	}
	c, size := utf8.DecodeRuneInString(v)
	return string(unicode.ToUpper(c)) + v[size:]
}
