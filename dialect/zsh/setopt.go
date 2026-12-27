// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"context"
	"fmt"
	"strings"

	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// `setopt` and `unsetopt` are how zsh scripts change options — far more often
// than `set -o`, which zsh also has. The two builtins are one machinery with
// the request inverted, and the names they take are zsh's own namespace:
// case-insensitive, underscores ignored, and a single `no` prefix negating
// whatever follows, so `No_Glob`, `NOGLOB` and `noglob` are one request.
// Measured: the prefix strips once and once only — `no_no_glob` is "no such
// option", not glob restored.
//
// # The name set
//
// zsh 5.9.2 has 185 options and twelve further spellings borrowed from sh and
// ksh, and all 197 are in the table below. The set was derived by probing the
// binary rather than read anywhere: `set -o` lists every option in the
// spelling that is off by default, `zmodload zsh/parameter` then exposes
// `$options` whose keys are the canonical names and whose values are the live
// states, and the twelve extras were each identified by flipping them one at
// a time and reading which canonical entry moved with it.
//
// The default recorded for each name is zsh's compiled-in default, which is
// its measured state in a non-interactive `zsh -c` with an empty HOME for
// every name but one: `hashdirs` is on by default and off in such a shell,
// which is why `nohashdirs` is the one line a bare `setopt` prints there and
// why it is not a line an *interactive* zsh prints at all (#2351).
//
// # Recognized, recorded, and implemented are three different claims
//
// Every entry is one of four kinds, and the difference is the honest part of
// this file:
//
//   - backed by the substrate's `set -o` machinery, so `setopt err_exit` and
//     `set -o errexit` are the same switch read and written through one seam;
//   - backed by a semantics axis or a match option — `shwordsplit`, `nomatch`,
//     `ksharrays` are zsh's own names for three axes the vector already
//     carries, and `nullglob`, `globdots`, `caseglob` and `extendedglob` are
//     zsh's names for four the pattern matcher carries. Flipping the first
//     three is what `emulate` does too (see emulate.go);
//   - fixed: a name zsh has whose state this shell cannot change. Asking for
//     the state it is already in succeeds, the same bargain setoptions.go
//     strikes for `set +o posix`; asking it to move is refused out loud with
//     zsh's own wording for an option that will not budge — measured on
//     `setopt monitor` in a zsh with no terminal: `can't change option`, 1.
//     Real zsh refuses exactly five of the 185 that way in a `-c` run on a
//     pipe, and they are the five about being interactive — `interactive`,
//     `monitor`, `shinstdin`, `singlecommand` and `zle`. Every other name it
//     takes, in both directions, which is measured and is what says the rest
//     belong in one of the other kinds rather than in a refusal.
//
//     `monitor` is not one of them here, because it is not one of them in
//     zsh either once the shell has a terminal: on a pseudo-terminal it moves
//     in both directions and at 0, interactively and inside a plain `-c`
//     alike. It is backed by the substrate's own `set -m`, which was already
//     running the job control it names — the entry was a constant wired off,
//     so an interactive shell answered `m` in `$-` and `off` in
//     `${options[monitor]}` at the same moment (#1720);
//   - backed by the store a recorded name uses, and read by the front end
//     rather than by anything in this package: `histignorespace`, whose state
//     the line editor asks for through this namespace before it records a
//     line; `interactivecomments`, which it asks for before it *parses* one;
//     and `promptsp` and `promptcr`, which it asks for before it draws a
//     prompt. Written `storeBacked(…)`;
//   - **recorded**: a name this shell recognizes and remembers and does not
//     act on. `setopt auto_cd` succeeds, `setopt` then reports `autocd`, and
//     typing a directory name still does not change directory. 110 of the 185
//     are this, and they are marked `recorded(…)` below so the distinction can
//     be read off the table rather than taken on trust.
//
// Names have moved out of "recorded" as this shell learned to read them.
// `histignorespace` above and `histignoredups`, which was already a `set -o`
// backed switch whose state nothing consulted, were the first two: both now
// decide what a session writes to its history file, so both are implemented
// rather than remembered. `interactivecomments` is the most recent and is read
// earlier in the same loop — before the line is parsed rather than after it is
// run — and it decides whether a `#` typed at the prompt opens a comment or is
// a character of the word it stands in (#2537).
// Then `extendedglob`, which now moves the pattern matcher's
// [interp.ExtendedPatternOperators] — the closures, the exclusion, the
// negation and the `(#…)` flag groups all read a pattern differently while
// it is on, and reading it the same way either way was #1244.
//
// `multios`, `cshnullcmd` and `shnullcmd` left together: the first is this
// shell's name for [interp.Semantics.RedirectsUseEveryTarget], and the other
// two decide what a command that is only redirections runs, by pointing the
// null-command parameters at a name no script can write (#1779). See
// nullcommand.go.
//
// `typesetsilent` is the inverse of
// [interp.Semantics.ValuelessDeclarationOfAHeldNameListsIt]: the option on is
// that axis answering No. It moved because powerlevel10k sets it and then
// re-declares `local` names inside loops, so remembering-and-ignoring it wrote
// nine lines to stdout before every prompt (#2033).
//
// `debugbeforecmd` is the one that shows what
// recording costs when the name is wired to something the shell really does.
// It is [interp.Semantics.DebugTrapRunsBeforeTheCommand] — where the DEBUG
// trap fires, ahead of each command or behind it — and remembering it meant
// `setopt debugbeforecmd` and `unsetopt debugbeforecmd` produced
// byte-identical output while the listings went on reporting the difference
// back faithfully (#4473).
//
// `longlistjobs` is [interp.Semantics.JobNoticeNamesThePID]: whether a job
// notice names the job's pid. Recording it meant `setopt longlistjobs`
// reported itself on every surface and the notice went on being written
// without one, which is a disagreement zsh's own `W02jobs.ztst` asks about
// directly (#4491).
//
// `cbases` is [interp.Semantics.IntegerBaseMarkIsCSpelled], which is
// whether `$(( [#16] 108 ))` writes `0x6C` or `16#6C`, and this shell wrote
// the second in both states of it (#4502).
//
// `kshoptionprint` is the one that was not a *behavior* at all but the shape
// of a listing: on, both bare listings become 185 `name<pad>on|off` rows, and
// this shell recorded it and went on writing the deviating names — so
// `emulate ksh`, which turns it on by ksh's own default, printed 11 lines
// where the reference prints 185 (#4529).
//
// `notify` is the one where recording cost a
// *hang* rather than a wrong line. It is
// [interp.Semantics.FinishedJobNoticeArrivesAtOnce] — when a finished job's
// notice is written, the moment the job ends or before the next prompt — and
// with it remembered this shell behaved as `nonotify` in every session, so
// the notice arrived one command late and a driver whose only readable line
// was that notice waited for it for ever (#4524).
//
// `posixtraps` is one of the three most recent, and it is the one whose
// *moment* had to be measured before it could be wired. It is
// [interp.Semantics.ExitTrapIsFunctionLocal] read backwards — the option on
// is that axis answering No — and the axis was asked at the function's
// return, where this option is read when the `trap` command runs. The two
// moments disagree in both directions, so reading it at the return would have
// been a second wrong answer rather than the missing one (#4547).
//
// `magicequalsubst` is the second: the first unquoted `=` in a command
// argument splitting the word, so `--prefix=~/opt` reaches the program as a
// path. It names an expansion this interpreter already performs for an
// assignment's value, which is what made recording it the wrong bargain
// (#4548). Its moment was measured the same way #4547's was and it is the
// **expansion**, not the parse: a function defined while the option was off
// and called while it is on expands, and one defined on and called off does
// not — see TestMagicEqualSubstIsReadWhenTheWordIsExpanded.
//
// `rcexpandparam` is the third, and it is the one whose recording changed how
// many arguments a command received. It is
// [interp.Semantics.ParamExpansionDistributesOverTheWord] — whether `x${a}y`
// on a two-element array is one word or two — and the distribution it asks
// for was already built and already reachable, as `${^a}`, so remembering the
// option meant the machinery sat there and the switch in front of it did
// nothing (#4549).
//
// Its moment was measured before it was wired, for the reason the two above
// it give: the option is read **when the word is expanded** and not when it
// is parsed. A function defined while it was off distributes when it is
// called with it on, and one defined while it was on does not when it is
// called with it off — four rows, in both directions, plus an `eval` of a
// string built while it was off. The `${^a}` half of the same mechanism is
// the opposite: that one is state on the node and is settled at the parse.
//
//
// `errreturn` is the fourth, and its moment was asked in the same breath as
// the three above it: it now takes an implicit `return` at a command that
// failed —
// [interp.Semantics.FailureTakesAnImplicitReturn] — and the deciding moment
// is when the failing statement is *judged*, neither the definition of the
// body nor the entry to the call. It is the function-scoped sibling of
// `errexit`, which was substrate-backed here all along, so the machinery was
// next door and the option simply did not reach it: a script that set it drew
// no diagnostic and ran straight past the command it was asking the shell to
// stop at (#4546).
//
// `autopushd` is the fifth, and it is the one where the moment and the *noun*
// both had to be asked. It now makes every `cd` a `pushd` —
// [interp.Semantics.CdPushesTheDirectoryItLeaves] — and the state that
// decides is the one the option is in **when `cd` runs**, not when it
// finishes: `cd` ends by calling `chpwd`, and a hook that turns the option
// off there does not take the push back, while one that turns it on causes
// none. The noun is the `cd` and not "a directory change", which is the
// reading that breaks here and nowhere in real zsh: `pushd` and `popd` are
// builtins there and prelude functions that call `cd` here, so the option
// would have made `pushd` push twice. The prelude reads the stack into the
// positional parameters ahead of its own `cd` for that reason. And
// `$dirstack` came off the absent roster in the same change, because a stack
// `cd` grows and no parameter to read it from is half a feature (#4592).
//
// `chaselinks` and `chasedots` are the most recent, and they are the first
// pair here to move a **session switch** rather than an axis: every column's
// default is the same — `cd` keeps the path a directory was reached by — so
// there is no disagreement for an axis to record, only a name for moving off
// the default. See interp.Runner.CdResolvesSymlinks and
// interp.Runner.CdResolvesDotDot, and #4590 for the grid. The wider of the
// two is read by two commands at two moments, `cd` when it moves and `pwd`
// when it prints, which is the half a single reading in `cd` gets wrong.
//
// `rcquotes` is the most recent and the first of them that is not a
// *semantics* question at all: it decides how a single-quoted word is
// **lexed**, so it moves syntax.Dialect rather than the vector, and the front
// end reading the option's effect on the next line is the whole behavior. It
// is switch-backed for that reason, beside `cprecedences`, which is the other
// name here that moves the parser (#4591).
//
// `badpattern` is the most recent and is a session switch for a third
// reason, which is worth keeping separate from those two: there **is** an
// axis for the question it touches — interp.Semantics.UnterminatedBracket,
// which the panel genuinely splits on — and moving it would have been wrong
// all the same, because the axis governs matching as well as globbing and
// this name reaches only the second. Measured, a `case` arm and a `[[ ]]`
// operand are refused with the option off exactly as with it on. See
// interp.Runner.RefusesABadPatternWhenGlobbing and #4630.
//
// Nothing else about the split moved, and 110 is still most of the table.
// The prose said 137 for three conversions after the table said otherwise;
// TestTheOptionsSomethingReadsAreNotRecordedOnly counts the table and is
// what these two numbers have to match.
//
// Recording is worth doing and is not the same as implementing. A real rc
// file opens with a dozen `setopt` lines about completion, correction and
// history — features this shell does not have — and a shell that answers each
// with `no such option` sprays complaints at every startup over nothing it was
// ever going to do. Recording stops the complaint and reports the request back
// faithfully; it promises nothing further, and docs/spec/semantics.md says so
// in the same words.
//
// A name outside the table is `no such option`, status 1, and the remaining
// operands are still acted on — measured: `setopt zzqq no_glob` complains and
// still turns globbing off, in either order.
//
// # The listings
//
// Measured, and simpler than it first looks. Each option has one printed
// spelling: the one that is off by default, so `noclobber` for an option that
// defaults on and `allexport` for one that defaults off. A bare `setopt`
// prints the spellings that are currently on and a bare `unsetopt` prints the
// ones that are currently off, both ordered by the canonical name and both
// naming the canonical option rather than the compat spelling that may have
// set it — measured, `setopt dotglob; setopt` answers `globdots`.
//
// So `setopt` is the list of deviations from the defaults and `unsetopt` is
// its complement, which is why the first is two lines long and the second is
// 183 in a shell that has changed nothing.
//
// **Whose defaults is the whole of it, and the answer is the mode's rather
// than zsh's.** Both halves of a listing are keyed on the same number — the
// state an option would have in a shell emulating what this one is emulating
// — so an `emulate` moves the baseline under both the membership and the
// spelling, and moves nothing else. That is [listingBase], and #4517 was
// this file reading `o.def` in its place: after `emulate sh` this shell
// printed the 40 names that differ from **zsh's** defaults, which is most of
// what the emulation had just written, where real zsh prints the 8 still away
// from **sh's**.

// zshOption is one name in this dialect's option namespace.
type zshOption struct {
	// base is the canonical spelling: lower case, no underscores, no `no`.
	base string
	// def is the state a zsh default run has, which is what the listings
	// compare against.
	//
	// **Every entry holds zsh's default and not this shell's**, which was
	// not true of this field until #4533. `hashcmds` was the last one that
	// held ours: it is backed by the substrate's `hashall`, no startup letter
	// of this dialect spells that, and `Runner.commandTracking` had no third
	// source to fall through to — so it read off in a shell that hashes, and
	// `def: false` recorded the wrong answer here to keep the listing from
	// showing the deviation it exists to show.
	//
	// Correcting `def` alone would indeed have moved the row rather than
	// removed it, which is what the note here used to say and is why it stood
	// for as long as it did. What closed it was the backing state's own
	// default: `interp.Semantics.CommandTrackingStartsOn` is this dialect
	// answering Yes, so `hashall` reads on in a fresh shell and `def: true`
	// then agrees with it. `interactivecomments` was corrected in #2516,
	// `emacs` in #1858 and `banghist` in #2542; those three had no state
	// behind them, and this one did, which is the whole of the difference.
	def bool
	// recorded marks a name that is remembered and not acted on. It is what
	// tells the listings and `emulate` that the state lives in the store
	// below rather than in anything the shell does.
	recorded bool
	// stored marks a name whose state is a bit in that store although
	// something reads it — storeBacked's names, with whatever their setters
	// also move. A saved option table takes the store whole, so the save and
	// the restore loop leave these out exactly as they leave out the recorded
	// names. See TestAStoredNameIsTheStoreAndNothingElse.
	stored bool
	// get reads the live state.
	get func(*interp.Runner) bool
	// set moves it, returning zero or a status after its own complaint. Nil
	// marks a fixed option: the current state can be asked for and granted,
	// and anything else is refused.
	set func(*interp.Runner, bool) int
	// immovable reports that this name cannot be moved in *this* shell,
	// whatever set says — so the request is granted where it asks for the
	// state the option already has and refused otherwise, which is the
	// bargain a nil set strikes. Nil for every name whose movability does
	// not depend on the shell.
	//
	// It is a function and not a second bool because the names that need it
	// are movable in one kind of shell and fixed in another: `zle` is freely
	// movable at an interactive prompt and refused to a `-c` script, and one
	// entry has to say both.
	immovable func(*interp.Runner) bool
	// atInvocation moves it on the command line that started the shell, for
	// a fixed name this shell takes there and refuses to a running script.
	// Nil for every other name, which is what makes the route irrelevant to
	// all of them.
	//
	// It hangs off the entry rather than off the builtin because both
	// invocation routes — `-t` and `-o singlecommand`, and `-o onecmd` under
	// the borrowed spelling — arrive here after the alias table has resolved
	// the name, and a `case` in the letter reader could only answer one of
	// the three.
	atInvocation func(*interp.Runner, bool) int
	// speaksItsOwnRefusal marks the entry whose `set` has already complained
	// by the time it answers, so the substrate words nothing further. See
	// interp.OptionRefusedAndSaid, and monitorOption for the one name in the
	// table that is in this state and why it cannot be got out of it.
	speaksItsOwnRefusal bool
	// over is the base state a [recordedOver] name deviates *from*, and nil
	// for every other entry. It is the constructor's own `state` argument,
	// published on the value because two callers need to tell the two kinds
	// of recorded name apart and the closure alone cannot say which is which.
	//
	// applyEmulation is the caller that made it necessary. The store holds
	// deviations, so an emulation resets an ordinary `recorded` name by
	// *dropping* it — which lands the name on `def`. For a name whose base is
	// not `def` that same drop lands it on the base instead, which is the
	// invocation's state rather than the emulation's default: `zsh -f` then
	// `emulate -R zsh` left `rcs` and `hashdirs` off where real zsh turns
	// both back on (#4506).
	over func(*interp.Runner) bool
	// installs marks the entry whose `set` does more than store the state its
	// `get` reads back: it also installs something derived from it — a pair
	// of semantics fields, a letter table — so setting it to the state it
	// already reads is not a no-op where what it installed has drifted from
	// that state, as it has partway through an emulation's plan. An
	// emulation sets such a name whatever it reads; see emulationPlan.apply.
	installs bool
}

