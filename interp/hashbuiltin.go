// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"slices"
	"strings"
)

// hash consults the builtin table through lookupBuiltin, so like `eval` and
// `.` it is registered in an init rather than in the map literal Go would
// call a cycle.
func init() { builtins["hash"] = biHash }

// biHash is `hash`, over the table commandhash.go keeps.
//
// Every shell measured accepts a bare `hash` and `hash -r` — scripts call
// both defensively — and the bare form lists what PATH has resolved so far,
// in whichever of the three shapes the dialect writes (HashListingForm).
// Naming a command checks that it could run and remembers where: found is
// silent success, and a name that resolves to nothing is the dialect's
// question — three report it at status 1, ksh93 says nothing and reports
// success.
//
// The letters past `-r` are one column's or another's, each one asked for
// separately, because a letter is either in this dialect's set or in
// Diagnostics.UnimplementedOptionLetters and one that is in neither reads as
// "no shell has this" (#2081). Most are bash's; `-d` under the reading that
// names a directory, `-L` beside it and `-m` are the one other column's.
func biHash(r *Runner, _ context.Context, args []string) int {
	if r.hashBuiltinIsRefused() {
		// Every spelling, including `hash -r` and a bare listing: measured,
		// bash answers all of them with one sentence at 1 while the option
		// is off. Before the options are read, so the refusal does not
		// depend on which letters the dialect has. zsh stops filling the
		// table and leaves the builtin open, which is the other axis.
		r.diagf("%s\n", Wording(r.diag().HashDisabled, "hash: hashing disabled"))
		return 1
	}
	if r.unspecified {
		return r.status
	}
	known := r.hashOptionLetters(args)
	if r.unspecified {
		return r.status
	}
	args, opts, optArg, _, code := r.builtinOptionsArg("hash", args, known)
	if code != 0 {
		return code
	}
	if strings.ContainsRune(opts, 'r') && len(args) > 0 &&
		r.ask(r.sem().HashClearRefusesOperands, "`hash -r` with an operand beside it") {
		// In front of every branch below, because the refusal's whole point
		// is that **nothing happens**: the other reading empties the table
		// and then does the listing or the lookup, which is the destructive
		// half of a command this column declines to run. It covers the
		// named-directory table under `-d` for the same reason, so the one
		// check reaches both tables.
		//
		// The wording is `rehash`'s, because in this column `hash -r` *is*
		// `rehash` — the same builtin reached by the other spelling, and a
		// second field for one sentence is how two spellings come to
		// disagree.
		r.diagf("%s\n", Wording(r.diag().RehashTooManyArguments, "too many arguments"))
		return 1
	}
	if r.unspecified {
		return r.status
	}
	switch {
	case strings.ContainsRune(opts, 'p'):
		// `-p pathname name…`: an entry put there by hand. The path is taken
		// as written — measured, bash neither checks it nor resolves it —
		// and a `-p` with no name at all is a usage error rather than a
		// no-op.
		if len(args) == 0 {
			r.builtinUsageLine("hash")
			return orDefault(r.diag().BuiltinBadOptionStatus, 2)
		}
		if r.restrictedHashEntry("hash", optArg['p']) {
			// A path rather than a bare word, which is the same rule `.`
			// keeps: the entry this letter writes is a command the shell
			// would then run without searching for it, so a path here is a
			// way around the frozen PATH and a bare name is not. Measured —
			// `hash -p d/g gg` and `hash -p /bin/ls ls` are this sentence at
			// 1, while `hash -p foo bar` reaches the ordinary reader behind
			// it.
			//
			// Once for the command rather than once per name, which is where
			// it differs from the directory complaint below: the path is one
			// word and the mode objects to the word.
			return restrictedStatus
		}
		status := 0
		for _, name := range args {
			// The path is taken as written, and a *directory* is the one
			// thing that stops it. Measured 2026-09-21 on bash 5.3.20 and
			// bash 3.2.57, the only column with the letter: `-p /nosuchfile`
			// and `-p /dev/null` are both remembered in silence at 0, so
			// neither existing nor being executable is asked about, while
			// `-p /tmp` and `-p .` are `hash: /tmp: Is a directory` at 1
			// with the table left empty. The complaint is per name —
			// `hash -p /tmp a b` prints it twice — which is why it is inside
			// the loop rather than in front of it (#4064).
			if r.hashPathIsADirectory(optArg['p']) {
				r.diagf("%s\n", Wording(r.diag().HashPathIsADirectory,
					"hash: %[1]s: Is a directory", optArg['p']))
				status = 1
				continue
			}
			r.putHashedCommand(name, optArg['p'], 0)
		}
		return status
	case strings.ContainsRune(opts, 't'):
		// `-t` before `-d`, measured: `hash -d -t ls` reports the path and
		// leaves the entry where it was. `-l` beside it is not a second
		// action but the *shape* of this one — measured, `hash -l -t ls` and
		// `hash -t -l ls` both write the reusable command rather than the
		// path, while `hash -l ls` with no `-t` prints nothing at all
		// because an operand without `-t` is a name to hash.
		return r.hashReportPaths(args, strings.ContainsRune(opts, 'l'))
	case strings.ContainsRune(opts, 'd'):
		if r.ask(r.sem().HashDefinesANamedDirectory, "`hash -d` naming a directory") {
			return r.hashNamedDirs(args, strings.ContainsRune(opts, 'L'),
				strings.ContainsRune(opts, 'r'), strings.ContainsRune(opts, 'm'),
				strings.ContainsRune(opts, 'v'))
		}
		if r.unspecified {
			return r.status
		}
		return r.hashForget(args)
	}
	if strings.ContainsRune(opts, 'r') {
		r.forgetEveryHashedCommand()
		if len(args) == 0 {
			return 0
		}
		// `hash -r name` is both, in order: measured, the table comes back
		// holding that one name at zero hits.
	}
	if strings.ContainsRune(opts, 'm') {
		// Before the bare listing, because the two part on an empty operand
		// list: `hash` writes the whole table and `hash -m` writes nothing.
		// See Semantics.HashReadsOperandsAsPatterns.
		return r.hashMatchingListing(args)
	}
	if len(args) == 0 {
		r.printCommandHash(strings.ContainsRune(opts, 'l'))
		return 0
	}
	// `-v` reports each operand the call answered, in the listing's own
	// shape. Read here rather than passed down because the two tables print
	// through different helpers and this is the one place that knows which
	// table the call is about — see Semantics.HashReportsEachEntry for what
	// "answered" was measured to mean.
	verbose := strings.ContainsRune(opts, 'v')
	status := 0
	for _, name := range args {
		// `name=value` is an entry written straight into the table in the one
		// dialect that reads it that way, and a name to look up in the rest.
		// Asked only when the operand holds an `=`, and ahead of the slash
		// question below, because the slash in `foo=/bin/ls` is in the value
		// and the shell that passes a slashed operand over is not the shell
		// that reads the `=`. See Semantics.HashDefinesAnEntryFromAnAssignment.
		if entry, path, assigned := strings.Cut(name, "="); assigned {
			if r.ask(r.sem().HashDefinesAnEntryFromAnAssignment,
				"`hash name=value` writing the command table") {
				if r.restrictedHashEntry("hash", path) {
					status = restrictedStatus
					continue
				}
				r.putHashedCommand(entry, path, 0)
				if verbose {
					r.printHashEntry(entry)
				}
				continue
			}
			if r.unspecified {
				return r.status
			}
		}
		// An operand written with a slash is not a name PATH could hold, and
		// what a shell does with one is its own question — asked only when
		// the operand really has a slash, because everything else here is
		// unanimous. See Semantics.HashIgnoresAnOperandWithASlash.
		pathname := strings.ContainsRune(name, '/')
		if pathname && r.ask(r.sem().HashIgnoresAnOperandWithASlash,
			"`hash` passing over an operand written with a slash") {
			continue
		}
		if r.unspecified {
			return r.status
		}
		pathAlone := r.ask(r.sem().HashSearchesPathAlone, "`hash` counting only what PATH holds")
		if r.unspecified {
			return r.status
		}
		if !pathAlone {
			// A builtin or a function could run, so it hashes — and there is
			// no path to remember for either.
			if _, ok := r.lookupBuiltin(name); ok {
				continue
			}
			if _, ok := r.funcs[name]; ok {
				continue
			}
		}
		// A shell that searches PATH alone has no way to reach a written
		// pathname, so the operand falls through to the missing-name
		// question rather than being remembered as itself.
		if (!pathname || !pathAlone) && r.hashFound(name, pathname) {
			if verbose {
				r.printHashEntry(name)
			}
			continue
		}
		if r.ask(r.sem().HashReportsAMissingName, "`hash` reporting a name that resolves to nothing") {
			r.diagf("%s\n", Wording(r.diag().HashNotFound, "hash: %[1]s: not found", name))
			status = 1
		}
		if r.unspecified {
			return r.status
		}
	}
	return status
}

