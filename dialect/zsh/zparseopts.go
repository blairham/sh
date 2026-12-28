// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/blairham/sh/interp"
)

// `zparseopts` is how a function of this shell reads its own flags: it takes
// the positional parameters, matches them against a list of option
// descriptions, and writes what it found into arrays or into an association.
//
// Measured 2026-09-06 against zsh 5.9.2 with a scratch HOME and no startup
// files, and again 2026-09-08 for `-M`. Read alongside the module's own manual
// page — which documents the spec grammar completely — but the manual is not
// the authority here: it calls `-M`'s results "unpredictable if the `name+`
// specifier is used inconsistently", and they are not. Every form below is a
// measured form.
//
// The panel puts the whole builtin here and nowhere else. `zparseopts` is
// zsh's alone: bash 5.3.15, that binary under argv[0] `sh`, bash 3.2.57, dash
// and ksh93 all answer `command not found` at 127, so there is no intersection
// to place in the core and no axis for the others to disagree on. It is by far
// the most used of the module's four builtins: a real plugin manager calls it
// five times before it has loaded anything.
//
// Four things about it are easy to get plausibly wrong, and each is what makes
// a wrong answer here worse than a refusal: the caller gets variables it can
// read, holding values it did not ask for, at status 0.
//
//  1. **Where an argument goes.** `a:` puts the argument in an element of its
//     own — `(-a val)` — and `a:-` and `a::` put it in the *same* element as
//     the option, `(-aval)`. A script reading `$x[2]` gets the option's
//     argument under one spelling and the next option under the other.
//  2. **Where a repeated option's answer *sits*.** Without `+` only one
//     appearance survives, and the element it leaves behind is at the position
//     of the **first** appearance carrying the **last** one's argument:
//     `-a v1 -c z -a v2` against `-a arr a: c:` is `(-a v2 -c z)`, not
//     `(-c z -a v2)`. Reading it as "keep the last occurrence" reorders the
//     array under a script that indexes it.
//  3. **When parsing stops.** At the first word no description covers,
//     unless `-E`; and always at a bare `-` or `--`, `-E` or not. A parser
//     that ran to the end of `$@` would collect flags a script meant to pass
//     on to something else.
//  4. **What `-M` moves and what it leaves.** It makes one description store
//     under another's, and the two halves come apart: the *matched*
//     description still decides whether an argument is taken from the command
//     line, and the *target* decides the shape it lands in. See
//     zparseoptsResolve.

// zparseoptsArg is what a description says about its option's argument.
type zparseoptsArg uint8

const (
	// zparseoptsNoArg is `name`: a flag.
	zparseoptsNoArg zparseoptsArg = iota
	// zparseoptsRequired is `name:`: an argument, in an element of its own.
	zparseoptsRequired
	// zparseoptsRequiredJoined is `name:-`: an argument, in the same element
	// as the option name.
	zparseoptsRequiredJoined
	// zparseoptsOptional is `name::`: an argument if there is one, in the
	// same element as the option name. "If there is one" is measured and is
	// not "in the same word": a following word is taken as the argument
	// unless it begins with `-`.
	zparseoptsOptional
)

// takesArgument reports whether a description's option can be followed by an
// argument at all, which is the question the overlap rule asks.
func (k zparseoptsArg) takesArgument() bool { return k != zparseoptsNoArg }

// joinsArgument reports whether the argument shares the option's element.
func (k zparseoptsArg) joinsArgument() bool {
	return k == zparseoptsRequiredJoined || k == zparseoptsOptional
}

// zparseoptsSpec is one option description.
type zparseoptsSpec struct {
	// word is the description exactly as it was written, which is what the
	// cyclic-mapping refusal quotes back.
	word string
	// name is the option without its leading `-`, so `a` is `-a` and `-foo`
	// is `--foo`. Measured: a description of `foo` matches `-foo` and not
	// `--foo`, and one of `-foo` matches `--foo` and not `-foo`.
	name string
	// plus is `+`: every appearance is kept rather than only the last.
	plus bool
	arg  zparseoptsArg
	// target is the `=` half: an array name, or under `-M` the name of
	// another description this one stores under.
	target string
	// hasTarget is whether there was an `=` at all, which is not the same
	// question as whether target is empty. `a` takes the default array and
	// `a=` names an array called nothing — measured, `zparseopts -a A a= b`
	// is `not an identifier: ` at 1 where `zparseopts -a A a b` is silent,
	// and `zparseopts a= b` complains about `b` rather than about `a=`, so
	// the empty `=` satisfies the missing-array check and then fails the
	// name check.
	hasTarget bool
}

// option is the word this description matches, which is also the word written
// into the array: one `-` in front of the name as written.
func (s zparseoptsSpec) option() string { return "-" + s.name }

// zparseoptsOpts is what the letters asked for.
type zparseoptsOpts struct {
	remove   bool   // -D
	every    bool   // -E
	strict   bool   // -F
	keep     bool   // -K
	alias    bool   // -M
	array    string // -a
	hasArray bool
	assoc    string // -A
	hasAssoc bool
}

