// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strings"

// `typeset -m` and `typeset +m`, where the operands are *patterns* rather
// than names.
//
// Two shells have the letter and read it as two unrelated commands, which is
// what makes it an axis rather than a letter one dialect has:
// Semantics.DeclareMatchingLetter, below, and interp/declaremove.go for the
// other reading.
//
// zsh's `typeset` and `declare` take it and its `local`, `export`,
// `readonly`, `integer` and `float` do not — measured a letter at a time, and
// each of the five says `bad option: -m` back. bash refuses `-m` under both
// spellings. ksh93's `m` *moves* a parameter — `typeset -m new=old` — and its
// operands are names rather than patterns. See Semantics.DeclareOptions for
// which dialect spells the letter at all.
//
// What makes it worth its own file is that the letter decides nothing on its
// own. Every other letter on the line decides what matching *means*, and the
// four readings are genuinely four commands:
//
//	typeset -m 'p*'      each match's value      — a listing
//	typeset +m 'p*'      each match's attributes and name — a second listing
//	typeset -mx 'p*'     export every match      — a declaration
//	typeset +mx 'p*'     the exported matches, named — a third listing
//
// The sign that decides is the *letter's* and not the word's: `typeset -m +x`
// takes the export attribute off the matches where `typeset +mx` prints them,
// so a reading that asked which sign the last option word carried would have
// swapped the two. That is what declareFlags.added records.
//
// Measured 2026-09-10 against zsh 5.9.2 with a scrubbed environment and no
// startup files. `compdump` is why it exists: its `typeset +fm '_*'` is how
// the completion system collects the function names it is about to write, and
// refusing the letter left every interactive startup without a dump.
//
// **Order.** A pattern's matches are written in this engine's sorted order,
// for both signs. zsh sorts them under `+m` and writes them in its parameter
// table's *hash* order under `-m` — an order no script can predict and this
// engine has no way to reproduce, since it is a property of that shell's
// table rather than of the language. Sorted for both is the deterministic
// reading, and it agrees with zsh wherever a pattern matches one name, which
// is what a script that writes a name as its own pattern is doing.

// DeclareMatchingLetterPolicy is what the letter means to a dialect that has
// it. The two readings share no operand grammar, no status and no output, so
// there is nothing here to fall back on and the unanswered value is refused
// by name the way every other unanswered axis is.
type DeclareMatchingLetterPolicy int

const (
	// DeclareMatchingLetterUnspecified is no answer. bash and dash hold it
	// and never reach it: neither spells the letter, so DeclareOptions
	// refuses the word before the meaning is asked for.
	DeclareMatchingLetterUnspecified DeclareMatchingLetterPolicy = iota
	// DeclareMatchingLetterSelects is zsh's: the operands are *patterns*,
	// and every other letter on the line decides what a match is then used
	// for. The four readings are in this file.
	DeclareMatchingLetterSelects
	// DeclareMatchingLetterMoves is ksh93's: each operand is `new=old` and
	// the parameter named by `old` is moved to `new`, value and array kind
	// and all, leaving `old` unset. See interp/declaremove.go.
	DeclareMatchingLetterMoves
)

func (p DeclareMatchingLetterPolicy) String() string {
	switch p {
	case DeclareMatchingLetterSelects:
		return "selects by pattern"
	case DeclareMatchingLetterMoves:
		return "moves a parameter"
	}
	return "unspecified"
}