// zshOptions is the table, in listing order (sorted by base).
var zshOptions = []zshOption{
	// Alias expansion happens here, which is what the name asks about. Which
	// routes into the shell it happens on is the parser's question and this
	// is not it (syntax.Dialect.ExpandAliases); the state is that the shell
	// does the thing, and it is not this shell's to switch off.
	{
		// `no_aliases` stops alias expansion for as long as it is off, which
		// is what a prompt theme sets to protect its own code from a user's
		// aliases — so refusing it is not cosmetic, it changes how the rest
		// of that file is *parsed*.
		//
		// The option is not the same thing as whether this shell expands at
		// all. The route decides that — measured, `zsh -c 'alias hi=…; hi'`
		// does not expand and the same two lines in a file do — while the
		// option reads `on` under `-c` all the same: `zsh -c '[[ -o aliases
		// ]]'` is 0. So the state kept here is the option, and what reaches
		// the parser is the option *and* the route.
		base: "aliases", def: true,
		get: func(r *interp.Runner) bool { return !recordedDeviates(r, "aliases") },
		set: func(r *interp.Runner, on bool) int {
			setRecordedDeviation(r, "aliases", !on)
			r.SetAliasExpansion(on && r.AliasExpansionBase())
			return 0
		},
	},
	// Switch-backed rather than recorded since #5235: the option was listed
	// and answered `[[ -o ]]`, and moved nothing, so an alias at a function
	// name was refused with it on exactly as with it off. It moves
	// syntax.Dialect.AliasAtAFunctionName — expanding there, the way the
	// other dialects' presets do, where zsh's own refuses. Measured
	// 2026-09-30 against zsh 5.9.2 with `alias ga=isafunc`:
	//
	//	setopt aliasfuncdef; eval 'ga() { print ran; }'; isafunc   ran, 0
	//	the same at top level, on the next line                     ran, 0
	//	set inside `emulate -L zsh` in a function                    defined
	//	unsetopt, or setopt noaliasfuncdef, after it                 refused
	//	function ga { … } with it on                                 not expanded
	//
	// The last row is the grammar's and not the option's: the word after
	// `function` is not a command word, so nothing is asked there either way.
	// Like every option that moves the grammar, it reaches the next line
	// read, which is why the eval'd and next-line rows are the ones that show
	// it. `A02alias.ztst` stopped on this.
	switchBacked("aliasfuncdef", false, aliasFuncDefOn, setAliasFuncDef),
	setOptBacked("allexport", false, "allexport", false),
	// Read by the line editor after a listing — see
	// repl.EditorStyle.ListReturnsToTheLineOption — so not `recorded` (#6129).
	storeBacked("alwayslastprompt", true),
	recorded("alwaystoend", false),
	recorded("appendcreate", false),
	recorded("appendhistory", true),
	// Implemented rather than recorded since #1445: the same core switch
	// bash's `shopt -s autocd` moves, because it is the same name for the
	// same behavior in two option namespaces. What differs between the two
	// shells is only whether the substitution is announced, and that is an
	// axis this dialect answers `No` — see zsh.go.
	switchBacked("autocd", false, (*interp.Runner).AutoCd, (*interp.Runner).SetAutoCd),
	recorded("autocontinue", false),
	// AUTO_LIST is read by the line editor on every completion key — see
	// repl.EditorStyle.ListMatchesWithoutASecondKeyOption, which names it —
	// so it is not `recorded`, which means remembered and acted on by
	// nothing. Measured 2026-09-19 through a pseudo-terminal: with it on, a
	// word whose matches agree on nothing past what is typed answers one Tab
	// with the bell and the listing, and with it off the same key writes the
	// bell alone and the listing waits for a second (#3714).
	storeBacked("autolist", true),
	// AUTO_MENU is read by the line editor on every completion key — see
	// repl.EditorStyle.MenuOnARepeatedCompletionOption — so it is not
	// `recorded`: a repeated Tab on an ambiguous word starts a menu
	// completion with it on and lists again with it off (#6197).
	storeBacked("automenu", true),
	recorded("autonamedirs", false),
	recorded("autoparamkeys", true),
	recorded("autoparamslash", true),
	{
		// AUTO_PUSHD: every `cd` is a `pushd`, so the directory stack grows as
		// the shell moves. Off by default, measured on zsh 5.9.2
		// (aarch64-apple-darwin25.4.0), 2026-09-26, `-f`.
		//
		// It was `recorded` until #4592 — accepted, reported back correctly by
		// `[[ -o autopushd ]]`, `$options[autopushd]` and the `setopt`
		// listing, its letter `-N` wired, and nothing pushed. `pushd`, `popd`
		// and `dirs` maintained a stack the whole time, which is what made the
		// gap a routing one rather than a missing feature.
		//
		// **The noun is the `cd`, and the moment is when it runs** — see
		// [interp.Semantics.CdPushesTheDirectoryItLeaves]. Not "a directory
		// change", which is the reading that breaks: `pushd` and `popd` are
		// builtins in the shell being modeled and prelude *functions* that
		// call `cd` in this one, and `pushd /tmp` under the option pushes one
		// entry there and not two. And not the state when `cd` finishes: a
		// `chpwd` that turns the option off during the `cd` does not take the
		// push back, and one that turns it on does not cause a push.
		base: "autopushd", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.CdPushesTheDirectoryItLeaves == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.CdPushesTheDirectoryItLeaves
			}, answer(on))
			return 0
		},
	},
	recorded("autoremoveslash", true),
	recorded("autoresume", false),
	{
		// BAD_PATTERN: a word this shell will not compile as a pattern is
		// an error when filenames are being generated. On by default.
		//
		// It is interp.Runner.RefusesABadPatternWhenGlobbing, a session
		// switch rather than a move of interp.Semantics.UnterminatedBracket
		// — and that is the whole of the question here. Recorded and inert
		// until #4630, which is what `E01options.ztst` stopped on once #4633
		// carried it past `BARE_GLOB_QUAL`'s neighbor: `unsetopt badpattern;
		// print [a` wrote `bad pattern: [a` where the reference writes `[a`.
		//
		// **Only filename generation reads it.** Moving the axis instead
		// would have spared a `case` arm, a `[[ ]]` operand and a parameter
		// expansion's pattern as well, and measured on zsh 5.9.2 (`-f`,
		// 2026-09-26) all three are refused with the option off exactly as
		// they are with it on. The discriminating pair holds the *text*
		// fixed and moves the surface: `print [a` writes `[a` and
		// `case '[a' in ([a)` still reports `bad pattern: [a`.
		//
		// The other trap is which noun the option is keyed on. It is **a
		// pattern that will not compile**, not "a word with a bracket in
		// it": `[` alone and `[]` both carry a bracket and neither moves
		// between the states — `[` is a plain word in both and `[]` is `no
		// matches found` in both — while `a(b`, which has no bracket at all,
		// moves with them.
		//
		// `emulate sh` and `emulate ksh` reach it with nobody typing
		// `setopt`; see emulateoptions.go, where it was already listed.
		base: "badpattern", def: true,
		get: (*interp.Runner).RefusesABadPatternWhenGlobbing,
		set: func(r *interp.Runner, on bool) int {
			r.SetRefusesABadPatternWhenGlobbing(on)
			return 0
		},
	},
	// On in a fresh zsh, measured 2026-09-13 across all four surfaces it
	// shows on: `[[ -o banghist ]]`, `[[ -o histexpand ]]`, the `unsetopt`
	// listing and `${options[banghist]}`. parameter.go has needed it to be on
	// since #1527 — its `unset "options[name]"` measurement moves `equals`
	// and `banghist` *off* to show that an unset is a move rather than a
	// reset, which an option already off could not have demonstrated (#2542).
	{
		// BANG_HIST, and since #3093 moving it moves something: it is the
		// switch the expander reads. On by default,
		// measured 2026-09-13 across all four surfaces it shows on — `[[ -o
		// banghist ]]`, `[[ -o histexpand ]]`, the `unsetopt` listing and
		// `${options[banghist]}` — and measured again 2026-09-15 through a
		// pseudo-terminal, where `echo !!` at a fresh zsh prompt expands with
		// nothing configured.
		//
		// The option and the expander are two states here, which is measured
		// rather than a convenience: `[[ -o banghist ]]` in `zsh -c` reports
		// **on** while that same shell expands nothing, because zsh gates the
		// expander on being interactive and leaves the option where it is. So
		// the reading stays the recorded one — on unless something moved it —
		// and moving it also moves the switch the front end reads, so that
		// `unsetopt banghist` at a prompt stops the expansion rather than
		// only being remembered.
		base: "banghist", def: true,
		get: func(r *interp.Runner) bool { return !recordedDeviates(r, "banghist") },
		set: func(r *interp.Runner, on bool) int {
			setRecordedDeviation(r, "banghist", !on)
			r.SetHistoryExpansion(on)
			return 0
		},
	},
	// BARE_GLOB_QUAL: whether a trailing `(…)` on a pattern is a glob
	// qualifier list or part of the pattern. On by default and implemented
	// rather than recorded since #1729 — see
	// interp.TrailingGroupIsPartOfThePattern, which the pattern matcher reads
	// and which is named for the state this one turns *off*.
	matchBacked("bareglobqual", true, interp.TrailingGroupIsPartOfThePattern, true),
	// BASH_AUTO_LIST is read by the line editor on every completion key —
	// see repl.EditorStyle.ListMatchesOnASecondKeyOption (#6197).
	storeBacked("bashautolist", false),
	recorded("bashrematch", false),
	recorded("beep", true),
	recorded("bgnice", true),
	{
		// BRACE_CCL: a brace body that is neither a comma list nor a range
		// is read as a set of characters — `{abc}` as `a b c`, `{a-cA-C}`
		// as `A B C a b c`, sorted and deduplicated.
		//
		// The two readings in front of it are untouched, which is what the
		// option's own name obscures: `{a,b}` is still alternatives and
		// `{1..3}` is still a range with this on. See
		// [interp.Semantics.BraceBodyIsACharacterClass] for the rows,
		// including the four that say a descending run is not a run.
		//
		// Read off the axis rather than a stored bit, so
		// `(setopt brace_ccl)` stays in the subshell — the arrangement
		// `shwordsplit` and `posixbuiltins` use.
		base: "braceccl", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.BraceBodyIsACharacterClass == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.BraceBodyIsACharacterClass
			}, answer(on))
			return 0
		},
	},
	{
		// BSD_ECHO: `echo` interprets its backslash escapes only behind
		// `-e`. Measured 2026-10-02 on zsh 5.9.2, E01options' `BSD_ECHO
		// option` (#5155): with it on, `echo "a\nb"` writes the four
		// characters and `echo -e "a\nb"` two lines; off again, the escape
		// expands. The other side of interp.Semantics.EchoInterpretsEscapes,
		// which this shell answers Yes — so the option is the axis read
		// backwards, and it is read off the axis rather than a stored bit
		// for the reason braceccl is.
		base: "bsdecho", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.EchoInterpretsEscapes != interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.EchoInterpretsEscapes
			}, answer(!on))
			return 0
		},
	},
	matchBacked("caseglob", true, interp.GlobFoldsCase, true),
	// `casematch` is the `=~` operator's and **nothing else**, which is the
	// whole reason it is not the same wire as bash's option of the same
	// name. Measured on zsh 5.9.2, 2026-09-13, with `setopt nocasematch`:
	// `[[ ABC =~ ^abc$ ]]` matches, while `[[ ABC == abc ]]`, `case A in a)`
	// and `v=ABC; ${v//b/X}` are every one of them unmoved. bash's
	// `nocasematch` moves all four (#2622).
	matchBacked("casematch", true, interp.RegexFoldsCase, true),
	recorded("casepaths", false),
	{
		// C_BASES: whether a value written in an output base carries C's
		// spelling of that base — `0x6C` — or zsh's own `16#6C`. Off by
		// default, and implemented rather than recorded since #4502: it was
		// accepted and remembered and the arithmetic output side never read
		// it, so `setopt cbases` changed nothing.
		//
		// Measured on zsh 5.9.2 under `-f`, 2026-09-25, with the option on
		// and off: `$(( [#16] 108 ))` is `0x6C` on and `16#6C` off, and it
		// reaches `typeset -i16 a=108` by the same amount. **Base eight is
		// the control** — `$(( [#8] 8 ))` is `8#10` in both states, which is
		// what says the option is about the spellings C has rather than
		// about bases in general. It moves too once `octal_zeroes` is on as
		// well, to `010`, and that conjunction is where it lives: see
		// [interp.Semantics.IntegerBaseMarkIsCSpelled]. `[##16]` writes no
		// mark at all, so both states agree there.
		//
		// Read off the axis rather than off a stored bit, the arrangement
		// `octalzeroes` and `debugbeforecmd` use — so `(setopt cbases)`
		// stays in the subshell and `emulate -R` puts it back with the rest
		// of the vector.
		base: "cbases", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.IntegerBaseMarkIsCSpelled == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.IntegerBaseMarkIsCSpelled
			}, answer(on))
			return 0
		},
	},
	{
		// CDABLE_VARS: a `cd` operand that names no directory is tried as a
		// named directory — `cd v` and `cd v/sub` where `v` holds an
		// absolute path. The capability bash's `cdable_vars` moves, read
		// the way Semantics.CdVariableIsANamedDirectory says this shell
		// reads it. Measured 2026-10-02 on 5.9.2, E01options' `CDABLE_VARS
		// option` (#5155).
		base: "cdablevars", def: false,
		get: func(r *interp.Runner) bool { return r.BareCdOperandCanNameAVariable() },
		set: func(r *interp.Runner, on bool) int {
			r.SetBareCdOperandCanNameAVariable(on)
			return 0
		},
	},
	recorded("cdsilent", false),
	{
		// CHASE_DOTS: a `..` in a `cd`'s destination is resolved against
		// the directory the shell is physically in, rather than canceling
		// the component written before it. Off by default.
		//
		// It is interp.Runner.CdResolvesDotDot — a session switch and not an
		// axis, because every column's *default* is the same and what this
		// shell has is a name for moving off it. See the accessor for the
		// measured grid and for the pair that says the switch is keyed on
		// the `..` rather than on the link.
		//
		// Recorded and inert until #4590: `setopt chasedots` succeeded,
		// `[[ -o chasedots ]]` and the `setopt` listing agreed, and
		// `cd sub/fake/..` went on canceling `fake` lexically in both
		// states.
		//
		// The sibling below is the wider one and this is not a weaker form
		// of it: measured, with only this on a destination carrying no `..`
		// keeps the name it was reached by, and with only that one on every
		// path resolves whether it holds a `..` or not.
		base: "chasedots", def: false,
		get: (*interp.Runner).CdResolvesDotDot,
		set: func(r *interp.Runner, on bool) int {
			r.SetCdResolvesDotDot(on)
			return 0
		},
	},
	{
		// CHASE_LINKS: `cd` arrives at the directory rather than at the name
		// it was reached by, and a bare `pwd` prints the resolved path. Off
		// by default. `-w` is its letter and `physical` its compat spelling,
		// both already in this file.
		//
		// It is interp.Runner.CdResolvesSymlinks, a session switch for the
		// reason above. Recorded and inert until #4590, which is what
		// `B01cd.ztst` stopped on: `cd sub/fake` kept the logical path with
		// the option on, and so did `pwd`.
		//
		// **Two commands read it, each at its own moment**, and doing the
		// work once in `cd` gets half the grid wrong. Measured on zsh 5.9.2
		// (`-f`, 2026-09-26): with the option off across a link and turned
		// on afterwards, `$PWD` still holds the logical name while `pwd`
		// writes the resolved one — so `pwd` is reading the option when it
		// prints, not reading a `$PWD` somebody rewrote. See
		// interp.Runner.CdResolvesSymlinks for the pair that pins it.
		base: "chaselinks", def: false,
		get: (*interp.Runner).CdResolvesSymlinks,
		set: func(r *interp.Runner, on bool) int {
			r.SetCdResolvesSymlinks(on)
			return 0
		},
	},
	// The two names zsh checks its job table with, and they are one question
	// asked twice: `checkjobs` is the master and `checkrunningjobs` narrows
	// what the master looks at. Measured through a pseudo-terminal against
	// zsh 5.9.2 on 2026-09-08, with the job started and then `exit` typed:
	//
	//   - both on (the defaults): a `sleep 40 &` is `you have running jobs.`
	//     and a ^Z'd job is `you have suspended jobs.`;
	//   - `unsetopt checkrunningjobs`: the running one leaves at once, the
	//     suspended one still holds;
	//   - `unsetopt checkjobs`: *both* leave at once, which is where this
	//     shell differs from bash — `shopt -u checkjobs` there still holds
	//     for a suspended job.
	//
	// So the master moves both core switches and the narrower name moves
	// only one, and each has to recompute the running switch from both bits
	// rather than from its own. See checkJobsOption.
	checkJobsOption(),
	checkRunningJobsOption(),
	setOptBacked("clobber", true, "noclobber", true),
	{
		// CLOBBER_EMPTY narrows NO_CLOBBER: a plain `>` may truncate an
		// existing regular file that has **nothing in it**.
		//
		// Measured 2026-09-29 on zsh 5.9.2, the status and the file's
		// contents reported on standard error because the row under test
		// redirects standard output at the very file it is about:
		//
		//	                       noclobber   noclobber + clobberempty
		//	file is empty          refused     truncated, status 0
		//	file has bytes in it   refused     refused
		//	file does not exist    created     created
		//
		// **It is meaningless without the option it narrows**, which is why
		// the rows that set it alone are controls rather than evidence:
		// with `noclobber` off a plain `>` truncates whatever is there, so
		// no row with this option alone can tell the switch working from
		// the switch missing.
		//
		// The boundary is the **size**, and only for a regular file: with
		// both options on a directory is still refused, while a device and
		// a fifo are still allowed — and those two were already allowed by
		// `noclobber` alone, so they say nothing about this one. A symlink
		// follows what it points at. `>|` and `>>` are untouched, being the
		// override and a different operator, and `&>` follows `>`.
		//
		// The substrate carries it rather than a semantics axis: five of
		// the panel have no option to answer with, so there is no
		// disagreement to settle. See interp.Runner.SetClobbersAnEmptyFile.
		base: "clobberempty", def: false,
		get: func(r *interp.Runner) bool { return r.ClobbersAnEmptyFile() },
		set: func(r *interp.Runner, on bool) int {
			r.SetClobbersAnEmptyFile(on)
			return 0
		},
	},
	recorded("combiningchars", false),
	recorded("completealiases", false),
	recorded("completeinword", false),
	{
		// CONTINUE_ON_ERROR: a fatal error gives up the statement and the
		// shell reads the next one.
		//
		// Measured 2026-09-29 on zsh 5.9.2, three fields apart — the
		// sentence on standard error is byte-identical either way, so what
		// carries this is the status and whether the next command ran:
		//
		//	readonly foo; foo=bar set output; print after
		//	    plain                     nothing after, 1
		//	    setopt continueonerror    `after`, 0
		//
		// **The route decides whether it applies**, and the distinction to
		// hold on to is that the option is *on* where it does nothing:
		//
		//	zsh -o continueonerror -c '[[ -o continueonerror ]] && print on'
		//	    on
		//
		// So this is the option **taking and not applying**, which is a
		// different thing from the option failing to set. A grid that
		// passed `-o` on the command line could not tell those apart,
		// because both look like "the flag did nothing". The pair that
		// separates them sets the option *inside* the program, so its state
		// is identical on both sides, and moves only the route:
		//
		//	setopt continueonerror; readonly foo
		//	foo=bar set output; print after
		//	    from a script file        `after`, 0
		//	    from standard input       `after`, 0
		//	    from `-c`                 nothing after, 1
		//
		// interp.Runner.Route carries that fact — it is the front end's,
		// not the language's — and giveUpForABadSubscript already splits on
		// the same three values for the same reason.
		//
		// **POSIX_BUILTINS outranks it, and only for a special builtin.**
		// With both options on, `foo=bar set output` ends the reference
		// while `foo=bar echo output` carries on — the same refusal, the
		// same options, and the builtin's kind is the only thing that
		// moved. So this does not rescue what POSIX made fatal, which is
		// interp.Runner.fatalPosixSpecialQuiet and covers the two doors
		// POSIX itself opens here: a failed redirection on a special
		// builtin, and a `.` that cannot read its file.
		//
		// **The prefix half of that is not modeled yet**, and is left
		// diverging rather than pinned wrong: `setopt posixbuiltins
		// continueonerror; readonly foo; foo=bar set output` ends the
		// reference and carries on here. It needs this option to reach the
		// prefix-refusal rule as well, which is a third mechanism and its
		// own front. Two of thirty-six measured rows; residue on #4436.
		base: "continueonerror", def: false,
		get: func(r *interp.Runner) bool { return r.ContinuesPastAFatalError() },
		set: func(r *interp.Runner, on bool) int {
			r.SetContinuesPastAFatalError(on)
			return 0
		},
	},
	recorded("correct", false),
	recorded("correctall", false),
	// Implemented rather than recorded since #2883, and it could not be
	// implemented before: while this dialect bound the operators C's way by
	// default, the option had nothing to switch *to* and moving it either
	// direction answered the same numbers. See
	// syntax.ArithPrecedenceShiftsAndBitwiseBindTighter for the two ladders
	// and zsh.go for the measurement that put this shell on the other one.
	switchBacked("cprecedences", false, cPrecedences, setCPrecedences),
	recorded("cshjunkiehistory", false),
	{
		// CSH_JUNKIE_LOOPS: a loop's body may be a list closed by `end`, and
		// the one-command body is gone. See
		// syntax.Dialect.LoopBodyEndsInEnd for the rows (#5155).
		base: "cshjunkieloops", def: false,
		get: func(r *interp.Runner) bool { return r.LoopBodyEndsInEnd() },
		set: func(r *interp.Runner, on bool) int {
			r.SetLoopBodyEndsInEnd(on)
			return 0
		},
	},
	{
		// CSH_JUNKIE_QUOTES: a newline inside quotes is the quote that never
		// closed, unless a backslash escapes it. See
		// syntax.Dialect.QuotedNewlineIsUnmatched for the rows (#5155).
		base: "cshjunkiequotes", def: false,
		get: func(r *interp.Runner) bool { return r.QuotedNewlineIsUnmatched() },
		set: func(r *interp.Runner, on bool) int {
			r.SetQuotedNewlineIsUnmatched(on)
			return 0
		},
	},
	nullCommandOption("cshnullcmd"),
	{
		// CSH_NULL_GLOB: an unmatched pattern is deleted, and the word list
		// is an error only where none of its patterns matched. See
		// interp/cshnullglob.go (#5155).
		base: "cshnullglob", def: false,
		get: func(r *interp.Runner) bool { return r.CshNullGlob() },
		set: func(r *interp.Runner, on bool) int {
			r.SetCshNullGlob(on)
			return 0
		},
	},
	{
		// DEBUG_BEFORE_CMD: whether the DEBUG trap runs ahead of each
		// command or behind it. On by default, and implemented rather than
		// recorded since #4473 — it was accepted and then ignored, so both
		// states of the option produced byte-identical output and the
		// *before* reading was the only one this shell had.
		//
		// Measured on zsh 5.9.2 under `-f`, 2026-09-25, an action printing
		// `$LINENO` over a `trap` on line 2 and `print A` on line 3: `3 A`
		// with it set, and `2 A 3` with it unset — the firings keep their
		// lines and their order and only move around the command. A
		// compound's head goes behind the whole construct, which is the same
		// rule and not a second: `if` on line 3 with a body on line 5 writes
		// `3 3 5 C` set, and `3 C 5 3` unset.
		//
		// Read off the axis rather than off a stored bit, the arrangement
		// `globsubst`, `multios` and `shwordsplit` use — so `(unsetopt
		// debugbeforecmd)` stays in the subshell and `emulate -L` puts it
		// back with the rest of the vector.
		base: "debugbeforecmd", def: true,
		get: func(r *interp.Runner) bool {
			return r.Semantics.DebugTrapRunsBeforeTheCommand != interp.No
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.DebugTrapRunsBeforeTheCommand
			}, answer(on))
			return 0
		},
	},
	recorded("dvorak", false),
	// Default off, which is real zsh's: measured 2026-09-11 at a terminal,
	// `[[ -o emacs ]]` answers 1 in an interactive session that has not
	// selected a mode, and a bare `setopt` says nothing about the name. It
	// was recorded as on here, which was one of four entries holding *this*
	// shell's state where zsh's differed — and the only one of the four the
	// state behind it could be corrected for (#1858).
	editingOption("emacs", "emacs"),
	{
		// EQUALS: `=cmd` at the head of an unquoted word becomes the path
		// the command resolves to, and at the head of an assignment's value
		// and after each of its colons as well. On by default, which is
		// zsh's.
		//
		// It was `recorded` until #4566 — accepted, reported back by
		// `[[ -o equals ]]` and acted on by nothing, so `unsetopt equals;
		// print -r -- =ls` wrote the path. That reads as a working control
		// rather than as a gap, which is what it was being used as: the
		// issue's "the option really does switch it off" was measured on an
		// assignment value, where this shell expanded nothing in *either*
		// state of the option and the two agreed for the wrong reason.
		//
		// [interp.Semantics.EqualsExpansion] holds the panel. Measured on
		// zsh 5.9.2 (aarch64-apple-darwin25.4.0) under `-f`, 2026-09-26:
		// with the option off `=ls`, `v==ls` and, under MAGIC_EQUAL_SUBST,
		// `a==ls` all keep their characters, and turning it back on restores
		// all three.
		base: "equals", def: true,
		get: func(r *interp.Runner) bool {
			return r.Semantics.EqualsExpansion == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.EqualsExpansion
			}, answer(on))
			return 0
		},
	},
	setOptBacked("errexit", false, "errexit", false),
	{
		// ERR_RETURN: a failing command executes an implicit `return` where
		// `ERR_EXIT` would execute an `exit`. Off by default, measured on
		// zsh 5.9.2 (aarch64-apple-darwin25.4.0), 2026-09-25, `-f`.
		//
		// It was `recorded` until #4546 — accepted, reported back correctly
		// by `[[ -o errreturn ]]`, `$options[errreturn]` and the `setopt`
		// listing, and acted on by nothing. That is the shape that reads as
		// working from every surface but the one the option is for: a script
		// that sets it gets no diagnostic and runs straight past the command
		// that failed.
		//
		// **The noun is `return` and not "the enclosing function"** — see
		// [interp.Semantics.FailureTakesAnImplicitReturn], which holds the
		// measured table. The manual's own example is a function, and three
		// of the rows that decide the rule are not: the top level of a
		// script, a subshell and a sourced file each end the way a written
		// `return` ends them.
		base: "errreturn", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.FailureTakesAnImplicitReturn == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.FailureTakesAnImplicitReturn
			}, answer(on))
			return 0
		},
	},
	// EVAL_LINENO: text handed to `eval` is a place of its own, with its own
	// line numbering and its own name. On by default, and the default is
	// what every shell in the panel does with nothing said, so this name is
	// only ever a way *down* from it.
	//
	// It was `recorded` until #4551 — accepted, reported back correctly by
	// `[[ -o evallineno ]]`, `$options[evallineno]` and the listings, and
	// `$LINENO` went on counting the text from one whatever the state was.
	// The vendor manual names three surfaces in one sentence — `$LINENO`,
	// the `%i` prompt escape and the `%N` escape that writes `(eval)` — so
	// it is one switch rather than a parameter's special case, which is why
	// it is interp.Runner.EvalTextHasALocationOfItsOwn and not an axis: the
	// columns agree about the default and only this one has a name for
	// leaving it.
	switchBacked("evallineno", true,
		(*interp.Runner).EvalTextHasALocationOfItsOwn,
		(*interp.Runner).SetEvalTextHasALocationOfItsOwn),
	setOptBacked("exec", true, "noexec", true),
	matchBacked("extendedglob", false, interp.ExtendedPatternOperators, false),
	recorded("extendedhistory", false),
	// FLOW_CONTROL is read by the line editor every time it takes the
	// terminal — repl.EditorStyle.FlowControlOption names it — so it is
	// acted on, which is what `recorded` would deny (#5943).
	storeBacked("flowcontrol", true),
	{
		// FORCE_FLOAT: every operand arithmetic reads is a float, constants
		// and names alike, so `$(( 3/4 ))` is 0.75. Measured 2026-10-02 on
		// 5.9.2; see interp.Runner.forcedFloat for the rows (#5145).
		base: "forcefloat", def: false,
		get: func(r *interp.Runner) bool { return r.ArithForcesFloat() },
		set: func(r *interp.Runner, on bool) int {
			r.SetArithForcesFloat(on)
			return 0
		},
	},
	// `$0` inside a function is the function's name here, which is what the
	// name asks for and what this shell already does — and what it goes on
	// doing whichever way the name is written, which is why it is recorded
	// rather than refused.
	recorded("functionargzero", true),
	setOptBacked("glob", true, "noglob", true),
	{
		// GLOBAL_EXPORT: the export letter on a declaration inside a
		// function reaches the global, where it is on — the default. Off,
		// `typeset -x v` there is a local. Measured 2026-10-02 on zsh 5.9.2:
		// `f(){ typeset -x v=1 }` lists `v` as `scalar-local-export` inside
		// the call with the option off and `scalar-export` with it on
		// (#5155).
		base: "globalexport", def: true,
		get: func(r *interp.Runner) bool {
			return r.Semantics.ExportLetterDeclaresAGlobal == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ExportLetterDeclaresAGlobal
			}, answer(on))
			return 0
		},
	},
	// And the narrower escape hatch beside `rcs` below: whether this shell
	// reads the files in the machine's own directory, which the invocation
	// initializes from `-d` and `--no-globalrcs`.
	//
	// The same shape `rcs` has and measured the same way on zsh 5.9.2,
	// 2026-09-26, under `env -i` with an empty `HOME` and `ZDOTDIR`: `zsh -d
	// -c '[[ -o globalrcs ]]'` is off where a plain `zsh -c` is on, a bare
	// `setopt` in that shell prints `noglobalrcs`, `$-` carries `d`, and a
	// script still moves the name both ways — `zsh -d -c 'setopt globalrcs'`
	// answers on again and drops the letter with it. So the invocation
	// decides the base and nothing is fixed, which is what `recordedOver`
	// says and what `recorded` could not: the name read `on` in a `-d` shell
	// until now, so a script asking `[[ -o globalrcs ]]` got the opposite
	// answer from the shell it was running in (#4733).
	//
	// Recorded and not implemented, exactly as `rcs` is: which files are
	// read is `driver`'s, and it has the invocation first-hand there.
	recordedOver("globalrcs", true, func(r *interp.Runner) bool {
		return !r.SystemStartupFilesSuppressed
	}),
	{
		// GLOB_ASSIGN: the right-hand side of a **plain scalar assignment**
		// is a pattern, so `a=*.txt` stores the names it matched and the
		// name becomes an array where more than one matched. Off by
		// default, and recorded until #4638 — `setopt globassign` was
		// accepted, reported back by every surface that names it, and
		// nothing read it.
		//
		// **The noun is the assignment and not the value**, which is the
		// pair a grid of patterns cannot see. Measured on zsh 5.9.2 under
		// `-f`, 2026-09-26, in a directory holding `a.txt b.txt c.txt
		// one.only plain` and a `dir`: `a=*.txt` is `typeset -a a=( a.txt
		// b.txt c.txt )` and `typeset a=*.txt` is `typeset a='*.txt'` —
		// same value, same directory, same option — and `declare`,
		// `export`, `local` and `readonly` keep the characters too.
		//
		// How many names matched decides the kind, and the numeric
		// attributes go whichever it is: `a=one.*` is `typeset a=one.only`,
		// `integer a; a=*.txt` is `typeset -a a=( a.txt b.txt c.txt )` with
		// no `-i` left, while `integer a; a=2+2` is still `typeset -i a=4`
		// and `integer a; a=plain` is still `typeset -i a=0`. Those last two
		// are the controls that keep this from being "the option switches
		// arithmetic off".
		//
		// **A command's assignment prefix goes the statement form's way**,
		// which is the third shape of the question and the pair that rules
		// out the other near-miss noun: `a=*.txt cmd` stores nothing into
		// this shell and globs its value all the same, so the rule is keyed
		// on the assignment and not on an assignment that stores. Measured
		// the same day: `a=one.* printenv a` is `one.only` with the option
		// on and `one.*` with it off, and `a=*.txt printenv a` prints
		// nothing at all — the entry is an array, this shell exports no
		// array, and the name is absent from the child's environment even
		// where the shell was exporting one under it. A function sees
		// `typeset -g -a a=( a.txt b.txt c.txt )`, the append is not an
		// append, and the prefix is still taken back afterward. We globbed a
		// prefix in **both** states, in every dialect (#4657).
		//
		// `a=(*.txt)` globs in **either** state, which is the control that
		// says the option is about assignments rather than about
		// assignment-shaped syntax — and the suite's own
		// *GLOB_ASSIGN doesn't monkey with type if not scalar assignment*
		// chunk is that row with a table's attribute on it.
		//
		// Read at the **store** and not at the parse: a function body
		// written while the option was off globs when it is called with the
		// option on, and an `eval` of a string built while it was off globs
		// too. Both measured.
		//
		// Read off the axis rather than off a stored bit, the arrangement
		// `globsubst`, `rcexpandparam` and `octalzeroes` use — so `(setopt
		// globassign)` stays in the subshell and `emulate -R` puts it back
		// with the rest of the vector.
		base: "globassign", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.ScalarAssignmentValueIsGlobbed == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ScalarAssignmentValueIsGlobbed
			}, answer(on))
			return 0
		},
	},
	recorded("globcomplete", false),
	matchBacked("globdots", false, interp.PatternsMatchHidden, false),
	recorded("globstarshort", false),
	{
		// GLOB_SUBST: the result of an expansion is read as a pattern rather
		// than as literal text. It is this shell's name for the axis the
		// vector already carries, which is what makes it one switch over
		// every path that takes a pattern operand — `[[ ]]`, a `case` arm, a
		// trim, a `:#` filter — rather than a bit each of them would have had
		// to consult.
		//
		// Recorded until #1734, which is the shape of the bug worth naming:
		// the per-expansion spelling of the same request, `${~x}`, was
		// carried and honored, so the machinery for "this result is a
		// pattern" existed and the *option* was what nothing asked. Measured
		// on zsh 5.9.2, 2026-09-10, under `setopt globsubst` with `u='a*b'`:
		// `[[ axb == $u ]]` and `case axb in ($u)` both match there and
		// neither matched here, `${w#$u}` trimmed there and not here, and
		// `${(M)${:-axb}:#$u}` kept the element there and dropped it here.
		// The quoting flags reach it too: `[[ $v == ${(q)v} ]]` and the `(b)`
		// form are true in that shell, the escape each writes being read as a
		// pattern rather than as text.
		//
		// Read off the axis rather than off a stored bit, which is what makes
		// `(setopt globsubst)` stay in the subshell — the same arrangement
		// `multios` and `shwordsplit` use.
		base: "globsubst", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.GlobExpansionResults == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer { return &s.GlobExpansionResults }, answer(on))
			return 0
		},
	},
	// HASH_CMDS: permission to remember where a command was found. **On by
	// default**, measured on zsh 5.9.2, 2026-09-25, in `zsh -f -c` across
	// every surface that names it — `[[ -o hashcmds ]]` is 0,
	// `${options[hashcmds]}` is `on`, a bare `unsetopt` writes `nohashcmds`,
	// and `set -o` writes `nohashcmds            off`.
	//
	// The state and the hashing are two questions and only the first was ever
	// wrong here (#4533). Both shells hash in every state of the option, so a
	// probe that ran a command and read `hash` back agrees under either
	// default; and the option is not inert either, since `unsetopt hashcmds;
	// ls >/dev/null; hash` is empty in both. What discriminates is holding
	// the hashing fixed and reading the report, which parted on all four
	// surfaces above while `hash` listed the same entry in both shells.
	//
	// Backed by `hashall`, whose default in this dialect is
	// [interp.Semantics.CommandTrackingStartsOn] — so the report and the
	// switch behind it cannot disagree again, which is what `def: false`
	// beside a `false` backing state had been papering over.
	setOptBacked("hashcmds", true, "hashall", false),
	// `hashdirs` follows **interactive**, the same shape `zle` has and
	// measured the same way on zsh 5.9.2, 2026-09-12: `zsh -f script` and
	// `zsh -f -c …` report it off, `zsh -f -i script` reports it on with
	// or without a terminal. Its compiled-in default is on, so the state
	// being off is what puts `nohashdirs` in a `-c` shell's listing and
	// what takes the line back out of an interactive one's (#2351).
	//
	// Recorded, and it stays recorded: this shell remembers no directory
	// it found a command in, so neither state promises anything. What was
	// wrong was the report.
	recordedOver("hashdirs", true, func(r *interp.Runner) bool { return r.Interactive }),
	recorded("hashexecutablesonly", false),
	// Read by `$commands` before it fills the command table. See
	// fillCommandHashWhereListed (#5159).
	storeBacked("hashlistall", true),
	recorded("histallowclobber", false),
	recorded("histbeep", true),
	recorded("histexpiredupsfirst", false),
	recorded("histfcntllock", false),
	recorded("histfindnodups", false),
	recorded("histignorealldups", false),
	// Not recorded, and no longer unread: this is the switch a session asks
	// before deciding whether a line repeating the one before it goes into the
	// history file. `set -o`-backed because zsh's `set -h` abbreviates it, so
	// the substrate carried the state already.
	setOptBacked("histignoredups", false, "histignoredups", false),
	storeBacked("histignorespace", false),
	recorded("histlexwords", false),
	recorded("histnofunctions", false),
	recorded("histnostore", false),
	recorded("histreduceblanks", false),
	recorded("histsavebycopy", true),
	recorded("histsavenodups", false),
	{
		// HIST_SUBST_PATTERN: `:s` reads its left half as a pattern. See
		// interp.Runner.substitutePattern (#5155).
		base: "histsubstpattern", def: false,
		get: func(r *interp.Runner) bool { return r.HistSubstPattern() },
		set: func(r *interp.Runner, on bool) int {
			r.SetHistSubstPattern(on)
			return 0
		},
	},
	recorded("histverify", false),
	// HUP: whether a session that is leaving sends SIGHUP to the jobs it is
	// about to abandon, and says how many. Not recorded since #4509 — the
	// name is a real switch now, and it is the one bash already reaches
	// under `shopt -s huponexit` rather than a second of its own. See
	// interp.Runner.SendsHangupToJobsAtExit for the switch and the three
	// HangupAtExit axes for where this shell parts from that one: no login
	// shell required, stopped jobs left alone, and the whole of it before
	// the EXIT trap.
	switchBacked("hup", true,
		(*interp.Runner).SendsHangupToJobsAtExit,
		(*interp.Runner).SetSendsHangupToJobsAtExit),
	// Implemented rather than recorded since #1856: the substrate has a
	// run-time switch beside its BraceExpansion axis, and this name is that
	// switch under zsh's spelling — inverted, because zsh names the state
	// that stops the expansion where the substrate names the expansion.
	//
	// **And it reaches the grammar, which is the half that was missing.**
	// The name does not only stop brace expansion: it takes away the two
	// readings that make a bare brace a reserved word, so `{ echo A }` stops
	// parsing and `echo A}` starts. Measured on `/opt/homebrew/bin/zsh` —
	// `zsh 5.9.2 (aarch64-apple-darwin25.4.0)` — `-f` over a script file
	// under `set -n`, 2026-09-27, the option moved on the line after an
	// `emulate`:
	//
	//	                 on        off
	//	{ echo A }       refused   parses
	//	{ echo A}        refused   parses
	//	echo A}          parses    refused
	//	{print A; }      refused   parses
	//	echo A\}         parses    parses
	//	x=a}             parses    parses
	//
	// **All three emulations answer every one of those rows alike**, so the
	// option is the whole of what decides and the mode reaches them only
	// through it — `emulate sh` sets the name on and `emulate ksh` puts it
	// back off, both in emulationDefaults above. That is why this is here
	// rather than in emulategrammar.go, which may not name a field an option
	// name already owns.
	//
	// **`ignoreclosebraces` takes the closing half on its own**, which is
	// why the two are composed in setBraceGrammar rather than written
	// separately — see the table there (#4945).
	{
		base: "ignorebraces", def: false,
		get: func(r *interp.Runner) bool { return !braceExpandReader.Read(r) },
		set: func(r *interp.Runner, on bool) int {
			if st := r.ApplyNamedOption("braceexpand", !on); st != 0 {
				return st
			}
			setBraceGrammar(r, on, closeBracesIgnored(r))
			return 0
		},
	},
	// IGNORE_CLOSE_BRACES: the closing half of the pair above, on its own.
	//
	// Implemented rather than recorded since #4945, and its state lives in
	// the recorded store all the same — see closeBracesIgnored for why the
	// grammar cannot be read back for it.
	{
		base: "ignoreclosebraces", def: false,
		get: closeBracesIgnored,
		set: func(r *interp.Runner, on bool) int {
			setRecordedDeviation(r, "ignoreclosebraces", on)
			setBraceGrammar(r, braceExpansionIgnored(r), on)
			return 0
		},
	},
	recorded("ignoreeof", false),
	recorded("incappendhistory", false),
	recorded("incappendhistorytime", false),
	// Whether this is an interactive shell — a fact the front end brought in
	// rather than a switch, which is why it is read and not set. The
	// third-party integration this machine's startup files load opens on
	// `[[ -o interactive ]]`, and ksh93 has the same name for the same fact,
	// measured in its own `set -o` listing.
	{
		base: "interactive", def: false,
		get: func(r *interp.Runner) bool { return r.Interactive },
		// And a fact the command line may state, which is the other side of
		// "read and not set": real zsh refuses `setopt interactive` to a
		// running script and **takes** `zsh -o interactive`. Measured
		// 2026-09-16 on zsh 5.9.2: `zsh -f -o interactive -c 'echo $-'` is
		// `569XZfi` against `569Xf` with nothing asked, so `i` arrives and
		// `Z` arrives with it — `zle` is read over this same state, so
		// turning the shell interactive turns the editor on without this
		// saying so (#3154).
		atInvocation: func(r *interp.Runner, on bool) int {
			r.Interactive = on
			r.MarkOptionsMoved()
			return 0
		},
	},
	// Off in a default zsh, and recorded on here until #2516. Measured
	// 2026-09-12 on zsh 5.9.2 with an empty HOME: `zsh -f -c '[[ -o
	// interactivecomments ]]'` exits 1, `set -o` prints
	// `interactivecomments   off`, and a bare `unsetopt` names it. So the
	// default the listings compare against is off.
	//
	// The old value was this shell's own state rather than zsh's — the `#`
	// was honored wherever it was written — and that is not what a recorded
	// default is for.
	//
	// Claiming otherwise was not cosmetic. A syntax highlighter reads this
	// option to pick a tokenizer; told it is on, it splits the line
	// comment-aware and classifies a bare `ls` as a comment, so every command
	// typed came out in the comment style (#2516).
	//
	// The state is now *read* as well as remembered, which is what took this
	// out of `recorded` and into `storeBacked` beside `histignorespace`: the
	// line editor asks for it before each line it has been typed and reads a
	// `#` as an ordinary character while it is off, which is zsh's own answer
	// and was #2537. The store is still where the state lives — nothing in
	// this package acts on it — and the front end is what acts.
	storeBacked("interactivecomments", false),
	{
		base: "ksharrays", def: false,
		// Read off the base, which is the axis the name is about; the seven
		// that move with it are in ksharrays.go and every one of them
		// answers the same way, so any of the eight would report the same
		// state.
		get: func(r *interp.Runner) bool { return r.Semantics.ArrayBaseIsZero == interp.Yes },
		set: func(r *interp.Runner, on bool) int {
			// The eight move together and setKshArrays is their only
			// writer once the shell is running — the dialect's own
			// Semantics places them once at construction and nothing
			// else assigns them — so the base answers for all eight and
			// a vector already holding this value has nothing to swap.
			// See setAxis for why that matters on a real rc.
			if r.Semantics.ArrayBaseIsZero == answer(on) {
				return 0
			}
			swapAxes(r, func(s *interp.Semantics) { setKshArrays(s, on) })
			return 0
		},
	},
	// KSH_AUTOLOAD: read by autoload as a function is loaded. See
	// kshAutoloadOn (#5155).
	storeBacked("kshautoload", false),
	{
		// KSH_GLOB: the quantified group spellings, and — measured, and the
		// half this wires — **where a bare group may open once `shglob` has
		// taken them away**.
		//
		// On its own it changes nothing about the grammar here: with `shglob`
		// off a bare group already opens wherever it stands, so this name is
		// state a script set and can read back. Beside `shglob` it is the
		// third reading of one construct — a group inside a word and not
		// where one begins.
		//
		// Measured on zsh 5.9.2 (aarch64-apple-darwin25.4.0) at
		// `/opt/homebrew/bin/zsh`, `-f`, from a script file under `set -n`,
		// 2026-09-27, with the options moved on the line before:
		//
		//	                        neither   shglob   shglob+kshglob
		//	[[ ab == a(b|c) ]]      parses    refused  parses
		//	[[ a == (a|b) ]]        parses    refused  refused
		//	let a=(5 + 3)/2         parses    refused  parses
		//	echo x=(echo hi)        parses    refused  parses
		//
		// The second row is the discriminator and the reason this is not
		// "`kshglob` undoes `shglob` for parentheses": the same two characters
		// are refused where a word begins and taken inside one, in one shell
		// in one state.
		//
		// And the rest of the name: the `@(…)`, `+(…)`, `?(…)`, `*(…)` and
		// `!(…)` spellings, which match at run time — `setopt kshglob; case
		// b in @(a|b))` on one line of a `-c` string matches — so the
		// setter moves interp.QuantifiedGroupsEverywhere, which reaches the
		// matcher as well as the grammar (#5422).
		base: "kshglob", def: false,
		get: kshGlobOn,
		set: func(r *interp.Runner, on bool) int {
			setBareGroupGrammar(r, shGlobOn(r), on)
			// And the quantified spellings themselves, `@(…)`, `+(…)`,
			// `?(…)`, `*(…)` and `!(…)`, in the grammar and the matcher
			// alike (#5422).
			r.SetMatchOption(interp.QuantifiedGroupsEverywhere, on)
			return 0
		},
	},
	// KSH_OPTION_PRINT: **the shape of the two bare listings**, and nothing
	// else. On, `setopt` and `unsetopt` each write every option in the table
	// as `name<pad>on|off` instead of writing the deviating names and the
	// rest; the two then print the same 185 rows as each other and as
	// `set -o`, byte for byte. Measured on zsh 5.9.2 under `-f`, 2026-09-25:
	// `setopt kshoptionprint; setopt` and `… set -o` and `… unsetopt` are
	// three identical 185-line listings.
	//
	// **The state of this one option decides the shape** — that is the noun,
	// and it is not the emulation. Two cases hold it fixed while the mode
	// moves and the shape does not: `emulate sh; setopt kshoptionprint;
	// setopt` is 185 long rows in a mode that is not ksh, and `emulate ksh;
	// unsetopt kshoptionprint; setopt` is the 12 bare names in a mode that
	// is. Reading the *mode* would have agreed with reading the option on
	// every row where nobody touches it, because ksh's default is the only
	// one that turns it on.
	//
	// It composes with [emulationDefault] rather than replacing it: the
	// shape is this option's and the baseline every row is measured against
	// is still the mode's, which is why the long form under `emulate sh`
	// writes `promptpercent on` where the zsh-mode one writes
	// `nopromptpercent off` for the same unmoved state (#4517, #4529).
	//
	// Named for ksh93 and not shaped like it: `set -o` in AT&T ksh 93u+ 2012
	// opens with a `Current option settings` header, pads to 25 and lists 33
	// names. What this option produces is zsh's own `set -o` table.
	//
	// `storeBacked` because the state lives in the recorded store and
	// listZshOptions reads it; it was `recorded` until #4529, which is why
	// `emulate ksh` printed 11 names where the reference prints 185 rows.
	storeBacked("kshoptionprint", false),
	{
		// KSH_TYPESET: an operand of a declaration builtin that writes an
		// `=` is kept whole rather than split. See interp/kshtypeset.go for
		// the rows (#5157).
		base: "kshtypeset", def: false,
		get: (*interp.Runner).OperandsKeepTheirAssignments,
		set: func(r *interp.Runner, on bool) int {
			r.SetOperandsKeepTheirAssignments(on)
			return 0
		},
	},
	{
		// KSH_ZERO_SUBSCRIPT: a subscript of 0 is the first element. See
		// [interp.Semantics.ZeroSubscriptIsTheFirstElement] for the rows.
		// Read off the axis rather than a stored bit, for the reason
		// braceccl is.
		base: "kshzerosubscript", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.ZeroSubscriptIsTheFirstElement == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ZeroSubscriptIsTheFirstElement
			}, answer(on))
			return 0
		},
	},
	// LIST_AMBIGUOUS is read by the line editor on every completion key —
	// see repl.EditorStyle.FillStandsAsideOption — so it is not `recorded`:
	// with it off, a Tab that fills in what the matches agree on also rings
	// and lists them, where with it on the fill is silent and the listing
	// waits (#6220).
	storeBacked("listambiguous", true),
	recorded("listbeep", true),
	// Both read by the line editor when it draws a listing — see
	// repl.EditorStyle.ListPackedOption — so not `recorded` (#6157).
	storeBacked("listpacked", false),
	storeBacked("listrowsfirst", false),
	recorded("listtypes", true),
	{
		// LOCAL_LOOPS: a `break` or `continue` stops at the function it was
		// written in. See interp.Runner.SetLocalLoops (#5155).
		base: "localloops", def: false,
		get: func(r *interp.Runner) bool { return r.LocalLoops() },
		set: func(r *interp.Runner, on bool) int {
			r.SetLocalLoops(on)
			return 0
		},
	},
	recorded("localoptions", false),
	recorded("localpatterns", false),
	// LOCAL_TRAPS: a trap a function sets goes back at its return, which is
	// an axis rather than a record since #1731. Not the trap-side reading of
	// `localoptions` above — measured, that one leaves a function's trap
	// installed — so it moves a switch of its own. The rule is in
	// localtraps.go here and the store is interp's.
	{
		base: "localtraps", def: false,
		get: localTrapsOn,
		set: setLocalTraps,
	},
	// Whether this shell was started as a login shell. zsh puts the fact in
	// this namespace rather than in `$-` — Semantics.LoginShowsLInDollarDash
	// is `Yes` here for exactly that reason — so `-l` has to reach the
	// listing, `[[ -o login ]]` and `${options[login]}` alike.
	//
	// It is the invocation's answer and still movable, which is measured
	// rather than assumed: zsh 5.9.2 on 2026-09-10 takes `setopt login` in a
	// shell that is not one at 0 and reports `login` afterwards, and takes
	// `unsetopt login` in a login shell the same way. bash's answer for its
	// own spelling is the opposite — `shopt -s login_shell` is accepted and
	// never moves it — so the two shells were measured apart rather than one
	// read off the other (#1727).
	recordedOver("login", false, func(r *interp.Runner) bool { return r.LoginShell }),
	{
		// LONG_LIST_JOBS: whether a job *notice* names the job's pid — the
		// long row `jobs -l` writes, rather than the short one `jobs`
		// writes. Off by default, and implemented rather than recorded since
		// #4491: it was accepted and then ignored, so both states of it
		// wrote `[1]  + done       :` where the reference writes the pid in
		// one of them.
		//
		// Measured on zsh 5.9.2 under `-fiV +Z` on a pseudo-terminal,
		// 2026-09-25. The noun is the notice: with the option on, a job that
		// ended is `[1]  + 96801 done       :`, one a signal killed is
		// `[1]  + 97103 terminated  sleep 30`, a ^Z is
		// `[1]  + 98875 suspended  sleep 5` where the short form is the
		// sentence `zsh: suspended  sleep 5`, `bg` writes
		// `[1]  + 258 continued  sleep 5` and `fg` writes
		// `[1]  + 63526 running    sleep 3`. A `jobs` listing of the very
		// same suspended job is `[1]  + suspended  sleep 5` in **both**
		// states, and `jobs -l` is long in both — so the option is keyed on
		// the surface and not on the job, the state or the letter.
		//
		// Read off the axis rather than off a stored bit, the arrangement
		// `globsubst`, `multios` and `shwordsplit` use — so
		// `(setopt longlistjobs)` stays in the subshell and `emulate -L`
		// puts it back with the rest of the vector.
		base: "longlistjobs", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.JobNoticeNamesThePID == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.JobNoticeNamesThePID
			}, answer(on))
			return 0
		},
	},
	{
		// MAGIC_EQUAL_SUBST: **the first unquoted `=` in a word**, and not
		// the shape of what stands in front of it. On, every argument of the
		// form `something=value` gets the tilde treatment an assignment's
		// value already gets, so `configure --prefix=~/opt` reaches the
		// program as a path. Off — which is zsh's default and this one's —
		// the two characters go through as written.
		//
		// The noun is that one `=`, and the two obvious misreadings agree
		// with it nearly everywhere. It is not "a word shaped like an
		// assignment": `--opt=~` and `1abc=~` expand under the option and
		// neither is a name. And it is not the *last* `=`: `a=b=~` is left
		// alone, because the split is at offset 1 and the `~` then opens
		// neither the value nor one of its colon segments, while `a=b=~:~`
		// moves only the second tilde. Measured on zsh 5.9.2
		// (aarch64-apple-darwin25.4.0) under `-f`, 2026-09-25, with
		// `HOME=/Users/testhome`.
		//
		// What the value gets is the assignment's own treatment and not a
		// copy of it — head, colons, `~+`, `~-`, `~user`, `=cmd` — which is
		// why this is one axis on the word pipeline rather than a second
		// expansion. Over 24 written values the command word and the
		// assignment statement come to the same string in the reference on
		// every row.
		//
		// [interp.Semantics.TheFirstUnquotedEqualsInAWordOpensATildeContext]
		// holds the panel, the quoting rows and the three roads that are
		// written down rather than answered. It was `recorded` until #4548,
		// which is why `print -r -- a=~` under the option wrote a tilde.
		base: "magicequalsubst", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.TheFirstUnquotedEqualsInAWordOpensATildeContext == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.TheFirstUnquotedEqualsInAWordOpensATildeContext
			}, answer(on))
			return 0
		},
	},
	recorded("mailwarning", false),
	{
		// MARK_DIRS: a directory a pattern produces is written with a slash.
		// See interp.Runner.SetMarkDirs (#5155).
		base: "markdirs", def: false,
		get: func(r *interp.Runner) bool { return r.MarkDirs() },
		set: func(r *interp.Runner, on bool) int {
			r.SetMarkDirs(on)
			return 0
		},
	},
	// MENU_COMPLETE is read by the line editor on every completion key —
	// see repl.EditorStyle.MenuOnTheFirstCompletionOption (#6197).
	storeBacked("menucomplete", false),
	// The switch job control really is: the same one `set -m` moves, so the
	// two spellings are one state read and written through one seam. Granted
	// in both directions where the shell has a terminal and refused with
	// zsh's own wording where it has none — which is
	// Semantics.MonitorNeedsATerminal, answered `Yes` by this dialect, and
	// not a question about being interactive. See setoptions.go for the
	// panel, and TestSetoptMonitorNeedsATerminalAndNotAPrompt for the
	// measurement.
	monitorOption(),
	{
		// MULTIBYTE: whether a character is the locale's or a byte. On by
		// default, and turning it off is what makes a byte above ASCII a
		// character of its own — which is the reading
		// `D09brace.ztst`'s last chunk needs:
		// `setopt no_multibyte; echo {$'\x80'..$'\x81'}` counts from one
		// byte to the next.
		//
		// [interp.Semantics.MultibyteEncodingIsHonored] read straight: the
		// option on is that axis answering Yes. Read off the axis rather
		// than a stored bit, so `(setopt no_multibyte)` and the
		// `localoptions` the chunk uses both stay where they are put.
		//
		// **The axis reaches further than this one construct** — a string's
		// length, a pattern's units and a subscript's all ask it — which is
		// the option's own meaning and not a side effect. Nothing moves
		// until a script turns it off, because the default is the answer
		// every dialect already carried.
		base: "multibyte", def: true,
		get: func(r *interp.Runner) bool {
			return r.Semantics.MultibyteEncodingIsHonored == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.MultibyteEncodingIsHonored
			}, answer(on))
			return 0
		},
	},
	// MULTI_FUNC_DEF: whether a definition's header may carry more than one
	// name, `a b () { … }` defining both. Implemented rather than recorded
	// since #4817 — the name reaches the grammar, and it is how the
	// emulations reach it: `emulate sh` and `emulate ksh` both reset it off,
	// in emulationDefaults above, and `emulate zsh` puts it back. Measured a
	// mode at a time; the table is at interp.Runner.SetFunctionDefinitionTakesANameList,
	// and all three emulations answer every row of it alike, which is what
	// says the option is the whole of what decides.
	{
		base: "multifuncdef", def: true,
		get: (*interp.Runner).FunctionDefinitionTakesANameList,
		set: func(r *interp.Runner, on bool) int {
			r.SetFunctionDefinitionTakesANameList(on)
			return 0
		},
	},
	{
		// zsh's MULTIOS, and one switch over both directions: a stream
		// redirected twice writes to both files and reads from both, and
		// turning this off leaves the last target alone in either. Read off
		// the axis rather than off a stored bit, which is what makes
		// `(unsetopt multios)` stay in the subshell.
		base: "multios", def: true,
		get: func(r *interp.Runner) bool {
			return r.Semantics.RedirectsUseEveryTarget == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer { return &s.RedirectsUseEveryTarget }, answer(on))
			return 0
		},
	},
	{
		base: "nomatch", def: true,
		get: func(r *interp.Runner) bool { return r.Semantics.GlobNoMatchIsError == interp.Yes },
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer { return &s.GlobNoMatchIsError }, answer(on))
			return 0
		},
	},
	{
		// NOTIFY: **when** a finished job's notice is written — the moment
		// the job ends, or held for the next prompt. On by default here and
		// off in the rest of the panel, and zsh's own manual puts it as
		// "report the status of background jobs immediately, rather than
		// waiting until just before printing a prompt".
		//
		// Implemented rather than recorded since #4524. It was accepted and
		// ignored, so this shell behaved as `nonotify` in every session: a
		// finished job's notice arrived one command late, and the two states
		// of the option produced byte-identical output.
		//
		// The noun is the option and not the job. Measured 2026-09-25 on a
		// pseudo-terminal against zsh 5.9.2, `sleep 0.4 &` and no signal
		// anywhere — with it on the row lands with nothing typed, and lands
		// *inside* a `sleep 1.5; print FGDONE` ahead of `FGDONE`; with it off
		// both cases hold the row until after the next command's output.
		// Neither half is about what the job was or how it ended.
		//
		// Read off the axis rather than off a stored bit, the arrangement
		// `globsubst`, `octalzeroes` and `debugbeforecmd` use — so
		// `(unsetopt notify)` stays in the subshell and `emulate -L` puts it
		// back with the rest of the vector.
		base: "notify", def: true,
		get: func(r *interp.Runner) bool {
			return r.Semantics.FinishedJobNoticeArrivesAtOnce != interp.No
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.FinishedJobNoticeArrivesAtOnce
			}, answer(on))
			return 0
		},
	},
	matchBacked("nullglob", false, interp.UnmatchedPatternIsEmpty, false),
	// NUMERIC_GLOB_SORT: a run of digits in a match's name is read as the
	// number it spells when a pathname expansion is put in order, so `f2`
	// comes before `f10`. It was `recorded` until #4555.
	//
	// It is **not** bash's `GLOBSORT=numeric`, whose comparator this shell
	// already had: that one compares two names as numbers only where both
	// whole names are numbers, and the two answers differ on exactly the
	// `f1 f2 f10` input this option exists for. See
	// interp.Runner.SortsGlobMatchesNumerically, which carries the pair.
	switchBacked("numericglobsort", false,
		(*interp.Runner).SortsGlobMatchesNumerically,
		(*interp.Runner).SetSortsGlobMatchesNumerically),
	{
		// zsh's OCTAL_ZEROES, and the one name in this table that turns the
		// *rest of the panel's* arithmetic back on. A leading zero is not a
		// base here — `$(( 010 ))` is ten, alone among the six columns —
		// and this option is how a script written for bash, ksh93 or dash
		// asks for the reading those shells have.
		//
		// Semantics.ArithLeadingZeroIsOctal is that disagreement and this is
		// the only switch in the panel that moves it, which is why the
		// option reads off the axis rather than off a stored bit: a
		// `(setopt octal_zeroes)` stays in the subshell exactly as every
		// other axis-backed name here does.
		//
		// Measured 2026-09-17 on zsh 5.9.2, from a script file under
		// `env -i PATH=/usr/bin:/bin LC_ALL=C`, with the option set and
		// again without it:
		//
		//	                        set      unset
		//	$(( 010 ))               8        10
		//	$(( 0100 ))             64       100
		//	$(( 0_10 ))              8        10
		//	k=010; $(( k ))          8        10
		//	typeset -i d=010      8#10        10
		//	let "x=010"; $x       8#10        10
		//	$(( 0x10 ))             16        16
		//	$(( 08 ))            refused       8
		//
		// Four of those rows are other axes agreeing with this one rather
		// than second questions, and every one of the four is already
		// answered the way the column reads: the value out of a name goes
		// through the same reader as the literal
		// (ArithStoredValueReadsALeadingZeroAsDecimal, No), so does an
		// assignment to an integer name
		// (IntegerAssignmentReadsALeadingZeroAsDecimal, No) and so does
		// `let` (LetReadsALeadingZeroAsDecimal, No), and a digit the base
		// cannot hold is refused (ArithInvalidOctalDigitIsError, Yes). The
		// `8#10` in the two integer rows is this shell's own base-carrying
		// display and not a different number — the value is eight, written
		// in the base it was read in.
		//
		// A prefix is untouched in both directions: `0x10` is sixteen with
		// the option set and without it, so this is the bare leading zero
		// and not radix reading generally.
		//
		// It was `recorded` until #2884 — accepted, remembered and acted on
		// by nothing, which is the shape that reads as working: a script
		// that sets the option draws no diagnostic and gets the other
		// shells' number wrong, silently, in a place where both answers are
		// plausible and file modes are written this way.
		base: "octalzeroes", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.ArithLeadingZeroIsOctal == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer { return &s.ArithLeadingZeroIsOctal }, answer(on))
			// And the lexical half, which is where the numeral *ends*. The
			// two are read in different places — the evaluator and the
			// parser — and moving only the first left them disagreeing:
			// `08` was read whole in base ten and handed to a converter
			// that wanted octal, which refused the lot where the reference
			// had already stopped at the `8`. See
			// interp.Runner.SetArithLeadingZeroNamesOctalDigits (#4436).
			r.SetArithLeadingZeroNamesOctalDigits(on)
			return 0
		},
	},
	recorded("overstrike", false),
	{
		// PATH_DIRS: a command word with a slash in it is looked for down
		// the path too. See interp.Runner.SetPathDirs (#5155).
		base: "pathdirs", def: false,
		get: func(r *interp.Runner) bool { return r.PathDirs() },
		set: func(r *interp.Runner, on bool) int {
			r.SetPathDirs(on)
			return 0
		},
	},
	recorded("pathscript", false),
	setOptBacked("pipefail", false, "pipefail", false),
	// `posixaliases` keeps a **reserved word** out of alias expansion, which
	// is the grammar flag bash's POSIX mode already moves through the same
	// door — see syntax.Dialect.AliasesExpandReservedWords.
	//
	// Measured 2026-09-30 on zsh 5.9.2 from a script file, an alias defined
	// for each word and then the word written where a command goes:
	//
	//	word                       off              on
	//	! if then while do for     the alias ran    the word did
	//	case function time repeat  the alias ran    the word did
	//	coproc { [[                the alias ran    the word did
	//	echo, an ordinary name     the alias ran    the alias ran
	//
	// So it is every reserved word and nothing else, which is what the flag
	// already says; the option had been remembered and ignored, so
	// `A02alias.ztst` stopped on `! true` running the alias where the
	// reference negates.
	switchBacked("posixaliases", false, posixAliasesOn, setPosixAliases),
	recorded("posixargzero", false),
	{
		// zsh's POSIX_BUILTINS, and the three things it does that this shell
		// can speak about.
		//
		// The first: with it on, `command name` reaches the builtin of that
		// name, which is what `command` means in POSIX and in the other four
		// dialects. With it off — a plain zsh — the word asks for an
		// external program alone, so `command set -o globstar` is `command
		// not found: set` at 127 and the option is never set.
		//
		// The second: an assignment written in front of a special builtin is
		// still set on the next line. Measured 2026-09-13 —
		// `zsh -o posixbuiltins -c 'FOO=1 : ; echo "[$FOO]"'` is `[1]` where
		// a plain zsh prints `[]`, and `unsetopt posixbuiltins` puts the
		// transient reading back. This option is the *only* door to it in
		// zsh: a zsh invoked as `sh` has POSIX_BUILTINS on, and turning it
		// off there makes the prefix transient again, so the name is a
		// starting position for this option rather than a second mechanism
		// beside it. `FOO=1 true` is the control and stays transient either
		// way, which is what keeps this the special-builtin rule and not the
		// prefix rule as a whole (#2659).
		//
		// The third: `getopts` gives up the rest of a clustered word when it
		// refuses a letter in it, and counts the word there and then.
		// Measured 2026-09-25 on zsh 5.9.2, `getopts ab o` called until it
		// fails over `set -- -axb -b`, the letter and OPTIND after each:
		//
		//	no_posix_builtins   a 1   ? 1   b 1   b 2
		//	posix_builtins      a 1   ? 2   b 2
		//
		// The `b` inside `-axb` is reported in the first row and never in
		// the second, so this is a letter the script stops seeing and not
		// only a number that moves. A missing argument is the same question
		// at a word that is already spent — `getopts ba: o` over
		// `set -- -ba` leaves OPTIND at 1 with the option off and 2 with it
		// on — while a letter that was *accepted* still lags either way,
		// which is what keeps this apart from the counting axis it sits
		// beside. `emulate sh` produces the second row through this entry
		// and `bash --posix` produces the first, so it is this option rather
		// than POSIX mode at large. See Semantics.GetoptsErrorEndsTheWord
		// and zsh's own B10getopts test (#4474).
		//
		// The fourth: a failed redirection on a **special** builtin ends a
		// non-interactive shell. Measured 2026-09-29 on zsh 5.9.2, a script
		// file with standard input on the null device, reading the three
		// fields apart because the status is what carries this and the
		// message is the same either way:
		//
		//	setopt posixbuiltins; exec 3< ./no/x; print after
		//	    no `after`, status 1
		//	exec 3< ./no/x; print after
		//	    `after`, status 0 — same sentence on standard error
		//
		// It is the builtin's *kind* that decides, not `exec`: `:`,
		// `readonly` and `eval` end the script alike, while `print`, `true`
		// and an external command carry on with the option on. A failure
		// inside a subshell ends the subshell and not the script.
		//
		// **The option is the key, and not sh-ness.** The emulation table
		// used to carry this as a field of its own, on the reading that it
		// was an axis with no option name over it, and four emulations
		// agreeing hid the difference because each mode's `posixbuiltins`
		// default happens to match its old `redirFatal` value. The pair
		// that separates them holds the emulation fixed and moves only the
		// option:
		//
		//	emulate sh                           no `after`, 1
		//	emulate sh; unsetopt posixbuiltins   `after`, 0
		//	emulate csh                          `after`, 0
		//	emulate csh; setopt posixbuiltins    no `after`, 1
		//
		// So it is an ordinary row of this table, and the swap in
		// applyEmulation that used to set it is gone. See
		// Semantics.RedirectErrorOnSpecialBuiltinFatal and #4436's
		// A04redirect chunk "failed exec redir, POSIX_BUILTINS".
		//
		// The fifth, and the same rule with a different failure: `.` cannot
		// read its file. It is a special builtin, so POSIX ends the shell
		// over it, and this option is the door here as it is for the
		// redirection above. Measured 2026-09-29 on zsh 5.9.2:
		//
		//	. ./no/x; print after                     `after`, 0
		//	setopt posixbuiltins; . ./no/x; print after   the script ends, 1
		//
		// and the deciding pair is the same one, holding the emulation
		// fixed: `emulate sh; unsetopt posixbuiltins` carries on, and
		// `emulate csh; setopt posixbuiltins` ends the script. It is a
		// second axis rather than a reading of the first because the two
		// part elsewhere — BusyBox ash ends its script over a failed `.`
		// and not over a failed redirection. See
		// Semantics.DotMissingFileFatal, and the `failed dot,
		// POSIX_BUILTINS` row of A04redirect.
		//
		// All five read off their axis rather than off a stored bit, which
		// is what makes `(setopt posixbuiltins)` stay in the subshell — the
		// same arrangement `shwordsplit` and `globsubst` use. The state is
		// reported from the first of the two because a shell invoked as `sh`
		// reaches the second through interp.Runner.SetPosixMode without
		// passing through here, and an option reporting itself on from a
		// field somebody else wrote would say `setopt` had run when it had
		// not.
		base: "posixbuiltins", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.CommandReachesABuiltin == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer { return &s.CommandReachesABuiltin }, answer(on))
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.AssignmentPrefixPersistsOnSpecialBuiltin
			}, answer(on))
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.GetoptsErrorEndsTheWord
			}, answer(on))
			// And the `eval` and the `.` stop catching an error about how a
			// special builtin was called: measured 2026-10-03 on zsh 5.9.2,
			// `( eval 'set -Z'; echo alive )`, `( eval '. /no/x'; echo alive )`
			// and `( eval 'exec 3</no/x'; echo alive )` all write `alive`
			// without the option and end the subshell at 1 under it, while a
			// division by zero or a readonly assignment in the same place is
			// caught either way. See interp.Semantics.BuiltinUsageErrorEscapesBorrowedText.
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.BuiltinUsageErrorEscapesBorrowedText
			}, answer(on))
			// And `readonly -p` writes the standard's form: measured
			// 2026-10-02 on zsh 5.9.2, `readonly foo=bar; readonly -p` is
			// `readonly foo=bar` under the option and `typeset -r foo=bar`
			// without it.
			listing := interp.DeclareListingExportSpelled
			if on {
				listing = interp.DeclareListingCommandWord
			}
			setAxis(r, func(s *interp.Semantics) *interp.DeclarationListingForm { return &s.ReadonlyListing }, listing)
			// `export -p` moves with it: measured the same day, the option
			// turns `local -x zs=6` into `export zs=6`.
			setAxis(r, func(s *interp.Semantics) *interp.DeclarationListingForm { return &s.ExportListing }, listing)
			// And `-p` beside operands goes inert, as it is in bash and
			// ksh93: measured 2026-10-02 on zsh 5.9.2, `X=1; export -p X`
			// lists `typeset X=1` without the option and under it lists
			// nothing and exports `X`, and `readonly -p X` freezes it.
			printWithOperands := interp.ExportPrintNarrowsToTheOperands
			if on {
				printWithOperands = interp.ExportPrintLetterIsInert
			}
			setAxis(r, func(s *interp.Semantics) *interp.ExportPrintOperandPolicy {
				return &s.ExportOrReadonlyPrintWithOperands
			}, printWithOperands)
			// And `readonly` in a function stops declaring a local: measured
			// the same day, `f(){ X=1; readonly X }` freezes the outer `X`
			// under the option and a local `X` without it.
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ReadonlyDeclaresALocal
			}, answer(!on))
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.JobSpecMissIsSilent
			}, answer(on))
			// A valueless declaration leaves the name unset, and the
			// readonly attribute cannot be taken back off: measured
			// 2026-10-02 on zsh 5.9.2, under the option `readonly x;
			// print ${+x}` is 0 and `v=1; readonly v; typeset +r v` is
			// `read-only variable: v` (#5142).
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ValuelessDeclarationLeavesTheNameUnset
			}, answer(on))
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ReadonlyAttributeCanBeRemoved
			}, answer(!on))
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.RedirectErrorOnSpecialBuiltinFatal
			}, answer(on))
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.DotMissingFileFatal
			}, answer(on))
			// And `exec` stops reaching the shell's own commands: measured
			// 2026-10-02 on zsh 5.9.2, with a function `f`, `setopt
			// posixbuiltins; (exec f)` is `command not found: f` at 127,
			// `(exec print hi)` the same for `print`, and `exec cat` runs
			// the file over a function of that name (#5155).
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ExecReachesTheShellsOwnCommands
			}, answer(!on))
			// And the roster goes: the standard's rule replaces this shell's
			// own list rather than standing beside it (#5136). Measured
			// 2026-10-01 on zsh 5.9.2, `( x=43; x=v CMD; print "x=$x" >
			// result )` read back outside the subshell:
			//
			//	CMD                     default   posixbuiltins
			//	alias foo=bar           x=v       x=43   the roster, gone
			//	hash -r, hash 2>out     x=v       x=43
			//	builtin alias foo=bar   x=v       x=43
			//	builtin :, exec 2>out   x=43      x=v    the standard's rule
			//	builtin, exec           x=v       x=v    nothing ran (#5137)
			//
			// The last row is why this could not land before the commandless
			// rule carried the bare words itself: the roster was what kept
			// them, and clearing it moved them.
			roster := prefixKeepingBuiltins
			if on {
				roster = ""
			}
			setAxis(r, func(s *interp.Semantics) *string { return &s.BuiltinsKeepingAnAssignmentPrefix }, roster)
			// And the declaration family becomes special. With the option
			// on, zsh treats `typeset`, `declare`, `integer`, `float` and
			// `local` the way it treats POSIX's own special builtins:
			// a prefix in front of one persists, and a redirection on one
			// that cannot be made ends the script. Measured 2026-10-30 on
			// zsh 5.9.2:
			//
			//	                                  default   posixbuiltins
			//	v=old; v=new typeset y=1          v=old     v=new
			//	typeset y=1 >/nope/x; echo after  after     ends, 1
			//	(eval 'typeset y=1 >/nope/x'; echo alive)
			//	                                  alive     ends the subshell
			//	v=new builtin typeset y=1         v=old     v=new
			//
			// with `print` as the control, which carries on and drops its
			// prefix either way. Every builtin name was swept for the
			// redirection under the option, and these five are the only
			// ones beyond POSIX's list and the precommand words that end
			// the script. The emulation does not decide it:
			// `emulate sh; unsetopt posixbuiltins` drops the prefix and
			// carries on, and `emulate csh; setopt posixbuiltins` keeps it
			// and ends. Inside a function the kept prefix is an ordinary
			// assignment and not the function's local, which is
			// Semantics.PrefixToALocalDeclarationIsALocal (#7009).
			special := ""
			if on {
				special = posixSpecialDeclarations
			}
			setAxis(r, func(s *interp.Semantics) *string { return &s.SpecialBuiltinsBeyondPosix }, special)
			// And a sixth, read **backwards**: with the option on, a
			// `[[ -o name ]]` whose name this shell does not have is the
			// plain silent false the other columns give rather than this
			// shell's own complaint and third status.
			//
			// Measured 2026-09-29 on zsh 5.9.2, each probe in a subshell of
			// its own so the option state cannot leak between them:
			//
			//	                            posixbuiltins on   off
			//	[[ -o invalidoption ]]       1, silent         3, `no such option`
			//	[[ ! -o invalidoption ]]     0                 3
			//	[[ -o invalidoption || … ]]  0                 0
			//	[[ -o invalidoption && … ]]  1                 3
			//
			// The last two rows are why this is the existing axis rather
			// than a status of its own: with the option on the value
			// combines like any other false, and with it off the third
			// status passes through `!` and `&&` untouched. That is exactly
			// what Semantics.UnknownConditionOptionIsAStatus already says,
			// so the option turns it off rather than adding a rule beside
			// it.
			//
			// A *known* name is untouched in either state — `[[ -o xtrace ]]`
			// is 1 and silent both ways — which is the control that keeps
			// this to the name the shell does not have.
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.UnknownConditionOptionIsAStatus
			}, answer(!on))
			return 0
		},
	},
	recorded("posixcd", false),
	{
		// POSIX_IDENTIFIERS: an arithmetic assignment to a name that does
		// not exist leaves an ordinary scalar rather than declaring a
		// numeric one. Off by default, and recorded until #4664 — `setopt
		// posix_identifiers` succeeded, every surface that names it reported
		// it back, and `(( number = 3 ))` went on leaving `integer` in both
		// states.
		//
		// It is [interp.Semantics.ArithmeticAssignmentDeclaresANumber] read
		// backwards — the option on is that axis answering No — which is the
		// same arrangement `posixtraps` uses below.
		//
		// **The noun is the declaration and not the identifier**, which
		// matters because the name is the one thing this option is nominally
		// about. zsh's own manual calls the arithmetic effect *another*
		// difference, and the measurement agrees: `xx` holds nothing but the
		// POSIX identifier characters and the answer still moves with the
		// option, while `typeset a.b=1` is refused in **either** state. So
		// it is not "a name the option would disallow cannot be declared" —
		// that reading predicts no change for `xx` and every row for `xx`
		// changes. The character rule the name is about is a separate
		// behavior nothing here reaches, and so is the option's third
		// documented effect, which is whether `$#name` without braces is the
		// length of `$name`.
		//
		// Measured on zsh 5.9.2 (`/opt/homebrew/bin/zsh`, `-f`), 2026-09-26,
		// on a name that does not exist. The value is stored as the
		// expression's own rendering, which is what the non-declaring path
		// already writes — so the option takes the attribute away and the
		// characters follow:
		//
		//	(( xx = 5 ))            typeset -i xx=5       typeset xx=5
		//	(( xx = 1.5 ))          typeset -F xx=1.5000000000
		//	                                              typeset xx=1.5
		//	(( xx = 1.0/3 ))        typeset -F xx=0.3333333333
		//	                                              typeset xx=0.33333333333333331
		//	(( xx = [#16] 255 ))    typeset -i16 xx=255   typeset xx='16#FF'
		//
		// The name is still **created**; only the attribute is withheld.
		//
		// And it reaches only a name the assignment creates, which is the
		// axis's own half and the pair that keeps this from reading as "the
		// option switches arithmetic attributes off": `typeset -i ii; ((
		// ii = 5 ))` is `typeset -i ii=5` in both states, `float ff; (( ff =
		// 1.5 ))` is `typeset -E ff=1.500000000e+00` in both, and
		// `(( b[2] = 1.5 ))` writes an element in both.
		//
		// Read when the assignment **runs** and not when it is parsed. A
		// function body written while the option was off leaves a scalar
		// when it is called with the option on, and the other direction
		// leaves an integer; an `eval` of a string built in either state
		// answers to the state at the `eval`. That is worth measuring rather
		// than assuming, because the option's *identifier* half is explicitly
		// the other way — the manual says both options must be set before a
		// script is parsed for the character rule to reach it.
		//
		// Nobody has to type it. `posixidentifiers` is in
		// emulationAlwaysReset and sh's and ksh's defaults for it are on, so
		// `emulate sh` and `emulate ksh` both leave `(( number = 3 ))` a
		// scalar and `emulate zsh` leaves it an integer — all three measured.
		//
		// Read off the axis rather than off a stored bit, the arrangement
		// `globsubst`, `posixbuiltins` and `posixtraps` use — so `(setopt
		// posix_identifiers)` stays in the subshell and `emulate -L` puts it
		// back with the rest of the vector.
		base: "posixidentifiers", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.ArithmeticAssignmentDeclaresANumber == interp.No
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ArithmeticAssignmentDeclaresANumber
			}, answer(!on))
			// And the character rule the option is named for: with it on a
			// name is ASCII again. Measured 2026-10-02 on 5.9.2 under
			// `LC_ALL=en_US.UTF-8`, `hähä=3` assigns with the option off
			// and is `command not found: hähä=3` in `(setopt
			// posix_identifiers; eval …)`. See
			// interp.Semantics.NamesTakeTheLocalesLetters (#5153).
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.NamesTakeTheLocalesLetters
			}, answer(!on))
			return 0
		},
	},
	recorded("posixjobs", false),
	{
		// POSIX_STRINGS: a `$'…'` string **ends at its first NUL**, so
		// `a$'b\0c'd` is the three characters `abd`. Off by default here and
		// on in the sh and ksh emulations — see emulateoptions.go, which held
		// that row throughout.
		//
		// It was `recorded` until #4624, and what it names is an axis this
		// shell already carries rather than a new reading: the panel gives
		// [interp.Semantics.DollarSingleNul] three answers — the NUL ends the
		// span in bash and ksh93, is a byte of it in zsh, and is dropped in
		// BusyBox ash — and the option is zsh's name for moving between the
		// first two. So this is the third shape of a name in this table that
		// points at a field the vector holds, beside `shwordsplit`, `nomatch`
		// and `ksharrays`.
		//
		// **The truncation is the span's and not the word's**, which is what
		// the axis already says and what the option's own measurement
		// confirms: `a$'b\0c'$'d\0e'f` is `abdf`, each string cut at its own
		// NUL, with everything written outside them kept.
		//
		// The moment is the **expansion** and not the parse, measured before
		// this was wired: a `setopt posixstrings` and the word on one line
		// already truncate, and a function defined while the option was off
		// truncates when it is called with the option on. That is the moment
		// expandDollarSingle asks the axis at, so the option needed no
		// arrangement of its own.
		base: "posixstrings", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.DollarSingleNul == interp.DollarSingleNulEndsTheSpan
		},
		set: func(r *interp.Runner, on bool) int {
			v := interp.DollarSingleNulIsAByte
			if on {
				v = interp.DollarSingleNulEndsTheSpan
			}
			setAxis(r, func(s *interp.Semantics) *interp.DollarSingleNulPolicy {
				return &s.DollarSingleNul
			}, v)
			return 0
		},
	},
	{
		// POSIX_TRAPS: whether an EXIT trap set inside a function is the
		// function's, firing at its return, or the shell's, firing when the
		// shell exits. Off by default here, which is zsh's own answer and
		// the one nobody else in the panel gives; on is what POSIX says and
		// what the other four do without being asked.
		//
		// It is [interp.Semantics.ExitTrapIsFunctionLocal] read backwards —
		// the option on is that axis answering No — and it was recorded and
		// inert until #4547: `setopt posixtraps` succeeded, `[[ -o
		// posixtraps ]] `agreed, and the trap went on firing at the return
		// in both states.
		//
		// What lifts it above an opt-in curiosity is that nobody has to type
		// it. `posixtraps` is in emulationAlwaysReset and sh's and ksh's
		// defaults for it are on, so `emulate sh` — a common opening line in
		// a zsh function library — asks for POSIX trap timing, and a cleanup
		// handler that ran before the rest of the script instead of at the
		// end is an ordering bug rather than a cosmetic one.
		//
		// Measured on zsh 5.9.2 (`/opt/homebrew/bin/zsh`, `-f`), 2026-09-25,
		// over `f() { trap 'print EXITTRAP' EXIT; print in-f }; f; print
		// after-f`: `in-f after-f EXITTRAP` with the option on and `in-f
		// EXITTRAP after-f` with it off, and `emulate sh` in place of the
		// `setopt` gives the first.
		//
		// Only EXIT. Measured the same day, a USR1 trap set in a function is
		// still the function's to set and the shell's to keep in both states,
		// and a ZERR trap set in a function still fires for a failure after
		// the return in both — so this name moves one condition and not the
		// idea of a trap being function-scoped, which is `localtraps`.
		//
		// Read off the axis rather than off a stored bit, the arrangement
		// `globsubst`, `multios` and `posixbuiltins` use — so `(setopt
		// posixtraps)` stays in the subshell and `emulate -L` puts it back
		// with the rest of the vector.
		base: "posixtraps", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.ExitTrapIsFunctionLocal == interp.No
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ExitTrapIsFunctionLocal
			}, answer(!on))
			return 0
		},
	},
	recorded("printeightbit", false),
	{
		// PRINT_EXIT_VALUE: a failed builtin or function call says so. See
		// interp.Runner.reportExitValue (#5155).
		base: "printexitvalue", def: false,
		get: func(r *interp.Runner) bool { return r.PrintExitValue() },
		set: func(r *interp.Runner, on bool) int {
			r.SetPrintExitValue(on)
			return 0
		},
	},
	recorded("privileged", false),
	{
		// PROMPT_BANG: a `!` in a prompt is the history number. See
		// interp.promptBangText (#5155).
		base: "promptbang", def: false,
		get: func(r *interp.Runner) bool { return r.PromptBang() },
		set: func(r *interp.Runner, on bool) int {
			r.SetPromptBang(on)
			return 0
		},
	},
	// PROMPT_CR and PROMPT_SP are read by the line editor every time it
	// draws a prompt — `repl.EditorStyle` names them and `Shell.dialectOption`
	// asks this namespace for their state — so neither is `recorded`, which
	// means remembered and acted on by nothing.
	//
	// They were left as `recorded` during #2502 as a workaround rather than
	// an answer: `emulate` reset every non-recorded name, so calling them
	// what they are would have made `setopt nopromptsp; emulate sh` turn the
	// mark back on. #2515 took the reset off that distinction — both names
	// are measured as ones a bare `emulate` leaves alone — so the workaround
	// is no longer buying anything and the entries can say what is true.
	storeBacked("promptcr", true),
	{
		// PROMPT_PERCENT: a prompt's `%` escapes are drawn. See
		// interp.Runner.SetPromptPercent (#5155).
		base: "promptpercent", def: true,
		get: func(r *interp.Runner) bool { return r.PromptPercent() },
		set: func(r *interp.Runner, on bool) int {
			r.SetPromptPercent(on)
			return 0
		},
	},
	storeBacked("promptsp", true),
	recorded("promptsubst", false),
	storeBacked("pushdignoredups", false),
	storeBacked("pushdminus", false),
	recorded("pushdsilent", false),
	storeBacked("pushdtohome", false),
	{
		// RC_EXPAND_PARAM: whether a parameter expansion that writes no `^`
		// of its own distributes over the word it stands in. `a=(1 2);
		// x${a}y` is the two words `x1y x2y` on and the one word `x1 2y`
		// off, so what it moves is the **argv word count**. Off by default,
		// and implemented rather than recorded since #4549: it was accepted
		// and remembered and the word builder never read it.
		//
		// The per-expansion spelling — `${^a}`, and `${^^a}` back off — has
		// worked since #1517, so this option is the *default* that spelling
		// overrides rather than a second mechanism. Measured on zsh 5.9.2
		// under `-f`, 2026-09-25, and the pair is the discriminating one:
		// `x${^a}y` is `x1y x2y` with the option **off**, and `x${^^a}z${a}`
		// is `x1 2z1 2z2` with it **on** — the doubled caret lays its own
		// span in while the plain one beside it distributes. One mechanism,
		// read parity-first; see interp/rcexpandflag.go, which holds the
		// only implementation of the distribution itself.
		//
		// **The subject is the parameter expansion, not the fields.** Same
		// command, same field count, same word shape: `x$(echo p q)y` is
		// `xp qy` in both states, while `x${(f)"$(printf 'p\nq\n')"}y` is
		// `xp qy` off and `xpy xqy` on. Only the one a `${…}` wraps moves.
		//
		// Read off the axis rather than off a stored bit, the arrangement
		// `octalzeroes`, `debugbeforecmd` and `cbases` use — so `(setopt
		// rcexpandparam)` stays in the subshell and `emulate -R` puts it
		// back with the rest of the vector.
		base: "rcexpandparam", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.ParamExpansionDistributesOverTheWord == interp.Yes
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer {
				return &s.ParamExpansionDistributesOverTheWord
			}, answer(on))
			return 0
		},
	},
	{
		// RC_QUOTES: inside a single-quoted string a doubled `'` is one
		// literal quote and the string carries on, so `''''` is one quote
		// character and `'a''b'` is `a'b`. Off by default, which is this
		// shell's own answer and every other shell in the panel's.
		//
		// **A parser question, which is what makes it different from the
		// other conversions in this campaign.** It is
		// syntax.Dialect.DoubledQuoteInSingleQuotesIsALiteralQuote, moved
		// through interp.Runner.SetDoubledQuoteInSingleQuotes, which
		// replaces the runner's dialect the way `extendedglob` replaces it
		// for the pattern grammar. The front end watches that pointer and
		// reads the *rest of the program* the new way, which is the whole of
		// the behavior: the option decides how a later line is **lexed**.
		//
		// So the moment is the reading and not the run, and the two are far
		// apart. Measured on zsh 5.9.2 (`/opt/homebrew/bin/zsh`, `-f`) from
		// a script file, 2026-09-26, over `f() { print -r -- 'a''b' }`:
		// defined with the option on and called with it off is `a'b`, and
		// defined with it off and called with it on is `ab`. Each row holds
		// the state at the *call* fixed at the other's value, so the call
		// cannot be what decides.
		//
		// It is also why a probe written with `-c` reports no difference and
		// is wrong. A `-c` string is read whole here — see
		// Diagnostics.CommandStringParsedWhole — so `setopt rcquotes` and
		// the word are read together and the word is read the old way;
		// measured, so is `setopt rcquotes; print -r -- 'a''b'` written on
		// one line of a file. `zsh -f -o rcquotes -c ...` prints `a'b`,
		// because there the option moved before the read.
		//
		// It was recorded and inert until #4591: `setopt rcquotes`
		// succeeded, `[[ -o rcquotes ]]` and `$options[rcquotes]` agreed,
		// and `''''` was an empty word in both states.
		//
		// No emulation reaches it. It is in emulationAlwaysReset and has no
		// entry in the per-emulation defaults, so `emulate sh`, `emulate
		// ksh` and `emulate zsh` all put it back off — measured the same
		// day, `[[ -o rcquotes ]]` fails after each of the three and `print
		// -r -- 'a''b'` on the line after is `ab`.
		base: "rcquotes", def: false,
		get: (*interp.Runner).DoubledQuoteInSingleQuotes,
		set: func(r *interp.Runner, on bool) int {
			r.SetDoubledQuoteInSingleQuotes(on)
			return 0
		},
	},
	// Whether this shell reads its startup files, which zsh initializes from
	// the invocation: `-f` and `--no-rcs` turn it off, and the name is the
	// only place the fact is published — `setopt` in a `-f` shell prints
	// `norcs` beside `nohashdirs`, where a shell that read its files prints
	// `nohashdirs` alone.
	//
	// The same shape `login` above has, and measured the same way on zsh
	// 5.9.2, 2026-09-11: the invocation decides the base and a running
	// script still moves it both ways. `zsh -f -c 'setopt rcs; [[ -o rcs ]]'`
	// answers on and its `setopt` drops the line again, and `zsh -c
	// 'unsetopt rcs'` answers off and gains one. So it is neither a constant
	// nor a name that refuses — it is `recordedOver` the fact the front end
	// carried in, Runner.StartupFilesSuppressed.
	//
	// Recorded and not implemented, which is the bargain the rest of that
	// set strikes: nothing here re-reads the option to decide whether a
	// *later* startup file is read. The files are `driver`'s, and it has the
	// invocation first-hand (#1864).
	recordedOver("rcs", true, func(r *interp.Runner) bool { return !r.StartupFilesSuppressed }),
	recorded("recexact", false),
	recorded("rematchpcre", false),
	{
		// RESTRICTED: the mode, entered and never left — `unsetopt
		// restricted` in a restricted shell is `can't change option:
		// restricted` at 1, measured 2026-10-02 on zsh 5.9.2 (#5155). See
		// interp/restricted.go for the refusals the mode makes.
		base: "restricted", def: false,
		get:       func(r *interp.Runner) bool { return r.Restricted() },
		immovable: func(r *interp.Runner) bool { return r.Restricted() },
		set: func(r *interp.Runner, on bool) int {
			if on {
				r.EnterRestricted()
			}
			return 0
		},
	},
	{
		// RM_STAR_SILENT: no question before `rm *`. See interp/rmstar.go
		// (#5155).
		base: "rmstarsilent", def: false,
		get: func(r *interp.Runner) bool { return r.RmStarSilent() },
		set: func(r *interp.Runner, on bool) int {
			r.SetRmStarSilent(on)
			return 0
		},
	},
	recorded("rmstarwait", false),
	recorded("sharehistory", false),
	{
		// SH_FILE_EXPANSION: `=cmd` before braces and parameters. See
		// interp.Runner.SetShFileExpansion (#5155).
		base: "shfileexpansion", def: false,
		get: func(r *interp.Runner) bool { return r.ShFileExpansion() },
		set: func(r *interp.Runner, on bool) int {
			r.SetShFileExpansion(on)
			return 0
		},
	},
	{
		// SH_GLOB: sh-style globbing narrows the pattern language to the
		// standard's, and **it reaches the grammar** — the option decides how
		// a later line is *lexed*, so it replaces the runner's dialect the way
		// `rcquotes` and `extendedglob` do and the front end reads the rest of
		// the program the new way.
		//
		// What it reaches here is one reading: a `case` arm's **parenthesized**
		// pattern list, which this shell reads as one word — blanks and
		// newlines inside it are characters of a pattern and an alternative may
		// be written as nothing. With the option on it is read the standard's
		// way and all three are refused.
		//
		// Measured on zsh 5.9.2 (aarch64-apple-darwin25.4.0) at
		// `/opt/homebrew/bin/zsh`, `-f`, from a script file under `set -n`,
		// 2026-09-27, with the option moved on the line before the case:
		//
		//	                                       off      on
		//	case "a b" in (a b) echo m;; esac      parses   refused
		//	case a in (a<newline>|b) …             parses   refused
		//	case "" in ( ) echo em;; esac          parses   refused
		//	case x; in a) :;; esac                 parses   parses
		//
		// **The fourth row is the control and it is the reason this option is
		// keyed where it is.** A `;` in the header is the neighboring
		// zsh-alone reading and it does not move, so this is not "the header
		// is read the standard's way": syntax.Dialect.CaseHeaderSpansSeparators
		// stays where it is. A group of fields moved together on a measurement
		// that never varied the thing they were keyed on is the shape this
		// tree has been caught by before.
		//
		// **The emulations reach it through this option and not through the
		// mode**, which is the measurement rather than a convenience. The same
		// three rows are refused under `emulate zsh` with `setopt shglob` on
		// the line before, and accepted under `emulate sh` with `unsetopt
		// shglob` there — so the mode and the option part, and the option is
		// the one that decides. The mode still moves every row of the corpus,
		// because `shglob` is in emulationAlwaysReset and emulationDefaults has
		// it on under `sh` and `ksh` and off under `csh` (#4820).
		//
		// **What it does not reach yet** is the rest of the option: a bare
		// `(a|b)` pattern group, and what a `(` means inside a word, both of
		// which this option also decides in the reference. Those are rows of
		// #4814 and each is measured where it lands. It was recorded and inert
		// until this, exactly as `rcquotes` was until #4591.
		base: "shglob", def: false,
		get: func(r *interp.Runner) bool { return !r.CasePatternListReadAsOneWord() },
		set: func(r *interp.Runner, on bool) int {
			r.SetCasePatternListReadAsOneWord(!on)
			setBareGroupGrammar(r, on, kshGlobOn(r))
			return 0
		},
	},
	// Three of the four that refuse to move — `interactive` is the fourth,
	// above — and all of them are about being interactive, which is the whole
	// of what real zsh refuses in a `-c` run on a pipe. Every one is off here
	// and off in such a zsh, so turning it off is granted and turning it on
	// is the measured `can't change option`, 1.
	shinStdinOption(),
	nullCommandOption("shnullcmd"),
	// SH_OPTION_LETTERS: the single-letter options are read with sh's
	// meanings rather than this shell's. See shOptionLettersOption, which is
	// where the two tables are and what was measured about each letter.
	shOptionLettersOption(),
	{
		// SHORT_LOOPS: the brace-bodied spellings of the loops and of `if`.
		//
		// **What it reaches here is one of them**, and it is the one a
		// `$( … )` body turns on: with the option on, a body whose read
		// stopped at the closing parenthesis with an `if` short of its
		// `then` takes that parenthesis as the substitution's and is left to
		// the moment it runs; with it off the same body settles the read and
		// the line is refused.
		//
		// Measured on zsh 5.9.2 (aarch64-apple-darwin25.4.0) at
		// `/opt/homebrew/bin/zsh`, `-f` over a script file under `set -n`,
		// 2026-09-27, with the option moved on the line before:
		//
		//	                           on        off
		//	v=$(if)                    parses    refused
		//	v=$(if true)               parses    refused
		//	v=$(if true; then :; elif) parses    refused
		//	v=$(if true; then)         refused   refused
		//	v=$(for)                   refused   refused
		//
		// The last two rows are the controls on either side: one is the same
		// construct a keyword later and the other is a different construct
		// altogether, and neither moves with the name.
		//
		// **The emulations reach it through this option**, which is the
		// measurement rather than a convenience: `emulate zsh` with the
		// option off refuses the first three rows and `emulate sh` with it on
		// takes them. `shortloops` is in emulationAlwaysReset and
		// emulationDefaults has it off under `sh` and `ksh` and on under
		// `csh`, all measured before this.
		//
		// **And it reaches the short bodies themselves**, which is the half
		// the name is for: a body written as one command, or omitted
		// altogether. `syntax.Dialect.ShortFormBody` is that half, split out
		// of `ShortForm` by #4887 because the flag was wider than this name —
		// the **brace**-spelled body does not move with it, and neither does
		// the parenthesized item list nor the redundant `fi`. Same binary,
		// same day, `-f` over a script file under `set -n`:
		//
		//	                             on        off
		//	while (( 0 )) :              parses    refused
		//	while true                   parses    refused
		//	for i (a b) echo $i          parses    refused
		//	for i                        parses    refused
		//	repeat 2 echo x              parses    refused
		//	if (( 1 )) echo hi           parses    refused
		//	while (( 0 )) { :; }         parses    parses
		//	for i (a b) { echo $i; }     parses    parses
		//	if (( 1 )) { echo A; } fi    parses    parses
		//
		// **All three emulations answer every one of those rows alike**, so
		// the option is the whole of what decides and the mode reaches them
		// only through it — `emulate sh` and `emulate ksh` reset the name off
		// and `emulate csh` sets it on, all in emulationDefaults above.
		//
		// The brace rows carry a `;` before the `}` on purpose. Without one,
		// `{ echo A }` is a brace group `emulate sh` refuses on its own, which
		// is a question about a *group* rather than about a loop's body and is
		// #4817's to answer.
		base: "shortloops", def: true,
		get: shortLoopsOn,
		set: func(r *interp.Runner, on bool) int {
			r.SetSubstitutionBodyRefusesAnUnfinishedCondition(!on)
			r.SetShortFormBodyIsOneCommandOrNone(on)
			// And the `function` keyword's body, which is the same question
			// in the one place it is not a loop's: with the name off, only a
			// brace group will do and a bodyless declaration is refused.
			// Measured with the rest of the table — see
			// interp.Runner.SetFunctionKeywordBodyIsOneCommandOrNone, whose
			// controls are the separator, which survives, and the
			// parenthesized spelling, which keeps its one-command body.
			r.SetFunctionKeywordBodyIsOneCommandOrNone(on)
			return 0
		},
	},
	{
		// SHORT_REPEAT: `repeat`'s short body survives `unsetopt
		// shortloops`. See syntax.Dialect.ShortRepeatBody (#5155).
		base: "shortrepeat", def: false,
		get: func(r *interp.Runner) bool { return r.ShortRepeatBody() },
		set: func(r *interp.Runner, on bool) int {
			r.SetShortRepeatBody(on)
			return 0
		},
	},
	{
		base: "shwordsplit", def: false,
		get: func(r *interp.Runner) bool { return r.Semantics.SplitParamExpansion == interp.Yes },
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer { return &s.SplitParamExpansion }, answer(on))
			return 0
		},
	},
	singleCommandOption(),
	recorded("singlelinezle", false),
	// SOURCE_TRACE: one trace line as the shell enters each file it sources.
	// It was `recorded` until #4550, and the prefix it needed was already
	// built and already byte-identical to the reference's, because `xtrace`
	// writes with it — so the gap was a trace aimed at no event rather than
	// a trace this shell could not write. See
	// interp.Runner.TracesEachSourcedFile for the measured table.
	switchBacked("sourcetrace", false,
		(*interp.Runner).TracesEachSourcedFile,
		(*interp.Runner).SetTracesEachSourcedFile),
	recorded("sunkeyboardhack", false),
	recorded("transientrprompt", false),
	recorded("trapsasync", false),
	{
		// zsh's TYPESET_SILENT, and the inverse of one axis: a valueless
		// declaration of a name its own scope already holds writes the name
		// back, and this option is how a script asks it not to. Read off the
		// axis rather than off a stored bit, for the reason `multios` is —
		// `(setopt typeset_silent)` stays in the subshell.
		//
		// The sense is inverted: the option being *on* is the axis answering
		// No, which is why this is not `matchBacked`'s shape with a flag.
		// Measured on zsh 5.9.2: `f(){ local s; s=1; local s; }` writes `s=1`
		// with the option off and nothing with it on, in both directions.
		//
		// powerlevel10k is what made this worth implementing rather than
		// remembering: it sets the option in its `emulate -L zsh` intro and
		// re-declares `local` inside loops, so a shell that ignores the name
		// narrates nine lines before every prompt (#2033).
		base: "typesetsilent", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.ValuelessDeclarationOfAHeldNameListsIt == interp.No
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(
				r,
				func(s *interp.Semantics) *interp.Answer { return &s.ValuelessDeclarationOfAHeldNameListsIt },
				answer(!on),
			)
			return 0
		},
	},
	{
		// TYPESET_TO_UNSET: a declaration with no value leaves the name
		// declared and unset rather than holding an empty value. It is
		// interp.Semantics.DeclaredNameWithoutValueIsEmpty read backwards,
		// and it was recorded and nothing else until #5157. Measured
		// 2026-10-01 on zsh 5.9.2: `setopt typesettounset; typeset X; echo
		// "[${X+set}]"` is `[]`, `emulate sh; unsetopt typesettounset` gives
		// `[set]` back, `emulate csh; setopt typesettounset` gives `[]`, and
		// with it on `integer i; typeset -a a; typeset -p i a` writes
		// `typeset -i i` and `typeset -a a` with no value. So the emulation's
		// own reading of the axis is this option's default in that mode.
		base: "typesettounset", def: false,
		get: func(r *interp.Runner) bool {
			return r.Semantics.DeclaredNameWithoutValueIsEmpty == interp.No
		},
		set: func(r *interp.Runner, on bool) int {
			setAxis(r, func(s *interp.Semantics) *interp.Answer { return &s.DeclaredNameWithoutValueIsEmpty }, answer(!on))
			return 0
		},
	},
	setOptBacked("unset", true, "nounset", true),
	setOptBacked("verbose", false, "verbose", false),
	editingOption("vi", "viins"),
	// WARN_CREATE_GLOBAL: an assignment inside a function that creates a
	// parameter nothing else had draws a sentence on standard error. It was
	// `recorded` until #4553, and the scoping the lint has to observe was
	// already built and already right — `local` and `typeset -g` behave
	// correctly in both states — so what was missing was a reader rather
	// than a mechanism. See interp.Runner.WarnsAboutAGlobalCreatedInAFunction.
	switchBacked("warncreateglobal", false,
		(*interp.Runner).WarnsAboutAGlobalCreatedInAFunction,
		(*interp.Runner).SetWarnsAboutAGlobalCreatedInAFunction),
	// WARN_NESTED_VAR: the sibling lint, for an assignment that reaches a
	// parameter belonging to a scope *outside* the function it was written
	// in. Recorded until #4554, and one question with the other: the name
	// being created is warncreateglobal's subject and the name already
	// existing outside this call is this one's, so a body assigning twice to
	// one name draws one of each with both options on.
	switchBacked("warnnestedvar", false,
		(*interp.Runner).WarnsAboutAnEnclosingScopeSet,
		(*interp.Runner).SetWarnsAboutAnEnclosingScopeSet),
	setOptBacked("xtrace", false, "xtrace", false),
	zleOption(),
}

