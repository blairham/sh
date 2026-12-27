// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"context"
	"strconv"
	"strings"

	"github.com/blairham/sh/interp"
)

// The `zsh/parameter` module: this shell's own tables, presented as
// associations a script can read.
//
// Measured 2026-09-06 against zsh 5.9.2 with a scratch HOME and no startup
// files. Nineteen of the module's thirty-three parameters are **implemented**.
// Five of them are the five a real plugin manager reads, counted in
// `~/.zi/bin/zi.zsh`: `functions` 46 times, `options` 24, `commands` 3,
// `builtins` 2 and `aliases` 1; the other ten arrived one reader at a time —
// `funcstack` for the completion system, `galiases` and `saliases` for the
// two alias namespaces, `nameddirs` for `hash -d`, `parameters` for
// `${(t)name}`, `reswords` for a highlighter, `history` for the
// autosuggestion drawn at a prompt on every keystroke (#4408), and the three
// call-stack arrays — `functrace` for a tracing handler saying where it was
// entered from (#4447), `funcfiletrace` for the same call site as a file and
// a line (#4470) and `funcsourcetrace` for where each unit was *defined*,
// which is how a shipped completion finds its own directory (#4469), and the
// three job parameters — `jobstates`, `jobtexts` and `jobdirs`, over a table
// `jobs` already lists (#4760). The
// other fourteen are sorted into two kinds, and which
// kind a parameter is in is a statement about this shell rather than about
// how far along it is:
//
//   - **Seven are empty, and that is the right answer.** Each reports on
//     something that cannot happen here, and the thing that cannot happen
//     refuses by name where it is asked for — `alias -g`, `alias -s`,
//     `disable -p` and `hash -d` are `bad option`, and `disable -a`, `-f`
//     and `-r` are `not implemented yet`. Nothing is disabled, there are no
//     global or suffix aliases and no named directories, so an empty table
//     is *true*, and it starts reporting by itself the day one of those
//     letters lands. See zshEmptyParams, whose second column is what each is
//     waiting on and which the tests hold to it.
//   - **Seven are absent**, and they refuse by name when a script reads
//     one — `modules: parameter not implemented yet`, at the expansion
//     that asked. None of them reads as empty, which is the whole reason
//     the module can load without them; see the note on the module rule in
//     zmodload.go and [interp.Runner.SetAbsentParameter].
//
// **Every one of them is a view and not a snapshot**, and that is the whole
// of what this file has to get right. A table filled in once would be correct
// until the first `f() { … }` and quietly wrong afterwards — quietly, because
// nothing about it changes shape: the caller still reads an association, still
// gets a value or an empty string, and is never told it stopped tracking. The
// producers below are called at the moment the parameter is read, so read,
// mutate, read again in one shell gives three answers where a snapshot gives
// one. The tests prove it that way round rather than by asserting that a value
// looks right, because a snapshot taken late enough passes the second kind of
// test.
//
// Where a script may write to one, it is written **through** to the thing the
// view is of — assigning to `functions[f]` defines a function, and unsetting
// the element undefines it. That is not a flourish: a write that landed in the
// stored table would shadow the producer from then on, since a stored table is
// what a read finds first. `builtins` is readonly here because it is readonly
// in zsh, and `commands` writes through to the command hash — see
// writeZshCommand, which is what #2554's table made possible and #2631
// wired.
//
// **`unset "name[key]"` is a write, and it is not the same write as an
// assignment.** Each of the four below settles it separately, because what an
// unset *means* differs per table and a single rule for all of them was wrong
// in both directions (#1527):
//
//   - `functions` and `aliases` undefine, which is the assignment run
//     backwards and needs nothing said.
//   - `options` **turns the option off** — measured, not guessed: `setopt
//     noclobber; unset "options[noclobber]"` lets the next `>` truncate, and
//     an option that is *on by default* goes to `off` rather than back to its
//     default. An unknown name is silent where the assignment's is `no such
//     option`, and a fixed option is `can't change option` through either.
//   - the ten empty ones are **silent**. The assignment refuses because a
//     caller that believes it arranged a global alias would be told nothing
//     at either end; an unset asks for absence, and absence is what the table
//     already has, so there is nothing left to warn about and the read
//     afterwards agrees with zsh's.
//   - `commands` **forgets a hashed command**, which is the assignment run
//     backwards the way the first two are — and it is the case that shows
//     these are four answers and not one rule, because the other shell in the
//     tree with the same shape goes the other way: bash's `unset
//     "BASH_CMDS[q]"` leaves the entry alone. It refused here until #2631,
//     and the reason was the *read* rather than the write — with `$commands`
//     a PATH search every time, a removal would have changed nothing the next
//     `${commands[ls]}` said.
//
// #1527 was filed the other way round — that `unset "functions[m]"` should
// *refuse*, because zsh 5.9.2 answers `functions: assignment to invalid
// subscript range` and leaves the function standing. It does, and the reason
// is not about `unset` on this table at all: in a shell where nothing has
// touched `$functions` yet, the name is still zsh's autoload stub for the
// module and its value is the string `zsh/parameter`, so the subscript is read
// as *arithmetic against a scalar* — `functions[1]` shortens that string to
// `sh/parameter` and the next read of the parameter fails to load a module by
// that name. Every other access materializes the parameter first and an
// `unset` is the one that does not. With the module loaded — which is the
// state every script that reads `$functions` is in, and which the plugin
// manager this was found in guarantees on its own line 232 — real zsh removes
// the function at status 0, exactly as here. Modeling the refusal would have
// meant reproducing a zsh bug against a state this shell cannot be in.

