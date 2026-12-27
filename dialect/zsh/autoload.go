// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/blairham/sh/dialect/zsh/internal/gatedfs"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// `autoload` marks a name to be defined from `$fpath` the first time it is
// called.
//
// Measured 2026-09-06 against zsh 5.9.2 under `env -i` with a scratch HOME
// and no startup files. It was `no such builtin: autoload`, and the line a
// real plugin manager writes is
//
//	builtin autoload -Uz is-at-least
//	is-at-least 5.1 && ZI[NEW_AUTOLOAD]=1
//
// so the refusal cost two lines: the declaration and then the call.
//
// **The name becomes a function immediately**, before anything is read.
// Measured: `autoload -Uz myfunc` is silent and 0, and `whence -w myfunc`
// answers `myfunc: function` at once — the stub *is* the record, which is
// why nothing here keeps a separate list of pending names. Calling it is
// what searches `$fpath`, and a name whose file is not there fails **at the
// call**, not at the declaration:
//
//	autoload -Uz nosuchfn      # 0, silent
//	nosuchfn                   # nosuchfn: function definition file not found, 1
//
// The file's contents become the function's *body*, so its `$*` is the
// call's arguments and a second call runs the loaded body rather than
// searching again.
//
// The one place this shows its own workings is `functions NAME` on a name
// that has not been called yet, and what stands there is **the letters the
// declaration was given, recorded**. Measured 2026-09-10 on zsh 5.9.2 with a
// file for `f1` on `$fpath` and the name never called:
//
//	autoload -Uz f1     f1 () {\n\t# undefined\n\tbuiltin autoload -XUz\n}
//	autoload -zU f1     the same — the order is canonical, not the one written
//	autoload -UU f1     builtin autoload -XU — and the letters are a set
//	autoload    f1      builtin autoload -X
//	autoload -r  f1     builtin autoload -X /the/dir/it/resolved/in
//	autoload -RUz f1    builtin autoload -XUz /the/dir/it/resolved/in
//
// so `-X` there is not decoration: it is the same builtin, called with no
// name, acting on the function it is running inside — which is exactly what
// autoloadResolveNow already does for a hand-written `-X`, and the directory
// operand is the `-r` half of that. The stub is therefore the real thing
// rather than a text arranged to look like it: it runs, it is what a script
// reads back, and the two cannot drift apart because there is only one of
// them.
//
// It was `builtin autoload +X NAME && NAME "$@"` — a re-exec written out
// longhand — which behaved correctly and read as something no zsh ever wrote.
// That is not only cosmetic. A completion dump names every autoloaded
// completion function, and the thing that reads a stub back is a *script*
// (#1697).
//
// Two more things the same measurement settles, and both are why the text
// here is not simply printed from the tree:
//
//   - `# undefined` is not a comment in the body. A function written by hand
//     with that line first lists without it, because a listing is printed
//     from the tree and the tree holds no comments. It is the shell saying
//     what the function is, which is why it arrives through
//     interp.Runner.SetUndefinedFunctions rather than through the body.
//   - `$functions[f1]` is a *third* text: `builtin autoload -XU`, with no
//     indentation, no `# undefined`, and neither the emulation letter nor the
//     directory. See zshFunctionsView.

// autoloadStubPrefix opens every stub: the builtin, and the letter that means
// "act on the function you are running inside".
const autoloadStubPrefix = "builtin autoload -X"

// autoloadUnimplemented are the letters zsh has and this shell does not. The
// ones it does have are the cases of autoloadOptions' switch.
//
// zsh's set, measured a letter at a time against all fifty-two: it has
// `d k m r R t T U w W X z` and refuses every other one as `bad option`. So
// the split here is between the five that say something this engine can
// answer and the seven that do not:
//
//   - `-U` suppresses alias expansion while the file is read and `-z` picks
//     zsh-style parsing. Neither changes what this shell *does*: an
//     autoloaded file is parsed with this shell's own grammar, which is
//     zsh's, and aliases are not expanded in it either way. Accepted rather
//     than refused because every real script writes `-Uz` and refusing it
//     would fail the line for a distinction with no effect here — and
//     **recorded**, because the stub is the letters and a script reads them
//     back off it.
//   - `-X` and `+X` resolve now rather than at the call.
//   - `-r` and `-R` fix the *path* now rather than at the call. See
//     autoloadFixPath for what the two of them are measured to do and how
//     they differ from each other.
//   - `-k` is the ksh style: the file is *run* and is expected to define the
//     function itself. See autoloadKshStyle.
//   - `-t`/`-T` (trace this function), `-d`/`-m` (pattern forms), `-w`/`-W`
//     (read a compiled `.zwc` file) are named as missing.
//     Each is a thing this shell does not do, and a builtin that took the
//     letter and dropped it would read as one that did.
const autoloadUnimplemented = "mtTwW"

func registerAutoload(r *interp.Runner) {
	r.Register("autoload", autoloadBuiltin)
	// A listing is not the body printed back for a name still waiting to be
	// defined — see the note above autoloadStubPrefix, and
	// interp.Runner.SetUndefinedFunctions for the seam.
	// `typeset -f` with `-u` or `-U` is this same declaration under the
	// declaration builtin's word — see autoloadFromDeclaration, and
	// Semantics.FunctionLettersThatMarkUndefined for which letters say so.
	r.SetFunctionMarkedUndefined(func(_ *interp.Runner, names []string, letters string, remove bool) int {
		if remove {
			// Unreachable here and answered anyway: `typeset +fu nm` is
			// `invalid option(s)` in this shell, and the refusal is raised
			// in front of this hook — see Diagnostics.MarkingUnderPlusRefusal.
			// A silent 0 rather than a mark being taken off, because this
			// shell has no plus form for one to be taken off by.
			return 0
		}
		return autoloadFromDeclaration(r, names, letters)
	})
	r.SetUndefinedFunctions(func(name string) (string, bool) {
		line, ok := autoloadStubLine(r, name)
		if !ok {
			return "", false
		}
		indent := FunctionLayout().Indent
		return "{\n" + indent + "# undefined\n" + indent + line + "\n}", true
	})
	// Where a stub whose file is already fixed — by `-r`/`-R`, or by an
	// absolute path as the name — will be read from: the file `type` names
	// (#6155).
	r.SetUndefinedFunctionFiles(func(name string) (string, bool) {
		// The file `${functions_source[name]}` answers for a stub — one
		// record, so the sentence and the parameter cannot disagree.
		return autoloadFixedPath(r, name)
	})
	// The reading half of the same declaration: `functions -u` and
	// `typeset -fu` with no operands are the *listing* a bare `autoload`
	// writes, narrowed by which letters were asked for. See autoloadMarked,
	// which is the one population both routes walk.
	r.SetMarkedFunctions(func(_ *interp.Runner, letters string) []string {
		return autoloadMarked(r, letters)
	})
}