// declareMatching is `typeset -m` with at least one pattern. See the file
// comment for why the letters around it are the whole question.
//
// An operand this engine cannot read as a pattern is refused before any of
// the arms below sees it, rather than inside matchedNames, for two reasons:
// the `-p` assigning arm walks the operands twice and would complain twice,
// and the refusal has to reach the arm that never asks matchedNames anything
// — `typeset -fm '['` goes to the function table. Every *other* operand on
// the line is still answered, measured: `typeset -m 'zq*' '[' 'zr*'` writes
// both parameters and the complaint, at 1.
func (r *Runner) declareMatching(name string, patterns []string, f declareFlags) int {
	kept := make([]string, 0, len(patterns))
	for _, operand := range patterns {
		pattern, _, _ := strings.Cut(operand, "=")
		if r.refusedSelectionPattern(pattern) {
			continue
		}
		kept = append(kept, operand)
	}
	if len(kept) == 0 {
		// Nothing left to select with. Returning here rather than falling
		// through matters: an arm handed no patterns at all lists the whole
		// table, which is the opposite of what a refused line should write.
		return 1
	}
	code := r.declareMatchingKept(name, kept, f)
	if len(kept) != len(patterns) && code == 0 {
		return 1
	}
	return code
}

// declareMatchingKept is declareMatching over the operands that survived the
// pattern check above.
func (r *Runner) declareMatchingKept(name string, patterns []string, f declareFlags) int {
	switch {
	case f.function || f.funcNames:
		// The function table rather than the parameters, and the sign of the
		// `f` letter picks the shape: `-f` writes bodies and `+f` writes
		// names. The same walk `functions -m` makes, and deliberately the
		// same code — a second one here is how the two would come to
		// disagree about a name defined twice or a pattern matching none.
		return r.functionsMatching(patterns, f.functionOff)
	case f.print && !anyAssignment(patterns):
		// `-p` outranks the *listings* wherever it is written, so the
		// matches come back in the `-p` form and the `m` decides only which
		// names are in it. Measured: `typeset -pm 'p*'` and `typeset +pm
		// 'p*'` both write `typeset p=1`.
		//
		// An attribute letter alongside is accepted and decides nothing,
		// which is the stance `typeset -p` already takes without the `m`:
		// the shell being modeled uses such a letter to *filter* the full
		// listing, and that filter is not built. See declareNames.
		return r.declarePrintMatches(r.matchedNames(patterns))
	case withoutMatching(&f) == declareFlags{} && !anyAssignment(patterns):
		// Nothing but the letter itself and nothing to assign, so this is
		// the listing it names. An assignment takes it out of this branch
		// however the letter was signed: `typeset -m 'p*'=9` sets every
		// match to 9 and `typeset +m 'p*'=9` does the same, which is
		// measured and is the one place the plus sign decides nothing.
		return r.matchedListing(patterns, f.matchNames)
	case !f.added && f.attributeLetterWritten():
		// Every letter on the line was written with a plus, so none of them
		// is a declaration and all of them are a *filter*: the matching
		// names carrying those attributes, named and not valued.
		//
		// The arm asks only what the *line* says, so that a dialect which
		// has not answered how two letters combine is consulted here and not
		// in front of the arms above — a `-fm` or a `-pm` is neither this
		// listing nor a line that needs the answer.
		keep, answered := r.attributeFilter(f)
		if !answered {
			return r.status
		}
		return r.matchedNameListing(patterns, keep)
	}
	// Whatever the letters ask for, applied to the parameters that already
	// exist. A pattern creates nothing: `typeset -mx 'nosuch*'` is a silent
	// 0 with no name behind it.
	//
	// Applied to them *where they are*, even in a function: a match is an
	// existing parameter, so the line reaches it the way `-g` would rather
	// than making a local of it — unless `+g` was written, which asks for
	// exactly that. Measured 2026-10-01 against zsh 5.9.2, with a global
	// x=1 and the line in a function:
	//
	//	typeset -h -m 'x*'      x stays 1, and stays global
	//	typeset -i -m 'x*'      x is integer 1, global
	//	typeset -h +g -m 'x*'   x is a new empty local; the global is 1 after
	//	typeset -i +g -m 'x*'   x is a new integer local 0
	f.matching, f.matchNames = false, false
	if !f.globalOff {
		f.global = true
	}
	operands := r.matchedOperands(patterns, f.globalOff)
	if len(operands) == 0 {
		return 0
	}
	if f.print {
		// An assignment is the command and `-p` is only the shape of the
		// answer: measured, `typeset -pm 'q*'=9` sets every match to 9 and
		// *then* lists them, where the same line without the `m` assigns
		// nothing at all. Reading `-p` first sent `q*=9` to the listing as
		// though it were a name, which matched nothing — and a listing
		// asked for no names writes the whole table, so one operand wrote
		// the entire parameter table out and assigned nothing.
		f.print = false
		if code := r.declareNames(name, operands, f); code != 0 {
			return code
		}
		return r.declarePrintMatches(r.matchedNames(patternHalves(patterns)))
	}
	return r.declareNames(name, operands, f)
}