// registerParameterModule installs all thirty-three: nineteen as views, seven
// as empty views, and seven as refusals.
func registerParameterModule(r *interp.Runner) {
	r.SetDynamicAssoc("functions", zshFunctionsView)
	// And the same table read one key at a time, which is what nearly every
	// read of it is. See zshFunctionValue.
	r.SetDynamicAssocElement("functions", zshFunctionValue)
	// A read of it only answers: the body text is kept once printed, and
	// an autoload stub's value is read off the stub. So a plain element read
	// may answer `${functions[name]}` itself (#6423).
	r.MarkDynamicAssocElementPure("functions")
	// And its names alone, which is what a plugin manager snapshotting the
	// function table around each plugin reads. See zshFunctionNames.
	r.SetDynamicAssocKeys("functions", zshFunctionNames)
	r.SetDynamicAssocWriter("functions", writeZshFunction)
	hideModuleParameter(r, "functions")
	r.SetDynamicAssoc("options", zshOptionsView)
	r.SetDynamicAssocElement("options", zshOptionValue)
	r.SetDynamicAssocWriter("options", writeZshOption)
	hideModuleParameter(r, "options")
	r.SetDynamicAssoc("commands", zshCommandsView)
	r.SetDynamicAssocElement("commands", zshCommandValue)
	r.SetDynamicAssocWriter("commands", writeZshCommand)
	hideModuleParameter(r, "commands")
	r.SetDynamicAssoc("builtins", zshBuiltinsView)
	// Readonly rather than given a writer, which is zsh's own answer:
	// `builtins[x]=y` is `read-only variable: builtins` there. A produced
	// association with neither would take the assignment into a stored table
	// and shadow itself.
	r.MarkReadonly("builtins")
	// Silent to `-p`, as zsh/parameter's frozen tables are; see
	// interp.Runner.SetSilentToPrint.
	r.SetSilentToPrint("builtins")
	// And hidden with it, which is not decoration: readonly is an attribute,
	// an attribute puts the name in the tables a listing walks, and a listing
	// would then write out every builtin this shell has as an assignment
	// somebody could source back. Measured — zsh's own `typeset -r` writes
	// `builtins` as a bare name.
	hideModuleParameter(r, "builtins")
	r.SetDynamicAssoc("aliases", zshAliasesView)
	r.SetDynamicAssocWriter("aliases", writeZshAlias)
	// The four names below are the ones a *replacing* whole-table assignment
	// empties first — `aliases=(b y)` leaves a previously defined `a`
	// undefined, where `commands=(b /bin/echo)` keeps one. Measured on zsh
	// 5.9.2 with two different keys, because a probe that replaced a table
	// with a literal naming the same key cannot tell emptying from merging.
	// See interp.Runner.SetDynamicAssocEmptiedByReplacement for the table.
	r.SetDynamicAssocEmptiedByReplacement("aliases")
	hideModuleParameter(r, "aliases")
	// And the named directories, which is the same shape over a table this
	// shell owns rather than over the aliases: `hash -d a=/tmp` takes
	// `${#nameddirs}` from 0 to 1 and `nameddirs[x]=/tmp` defines one, both
	// measured on zsh 5.9.2 (#2191).
	r.SetDynamicAssoc("nameddirs", zshNamedDirsView)
	r.SetDynamicAssocWriter("nameddirs", writeZshNamedDir)
	r.SetDynamicAssocEmptiedByReplacement("nameddirs")
	hideModuleParameter(r, "nameddirs")
	// The other two kinds, each with its own parameter, which is how this
	// shell says they are three namespaces rather than one table with flags:
	// `alias -g G=x; alias r=y; alias -s t=z` leaves `${(k)aliases}` naming
	// `r` alone, `${(k)galiases}` naming `G` and `${(k)saliases}` naming `t`.
	// Measured (#2081).
	r.SetDynamicAssoc("galiases", zshGlobalAliasesView)
	r.SetDynamicAssocWriter("galiases", writeZshGlobalAlias)
	r.SetDynamicAssocEmptiedByReplacement("galiases")
	hideModuleParameter(r, "galiases")
	r.SetDynamicAssoc("saliases", zshSuffixAliasesView)
	r.SetDynamicAssocWriter("saliases", writeZshSuffixAlias)
	r.SetDynamicAssocEmptiedByReplacement("saliases")
	hideModuleParameter(r, "saliases")
	// `$ERRNO`, which is this shell's own parameter rather than one the
	// `zsh/system` module brings: measured, `ERRNO=13; cat /no/such; echo
	// $ERRNO` answers with the number the *call* left and not the 13, in a
	// shell that has loaded nothing.
	r.SetDynamic("ERRNO", zshErrnoValue)
	r.SetDynamicWriter("ERRNO", writeZshErrno)
	r.SetDynamicArray("funcstack", funcstackNames)
	// Readonly and hidden, the pair every other produced view here carries and
	// for the same two reasons — and the one view that was left without it.
	// Measured 2026-09-27 on zsh 5.9.2 under `-f`: `${(t)funcstack}` is
	// `array-readonly-hide-hideval-special`, `funcstack=(a b)` is `read-only
	// variable: funcstack` and so is `unset funcstack`, and `typeset -p
	// funcstack` writes nothing at all. This shell took all three (#4812).
	r.MarkReadonly("funcstack")
	// Silent to `-p`, as zsh/parameter's frozen tables are; see
	// interp.Runner.SetSilentToPrint.
	r.SetSilentToPrint("funcstack")
	hideModuleParameter(r, "funcstack")
	// And the same stack said the other way round: where each of those units
	// was entered from. It is the parameter a `DEBUG` trap or a tracing
	// function reads to say where it was called from, so an absent one did
	// not leave a field blank — it stopped the handler (#4447). See
	// functraceEntries for the measurement.
	r.SetDynamicArray("functrace", functraceEntries)
	// Readonly and hidden, the pair `builtins` needs and for the same two
	// reasons: zsh answers `functrace=(a b)` with `read-only variable:
	// functrace`, and a produced array with neither would take the assignment
	// into a stored array that then shadows the producer. Measured on zsh
	// 5.9.2: `${(t)functrace}` is `array-readonly-hide-hideval-special` and
	// `typeset -p functrace` writes nothing.
	r.MarkReadonly("functrace")
	// Silent to `-p`, as zsh/parameter's frozen tables are; see
	// interp.Runner.SetSilentToPrint.
	r.SetSilentToPrint("functrace")
	hideModuleParameter(r, "functrace")
	// And the same call site written as a file and an absolute line, which is
	// the field `$functrace` declines to give whenever the call was made
	// inside a function body — see funcfiletraceEntries for what the two say
	// about one frame and why a handler cannot derive one from the other
	// (#4470).
	r.SetDynamicArray("funcfiletrace", funcfiletraceEntries)
	r.MarkReadonly("funcfiletrace")
	// Silent to `-p`, as zsh/parameter's frozen tables are; see
	// interp.Runner.SetSilentToPrint.
	r.SetSilentToPrint("funcfiletrace")
	hideModuleParameter(r, "funcfiletrace")
	// And the third question about the same frames: where the unit running in
	// each was *defined*. It is this shell's `${BASH_SOURCE[0]}`, so an absent
	// one stopped a shipped completion at the moment somebody pressed Tab
	// (#4469). See funcsourcetraceEntries.
	r.SetDynamicArray("funcsourcetrace", funcsourcetraceEntries)
	r.MarkReadonly("funcsourcetrace")
	// Silent to `-p`, as zsh/parameter's frozen tables are; see
	// interp.Runner.SetSilentToPrint.
	r.SetSilentToPrint("funcsourcetrace")
	hideModuleParameter(r, "funcsourcetrace")
	// All three carry the readonly-and-hidden pair for the reasons `functrace`
	// records just above, measured the same way: `funcfiletrace=(a b)` and
	// `funcsourcetrace=(a b)` are both `read-only variable: <name>` at status
	// 1, `${(t)…}` is `array-readonly-hide-hideval-special` for each, and
	// `typeset -p` writes nothing for either.
	// `$reswords`, which is what a highlighter reads before it can tell a
	// reserved word from a command — see reswords.go for the measurement and
	// for why this one is a list rather than a producer over a live table.
	r.SetDynamicArray("reswords", zshReservedWordsView)
	// Readonly and hidden, the pair `builtins` needs and for the same two
	// reasons. Measured: `${(t)reswords}` is
	// `array-readonly-hide-hideval-special` in zsh 5.9.2, `reswords=(a b)` is
	// `read-only variable: reswords`, and a plain `typeset` writes
	// `array readonly reswords` with no value.
	r.MarkReadonly("reswords")
	// Silent to `-p`, as zsh/parameter's frozen tables are; see
	// interp.Runner.SetSilentToPrint.
	r.SetSilentToPrint("reswords")
	hideModuleParameter(r, "reswords")
	// And its switched-off half, typed alike: `${(t)dis_reswords}` is
	// `array-readonly-hide-hideval-special` too, measured 2026-10-02 (#5142).
	r.SetDynamicArray("dis_reswords", zshDisabledReservedWordsView)
	r.MarkReadonly("dis_reswords")
	r.SetSilentToPrint("dis_reswords")
	hideModuleParameter(r, "dis_reswords")
	r.SetDynamicAssoc("parameters", zshParametersView)
	r.SetDynamicAssocElement("parameters", zshParameterValue)
	// And its names alone, which `${(k)parameters}` and a key search such as
	// `${parameters[(I)PREFIX_*]}` read without a description of any of them.
	// See zshParameterNames.
	r.SetDynamicAssocKeys("parameters", zshParameterNames)
	// Building the table changes nothing, so `${+parameters}` need not —
	// F-Sy-H asks it for every word of the line at every keystroke (#6363).
	r.SetDynamicAssocSetWithoutBuilding("parameters")
	// Readonly and hidden together, the pair `builtins` needs and for the same
	// two reasons: zsh answers `parameters[x]=y` with `read-only variable:
	// parameters`, and a produced table with neither would take the assignment
	// into a stored table that then shadows the producer. See MarkHidden's
	// note above — an attribute puts the name in the tables a listing walks.
	r.MarkReadonly("parameters")
	// Silent to `-p`, as zsh/parameter's frozen tables are; see
	// interp.Runner.SetSilentToPrint.
	r.SetSilentToPrint("parameters")
	hideModuleParameter(r, "parameters")
	registerArgv(r)
	registerTheSpecialParameterListing(r)
	// `${(t)name}` is the one-name spelling of the table above, and it is
	// the same words: a script asking what it was handed and a script
	// reading `$parameters` must not be told two different things about one
	// parameter.
	r.SetParameterTypeWord(describeParameter)
	registerEmptyParameters(r)
	// The eleventh view, in a file of its own because what it views is the
	// history list rather than a table this package keeps. See
	// historyparam.go.
	registerHistoryParameter(r)
	// The three views over the job table, in a file of their own for the
	// reason the history parameter is: what they view is the shell's job
	// bookkeeping rather than a table this package keeps. See jobparam.go.
	registerJobParameters(r)
	// The six that left the absent roster in #4909, each in a file of its
	// own because each reports on a different thing: the pattern language,
	// the module roster, the process's groups, where each function was read
	// from, the words of the history list, and the users looked up.
	registerPatternCharacters(r)
	registerModuleRoster(r)
	registerUserGroups(r)
	registerFunctionsSource(r)
	registerHistoryWords(r)
	registerUserDirs(r)
	registerAbsentParameters(r)
}