// zparseoptsLetters are this builtin's own letters. All six are implemented;
// there is nothing here that refuses by name.
const zparseoptsLetters = "DEFKMaA"

func registerZparseopts(r *interp.Runner) {
	r.Register("zparseopts", zparseoptsBuiltin)
}

func zparseoptsBuiltin(r *interp.Runner, _ context.Context, args []string) int {
	if zparseoptsHasNoArguments(args) {
		// Nothing at all, or the end-of-options marker alone. A different
		// sentence from the one below and the order matters: this is asked
		// of the **words as the builtin received them**, before the letters
		// are read and before the trailing dash below is dropped. See
		// zparseoptsHasNoArguments (#5008).
		r.Diagnosef("not enough arguments\n")
		return 1
	}
	opts, rest, code := zparseoptsOptions(r, args)
	if code != 0 {
		return code
	}
	if len(rest) == 0 {
		r.Diagnosef("missing option descriptions\n")
		return 1
	}
	specs, code := zparseoptsSpecs(r, opts, rest)
	if code != 0 {
		return code
	}
	res, code := zparseoptsResolve(r, opts, specs)
	if code != 0 {
		return code
	}
	return zparseoptsRun(r, opts, specs, res)
}

// zparseoptsOptions reads this builtin's own letters.
//
// **They cannot be stacked**, and that is a fact about the syntax rather than
// a simplification: `-DEK` is indistinguishable from a description of the
// GNU-style long option `--DEK`, so zsh reads it as one and so does this.
// Measured — `zparseopts -DQ a=x` is `no default array defined: -DQ`, the
// whole word having become a description.
func zparseoptsOptions(r *interp.Runner, args []string) (opts zparseoptsOpts, rest []string, code int) {
	rest = args
	for len(rest) > 0 {
		word := rest[0]
		if word == "-" || word == "--" {
			// Both spellings end the letters, measured, and neither is a
			// description.
			return opts, rest[1:], 0
		}
		if len(word) < 2 || word[0] != '-' {
			return opts, rest, 0
		}
		letter := word[1]
		switch {
		case strings.IndexByte(zparseoptsLetters, letter) < 0:
			// Not one of ours, so the word is a description rather than a
			// bad option — which is what makes an unstackable letter set
			// observable.
			return opts, rest, 0
		case len(word) > 2 && letter != 'a' && letter != 'A':
			// A stack, and therefore a description of a long option.
			return opts, rest, 0
		}
		rest = rest[1:]
		name := word[2:]
		if letter == 'a' || letter == 'A' {
			if name == "" {
				if len(rest) == 0 {
					r.Diagnosef("missing array name\n")
					return opts, nil, 1
				}
				name, rest = rest[0], rest[1:]
			}
			// Each letter may be given once, and a second one is a refusal
			// rather than a last-one-wins. Measured 2026-09-28 on zsh 5.9.2
			// with `-f`, with `-x` in the positional parameters:
			//
			//	zparseopts -a o -a p x   default array given more than once, 1
			//	zparseopts -A h -A g x   associative array …more than once, 1
			//	zparseopts -a o -A h x   accepted, in either order
			//
			// The status is the half that reaches a script: taking the
			// second name quietly filled `p` and reported 0, so a line that
			// wrote the letter twice put its options in the name it did not
			// mean and said nothing (#5006).
			//
			// Before anything is read from the descriptions, which is where
			// the refusal is visible: `zparseopts -a o -a p` with no
			// descriptions at all is this sentence rather than the missing
			// ones.
			if letter == 'a' {
				if opts.hasArray {
					r.Diagnosef("default array given more than once\n")
					return opts, nil, 1
				}
				opts.array, opts.hasArray = name, true
			} else {
				if opts.hasAssoc {
					r.Diagnosef("associative array given more than once\n")
					return opts, nil, 1
				}
				opts.assoc, opts.hasAssoc = name, true
			}
			continue
		}
		switch letter {
		case 'D':
			opts.remove = true
		case 'E':
			opts.every = true
		case 'F':
			opts.strict = true
		case 'K':
			opts.keep = true
		case 'M':
			opts.alias = true
		}
	}
	return opts, rest, 0
}

// zparseoptsSpecs reads the option descriptions.
//
// A description is `name[+][:|::|:-][=array]`, and any of the special
// characters may appear in the name preceded by a backslash — which is why
// the scan is character by character rather than a split on `=`.
func zparseoptsSpecs(r *interp.Runner, opts zparseoptsOpts, words []string) ([]zparseoptsSpec, int) {
	specs := make([]zparseoptsSpec, 0, len(words))
	seen := make(map[string]bool, len(words))
	for _, word := range words {
		spec, ok := parseZparseoptsSpec(word)
		if !ok {
			r.Diagnosef("invalid option description: %s\n", word)
			return nil, 1
		}
		if !spec.hasTarget && opts.array == "" && !opts.hasAssoc {
			// Measured, and it is the refusal a bare `zparseopts a` gets:
			// nowhere to put what it finds. The word is quoted back as
			// written, so a mistyped letter of this builtin's own — which
			// reaches here as a description — names itself.
			r.Diagnosef("no default array defined: %s\n", word)
			return nil, 1
		}
		if spec.name != "" {
			if seen[spec.name] {
				r.Diagnosef("option defined more than once: %s\n", spec.name)
				return nil, 1
			}
			seen[spec.name] = true
		}
		specs = append(specs, spec)
	}
	return specs, 0
}

