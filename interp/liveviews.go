// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/blairham/sh/syntax"
)

// What a dialect needs in order to present this shell's own state as
// parameters a script can read.
//
// One shell has a module whose whole content is a set of associations over
// the interpreter's tables — which functions exist and what each one's body
// is, which options are on, what a name resolves to on PATH. Every one of
// them is a **view**: the answer is produced at the moment it is read, so
// defining a function between two reads changes the second. A snapshot would
// be right until the first definition and then quietly wrong, which is the
// shape of bug this whole file exists to make impossible.
//
// The accessors are here rather than in the dialect because each is about a
// table this package owns and none of them can be reconstructed from outside:
// the function table, the alias table, the prelude's declarations, and the
// PATH search the runner does against its own variables.

// ListedFuncNames is every function a listing of "what functions exist" is
// asking about: the script's own, sorted, with the dialect's prelude left out.
//
// The fourth caller of one rule, and it deliberately adds no fifth notion of
// whose a function is. A prelude function is the shell speaking (#603), and
// listing it hands the shell's own implementation to a caller as though a
// person had written it — which is what #1035 fixed for `declare -F`, #1081
// for `compgen -A function` and #1082 for `unset -f`. This asks
// [Runner.speaksForTheShell] through scriptFuncNames, exactly as those do, so
// a script that redefines `pushd` is in the listing from that moment and by
// the same rule that moves the diagnostic's voice back to it.
//
// [Runner.FuncNames] is the other set — every function *callable*, which a
// completer wants — and the two must not be confused: one of them names the
// shell's own implementation and the other does not.
func (r *Runner) ListedFuncNames() []string { return r.scriptFuncNames() }

// FunctionIsListed reports whether one name is among the ones
// [Runner.ListedFuncNames] yields.
//
// The same predicate, asked of a name instead of answered for all of them,
// and it exists because the whole list is the wrong unit for a lookup: a
// dialect answering `${functions[precmd]}` needs to know about `precmd` and
// building a sorted slice of every other function to find out is the cost
// SetDynamicAssocElement was added to stop paying.
func (r *Runner) FunctionIsListed(name string) bool {
	fn, ok := r.funcs[name]
	return ok && !r.speaksForTheShell(fn)
}

// FunctionSourceFile is the file a function's body was read from, or the
// empty string for one whose definition route had no file to name.
//
// The raw record and **not** Runner.functionDefinitionFile, whose fallback is
// the shell's own name: this is asked by a dialect's `$functions_source`,
// where the empty answer is a measured value rather than a gap. zsh 5.9.2,
// 2026-09-27, `autoload -Uz af` and then `${functions_source[af]}` is the
// empty string with the key present, and the file once the body has been
// read. A fallback here would have written a path where that shell writes
// nothing.
func (r *Runner) FunctionSourceFile(name string) string {
	return r.sourceFileAnswer(r.functionFile(name))
}

// sourceFileAnswer is FunctionSourceFile's reading of a recorded file, shared
// with the switched-off table so the two cannot answer the `-c` route
// differently.
func (r *Runner) sourceFileAnswer(file string) string {
	if file != "" {
		return file
	}
	if r.Route == RouteCommandString {
		// The one route with no file that still answers, and it answers
		// with the **shell's own name** rather than with its path.
		// Measured 2026-09-27 on zsh 5.9.2, three routes over the same
		// definition, `${functions_source[f]}` behind each:
		//
		//	zsh -f -c 'f(){ : }; …'      zsh            and `$0` is the path
		//	zsh -f < a file of lines     (empty)
		//	zsh -f script.zsh            script.zsh
		//
		// So it is not `$0` and it is not "whatever the shell was called",
		// which is what a fallback to Runner.Name would have written: it is
		// the diagnostic name, the same one every message from a `-c` shell
		// carries. Standard input has no answer at all, which is why this
		// is asked of the route rather than written as a general fallback
		// the way functionDefinitionFile's is.
		return r.name()
	}
	return ""
}

// ShellWords cuts one string into the words the lexer would read it as, with
// their quoting left on — the split behind zsh's `${(z)…}`.
//
// Exported for a dialect that needs the same cut somewhere other than an
// expansion flag: `$historywords` is every history entry read this way, and a
// second splitter written beside this one would be a second answer to "what
// are this line's words".
func (r *Runner) ShellWords(s string) []string { return r.splitShellWords(s, "") }