// zshEmptyParams are the seven parameters of the module that are empty in this
// shell and *right* to be, each with the thing it reports on.
//
// Not stubs. A stub is a value nobody produced standing in for one nobody can;
// these are answers. `$galiases` is every global alias, `alias -g` is
// `bad option` here, so there are none and the table is empty — the same
// sentence a real zsh writes with none defined. Measured against zsh 5.9.2:
// all eight are empty in a fresh shell there too.
//
// `nameddirs` was the eighth and has left this list: `hash -d` works now, so
// the table it reports on exists and an empty answer would be a lie rather
// than an answer (#2191). It is a view over that table below, which is the
// route out of here #2517 took for `$reswords` and #1137 described in
// advance: what was missing was never the parameter.
//
// The second column is what each is waiting on, and it is load-bearing rather
// than a comment: the tests run that exact line and require it to still
// refuse. The day `alias -g` works, `$galiases` is silently wrong and nothing
// else in this file would have noticed — so the test fails instead, at the
// name of the parameter that has to move with it (#1137).
//
// zsh's own types decide the rest. Six are associations and two are arrays,
// and `dis_functions_source`, `dis_patchars` and `dis_reswords` are readonly
// there — which is also what keeps a produced table from being shadowed by a
// write, the way `builtins` is.
var zshEmptyParams = []struct {
	name     string
	waitsFor string
	array    bool
	readonly bool
}{
	{name: "dis_aliases", waitsFor: "disable -a"},
	// The *disabled builtins*, which sat on the absent roster while its
	// seven siblings sat here — and it belongs here for the identical
	// reason. A builtin is in this table only once `disable` has taken it
	// out of the live one, `disable -b` is `bad option` here, so there are
	// none and the table is empty: the same sentence a real zsh writes with
	// none disabled. Measured 2026-09-27 on zsh 5.9.2 with `zsh/parameter`
	// loaded, `${#dis_builtins}` is 0 in a fresh shell there too, and
	// `${(t)dis_builtins}` is `association-readonly-hide-hideval-special`
	// — the readonly word `$builtins` carries and `$dis_aliases` does not
	// (#4909).
	{name: "dis_builtins", waitsFor: "disable -b", readonly: true},
	// `dis_functions` and `dis_functions_source` have left this list: they
	// are the switched-off table `disable -f` fills, and are views of it now.
	// See disfunctions.go.
	// The *disabled* half of the two kinds #2081 added, and they are still
	// honestly empty: an alias is in these tables only once `disable` has
	// taken it out of the live one, and `disable -a` — which covers the
	// regular and the global kind alike — and `disable -s` are both `not
	// implemented yet` here. The letter each waits on moved with the
	// feature; the emptiness did not.
	{name: "dis_galiases", waitsFor: "disable -a"},
	{name: "dis_patchars", waitsFor: "disable -p", array: true, readonly: true},
	// `dis_reswords` has left this list: it is the switched-off table
	// `disable -r` fills now. See reswords.go.
	{name: "dis_saliases", waitsFor: "disable -s"},
}