// zleOption is zsh's `zle`: whether the shell has its line editor.
//
// It follows **interactive** and not the terminal, which is the measurement
// that matters and is not what the manual's wording suggests: `zsh -i -c …`
// with no terminal anywhere reports it *on*, and `zsh -c …` on a pseudo-
// terminal reports it *off*. Both real builds on this machine agree — 5.9 and
// 5.9.2 — so what the name is about is the kind of shell, not the fds.
//
// So it is the shape `monitor` has and not the shape `shinstdin` has: on by
// default at an interactive prompt and freely movable there, off and refused
// to a script. Measured in an interactive zsh, where `setopt zle` and
// `unsetopt zle` are both granted at 0 and the option really moves; and in a
// `-c` shell, where `setopt zle` is `can't change option: zle` at 1 — which
// is the half this table already had, and the half that made the whole name a
// constant.
//
// That constant was the entire reason powerlevel10k's instant prompt never
// fired here. Its cached prompt is guarded by
// `[[ -t 0 && -t 1 && -t 2 && -o interactive && -o zle && -o no_xtrace ]]`,
// every clause of which we answered as real zsh does except this one, so the
// file returned at its first line and a real configuration took 400ms to a
// prompt where real zsh takes 33ms — not because anything was slow, but
// because real zsh was printing a prompt it had already rendered (#2121).
//
// The state lives in the recorded store over a base of "is this shell
// interactive", so a subshell keeps its own answer exactly as an axis-backed
// option does. It is not `recorded`: something reads this one.
func zleOption() zshOption {
	o := recordedOver("zle", false, func(r *interp.Runner) bool { return r.Interactive })
	o.recorded = false
	o.immovable = func(r *interp.Runner) bool { return !r.Interactive }
	move := o.set
	// Turning it **on** needs a terminal as well as a prompt, and turning it
	// off does not. That pair is only reachable in a shell that is
	// interactive with nothing to edit — which is exactly what
	// `zsh -o interactive` on a pipe makes, so the state arrived with #3154
	// and the answer is measured rather than inherited. zsh 5.9.2,
	// 2026-09-16: `zsh -f -o interactive -c 'setopt zle'` is
	// `can't change option: zle` at 1 while `unsetopt zle` in the same shell
	// is a silent 0 that really takes the `Z` out of `$-`.
	//
	// Written on the entry's own set rather than through `immovable`,
	// because that answers one way for both directions and this splits on
	// the direction. The invocation route never reaches here: its hook is
	// consulted first, and `zsh -o zle` is granted with no terminal in
	// sight.
	o.set = func(r *interp.Runner, on bool) int {
		if on && !r.Terminal {
			r.Diagnosef("can't change option: zle\n")
			return 1
		}
		return move(r, on)
	}
	// And the command line takes the name whatever the shell is, which is
	// not the same as moving it. Measured 2026-09-16 on zsh 5.9.2:
	// `zsh -f -o zle -c '[[ -o zle ]]'` is status 0 for the request and **1**
	// for the read — the option is granted and stays off — while
	// `zsh -f -o interactive +o zle -c 'echo $-'` is `569Xfi`, the `Z` that
	// interactive brought taken away again. So the request is refused
	// nowhere on this route and honored only where the editor could run: the
	// state is "interactive, unless a request has said otherwise", and a
	// shell with no prompt has no editor for `-o zle` to turn on (#3154).
	o.atInvocation = func(r *interp.Runner, on bool) int {
		if r.Interactive {
			return move(r, on)
		}
		return 0
	}
	return o
}