// hashPathIsADirectory is the one check `hash -p` makes on the path it was
// handed.
//
// Against the runner's own directory rather than the process's, because a
// relative path is measurably taken relative to the shell's cwd — `hash -p .`
// blames `.` — and interp may not read a process-wide one. A stat that fails
// for any other reason is not a directory, which is the same reading the
// measurement gives a path that is simply not there.
func (r *Runner) hashPathIsADirectory(path string) bool {
	if path == "" {
		return false
	}
	st, err := r.stat(r.absolute(path))
	return err == nil && st.IsDir()
}

// hashOptionLetters is the set `hash` takes in this dialect, the paired half
// of Diagnostics.UnimplementedOptionLetters.
//
// `r` is in every column and is not asked about. The rest belong to one
// column or another — `-l`, `-p` and `-t` are bash's, `-m` is the other
// column's, and `-d` is a letter both have under two different readings —
// and the `p:` says the letter takes an argument; see builtinOptionsArg.
//
// **Each one is asked for only when the call spells it.** A bare `hash`, a
// `hash -r` and a `hash name` are unanimous, so they run in a shell that has
// chosen no dialect at all; a vector that was consulted anyway would refuse
// the three commands every column agrees about in order to settle a letter
// none of them used. That is the rule this tree keeps having to relearn —
// ask at the disagreement — and TestHashAsksNothingWhereThePanelAgrees pins
// it.
func (r *Runner) hashOptionLetters(args []string) string {
	known := "r"
	for _, o := range []struct {
		spelling string
		answer   Answer
		why      string
	}{
		{"l", r.sem().HashListsAsCommands, "`hash -l`"},
		{"p:", r.sem().HashTakesAPathToRemember, "`hash -p`"},
		{"d", r.hashLetterD(), "`hash -d`"},
		{"t", r.sem().HashReportsThePath, "`hash -t`"},
		{"m", r.sem().HashReadsOperandsAsPatterns, "`hash -m`"},
		{"v", r.sem().HashReportsEachEntry, "`hash -v`"},
	} {
		if !hashLetterSpelled(args, o.spelling[0]) {
			continue
		}
		if r.ask(o.answer, o.why) {
			known += o.spelling
		}
		if r.unspecified {
			return known
		}
	}
	// `-L` is the listing-as-commands letter in the dialect whose `-d` names
	// a directory — `hash -dL` writes `hash -d a=/tmp` — and it is accepted
	// only beside that `-d`. Measured: that shell has no `-l` at all
	// (`hash -l` is `bad option`), and a bare `hash -L` lists the *command*
	// table as commands, which is a letter this builtin does not have yet
	// and is not this change's (#2191).
	if strings.ContainsRune(known, 'd') && hashLetterSpelled(args, 'L') {
		known += "L"
	}
	return known
}