// declarePrintMatches is the `-p` form of the names a pattern picked out, and
// writes nothing when it picked out none.
//
// It owns that because declarePrint reads an empty list as "no names were
// written", which is the whole table: `typeset -p -m 'zzq*'` wrote every
// parameter there was, where zsh 5.9.2 writes nothing at 0 — measured
// 2026-10-15 under `env -i PATH=/usr/bin:/bin` and `-f`, alike for a pattern
// no name matches and for `'.zsh.*'`, whose matches a listing never shows
// (#6449). A pattern that matched nothing named no parameter, which is not
// the same as naming none.
func (r *Runner) declarePrintMatches(names []string) int {
	if len(names) == 0 {
		return 0
	}
	return r.declarePrint(names)
}

// patternHalves is each operand with any `=value` cut away, so that the names
// an assigning line touched can be looked up again once it has run.
func patternHalves(operands []string) []string {
	out := make([]string, 0, len(operands))
	for _, operand := range operands {
		pattern, _, _ := strings.Cut(operand, "=")
		out = append(out, pattern)
	}
	return out
}

// withoutMatching is one declaration's letters with the matching letter and
// the signs it carries taken out, so that "nothing else was written" can be
// asked as one comparison rather than as a list of fields that a new
// attribute would silently fall off the end of.
func withoutMatching(of *declareFlags) declareFlags {
	f := *of
	f.matching, f.matchNames, f.remove, f.added = false, false, false, false
	// And the record of a sign written *alone*, which is the same fact as
	// `remove` read one way further: it says what the word was, not what a
	// name carries. See declareFlags.plusAlone.
	f.plusAlone, f.minusAlone = false, false
	// And the inheritance letter, which is not something a *name* carries:
	// it says where the binding this declaration makes starts from, and it
	// leaves no attribute behind for a listing to filter on or for a bare
	// record to be suppressed by. Measured 2026-09-17 on bash 5.3.20 —
	// `declare -I` with no operands writes the whole variable table exactly
	// as the bare word does, and `f(){ local -I zz; declare -p zz; }` over an
	// unset `zz` writes `declare -- zz`, which is the bare record a line that
	// had named an attribute would not have made. See localinherit.go.
	f.inherit = false
	// The record of which letters were written goes with them: it is a seam's
	// input rather than a thing the line asked for, and leaving it in would
	// make every lettered line look like one that said something more. See
	// declareFlags.letters.
	f.letters, f.letterSigns, f.wordSigns = "", "", ""
	return f
}

// DeclarationFilterForm is how the attribute letters of a listing with no
// names combine when more than one is written — `declare -ir`, `typeset -ax`.
//
// One letter is not enough to pin it: the three shells agree about `-x`
// alone and give three different answers to two letters together, so this is
// a form rather than a flag. Measured 2026-09-10 with a scrubbed environment
// and no startup files, over a table holding an array, an integer array, a
// readonly array, an association, an integer, a readonly, an export and a
// readonly export.
type DeclarationFilterForm int