// monitorOption is zsh's `monitor`, which is job control and is the same
// switch `set -m` moves — so the two spellings are one state read and written
// through one seam. Granted in both directions where the shell has a terminal
// and refused with zsh's own wording where it has none, which is
// Semantics.MonitorNeedsATerminal and not a question about being interactive.
// See interp/setoptions.go for the panel and
// TestSetoptMonitorNeedsATerminalAndNotAPrompt for the measurement.
//
// The command line is the third answer and the one #3154 was about: real zsh
// **takes** `zsh -o monitor` at 0 with nothing on standard error, and
// `[[ -o monitor ]]` in that shell is still 1. Measured 2026-09-16 on zsh
// 5.9.2, with and without `-o interactive` beside it, in both directions.
// Granted and inert, which is neither the refusal a script gets nor a move —
// the shape interp.Runner.AddInertSetOptions gives a whole name, here for one
// route of one name.
// It is also the one entry in this table that **speaks**, and it cannot be
// made not to: the state behind the name is the substrate's job control, and
// the substrate refuses job control with no terminal in this dialect's own
// wording (Diagnostics.MonitorDenied) on the way through `ApplyNamedOption`.
// So it says so rather than letting the caller write a second sentence about
// the same request — before #3190, `set -o monitor` in a shell with no
// terminal wrote `can't change option: monitor` twice, where `setopt monitor`
// beside it, which does not pass through that seam, said it once. Every other
// name in the table decides in silence and the substrate speaks, which is
// what lets one refusal be worded three ways by route.
func monitorOption() zshOption {
	o := setOptBacked("monitor", false, "monitor", false)
	o.atInvocation = func(*interp.Runner, bool) int { return 0 }
	o.speaksItsOwnRefusal = true
	return o
}