// autoloadMarked is the names a listing narrowed by the marking letters asks
// for: the functions still waiting to be defined, and for `U` only those
// whose stub carries that letter.
//
// It is the population a bare `autoload` writes out and the population
// `functions -u` writes out, because they are the same listing — measured
// 2026-09-12 on zsh 5.9.2, byte for byte — and the issue that asked for the
// letter (#1996) asked for exactly that rather than for a second walk. A
// second helper omitting what the first one carries is the failure this tree
// keeps making, so `autoloadListing` reads this too.
//
// The letters are a union: `functions -uU` writes what `functions -u` writes,
// not what `functions -U` writes.
func autoloadMarked(r *interp.Runner, letters string) []string {
	var names []string
	for _, name := range r.FuncNames() {
		line, ok := autoloadStubLine(r, name)
		if !ok {
			continue
		}
		if !autoloadStubHoldsAny(line, letters) {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// autoloadStubHoldsAny reports whether a stub holds any of the marks the
// letters name.
//
// `u` is the mark every stub holds — it is what "waiting to be defined"
// *is*, and reaching here at all has already established it. `U` is recorded
// on the stub, so it is read back off the stub rather than kept a second
// time: two records of one fact is how they come to disagree, which is the
// argument autoloadMark already makes for writing the stub in one place.
func autoloadStubHoldsAny(line, letters string) bool {
	for _, c := range letters {
		switch c {
		case 'u':
			return true
		case 'U':
			if strings.HasPrefix(line, autoloadStubPrefix+"U") {
				return true
			}
		}
	}
	return false
}

// autoloadOpts is what the letters asked for.
type autoloadOpts struct {
	// keepAliases is `-U`: the letter that **suppresses** alias expansion
	// while the function file is read, so a word the table would have
	// replaced survives into the body as it was written. Measured 2026-09-11
	// on zsh 5.9.2 from a script file, with `alias myalias='print -r -- X'`
	// and a file for `af` holding the one word `myalias`:
	//
	//	autoload -Uz af    af:1: command not found: myalias
	//	autoload -z  af    X
	//	autoload     af    X
	//
	// The route matters as well as the letter — see
	// syntax.Dialect.ExpandAliases, which is `RouteFromScriptFile |
	// RouteOnStandardInput` here, so under `-c` nothing expands either way.
	// The runner answers both halves at once through
	// interp.Runner.ExpandingAlias, which is what a file read *without* the
	// letter is parsed with.
	//
	// It is read where the file is read rather than where the declaration is
	// written, because those are two different moments: the letters are
	// recorded in the stub and come back through this builtin when the call
	// resolves it, so the alias table consulted is the one live at the call.
	// Measured — `unalias myalias` between the declaration and the call
	// leaves `command not found: myalias`.
	keepAliases bool
	// zshParse is `-z`, which does not change what this shell does — every
	// autoloaded file is parsed with this grammar — but is *recorded*,
	// because the stub a declaration writes is the letters it was given and a
	// script reads them back. See autoloadStubPrefix.
	zshParse bool
	// kshStyle is `-k`: the file is run and defines the function, rather
	// than being its body. Recorded in the stub like the two above, which is
	// how the call learns it. See autoloadKshStyle.
	kshStyle bool
	// now is `-X` or `+X`: resolve at once instead of at the call.
	now bool
	// plus records which sign `X` was written with, because they name
	// different things: `+X NAME` resolves the name given, and `-X` with no
	// name resolves the function it is running inside.
	plus bool
	// fixPath is `-r` or `-R`: search `$fpath` at the declaration and record
	// the path the name resolved to, rather than searching at the call.
	fixPath bool
	// strict is the `R` of the pair, which reports a name it cannot find at
	// once where `-r` says nothing and leaves the search for the call.
	strict bool
	// orDefault is `-d`: a name given a directory falls back to `$fpath`
	// when the file is not there. Measured 2026-10-02 on zsh 5.9.2 (#5148):
	// `fpath=(.); autoload -dUz $PWD/extra/def; def` runs `./def` where
	// the same line without the letter is `def: function definition file
	// not found`. The stub records it as `c` — `autoload -dUz /x/def`
	// lists `builtin autoload -XUzc /x` — so both letters set it.
	orDefault bool
	// byHand is a `-X` the script wrote inside a function of its own, as
	// against the one a generated stub runs. See autoloadFileNotFound.
	byHand bool
}

func autoloadBuiltin(r *interp.Runner, ctx context.Context, args []string) int {
	opts, rest, code := autoloadOptions(r, args)
	if code != 0 {
		return code
	}
	if opts.now {
		return autoloadResolveNow(r, ctx, opts, rest)
	}
	if len(rest) == 0 {
		return autoloadListing(r)
	}
	return autoloadMark(r, rest, opts)
}

// autoloadMark writes the stub over each name, which is the whole of what a
// declaration does: the name becomes a function at once and the search
// happens at the call.
//
// Its own function because this shell spells the same declaration twice.
// `typeset -f` with `-u` or `-U` is `autoload` under a second word — measured
// 2026-09-12 on zsh 5.9.2, `typeset -fu nm` leaves the same stub `autoload
// nm` leaves and `typeset -fUz nm` the same one `autoload -Uz nm` leaves — so
// the two words share this rather than each writing a stub of their own. See
// autoloadFromDeclaration, which is the seam interp reaches it by.
func autoloadMark(r *interp.Runner, names []string, opts autoloadOpts) int {
	status := 0
	// One batch per stub text, because a line of names nearly always gives
	// every one of them the same stub, and reading that stub once per name
	// was most of what a completion dump's `autoload -Uz` line cost. See
	// interp.FunctionBatch.
	var batches map[string]*interp.FunctionBatch
	for _, name := range names {
		// An absolute path names its file: the function is the file's
		// base name, loaded from exactly there. See autoloadAbsolute.
		file, dirOfFile, absolute := autoloadAbsolute(name)
		if absolute {
			name = file[len(dirOfFile)+1:]
		}
		if autoloadDefined(r, name) {
			// Already a function, so there is nothing to mark: measured,
			// `myfn() { echo body; }; autoload -Uz myfn; myfn` runs the body
			// and is 0, with a file for `myfn` on `$fpath` or without one,
			// and the name does not appear in the bare listing afterwards.
			//
			// It matters more than the corner suggests. A real startup file
			// declares a name it may already have — a plugin manager's
			// `builtin autoload -Uz is-at-least` runs again on every reload —
			// and a declaration that replaced the definition with a stub
			// turned a working function into `function definition file not
			// found` at the next call. The stub is the record, so writing one
			// over a real body is not a note about the name, it is losing it.
			continue
		}
		// The path is fixed *before* the stub is written, because a fixed
		// path is part of the stub: `autoload -r f` lists as
		// `builtin autoload -X <dir>`, so the search has to have happened
		// for there to be a directory to write. A plain declaration says
		// "search at the call" instead — for a name not already waiting, since one
		// that is keeps the directory it was given. See autoloadMergeStub.
		// A name already waiting keeps what it was given and gains what
		// this line adds — its directory included, whichever way it got one.
		// See autoloadMergeStub.
		opts := opts
		oldDir, waiting := autoloadMergeStub(r, name, &opts)
		dir := ""
		if waiting && oldDir != "" && !absolute {
			dir = oldDir
		} else if absolute {
			autoloadRecordPath(r, name, file)
			dir = dirOfFile
		} else if opts.fixPath {
			code, path := autoloadFixPath(r, name, opts.strict)
			if code != 0 {
				// Carried rather than returned, because `autoload -R a b`
				// has two names to answer for and stopping at the first
				// would leave the second undeclared. zsh ends the script
				// here instead; that is the same difference `autoloadBad`
				// records, and for the same reason.
				status = code
			}
			dir = path
		} else {
			autoloadForgetPath(r, name)
		}
		stub := autoloadStub(opts, dir)
		batch := batches[stub]
		if batch == nil {
			if batches == nil {
				batches = map[string]*interp.FunctionBatch{}
			}
			batch = r.FunctionBatch(stub)
			batches[stub] = batch
		}
		if !batch.Define(name) {
			// The stub is this file's own text, so a name it cannot be
			// written around is a name that is not a name.
			r.Diagnosef("not valid in this context: %s\n", name)
			return 1
		}
		autoloadRecord(r, name)
	}
	return status
}

// functionsCopying is `functions` with its `-c OLD NEW`: NEW becomes a copy
// of OLD, and an OLD still waiting to be loaded is loaded first, in place.
// Measured 2026-10-02 on zsh 5.9.2 under `-f` (#5148):
//
//	functions -c tbc_auto nc        both list the file's body afterwards
//	functions -c nosuch x           functions: no such function: nosuch, 1
//	functions -c f, functions -c f a b   functions: -c: requires two arguments, 1
//	functions -c f g                g replaced
//	functions -c missing_stub x     missing_stub: function definition file
//	                                not found, at the line, 1
func functionsCopying(base interp.Builtin) interp.Builtin {
	return func(r *interp.Runner, ctx context.Context, args []string) int {
		if len(args) == 0 || args[0] != "-c" {
			return base(r, ctx, args)
		}
		rest := args[1:]
		if len(rest) != 2 {
			r.Diagnosef("-c: requires two arguments\n")
			return 1
		}
		from, to := rest[0], rest[1]
		if autoloadPending(r, from) {
			var opts autoloadOpts
			dir, _ := autoloadMergeStub(r, from, &opts)
			var dirs []string
			if dir != "" {
				dirs = []string{dir}
			}
			if code := autoloadResolveIn(r, from, dirs, opts, false); code != 0 {
				return code
			}
		}
		if !r.CopyFunction(from, to) {
			r.Diagnosef("no such function: %s\n", from)
			return 1
		}
		return 0
	}
}

// autoloadMergeStub folds a pending stub's letters into opts and returns its
// directory, for a name declared again while it waits. Measured 2026-10-02 on
// zsh 5.9.2 (#5148):
//
//	autoload -Uz /p/spec; autoload spec       still -XUz /p, and loads from /p
//	autoload -r def; autoload def             still -X /p
//	autoload -Uz q; autoload -k q             -XUk — z and k replace each other
//	autoload -Uz /p/spec2; autoload -r spec2  still -XUz /p
//
// so the letters accumulate, the style letter is the newest one written, and
// a directory once given is not taken back by a line that gives none.
func autoloadMergeStub(r *interp.Runner, name string, opts *autoloadOpts) (dir string, waiting bool) {
	line, ok := autoloadStubLine(r, name)
	if !ok {
		return "", false
	}
	rest := strings.TrimPrefix(line, autoloadStubPrefix)
	letters, word, _ := strings.Cut(rest, " ")
	for _, c := range letters {
		switch c {
		case 'U':
			opts.keepAliases = true
		case 'z':
			if !opts.kshStyle {
				opts.zshParse = true
			}
		case 'k':
			if !opts.zshParse {
				opts.kshStyle = true
			}
		case 'c':
			opts.orDefault = true
		}
	}
	word = strings.TrimSpace(word)
	if strings.HasPrefix(word, "'") && strings.HasSuffix(word, "'") && len(word) >= 2 {
		word = strings.ReplaceAll(word[1:len(word)-1], `'\''`, "'")
	}
	return word, true
}

// autoloadFromDeclaration is `typeset -f` with the marking letters: this
// shell's *other* spelling of `autoload`, reached through
// interp.Runner.SetFunctionMarkedUndefined.
//
// Measured 2026-09-12 on zsh 5.9.2, `env -i` and `-f`, reading each stub back
// with `functions nm`:
//
//	typeset -fu nm     builtin autoload -X      the same as `autoload nm`
//	typeset -fU nm     builtin autoload -XU     the same as `autoload -U nm`
//	typeset -fuz nm    builtin autoload -Xz
//	typeset -fUz nm    builtin autoload -XUz
//	typeset -fuU nm    builtin autoload -XU     the letters are a set
//	typeset -fz nm     nothing at all — `z` alone marks nobody
//	typeset -fu        nothing at all, 0 — no operands, nothing to mark
//	f(){ :; }; typeset -fu f   the body stands; a definition is not replaced
//
// So `u` and `U` both mean "mark", `U` and `z` are recorded on the stub, and
// everything else about it — the guard over a name already defined, the
// forgotten fixed path, the stub's canonical letter order — is autoloadMark's
// and deliberately not written twice. The two words reaching one function is
// what keeps them from drifting: a stub is the record, and two records of the
// same thing is how they come to disagree.
func autoloadFromDeclaration(r *interp.Runner, names []string, letters string) int {
	var opts autoloadOpts
	for _, c := range letters {
		switch c {
		case 'U':
			opts.keepAliases = true
		case 'z':
			opts.zshParse = true
		case 'k':
			opts.kshStyle = true
		}
		// `u` is the letter that got the line here and says nothing more; any
		// other letter the declaration's own parser accepted is not part of
		// this spelling and is left alone rather than guessed at.
	}
	return autoloadMark(r, names, opts)
}

// autoloadDefined reports whether a name is already a function this builtin
// must leave alone — one with a body of its own rather than one of the stubs
// this builtin wrote.
//
// The exception is the whole of why this is not `FunctionText(name)`: a name
// waiting to be defined *is* a function already — the stub is the record —
// so a guard that did not know the difference would refuse every second
// declaration of the same name, and turn the stub a plugin manager rewrites
// on every reload into a function nothing can load.
func autoloadDefined(r *interp.Runner, name string) bool {
	if _, ok := r.FunctionText(name); !ok {
		return false
	}
	return !autoloadPending(r, name)
}

// autoloadStub is the body a name is given until it is called: the letters the
// declaration was given, in zsh's canonical order, and the directory a `-r`
// or `-R` settled on.
//
// The order is the shell's and not the one written — measured, `-zU` and `-Uz`
// both list as `-XUz` — and repeated letters collapse, because what is
// recorded is a set. Only the two letters this builtin implements can reach
// here; `-t` and the rest are refused as unimplemented before a stub is
// written, which is why there is no case for them.
func autoloadStub(opts autoloadOpts, dir string) string {
	body := autoloadStubPrefix
	if opts.keepAliases {
		body += "U"
	}
	if opts.zshParse {
		body += "z"
	}
	if opts.kshStyle {
		body += "k"
	}
	if opts.orDefault {
		body += "c"
	}
	if dir != "" {
		body += " " + autoloadStubWord(dir)
	}
	return body
}

// autoloadStubWord is a directory as the stub writes it.
//
// zsh writes the recorded string with nothing done to it, and this does the
// same for every path that survives being read back — which is the whole of
// what a path on `$fpath` normally is. A path holding something the grammar
// would take apart is single-quoted instead, and that is a deliberate
// divergence in a corner the measurement does not reach: the stub is a body
// this shell runs, so a `$fpath` entry with a space in it must not become two
// operands and `autoload: -X: too many arguments` at the first call.
func autoloadStubWord(dir string) string {
	if dir != "" && strings.IndexFunc(dir, autoloadStubNeedsQuoting) < 0 {
		return dir
	}
	return "'" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
}

// autoloadStubNeedsQuoting reports whether one character of a path would not
// survive being read back as a bare word.
func autoloadStubNeedsQuoting(c rune) bool {
	switch {
	case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		return false
	case c == '/', c == '.', c == '_', c == '-', c == '+', c == ':', c == '@',
		c == '%', c == ',':
		return false
	}
	return true
}

// autoloadStubLine is the stub a name currently holds, as one line and with
// the listing's indentation taken off — the text `# undefined` stands above
// and the text `$functions` reduces. A name that is not waiting to be defined
// has no stub.
func autoloadStubLine(r *interp.Runner, name string) (string, bool) {
	if !autoloadPending(r, name) {
		return "", false
	}
	body, ok := r.FunctionBodyText(name)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(body), true
}

// autoloadBodyValue is what `$functions` holds for a name still waiting to be
// defined, which is a third text again and measured rather than derived:
// `autoload -Uz f1` lists as `builtin autoload -XUz` and reads back through
// the association as `builtin autoload -XU`, with no indentation, no
// `# undefined`, and no directory however the declaration was written.
//
// So the emulation letter and the operand come off, and `-U` stays.
func autoloadBodyValue(r *interp.Runner, name string) (string, bool) {
	line, ok := autoloadStubLine(r, name)
	if !ok {
		return "", false
	}
	fields := strings.Fields(line)
	if len(fields) < 3 {
		// `builtin autoload -X` with nothing after it, which is a plain
		// declaration and already the value.
		return line, true
	}
	return fields[0] + " " + fields[1] + " " + strings.TrimSuffix(fields[2], "z"), true
}

// autoloadOptions reads the leading option words. The plus sign is an option
// here as much as the minus, which is the shape `typeset` has and no other
// builtin outside the declarations.
func autoloadOptions(r *interp.Runner, args []string) (opts autoloadOpts, rest []string, code int) {
	if code := autoloadStyleConflict(r, autoloadOptionLetters(args)); code != 0 {
		return opts, nil, code
	}
	rest = args
	for len(rest) > 0 && len(rest[0]) > 1 &&
		(strings.HasPrefix(rest[0], "-") || strings.HasPrefix(rest[0], "+")) {
		word := rest[0]
		rest = rest[1:]
		if word == "--" {
			break
		}
		plus := word[0] == '+'
		for i := 1; i < len(word); i++ {
			letter := word[i]
			switch {
			case letter == 'X':
				opts.now, opts.plus = true, plus
			case letter == 'r' || letter == 'R':
				// Both fix the path; only `R` complains about a name it
				// cannot fix one for, so a word writing both — which no
				// real script does, but the letters permit — is the
				// stricter of the two.
				opts.fixPath = true
				opts.strict = opts.strict || letter == 'R'
			case letter == 'U':
				// Accepted and recorded rather than accepted and dropped:
				// this shell answers `-U` by parsing the way it already
				// parses, and the stub still has to say it was asked for.
				opts.keepAliases = true
			case letter == 'z':
				opts.zshParse = true
			case letter == 'k':
				opts.kshStyle = true
			case letter == 'd' || letter == 'c':
				opts.orDefault = true
			case strings.IndexByte(autoloadUnimplemented, letter) >= 0:
				r.Diagnosef("-%c is not implemented yet\n", letter)
				return opts, nil, 1
			default:
				r.Diagnosef("bad option: -%c\n", letter)
				return opts, nil, 1
			}
		}
	}
	return opts, rest, 0
}

// autoloadOptionLetters is every letter the leading option words carried,
// read the way autoloadOptions reads them and with the signs dropped.
//
// A second walk of the same words rather than a field filled in by the first,
// because what it feeds is a refusal of a *pair* — and the pair has to be
// refused before either letter is read on its own, which is the one thing the
// reading loop cannot do while it is still reading. See autoloadStyleConflict.
func autoloadOptionLetters(args []string) string {
	letters := ""
	for len(args) > 0 && len(args[0]) > 1 &&
		(strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[0], "+")) {
		word := args[0]
		args = args[1:]
		if word == "--" {
			break
		}
		letters += word[1:]
	}
	return letters
}

// autoloadStyleConflict refuses the two autoload *styles* written on one line.
//
// `-z` is zsh's — the file **is** the body — and `-k` is ksh's, where the file
// is sourced and is expected to define the function itself. They are
// mutually exclusive, and zsh says so before it says anything about either
// letter. Measured 2026-09-12 on zsh 5.9.2:
//
//	autoload -k kf      st=0, silent, and the stub records `-Xk`
//	autoload -Uzk kf    zsh:autoload:1: invalid option(s)   st=1
//	autoload -zk kf     the same
//	autoload -kz kf     the same — the order does not matter
//	autoload -kU kf     st=0, and the stub records `-XUk`
//
// `-k` alone was refused by name here until the ksh style was built (#5140).
// What was wrong before that was the *pair*: `-Uzk` met the by-name refusal, which is this
// implementation confessing to something zsh itself rejects, and `add-zsh-hook`
// hands its letters straight to `autoload`, so the status reaches a caller
// (#2149).
func autoloadStyleConflict(r *interp.Runner, letters string) int {
	if strings.ContainsRune(letters, 'k') && strings.ContainsRune(letters, 'z') {
		r.Diagnosef("invalid option(s)\n")
		return 1
	}
	return 0
}

// autoloadResolveNow is `-X` and `+X`.
//
// The two signs name different things, measured: `+X NAME` resolves the name
// it is given, and `-X` with no name resolves the function it is running
// inside — which is what the stub uses, and which is `bad autoload` at the
// top level where there is no function to be inside of.
func autoloadResolveNow(r *interp.Runner, ctx context.Context, opts autoloadOpts, names []string) int {
	if !opts.plus {
		// `-X` names no *function*: it acts on the one it is running inside.
		// What it may take is a single **directory** to look in, which is
		// what a `-r` declaration's stub carries — measured on zsh 5.9.2
		// with `other/gf` and `fns/gf` both readable and `fpath=(fns)`:
		//
		//	gf() { builtin autoload -XU other; print "AFTER $?" }
		//	gf a b        OTHER body a b / AFTER 0
		//
		// so the operand wins over `$fpath` outright, and a directory with
		// no such file there is `gf: function definition file not found`
		// rather than a search that carries on. Two operands are
		// `autoload: -X: too many arguments`, and any operand at all at the
		// top level is `bad autoload` — there is no function for it to be
		// about, which is the failure that comes first.
		if len(names) > 1 {
			r.Diagnosef("-X: too many arguments\n")
			return 1
		}
		name, ok := autoloadEnclosingFunction(r)
		if !ok {
			return autoloadBad(r)
		}
		// Asked before the resolution, which is what makes the answer
		// meaningful: resolving replaces the body, so afterwards no name is
		// a pending stub any more. See autoloadRunResolved for what the
		// answer decides.
		stub := autoloadPending(r, name)
		if !opts.kshStyle && !opts.zshParse && kshAutoloadOn(r) {
			// Neither letter was given, so the option decides — as the
			// function is loaded, not as it was marked. Measured 2026-10-02
			// on zsh 5.9.2 with `fpath=(.)` and a file `foo` holding `echo foo
			// loaded; foo() { echo foo run $*; }`: `autoload foo; setopt
			// kshautoload; foo a` writes both lines, `setopt kshautoload;
			// autoload foo; unsetopt kshautoload; foo a` writes the first
			// alone, and `-z` under the option writes the first alone too
			// (#5155).
			opts.kshStyle = true
		}
		if opts.kshStyle {
			return autoloadKshStyle(r, ctx, name, names, opts, stub)
		}
		opts.byHand = !stub
		if code := autoloadResolveIn(r, name, names, opts, stub); code != 0 {
			return code
		}
		return autoloadRunResolved(r, ctx, name, stub)
	}
	if len(names) == 0 {
		// `+X` with nothing to resolve lists, the same as a bare
		// declaration — measured, `autoload +X` alone writes every stub out
		// exactly as `autoload` does.
		return autoloadListing(r)
	}
	status := 0
	for _, name := range names {
		// An absolute path names its file, as it does for the marking form
		// (#5392): the function is the base name, read from exactly there.
		// Measured 2026-10-05 on zsh 5.9.2, `autoload -Uz +X -- $PWD/fns/myh`
		// is 0 and leaves `myh is a shell function from …/fns/myh`, where
		// this searched `$fpath` for the whole path and found nothing (#6186).
		var dirs []string
		if file, dirOfFile, absolute := autoloadAbsolute(name); absolute {
			name, dirs = file[len(dirOfFile)+1:], []string{dirOfFile}
		}
		if autoloadDefined(r, name) {
			// A function that is already there is not resolved over, and the
			// refusal is silent: measured, `myfn() { echo body; }; autoload
			// -Uz +X myfn` is status 1 with nothing on either stream, and
			// `myfn` still runs its own body afterwards. A status rather than
			// silence because `+X` was asked to do something and did not.
			//
			// Only the plus sign asks this. `-X` is the *opposite* case by
			// construction — it replaces the function it is running inside,
			// which is always a function with a body — so a guard shared
			// between the two signs would refuse the only thing `-X` does.
			status = 1
			continue
		}
		if opts.kshStyle {
			if code := autoloadKshWrapper(r, name, opts.keepAliases); code != 0 {
				status = code
			}
			continue
		}
		if code := autoloadResolveIn(r, name, dirs, autoloadOpts{keepAliases: opts.keepAliases}, false); code != 0 {
			status = code
		}
	}
	return status
}

// autoloadKshStyle is the call of a name declared with `-k`: the file is run
// in the call's frame, with the call's arguments, and is expected to define
// the name; the definition it left is then run the same way.
//
// Measured 2026-10-01 on zsh 5.9.2 (`-f`, a script file under `env -i
// PATH=/usr/bin:/bin LC_ALL=C`), with `fpath=(.)` and a file `kf` holding
// `print "loading $*"`, a definition of `kf` printing `kf called $*`, and
// `print "loaded"`:
//
//	autoload -Uk kf; functions kf   kf () { # undefined / builtin autoload -XUk }
//	kf a b                          loading a b / loaded / kf called a b, 0
//	kf c                            kf called c — the file is not run again
//
// and with a file `kb` that defines nothing, `print "body only $*"`:
//
//	kb x       body only x, then `kb: function not defined by file` located
//	           at the call, 1 — and kb is still the stub afterwards
//
// A file holding a definition with a redirection on it is the case
// A05execution.ztst asks about: `kr() { … } > kr.log` defines kr, and the
// call then writes to the file.
func autoloadKshStyle(
	r *interp.Runner,
	ctx context.Context,
	name string,
	dirs []string,
	opts autoloadOpts,
	stub bool,
) int {
	path, text, ok := autoloadKshFile(r, name, dirs)
	if !ok {
		return autoloadFileNotFound(r, name, stub)
	}
	before, _ := r.FunctionText(name)
	if !zshDefineFromText(r, name, text, path, opts.keepAliases) {
		r.DiagnoseAsTheShellf("%s: bad function definition\n", name)
		return 1
	}
	installed, _ := r.FunctionText(name)
	if err := autoloadKshRun(r, ctx, name, stub, interp.EvalContextAutoloadedFile); err != nil {
		r.Diagnosef("%s: %v\n", name, err)
		return 1
	}
	if after, _ := r.FunctionText(name); after == installed {
		// The file defined nothing of that name, so the stub goes back: a
		// later call tries the file again, which is what zsh does.
		_ = zshDefineFromText(r, name, autoloadStubBody(before), "", opts.keepAliases)
		r.LocatedAtTheCall(func() {
			r.DiagnoseAsTheShellf("%s: function not defined by file\n", name)
		})
		return 1
	}
	if err := autoloadKshRun(r, ctx, name, stub, interp.EvalContextAutoloadedBody); err != nil {
		r.Diagnosef("%s: %v\n", name, err)
		return 1
	}
	return r.ExitStatus()
}

// autoloadKshRun runs a name's body in the call's own frame where the stub
// opened one, and calls it with the replaced function's arguments otherwise
// — the split autoloadRunResolved makes, for the reason it gives.
//
// inside is what the run is on the stack `$zsh_eval_context` reads: the file
// running so that it can define the name, and then the definition it left.
// Pushed only where the body runs in the stub's own frame, for the reason
// autoloadRunResolved gives.
func autoloadKshRun(
	r *interp.Runner,
	ctx context.Context,
	name string,
	stub bool,
	inside interp.EvalContext,
) error {
	if stub {
		defer r.EnterEvalContext(inside)()
		_, err := r.RunFunctionBodyInPlace(ctx, name)
		return err
	}
	args := append([]string(nil), r.Params...)
	_, err := r.CallFunction(ctx, name, args...)
	return err
}

// autoloadKshWrapper is `+X` on a name declared with `-k`: the function is
// defined at once, as the file's text with a call of the name after it, and
// nothing runs. Measured on zsh 5.9.2 with a file `kg` holding
// `print "loading2 $*"` and a definition of `kg`:
//
//	autoload -Uk +X kg; functions kg   kg () { print "loading2 $*" / kg () { … } / kg "$@" }
//	kg z                               loading2 z / kg called z
//
// and a file defining nothing still answers 0 and leaves a function — the
// check `function not defined by file` belongs to the call, not to this.
func autoloadKshWrapper(r *interp.Runner, name string, keepAliases bool) int {
	path, text, ok := autoloadKshFile(r, name, nil)
	if !ok {
		return autoloadFileNotFound(r, name, false)
	}
	body := strings.TrimSuffix(text, "\n") + "\n" + name + ` "$@"`
	if !zshDefineFromText(r, name, body, path, keepAliases) {
		r.DiagnoseAsTheShellf("%s: bad function definition\n", name)
		return 1
	}
	return 0
}

// autoloadKshFile finds a ksh-style name's file the way the zsh style finds
// one — the `-X` directory where the stub carries one, `$fpath` otherwise.
func autoloadKshFile(r *interp.Runner, name string, dirs []string) (path, text string, ok bool) {
	if len(dirs) == 1 {
		path = filepath.Join(dirs[0], name)
		body, err := r.ReadFileGated(path)
		if err != nil {
			return "", "", false
		}
		return path, string(body), true
	}
	return autoloadFile(r, name)
}

// autoloadStubBody is a listed stub's body without its braces, which is the
// text that defines it again.
func autoloadStubBody(listed string) string {
	for _, line := range strings.Split(listed, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, autoloadStubPrefix) {
			return t
		}
	}
	return listed
}

// autoloadRunResolved is the second half of `-X`: run what the resolution
// just defined, here, with the arguments the function it replaced was called
// with.
//
// Resolving alone is not what `-X` does, and the difference is a *silent* one
// — which is why it stood. Measured on zsh 5.9 with a file holding
// `print -r -- "BODY args=<$*>"; return 7` and the stub zsh's own plugin
// loaders write,
//
//	myf() { local -a fpath; fpath=( DIR ); builtin autoload -X -Uz; print "AFTER $?" }
//	myf a b
//
// zsh prints `BODY args=<a b>` and then `AFTER 7`, where this shell printed
// `AFTER 0` and nothing else: the name was redefined and the body never ran,
// so every function loaded this way was a no-op that reported success. That
// is what a real startup runs into — `~/.zi/bin/zi.zsh` substitutes its own
// `autoload` and writes exactly this stub for every function a plugin
// autoloads (`ZI[NEW_AUTOLOAD]=1`, taken on every zsh since 5.1), so the
// annexes' hooks, the meta-plugin expander among them, all returned 0 having
// done nothing. The loader then read "the annex declined" and went looking
// for a plugin named after each ice word it had been asked to expand.
//
// Three things the same measurement settles:
//
//   - The arguments are the replaced function's own. `$*` inside the loaded
//     body is `a b`, so this passes r.Params rather than the builtin's
//     operands, which `-X` refuses to have any of.
//   - The call is *nested*, not a replacement of the frame: the body sees the
//     stub's locals — a `local secret=hidden` set before the `-X` is readable
//     from the file's text — and `${#funcstack}` counts three where the stub
//     is one. So this is an ordinary call from inside the builtin and not an
//     unwinding of the caller.
//   - The stub carries on afterwards, with `$?` holding what the body
//     returned. `AFTER 7` says both halves of that, so no control flow is
//     requested here and the status is simply returned.
//
// **All three are about a stub a script wrote by hand**, and the *generated*
// one is a different construct that reaches the same place (#1842). A name
// declared with `autoload -Uz f` is given a body of `builtin autoload -XUz`,
// so calling it enters a frame, runs this, and a nested call would enter a
// second frame with the same name. Measured on zsh 5.9.2 with one file on
// `$fpath`:
//
//	fpath=(fns); autoload -Uz fstk; fstk a
//	  first call    n=1 stack=fstk        second call  n=1 stack=fstk
//
// where this shell answered `n=2 stack=fstk fstk` on the first call and
// agreed on every one after — a frame that is there on the cold call and gone
// afterwards, which is the shape of a bug that reproduces only once per
// function per session. A diagnostic from the body showed the same seam from
// the other side: `fstk3:builtin:1: command not found` on the first call
// against zsh's `fstk3:1:`, the builtin that made the call still being on the
// stack.
//
// zsh *replaces* the stub rather than calling through it, so the loaded body
// runs in the frame the call already opened — which is
// [interp.Runner.RunFunctionBodyInPlace]. The hand-written spelling keeps the
// nested call, because there the stub is a function the script really wrote
// and the measurement above is what that construct does; `stub` is which of
// the two this is, asked before the resolution took the stub's body away.
//
// An error from the call is a fatal one — a canceled context, not a status —
// and a builtin has an int to answer with and no way to pass it on. It is
// reported and answered 1 rather than dropped, which at least leaves a
// failing status where the shell would have stopped.
func autoloadRunResolved(r *interp.Runner, ctx context.Context, name string, stub bool) int {
	run := func() (bool, error) {
		if stub {
			// No arguments: the frame the body is running in is the call's
			// own, so its positional parameters already are the ones the
			// declaration's name was called with.
			//
			// And the run is the load's, which `$zsh_eval_context` says by
			// a word over the frame's own — see dialect/zsh/evalcontext.go
			// for the measurement, and for the function file that does
			// nothing on its first call without it (#5880). Not on the
			// hand-written spelling below: the word belongs over the body's
			// frame, and that call opens its frame inside CallFunction,
			// after anything pushed here.
			defer r.EnterEvalContext(interp.EvalContextAutoloadedBody)()
			return r.RunFunctionBodyInPlace(ctx, name)
		}
		// The hand-written spelling, `f() { autoload -X }`, runs the body
		// under `eval` and then the body's own frame, with the load's word
		// over that frame: measured 2026-10-04 on zsh 5.9.2,
		// `$zsh_eval_context` in the loaded body is `cmdarg shfunc eval
		// shfunc loadautofunc` and `$funcstack` is `f (eval) f` on the call
		// that loads it (#5897). zi writes this stub for every function a
		// plugin autoloads, so a function file that ends in the
		// `*loadautofunc` idiom did nothing on its first call when zi
		// loaded it.
		evalBuiltin, ok := r.Builtin("eval")
		if !ok {
			args := append([]string(nil), r.Params...)
			return r.CallFunction(ctx, name, args...)
		}
		defer r.CallNextBodyAs(interp.EvalContextAutoloadedBody)()
		r.RunBuiltinAs("eval", "", evalBuiltin, ctx, []string{shellQuoteWord(name) + ` "$@"`})
		return true, nil
	}
	ran, err := run()
	if err != nil {
		r.Diagnosef("%s: %v\n", name, err)
		return 1
	}
	if !ran {
		// The resolution reported success, so the name is a function. This
		// is unreachable rather than a case, and it answers 1 rather than 0
		// so that a future change which makes it reachable is visible.
		return 1
	}
	return r.ExitStatus()
}

// autoloadBad is `-X` where there is no function for it to be about.
//
// It is the end of the script and not only a refusal: measured 2026-10-03 on
// zsh 5.9.2, `autoload -X; echo after` and `autoload -X foo; echo after` both
// write the complaint, never reach the `echo`, and exit 1 — after a `false`
// too, so the 1 is the failure's and not a status carried over — while `(
// autoload -X ); echo after=$?` gives up the subshell alone and carries on at
// 1. That is the unwinding Runner.StopTheScript provides.
func autoloadBad(r *interp.Runner) int {
	r.Diagnosef("bad autoload\n")
	r.StopTheScript(1)
	return 1
}

// autoloadEnclosingFunction is the name of the function this builtin is
// running inside, which is what a bare `-X` acts on.
func autoloadEnclosingFunction(r *interp.Runner) (string, bool) {
	// CallStack is **innermost first**, with the script's own frame last, so
	// this walks forwards. It walked backwards once and found the outermost
	// function instead: `inner` called from `outer` resolved `outer`, which
	// is the caller being replaced by the callee's file. Nothing caught it
	// until a mutant asked, because the generated stub uses `+X NAME` and
	// never comes through here — only a hand-written `-X` does.
	for _, f := range r.CallStack() {
		if f.Name != "" {
			return f.Name, true
		}
	}
	return "", false
}

// autoloadFileNotFound is the one place this shell says a declared name has
// no file, and the one place that decides where it says it.
//
// The wording is the function's own rather than the builtin's: measured, it
// never carries `autoload` in the location — `nosuchfn:10: nosuchfn: function
// definition file not found` from inside the stub and `<file>:14: myfunc2: …`
// from the top level. It is about the function, and the location says so.
//
// `forCall` is the whole of #1994. A declaration says this where it stands; a
// **call** says it at the call, because the frame the resolution runs in is a
// stub the shell wrote and the script never saw. Located inside it, the
// message is `is-at-least:1:` — a name and a line that point at nothing
// anybody can open, eight times over on a real startup. Measured on zsh 5.9.2
// on 2026-09-11, with `zzmissing` declared and no file for it:
//
//	top level of a script, line 3       zzmissing:3:
//	top level of `-c`, line 3           zsh:3:
//	line 2 of a function `o`            o:2:
//	standard input                      zsh:
//	line 2 of a file sourced at 3       /tmp/fp/inc:2:
//	line 1 of `p`, called from `o`      p:1:
//
// Four of those are exactly where `command not found` lands in the same
// places, which is the control: the locations already existed and this route
// was not reaching them. The first is the odd one, and it is `$0` rather than
// a rule about stubs — `unsetopt function_argzero` turns it into the script's
// own path and line. interp.Runner.LocatedAtTheCall carries both halves.
//
// Only the generated stub asks for it. `+X NAME` is not a call at all and
// comes through here with forCall false. A hand-written `builtin autoload -X`
// inside a function of the script's own does not come here at all: zsh puts
// that one at `(eval):1:` — see autoloadResolveIn (#5148).
func autoloadFileNotFound(r *interp.Runner, name string, forCall bool) int {
	report := func() {
		r.DiagnoseAsTheShellf("%s: function definition file not found\n", name)
	}
	if forCall {
		r.LocatedAtTheCall(report)
	} else {
		report()
	}
	return 1
}

// autoloadResolveIn finds a name's file and makes its contents the name's
// body.
//
// With no directories the search is `$fpath` in order and the first
// *readable* entry wins — not the first that exists, because a directory on
// `$fpath` that cannot be read is a search that goes on rather than a
// failure, which is what makes a stale entry harmless. With the directory a
// `-X` was given, or the one an absolute `+X` names, the operand replaces the
// search rather than joining it, so a name that is not in that one directory
// is not found however much of `$fpath` would have had it.
func autoloadResolveIn(r *interp.Runner, name string, dirs []string, opts autoloadOpts, forCall bool) int {
	keepAliases := opts.keepAliases
	notFound := func() int {
		if opts.byHand {
			// The script's own `-X` is reported as text the shell evaluated,
			// at its first line, wherever the line stood: measured
			// 2026-10-02 on zsh 5.9.2 from `-c` and from a script file,
			// `cod() { print hi; autoload -X }; cod` is `(eval):1: cod:
			// function definition file not found` (#5148).
			_, _ = fmt.Fprintf(r.Stderr, "(eval):1: %s: function definition file not found\n", name)
			return 1
		}
		return autoloadFileNotFound(r, name, forCall)
	}
	if len(dirs) == 1 {
		path := filepath.Join(dirs[0], name)
		body, err := r.ReadFileGated(path)
		if err == nil {
			return autoloadDefineFile(r, name, path, string(body), keepAliases)
		}
		if !opts.orDefault {
			return notFound()
		}
		// `-d`: not there, so `$fpath` after all. See autoloadOpts.orDefault.
		path, text, ok := autoloadLocate(r, name)
		if !ok {
			return notFound()
		}
		return autoloadDefineFile(r, name, path, text, keepAliases)
	}
	path, body, ok := autoloadFile(r, name)
	if !ok {
		return notFound()
	}
	return autoloadDefineFile(r, name, path, body, keepAliases)
}

// autoloadDefineFile is what both routes into a function file do with the
// text once they have it: one function rather than two copies, because this
// file's recurring defect is a second route that omits what the first one
// carries (#1993).
func autoloadDefineFile(r *interp.Runner, name, path, body string, keepAliases bool) int {
	// Each reading of the text below goes through the parse cache, by the
	// file it came from: a start loads a score of these files and read each
	// of them four times (#6424).
	if autoloadSubstitutionSwallowsTheCloser(r, path, body) {
		// A `$( … )` whose body leaves zsh's lexer reading a word where the
		// closing parenthesis stands: the parenthesis is taken as that word,
		// the substitution never closes, and the *file* does not parse. See
		// the function for the panel.
		r.DiagnoseAsTheShellf("%s: bad function definition\n", name)
		return 1
	}
	if inner, lone := autoloadLoneDefinition(r, path, name, body); lone {
		body = inner
	}
	if autoloadBodyRefusedIn(r, path, name, body) {
		return 1
	}
	if !zshDefineFromText(r, name, body, path, keepAliases) {
		// The file is not something this shell can read as a body. Its own
		// complaint rather than "not found", because the file *was* found
		// and saying otherwise would send somebody looking for it.
		r.DiagnoseAsTheShellf("%s: bad function definition\n", name)
		return 1
	}
	return 0
}

// autoloadBodyRefusedIn reads a function file's text as the shell reads it now
// and, where it will not parse, says so as the parser does, located at the
// function's name and the file's own line. Measured 2026-10-02 on zsh 5.9.2
// under `-f` (#5148):
//
//	if true; then      ff:2: parse error near `\n'
//	echo a )           ff:1: parse error near `)'
//	echo ok, }, echo b ff:2: parse error near `}'
//	echo $(            ff:2: parse error near `$('
//
// and under `setopt ignorebraces` a file of `{ echo OK }` is `ff:3: parse
// error near `\n'`, which is why the grammar asked is the runner's and not
// the dialect's.
//
// path is the file the body was read out of, which lets the parse come from
// the parse cache.
func autoloadBodyRefusedIn(r *interp.Runner, path, name, body string) bool {
	d := Dialect()
	if r.Dialect != nil {
		d = *r.Dialect
	}
	_, err := r.ParseFileText(path, "body", body, r.ParsingDialect(d), interp.ParseNoAliases)
	if err == nil {
		return false
	}
	diag := r.Diagnostics
	if diag == nil {
		diag = ownDiagnostics()
	}
	line := diag.ParseFailureLine(err)
	if line < 1 {
		line = 1
	}
	_, _ = fmt.Fprintf(r.Stderr, "%s:%d: %s\n", name, line, diag.ParseFailure(err))
	return true
}

// autoloadSubstitutionSwallowsTheCloser reports a `$( … )` in an autoload
// file whose body runs past its own closing parenthesis, which is the shape
// where zsh never finishes reading the **file**.
//
// The question this answers is *when* the body is read, and for this engine
// the answer is "at expansion" — see the note at the head of
// [interp.Runner.subst] and syntax.Dialect.SubstitutionBodyRead. That is
// right for zsh at the top level and it is what made an autoload file a
// script-killer: a body that does not parse is fatal in this dialect, and
// with the failure surfacing inside the *running* function rather than at the
// load, the abandonment escaped the call and took the outer script with it
// (#3895).
//
// zsh reaches the closing parenthesis with its lexer, so what decides its
// answer is whether that parenthesis is where the body ends. Measured
// 2026-09-20 on zsh 5.9.2, `env -i -u FPATH PATH=/usr/bin:/bin LC_ALL=C`,
// each body written into `./fns/g` under `echo ok` and called from
// `fpath=(./fns); autoload -Uz g; echo BEFORE; g; echo "call=$?"; echo AFTER`:
//
//	body                       zsh writes                         call
//	v=$(for)                   BEFORE, parse errors, AFTER        1
//	v=$(echo hi; for)          BEFORE, parse errors, AFTER        1
//	v=$(for x in a)            BEFORE, parse errors, AFTER        1
//	v=$(for x in a; do echo)   BEFORE, parse errors, AFTER        1
//	v=$(select)                BEFORE, parse errors, AFTER        1
//	v=$(foreach)               BEFORE, parse errors, AFTER        1
//	v=$(repeat)                BEFORE, parse errors, AFTER        1
//	v=$(case)                  BEFORE, parse errors, AFTER        1
//	v=$(case x in)             BEFORE, parse errors, AFTER        1
//	v=$(do)                    BEFORE, parse errors, AFTER        1
//	v=$(then)                  BEFORE, parse errors, AFTER        1
//	v=$(fi) $(esac) $(done)    BEFORE, parse errors, AFTER        1
//	v=$(echo $(for))           BEFORE, parse errors, AFTER        1
//	v=$(if)                    BEFORE, **ok**, parse errors       script ends
//	v=`echo hi; for`           BEFORE, **ok**, parse errors       script ends
//
// **`ok` is the discriminator and it is what makes this a statement about
// the parse moment rather than about containment.** Every row above the line
// leaves `ok` unwritten: zsh never ran a command of the body, so the file was
// refused at the load and the name was left an autoload stub — `whence -v g`
// still answers `g is an autoload shell function` afterwards, and calling it
// again reports the same thing again. The two rows below it *do* write `ok`
// and then end the whole script, exactly as this shell already did — so a
// containment boundary on the autoload call path, which was the fix the issue
// proposed, would have made those two carry on where zsh does not.
//
// The split is the closing parenthesis. After `for`, `select`, `foreach`,
// `repeat` and `case` zsh is reading a **word**, so the `)` is that word and
// the substitution runs to the end of the file; after `if`, `while` and
// `until` it is reading a command, where `)` ends the substitution and leaves
// a body to fail later. A reserved word that cannot begin a command at all —
// `do`, `then`, `else`, `fi`, `esac`, `done` — is refused where it stands.
// The backquoted spelling is exempt and that is measured rather than
// symmetry: its scan is delimiter to delimiter with no grammar in it, so
// “ v=`echo hi; for` “ is the last row above and not the first.
//
// Two rows this deliberately does not claim. `v=$(if true; then)` is refused
// by the load in zsh and is still read at expansion here, because the clause
// was entered and the construct left open is `then` rather than `if`; and
// `v=$(select y)` and `v=$(repeat 3)` are bodies zsh accepts outright and
// this parser refuses, so they come through here as a refused file where zsh
// runs the function. Both are narrower gaps than the one this closes and
// neither is made worse by it.
func autoloadSubstitutionSwallowsTheCloser(r *interp.Runner, path, text string) bool {
	if !strings.Contains(text, "$(") {
		// No body this asks about can be written without those two
		// characters, and a parse of the whole file to find none is a
		// parse per function file at every start (#6363).
		return false
	}
	d := Dialect()
	// The bodies come from the parser rather than from a walk of the tree:
	// asking for them with the line is what syntax.File.Substitutions is, and
	// the older spelling is left out of the list by the same setting, which
	// is the exemption the panel above measured.
	d.SubstitutionBodyRead = syntax.NewerSubstitutionBodyReadWithItsLine
	f, err := r.ParseFileText(path, "substitutions", text, d, interp.ParseNoAliases)
	if err != nil {
		// A file that does not parse at all is already refused by the
		// definition route this stands in front of, and refusing it here
		// instead would only move the same answer.
		return false
	}
	return autoloadSpansSwallowTheCloser(f.Substitutions, d)
}

// autoloadSpansSwallowTheCloser is that question over one list of bodies and
// the bodies inside them.
//
// Recursive, because the nesting is: `v=$(echo $(for))` is refused by the
// load in zsh, so it is the shape of **each** body and not of the outermost
// one.
func autoloadSpansSwallowTheCloser(spans []syntax.Span, d syntax.Dialect) bool {
	for _, span := range spans {
		if span.Kind != syntax.CommandSubst {
			continue
		}
		inner, err := syntax.Parse(span.Value, d)
		if err != nil {
			if autoloadBodyRunsPastItsCloser(err) {
				return true
			}
			continue
		}
		if autoloadSpansSwallowTheCloser(inner.Substitutions, d) {
			return true
		}
	}
	return false
}

// autoloadBodyRunsPastItsCloser reads one body's refusal for the two shapes
// the panel in autoloadSubstitutionSwallowsTheCloser measured.
func autoloadBodyRunsPastItsCloser(err error) bool {
	e, ok := errors.AsType[*syntax.Error](err)
	if !ok {
		return false
	}
	if e.Kind == syntax.ErrUnexpected && e.Class == syntax.ClassReserved {
		// `do`, `then`, `else`, `fi`, `esac`, `done`: a word the grammar
		// reserves standing where a command was to begin, which zsh refuses
		// where it stands rather than carrying to the closing parenthesis.
		return true
	}
	// The construct left open, and **Innermost rather than Construct**: the
	// question is what zsh is reading *at the parenthesis*, so a clause that
	// has been entered is the answer and the construct it belongs to is not.
	// `if true; then` is the row that parts them, and it is the one this
	// leaves alone.
	switch e.Innermost {
	case "for", "select", "foreach", "repeat", "case":
		return true
	}
	return false
}

// zshDefineFromText makes text a function body the way this shell reads one,
// which is with aliases expanded unless something said otherwise.
//
// Two things can say otherwise, and both are measured on zsh 5.9.2 on
// 2026-09-11 with `alias myalias='print -r -- X'` and a file holding the one
// word `myalias`:
//
//	autoload -Uz af; af          command not found: myalias
//	autoload af; af              X
//	unsetopt aliases; autoload af; af    command not found: myalias
//
// The `-U` letter is the caller's to pass; the option is asked here, because
// every route into a function body asks it the same way.
//
// What is **not** asked is the route the program arrived by. Under `env -i
// zsh -f -c 'alias myalias=…; autoload af; af'` the word in the file expands,
// where the same invocation leaves an alias in its own command string alone —
// so this is the `aliases` option and not syntax.Dialect.ExpandAliases. See
// the `aliases` entry in setopt.go, which records the same distinction from
// the other side.
//
// Both ways into a function file come here, and so does `functions[f]=body`:
// this file's recurring defect is a second route that omits what the first
// one carries (#1993).
//
// file is where the body was read from, and is the second thing every route
// through here has to carry for the same reason: `whence -v` names it as the
// function's origin, and a route that passed nothing left an autoloaded
// function saying it came from the shell (#1706). Empty is a body that came
// from no file — `functions[f]=…` — and leaves the origin where the
// definition itself put it.
func zshDefineFromText(r *interp.Runner, name, body, file string, keepAliases bool) bool {
	var defined bool
	expand := !keepAliases && !recordedDeviates(r, "aliases")
	switch {
	case file != "":
		defined = r.DefineFunctionFromFile(name, body, file, expand)
	case expand:
		defined = r.DefineFunctionExpandingAliases(name, body)
	default:
		defined = r.DefineFunction(name, body)
	}
	if defined && file != "" {
		r.SetFunctionFile(name, file)
	}
	return defined
}

// autoloadLoneDefinition reports a function file that holds **nothing but a
// definition of the function it is named after**, and gives back the text of
// that definition's own body.
//
// A function file may hold the body, or it may hold a `name() { … }` for the
// name it is called. Both are written in the wild and this shell ran only the
// first: the file's text became the body, so the first call ran a
// *definition*, redefined the function and returned 0 having done nothing.
// The second call then worked, which is what made it silent — nothing is
// missing afterwards, no diagnostic is written, and a completion or plugin
// function that returns 0 having done nothing is indistinguishable from one
// that declined (#1704).
//
// The shape is decided at **load** time and not at call time, which is
// measured rather than chosen: `autoload +X kfn; functions kfn` writes the
// *inner* body in zsh 5.9.2, so the file was read as a definition before
// anything called it. Defining from the inner body here therefore needs no
// second call and no re-entry — the first call runs the real body, with the
// arguments it was made with.
//
// It is the *whole file* that has to be the definition, which is the
// measurement that decides between the two readings the issue left open. With
// two files in one directory, 2026-09-10:
//
//	kfn   kfn() { print A }                     first call  A
//	tw2   helper() { … }; tw2() { print B }     first call  nothing, second B
//
// So it is not "the load defined this name" — `tw2` does, and is not called —
// and not "the last command was a definition" either. A definition wrapped in
// a group is not one command that is a definition, and is not called; a
// comment above the definition is, and is. A trailing `;` makes no
// difference. Every one of those is measured.
//
// The text handed back is what stands between the definition's braces. A
// listing is printed from the tree rather than from the file, so the
// whitespace does not survive either way and `functions kfn` writes the same
// body in both shells.
//
// Both routes into a function file ask: the search along `$fpath` and the one
// directory an `-X` was handed. A file read one way and not the other would
// be the same bug reachable by the other road.
func autoloadLoneDefinition(r *interp.Runner, path, name, body string) (inner string, lone bool) {
	if !autoloadMayOpenWithADefinition(name, body) {
		return "", false
	}
	f, err := r.ParseFileText(path, "definition", body, Dialect(), interp.ParseNoAliases)
	if err != nil || len(f.Stmts) != 1 {
		return "", false
	}
	pipe, ok := f.Stmts[0].Expr.(*syntax.Pipeline)
	if !ok || len(pipe.Cmds) != 1 {
		return "", false
	}
	decl, ok := pipe.Cmds[0].(*syntax.FuncDecl)
	if !ok || decl.Name != name {
		return "", false
	}
	group, ok := decl.Body().(*syntax.Group)
	if !ok || len(group.List) == 0 {
		// A body that is not a brace group, or a definition with nothing in
		// it: there is no inner text to hand back, and the file is left to be
		// read the way it always was.
		return "", false
	}
	// Between the braces, taken from the *group* and not from the statements
	// inside it: a statement written without a separator before the closing
	// brace has no end position, and slicing to it produced an empty range
	// that quietly left this whole path unreached — which is the spelling
	// `kfn() { print x }` uses and the one a real function file is written
	// in. The group's own end is one past the brace.
	start, end := int(group.Start.Offset)+1, int(group.Stop.Offset)-1
	if start >= end || end > len(body) || body[end] != '}' {
		return "", false
	}
	return body[start:end], true
}

// autoloadMayOpenWithADefinition is a look at the text before the parse in
// autoloadLoneDefinition, which says "no" only where that parse cannot say
// "yes": a file that is one definition of name opens with it, so the first
// line that is neither blank nor a comment holds the name — `name() {` and
// `function name {` alike, since a newline after `function` is not a
// definition at all (measured on zsh 5.9.2: `function` alone on the first
// line and `kh { print H }` on the second is a parse error at the call). A
// line ending in a backslash carries the statement on, and is left to the
// parse. Most function files open with something else — `emulate -L zsh`, a
// `local` — and the parse was one per file at every start (#6363).
func autoloadMayOpenWithADefinition(name, body string) bool {
	for line := range strings.Lines(body) {
		t := strings.TrimSpace(line)
		if t == "" || t[0] == '#' {
			continue
		}
		return strings.Contains(t, name) || strings.HasSuffix(t, "\\")
	}
	return false
}

// autoloadFile reads the first file named `name` on `$fpath`, and says which
// file it was — the path is what `whence -v` names as the function's origin
// once the body has been read (#1706).
func autoloadFile(r *interp.Runner, name string) (path, text string, ok bool) {
	if fixed, chosen := autoloadFixedPath(r, name); chosen {
		// `-r` or `-R` already chose, and the choice holds: no fresh search
		// behind it, so a fixed file that has gone is not found rather than
		// found somewhere else. Measured — see autoloadFixPath.
		body, err := r.ReadFileGated(fixed)
		return fixed, string(body), err == nil
	}
	return autoloadLocate(r, name)
}

// autoloadLocate is the one walk of `$fpath`, and everything that asks where
// a function file is asks it.
//
// There were two — the read that a call does and the resolution that `-r`
// does — and they are the same question twice, which is this file's recurring
// defect: #1704 fixed how a file that holds a `name() { … }` is read and #1854
// fixed it again on the other road, #1993 folded four routes into one
// define-from-text, and #1991 found four defects in exactly this lookup. A
// second copy of a search does not stay equal to the first; it stays equal
// until the next fix lands on one of them.
//
// It hands back the path *and* the text, because the two callers want
// different halves of one answer and reading the file twice to give each its
// own was what the second copy cost: the resolution read every candidate to
// learn it was readable and then the call read the winner again.
//
// The path is resolved against the shell's directory through shellPath, since
// a `-r` records it and reads it again later, after the shell may have moved.
// The text is what was read here and now, so it needs no such care.
//
// **A name with a separator in it is not looked for anywhere.** There was a
// branch here that read such a name as a path — "`autoload /path/to/fn` means
// look where it says" — and the measurement it claimed does not reproduce.
// Measured 2026-09-12 on zsh 5.9.2 with `fns/rf` on disk under the shell's
// own directory and `fns` deliberately not on `$fpath`:
//
//	autoload -Uz fns/rf; 'fns/rf'   zsh:1: fns/rf: function definition file not found
//	autoload -rUz fns/rf            the same, at the call
//	autoload -RUz fns/rf            the same, at the declaration
//
// so zsh refuses in all three spellings with the file right there. Nothing
// stands in for the branch, because nothing has to: a name holding a
// separator matches no `$fpath` entry joined with it, so the refusal falls
// out of the ordinary walk and there is one road again rather than two
// (#1999).
func autoloadLocate(r *interp.Runner, name string) (path, text string, ok bool) {
	dirs, _ := r.GetArray("fpath")
	for _, dir := range dirs {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, name)
		// Read rather than stat: "readable" is the rule, so an entry this
		// shell could not open is one the search goes past rather than one it
		// stops on — which is what makes a stale `$fpath` entry harmless.
		body, err := r.ReadFileGated(candidate)
		if err != nil {
			continue
		}
		return gatedfs.ShellPath(r, candidate), string(body), true
	}
	return "", "", false
}