const (
	// DeclarationFilterUnspecified is no answer. One letter still lists,
	// because all three readings agree there; two letters together are
	// refused like any other unanswered axis.
	DeclarationFilterUnspecified DeclarationFilterForm = iota
	// DeclarationFilterAnyLetter lists a name carrying *any* of the letters'
	// attributes: zsh. `typeset -ax` there writes every array and every
	// exported name, and `typeset +xr` every exported name and every
	// read-only one.
	//
	// zsh's own *kind* letters are mutually exclusive — it refuses
	// `typeset -ai x=(1 2)` as an inconsistent type — and two of them
	// written together select one rather than both, by a precedence of its
	// own: `typeset -ai` and `typeset -ia` alike write the integers and no
	// array, `typeset -aA` and `typeset -Aa` alike write the associations.
	// That is deliberately not modeled. It is a fact about a type system
	// this engine does not share — here an array *can* be an integer array —
	// and the reading below writes both kinds, which is a superset of what
	// zsh writes for a line zsh cannot even declare.
	DeclarationFilterAnyLetter
	// DeclarationFilterEveryLetter lists a name carrying *all* of them:
	// ksh93, where `typeset -xi` and `typeset +xi` both write the one name
	// that is exported and an integer, and `typeset -ir` writes nothing at
	// all. Its kind letters never reach this reading — `typeset -ax` there
	// is refused outright as an invalid variable name.
	DeclarationFilterEveryLetter
	// DeclarationFilterKindNarrowsAny is bash's, and it is neither of the
	// other two: the kind letters `-a` and `-A` *narrow* and the rest join.
	// A name must be every kind that was written and carry any one of the
	// remaining attributes.
	//
	// Measured from the same table: `declare -ir` writes the integers and
	// the read-only names alike — a join — while `declare -ai` writes only
	// the array that is also an integer and `declare -ax` only the array
	// that is also exported. `declare -aA` writes nothing, since no name is
	// both kinds, and the letters' order decides nothing: `-xa` and `-ax`
	// agree.
	DeclarationFilterKindNarrowsAny
)

func (f DeclarationFilterForm) String() string {
	switch f {
	case DeclarationFilterAnyLetter:
		return "DeclarationFilterAnyLetter"
	case DeclarationFilterEveryLetter:
		return "DeclarationFilterEveryLetter"
	case DeclarationFilterKindNarrowsAny:
		return "DeclarationFilterKindNarrowsAny"
	}
	return "DeclarationFilterUnspecified"
}

// attributeLetterWritten reports whether any letter this filter reads was
// written at all. Purely a question about the line, so it is the one a switch
// arm can ask before the dialect is consulted — see declareMatching.
func (f *declareFlags) attributeLetterWritten() bool {
	return f.integer || f.float || f.readonly || f.export || f.array ||
		f.assoc || f.lower || f.upper || f.unique || f.hidden ||
		f.traced || f.nameref || f.tie
}