// shinStdinOption is zsh's `shinstdin`: the shell is reading its program from
// standard input.
//
// A fact about the invocation rather than a switch, and the substrate already
// holds it — it is the state behind the `s` in `$-`, which this shell was
// already writing on the route that has it. It was a constant `off` here, so
// one shell answered `[[ -o shinstdin ]]` false while its own `$-` said `s`
// in the same run.
//
// Measured 2026-09-16 on zsh 5.9.2. `echo 'cmd' | zsh -f` and
// `echo 'cmd' | zsh -f -s` both read the option **on**; `zsh -f -c cmd` reads
// it off; and `zsh -f -o shinstdin -c cmd` is granted at 0 and reads it on,
// with `s` in `$-` — while `setopt shinstdin` in a running script is
// `can't change option: shinstdin` at 1. So the command line may state it and
// a script may not, which is the same split `interactive` keeps one row up
// (#3154).
func shinStdinOption() zshOption {
	return zshOption{
		base: "shinstdin", def: false,
		get: func(r *interp.Runner) bool { on, _ := r.NamedOption("stdin"); return on },
		atInvocation: func(r *interp.Runner, on bool) int {
			return r.ApplyNamedOption("stdin", on)
		},
	}
}

// zshOptionAlias is one of the compat spellings: a second name for an option
// the table already holds, negated where the two names mean opposite states.
type zshOptionAlias struct {
	base string
	inv  bool
}