// hashLetterSpelled says whether a letter appears in the leading `-` words of
// a call, which is where an option can be.
//
// Approximate on purpose and in the safe direction: a word that is the
// *argument* of `-p` and happens to start with a dash is read for letters
// too, so `hash -p -t x` asks about `-t` when it did not have to. Over-asking
// costs an axis question in a call nobody writes; under-asking would refuse a
// letter the dialect has.
func hashLetterSpelled(args []string, letter byte) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if len(a) < 2 || a[0] != '-' {
			return false
		}
		if strings.IndexByte(a[1:], letter) >= 0 {
			return true
		}
	}
	return false
}

// hashReportPaths is `-t`: what the table holds for each name.
//
// One name is the path by itself and two or more are `name<TAB>path`, which
// is measured and is a rule about how many were asked for rather than about
// the letter. A name the table does not hold is the dialect's not-found
// wording at status 1, and the rest of the operands are still answered.
//
// asCommands is `-l` given beside it, which replaces both shapes with the
// line that would put the entry back.
func (r *Runner) hashReportPaths(names []string, asCommands bool) int {
	if len(names) == 0 {
		return r.hashLetterNeedsAName('t')
	}
	status := 0
	for _, name := range names {
		path, ok := r.hashedCommandPath(name)
		if !ok {
			r.diagf("%s\n", Wording(r.diag().HashNotFound, "hash: %[1]s: not found", name))
			status = 1
			continue
		}
		// A lookup the table answered, so it counts — see hashCommandHit.
		r.hashCommandHit(name)
		if asCommands {
			r.printf("%s\n", hashAsCommand(name, path))
			continue
		}
		if r.runnable(r.absolute(path)) == nil {
			path = r.reportedHashed(path)
		}
		if len(names) == 1 {
			r.printf("%s\n", path)
			continue
		}
		r.printf("%s\t%s\n", name, path)
	}
	return status
}