// parseZparseoptsSpec reads one description.
func parseZparseoptsSpec(word string) (zparseoptsSpec, bool) {
	name, i := scanZparseoptsSpecName(word)
	if word != "" && (word[0] == '+' || word[0] == ':' || word[0] == '=') {
		// No `name == ""` beside this, although the branch is only about a
		// description whose name scan found nothing: the scan breaks at
		// these three characters, so a word starting with one *always*
		// leaves an empty name. A mutant that dropped the extra condition
		// survived, which is how the redundancy was found — see
		// instruments.md §2's fourth reading.
		// **Escaping is optional on the first character**, which is what
		// lets an option be called `-:`, `-+` or `-=` with no backslash in
		// front of it. Measured 2026-09-29 on zsh 5.9.2, `zparseopts -D -a
		// optv -` with `-+:=\` on the command line: the descriptions
		// `'\+ \: \= \\'` and `'+ : = \'` both leave optv `-+ -: -= -\`
		// and argv untouched. That is `V12zparseopts.ztst`'s "special
		// characters in option names".
		//
		// It is a **second attempt rather than a rule about position zero**,
		// because both readings apply and the shell takes whichever parses.
		// Four rows say so:
		//
		//	:      the option `-:`        nothing follows, so the name fits
		//	::     `-:` with an argument  `:` is a remainder, so it still fits
		//	:=A    `-:` stored in A       and so is a target
		//	:x     never matches, silent  `x` is neither, so it does not fit
		//
		// `:=A` is the sharp one. A rule that took the punctuation only when
		// the description ended there would read that as an empty name with
		// a target and leave `-:` unmatched; a rule that took it always
		// would turn `=x` — a description that names no option, and silently
		// 0 — into `invalid option description`.
		if spec, ok := parseZparseoptsSpecTail(word, word[:1], 1); ok {
			return spec, true
		}
	}
	if name == "" {
		// A description that names no option. Not an error of its own, and
		// measured twice to be sure: `zparseopts -a arr "=x"` is silently 0
		// — the description simply never matches, and two of them are still
		// 0 — while `zparseopts "=x"` is `no default array defined: =x`. So
		// it is a description with *no* array, whatever follows the `=`, and
		// the complaint about a missing default array is the one it earns.
		//
		// Reached only once the attempt above has declined, so `:` and `=`
		// on their own are options and `:x` and `=x` are still this.
		return zparseoptsSpec{word: word}, true
	}
	return parseZparseoptsSpecTail(word, name, i)
}

// scanZparseoptsSpecName reads a description's option name and says where it
// stopped: everything up to the first unescaped `+`, `:` or `=`.
//
// An escaped special character is part of the name, which is how an option
// called `-a:b` is described at all.
func scanZparseoptsSpecName(word string) (name string, next int) {
	var b strings.Builder
	i := 0
	for ; i < len(word); i++ {
		c := word[i]
		if c == '\\' && i+1 < len(word) {
			i++
			b.WriteByte(word[i])
			continue
		}
		if c == '+' || c == ':' || c == '=' {
			break
		}
		b.WriteByte(c)
	}
	return b.String(), i
}

// parseZparseoptsSpecTail reads what follows a description's name — the `+`,
// the argument marker and the `=array` — from the position the name ended at.
//
// Shared by the two readings above, and it has to be: the empty-name case
// returns early without consulting the tail at all, so an attempt that reused
// the whole parser on `word[1:]` would silently drop the modifiers. It did,
// and `::` came back as `-:` with no argument while `:=A` came back with no
// array.
func parseZparseoptsSpecTail(word, name string, i int) (zparseoptsSpec, bool) {
	spec := zparseoptsSpec{word: word, name: name}
	if i < len(word) && word[i] == '+' {
		spec.plus = true
		i++
	}
	if i < len(word) && word[i] == ':' {
		i++
		spec.arg = zparseoptsRequired
		if i < len(word) {
			switch word[i] {
			case ':':
				spec.arg = zparseoptsOptional
				i++
			case '-':
				spec.arg = zparseoptsRequiredJoined
				i++
			}
		}
	}
	if i == len(word) {
		return spec, true
	}
	if word[i] != '=' {
		// `a:::=x` reaches here, and is `invalid option description` in zsh.
		return spec, false
	}
	spec.target, spec.hasTarget = word[i+1:], true
	return spec, true
}