// autoloadFixPath is the `-r` and `-R` half of a declaration: resolve the
// name on `$fpath` *now* and record the file it resolved to, so that the
// call reads that file rather than searching again.
//
// Measured on zsh 5.9 with `A/f` holding `print A` and `B/f` holding
// `print B`. The declaration is what searches:
//
//	fpath=(A); autoload -r f; fpath=(B); f    # A
//	fpath=(A); autoload    f; fpath=(B); f    # B
//
// so this is not a letter to accept and ignore — a plugin manager that
// rewrites `$fpath` between declaring a name and calling it gets a different
// file, and the one it asked for is the earlier one.
//
// Three more probes say what exactly is kept:
//
//   - The *path*, not the contents. Editing `A/f` in place after the
//     declaration makes the call print the edit, so the file is still read
//     at the call and only the choice of file is settled here.
//   - And kept for good. `fpath=(C); autoload -r g; rm C/g; fpath=(B)` with
//     a perfectly good `B/g` is `g: function definition file not found` —
//     a fixed path that has gone does not fall back to a fresh search.
//   - A name it cannot resolve is *not* fixed, and `-r` is silent about it:
//     `fpath=(); autoload -r f; fpath=(A); f` prints `A`, so the failure
//     leaves an ordinary deferred autoload behind. `-R` is the same
//     declaration with the failure reported —
//     `nosuchfn: function definition file not found`, status 1.
func autoloadFixPath(r *interp.Runner, name string, strict bool) (int, string) {
	path, ok := autoloadSearch(r, name)
	if !ok {
		if strict {
			// The same complaint autoloadResolveIn makes at the call, said
			// through the same helper — a declaration is not a call, so this
			// one is located where it stands.
			return autoloadFileNotFound(r, name, false), ""
		}
		return 0, ""
	}
	autoloadRecordPath(r, name, path)
	// The *directory*, which is what the stub carries and what a fixed path
	// is really about — measured, `autoload -r f` lists as
	// `builtin autoload -X <dir>` and never as the file.
	return 0, filepath.Dir(path)
}