// hashForget is `-d`: one name out of the table, where `-r` is all of them.
func (r *Runner) hashForget(names []string) int {
	if len(names) == 0 {
		return r.hashLetterNeedsAName('d')
	}
	status := 0
	for _, name := range names {
		if r.forgetHashedCommand(name) {
			continue
		}
		// A name with a slash in it cannot be in the table, and the shell
		// that passes over such an operand when hashing passes over it
		// when forgetting too: measured 2026-10-03 on bash 5.3.20, `hash -d
		// a/b`, `hash -d /tmp` and `hash -d nd=/tmp` are silent at 0 where
		// `hash -d zz` and `hash -d a=b` say `not found` at 1. See
		// Semantics.HashIgnoresAnOperandWithASlash.
		if strings.ContainsRune(name, '/') && r.ask(r.sem().HashIgnoresAnOperandWithASlash,
			"`hash` passing over an operand written with a slash") {
			continue
		}
		if r.unspecified {
			return r.status
		}
		r.diagf("%s\n", Wording(r.diag().HashNotFound, "hash: %[1]s: not found", name))
		status = 1
	}
	return status
}

// hashLetterNeedsAName is `-d` or `-t` with nothing to apply it to.
//
// The shared "option requires an argument" wording, and **1 rather than the
// bad-option status**: measured, `hash -t` answers 1 and prints no usage line
// where `hash -p` answers 2 and prints one. The two are different shapes —
// `-p` takes a word of its own, while these two take the operands — so they
// fail differently, and the usage line follows the letter that has an
// argument rather than the letter that is missing one.
func (r *Runner) hashLetterNeedsAName(letter byte) int {
	d := r.diag()
	r.complainAboutOption("hash", "%s\n", Wording(d.OptionNeedsArgument,
		"%[1]s: -%[2]s: option requires an argument",
		r.builtinComplaintName("hash"), string(letter)))
	return 1
}

// printCommandHash writes the table, in this dialect's shape.
//
// `asCommands` is `-l`, whose whole point is that its output can be pasted
// back — and whose empty case prints *nothing*, where the bare listing
// announces itself in the one dialect that has words for it.
func (r *Runner) printCommandHash(asCommands bool) {
	names := r.hashedCommandNames()
	if r.unspecified {
		return
	}
	if len(names) == 0 {
		if asCommands {
			return
		}
		// One dialect announces the empty table, on standard output.
		if w := r.diag().HashEmptyTable; w != "" {
			r.printf("%s\n", w)
		}
		return
	}
	if asCommands {
		for _, name := range names {
			r.printf("%s\n", hashAsCommand(name, r.cmdHash[name].path))
		}
		return
	}
	if r.diag().HashListing == HashListingHitsAndPath {
		r.printf("hits\tcommand\n")
	}
	for _, name := range names {
		r.printHashEntry(name)
	}
}

// hashAsCommand is one entry written as the command that would put it back,
// which is what `-l` is for. `builtin` in front of it, so a function of the
// same name cannot intercept the line when it is pasted back.
func hashAsCommand(name, path string) string {
	return "builtin hash -p " + path + " " + name
}