// zparseoptsResolution is where each description's matches are stored, once
// `-M` has been read.
//
// Without `-M` it is the identity: every description stores under itself, in
// its own `=array` or in the default one. `-M` is what makes it worth a pass
// of its own.
type zparseoptsResolution struct {
	// terminal[i] is the description whose *storage* description i uses. It
	// is i itself for every description that is not an alias.
	terminal []int
	// array[i] is the array a terminal description writes into, empty for a
	// description that writes into no array at all. Only a terminal's entry
	// is consulted.
	array []string
	// named[i] is whether description i wrote that array name itself, with
	// an `=`. It is not `array[i] != ""`: `a=` names an array called nothing,
	// which is a name to be refused rather than an absent one, and an alias
	// or a self-alias has an empty array that is absent rather than refused.
	named []bool
}

// zparseoptsResolve reads `-M` and settles, for every description, where its
// matches go.
//
// **What `-M` changes is one character's meaning and nothing else**: the `=`
// half. Without it `a=b` names the array `b`; with it, `a=b` names the
// *description* `b` when there is one and the array `b` when there is not.
// Measured both ways — `zparseopts -M -a A a=foo` with no description called
// `foo` fills `foo`, exactly as the same line without `-M` does, so the letter
// is not a mode the spec grammar switches into. The manual's own example
// leans on this: `-A bar -M a=foo b+: c:=b` aliases `c` onto `b` and puts `-a`
// in an array called `foo`, in the same command.
//
// Links follow transitively — `a:=b b:=c c:=q` puts a `-a` in `q` — and a
// cycle of two or more is `cyclic option mapping:` quoting the description
// that closes it, at 1, with nothing parsed and nothing stored. A description
// aliased to *itself* is not a cycle and not an error: it is a description
// that stores in no array at all, and `zparseopts -M -a A a=a` with `-a` on
// the command line leaves `A` empty at status 0. It still reaches an
// association, keyed by its own option, which is how the two halves are told
// apart.
//
// Nothing here asks whether an array *name* is a name. That check is not
// static at all — see zparseoptsStore — which is also what lets an alias name
// a description whose spelling is no identifier: `-M -a A a=-b -b` is the
// long-option pair `--b`/`--a` and is silent.
func zparseoptsResolve(
	r *interp.Runner, opts zparseoptsOpts, specs []zparseoptsSpec,
) (zparseoptsResolution, int) {
	res := zparseoptsResolution{
		terminal: make([]int, len(specs)),
		array:    make([]string, len(specs)),
		named:    make([]bool, len(specs)),
	}
	link := make([]int, len(specs))
	for i := range link {
		link[i] = -1
		res.terminal[i] = i
	}
	if opts.alias {
		byName := make(map[string]int, len(specs))
		for i, s := range specs {
			if s.name != "" {
				byName[s.name] = i
			}
		}
		for i, s := range specs {
			// The guard is hasTarget rather than a non-empty target so that
			// it reads the same way as the missing-array check above, and
			// the two are not distinguishable here on purpose: a description
			// that names no option is never in byName, so an empty target
			// never finds a link either way.
			if !s.hasTarget {
				continue
			}
			if j, ok := byName[s.target]; ok {
				link[i] = j
			}
		}
	}
	for i := range specs {
		seen := map[int]bool{i: true}
		j := i
		for link[j] >= 0 && link[j] != j {
			next := link[j]
			if seen[next] {
				// The description that closes the cycle, as written — which
				// is `b=a` for `a=b b=a` and `c=a` for `a=b b=c c=a`, and
				// `b=a` again for `x=a a=b b=a`, where the walk enters the
				// cycle from outside it.
				r.Diagnosef("cyclic option mapping: %s\n", specs[j].word)
				return zparseoptsResolution{}, 1
			}
			seen[next] = true
			j = next
		}
		res.terminal[i] = j
	}
	for i, s := range specs {
		switch {
		case link[i] == i:
			// Aliased to itself: no array, and not the default one either.
		case link[i] >= 0:
			// An alias names a description rather than an array, so it names
			// no array — which is also why it never earns the missing-array
			// complaint the descriptions pass raises.
		case s.hasTarget:
			res.array[i], res.named[i] = s.target, true
		default:
			res.array[i] = opts.array
		}
	}
	return res, 0
}