// zshOptionAliases are the twelve names zsh carries for sh and ksh
// compatibility. Each was identified by flipping it in a real zsh and reading
// which canonical option moved: `setopt dotglob` turns `globdots` on,
// `unsetopt braceexpand` turns `ignorebraces` on, and `setopt nolog` turns
// `histnofunctions` on. `hashall` and `trackall` are two names for one option,
// which is why both land on `hashcmds`.
//
// They resolve to the canonical entry before anything else happens, so they
// share its state exactly and are never what a listing prints — measured, and
// the reason they are a map here rather than entries of their own.
var zshOptionAliases = map[string]zshOptionAlias{
	"braceexpand": {"ignorebraces", true},
	"dotglob":     {"globdots", false},
	"hashall":     {"hashcmds", false},
	"histappend":  {"appendhistory", false},
	"histexpand":  {"banghist", false},
	"log":         {"histnofunctions", true},
	"mailwarn":    {"mailwarning", false},
	"onecmd":      {"singlecommand", false},
	"physical":    {"chaselinks", false},
	"promptvars":  {"promptsubst", false},
	"stdin":       {"shinstdin", false},
	"trackall":    {"hashcmds", false},
}

// zshOptionIndex is the table by canonical name, built once. A linear scan
// answered when the table held twenty-six names; at 185 it is walked twice
// per operand and a startup file writes dozens of them.
var zshOptionIndex = func() map[string]int {
	m := make(map[string]int, len(zshOptions))
	for i, o := range zshOptions {
		m[o.base] = i
	}
	return m
}()

// braceExpandReader is the `set -o` name `ignorebraces` reads upside down,
// resolved once: the option is read at every function call (#6363).
var braceExpandReader = interp.NewOptionReader("braceexpand")

// setOptBacked binds a zsh name to a `set -o` name this shell really applies,
// inverted where zsh's base is the substrate's negation — zsh's `clobber` is
// the same switch as `set -o noclobber`, read from the other end.
func setOptBacked(base string, def bool, opt string, inv bool) zshOption {
	read := interp.NewOptionReader(opt)
	return zshOption{
		base: base, def: def,
		get: func(r *interp.Runner) bool { return read.Read(r) != inv },
		set: func(r *interp.Runner, on bool) int { return r.ApplyNamedOption(opt, on != inv) },
	}
}

// matchBacked binds a zsh name to one of the pattern matcher's run-time
// options, inverted where zsh names the state the matcher's flag turns off:
// `caseglob` on is `GlobFoldsCase` off. These are implemented, not recorded —
// `setopt nullglob` really does delete a word that matched nothing.
func matchBacked(base string, def bool, opt interp.MatchOption, inv bool) zshOption {
	return zshOption{
		base: base, def: def,
		get: func(r *interp.Runner) bool { return r.MatchOption(opt) != inv },
		set: func(r *interp.Runner, on bool) int { r.SetMatchOption(opt, on != inv); return 0 },
	}
}

// switchBacked binds a zsh name to a capability the core holds under no
// option name of its own — the shape matchBacked has, for a switch that is
// not one of the pattern matcher's.
//
// The distinction recorded draws is the point of having this at all: a name
// that has stopped being remembered-and-ignored has to stop saying it is, or
// the listings and `emulate` go on describing a shell that no longer exists.
func switchBacked(base string, def bool, get func(*interp.Runner) bool, set func(*interp.Runner, bool)) zshOption {
	return zshOption{
		base: base, def: def,
		get: get,
		set: func(r *interp.Runner, on bool) int { set(r, on); return 0 },
	}
}

// cPrecedences reads zsh's `c_precedences`: on when the arithmetic operators
// bind the way they do in C and in the rest of the panel.
//
// The state is the parser's order rather than a flag of its own, so the
// listings cannot drift from what an expression actually answers.
func cPrecedences(r *interp.Runner) bool {
	return r.ArithPrecedence() == syntax.ArithPrecedenceAsInC
}

// setCPrecedences moves it. Off is this shell's native order, which is the
// dialect's own answer and not a third state — see Dialect.
func setCPrecedences(r *interp.Runner, on bool) {
	if on {
		r.SetArithPrecedence(syntax.ArithPrecedenceAsInC)
		return
	}
	r.SetArithPrecedence(syntax.ArithPrecedenceShiftsAndBitwiseBindTighter)
}

// checkJobsOption is zsh's `checkjobs`: the master over both halves of
// looking at the job table before leaving.
//
// It reads back the *stopped* switch, because that is the one it alone
// governs — the running switch is shared with `checkrunningjobs`, and reading
// it here would report `checkjobs` as off in a session that had only turned
// the narrower name off.
func checkJobsOption() zshOption {
	return zshOption{
		base: "checkjobs", def: true,
		get: (*interp.Runner).ChecksStoppedJobsAtExit,
		set: func(r *interp.Runner, on bool) int {
			r.SetChecksStoppedJobsAtExit(on)
			r.SetChecksRunningJobsAtExit(on && checkRunningJobsBit(r))
			return 0
		},
	}
}

// checkRunningJobsOption is zsh's `checkrunningjobs`, which decides whether
// the master looks at running jobs as well as suspended ones.
//
// Its own bit lives in the recorded store rather than in the core switch,
// which is the only arrangement that survives the master being turned off and
// on again: the core switch is false throughout that, so a shell reading it
// back would forget that this name had been left on. It is not `recorded` —
// something reads it, which is the distinction storeBacked exists to draw.
func checkRunningJobsOption() zshOption {
	o := storeBacked("checkrunningjobs", true)
	store := o.set
	o.set = func(r *interp.Runner, on bool) int {
		code := store(r, on)
		r.SetChecksRunningJobsAtExit(on && r.ChecksStoppedJobsAtExit())
		return code
	}
	return o
}

// checkRunningJobsBit reads that stored bit without going through the table,
// for the master's setter.
func checkRunningJobsBit(r *interp.Runner) bool {
	return !recordedDeviates(r, "checkrunningjobs")
}

// recorded is a name this shell remembers and does not act on. See the four
// kinds at the top of this file: the state is real, readable and reported,
// and nothing in the shell reads it.
func recorded(base string, def bool) zshOption {
	slot := slotFor(base)
	return zshOption{
		base: base, def: def, recorded: true,
		get: func(r *interp.Runner) bool { return def != slot.deviates(r) },
		set: func(r *interp.Runner, on bool) int {
			r.DialectOptions.Set(slot.i, on != def)
			r.MarkOptionsMoved()
			return 0
		},
	}
}

// recordedOver is a recorded name whose state in a *fresh* shell here is not
// the table's default — either because this implementation sits somewhere
// else to begin with, or because the invocation decided it.
//
// The store holds deviations, so the base state has to be supplied rather
// than assumed, and the base need not be a constant: `hashdirs` and `zle`
// follow whether the shell is interactive, and `login` and `rcs` are whatever
// the front end was told. Everything else is `recorded`'s bargain unchanged —
// remembered, reported, and acted on by nothing.
func recordedOver(base string, def bool, state func(*interp.Runner) bool) zshOption {
	slot := slotFor(base)
	return zshOption{
		base: base, def: def, recorded: true, over: state,
		get: func(r *interp.Runner) bool { return state(r) != slot.deviates(r) },
		set: func(r *interp.Runner, on bool) int {
			r.DialectOptions.Set(slot.i, on != state(r))
			r.MarkOptionsMoved()
			return 0
		},
	}
}

// singleCommandOption is zsh's `singlecommand`, and the one name in this
// table whose answer depends on *where the request came from*.
//
// Measured on zsh 5.9.2, 2026-09-10. `plain.sh` holds three `echo` lines:
//
//	zsh -t plain.sh                 P1 — the option is on, one line runs
//	zsh -o singlecommand plain.sh   P1
//	zsh -o onecmd plain.sh          P1, under the borrowed spelling
//	zsh -t -c $'echo A\necho B'      A and B — a command string is not stopped
//	zsh -t -c 'echo "$-"'           569Xt
//	set -t in a script              can't change option: -t, fatal
//	setopt singlecommand            can't change option: singlecommand
//	unsetopt singlecommand after -t can't change option: singlecommand
//
// So "fixed" means *a running script may not move it* rather than "this shell
// cannot have it on", and the invocation is the other side of that. The state
// is the substrate's `onecmd` — the same switch `set -t` writes in the two
// shells that let a script write it — so the two spellings are one state read
// and written through one seam, and `$-` carries `t` because the substrate
// puts it there.
//
// interp.Semantics.ImmovableOptionsSetAtInvocation is the axis that says this
// shell has the route at all; it is asked by the core for the `-t` letter and
// here for the two names, so a dialect that answers `No` refuses both.
func singleCommandOption() zshOption {
	return zshOption{
		base: "singlecommand", def: false,
		get: func(r *interp.Runner) bool { on, _ := r.NamedOption("onecmd"); return on },
		atInvocation: func(r *interp.Runner, on bool) int {
			return r.ApplyNamedOption("onecmd", on)
		},
	}
}