// FunctionBodyText is a function's body as a listing writes it, without the
// header line and — **unless the definition carries redirections** — without
// the braces around it.
//
// The lines *between* the braces of what [Runner.FunctionText] returns, which
// is what one shell's `$functions` association holds — measured, the value for
// `f(){ echo hi }` is a single line `\techo hi`, tab-indented and with no
// trailing newline. Derived from the same printer the listing uses rather than
// from a second one, so a body reads back identically however it is asked for.
//
// **Redirections written on the definition keep the braces**, because there
// would otherwise be nowhere for them to go: they follow the closing one, and
// dropping that line drops them. Measured 2026-09-29 on zsh 5.9.2 —
// `redirfn() { … } <in >out 2>&1; print $functions[redirfn]` answers
//
//	{
//		local var
//		…
//	} < in > out 2>&1
//
// where the same function without redirections answers its body alone, with
// no braces at all. So the brace is not decoration here; it is what makes the
// value read back as the thing it describes.
func (r *Runner) FunctionBodyText(name string) (string, bool) {
	fn, ok := r.funcs[name]
	if !ok {
		return "", false
	}
	return r.functionBodyText(fn), true
}

// functionBodyText is FunctionBodyText for a declaration in hand, which the
// switched-off table needs too.
func (r *Runner) functionBodyText(fn *syntax.FuncDecl) string {
	if text, ok := r.bodyTexts[fn]; ok {
		return text
	}
	text := r.printFunctionBodyText(fn)
	r.keepBodyText(fn, text)
	return text
}

// printFunctionBodyText is functionBodyText without the kept copy.
func (r *Runner) printFunctionBodyText(fn *syntax.FuncDecl) string {
	// The printed body is `{`, the statements, `}` — one line each, in the
	// dialect's own layout. Dropping the first and last lines is the whole
	// of the difference, and it is done on the print rather than on the
	// tree so that the indentation is the listing's.
	text := syntax.PrintWith(fn.Body(), r.functionLayout)
	if len(syntax.Redirections(fn.Body())) > 0 {
		// The closing brace carries them, so it stays and so does its
		// partner. See the paragraph above.
		return strings.TrimSuffix(text, "\n")
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) < 2 {
		return ""
	}
	return strings.Join(lines[1:len(lines)-1], "\n")
}

// DefineFunctionFromText defines a function from the text of its body, which
// is how one shell's `$functions` association is *written* to.
//
// The body is read with this shell's own grammar, so what a script may put in
// one is what it may put in a function it writes out — and a body that will
// not parse defines nothing and says so, rather than leaving a function whose
// call fails somewhere else entirely.
//
// The definition is the script's own however it arrived: nothing here calls
// preludeDefined, so assigning over a prelude function takes the shell's voice
// away from the name exactly as writing `pushd() { … }` does.
func (r *Runner) DefineFunctionFromText(name, body string) bool {
	return r.defineFromText(name, body, nil)
}

// RemoveFunction undefines one, and reports whether the script had one.
//
// The same operation `unset -f` is, through the same code — see
// removeFunction. That matters at exactly one name: removing a *redefined*
// prelude function gives the name back to the prelude's rather than leaving
// it undefined, so `unset "functions[pushd]"` and `unset -f pushd` leave the
// shell in one state and not two. A second implementation here would be a
// second answer to a question this package has already answered (#1082).
//
// A prelude function the script never redefined is not the script's to
// remove, and nothing happens: false, and the name still works.
func (r *Runner) RemoveFunction(name string) bool {
	fn, ok := r.funcs[name]
	if !ok || r.speaksForTheShell(fn) {
		return false
	}
	r.removeFunction(name)
	return true
}

// AliasTable is every *regular* alias defined now, as a copy.
//
// A copy for the reason GetAssoc's is: a caller reading the table, changing it
// and writing it back must not move the shell's state halfway through.
//
// Regular only, because the parameter this answers is: the shell with three
// kinds keeps three parameters, and `$aliases` there holds neither the
// global ones nor the suffix ones — measured, `alias -g G=x; alias r=y;
// alias -s t=z` leaves `${(k)aliases}` naming `r` alone. The other two are
// [Runner.GlobalAliasTable] and [Runner.SuffixAliasTable].
func (r *Runner) AliasTable() map[string]string {
	out := make(map[string]string, len(r.aliases))
	for k, v := range r.aliases {
		if v.global {
			continue
		}
		out[k] = v.value
	}
	return out
}