// isIdentifier reports whether a name is one a script could read back.
//
// This is the **spelling** rule, and a positional parameter is deliberately
// not one of them: see isStoreOperandName for the write-through rule, and
// for why the two are separate here as they are in the core.
func isIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// isStoreOperandName reports whether a name is one a builtin may **write
// through**, which is a wider question than how a variable may be spelled.
//
// A positional parameter is one. Measured against zsh 5.9.2, `zformat -f 1`
// inside an anonymous function sets `$1`, `-f 0` sets `$0` and `-f 10` sets
// `${10}` — so the run is unsigned decimal of any length and `0` is
// included, while `-1` is refused by both shells, which is why no sign is
// read.
//
// **Why this is a second function and not a widening of isIdentifier.** That
// rule is shared by ten write-through sites across nine of these builtins,
// and all ten store through [interp.Runner.SetVar] or SetArray, neither of
// which knows a positional from a variable called `1`. Widening the shared
// rule alone would turn ten honest refusals into ten silent mis-stores — the
// name would be accepted and the value would land nowhere the script can
// read. So a route joins this rule when its store has been moved to
// SetOperandVar and its behavior measured, and the rest keep refusing until
// then. The core draws the same line, between isPlainName and its own
// isStoreOperandName.
//
// Routes measured to accept a positional in the reference and **not yet
// converted**: `strftime -s`, and `zformat -a`, whose array-into-a-position
// store needs a measurement of its own. Those are recorded on #5163 rather
// than guessed at here.
//
// A name valid here may still be refused later for what it **is** rather
// than how it is spelled: `zparseopts -A 1` is `can't change type of a
// special parameter` in the reference, because a positional cannot become an
// association. That is a type question and it belongs at the route that asks
// it.
func isStoreOperandName(name string) bool {
	return isIdentifier(name) || isPositional(name)
}

// isPositional reports whether a name is a positional parameter's — an
// unsigned decimal run, which the loop in isIdentifier rejects because it
// requires the first byte to be a letter or an underscore.
func isPositional(name string) bool {
	for i := 0; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return name != ""
}

// zparseoptsMatch is one appearance of one option on the command line, in the
// order it appeared.
//
// It records what was *matched* and not what will be written. Which array the
// match lands in, what shape it takes and which option spells it are all
// questions about the description it stores under, which `-M` can make a
// different one — so they are settled once, in zparseoptsStore, rather than
// laid out here where the group is not yet known.
type zparseoptsMatch struct {
	spec int
	// option is the option as this word spelled it, `-` and the description's
	// name.
	option string
	// value is the argument, and has says whether there was one — which is
	// not the same as an empty one: `-a ""` and a bare `-a` under `a::` give
	// different arrays.
	value string
	has   bool
}

// zparseoptsRun is the parse itself, and it is deliberately in two halves:
// everything is worked out against a copy first and written only if the whole
// command line parsed. That is what `-F` means — "removal and extraction are
// not performed, and option arrays are not updated" — and it is measured for
// a missing argument as well, which fails the same way with or without the
// letter.
func zparseoptsRun(
	r *interp.Runner, opts zparseoptsOpts, specs []zparseoptsSpec, res zparseoptsResolution,
) int {
	params := r.Params
	var matches []zparseoptsMatch
	consumed := make([]bool, len(params))
	i := 0
	for ; i < len(params); i++ {
		word := params[i]
		if word == "-" || word == "--" {
			// Always a stop, `-E` or not. With `-D` and without `-E` the
			// word itself goes too; with `-E` it stays.
			if opts.remove && !opts.every {
				consumed[i] = true
			}
			break
		}
		if len(word) < 2 || word[0] != '-' {
			if opts.every {
				continue
			}
			break
		}
		match, next, ok := zparseoptsWord(r, opts, specs, word, params, i)
		if !ok {
			return 1
		}
		if match == nil {
			// An option no description covers. `-F` refuses it and has
			// already said so; otherwise parsing stops here without taking
			// the word.
			if opts.strict {
				return 1
			}
			if opts.every {
				continue
			}
			break
		}
		matches = append(matches, match...)
		for j := i; j <= next; j++ {
			consumed[j] = true
		}
		i = next
	}
	code := zparseoptsStore(r, opts, specs, res, matches)
	if opts.remove {
		kept := make([]string, 0, len(params))
		for j, p := range params {
			if !consumed[j] {
				kept = append(kept, p)
			}
		}
		r.Params = kept
	}
	// After the removal and not instead of it: a store that refuses a name
	// still leaves `-D`'s work done, measured — `zparseopts -D -a A a=1bad`
	// on `-a v` reports `not an identifier` and leaves `(v)` in `$@`.
	return code
}

// zparseoptsBadOption is what `-F` names when a word holds an option no
// description covers: the first letter left undescribed, with one `-`, or the
// whole word where it is a long option.
//
// text is the tail of the word still to be read, so its first rune is that
// letter — which is what makes a cluster name its own offender rather than
// the word around it. A word whose text has run out cannot reach here, and
// answers the word for want of anything better rather than an empty `-`.
func zparseoptsBadOption(word, text string) string {
	if strings.HasPrefix(word, "--") || text == "" {
		return word
	}
	r, _ := utf8.DecodeRuneInString(text)
	return "-" + string(r)
}