// registerEmptyParameters installs the seven as *views* that happen to be
// empty rather than as empty tables.
//
// A view rather than a stored table for the reason every other one here is:
// a stored table is what a read finds first, so a name given one has stopped
// answering for anything from that moment. These produce nothing today
// because there is nothing to produce, and the producer is where the answer
// goes when there is.
func registerEmptyParameters(r *interp.Runner) {
	for _, p := range zshEmptyParams {
		if p.array {
			r.SetDynamicArray(p.name, func(*interp.Runner) []string { return nil })
		} else {
			r.SetDynamicAssoc(p.name, func(*interp.Runner) interp.AssocArray { return nil })
		}
		if p.readonly {
			// zsh's own attribute, and the same pair `builtins` needs: a
			// produced table with neither a writer nor this would take an
			// assignment into a stored table and shadow itself, and readonly
			// alone would put the name in the tables a listing walks.
			r.MarkReadonly(p.name)
			r.SetSilentToPrint(p.name)
			hideModuleParameter(r, p.name)
			continue
		}
		r.SetDynamicAssocWriter(p.name, refuseEmptyParameterWrite(p.name, p.waitsFor))
		// Empty is not a reason to describe the name differently: the four
		// that reach here read `association-hide-hideval-special` in zsh 5.9.2
		// exactly as the tables that have something in them do.
		hideModuleParameter(r, p.name)
	}
}

// refuseEmptyParameterWrite is `galiases[x]=ls` — which in zsh defines a
// global alias, and here has nothing to define it with.
//
// Refused by the name of the letter that is missing, so the sentence is a
// to-do rather than a wall: `galiases[x]: alias -g is not implemented yet`.
// Silence would be worse than a wall — a caller that believes it has arranged
// for a global alias and reads the table back empty is told nothing at either
// end.
//
// **An unset is not that caller**, and used to get the same sentence (#1527).
// `unset "galiases[x]"` asks for the key to be absent, the table it is asked
// of is empty and stays empty, and the read afterwards is the empty string in
// this shell and in zsh alike — so there is no answer left for the caller to
// be misled by and nothing the refusal could still be protecting. Measured:
// zsh is silent at status 0 for `unset "galiases[f]"` and for
// `unset "nameddirs[x]"`. `commands` is the table where this reasoning does
// *not* carry, and the note at the top of this file says why.
func refuseEmptyParameterWrite(name, waitsFor string) func(*interp.Runner, string, string, bool) {
	return func(r *interp.Runner, key, _ string, set bool) {
		if !set {
			return
		}
		r.Diagnosef("%s[%s]: %s is not implemented yet\n", name, key, waitsFor)
	}
}

// zshAbsentParams are the seven this shell has not got at all.
//
// Every one of them is non-empty, or can be, in a shell that has it: `$modules`
// is 14 entries in a fresh zsh, `$parameters` 214, `$patchars` 15,
// `$usergroups` 16, and the history word list fills as a session runs.
// So none of them can be answered with an empty table the way the eight above
// are — an empty `$patchars` is not "no pattern characters", it is "nobody
// asked the shell" — and each refuses by name instead. `$reswords` was the
// sixteenth and left this list for the views above (#2517), which is the
// route out of it: the table it reports on was already known, and what was
// missing was the parameter. `$history` left it the same way and for the same
// reason (#4408) — `fc` had kept the list all along — and it is the one that
// says what the cost of staying on this list is, since a prompt read it on
// every keystroke and wrote the refusal over the line being typed.
//
// `functrace` was the fourteenth and left by that same route (#4447): the
// stack it reports on is the one `$funcstack` already walks, so what was
// missing was the parameter and never the fact. `funcfiletrace` and
// `funcsourcetrace` left together behind it (#4470, #4469), being that same
// walk asked for a different field — which is why they share its frame
// selection rather than each carrying one, and why the three arrays cannot
// come to disagree about how many elements there are.
//
// What each would cost is surveyed in #1137: some are answerable from a table
// this shell already keeps and the rest need a seam that does not exist.
// Neither is a distinction a script can see, so it is not one this file makes;
// both kinds refuse identically until they are implemented.
//
// `jobstates`, `jobtexts` and `jobdirs` left together in #4760, by the route
// `reswords` took: the job table they report on is the one `jobs` already
// lists and `jobs -d` already names a directory from, so what was missing was
// the publication and never the fact. See jobparam.go.
//
// `dirstack` was the eleventh and left in #4592, by the same route and for
// the same reason: the stack it reports on is the one `pushd`, `popd` and
// `dirs` already kept, so what was missing was the parameter. It is the one
// that could never have been answered with an empty array — an empty stack
// here would have been a claim and not an answer — and it is also the one
// that stopped being a *view* on the way out, because real zsh lets a script
// assign to it. The prelude keeps the array under that name outright, so
// `$dirstack` and `dirs` cannot come to disagree; see dialect/zsh/prelude.go.
//
// One of the seven is worth naming, because it looks like it belongs with the
// empty ones and does not. `userdirs` fills as `~user` is expanded, and
// `~root` here does not expand — but it does not *refuse* either, it stays
// literal, so there is no line to hold an honesty check against and no way to
// tell "no users looked up yet" from "this shell cannot look one up".
// **The roster is empty**, and the list is kept rather than deleted because
// what it holds is the shape of a parameter this shell has not got, and the
// next one to be named by a module will arrive with nothing to join. Its last
// seven left in #4909, by the four routes above: `dis_builtins` to the empty
// tables, `modules`, `usergroups` and `functions_source` to views over facts
// this shell already kept, `patchars` to a measured constant, `historywords`
// to the list `$history` already publishes, and `userdirs` to a view that is
// empty because the reference's is — see userdirs.go, where the control that
// makes that a reading rather than a stub is recorded.
var zshAbsentParams = []string{}