// GlobalAliasTable is every global alias, and SuffixAliasTable every suffix
// alias, on the same terms.
func (r *Runner) GlobalAliasTable() map[string]string {
	out := map[string]string{}
	for k, v := range r.aliases {
		if v.global {
			out[k] = v.value
		}
	}
	return out
}

// NamedDirectoryTable is every named directory — the table `~name` reads and
// `hash -d` writes — as a copy, on the same terms as the alias tables above.
//
// A copy rather than the map, so a view built from it cannot be a second
// writer of the shell's own state.
func (r *Runner) NamedDirectoryTable() map[string]string {
	out := make(map[string]string, len(r.namedDirs))
	for k, v := range r.namedDirs {
		out[k] = v
	}
	return out
}

// SetNamedDirectory writes one entry, which is what `hash -d name=dir` does
// and what an assignment to the parameter that views this table does.
func (r *Runner) SetNamedDirectory(name, dir string) { r.putNamedDir(name, dir) }

// RemoveNamedDirectory takes one entry away, which is what unsetting one
// element of the parameter that views this table does.
func (r *Runner) RemoveNamedDirectory(name string) { delete(r.namedDirs, name) }

// SuffixAliasTable is the second namespace, keyed on the extension.
func (r *Runner) SuffixAliasTable() map[string]string {
	out := make(map[string]string, len(r.suffixAliases))
	for k, v := range r.suffixAliases {
		out[k] = v
	}
	return out
}

// SetAlias defines one, and RemoveAlias undefines one.
//
// The same table `alias` and `unalias` keep, because a shell with two alias
// tables is two shells. Whether a *word* then expands as one is the parser's
// question and not this one — see [Runner.LookupAlias].
//
// The regular kind, to pair with AliasTable: the parameter these answer for
// writes a regular alias, and a name already holding a global one is
// replaced by a regular one rather than keeping the letter it was defined
// with.
func (r *Runner) SetAlias(name, value string) {
	r.defineAlias(name, value, AliasAnyKind)
}

// RemoveAlias undefines one, and reports whether there was one.
func (r *Runner) RemoveAlias(name string) bool {
	return r.removeAlias(name, AliasAnyKind)
}

// SetGlobalAlias and SetSuffixAlias are the pair for the other two kinds, for
// the parameters that present them — `$galiases` and `$saliases`. A global
// alias shares the table the regular ones are in, so this *replaces* a
// regular alias of the same name, exactly as `alias -g` does.
func (r *Runner) SetGlobalAlias(name, value string) {
	r.defineAlias(name, value, AliasGlobalKind)
}

// SetSuffixAlias writes the second namespace, keyed on the extension.
func (r *Runner) SetSuffixAlias(suffix, value string) {
	r.defineAlias(suffix, value, AliasSuffixKind)
}

// RemoveSuffixAlias undefines one, and reports whether there was one. There
// is no global counterpart because there is no separate table to take it out
// of: RemoveAlias is the removal for both kinds, which is what `unalias`
// having no `-g` says.
func (r *Runner) RemoveSuffixAlias(suffix string) bool {
	return r.removeAlias(suffix, AliasSuffixKind)
}

// CommandsOnPath is every name PATH would resolve, to the path it resolves to.
//
// The listing half of the lookup [Runner.LookPath] does one name at a time,
// and against the same two things: the *runner's* PATH and the *runner's*
// directory, never the process's. That is the rule lookpath.go exists for —
// delegating to os/exec once produced a shell where `PATH=/tmp/mine` still
// found everything on the developer's machine — and it matters more here, not
// less, because this answers about every name at once.
//
// **Earlier PATH entries win**, which is the same rule a single lookup
// follows: two directories holding `ls` resolve to the first one's.
//
// It reads directories, which is what makes it a fact about the machine and
// not about the Runner — but so is every command this shell has ever run, and
// the search is the identical one. Nothing process-wide is touched and no
// state is kept: a caller asking twice with a different PATH gets two answers,
// which is the point of a view.
func (r *Runner) CommandsOnPath() map[string]string { return r.pathEntries(true) }