// storeBacked keeps its state in the same store a recorded name does and is
// not recorded, because something reads it.
//
// The one name in this table with that shape today is `histignorespace`. The
// state has nowhere better to live — the substrate has no `set -o` name for
// it, unlike `histignoredups`, which zsh's `set -h` abbreviates and which is
// therefore a switch this shell's own option machinery already carries — but
// the front end reads it through this dialect's namespace every time it
// accepts a line, so calling it recorded would be claiming less than it does.
// See HistoryStyle in this package.
//
// The distinction is the point: `recorded` means remembered and not acted on,
// and an option that has moved out of that set must stop saying it is in it.
func storeBacked(base string, def bool) zshOption {
	o := recorded(base, def)
	o.recorded = false
	o.stored = true
	return o
}

// The recorded options live in interp.Runner.DialectOptions: one bit per
// entry of zshOptions, set where that name's state differs from its base —
// the table's default, or a recordedOver name's own. Deviations rather than
// states, so that a runner that has never run `setopt` holds nothing and
// every name reads back at its default.
//
// They lived in the variable store until #6100, as the keys of an
// association under a name no script can reach, and before #6019 as a list.
// Both were right about isolation and wrong about cost. The question asked
// of the store is membership and it is asked very often: every `emulate -L
// zsh` at the top of a zsh function reaches every option that names the
// store, through the save on the way in, the emulation itself and the
// restore on the way out. Measured on the maintainer's real configuration
// (powerlevel10k, zi, 31 plugins), 2026-10-05: **423,491** membership
// questions in one interactive start. As a list each one walked the store; as
// an association each one found a variable and then a key, and every save
// copied the table and every restore built a fresh one. As bits a question
// is a mask and a save is a copy of four words.
//
// A subshell keeps its own because the runner is copied by value into one:
// `(setopt auto_cd)` stays in the subshell exactly as an axis-backed option
// does.

// optionSlot is one name's place in the table, resolved once the table is
// built. A closure in the table cannot hold its own index — the index is
// known only after the literal it stands in is complete — and asking
// zshOptionIndex on every read would hash the name each time, which is the
// cost the bits exist to remove.
type optionSlot struct {
	base string
	i    int
}

// optionSlots is every slot handed out, resolved by init below.
var optionSlots []*optionSlot

// slotFor is the slot for base. Called while the table is being built, so
// the index is filled in afterwards.
func slotFor(base string) *optionSlot {
	s := &optionSlot{base: base, i: -1}
	optionSlots = append(optionSlots, s)
	return s
}

// bitOf is zshOptionIndex under a name with no initializer, so that the
// functions below may read it without making the table's own initializer
// depend on itself: a getter in the table calls recordedDeviates, and an
// initialized map built from the table would close that loop.
var bitOf map[string]int

// optionBases is each bit's name, filled in beside bitOf and for its reason.
var optionBases []string

func init() {
	bitOf = zshOptionIndex
	for _, o := range zshOptions {
		optionBases = append(optionBases, o.base)
	}
	for _, s := range optionSlots {
		i, ok := zshOptionIndex[s.base]
		if !ok {
			panic("zsh: no option " + s.base + " for a recorded slot")
		}
		s.i = i
	}
}

// deviates reports whether the slot's name has been moved off its base.
func (s *optionSlot) deviates(r *interp.Runner) bool { return r.DialectOptions.Has(s.i) }

// recordedDeviates reports whether one recorded name has been moved off its
// default.
func recordedDeviates(r *interp.Runner, base string) bool {
	i, ok := bitOf[base]
	return ok && r.DialectOptions.Has(i)
}

// recordedNames is every name the store holds, sorted — which is table order,
// since the table is sorted by base.
func recordedNames(r *interp.Runner) []string {
	var names []string
	r.DialectOptions.Each(func(i int) { names = append(names, optionBases[i]) })
	return names
}

// setRecordedDeviation records or clears one name's deviation.
func setRecordedDeviation(r *interp.Runner, base string, dev bool) {
	if i, ok := bitOf[base]; ok {
		r.DialectOptions.Set(i, dev)
		r.MarkOptionsMoved()
	}
}

// setRecordedOptions replaces the store wholesale, which is how an emulation
// resets every recorded name to its default at once.
func setRecordedOptions(r *interp.Runner, names []string) {
	mode := r.DialectOptions.Mode
	r.DialectOptions = interp.DialectOptions{Mode: mode}
	r.MarkOptionsMoved()
	for _, n := range names {
		setRecordedDeviation(r, n, true)
	}
}

// swapAxes changes semantics copy-on-write: a subshell clone shares the
// vector by pointer, so the mutation goes on a fresh copy and the swap stays
// this runner's own — which is also what makes a subshell's `setopt` stay in
// the subshell.
//
// The copy is a real cost and not a notional one: [interp.Semantics] is 976
// axes and 3296 bytes — counted off the struct on 2026-09-25, where the two
// numbers here had stood at 962 and 3280 through a dozen axes. So the copy is
// the runner's own and is reused: the first change after anybody took the
// vector copies it, later ones write that copy in place, and one a function's
// return let go of is filled again rather than a new one allocated — see
// interp.Runner.EditSemantics. A caller that knows the axis is already where
// it is being asked to go should not call this at all — see setAxis, which is
// the guarded form and is what the option table uses.
func swapAxes(r *interp.Runner, change func(*interp.Semantics)) {
	change(r.EditSemantics())
}

// setAxis is swapAxes for the shape nearly every option has: one axis, moved
// to a value the caller already holds. When the axis is already there it does
// nothing — no copy, no allocation, and the vector stays shared with whoever
// else is pointing at it.
//
// That case is not an edge. A zsh function idiomatically opens with
// `emulate -L zsh`, which walks the option table and sets every name this
// emulation has a default for, whether or not it differs from what the shell
// already had. Measured on the maintainer's real ~/.zshrc — powerlevel10k and
// zi, 31 plugins — a single startup made **35,597** swap calls, of which
// **30,026 changed nothing**: 98MB of the 494MB that startup allocated, spent
// copying a struct onto an identical one.
//
// The axis is named once, as a pointer into whichever copy is being read or
// written, so the guard and the change cannot drift apart into asking about
// one field and writing another. Handing over two expressions — a condition
// and a mutation — is how that drift gets written, and it would be silent:
// the shell would still be correct, and the copy would come back.
func setAxis[T comparable](r *interp.Runner, of func(*interp.Semantics) *T, v T) {
	if *of(r.Semantics) == v {
		return
	}
	*of(r.EditSemantics()) = v
}

func answer(on bool) interp.Answer {
	if on {
		return interp.Yes
	}
	return interp.No
}

// normalizeOption reduces a spelling to the namespace's canonical form.
func normalizeOption(name string) string {
	var buf [32]byte
	out := buf[:0]
	changed := false
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case c >= 0x80:
			return strings.ReplaceAll(strings.ToLower(name), "_", "")
		case c == '_':
			changed = true
		case 'A' <= c && c <= 'Z':
			changed = true
			out = append(out, c+'a'-'A')
		default:
			out = append(out, c)
		}
	}
	if !changed {
		return name
	}
	return string(out)
}

// resolveOptionName takes one normalized name to its table entry and the
// direction the spelling asked for. The name is looked up whole first, which
// is what keeps `nomatch` an option rather than a negated `match` — it and
// `notify` are the only two option names that begin with `no`, measured — and
// only then is a single `no` stripped. A compat spelling resolves to its
// canonical entry at either step, so `nophysical` is `chaselinks` off.
func resolveOptionName(name string) (zshOption, bool, bool) {
	if o, inv, ok := exactOptionName(name); ok {
		return o, inv, true
	}
	rest, ok := strings.CutPrefix(name, "no")
	if !ok {
		return zshOption{}, false, false
	}
	o, inv, ok := exactOptionName(rest)
	return o, !inv, ok
}

// exactOptionName looks one spelling up without stripping anything, through
// the alias table first.
func exactOptionName(name string) (zshOption, bool, bool) {
	inv := false
	if a, ok := zshOptionAliases[name]; ok {
		name, inv = a.base, a.inv
	}
	if i, ok := zshOptionIndex[name]; ok {
		return zshOptions[i], inv, true
	}
	return zshOption{}, false, false
}

// conditionOption answers `[[ -o name ]]` out of this namespace rather than
// out of the `set -o` names, which is the whole of why the substrate takes a
// function for it: `[[ -o no_brace_expand ]]` is one question here and three
// unknown names anywhere else.
//
// It is the same lookup `setopt` does, read rather than written, so a name
// this dialect can speak about answers the same way through either — and a
// name it cannot is unknown to both, which is what lets the substrate's axis
// decide what to say about it.
func conditionOption(r *interp.Runner, name string) (on, known bool) {
	o, inverted, ok := resolveOptionName(normalizeOption(name))
	if !ok {
		return false, false
	}
	return o.get(r) != inverted, true
}

// registerSetopt installs the pair, and the namespace they share with the
// condition.
func registerSetopt(r *interp.Runner) {
	r.Register("setopt", setoptBuiltin(true))
	r.Register("unsetopt", setoptBuiltin(false))
	// Each of the three reads the runner it is handed rather than the one
	// this registration ran on: a subshell is a cloned runner that keeps
	// these fields, so closing over `r` here answered every `[[ -o ]]`,
	// listed every `set -o` row and performed every `set -o name` against
	// the shell that spawned the subshell (#1855).
	r.SetOptionNamespace(conditionOption)
	// `functionargzero` decides what `$0` answers, and it is a *state* rather
	// than this shell's fixed reading: the preset is the default, on, and a
	// script may turn it off. Installed here beside the namespace because it
	// reads the same option store and must answer about the runner it is
	// handed rather than this one — a subshell keeps the field (#1855).
	r.SetDollarZeroScopeSwitch(dollarZeroScope)
	// And the same namespace by its other name. zsh's `set -o` is `setopt`
	// under a POSIX spelling rather than a table of its own — measured,
	// `set -o autocd` then `setopt` reports `autocd`, and `setopt autocd`
	// then `set +o` writes `set -o autocd` — so a `set -o` listing there is
	// 185 rows where every other shell writes a couple of dozen. This
	// dialect wrote the substrate's shared two dozen until #1080: a capture
	// surface recorded a zsh with 23 options, in a vocabulary that shell
	// does not use for output, and said nothing about the 170 that decide
	// what it does.
	r.SetOptionTable(listedOptions, moveOption)
	// The question before `rm *`. See interp/rmstar.go.
	r.SetRmStarAsks(true)
	// What restricted mode freezes here, which is not the other two shells'
	// list: measured 2026-10-02 on zsh 5.9.2 (#5155), each of these is
	// `NAME: restricted` in the mode for an assignment, `unset`, `local` and
	// `export` alike, and `ENV`, `FPATH`, `CDPATH` and `HOME` are taken.
	r.FreezeOnlyInRestrictedMode("PATH", "path", "SHELL", "HISTFILE", "HISTSIZE",
		"MODULE_PATH", "module_path", "GID", "EGID", "UID", "EUID", "USERNAME",
		"LD_LIBRARY_PATH", "LD_PRELOAD", "LD_AOUT_PRELOAD", "LD_AOUT_LIBRARY_PATH")
	// The third face of the same namespace: this shell's `set` gives a
	// single letter to most of its options, and the letters are its own
	// rather than the panel's. See setLetterOptions.
	installOptionLetters(r, false)
}

// setLetterOptions are this shell's `set` option letters, each mapped to the
// name in the table above that it abbreviates.
//
// Measured 2026-09-13 on zsh 5.9.2, one letter at a time from `env -i zsh -c`
// and read back with `[[ -o name ]]` in **both** directions: `set -X` makes
// the option on and `set +X` makes it off. A bulk answer would have hidden
// the two exceptions at the bottom of this comment, which is the whole reason
// the sweep is a letter at a time.
//
// Every one of these thirty was refused here as `-X is not implemented yet`
// while `set -o <name>` already took the same option and moved it — the
// substrate's letter table holds the letters the panel spells alike, and this
// shell's are simply not in it. That is what #2578 found from the `set -T`
// end: a script writing `set -T` was told the letter did not exist, where the
// real shell turns `cdablevars` on.
//
// The names are the spelling the option is *listed* under when it is on,
// which is the direction this shell gives the letter: `-F` is `noglob` and
// `-C` is `noclobber` because the letter turns the negative on, while `-X` is
// `listtypes` because that one is positive. Both readings are the same rule —
// the letter names one entry of the table above, and `set -L` is `setopt` of
// that entry — and the table is where the negation lives, not here.
//
// The letters deliberately **not** here are the ones the panel shares, which
// stay in the substrate's own table so that `-e`, `-u` and `-x` cannot come
// to mean two things: a letter belongs in this map exactly when this shell
// disagrees with the rest of the panel about it. `-T` is the worked example —
// trap carriage in one shell, `cdablevars` here — and it is why a shared
// reading behind an axis could not answer it.
//
// Two measurements that are not a mapping, and both are recorded rather than
// smoothed over:
//
//   - `-s` is taken at 0 and moves nothing at all, in either direction. It
//     sorts no positional parameters (`set -- c a b; set -s` leaves `c a b`),
//     it changes no row of `set -o`, and it puts no letter in `$-`. The
//     option the letter belongs to is one the shell will not change after
//     startup, and the letter path is silent about that where the name path
//     is not: `set -o shinstdin` is `can't change option: shinstdin` at 1 in
//     the same shell. That inconsistency is the reference's, so what is
//     modeled is the observable — taken, and nothing happens.
//   - `-i` and `-Z` are the two letters that refuse rather than move, and
//     they refuse in the *option* wording rather than the bad-letter one:
//     `can't change option: -i`. Mapping them to `interactive` and `zle`
//     is what produces that, because those two names already refuse the same
//     way when `set -o` asks for them.
var setLetterOptions = map[rune]string{
	// **The ten digits and `f` and `t`**, which were the twelve letters this
	// table had no row for (#5057). Every one of them was refused here as
	// `no such option` through `[[ -o <letter> ]]` and `bad option` through
	// `set`, while `set -o <name>` already took and moved the option behind
	// it — the same shape the thirty above were found in.
	//
	// Measured 2026-09-28 on zsh 5.9.2, and the mapping was found by a probe
	// that does not ask `[[ -o ]]` at all: toggle every name in `$options`
	// and watch which letter of `$-` moves. That matters, because the
	// `[[ -o ]]` toggle the issue used resolved nine of the twelve and went
	// silent on `3`, `6` and `t` — a silence about *which* option, not about
	// whether the letter is real. `$-` answers all three.
	//
	// Each letter was then confirmed through all three readers a letter has:
	// `[[ -o <letter> ]]` moves with the name in both directions, `set -<l>`
	// turns it on and `set +<l>` off, and `$-` grows and loses the letter to
	// match.
	'0': "correct",
	'1': "printexitvalue",
	// **Three of them name a negative**, exactly as `-F` names `noglob`:
	// `badpattern` and `nomatch` are on by default, and the letter is on when
	// the option is *off*. Measured — with `badpattern` on, `[[ -o 2 ]]` is
	// 1, and `unsetopt badpattern` makes it 0.
	'2': "nobadpattern",
	'3': "nonomatch",
	'4': "globdots",
	'5': "notify",
	'6': "bgnice",
	'7': "ignoreeof",
	'8': "markdirs",
	'9': "autolist",
	// `norcs` is the third negative, and it is why `zsh -f` answers
	// `[[ -o f ]]` with 0: `-f` suppressed the startup files, so `rcs` is off
	// and the letter that names its absence is on.
	'f': "norcs",
	// `singlecommand`, which this shell will not let a script change: `set -t`
	// is `can't change option: -t` and stops the script. That refusal is
	// ImmovableOptionLetters' and stays there; what the row here adds is the
	// other two readers — `[[ -o t ]]` answers instead of refusing, and `$-`
	// carries the letter when the shell was started `-t`.
	't': "singlecommand",
	'd': "noglobalrcs",
	'g': "histignorespace",
	// Two letters the substrate's own table already reached, and they are
	// here so that they reach the *same place through the same seam*. Both
	// end at the name they always ended at — `-h` writes the substrate's
	// `histignoredups` and `-p` its `privileged`, which this dialect's table
	// is written in terms of — so the state does not move. What changes is
	// that `$-` shows the letter, which it could not while the letter was
	// answered by a branch with no entry in any letter table: measured,
	// `set -h; echo $-` is `569Xh` and `set -o histignoredups; echo $-` is
	// the same string, so the letter reports the option rather than the
	// spelling that moved it.
	'h': "histignoredups",
	'p': "privileged",
	// Taken at 0, and it moves nothing. Not a gap — see the comment above.
	's': "",
	'i': "interactive",
	'k': "interactivecomments",
	'l': "login",
	'r': "restricted",
	'w': "chaselinks",
	'y': "shwordsplit",
	'B': "nobeep",
	'D': "pushdtohome",
	'E': "pushdsilent",
	'F': "noglob",
	'G': "nullglob",
	'H': "rmstarsilent",
	'I': "ignorebraces",
	'J': "autocd",
	'K': "nobanghist",
	'L': "sunkeyboardhack",
	'M': "singlelinezle",
	'N': "autopushd",
	'O': "correctall",
	'P': "rcexpandparam",
	'Q': "pathdirs",
	'R': "longlistjobs",
	'S': "recexact",
	'T': "cdablevars",
	'U': "mailwarning",
	'V': "nopromptcr",
	'W': "autoresume",
	'X': "listtypes",
	'Y': "menucomplete",
	'Z': "zle",
}

// optionListingWidth pads the name column of every listing that writes a
// state beside a name: `set -o`, where it is the number
// Diagnostics.OptionListingWidth carries, and the long form `setopt` and
// `unsetopt` take under `ksh_option_print`. Named once and read in both
// places so the two cannot drift apart, which is the arrangement
// dialect/bash's setOptionListingWidth already uses for `shopt -o`.
//
// Measured on zsh 5.9.2: the state word starts at column 23 on all 185 rows,
// and the longest name a listing writes is 21 characters.
const optionListingWidth = 22

// listedOptions is the `set -o` and `set +o` listing: every option in the
// table, in the same order and the same spelling a bare `setopt` uses.
//
// One printed spelling per option — the one that is off under the current
// mode's default, which is [emulationDefault] and not always `o.def`.
// Measured, zsh writes `noaliases`, `allexport`, `noalwayslastprompt` in that
// order and nothing about the twelve borrowed sh and ksh spellings, which it
// accepts as input and never lists. So a row's state is its deviation from
// that baseline, exactly as listZshOptions computes it: `noaliases off` in a
// shell where aliases work, and `autocd on` after `setopt autocd`.
func listedOptions(r *interp.Runner) []interp.ListedOption {
	mode := currentEmulation(r)
	rows := make([]interp.ListedOption, 0, len(zshOptions))
	for _, o := range zshOptions {
		base := emulationDefault(o, mode)
		rows = append(rows, interp.ListedOption{
			Name: spellOption(o.base, !base),
			On:   o.get(r) != base,
		})
	}
	return rows
}

// moveOption is `set -o name` and `set +o name` reaching this namespace, and
// it decides without speaking: the substrate words the refusal, because the
// same one is worded three ways depending on whether a script, an invocation
// or an inherited value asked. That is the whole difference between this and
// setOption below, which is `setopt`'s own and does speak.
//
// The name is resolved exactly as `setopt` resolves it — case folded,
// underscores ignored, one `no` prefix negating, the twelve compat spellings
// included — because it is the same namespace and a shell with two answers
// for `set -o Err_Exit` and `setopt Err_Exit` would have two namespaces.
func moveOption(r *interp.Runner, name string, on bool) interp.OptionMove {
	o, inverted, ok := resolveOptionName(normalizeOption(name))
	if !ok {
		return interp.OptionNotFound
	}
	want := on != inverted
	if mover := invocationMover(r, o); mover != nil {
		// Asked first, ahead of both the fixed bargain and the entry's own
		// set. A name with one of these has been measured on the command
		// line that started the shell and answers there for itself — which
		// is the whole point of the hook, since four of the five names that
		// carry one are **refused** to a running script and granted at an
		// invocation. See Semantics.ImmovableOptionsSetAtInvocation.
		return moved(mover(r, want) == 0, o)
	}
	if o.immovable != nil && o.immovable(r) {
		return moved(o.get(r) == want, o)
	}
	if o.set != nil {
		return moved(o.set(r, want) == 0, o)
	}
	// Fixed: granted where it is already where it is being asked to be, and
	// refused otherwise — the same bargain setOption strikes, with the
	// sentence left to the caller.
	return moved(o.get(r) == want, o)
}

// moved turns one entry's answer into the substrate's, which is where the
// contract at the top of moveOption is kept: an entry that has already
// complained says so, and every other refusal is left for the substrate to
// word.
func moved(ok bool, o zshOption) interp.OptionMove {
	switch {
	case ok:
		return interp.OptionMoved
	case o.speaksItsOwnRefusal:
		return interp.OptionRefusedAndSaid
	}
	return interp.OptionRefused
}

// setOption moves one option by name, reporting what `setopt` would. Shared
// with `emulate`, whose `-o name` and `+o name` are the same request written
// on another builtin's command line.
func setOption(r *interp.Runner, name string, on bool) int {
	o, inverted, ok := resolveOptionName(normalizeOption(name))
	if !ok {
		r.Diagnosef("no such option: %s\n", name)
		return 1
	}
	want := on != inverted
	if mover := invocationMover(r, o); mover != nil {
		// The command line that started the shell, which is a route of its
		// own and is asked before either answer below. See moveOption.
		return mover(r, want)
	}
	if o.immovable != nil && o.immovable(r) {
		// Held still in this shell, so the fixed bargain below applies even
		// though the entry has a set — asked for where it already is, it is
		// granted, and anything else is zsh's own sentence.
		if o.get(r) == want {
			return 0
		}
		r.Diagnosef("can't change option: %s\n", name)
		return 1
	}
	if o.set != nil {
		return o.set(r, want)
	}
	if o.get(r) == want {
		// Already where it was asked to be: granted, the same bargain the
		// substrate's own option table strikes.
		return 0
	}
	r.Diagnosef("can't change option: %s\n", name)
	return 1
}