// attributeFilter is the test the attribute letters make of a declaration, or
// nil where no such letter was written. It is the `+mx` reading — the
// matching names that are exported — and the `declare -x` one, which selects
// the same names and writes their values; the two share it so that a letter
// added to one is read by both.
//
// `-g` is deliberately absent: it says where a declaration lands rather than
// what a name carries, so there is nothing for it to filter on and a line
// that writes only `+g` is a declaration and not a listing.
//
// The second result is whether the line is one this dialect answers at all.
// Only a line writing two letters can fail, and only where the dialect left
// DeclarationFilterForm unanswered: the three readings coincide on one
// letter, so the common line is answered whatever the dialect said.
func (r *Runner) attributeFilter(f declareFlags) (func(declaration) bool, bool) {
	var kinds, attrs []func(declaration) bool
	add := func(on bool, test func(declaration) bool, to *[]func(declaration) bool) {
		if on {
			*to = append(*to, test)
		}
	}
	// The kind letters first, and apart, because one dialect reads them as a
	// narrowing where the others read them as two more members of the join.
	add(f.array, func(d declaration) bool { return d.isArr }, &kinds)
	add(f.assoc, func(d declaration) bool { return d.isAssoc }, &kinds)
	add(f.integer, func(d declaration) bool { return d.integer }, &attrs)
	// The two float letters select apart, each the names its own letter
	// gave: measured 2026-10-16 on zsh 5.9.2 over `typeset -F a=1; typeset
	// -E b=2`, `typeset -F` and `typeset +F` write `a` alone, `typeset -E`,
	// `typeset -E 3`, `typeset +E` and `typeset -pE` write `b` alone. Here
	// `-F` wrote both and every `E` form wrote nothing, or the whole table
	// under `local` (#6810).
	add(f.float && !f.floatExponent, func(d declaration) bool { return d.float && !d.floatExponent }, &attrs)
	add(f.float && f.floatExponent, func(d declaration) bool { return d.float && d.floatExponent }, &attrs)
	add(f.readonly, func(d declaration) bool { return d.readonly }, &attrs)
	add(f.export, func(d declaration) bool { return d.exported }, &attrs)
	add(f.lower, func(d declaration) bool { return d.lower }, &attrs)
	add(f.upper, func(d declaration) bool { return d.upper }, &attrs)
	add(f.unique, func(d declaration) bool { return d.unique }, &attrs)
	add(f.hidden, func(d declaration) bool { return d.hidden }, &attrs)
	add(f.traced, func(d declaration) bool { return d.traced }, &attrs)
	// The reference letter selects like any other attribute, and it is the
	// one letter this filter did not read. `declare -n` over a table holding
	// one reference, one integer and one export writes the reference alone
	// in bash 5.3.20, and `typeset -n` writes ksh93u+'s own single reference;
	// `declare -ni` writes the integers and the reference together, which is
	// the join the other letters already take. This engine keeps the record
	// in r.nameref rather than in an attribute table, which is why a letter
	// that reads the tables missed it — `declare -n` came back empty and
	// `declare -p -n` wrote the whole table at 0.
	//
	// A plus never reaches here: `f.nameref` is `!f.remove`, and `declare +n`
	// is measured to be no filter at all — bash writes every name it has for
	// it, which is the bare listing and is what the arm below this one
	// already gives it.
	add(f.nameref, func(d declaration) bool { return d.isNameref }, &attrs)
	// The tie letter selects the same way, and under `-p` that is the only
	// thing it does: `typeset -pT` is the tied names in `typeset -p`'s own
	// form, which is byte-identical to `typeset -p` filtered to the rows
	// carrying `-T` — measured 2026-09-29 on zsh 5.9.2. Both halves of every
	// pair are selected, because both carry the tie (#5101).
	add(f.tie, func(d declaration) bool { return d.hasTie }, &attrs)
	switch len(kinds) + len(attrs) {
	case 0:
		return nil, true
	case 1:
		// Every reading agrees on one letter, so the dialect is not asked —
		// which is what keeps `declare -x` answered in a dialect that has
		// not chosen. See "Ask only where it matters".
		return anyOf(append(kinds, attrs...)), true
	}
	switch r.sem().DeclarationListingFilter {
	case DeclarationFilterAnyLetter:
		return anyOf(append(kinds, attrs...)), true
	case DeclarationFilterEveryLetter:
		return everyOf(append(kinds, attrs...)), true
	case DeclarationFilterKindNarrowsAny:
		narrow, join := everyOf(kinds), anyOf(attrs)
		switch {
		case join == nil:
			// Kind letters alone — `declare -aA`, which selects nothing
			// because no name is both.
			return narrow, true
		case narrow == nil:
			// No kind letter, so there is nothing to narrow and the join is
			// the whole of it: `declare -ir` writes the integers and the
			// read-only names alike.
			return join, true
		}
		return func(d declaration) bool { return narrow(d) && join(d) }, true
	}
	r.diagf("%s\n", r.unanswered("what two attribute letters together select"))
	r.status = 2
	r.unspecified = true
	return nil, false
}