// autoloadRecordPath fixes the file a name loads from.
//
// One element written, never the table copied out and stored back: a startup
// that autoloads a directory of functions by absolute path records each of
// them, and the copy made filling the table quadratic — 115MB of a real
// start's allocation for about two thousand names (#5873). The same shape
// SetAssocElement was added for, for the store autoloadMark writes.
func autoloadRecordPath(r *interp.Runner, name, path string) {
	r.SetAssocElement(autoloadPathStore, name, path)
}

// autoloadAbsolute reads a declared name that is an absolute path: the file
// it names, cleaned, and whether it was one. Measured 2026-10-02 on zsh 5.9.2
// under `-f`, with `fns/f2` on disk and `fns` not on `$fpath` (#5392):
//
//	autoload -Uz -- $PWD/fns/myfn.zsh   `myfn.zsh` is a function, and runs
//	autoload -Uz $PWD/fns/f2; functions f2   lists `builtin autoload -XUz
//	                                         $PWD/fns` — the directory, as -r
//	autoload -U $PWD/fns/f2; fpath=(); f2    still loads: the path is fixed
//	autoload -Uz $PWD/fns/nosuch; nosuch     a function, and at the call
//	                                         `function definition file not found`
//	autoload ./fns/f2                        no `f2`: a relative path with a
//	                                         separator is #1999's, not this
//
// which is iTerm2's shell integration, `autoload -Uz -- "$file"` and then a
// call by `${file:t}`. The path is kept as written, not cleaned: `autoload
// -Uz $PWD/fns//./myfn.zsh` lists `-XUz $PWD/fns//.` and the source is the
// path as given. The directory is everything before the last slash.
func autoloadAbsolute(name string) (file, dir string, ok bool) {
	if !strings.HasPrefix(name, "/") {
		return "", "", false
	}
	i := strings.LastIndexByte(name, '/')
	if i == len(name)-1 {
		// No base name to declare.
		return "", "", false
	}
	return name, name[:i], true
}