// invocationMover is the applier a fixed name has for the command line that
// started the shell, and nil everywhere else — for a name without one, for a
// dialect whose axis says this shell has no such route, and for any request
// that did not come from an invocation.
//
// Both option builtins consult it rather than only `set -o`, because the
// front end reaches a `-o name` operand through the table and a `setopt` the
// invocation never runs cannot reach it at all: the flag is the runner's and
// is set for exactly the span of one invocation option.
func invocationMover(r *interp.Runner, o zshOption) func(*interp.Runner, bool) int {
	if o.atInvocation == nil || !r.AtInvocation() {
		return nil
	}
	if r.Semantics.ImmovableOptionsSetAtInvocation != interp.Yes {
		return nil
	}
	return o.atInvocation
}

// setoptBuiltin builds either half; they differ in the direction a bare base
// name means and in what an empty command lists.
func setoptBuiltin(setting bool) interp.Builtin {
	return func(r *interp.Runner, _ context.Context, args []string) int {
		if len(args) == 0 {
			listZshOptions(r, setting)
			return 0
		}
		// A lone `-`, eaten in this dialect. It is the only option *word*
		// this builtin has — every other argument is an option **name** —
		// so it is read here rather than in a scan: `setopt - -x` is one
		// complaint about `-x` in the reference where this made two, having
		// looked the dash up as an option name of its own (#5040).
		//
		// Only the first word, which is what "ends the options" means: past
		// it every word is a name however it is spelled, and a second `-`
		// would be a name too. See interp.Runner.ReadALoneDash.
		if args[0] == "-" {
			switch r.ReadALoneDash() {
			case interp.LoneDashUnanswered:
				return 2
			case interp.LoneDashEndsTheOptions:
				args = args[1:]
				if len(args) == 0 {
					// **And it does not become the bare command.** That was
					// the guess, and it is wrong: measured, `setopt` alone
					// lists the options and `setopt -` is silent at 0, as is
					// `unsetopt -`. Eating a word does not put the builtin
					// back in the state of never having been given one.
					return 0
				}
			}
		}
		status := 0
		for _, arg := range args {
			if code := setOption(r, arg, setting); code != 0 {
				status = code
			}
		}
		return status
	}
}

// listZshOptions is the bare command. Every option has one printed spelling —
// the one that is off under [emulationDefault] — and `setopt` prints the spellings
// that are on where `unsetopt` prints the ones that are off. The table is
// already in the measured order, which is by canonical name, and that order
// is the *canonical* name's rather than the printed spelling's: a baseline
// that moves changes which of `aliasfuncdef` and `noaliasfuncdef` is written
// and never where the row stands.
func listZshOptions(r *interp.Runner, setting bool) {
	if kshOptionPrintOn(r) {
		// The long shape, which is `set -o`'s and is the same rows: the
		// direction a bare name means is what `setting` carries, and this
		// form has no direction, so both builtins write the whole table
		// here. See the kshoptionprint entry for the measurement.
		for _, row := range listedOptions(r) {
			state := "off"
			if row.On {
				state = "on"
			}
			_, _ = fmt.Fprintf(r.Out(), "%-*s%s\n", optionListingWidth, row.Name, state)
		}
		return
	}
	mode := currentEmulation(r)
	for _, o := range zshOptions {
		base := emulationDefault(o, mode)
		if o.get(r) != base == setting {
			_, _ = fmt.Fprintf(r.Out(), "%s\n", spellOption(o.base, !base))
		}
	}
}

// kshOptionPrintIndex is where `kshoptionprint` sits in the table, resolved
// once — the arrangement localOptionsIndex uses, and for the same reason: a
// name this package holds as a constant is looked up at build time rather
// than on every listing.
var kshOptionPrintIndex = zshOptionIndex["kshoptionprint"]

func kshOptionPrintOn(r *interp.Runner) bool { return zshOptions[kshOptionPrintIndex].get(r) }

// spellOption writes the name in the direction asked for: the base for the
// state a listing calls on, `no` and the base for the other.
func spellOption(base string, on bool) string {
	if on {
		return base
	}
	return "no" + base
}

// editingOption is `vi` and `emacs`: the two option names that are also the
// two ways to choose a keymap.
//
// **Turning one of these on selects a keymap, and that is the whole of what
// this adds to setOptBacked.** In zsh the option and `bindkey` write the same
// piece of state from two directions, measured on zsh 5.9.2 by reading
// `bindkey -lL main` back after each:
//
//	setopt vi                 -> bindkey -A viins main
//	set -o vi                 -> bindkey -A viins main
//	zsh -o vi                 -> bindkey -A viins main
//	setopt emacs              -> bindkey -A emacs main
//	bindkey -v                -> bindkey -A viins main
//
// Without this the option moved the substrate's editing mode and nothing
// else, so `setopt vi` reported itself on — `[[ -o vi ]]` was true — while
// the editor went on reading the emacs keymap and the Escape a person pressed
// was typed into the line. An option that reports itself on and does nothing
// is worse than one this shell does not have, because nothing says so (#3140).
//
// **Only turning one *on* moves the keymap**, which is measured rather than
// assumed and is the half that is easy to get wrong: `setopt vi; unsetopt vi`
// leaves `main` aliased to `viins` in zsh, and `bindkey -v; set +o vi` leaves
// it there too. Turning the option off is not a request to go back.
//
// The keymap name is spelled here and not in the substrate for the reason
// interp.EditingMode gives: the core holds *which* mode, and the two dialects
// with a line editor spell it — `vi-insert` in one and `viins` in the other.
func editingOption(base, keymap string) zshOption {
	read := interp.NewOptionReader(base)
	return zshOption{
		base: base, def: false,
		get: func(r *interp.Runner) bool { return read.Read(r) },
		set: func(r *interp.Runner, on bool) int {
			code := r.ApplyNamedOption(base, on)
			if code == 0 && on {
				selectKeymap(r, keymap)
			}
			return code
		},
	}
}

// shLetterOptions are the `set` option letters this shell reads when
// `sh_option_letters` is on — the set it borrows from sh and ksh, which is
// the smaller of the two and is not a relabelling of the other.
//
// Measured 2026-09-26 on zsh 5.9.2 (aarch64-apple-darwin25.4.0) a letter at a
// time, in **both** routes and against the mode's own baseline: `zsh
// [--emulate sh] -L script` for the invocation and `zsh -c '[emulate sh;]
// set -L; setopt'` for the builtin, with the listing taken against the same
// shell with no letter. The two routes agree on every row, which is what says
// the table belongs to the letter reader rather than to the front end.
//
// Only the rows where the two sets disagree are written here; everything else
// falls through to the letters the panel shares, exactly as it does under
// this shell's own table. Three letters move and the rest of the difference
// is an absence:
//
//	letter   this shell's set   sh's set
//	-f       norcs              noglob
//	-T       cdablevars         trapsasync
//	-X       (taken, inert)     markdirs
//	-d -g -h -k -w -y           bad option
//	-B -D -E -F -G -H -I -J     bad option
//	-K -L -M -N -O -P -Q -R     bad option
//	-S -U -V -W -Y -Z -0…-9     bad option
//
// `-i`, `-l`, `-p`, `-r` and `-s` are here because they behave the same in
// both sets and the *other* table names them: a letter this map leaves out is
// read by the shared table, which has none of those five, so leaving them out
// would refuse letters the reference takes. `-s` is the one that is taken and
// moves nothing, in both sets — measured, `set -- c a b; set -s` leaves the
// parameters alone under `emulate sh` as it does under zsh.
var shLetterOptions = map[rune]string{
	// `-b` is notify in sh's set, where this shell's own leaves the letter
	// out: measured 2026-10-02, `emulate sh; set +b; [[ -o notify ]]` is
	// off and `$-` loses its `b`, where `set +b` under zsh's letters is
	// `bad option: -b` (#5336).
	'b': "notify",
	'f': "noglob",
	'i': "interactive",
	'l': "login",
	'p': "privileged",
	'r': "restricted",
	's': "",
	'T': "trapsasync",
	'X': "markdirs",
}

// shRefusedLetters are the three letters sh's set does not have that the
// shared reading would otherwise take.
//
// The rest of the absent letters need no entry: nothing outside this dialect
// has ever heard of `-g`, `-w` or `-Y`, so leaving them out of the map above
// already refuses them in the right words. These three are the ones the
// substrate answers for — `-H` outright, `-h` and `-E` through an axis this
// dialect has never had to answer because its own map reached them first —
// and an absence there is not a refusal. See
// interp.Runner.SetRefusedOptionLetters.
const shRefusedLetters = "hHE"

// The startup letters and the `f` letter's option under this shell's own set,
// which the preset carries and installOptionLetters puts back.
const (
	zshStartupLetters            = "569X"
	zshInteractiveStartupLetters = "569XZ"
	zshFLetterOption             = "norcs"
)

// installOptionLetters points the letter reader at one of the two sets.
//
// Both halves together, which is the whole point of their being a pair: a map
// swapped without its refusals would leave the three letters above reaching
// the shared reading, and refusals left behind from the other set would
// refuse letters this set has.
func installOptionLetters(r *interp.Runner, sh bool) {
	// And `$-`, which writes the letters of whichever set is in force. Under
	// sh's every letter comes from that set's own table: there are no
	// startup letters to carry — zsh's `569X` name options sh's set has no
	// letter for, or names another — the noglob letter is `f`, and `f` no
	// longer means norcs. Measured 2026-10-02 on zsh 5.9.2: `emulate sh;
	// print $-` is `b`, `setopt listtypes autolist` adds nothing to it, `set
	// -o markdirs` makes it `Xb`, and `zsh --emulate sh -fc 'print $-'` —
	// the `-f` read as noglob — is `f` (#5336).
	startup, interactive := zshStartupLetters, zshInteractiveStartupLetters
	noglobF, fLetter := interp.No, zshFLetterOption
	if sh {
		startup, interactive, noglobF, fLetter = "", "", interp.Yes, ""
	}
	if r.Semantics != nil {
		// Nil while the dialect is still being applied, where the preset
		// already holds this shell's own answers.
		setAxis(r, func(s *interp.Semantics) *string { return &s.DefaultOptionLetters }, startup)
		setAxis(r, func(s *interp.Semantics) *string { return &s.InteractiveOptionLetters }, interactive)
		setAxis(r, func(s *interp.Semantics) *interp.Answer { return &s.NoglobLetterIsF }, noglobF)
		setAxis(r, func(s *interp.Semantics) *string { return &s.SetFLetterOption }, fLetter)
	}
	if sh {
		r.SetOptionLetterNames(shLetterOptions)
		r.SetRefusedOptionLetters(shRefusedLetters)
		return
	}
	r.SetOptionLetterNames(setLetterOptions)
	r.SetRefusedOptionLetters("")
}

// shOptionLettersOption is `sh_option_letters`, which is the one name in this
// table that changes what a *letter* means rather than what an option does.
//
// It was `recorded` until #4518, and the cost was on the invocation rather
// than on `setopt`: `zsh --emulate sh -f` reads `-f` with this shell's
// meaning and suppresses its startup files where the reference reads sh's and
// turns globbing off. The emulation had already turned the option on in both
// shells — that is the control the issue was measured against — so what was
// missing was a reader and not a state.
//
// Store-backed rather than switch-backed on a state of its own, for
// `checkrunningjobs`' reason: the state has nowhere better to live, and the
// pair of tables it installs cannot be read back as a bit without asking
// which map is installed. The store is what `[[ -o ]]`, `$options` and the
// listings already read, so the report side is unchanged.
//
// **Not `recorded`, which is what makes an emulation reach it.** A recorded
// name is reset by rewriting the store wholesale, and only a name with a
// `set` of its own is put back through it — so an `emulate sh` would have
// moved the state and left the letters where they were. That is the same
// distinction storeBacked draws for every other name in this state, and here
// it is load-bearing rather than tidy.
func shOptionLettersOption() zshOption {
	o := storeBacked("shoptionletters", false)
	store := o.set
	o.set = func(r *interp.Runner, on bool) int {
		code := store(r, on)
		installOptionLetters(r, on)
		return code
	}
	o.installs = true
	return o
}

// shGlobOn and kshGlobOn read the two option states back off the grammar.
//
// Each has a field of its own that carries it whatever the other is doing —
// the `case` pattern list for the first and the narrowed bare-group reading
// for the second — which is what makes the pair recoverable: a script that
// turns the second one on inside an emulation that has already turned the
// first one on must still be able to read both back.
func shGlobOn(r *interp.Runner) bool { return !r.CasePatternListReadAsOneWord() }

func kshGlobOn(r *interp.Runner) bool { return r.BarePatternGroupsOpenInsideAWord() }

// shortLoopsOn reads `shortloops` back off the grammar, the way the two glob
// names above are read off theirs: the option is what places the reading and
// the reading is where the state lives.
//
// It reads one of the two readings the name writes. They are written together
// and can only be moved together through this name, so either one answers;
// this is the one that was here first.
func shortLoopsOn(r *interp.Runner) bool {
	return !r.SubstitutionBodyRefusesAnUnfinishedCondition()
}

// setBraceGrammar writes the two readings a bare brace has, given the two
// option states that reach them.
//
// The composition is the measurement and is stated once here rather than in
// each option's setter: `ignorebraces` takes **both** readings away and
// `ignoreclosebraces` takes the closing one, so the closing reading is off
// when either name is on and the opening one follows the first name alone.
// Measured on `/opt/homebrew/bin/zsh` — `zsh 5.9.2
// (aarch64-apple-darwin25.4.0)` — `-f` over a script file under `set -n`,
// 2026-09-28, the names moved on the line after `emulate zsh`:
//
//	                          neither  IB       ICB      both
//	{ echo A }                parses   refused  refused  refused
//	{ echo A}                 parses   refused  refused  refused
//	echo A}                   refused  parses   parses   parses
//	case x in x) echo o;; }   parses   refused  refused  refused
//	{print A; }               parses   refused  parses   refused
//	{print A}                 parses   parses   refused  parses
//	echo A\}                  parses   parses   parses   parses
//	x=a}                      parses   parses   parses   parses
//	echo {a,b}                parses   parses   parses   parses
//
// **Parsing is not the whole of the third row, and the part it hides is the
// third reading.** `echo A}` takes under both names and prints two different
// things: `A}` under `ignorebraces`, where the brace is an ordinary character
// in the middle of a word, and `A }` under `ignoreclosebraces`, where it still
// *ends* the word and is then an ordinary word of its own. So the closing name
// takes the reserved reading and leaves the lexing, which is a third field —
// syntax.Dialect.CloseBraceEndsAWord — and not a second state of the second.
// Measured the same way 2026-09-28, each line `eval`ed so the option is in
// force when the text is read:
//
//	                          neither  IB       ICB      both
//	print a}                  refused  a}       a }      a}
//	print a }                 refused  a }      a }      a }
//	print }a                  }a       }a       }a       }a
//	print a}b                 a}b      a}b      a}b      a}b
//
// The first row is the discriminator: a wiring that reads the lexing off the
// reserved flag prints `a}` under `ignoreclosebraces`, and with it loses every
// alias a `}` follows — `alias CLOSE='};'` in `$({ OPEN print bye; CLOSE})` is
// the reference's own D08cmdsubst asking exactly that (#5011).
//
// **The last two rows of the moving set are the discriminators, and they
// point opposite ways.** `{print A; }` is the *opening* reading alone, which
// `ICB` leaves standing; `{print A}` needs both readings at once, so it
// parses under `IB` — which takes both away and leaves three ordinary words —
// and is refused under `ICB`, which opens a group nothing then closes. A
// wiring that made the two names synonyms gets one of those two backwards
// whichever synonym it picks.
func setBraceGrammar(r *interp.Runner, ignoreBraces, ignoreCloseBraces bool) {
	// The closing reading is off when **either** name is on, written the way
	// De Morgan has it because the linter asks for that spelling. The lexical
	// reading under it follows the *opening* name alone: `ignoreclosebraces`
	// leaves it standing, which is the whole of `print a}` being `a }` there.
	r.SetBraceReservedWordReadings(!ignoreBraces, !ignoreBraces && !ignoreCloseBraces, !ignoreBraces)
	// And `{name}` in front of a redirection is an ordinary word under the
	// opening name, which `ignoreclosebraces` leaves alone: `setopt
	// ignorebraces` then `exec {w}<f` is `command not found: {w}`, and so is
	// the same under `emulate sh`, which sets the name. Measured 2026-10-15
	// on 5.9.2 (#6680).
	r.SetFdVariableRedirections(!ignoreBraces)
}

// braceExpansionIgnored reads `ignorebraces` back, which is the substrate's
// `braceexpand` inverted — the same derivation the option's own entry makes.
func braceExpansionIgnored(r *interp.Runner) bool {
	on, _ := r.NamedOption("braceexpand")
	return !on
}

// closeBracesIgnored reads `ignoreclosebraces` back **off the recorded
// store** rather than off the grammar it moves.
//
// Derived, it could not be read back at all: with both names on the two
// grammar fields are in exactly the state `ignorebraces` alone leaves them, so
// nothing in the dialect could say which of the two an `unsetopt ignorebraces`
// should leave behind. Measured, it leaves this one — `setopt ignorebraces
// ignoreclosebraces; unsetopt ignorebraces` refuses `{ echo A }` and takes
// `echo A}`, which is the closing reading still gone — and that row is the
// whole reason the state is kept beside the name.
func closeBracesIgnored(r *interp.Runner) bool {
	return recordedDeviates(r, "ignoreclosebraces")
}

// setBareGroupGrammar writes where a bare pattern group may open, given the
// two option states.
//
// The composition is the measurement and is stated once here rather than in
// each option's setter: `shglob` takes bare groups away wherever they stand,
// and `kshglob` gives them back **inside a word** and not where one begins.
// So the first name alone decides whether a group opens anywhere, and the
// second alone decides whether the narrowed reading is in force — with
// `shglob` off the narrowed one is never asked, which is why `kshglob` on its
// own changes nothing and is still readable back.
func setBareGroupGrammar(r *interp.Runner, shGlob, kshGlob bool) {
	r.SetBarePatternGroups(!shGlob, kshGlob)
	// And numeric ranges go with the groups, though not their grammar. See
	// interp.Runner.SetNumericRangesMatch.
	r.SetNumericRangesMatch(!shGlob)
	// And the one place the word rules do not ordinarily reach: a `=~`
	// operand's parentheses are the regular expression's in every dialect
	// that has the operator, and `shglob` takes them back off it so that the
	// two operands of `[[ ]]` split the same way. Measured in the same run —
	// `[[ a =~ (a) ]]` is refused wherever `[[ a == (a|b) ]]` is, and
	// `[[ abc =~ ^(a|x)bc$ ]]` wherever `[[ ab == a(b|c) ]]` is.
	r.SetRegexOperandParenthesisIsTheShellsOwn(shGlob)
	// And the one position where a parenthesis is neither a pattern group nor
	// a regular expression's: the flag group at the front of a **command
	// word's** subscript. It goes with the bare group and comes back with it,
	// and a subscript written inside a substitution keeps its own whatever
	// either name says — measured, `b[(r)y]=Q` is a parse error with `shglob`
	// alone and `${b[(r)y]}` still runs the search in that state.
	r.SetCommandWordSubscriptHasAFlagGroup(!shGlob || kshGlob)
}

// dollarZeroScope is what `$0` answers here, once `functionargzero` has been
// taken into account.
//
// **The option reaches every frame and not only a function's**, which is
// measured rather than read off its name. Measured 2026-09-28 against
// /opt/homebrew/bin/zsh — zsh 5.9.2 (aarch64-apple-darwin25.4.0), `go version
// -m`: *not a Go executable* — each row run with the option on, off, and left
// at its default:
//
//	f() { print $0 }                       f        → the script, off
//	function f { print $0 }                f        → the script, off
//	() { print $0 }                        (anon)   → the script, off
//	g(){ print $0 }; f(){ g }; f           g        → the script, off
//	f() { eval 'print $0' }; f             f        → the script, off
//	f() { ( print $0 ) }; f                f        → the script, off
//	. ./inc.sh                             ./inc.sh → the script, off
//	f() { . ./inc.sh }; f                  ./inc.sh → the script, off
//	print $0 at the top level              the script either way — the control
//
// The two sourcing rows are the ones that settle the noun: the option is
// spelled `function`argzero, and a rule keyed on that word would have left a
// sourced file naming itself. It does not.
//
// Every row with the option **on** agrees with the preset, and so does every
// row with it left alone, because it is on by default — which is why a grid
// that never turned it off showed nothing at all.
func dollarZeroScope(r *interp.Runner) (interp.DollarZeroScope, bool) {
	if o, inverted, ok := resolveOptionName("functionargzero"); ok && o.get(r) == inverted {
		return interp.DollarZeroIsTheShellsOwnName, true
	}
	return 0, false
}

// aliasFuncDefOn and setAliasFuncDef move the grammar field ALIAS_FUNC_DEF
// names: on is the expanding answer, off is this dialect's own refusal.
func aliasFuncDefOn(r *interp.Runner) bool {
	return r.Dialect != nil && r.Dialect.AliasAtAFunctionName == syntax.AliasExpandsAtAFunctionName
}

func setAliasFuncDef(r *interp.Runner, on bool) {
	if r.Dialect == nil {
		// The guard setPosixAliases keeps, for its reason: unreachable from a
		// test in this package, since internal/dialecttest refuses a runner
		// built without a Dialect.
		return
	}
	want := syntax.AliasRefusesAFunctionName
	if on {
		want = syntax.AliasExpandsAtAFunctionName
	}
	if r.Dialect.AliasAtAFunctionName == want {
		return
	}
	d := *r.Dialect
	d.AliasAtAFunctionName = want
	r.Dialect = &d
	r.MarkOptionsMoved()
}

// posixAliasesOn and setPosixAliases move the grammar flag the option names.
//
// Inverted, because the option says what may **not** happen: `posixaliases`
// on is AliasesExpandReservedWords off. A runner with no dialect of its own
// parses with the core and has nothing to move, which is the same guard
// emulateGrammar keeps and for the same reason.
func posixAliasesOn(r *interp.Runner) bool {
	return r.Dialect != nil && !r.Dialect.AliasesExpandReservedWords
}

func setPosixAliases(r *interp.Runner, on bool) {
	if r.Dialect == nil {
		// The guard emulateGrammar keeps, for its reason. It is not
		// reachable from a test in this package — internal/dialecttest
		// refuses a runner built without a Dialect, and has no escape for
		// one — so a mutant removing it survives by construction rather than
		// for want of a row.
		return
	}
	if r.Dialect.AliasesExpandReservedWords == !on {
		return
	}
	d := *r.Dialect
	d.AliasesExpandReservedWords = !on
	r.Dialect = &d
	r.MarkOptionsMoved()
}