// registerAbsentParameters makes each of them refuse by name when it is read,
// and refuse an assignment as the read-only names they are.
//
// "All but one of them" until #4592, which is the exception leaving rather
// than the rule changing: `dirstack` was the one name here a script could
// assign to, because in zsh assigning it is how a script sets the directory
// stack — and a name a script can write is a poor fit for a roster of names
// the shell has not got. It has the stack now and is no longer on the list,
// so the freeze has no exception left to carry.
//
// The parameter's own call site, which is what a builtin has had all along —
// see [interp.Runner.SetAbsentParameter]. `zregexparse` is the shape: nothing
// is registered under the name, `whence -w zregexparse` says `none`, and the
// line that calls it is where a script finds out. A parameter had no such
// line until this, which is why one absent parameter used to hold thirty-two
// others shut.
//
// **The freeze is the other half of the same fact** and was missing: a name
// this shell has not got was one a script could take over — `modules=(a b
// c)` made an ordinary array here and is `read-only variable: modules` at
// status 1, fatally, in the shell being modeled. So a script probing for the
// module by writing the name got a value where it should have been stopped,
// and a test in this package asserted that (#1604). The element spelling
// refuses too: `modules[1]=q` is the same sentence naming the table.
//
// `unset` of one is still allowed, which is measured rather than tidy: zsh
// answers `unset modules` with a silent 0 while refusing the assignment on
// the line before. See interp's unsetReadonly, which exempts an absent
// parameter for that reason.
func registerAbsentParameters(r *interp.Runner) {
	for _, name := range zshAbsentParams {
		r.SetAbsentParameter(name, "parameter not implemented yet")
		r.MarkReadonly(name)
	}
}

// zshFunctionsView is `$functions`: every function the script has defined, to
// the text of its body.
//
// The names are the *listed* set and not every callable one, which is the
// same distinction `declare -F` makes and the same mechanism behind it. A
// prelude function is this shell speaking (#603): listing `pushd` here would
// hand this dialect's own implementation to a caller as though a person had
// written it, and a caller that captures a shell's state and sources it back
// would then redefine `pushd` on top of the prelude's on every command. That
// bug has been fixed three times through three callers — #1035 for
// `declare -F`, #1081 for `compgen -A function`, #1082 for `unset -f` — and
// this is the fourth, asking the identical predicate through
// [interp.Runner.ListedFuncNames] rather than adding a fifth notion of whose
// a function is.
//
// The body is the lines a listing puts between the braces: tab-indented, no
// header, no trailing newline. Measured against `f(){ echo hi }`, whose value
// is exactly `\techo hi`.
//
// Except for a function whose body has not been read yet, whose value is not
// its listing and not the tree either: `autoload -Uz f1` lists three lines and
// reads back here as the one string `builtin autoload -XU`, unindented. So
// this asks autoloadBodyValue first.
func zshFunctionsView(r *interp.Runner) interp.AssocArray {
	names := r.ListedFuncNames()
	out := make(interp.AssocArray, len(names))
	for _, name := range names {
		if body, ok := autoloadBodyValue(r, name); ok {
			// A name still waiting to be defined holds a third text, which
			// is neither its listing nor the tree printed back — see
			// autoloadBodyValue for the measurement.
			out[name] = interp.Scalar(body)
			continue
		}
		body, ok := r.FunctionBodyText(name)
		if !ok {
			continue
		}
		out[name] = interp.Scalar(body)
	}
	return out
}

// zshFunctionNames is `${(k)functions}`: the names zshFunctionsView yields,
// without rendering a body to yield them.
//
// Every listed name is one of the view's keys. The view skips a name only
// when the shell has no function by it, and the listing is drawn from the
// same function table — so the two cannot part, and a test holds them to
// that across a defined function, one waiting to be autoloaded and one the
// prelude speaks for.
//
// The cost it removes was measured on the maintainer's real configuration
// (powerlevel10k, zi, 31 plugins), 2026-10-05: zi's `.zi-diff-functions`
// reads `${(qk)functions[@]}` around each plugin it loads, and each read
// rendered every function body in the shell through the printer — about 8%
// of the CPU of an interactive start, for six calls.
func zshFunctionNames(r *interp.Runner) []string {
	return r.ListedFuncNames()
}

// zshFunctionValue is `${functions[f]}`: the one key, without rendering the
// rest of the table to reach it.
//
// The same three answers zshFunctionsView gives, in the same order and from
// the same two helpers, which is the contract SetDynamicAssocElement states
// — this is a shorter route to that function's value and not a second
// opinion about it. A name that is not one the listing yields is not a key
// here, so it reads as absent exactly as it would from the built table.
//
// # Why the short route exists
//
// The long one is quadratic in a way that only shows up on a real startup.
// Every read of `${functions[x]}` built the whole association: a body for
// each of the names, each body rendered through the printer, and each name
// asked whether it was still waiting to be defined — which was itself a
// linear scan of the autoload set. Measured on this machine's own startup on
// 2026-09-10, that was **341 renderings costing 10.46 seconds**, out of 13.2
// seconds from process start to a usable prompt. Real zsh answers the same
// reads in half a millisecond, because there the parameter is a view onto
// the shell's function table and a key is a lookup in it.
func zshFunctionValue(r *interp.Runner, name string) (string, bool) {
	if !r.FunctionIsListed(name) {
		return "", false
	}
	if body, ok := autoloadBodyValue(r, name); ok {
		return body, true
	}
	return r.FunctionBodyText(name)
}

// writeZshFunction is `functions[f]=body` and `unset "functions[f]"`, both
// measured: the first defines a function and the second undefines one.
//
// A body that will not parse defines nothing. That is a decision rather than
// an oversight — a function whose body was stored unread fails at the call,
// several hundred lines from the assignment, with a message about something
// the caller did not write.
func writeZshFunction(r *interp.Runner, name, body string, set bool) {
	if !set {
		r.RemoveFunction(name)
		return
	}
	// No file: the body is the script's own text, so the origin stays
	// whatever the definition itself recorded.
	if !zshDefineFromText(r, name, body, "", false) {
		r.Diagnosef("%s: not a function body this shell can read\n", name)
	}
}

// zshOptionsView is `$options`: every option name this shell knows, to `on`
// or `off`.
//
// The namespace is the one `setopt`, `unsetopt` and `[[ -o ]]` already share,
// which is what makes this a view of the same state rather than a second
// answer about it — see setopt.go. It is 197 keys: the 185 canonical names
// `setopt` and `unsetopt` list between them, and the twelve sh and ksh compat
// spellings, which `$options` carries as keys of their own where the listings
// never print them. Measured against real zsh's key set, name for name.
//
// A compat spelling shares its canonical entry's state exactly, negated where
// the two names mean opposite things: `braceexpand` is `on` where
// `ignorebraces` is `off`, and `hashall` and `trackall` are both whatever
// `hashcmds` is.
//
// This is #1080's table under another name — that issue is about `set +o`
// writing bash's 23 names where zsh writes its own — and it is worth saying
// which half was wrong. The *namespace* was already right: `setopt` and
// `unsetopt` here list the same 185 names real zsh does. It was `set +o`
// alone that read the substrate's table, so this parameter does not fix
// #1080 and never touched what was broken there.
func zshOptionsView(r *interp.Runner) interp.AssocArray {
	out := make(interp.AssocArray, len(zshOptions)+len(zshOptionAliases))
	for _, o := range zshOptions {
		out[o.base] = interp.Scalar(onOrOff(o.get(r)))
	}
	for name, alias := range zshOptionAliases {
		if i, ok := zshOptionIndex[alias.base]; ok {
			out[name] = interp.Scalar(onOrOff(zshOptions[i].get(r) != alias.inv))
		}
	}
	return out
}