// autoloadForgetPath drops a name's fixed path, so the next call searches.
func autoloadForgetPath(r *interp.Runner, name string) {
	paths, ok := r.GetAssoc(autoloadPathStore)
	if !ok {
		return
	}
	if _, ok := paths[name]; !ok {
		return
	}
	delete(paths, name)
	r.SetAssoc(autoloadPathStore, paths)
}

// autoloadFixedPath is the path a `-r` or `-R` declaration settled on.
func autoloadFixedPath(r *interp.Runner, name string) (string, bool) {
	return r.AssocElement(autoloadPathStore, name)
}

// autoloadSearch is where a name resolves on `$fpath`, without the caller
// wanting what is in the file.
//
// It is autoloadLocate with the text dropped, and that is the point: the path
// a `-r` records and the file a call reads are one search, asked once. It was
// two — a walk here and a walk in autoloadFile — and a fix landing on one of
// them is exactly how #1704 and #1854 became the same bug twice. See
// autoloadLocate.
//
// What it hands back is resolved against the shell's directory, because this
// path is *recorded* and read again later, after the shell may have moved. A
// relative `$fpath` entry kept as written is a fixed path that is not fixed —
// measured 2026-09-11 on zsh 5.9.2 with `fns/rf` under the shell's directory:
//
//	cd D/w; fpath=(fns); autoload -rUz rf; cd /; rf
//	zsh    builtin autoload -XUz D/w/fns   in the stub, and the call runs
//	ours   builtin autoload -XUz fns       and the call is not found
func autoloadSearch(r *interp.Runner, name string) (string, bool) {
	path, _, ok := autoloadLocate(r, name)
	return path, ok
}

