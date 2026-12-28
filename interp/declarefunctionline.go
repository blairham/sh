// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// declareFunctionLine is a declaration whose letters name the function table,
// `-f` or `-F` under either sign, once the readings that take the whole line
// ahead of it have been asked. It always answers: a line carrying the letter
// is about functions and never reaches the variables below it in
// declareNames.
//
// Its parts are asked in the order declareNames asked them: the trace mark,
// then the marking letters, then the listing or the attributes.
func (r *Runner) declareFunctionLine(name string, args []string, f declareFlags) int {
	if len(args) > 0 {
		// The *trace* mark, which is a record on a name that already exists
		// rather than a stub for one that does not, and which takes the
		// whole line: `functions -t f` writes no listing, and so does
		// `typeset -ft f`.
		//
		// Ahead of the marking branch below and returning, which is
		// measured rather than a simplification: `functions -tu f` over a
		// *defined* `f` leaves `functions -u` empty and `functions -t`
		// holding it, so the autoload half of that line records nothing for
		// this branch to be stealing.
		//
		// The status is its own — `functions -t f nosuch` is 1 for the name
		// that is not a function. See interp/functiontrace.go.
		if written, removed := r.traceLettersWritten(f); written != "" || removed != "" {
			return r.setFunctionTraceMarks(args, written, removed)
		}
	}
	if f.function && len(args) > 0 && r.markingLetters(f.letters) {
		// Not a listing at all: this line *makes* the names functions whose
		// bodies are read the first time they are called. See
		// Runner.SetFunctionMarkedUndefined for the seam and
		// Semantics.FunctionLettersThatMarkUndefined for which letters say
		// so.
		//
		// Ahead of the listing branch because it is the same letters read
		// the other way: `typeset -fu nm` writes nothing and leaves `nm`
		// waiting, where this engine answered with a silent listing of a
		// function that did not exist (#1753).
		//
		// Both signs come here and the hook is told which, because the two
		// are the same record written and unwritten: `typeset +ft f` takes
		// the tracing mark off in ksh93u+, measured, where `typeset +fu nm`
		// is `invalid option(s)` in zsh. The refusing dialect never reaches
		// this line — Diagnostics.MarkingUnderPlusRefusal is raised at the
		// top of declareNames — so routing the plus form here costs it
		// nothing and gives the shell that has one somewhere to put it.
		return r.markUndefinedFunctions(r, args, f.letters, f.remove)
	}
	// The function table rather than the variables, and the *sign* of
	// the `f` letter picks the shape: `-f` writes the functions
	// themselves and `+f` writes only their names. `-F` is a third
	// spelling of the second, in the one dialect where that letter is
	// not a float's precision. `-p` alongside changes nothing — the
	// flags already mean print, and `typeset +fp` is the name (#1576).
	//
	// The same reading declareMatching already makes of the same field:
	// `typeset +fm '_*'` names its matches and `typeset -fm '_*'` writes
	// their bodies. Asking `f.funcNames` alone here is what left the
	// plus form printing bodies while the pattern form printed names.
	if code, done := r.functionLineUnderBothSigns(args, &f); done {
		return code
	}
	namesOnly, stop := r.functionNamesUnderPlus(f)
	if stop {
		if r.unspecified {
			return r.status
		}
		// The sign is not a request for names here: it takes the
		// function attribute *off*, and a name that is no longer a
		// function is nothing this builtin has to say. What is left
		// is the bare word, whose listing is a different command
		// entirely.
		//
		// Measured 2026-09-12 on bash 5.3.15: `declare +f` with no
		// operands is byte-identical to `declare` — `diff <(declare
		// +f) <(declare)` is empty — and `declare +F` is the same
		// line again. With operands it is a silent 0 that leaves the
		// function defined, which `declare -F` afterwards shows. So
		// the letter reaches the listing rather than writing one of
		// its own (#1754).
		if len(args) == 0 {
			return r.bareDeclarationListing()
		}
		return 0
	}
	if r.unspecified {
		return r.status
	}
	args, narrowed, namesOnly := r.functionListingNarrowed(name, args, f, namesOnly)
	// With operands the same letters *set* the attribute rather than
	// choosing a population: measured 2026-09-16 on bash 5.3.20,
	// `declare -fr b`, `declare -Fr b`, `declare -rf b` and `typeset -fr
	// b` all freeze `b` and write nothing, where without a letter the
	// same line is a listing. Behind the narrowing in
	// functionListingNarrowed, which only happens with no operands, so
	// the two readings cannot both fire.
	if !narrowed && len(args) > 0 {
		attrs, removed := r.functionAttributeLettersWritten(f), r.functionAttributeLettersRemoved(f)
		if attrs != "" || removed != "" {
			return r.setFunctionAttributes(name, args, attrs, removed)
		}
		if _, written := r.functionLineNamesNoFunction(name, f); written && !f.print {
			// Only a plus of a letter no function holds is left here —
			// the minus was refused as the options were read — and it
			// takes away what was never there: `declare -f +a f` is a
			// silent 0 in bash 5.3.20, not the listing it would be
			// without the letter.
			return 0
		}
	}
	// `-p` alongside asks for the reissuable shape, so it is also where
	// extended debugging's location does *not* go: measured on bash
	// 5.3.15, `shopt -s extdebug; declare -F g` is `g 1 ./lib2.sh` and
	// `declare -Fp g` is `declare -f g` with no location in it at all.
	return r.declareFunctions(args, narrowed, namesOnly, f.funcNames,
		r.LocatesFunctions() && !f.print, f.print)
}