// anyOf is a declaration carrying at least one of the attributes — the join.
//
// Measured rather than the reading a filter invites: `typeset +mxi '[ipq]'`
// over an exported `q`, an integer `i` and a plain `p` writes `i` and `q` in
// zsh 5.9.2, so a name carrying *either* attribute is in and `p` is out for
// carrying neither. The same answer without a pattern: `typeset +xr` writes
// every exported name and every read-only one. An intersection agrees with it
// on one letter and disagrees on every line that writes two, which is why one
// letter is not enough to pin it (#1576).
func anyOf(tests []func(declaration) bool) func(declaration) bool {
	if len(tests) == 0 {
		return nil
	}
	return func(d declaration) bool {
		for _, test := range tests {
			if test(d) {
				return true
			}
		}
		return false
	}
}

// everyOf is a declaration carrying all of them — ksh93's whole reading, and
// bash's of the kind letters alone.
func everyOf(tests []func(declaration) bool) func(declaration) bool {
	if len(tests) == 0 {
		return nil
	}
	return func(d declaration) bool {
		for _, test := range tests {
			if !test(d) {
				return false
			}
		}
		return true
	}
}

// matchedNames is every declarable name a pattern picks out, pattern by
// pattern and sorted within each.
//
// A name reached by two patterns is written twice, which is measured rather
// than an oversight: `typeset +fm 'p*' pa` names `pa` once per pattern in zsh
// 5.9.2, exactly as `functions -m` does — see functionsMatching, where the
// same finding was made from the other side.
func (r *Runner) matchedNames(patterns []string) []string {
	var out []string
	all := r.declarableNames()
	for _, pattern := range patterns {
		o := r.patternOpts(pattern)
		for _, name := range all {
			if matchPattern(pattern, name, o) {
				out = append(out, name)
			}
		}
	}
	return out
}

// matchedOperands is matchedNames with each operand's `=value` half carried
// over onto every name its pattern picked out — `typeset -m 'p*'=9` sets each
// matching parameter to 9, which is measured.
//
// local says the line makes a local of each match, which reaches every name
// a whole-table listing writes — the tables this shell makes up on each read
// and the parameters it produces, `argv` and `pipestatus` among them: there
// is something for a local to stand in front of. Measured 2026-10-02 on zsh
// 5.9.2, in a function, `typeset -h +g -m '*'` and then `typeset -p` of
// `keymaps`, `argv` and `pipestatus` writes each as an empty plain scalar,
// and after `unset -m '*'` a bare `typeset` lists only what the function
// declared next (#5157).
func (r *Runner) matchedOperands(operands []string, local bool) []string {
	var out []string
	for _, operand := range operands {
		pattern, value, assigned := strings.Cut(operand, "=")
		names := r.matchedNames([]string{pattern})
		if local {
			names, _, _ = r.matchedListedNames([]string{pattern})
		}
		for _, name := range names {
			if !local && r.producedParameter(name) {
				continue
			}

			if assigned {
				name += "=" + value
			}
			out = append(out, name)
		}
	}
	return out
}

// producedParameter reports whether a name reads as a table this shell makes
// up on each read rather than as state a script put there — `keymaps`,
// `parameters`, `terminfo`.
//
// A pattern reaches them, because they are listable, and a *declaration* must
// not: there is nothing behind them for an attribute to change, and this
// engine marks them readonly, so `typeset -m +x '*a*'` swept six of them up
// and answered with six read-only refusals where zsh writes one line. zsh's
// counterparts are its unloaded module parameters, which its own listing
// calls `undefined` and which take a letter in silence.
//
// A stored value wins, the same order every read follows: a script that has
// assigned to the name is declaring its own parameter and not the view.
func (r *Runner) producedParameter(name string) bool {
	if _, ok := r.varsLookup(name); ok {
		return false
	}
	if _, ok := r.arraysLookup(name); ok {
		return false
	}
	if _, ok := r.assocsLookup(name); ok {
		return false
	}
	if _, ok := r.arrayProducersLookup(name); ok {
		return true
	}
	_, ok := r.assocProducersLookup(name)
	return ok
}