// zshOptionValue is `${options[extendedglob]}`: one option's state, which is
// an index into the same two tables the view walks.
func zshOptionValue(r *interp.Runner, name string) (string, bool) {
	if i, ok := zshOptionIndex[name]; ok {
		return onOrOff(zshOptions[i].get(r)), true
	}
	if alias, ok := zshOptionAliases[name]; ok {
		if i, ok := zshOptionIndex[alias.base]; ok {
			return onOrOff(zshOptions[i].get(r) != alias.inv), true
		}
	}
	return "", false
}

// onOrOff is how this parameter spells a state.
func onOrOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// writeZshOption is `options[name]=on`, which is `setopt name` written as an
// assignment, and it is the same lookup and the same refusals.
//
// Two complaints and both are measured, and both leave the *command's* status
// at 0 — the assignment says what went wrong and the shell carries on:
// `options[nosuchopt]=on` is `no such option: nosuchopt`, and
// `options[extendedglob]=maybe` is `invalid value: maybe` with the option
// unmoved.
//
// **`unset "options[name]"` turns the option off.** That was written here as a
// refusal — "an unset of an element is neither on nor off and has nothing to
// mean" — and the measurement says otherwise (#1527): zsh moves the option,
// and moves it *off* rather than back to its default, which two probes tell
// apart. `setopt noclobber; unset "options[noclobber]"` lets the next `>`
// truncate the file, so it is the option and not just the view; and `equals`
// and `banghist`, both on in a fresh shell, read `off` afterwards. The refusal
// meanwhile said `invalid value: ` with nothing after the colon and left the
// option standing at status 0, which is a script being told it has turned
// `xtrace` off while the trace goes on.
//
// The one thing an unset does not share with `unsetopt` is what it says about
// a name nobody has: measured silent, where `options[nosuchopt]=on` is `no
// such option`. So the lookup is asked here for that alone — which spelling
// exists — and the move, the fold of the compat spellings and both remaining
// sentences stay setOption's, unduplicated.
func writeZshOption(r *interp.Runner, name, value string, set bool) {
	if !set {
		if _, _, known := resolveOptionName(normalizeOption(name)); !known {
			return
		}
		setOption(r, name, false)
		return
	}
	switch value {
	case "on", "off":
	default:
		r.Diagnosef("invalid value: %s\n", value)
		return
	}
	// A name nobody has is setOption's own complaint, in setOption's own
	// words, and asking here first would be a second copy of one sentence.
	// It was written that way and taken out: the mutant that dropped the
	// check changed nothing any test could see, which is what a duplicate of
	// a rule looks like.
	setOption(r, name, value == "on")
}

// zshCommandsView is `$commands`: the command hash, over the names PATH
// resolves.
//
// Two tables and the hash is the one on top, which is the order the *values*
// are measured in. zsh 5.9.2, `env -i PATH=/usr/bin:/bin`, 2026-09-12:
// `commands[ls]=/bin/echo` makes `ls WOW` print `WOW`, `${commands[ls]}` read
// `/bin/echo`, and `hash` list `ls=/bin/echo` — so an entry a script wrote
// wins over what a search would find, and a name PATH never had is listed
// beside the ones it does.
//
// The PATH half is the search the runner already does for a command word,
// against the *runner's* PATH and directory — see
// [interp.Runner.CommandsOnPath]. That is what makes the view move when PATH
// does, which is a property this parameter has and a bare table would not:
// measured, `PATH=/nonexistent` takes `${+commands[ls]}` from 1 to 0 in the
// same shell.
//
// # What the shell being modeled does instead, and why this does not
//
// There, **any** touch of `$commands` hashes the whole of PATH first and the
// parameter is then a view of the table alone. Measured with
// `PATH=/usr/bin:/bin`: `ls >/dev/null; hash` is one line, and
// `ls >/dev/null; : ${commands[nosuchxyz]}; hash` is 961 — a single read of a
// key the table does not have, and does not gain, fills it from end to end.
//
// Every *value* is the same either way, which is why the union is taken
// instead: the filled table is the PATH scan plus whatever was hashed by
// hand, and that is exactly what this builds. What differs is `hash`'s own
// listing afterwards, and the two reasons not to reproduce it are the same
// two. A producer is asked on every whole-table read — `${(k)commands}`,
// `${#commands}`, a listing that walks the name — so hashing there would make
// an *expansion* quietly rewrite the shell's table 961 entries at a time. And
// the one-key reading below exists because building the view to read a single
// key was measured at nine milliseconds against tens of microseconds for the
// lookup; making it fill the table would put that back and more.
func zshCommandsView(r *interp.Runner) interp.AssocArray {
	fillCommandHashWhereListed(r)
	names := r.HashedCommandNames()
	out := make(interp.AssocArray, len(names))
	for _, name := range names {
		if path, ok := r.HashedCommandPath(name); ok {
			out[name] = interp.Scalar(path)
		}
	}
	return out
}

// fillCommandHash is the fill any touch of `$commands` makes, and `hash -f`:
// every name PATH holds, executable or not unless `hashexecutablesonly` is
// on. Measured on zsh 5.9.2 (#5266): `${(ko)commands[(I)z*]}` names a
// directory and a file with no execute bit, which the option leaves out.
func fillCommandHash(r *interp.Runner) {
	only, _ := conditionOption(r, "hashexecutablesonly")
	r.FillCommandHashFromPath(only)
}

// listsEveryCommand is HASH_LIST_ALL, which decides whether touching
// `$commands` fills the table with every name PATH holds.
func listsEveryCommand(r *interp.Runner) bool {
	on, _ := conditionOption(r, "hashlistall")
	return on
}