// functionNamesUnderPlus is the shape a function line's listing takes, names
// only or bodies, with the plus sign on the function letter asked about. It
// reports stop where the sign takes the attribute off instead, or where the
// question went unanswered, and declareFunctionLine says what is left.
func (r *Runner) functionNamesUnderPlus(f declareFlags) (namesOnly, stop bool) {
	namesOnly = f.funcNames && !f.funcNamesOff
	if !f.functionOff && !f.funcNamesOff {
		return namesOnly, false
	}
	if !r.ask(r.sem().FunctionNamesUnderPlus, "`typeset +f` naming its functions") {
		return namesOnly, true
	}
	if r.unspecified {
		return namesOnly, true
	}
	return true, false
}

// functionListingNarrowed is the population a function listing with no
// operands writes, where its letters narrow it, and whether they did. With
// operands it hands them back untouched: there the letters set rather than
// filter. namesOnly comes back raised where a marking letter under a plus
// asks for names.
func (r *Runner) functionListingNarrowed(name string, args []string, f declareFlags,
	namesOnly bool,
) (population []string, narrowed, names bool) {
	if len(args) > 0 {
		return args, false, namesOnly
	}
	// A listing carrying a marking letter and no operands is not the
	// whole table: it is the functions holding that mark, which is
	// the same set a bare `autoload` writes out in the shell with
	// the notion. See Runner.SetMarkedFunctions for the measurements
	// and for why the letters are a union.
	//
	// Only with no operands. With them the letters are attributes
	// being *set* on the names rather than a filter over them —
	// measured, `functions -U g` gives the ordinary function `g` the
	// U mark, and `typeset -f +U f2` takes it off `f2` and writes
	// nothing whatever `f2` holds. The minus half of that is the
	// marking branch in declareFunctionLine; the plus half is not
	// modeled here.
	// And the same rule for the letters that are *attributes* of a
	// function rather than marks on one: with no operands they are
	// a filter over the table and a union, so `declare -Frx` is the
	// functions holding either. See
	// Semantics.FunctionAttributeLetters, and the operand form in
	// declareFunctionLine, which sets instead.
	// A plus letter filters too where the function letter itself was
	// under a plus: `typeset +fx` is the marked functions' names in
	// ksh93 as `-fx` is their bodies (#5674). Not beside a minus one:
	// `declare -F +x` lists every function in bash 5.3.20.
	attrs := r.functionAttributeLettersWritten(f)
	if f.functionOff {
		attrs += r.functionAttributeLettersRemoved(f)
	}
	if attrs != "" {
		args, narrowed = r.functionsHoldingAttributes(attrs), true
	} else if minus, _ := r.functionLineNamesNoFunction(name, f); minus {
		// A letter no function can hold: the population is empty
		// and nothing is
		// written. Measured 2026-09-16 on bash 5.3.20, `declare -f
		// -a` and `declare -F -i` are each silent at 0 with functions
		// defined, where `declare -F +i` is the whole listing.
		args, narrowed = nil, true
	}
	// And the trace letters, which narrow the same way and are a
	// union with each other: measured, with `f` marked `-T` alone,
	// `functions -t` writes nothing, `functions -T` writes the body
	// and `functions -tT` writes it too.
	//
	// The **sign** is deliberately not read here, though `functions
	// +t` really does name its functions where `functions -t`
	// writes them out. It is already names-only by the time this
	// runs — the plus on the option word is the same plus that
	// makes a bare `functions +` a list of names — and a second
	// `namesOnly = true` here passed every case while deciding
	// nothing. A mutation that deleted it killed no test, which is
	// how it was found.
	if written, removed := r.traceLettersWritten(f); written != "" || removed != "" {
		args, narrowed = r.functionsHoldingATraceMark(written+removed), true
	}
	if marked, narrow, plus := r.markedFunctionListing(f); narrow {
		args, narrowed = marked, true
		if plus {
			// A marking letter under a plus names its functions
			// where a minus writes them out, and it does so however
			// the `f` letter was signed: `typeset -f +U` is the name
			// alone and `functions +U -u` names them too, so neither
			// the `f` letter's sign nor the last option word's
			// answers this.
			namesOnly = true
		}
	}
	return args, narrowed, namesOnly
}