// hashLetterD is whether `-d` is a letter this dialect has, which is two
// different questions with one answer: the letter is in the set if it forgets
// a name *or* if it names a directory, and no dialect does both. Written this
// way so a dialect answering only the second does not have to claim the first
// as well (#2191).
func (r *Runner) hashLetterD() Answer {
	if r.sem().HashDefinesANamedDirectory == Yes || r.sem().HashForgetsOneName == Yes {
		return Yes
	}
	if r.sem().HashDefinesANamedDirectory == No && r.sem().HashForgetsOneName == No {
		return No
	}
	return Unspecified
}

// hashNamedDirs is `hash -d` in the dialect where the letter names a
// directory rather than forgetting a command.
//
// Three shapes, measured on zsh 5.9.2, 2026-09-14 — see
// Semantics.HashDefinesANamedDirectory for the table:
//
//	hash -d name=dir …   define, quietly
//	hash -d name …       ask; silent when it is there, a complaint at 1 when
//	                     it is not
//	hash -d              list, sorted by name; `-L` writes the command back
//	hash -d -r           empty the table
//
// `-r` with an operand is `too many arguments` there, and the table is left
// alone — so the clearing and the defining are not two things one call may do.
//
// verbose is `-v`, which reports each operand this call answered — a define or
// a query that found one.
//
// **Its shape is the plain one whatever `-L` says**, and that is measured
// rather than inherited from the listing beside it: on zsh 5.9.2, `hash -dvL
// a=/tmp` writes `a=/tmp` while `hash -dL` with no operand writes `hash -d
// a=/tmp`. So `-L` shapes a *listing* and the per-operand report is not one.
func (r *Runner) hashNamedDirs(args []string, asCommands, clearAll, patterns, verbose bool) int {
	if patterns {
		// The operands are patterns and the command is a listing, whatever
		// they look like: measured, `hash -dm foo=/tmp` adds nothing and
		// `hash -dm` with no operand writes nothing rather than the table.
		status := 0
		for _, pattern := range args {
			if r.refusedSelectionPattern(pattern) {
				status = 1
				continue
			}
			o := r.patternOpts(pattern)
			for _, name := range r.namedDirNames() {
				if matchPattern(pattern, name, o) {
					r.printNamedDir(name, asCommands)
				}
			}
		}
		return status
	}
	if clearAll {
		if len(args) > 0 {
			r.builtinUsageLine("hash")
			return orDefault(r.diag().BuiltinBadOptionStatus, 2)
		}
		r.namedDirs = nil
		return 0
	}
	if len(args) == 0 {
		for _, name := range r.namedDirNames() {
			r.printNamedDir(name, asCommands)
		}
		return 0
	}
	status := 0
	for _, arg := range args {
		name, dir, isAssignment := strings.Cut(arg, "=")
		if !isAssignment {
			// A name on its own asks after an entry rather than making one.
			if _, ok := r.namedDir(name); !ok {
				r.diagf("%s\n", Wording(r.diag().HashNamedDirNotFound,
					"hash: no such directory name: %[1]s", name))
				status = 1
				continue
			}
			// A query that found one is an operand this call answered, so
			// `-v` reports it: measured, `hash -d a=/tmp; hash -dv a` writes
			// `a=/tmp` although nothing was added.
			if verbose {
				r.printNamedDir(name, false)
			}
			continue
		}
		if !validNamedDirName(name) {
			// The *name*, not the word it was written in: measured,
			// `hash -d a/b=/tmp` blames `a/b`.
			r.diagf("%s\n", Wording(r.diag().HashNamedDirBadName,
				"hash: invalid character in directory name: %[1]s", name))
			status = 1
			continue
		}
		// A named directory is a hash entry too, as restricted mode reads
		// it: measured 2026-10-02 on zsh 5.9.2, `hash -d foo=/tmp` in the
		// mode is `restricted: /tmp` at 1 (#5155).
		if r.restricted && r.diag().RestrictedHashPath != "" {
			r.diagf("%s\n", Wording(r.diag().RestrictedHashPath, "restricted: %[1]s", dir))
			status = restrictedStatus
			continue
		}
		r.putNamedDir(name, dir)
		if verbose {
			r.printNamedDir(name, false)
		}
	}
	return status
}