// zparseoptsWord matches one command-line word, which may hold several
// options: `-ab` is two when both are flags.
//
// It returns the matches, the index of the last positional parameter the word
// used up — its own, or the next one when the argument came from there — and
// whether the parse may continue. A nil match list with ok is a word no
// description covers.
func zparseoptsWord(
	r *interp.Runner, opts zparseoptsOpts, specs []zparseoptsSpec,
	word string, params []string, at int,
) (out []zparseoptsMatch, next int, ok bool) {
	next = at
	text := word[1:]
	for text != "" {
		idx := zparseoptsLongest(specs, text)
		if idx < 0 {
			if opts.strict {
				// `-F` names the **first letter no description covers**,
				// spelled with one `-`, rather than the word it was written
				// in — a short word is a sequence of options and only one of
				// them is the bad one. `text` is what is left of the word
				// after the letters that *were* described, so the first rune
				// of it is that letter.
				//
				// Measured 2026-09-28 on zsh 5.9.2, and the second row is
				// the one that fixes the rule:
				//
				//	-- -xy  …-F -a o a    bad option: -x
				//	-- -xy  …-F -a o x    bad option: -y   ← x is described,
				//	                                         so the letter
				//	                                         after it is named
				//	-- -ab  …-F -a o a    bad option: -b
				//	-- -x   …-F -a o a    bad option: -x   unchanged: one
				//	                                         letter is its own
				//	                                         cluster
				//
				// A **long** option is one name and is still named whole —
				// `--xy` is `bad option: --xy` in both shells — so the word
				// decides that and not the letter (#5024).
				r.Diagnosef("bad option: %s\n", zparseoptsBadOption(word, text))
			}
			return nil, at, true
		}
		spec := specs[idx]
		rest := text[len(spec.name):]
		if spec.arg == zparseoptsNoArg {
			out = append(out, zparseoptsMatch{spec: idx, option: spec.option()})
			if rest == "" {
				return out, next, true
			}
			// Clustering: what is left of the word is read as though it had
			// its own `-`.
			text = rest
			continue
		}
		arg, has, code := zparseoptsArgument(r, spec, rest, params, at, &next)
		if code != 0 {
			return nil, at, false
		}
		out = append(out, zparseoptsMatch{spec: idx, option: spec.option(), value: arg, has: has})
		return out, next, true
	}
	return out, next, true
}

// zparseoptsArgument finds a described option's argument.
//
// Measured, and the two rules differ in exactly one place: a **mandatory**
// argument is taken from the next word whatever it looks like — `-a --` puts
// `--` in the array — and an **optional** one is taken from the next word
// only when that word does not begin with `-`.
func zparseoptsArgument(
	r *interp.Runner, spec zparseoptsSpec, rest string,
	params []string, at int, next *int,
) (arg string, has bool, code int) {
	if rest != "" {
		return rest, true, 0
	}
	following := at + 1
	switch spec.arg {
	case zparseoptsOptional:
		if following < len(params) && !strings.HasPrefix(params[following], "-") {
			*next = following
			return params[following], true, 0
		}
		return "", false, 0
	default:
		if following >= len(params) {
			r.Diagnosef("missing argument for option: %s\n", spec.option())
			return "", false, 1
		}
		*next = following
		return params[following], true, 0
	}
}

// zparseoptsLongest picks the description an option word matches.
//
// Two rules, both measured, and which applies depends on the candidates
// rather than on the word: **when every candidate is a flag the longest name
// wins**, whichever order they were written in — `-foo` and `-foobar` against
// `--foobar` is `-foobar` both ways round — and **when any candidate takes an
// argument the last one written wins**, which is observable precisely because
// it is order-dependent: `-foo: -foobar` against `--foobar` matches
// `-foobar`, and `-foobar -foo:` matches `-foo` with an argument of `bar`.
func zparseoptsLongest(specs []zparseoptsSpec, text string) int {
	best, bestLen, anyArg := -1, -1, false
	for i, s := range specs {
		// A description naming no option matches nothing rather than
		// everything, which is what an unguarded prefix test would make of
		// an empty name.
		if s.name == "" || !strings.HasPrefix(text, s.name) {
			continue
		}
		if s.arg.takesArgument() {
			anyArg = true
		}
		if best < 0 || len(s.name) > bestLen {
			best, bestLen = i, len(s.name)
		}
	}
	if !anyArg || best < 0 {
		return best
	}
	for i := len(specs) - 1; i >= 0; i-- {
		if specs[i].name != "" && strings.HasPrefix(text, specs[i].name) {
			return i
		}
	}
	return best
}