// fillCommandHashWhereListed is the fill a touch of `$commands` makes, where
// HASH_LIST_ALL asks for one, and nothing where it does not. Measured
// 2026-10-02 on zsh 5.9.2 (`-f`), from a script file, with a fresh executable
// `tool1` in `path=( $PWD )`, then `rehash`, a read of `$commands[tool1]`,
// and the file removed (#5159):
//
//	                               keys after rehash   after the read   read after rm
//	hashlistall    hashcmds        every name          every name       tool1
//	hashlistall    nohashcmds      every name          every name       tool1
//	nohashlistall  hashcmds        none                tool1            tool1
//	nohashlistall  nohashcmds      none                none             empty
//
// So without the option nothing fills the table, a read of a name it lacks
// searches PATH, and the search is kept only under `hashcmds` — which is why
// a file removed after it was read is still reported then and not otherwise.
// A file added after `rehash` and never looked up is found by the read under
// `nohashlistall` and not under `hashlistall`, whose fill was a snapshot.
// V06parameter's `$commands look-up with no_hash_list_all` is the last row.
func fillCommandHashWhereListed(r *interp.Runner) {
	if listsEveryCommand(r) {
		fillCommandHash(r)
	}
}

// zshCommandValue is `${commands[git]}`: the table, then one PATH search,
// rather than a listing of every directory on PATH.
//
// The same two halves as the view above and in the same order, so the two
// readings agree by construction — which is the contract
// [interp.Runner.SetDynamicAssocElement] states.
//
// The table is read **raw** and not through [interp.Runner.LookPath], and
// that is the one place the two could have parted. `LookPath` checks that a
// hashed path still runs and, in this dialect, forgets it when it does not —
// but the parameter reports what the table holds whether or not it is any
// good: measured, `commands[qq]=/no/such/thing` leaves `${commands[qq]}` as
// `/no/such/thing` and `${+commands[qq]}` as 1 in zsh 5.9.2, with `qq` itself
// still `command not found`. A read that went through the lookup would have
// answered empty for the very entry the line before it wrote.
//
// A name with a slash in it is refused, and that is the other place: the
// view's keys are directory entries and never contain one, where `LookPath`
// would happily resolve `/bin/ls` as a path. So `${commands[/bin/ls]}` is
// empty here, as it is in the table.
func zshCommandValue(r *interp.Runner, name string) (string, bool) {
	if strings.ContainsRune(name, '/') {
		return "", false
	}
	// A single key fills the table too: measured, `hash -r; : ${commands[zz]};
	// hash` lists all of PATH. And the filled table is the whole answer, so a
	// name unset out of it stays out until the table is emptied and filled
	// again: measured, `unset "commands[toolx]"; ${commands[toolx]}` is
	// empty although PATH still holds toolx.
	if listsEveryCommand(r) {
		fillCommandHash(r)
		return r.HashedCommandPath(name)
	}
	// Under `nohashlistall` there is no fill: the table answers what it
	// holds, and a name it does not hold is searched for, and kept only
	// where `hashcmds` keeps what a search finds. See
	// fillCommandHashWhereListed.
	if path, ok := r.HashedCommandPath(name); ok {
		return path, true
	}
	hits := r.LookPathAll(name)
	if len(hits) == 0 {
		return "", false
	}
	if on, _ := conditionOption(r, "hashcmds"); on {
		r.HashCommand(name, hits[0])
	}
	return hits[0], true
}

// writeZshCommand is `commands[c]=/path` and `unset "commands[c]"`, which
// put an entry in the command hash and take one out.
//
// Both go straight to the table, which is what makes this a view in both
// directions rather than a read that happens to agree. Measured on zsh 5.9.2
// with `env -i PATH=/usr/bin:/bin`, 2026-09-12:
//
//	commands[zz]=/bin/echo; zz hi           hi
//	commands[zz]=/bin/echo; hash            zz=/bin/echo
//	commands[ls]=/bin/echo; ls WOW          WOW
//	echo ${#commands}; unset "commands[ls]"; hash   `ls` is gone
//
// The removing half is where the two dialects part, and it is measured rather
// than reasoned from: bash's `unset "BASH_CMDS[q]"` leaves the entry alone and
// this one really takes it out. See [interp.Runner.ForgetHashedCommand],
// which is registered here and deliberately not in dialect/bash.
//
// The whole of this was refused by name until #2631, because the read side
// was a PATH search every time: an entry written to a table nothing read
// would not have changed what the next `${commands[c]}` said, and a removal
// would not have dropped one. Now that both readings go through the table the
// refusal has nothing left to protect.
//
// One row of the measurement is the autoload stub again and not this table at
// all. In a shell where nothing has touched `$commands` yet, `unset
// "commands[ls]"` is `commands: assignment to invalid subscript range` at 1 —
// the same sentence #1527 was filed on for `functions`, and for the reason
// the file comment above gives: the name is still the module's stub holding
// the string `zsh/parameter`, so the subscript is read as arithmetic against
// a scalar. Touch the parameter first and the removal is silent at 0 and the
// entry goes — `echo ${#commands}; unset "commands[ls]"; hash` leaves `ls`
// out. So the refusal is about a name the module has not created yet rather
// than about the table, and the removal is taken here whenever it is asked
// for.
func writeZshCommand(r *interp.Runner, name, value string, set bool) {
	// A write and an unset touch the table as a read does, so they fill it
	// first: measured, `unset "commands[toolx]"` then `${commands[toolx]}` is
	// empty with toolx on PATH, the fill having come before the removal.
	//
	// Not modeled: an unset that is the *first* touch of the parameter in a
	// fresh shell is `commands: assignment to invalid subscript range` there,
	// and here it removes the entry like any other.
	fillCommandHashWhereListed(r)
	if !set {
		r.ForgetHashedCommand(name)
		return
	}
	// The parameter is a door into the hash like `hash name=path`, and
	// restricted mode guards it the same way. See
	// interp.Runner.RestrictedHashPath.
	if r.RestrictedHashPath(value) {
		return
	}
	r.HashCommand(name, value)
}

// zshBuiltinsView is `$builtins`: every builtin this shell has, to `defined`.
//
// A builtin switched off with `disable` is **not a key here** — measured, the
// count drops by one and `${+builtins[cd]}` is 0 — which is why the names come
// from [interp.Runner.BuiltinNames], the set that answers what running the
// word would find, rather than from the wider one that includes the ones put
// aside. zsh keeps those in `$dis_builtins`, which is one of the twenty-three
// parameters not here.
func zshBuiltinsView(r *interp.Runner) interp.AssocArray {
	names := r.BuiltinNames()
	out := make(interp.AssocArray, len(names))
	for _, name := range names {
		out[name] = interp.Scalar("defined")
	}
	return out
}