// matchedListing is the listing `-m` and `+m` are when no other letter was
// written: the value under a minus, the attributes and the bare name under a
// plus.
//
// Both halves come from the bare listing's engine, which writes the attribute
// words *and* the value — `integer n=5`. Each half takes one of the two:
// `+m` is `integer n` and `-m` is `n=5`, and neither is the whole row.
// Measured 2026-09-10 on zsh 5.9.2 over a scalar, an integer, an array, an
// association, a readonly and a local.
//
// The hiding attribute is the one thing `-m` does not inherit: `typeset -H
// h=v; typeset -m h` writes `h=v` there, where the bare listing and `+m`
// write the name with no value at all.
func (r *Runner) matchedListing(patterns []string, namesOnly bool) int {
	names, produced, listing := r.matchedListedNames(patterns)
	if r.unspecified {
		return r.status
	}
	if namesOnly {
		return r.declarationNameListingOf(names, produced, listing, false)
	}
	for _, name := range names {
		d, _ := r.listedDeclarationOf(name, produced[name], listing)
		r.printf("%s\n", r.listedName(name)+"="+r.listedDeclarationValue(d))
	}
	return 0
}

// matchedListedNames is matchedNames over what a whole-table listing walks,
// the produced parameters included — the names a pattern *lists*, where
// matchedNames is the names it may *assign* to. Measured 2026-10-01 on zsh
// 5.9.2: `typeset +m '*'` names `0`, HISTCHARS, the prompts and RANDOM
// exactly as a bare `typeset +` does (#5157).
func (r *Runner) matchedListedNames(patterns []string) ([]string, map[string]bool, ProducedListing) {
	all, produced, listing := r.listedNames()
	var out []string
	for _, pattern := range patterns {
		o := r.patternOpts(pattern)
		for _, name := range all {
			if !matchPattern(pattern, name, o) {
				continue
			}
			if d, _ := r.listedDeclarationOf(name, produced[name], listing); !produced[name] && r.declaredAndHoldingNothing(d) {
				// A pattern lists what holds a value, and a name the
				// letters declared and nothing set does not. See
				// declaredAndHoldingNothing.
				continue
			}
			out = append(out, name)
		}
	}
	return out, produced, listing
}

// declarationNameListingOf writes each name with its attribute words and no
// value — `integer n`, `array tied FPATH fpath` — over names some of which
// the dialect produces rather than stores, read the way the valued listing
// reads them. See Runner.listedNames.
//
// The shape two commands share, which is why it is a function rather than a
// branch: `typeset +m PAT` names the matches and a bare `typeset +` names the
// whole table. Those reached the same rows by two routes before, and only one
// of the routes existed — the plus form with no pattern wrote nothing at all
// (#1576). Choosing the names is the caller's; writing them is here.
//
// signAlone says the line was a bare `+`, which in one dialect writes the names
// with no attribute words — see Runner.signAloneListingCarriesAttributeWords.
func (r *Runner) declarationNameListingOf(
	names []string,
	produced map[string]bool,
	listing ProducedListing,
	signAlone bool,
) int {
	locals := r.innermostLocalNames()
	for _, name := range names {
		d, _ := r.listedDeclarationOf(name, produced[name], listing)
		if r.DeferredParameter(name) {
			// The same row the bare listing writes for a parameter nothing
			// has referred to, which is what "the attribute words and the
			// name" means for one: `undefined funcstack`. See
			// Runner.deferredParameterRow.
			//
			// This form was written down as one that passes such a name over
			// — a probe that grepped a whole-table `typeset +` for
			// `^funcstack$` found nothing and the absence was recorded as
			// the answer. It is there and it is spelled `undefined
			// funcstack`, which is exactly what a grep anchored on the bare
			// name cannot see (#4924).
			r.printf("%s\n", r.deferredParameterRow(d, locals[name]))
			continue
		}
		head := ""
		if !signAlone || r.signAloneListingCarriesAttributeWords() {
			head = r.attributeWordHead(d, locals[name])
		}
		r.printf("%s\n", head+r.listedName(name))
	}
	return 0
}