// zparseoptsStore writes what was found.
//
// A description owns **one slot** in its array, and the slot sits where the
// description's *first* match was: `-a v1 -c z -a v2` against `-a arr a: c:`
// is `(-a v2 -c z)`, the second `-a` having replaced the first in place rather
// than moving to the end. `+` is the opposite and simpler rule — every match
// appends, in command-line order, and no slot is shared.
//
// Under `-M` the slot belongs to the *group*: every description aliased onto
// one terminal shares the terminal's slot, its array, its `+` and its element
// shape. That is what makes the two halves of a match come apart, and both
// halves are measured:
//
//   - `zparseopts -M a:=b b:=q` with `-a v -b w` leaves `q` as `(-a w)` — the
//     option the **first** match spelled beside the **last** match's argument.
//     Neither `(-a v)` nor `(-b w)` is the answer, and both are what a reading
//     that kept one whole match would give.
//   - where the terminal joins its argument, the option in the element is the
//     **terminal's** and not the match's: `-M a:=b b:-=q` with `-a v` is
//     `(-bv)`. With `+` on that terminal, every element is spelled the
//     terminal's way — `(-bv1 -bw -bv2)` — where an unjoined terminal spells
//     each element the way its own match was written, `(-b w -a v)`.
//
// Which arrays are cleared is the whole of `-K`: without it every array a
// terminal description names is replaced, matched or not, **and so is the
// default array whether or not any description names it** — `A=(pre);
// zparseopts -a A a=q` with no arguments at all leaves `A` empty. With `-K` an
// array whose descriptions never matched keeps what it held.
func zparseoptsStore(
	r *interp.Runner, opts zparseoptsOpts, specs []zparseoptsSpec,
	res zparseoptsResolution, matches []zparseoptsMatch,
) int {
	lists := map[string][][]string{}
	used := map[string]bool{}
	slotAt := make(map[int]int, len(specs))
	firstOption := make(map[int]string, len(specs))
	assoc := map[string]string{}
	for _, m := range matches {
		group := res.terminal[m.spec]
		target := specs[group]
		if _, ok := firstOption[group]; !ok {
			firstOption[group] = m.option
		}
		option := m.option
		if !target.plus {
			// The slot keeps the spelling that opened it; only the argument
			// is replaced. Without `-M` this is the same word either way,
			// which is why the rule is invisible until an alias is in play.
			option = firstOption[group]
		}
		elems := zparseoptsElems(target, option, m.value, m.has)
		if name := res.array[group]; name != "" {
			used[name] = true
			at, ok := slotAt[group]
			switch {
			case target.plus:
				lists[name] = append(lists[name], elems)
			case ok:
				lists[name][at] = elems
			default:
				slotAt[group] = len(lists[name])
				lists[name] = append(lists[name], elems)
			}
		}
		// The association is keyed by the *terminal's* option however the
		// match was spelled, which is the manual's own example: `c:=b` puts
		// `-c3`'s argument under `-b`.
		if target.plus {
			assoc[target.option()] += m.value
			continue
		}
		assoc[target.option()] = m.value
	}
	bad, refused := "", false
	for _, name := range zparseoptsArrays(opts, specs, res) {
		if !used[name] && opts.keep {
			// Never written, so never checked: `zparseopts -K -a A a=1bad`
			// with nothing to match is a silent 0, and the same line with a
			// `-a` on the command line is not.
			continue
		}
		var elems []string
		for _, slot := range lists[name] {
			elems = append(elems, slot...)
		}
		if st, took, stop := r.StoreAWholeArrayAtAPosition(name, elems, false); stop {
			return st
		} else if took {
			// `argv[N]` takes the words, as `set -A N` gives them to it
			// (#6648).
			continue
		}
		if !isIdentifier(name) {
			if !refused {
				bad, refused = name, true
			}
			continue
		}
		// The freeze and a fixed scalar slot refuse the store as they refuse
		// `set -A`'s, and the refusal is the builtin's last act (#6513).
		if st, stop := r.RefusesAWholeArrayStore(name, false); stop {
			return st
		}
		r.SetArray(name, elems)
	}
	if opts.hasAssoc {
		st, stop, notIdentifier := zparseoptsStoreAssoc(r, opts, assoc)
		if stop {
			return st
		}
		if notIdentifier && !refused {
			bad, refused = opts.assoc, true
		}
	}
	if !refused {
		return 0
	}
	// Real zsh's own assignment machinery complains here — `not an
	// identifier: 1bad`, located as the shell rather than as this builtin —
	// and then *aborts* a non-interactive shell. The sentence is reproduced
	// and the fatality is not: see the pull request.
	r.DiagnoseAsTheShellf("not an identifier: %s\n", bad)
	return 1
}

// zparseoptsStoreAssoc writes the `-A` association for zparseoptsStore. stop
// means the builtin ends now with st; notIdentifier means the name is one the
// not-an-identifier refusal may pick.
func zparseoptsStoreAssoc(
	r *interp.Runner, opts zparseoptsOpts, assoc map[string]string,
) (st int, stop, notIdentifier bool) {
	if opts.keep && len(assoc) == 0 {
		// `-K` with nothing matched leaves the association alone, so
		// there is no store to refuse, and whether something is written
		// decides whether the name is checked at all: measured,
		// `typeset -r v=1; zparseopts -K -A v a`, `zparseopts -K -A 1bad
		// a` and `zparseopts -K -A 1 a` all say nothing and return 0
		// (#7918), the way the array side already does.
		return 0, false, false
	}
	if code, _, halt := r.StoreAWholeArrayAtAPosition(opts.assoc, nil, true); halt {
		// A position takes no table, `0` included: the kind sentence,
		// as over the shell's own parameters (#6648).
		return code, true, false
	}
	if !isIdentifier(opts.assoc) {
		return 0, false, true
	}
	if code, halt := r.RefusesAWholeArrayStore(opts.assoc, true); halt {
		return code, true, false
	}
	table := map[string]string{}
	if opts.keep {
		// `-K` preserves the individual elements of an association,
		// where for an array it preserves the whole thing or none of
		// it. Measured both ways.
		if existing, ok := r.GetAssoc(opts.assoc); ok {
			table = existing
		}
	}
	for k, v := range assoc {
		table[k] = v
	}
	r.SetAssoc(opts.assoc, table)
	return 0, false, false
}