// PathEntries is every name the directories on PATH hold, to the path of the
// first one holding it — what [Runner.CommandsOnPath] lists before it asks
// whether the entry would run.
//
// For a shell whose command table is filled by *listing* the directories
// rather than by searching for one name: measured 2026-09-30 on zsh 5.9.2,
// `whence -m 'z*'` over a PATH holding a directory, a file without the
// execute bit and a dangling symlink names all three — the table holds what
// the directory holds, and nothing checks it until something tries to run
// it. Earlier PATH entries win, as they do in a lookup.
func (r *Runner) PathEntries() map[string]string { return r.pathEntries(false) }

// readDirNames is the names a directory holds, in the order the directory
// gives them. Not os.ReadDir, which sorts and builds an entry per name: the
// walk below wants only the names, and which of two directories wins a name
// is decided by PATH's order, never by an order inside one directory. A zsh
// start fills the command table from PATH twice, about two thousand names
// each time (#6363).
func readDirNames(dir string) ([]string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Readdirnames(-1)
}

// pathEntries is the one walk both listings share, so the two cannot come to
// disagree about which directory wins or how a relative entry is resolved.
func (r *Runner) pathEntries(runnableOnly bool) map[string]string {
	out := map[string]string{}
	path, _ := r.getVar("PATH")
	for _, entry := range r.pathElements(path) {
		if !filepath.IsAbs(entry) && r.sem().CommandTableHoldsOnlyAbsoluteEntries == Yes {
			// The table these listings are knows no relative entry: measured
			// 2026-10-05 on zsh 5.9.2, `PATH=b3:$PWD/b2; ${(k)commands}`
			// names what `b2` holds and nothing only `b3` does (#6069). See
			// Semantics.CommandTableHoldsOnlyAbsoluteEntries.
			continue
		}
		dir := entry
		if dir == "" {
			dir = "."
		}
		names, err := r.pathDirNames(r.absolute(dir))
		if err != nil {
			// A PATH entry that is not a directory is not an error: real
			// shells carry stale entries for years and say nothing.
			continue
		}
		for _, name := range names {
			if _, taken := out[name]; taken {
				continue
			}
			if runnableOnly && r.runnable(r.pathCandidate(dir, name)) != nil {
				continue
			}
			// The table's spelling and not the path that runs — see
			// Runner.spelledPathHit.
			out[name] = r.spelledPathHit(entry, name)
		}
	}
	return out
}

// MarkReadonly freezes a name against assignment, which is what `readonly`
// and `typeset -r` do.
//
// For a dialect whose *produced* parameter a script must not write to. One
// shell's `builtins` association is readonly and its neighbors are not, and
// the difference has to be sayable: a produced association with no writer
// would otherwise take an assignment into a stored table and shadow itself,
// where this refuses with the sentence the dialect already has for the case.
func (r *Runner) MarkReadonly(name string) { r.markReadonly(name) }

// SetSilentToPrint makes a `-p` listing write nothing for name, named or in a
// whole listing, at 0, where the bare listing still has its row — for a
// dialect whose own tables are listed that way. Measured 2026-10-02 on zsh
// 5.9.2: after `zmodload zsh/parameter`, `typeset -p builtins` writes
// nothing and `readonly -p` lists none of that module's frozen tables, while
// `typeset` lists `association readonly builtins`; zsh/system's and
// zsh/datetime's frozen tables, `sysparams` and `epochtime`, list under `-p`
// as `typeset -Ar sysparams`. So it is a fact about each table and not a rule
// about frozen ones, and the dialect names them (#5142).
func (r *Runner) SetSilentToPrint(name string) {
	if r.silentToPrint == nil {
		r.silentToPrint = map[string]bool{}
	}
	r.silentToPrint[name] = true
}

// MarkInteger puts the integer attribute on a name, which is what
// `typeset -i` does.
//
// For a dialect whose *own* parameters carry it. `$EUID`, `$UID`, `$PPID` and
// `$OPTIND` are ordinary stored names here — nothing produces them, so
// [Runner.SetDynamicDeclaration] has no producer to attach a letter to — and
// the shell being modeled lists all four with `-i` and three of them with `-r`
// besides. Measured 2026-09-18: `declare -p EUID` is `declare -ir EUID="501"`
// there and was `declare -- EUID="501"` here, and the readonly half is not
// cosmetic — that shell *refuses* `EUID=0` where this one took it (#3099).
//
// It is the attribute table and not a listing's letters, deliberately: the
// letter on one of these names really does change what an assignment to it
// means, which is the difference between this and ProducedDeclaration.
func (r *Runner) MarkInteger(name string) {
	r.attrSet(name, attrInteger)
}