// matchedNameListing is the `+mx` reading: the matching names that carry
// every plus-signed attribute, named and nothing else. No attribute words —
// the letters already said which attributes these are.
func (r *Runner) matchedNameListing(patterns []string, keep func(declaration) bool) int {
	// No produced names: a pattern selects from the names the walk holds, and
	// a produced parameter is not one of them until an operand-less listing
	// adds it. Left as it was rather than widened, because nothing measured
	// says a pattern reaches one.
	return r.declarationFilteredNameListing(r.matchedNames(patterns), nil, ProducedListingUnspecified, keep)
}

// declarationFilteredListing is the *valued* half: the names a minus-signed
// attribute letter selects, each written as a row rather than as a bare name
// — `declare -x e="1"`, `q=( a b )`.
//
// The row is BareDeclarationListing's, which is measured rather than assumed:
// the shape bash writes for `declare -x` is the shape it writes for a bare
// `export`, and the shape ksh93 and zsh write for `typeset -x` is the one
// they write for a bare `export` too. See that field.
//
// Deliberately beside declarationFilteredNameListing and taking the same
// `keep`: the two listings differ in what they *write* and not in which names
// they write, and a second selection here is how the two would come to
// disagree about a name.
func (r *Runner) declarationFilteredListing(names []string, produced map[string]bool,
	listing ProducedListing, keep func(declaration) bool,
) int {
	for _, name := range names {
		if r.DeferredParameter(name) {
			// Except a parameter waiting on its first reference, which this
			// *filtered* bare form leaves out where the unfiltered one
			// writes it. Measured 2026-09-27 on zsh 5.9.2 in a shell that
			// has referred to none of them: `readonly` writes `ARGC`,
			// `LINENO`, `PPID` and the script's own frozen name and none of
			// the module tables, while a bare `typeset` two lines later
			// writes every one of them. See interp/deferredparam.go.
			continue
		}
		// Whatever the listing knows, the way the bare listing takes it: a
		// name that is typed and holds nothing is still a row, and the form
		// is what decides how it writes one. Through listedDeclarationOf so
		// that a produced parameter's letters are the ones its dialect
		// registered rather than the nothing an attribute table holds for it.
		d, _ := r.listedDeclarationOf(name, produced[name], listing)
		if !keep(d) {
			continue
		}
		r.printf("%s\n", r.listedDeclaration(r.sem().BareDeclarationListing, d))
	}
	return 0
}

// declarationFilteredNameListing is that reading over names already chosen —
// `typeset +x` with no pattern at all, where the names are the whole table.
// The same fold declarationNameListing is: the letters decide the test and
// the caller decides the candidates.
func (r *Runner) declarationFilteredNameListing(names []string, produced map[string]bool,
	listing ProducedListing, keep func(declaration) bool,
) int {
	for _, name := range names {
		if r.DeferredParameter(name) {
			// The same exception as the form above, measured on the same
			// run: a whole-table `typeset +` writes none of them, where
			// `typeset + funcstack` — the name as an operand — writes the
			// name at 0. See interp/deferredparam.go.
			continue
		}
		d, known := r.listedDeclarationOf(name, produced[name], listing)
		if !known || !keep(d) {
			continue
		}
		r.printf("%s\n", r.listedName(name))
	}
	return 0
}

// anyAssignment reports whether any operand carries a value — the `=9` of
// `typeset -m 'p*'=9`. A pattern is not a name, so the split is at the first
// `=` for the same reason a name's is.
func anyAssignment(operands []string) bool {
	for _, operand := range operands {
		if strings.Contains(operand, "=") {
			return true
		}
	}
	return false
}