// zparseoptsArrays is every array this call writes, in the order the
// not-an-identifier refusal picks its name from — which is the only thing the
// order is observable through, since the writes themselves are to different
// names.
//
// The order is measured and it is not the descriptions': the arrays a
// description named with `=` come **last first**, and the default array comes
// after all of them. `zparseopts -a A a=1bad b=2bad c=3bad` names `3bad`, the
// same line with the three descriptions reversed names `1bad`, and
// `zparseopts -a 1bad a=2bad b` names `2bad` though the last description is
// the one using the default array. A description with no `=` contributes the
// default array and nothing of its own, which is why it does not pull the
// default forward.
func zparseoptsArrays(
	opts zparseoptsOpts, specs []zparseoptsSpec, res zparseoptsResolution,
) []string {
	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	for i := len(specs) - 1; i >= 0; i-- {
		if res.named[i] {
			add(res.array[i])
		}
	}
	if opts.array != "" {
		add(opts.array)
	}
	return names
}

// zparseoptsElems lays one match out the way the description it stores under
// says to. option is the spelling the element carries where the shape leaves
// room for one — see zparseoptsStore for which spelling that is.
func zparseoptsElems(target zparseoptsSpec, option, value string, has bool) []string {
	switch {
	case !has:
		// No argument this time, so the slot is the option alone — even
		// where an earlier match of the same group had one: `-M a=b b:=q`
		// with `-b w -a` leaves `(-b)` and not `(-b w)`.
		return []string{option}
	case target.arg.joinsArgument():
		return []string{target.option() + value}
	default:
		return []string{option, value}
	}
}

// zparseoptsHasNoArguments reports the call that gets `not enough arguments`
// rather than `missing option descriptions`.
//
// Two sentences for what reads like one condition, and the issue that filed
// this said in as many words that it was filing the rows without a rule
// because three readings die on them. Measured 2026-09-28 on zsh 5.9.2 under
// `-f` from a script file, fourteen calls in one run:
//
//	zparseopts          not enough arguments          1
//	zparseopts --       not enough arguments          1
//	zparseopts -        (silence)                     0
//	zparseopts -D       missing option descriptions   1
//	zparseopts -a o     missing option descriptions   1
//	zparseopts -D --    (silence)                     0
//
// So it is neither "nothing was left after the letters" — `-D` and `-a o`
// leave nothing and get the other sentence — nor "no letter was given", since
// `--` and `-` give none and answer differently, nor "the list was empty",
// since `--` is not empty and answers as if it were.
//
// What every row fits is a question asked of the words **as they arrived**:
// nothing at all, or the end-of-options marker and nothing else. It is asked
// before the letters are read for that reason.
//
// # What is deliberately not modeled, and why the rule is this narrow
//
// Seven more rows disagree and they are one cluster: a `-` or `--` that ends
// the letters makes an otherwise-empty description list a **success** rather
// than `missing option descriptions`.
//
//	zparseopts -           0      zparseopts -a o -    0
//	zparseopts -D -        0      zparseopts -a o --   0
//	zparseopts -D --       0      zparseopts -- -      0
//	                              zparseopts -- --     0
//
// "A trailing dash is dropped" fits all seven and is wrong, which is why it
// is not here: it also makes `zparseopts - -` a success, and that row is
// `no default array defined: -` — a spec `-` refused for having no array to
// go in. This shell already answers that row, and a rule that fixed seven by
// breaking one it had right is not an improvement.
//
// Two further measurements say the cluster is not about terminators at all
// and that no short rule covers it. `zparseopts -- -D o=arr` is **0** with
// `-D` reaching neither the letters nor the descriptions — where
// `zparseopts - -D o=arr` is `no default array defined: -D`, so the two
// markers are not the same marker. And `zparseopts -- - -` is refused at `-`
// while `zparseopts -- -` is silent, so it is not "a dash after a marker is
// ignored" either. Three readings die on those rows the way the issue's own
// three died on its five, and the honest answer is to leave them measured and
// unmodeled rather than to ship the fourth (#5008).
func zparseoptsHasNoArguments(args []string) bool {
	switch len(args) {
	case 0:
		return true
	case 1:
		return args[0] == "--"
	}
	return false
}