// zshAliasesView is `$aliases`: every alias defined now, to its text.
//
// The same table `alias` and `unalias` keep. Whether a *word* then expands as
// one is the parser's question and a different one — this shell expands
// aliases from a script file and from standard input and not from `-c`, which
// is measured and lives in syntax.Dialect.ExpandAliases — so an alias is in
// here whether or not the route it was defined on would expand it.
func zshAliasesView(r *interp.Runner) interp.AssocArray {
	return aliasAssoc(r.AliasTable())
}

// writeZshAlias is `aliases[a]=text` and `unset "aliases[a]"`: the same pair
// `alias` and `unalias` are.
func writeZshAlias(r *interp.Runner, name, text string, set bool) {
	if !set {
		r.RemoveAlias(name)
		return
	}
	r.SetAlias(name, text)
}

// zshGlobalAliasesView is `$galiases`: every *global* alias, which is the
// kind expanded wherever a word stands rather than only in command position.
//
// A table of its own here and a shared one inside — see interp.aliasDef —
// because that is what this shell shows: `alias -g` over a regular name
// replaces it, so a name is in one of these two parameters and never both.
func zshGlobalAliasesView(r *interp.Runner) interp.AssocArray {
	return aliasAssoc(r.GlobalAliasTable())
}

// writeZshGlobalAlias is `galiases[G]=text`, which is `alias -g G=text`.
func writeZshGlobalAlias(r *interp.Runner, name, text string, set bool) {
	if !set {
		r.RemoveAlias(name)
		return
	}
	r.SetGlobalAlias(name, text)
}

// zshSuffixAliasesView is `$saliases`: the second namespace, keyed on a
// command word's extension.
func zshSuffixAliasesView(r *interp.Runner) interp.AssocArray {
	return aliasAssoc(r.SuffixAliasTable())
}

// writeZshSuffixAlias is `saliases[txt]=text`, which is `alias -s txt=text`.
func writeZshSuffixAlias(r *interp.Runner, name, text string, set bool) {
	if !set {
		r.RemoveSuffixAlias(name)
		return
	}
	r.SetSuffixAlias(name, text)
}

// aliasAssoc is one of those tables as the parameter type. One conversion for
// the three, because three copies of a two-line loop is three places for the
// next fix to reach two of.
func aliasAssoc(table map[string]string) interp.AssocArray {
	out := make(interp.AssocArray, len(table))
	for name, text := range table {
		out[name] = interp.Scalar(text)
	}
	return out
}

// zshNamedDirsView is `$nameddirs`: every named directory, which is the table
// `hash -d` writes and `~name` reads.
func zshNamedDirsView(r *interp.Runner) interp.AssocArray {
	return aliasAssoc(r.NamedDirectoryTable())
}

// writeZshNamedDir is `nameddirs[x]=/tmp`, which is `hash -d x=/tmp`.
//
// An *unset* of one element writes nothing, which is the measured effect
// rather than an omission: zsh refuses `unset "nameddirs[a]"` with
// `assignment to invalid subscript range` and leaves the entry where it was.
// The complaint is not reproduced here; the entry staying is.
func writeZshNamedDir(r *interp.Runner, name, dir string, set bool) {
	if !set {
		// An unset *removes* the entry, which is the measurement and not the
		// shape of the surrounding code: zsh 5.9.2 answers
		// `hash -d x=/tmp; unset "nameddirs[x]"; print -r -- "[$nameddirs[x]]"`
		// with `[]`, and `hash -d` no longer lists it. This used to be a
		// no-op, so the unset was accepted at status 0 and the read back
		// still said `/tmp` — the silent wrong answer of #3092 one name
		// over. The empty-table probe the older test used could not see it,
		// because removing nothing from nothing is a no-op either way.
		r.RemoveNamedDirectory(name)
		return
	}
	r.SetNamedDirectory(name, dir)
}

// zshErrnoValue is `$ERRNO`: the number the last system call this shell made
// on the script's behalf failed with — see interp/errno.go for what that is
// and is not.
//
// **Empty until something has assigned it**, which is measured rather than a
// simplification: `zmodload zsh/system; cat /no/such 2>/dev/null; echo
// "[$ERRNO]"` is `[]` in zsh 5.9.2, and `${+ERRNO}` is 0, while
// `ERRNO=13; cat /no/such 2>/dev/null; echo $ERRNO` answers with the call's
// number and not with 13. So the parameter starts unset and reads live once a
// script has touched it, and the two states are told apart by the assignment
// rather than by whether a call has failed.
//
// The builtin does not follow it: `syserror` with no operand answers
// `Undefined error: 0` in a fresh shell, where `$ERRNO` is empty. It reads
// the number and this reads the parameter, which is why they differ.
func zshErrnoValue(r *interp.Runner) string {
	if _, assigned := r.Assigned("ERRNO"); !assigned {
		return ""
	}
	return strconv.Itoa(r.LastErrno())
}

// writeZshErrno is `ERRNO=13`, which sets the number the parameter and the
// builtin both report. A value that is not a number leaves it alone rather
// than clearing it — the assignment is still recorded, so the parameter stops
// being unset either way, which is what the shell does.
func writeZshErrno(r *interp.Runner, value string) {
	if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
		r.SetLastErrno(n)
	}
}

// registerHashFill wraps `hash` with its `-f` letter: the table filled from
// PATH at once, the fill `$commands` makes, and nothing listed. Measured on
// zsh 5.9.2 (#5266): `hash -f` writes nothing at 0, and a `hash` after it
// lists every name PATH holds. Everything else is the core's.
func registerHashFill(r *interp.Runner) {
	core, ok := r.Builtin("hash")
	if !ok {
		return
	}
	r.Register("hash", func(rr *interp.Runner, ctx context.Context, args []string) int {
		filled := false
		rest := make([]string, 0, len(args))
		for i, a := range args {
			if a == "--" || len(a) < 2 || a[0] != '-' {
				// The options are over, and the rest is the core's as written.
				rest = append(rest, args[i:]...)
				break
			}
			if strings.ContainsRune(a, 'f') {
				filled = true
				if a = strings.ReplaceAll(a, "f", ""); a == "-" {
					continue
				}
			}
			rest = append(rest, a)
		}
		if filled {
			for _, a := range rest {
				if a != "--" && (len(a) < 2 || a[0] != '-') {
					// The fill takes no names: measured, `hash -fv zz` is
					// `too many arguments` at 1 and fills nothing.
					rr.Diagnosef("too many arguments\n")
					return 1
				}
			}
			// And lists nothing, whatever else was asked for: measured,
			// `hash -fv` writes nothing at 0.
			fillCommandHash(rr)
			return 0
		}
		return core(rr, ctx, rest)
	})
}