// UnmarkInteger takes the integer attribute back off a name, which is what
// `typeset +i` does, for a dialect that put it there.
func (r *Runner) UnmarkInteger(name string) { r.attrClear(name, attrInteger) }

// MarkExported puts the export attribute on a name, which is what `export`
// does — so the name reaches a child's environment and a listing writes it
// with the export word.
//
// For a dialect whose *own* parameter carries it. Measured 2026-09-27 on zsh
// 5.9.2 under `-f` from a script file: `${(t)LOGNAME}` is `scalar-export` in
// a shell started with `env -i`, so the shell exports the name rather than
// merely passing on one it was handed — and this shell had no way to say so
// about a name it makes itself.
//
// The attribute table and not a listing's word, deliberately, which is the
// same split MarkInteger draws: the export really does change what a child
// sees, and [Runner.SetDynamicDeclaration] would only have changed how the
// name describes itself.
func (r *Runner) MarkExported(name string) {
	r.exportedPut(name, true)
}

// MarkHidden keeps a name's *value* out of the listings, which is what
// `typeset -H` does.
//
// A produced association needs it for the same reason a produced scalar never
// needed anything: a produced name is not in any of the tables a listing walks,
// so it stays out by itself — until some other attribute puts it there.
// Marking one readonly does exactly that, and a listing would then print the
// whole of a table the shell generates. Measured in the shell this models: its
// readonly `builtins` appears in `typeset -r` as a bare name with no `=` and
// no value, and in a plain `typeset` not at all.
func (r *Runner) MarkHidden(name string) {
	r.attrSet(name, attrHidden)
}

// MarkLocal says that a produced parameter belongs to the *call* that
// registered it, which is what makes a shell describe it as local.
//
// [Runner.ParameterAttributes] otherwise reads locality off the scope stack,
// and a parameter a call opens has no scope to be found in: SetDynamic and
// UnsetDynamic are how it arrives and leaves, and neither of them enters a
// function. So the fact is true of the parameter and invisible to the only
// thing that could have derived it, and a dialect that knows it has to say
// it. The line parameters a line editor's widget reads are the case this was
// added for: `${(t)BUFFER}` inside a widget is `scalar-local-special` in the
// shell being modeled, and every one of them was missing the middle word.
//
// It travels with the parameter rather than outliving it: UnsetDynamic lifts
// it, for the same reason it lifts the readonly mark, so a script that is not
// running a widget does not find an ordinary variable calling itself local.
func (r *Runner) MarkLocal(name string) {
	if r.localMarked == nil {
		r.localMarked = map[string]bool{}
	}
	r.localMarked[name] = true
}

// SetAliasNotReported keeps a name out of every answer the `type` family
// gives while an alias stands under it, and leaves everything else about the
// alias alone.
//
// One shell in the panel ships four preset aliases it will not report, and
// they are exactly that dialect's **declaration words**. Measured 2026-09-18
// on ksh93u+ 2012-08-01, a script file under `env -i PATH=/usr/bin:/bin
// LC_ALL=C` with standard input on /dev/null:
//
//	whence integer      1, `whence: integer: not found`
//	whence -v integer   1, the same          whence -a integer   1, the same
//	command -v integer  1, silent            command -V integer  1, the same
//	type integer        1, the same          whence -q integer   1, silent
//	alias integer       0, `integer='typeset -li'`
//	integer zz=3        0, and `$zz` is 3
//
// against `autoload`, `source`, `times`, `hash` and every other preset alias
// that shell ships, each of which is reported in full. So the alias is there,
// the word expands, and `alias` lists it — one family of builtins declines to
// speak for it.
//
// **A mark rather than a set of spellings**, because a rule about names gets
// a measured row wrong. Giving one of the four a new value keeps it hidden —
// `alias integer='echo hi'; whence -v integer` is still not found — and
// taking it away and defining it again does not: `unalias float; alias
// float=ls; whence -v float` reports normally. So what the shell carries is
// bookkeeping on the name, which a redefinition leaves and a removal clears.
//
// Call it wherever the dialect is installed; it needs no alias to be there
// yet, and a name with no alias under it is reported as the nothing it is.
func (r *Runner) SetAliasNotReported(name string) {
	if r.unreportedAliases == nil {
		r.unreportedAliases = map[string]bool{}
	}
	r.unreportedAliases[name] = true
}