// autoloadListing is the bare form: the names still waiting to be defined,
// each written as the function it currently is.
//
// Only the undefined ones — measured, a name that has been called is gone
// from the listing, because it is an ordinary function now and this builtin
// has nothing left to say about it.
func autoloadListing(r *interp.Runner) int {
	// `u` because that is the letter this listing is: `functions -u` prints
	// these same bytes, and autoloadMarked is what both of them walk.
	for _, name := range autoloadMarked(r, "u") {
		if text, ok := r.FunctionText(name); ok {
			_, _ = fmt.Fprintf(r.Out(), "%s\n", strings.TrimRight(text, "\n"))
		}
	}
	return 0
}

// autoloadRecord notes that a name was autoloaded. The stub is the record,
// so this only keeps the *set* of names for the listing to filter by — a
// function whose body happens to look like a stub was still not autoloaded.
func autoloadRecord(r *interp.Runner, name string) {
	r.SetAssocElement(autoloadStore, name, "")
}

// autoloadPending reports whether a name is one this builtin marked and
// nothing has defined since.
//
// Both halves are needed and neither is enough. The set alone would still say
// yes after the file was read, since a name is not taken out of it; the body
// alone would say yes for a function somebody wrote by hand around a `-X`,
// which is a spelling real plugin loaders write (see autoloadRunResolved).
func autoloadPending(r *interp.Runner, name string) bool {
	if _, marked := r.AssocElement(autoloadStore, name); !marked {
		return false
	}
	body, ok := r.FunctionBodyText(name)
	if !ok {
		return false
	}
	body = strings.TrimSpace(body)
	return !strings.ContainsRune(body, '\n') && strings.HasPrefix(body, autoloadStubPrefix)
}