// printNamedDir writes one named-directory entry, in whichever of the two
// shapes the letters asked for. One function rather than the same two lines
// in each of the listings, so the bare form, `-L` and `-m` cannot drift.
func (r *Runner) printNamedDir(name string, asCommands bool) {
	if asCommands {
		r.printf("hash -d %s=%s\n", name, namedDirValue(r.namedDirs[name]))
		return
	}
	r.printf("%s=%s\n", name, namedDirValue(r.namedDirs[name]))
}

// hashMatchingListing is `hash -m`: the command table narrowed to the entries
// a pattern reaches.
//
// Per pattern and sorted within each, which is measured — `hash -m 'f*' 'b*'`
// over three entries writes the `f` one first and the two `b` ones after it,
// where the bare listing writes all three in one sorted run. The same shape
// `typeset -m` and `functions -m` write, and for the same reason: the operand
// list is the order the answer is in.
//
// A pattern that matches nothing contributes nothing and the status is 0,
// which is what separates this from a name that resolves to nothing: a
// pattern is a question about the table rather than about a command.
//
// A pattern this engine cannot read is silently no match, where zsh writes
// `bad pattern : [` at 1. That is not this letter's gap — `typeset -m '['`
// and `functions -m '['` answer the same way here, and the wording belongs to
// all three at once.
func (r *Runner) hashMatchingListing(patterns []string) int {
	status := 0
	for _, pattern := range patterns {
		if r.refusedSelectionPattern(pattern) {
			status = 1
			continue
		}
		o := r.patternOpts(pattern)
		for _, name := range r.hashedCommandNames() {
			if r.unspecified {
				return r.status
			}
			if matchPattern(pattern, name, o) {
				r.printHashEntry(name)
			}
		}
	}
	return status
}

// printHashEntry writes one command-table entry in the dialect's own shape,
// which the bare listing and `-m` share. The hits-and-path shape's header is
// the listing's and not the entry's, so it is not written here.
func (r *Runner) printHashEntry(name string) {
	e := r.cmdHash[name]
	switch r.diag().HashListing {
	case HashListingHitsAndPath:
		r.printf("%4d\t%s\n", r.hashedHits(name, e), e.path)
	case HashListingNameEqualsPath:
		r.printf("%s=%s\n", name, r.listedHashPath(name, e))
	default:
		r.printf("%s\n", e.path)
	}
}

// hashFound is an explicit `hash name`: the search a run would make, and the
// entry it leaves, reporting whether there was one.
//
// Zero hits, not one: an explicit `hash ls` after `ls` has run puts the count
// back to 0 in the one dialect that shows it. And the hit as the dialect
// spells it, which is what a run remembers — this wrote the absolute path, so
// `PATH=b3; hash qq` listed `$PWD/b3/qq` where the panel lists what `qq`
// running would have left (#6069). An entry already in the table keeps what
// it holds, and in the dialect whose table holds only absolute entries a hit
// only a relative entry has is no hit at all.
func (r *Runner) hashFound(name string, pathname bool) bool {
	// Owned before the entry is read, so what is set aside carries the hits
	// counted beside a shared table. See countSharedHit.
	r.ownCommandHash()
	if old, had := r.cmdHash[name]; had && !pathname &&
		r.ask(r.sem().HashNameSearchesAgain, "an explicit `hash name` searching PATH again for a remembered name") {
		// The entry is set aside rather than trusted, so the search below
		// is PATH's answer; and it is put back if PATH has none, so a miss
		// leaves the table as it found it. See Semantics.HashNameSearchesAgain.
		order := slices.Clone(r.cmdHashOrder)
		r.forgetHashedCommand(name)
		if r.hashFound(name, pathname) {
			return true
		}
		r.ownCommandHash()
		r.cmdHash[name] = old
		r.cmdHashOrder = order
		return false
	}
	path, spelled, written, err := r.lookPathSpelled(name)
	if err != nil {
		return false
	}
	e, had := r.cmdHash[name]
	switch {
	case pathname:
		r.putHashedCommand(name, path, 0)
	case had:
		r.putHashedHit(name, e.path, e.written, 0)
	default:
		kept, keptWritten, ok := r.tableHit(name, spelled, written)
		if !ok {
			return false
		}
		r.putHashedHit(name, kept, keptWritten, 0)
	}
	return true
}