// autoloadStore is the set of names this builtin has marked, in the Runner's
// own table under a name no script can reach — the way `zstyle` and
// `zmodload` keep theirs, which is also what gives a subshell its own copy.
//
// Keyed, and a set is what it is: the values are empty and the key is the
// whole of the record. It was an indexed array, which made both halves of
// the set linear — a scan to ask whether a name was in it, and a rebuild to
// put one there — so a `compinit` marking fifteen hundred completions was
// quadratic twice over. Measured on a real startup that was 0.34s, a third
// of the time spent reading the rc file, and the sweep it forced through
// every subscript was most of what this shell did in interp/array.go.
const autoloadStore = ".zsh.autoload"

// autoloadPathStore maps a name declared with `-r` or `-R` to the file that
// declaration resolved it to. Kept beside autoloadStore and for the same
// reasons, a subshell's own copy among them.
const autoloadPathStore = ".zsh.autoload.path"

// kshAutoloadOn reports the `kshautoload` option.
func kshAutoloadOn(r *interp.Runner) bool {
	o, inverted, ok := resolveOptionName("kshautoload")
	return ok && o.get(r) != inverted
}

// shellQuoteWord is name as one single-quoted word, for the text a load
// hands `eval`: a function's name can hold anything a word can.
func shellQuoteWord(name string) string {
	return "'" + strings.ReplaceAll(name, "'", `'\''`) + "'"
}
