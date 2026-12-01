// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/blairham/sh/dialect/zsh/modules/files"
	"github.com/blairham/sh/dialect/zsh/modules/mathfunc"
	"github.com/blairham/sh/interp"
)

// `zmodload` loads one of this shell's binary modules.
//
// Measured 2026-09-06 against zsh 5.9.2, with a scratch HOME and no startup
// files. It was `command not found: zmodload`, which is the wrong answer for
// a reason worth stating: a real rc file's first line about modules is
//
//	zmodload zsh/zutil || { print -P "…required, aborting"; return 1; }
//
// and "no such command" is not what a script asking that can act on.
//
// **This shell cannot load a compiled module and never will**, so the
// interesting question is not how to load one but what to say about one. The
// answer here is *per module*, and it is mechanical rather than a claim:
// every zsh module is a set of named **features** — `+b:zparseopts` is a
// builtin, `+p:functions` a parameter — and a module loads here exactly when
// this shell already has every feature that module names. Nothing is
// simulated and nothing is stubbed: the features are the ones this shell
// implements anyway, under their own names, and `zmodload` only reports
// whether they are all there.
//
// That is what keeps it from becoming a silent success, which is the failure
// this builtin is most able to cause. A script told that `zsh/zutil` loaded
// and then calling `zparseopts` fails several hundred lines later, in a
// function whose caller has gone, with a message about a command nobody
// wrote. Refusing at the `zmodload` line instead names the module *and* the
// features that are missing, which is the same line a person would have to
// find anyway.
//
// **A missing feature holds a module shut when nothing would tell a script it
// was missing.** That is the rule, and it is a refinement of the one this
// file was written with (#1058, #1146). The first version said the kind
// decided it — a builtin never held, a parameter always did — and the
// reasoning was right while the wording was not, because what it was reaching
// for was never *presence*. It was **legibility**.
//
// A missing *builtin* fails loudly, by name, at its own call site:
// `command not found: zregexparse`, on the line that wrote it. Nothing is
// silently wrong in between, so the module refusing as well buys a script
// nothing and costs it everything — `zmodload zsh/zutil || return 1` is the
// first line of a real plugin manager, and holding it shut over a builtin
// that file never calls stops the file for a feature it does not use. Counted
// on this machine: `zi.zsh` names `zparseopts` and `zformat` five times
// between them and `zregexparse` not once.
//
// **Unless the caller named it** (#1634). That sentence is about a module
// whose feature list is the shell's *inference* of what a script wants; a
// `-F` operand is the script saying which feature it wants, and the only
// honest answer to that is whether it can have it. See zmodloadNamed.
//
// A missing *parameter* had no such call site, and that was the whole of the
// difference: `${#functions}` on a shell without `$functions` is `0` at status
// 0, a plausible answer to a different question, reaching the caller as data
// rather than as a diagnostic. So a module short of one refused.
//
// **A parameter can have a call site too**, and now does — see
// [interp.Runner.SetAbsentParameter]. A parameter this shell has not got is
// registered as absent rather than left undefined, and reading it is
// `jobstates: parameter not implemented yet` at the expansion that asked,
// with the command not run. That is the same three things `command not found`
// does, so the same answer follows: the module loads, and the script finds out
// at the line that depends on it.
//
// Which leaves the rule as one sentence about what a script is told rather
// than two about kinds of feature: **a module loads when everything it names
// is either implemented or refuses by name on access, and nothing it names
// may read as empty when it is absent.** Applied to `zsh/parameter`, fifteen
// of the thirty-three are implemented, seven are empty and right to be,
// eleven refuse — and the module loads. The split moves as parameters land
// and the verdict does not, which is the point of stating the rule this way:
// the gate opened when every absent name gained a call site (#1152) rather
// than when the last one was implemented. Applied to `zsh/zutil` it is the answer that
// file already gave.
//
// **A math function has a registry too**, and now does — see
// [interp.Runner.KnownMathFunction]. It holds, the way a parameter that cannot
// refuse holds, and it is *asked* rather than assumed missing, which is the
// difference #1618 made: `zsh/mathfunc` is forty-seven math functions and
// nothing else, so a rule that counted every one of them as absent could never
// have let the module load however much of it was implemented.
//
// The one kind left is a condition, which has neither a registry to ask nor a
// call site to refuse at, so it still holds unconditionally: a module counted
// as loaded on the strength of a feature nobody can find is the silent success
// this builtin exists to avoid.
//
// It also means the gate opens by itself. The day a module's parameters
// exist, `zmodload` starts succeeding for it with no change here — because
// the table says what the module *is*, and the shell answers whether it has
// it.
//
// The feature lists are measured, one module at a time, with
// `zmodload -lF <module>` after loading it in a real zsh. They are the
// module's contents, not this shell's opinion of them.
//
// **`-F` asks the same question of a subset** (#1619). A caller writing
// `zmodload -F zsh/complete b:compadd` has named the one feature of six it
// wants, so the other five have no bearing on the answer — and the verdict
// moves with the question, which is what makes the letter worth having here
// rather than an unimplementable one. Which features a module is left showing
// is state, kept beside the loaded set and reported by `-lF`; zmodloadSelect
// is the whole of the rule and zmodloadFeatureStore the whole of the state.
//
// **And it moves in both directions** (#1634): a feature the caller named is
// judged even when it is a builtin, so `zmodload zsh/zutil` is 0 and
// `zmodload -F zsh/zutil b:zregexparse` is not. zmodloadNamed carries the
// argument.

// zmodloadStore is the set of modules a script has loaded, kept as an
// indexed array under a name no script can reach — the way `zstyle` and
// `emulate` keep theirs, which is also what gives a subshell its own copy.
const zmodloadStore = zshEngineStorePrefix + "zmodload"

// zshEngineStorePrefix is what every one of this dialect's stores is named
// under, and the whole of what keeps them out of a listing: see
// interp.Runner.SetEngineOwnedPrefix, called from Apply. A leading `.` is not
// an identifier, so no script can write a name under it and no script's name
// can land under it by accident (#5014).
const zshEngineStorePrefix = ".zsh."

// zmodloadAlwaysLoaded is the module a fresh shell already has **whether or
// not it has an editor**, which is the part of the answer that does not move.
//
// Measured: `zsh -f -c zmodload` writes exactly `zsh/main`, `zmodload -L`
// writes `zmodload zsh/main`, and `zmodload -e zsh/main` is 0 while the same
// question about `zsh/complete` or `zsh/zle` is 1. That last clause is a
// measurement of a `-c` shell and reads as one: at a real prompt both of
// those are 0, because the editor starts and brings them — see
// zmodloadEditorLoads, where the pty rows are. It names no features —
// `zmodload -lF zsh/main` on a loaded one is `module 'zsh/main' does not
// support features` — so the rule below loads it vacuously, which is the
// same answer arrived at rather than a special case.
const zmodloadAlwaysLoaded = "zsh/main"

// zmodloadFeatures is what each module provides, measured with
// `zmodload -lF` in zsh 5.9.2 after loading the module.
//
// Only the modules this shell has any part of, or that a real rc file asks
// for, are listed. A module absent from the table is refused the same way as
// one whose features are missing — see zmodloadLoad — because the answer a
// script can act on is the same either way: this shell will not provide it.
//
// The prefix is the kind zsh's own listing writes: `b` a builtin, `p` a
// parameter, `c` a condition, `f` a math function. Measured — `zmodload -lF
// zsh/system` writes `+f:systell`, and `systell` is called from arithmetic
// rather than as a command, so `f` is the math functions and there is no
// separate letter for them.
//
// **A module absent on purpose is in declined.go**, which is the distinction
// this table cannot make on its own: a name that is not here is refused, and
// nothing says whether that is because nobody has written it yet or because
// somebody measured it and decided not to. `zsh/pcre` is the second kind
// (#4737) — Go's regular expressions are RE2, which cannot express the
// backreferences and lookaround the module's own suite uses — and the ledger
// there carries the measurement, the cost and what would change the answer.
// declined_test.go holds the two tables apart, so an entry that lands here
// for a declined module fails rather than quietly overruling the decision.
//
// **`zsh/zpty` was deliberately kept out of this table until the builtin
// existed**, and the reason is worth keeping now that it is in. Its one
// feature is a builtin, and a missing builtin never holds a module shut — see
// zmodloadHolds — so an entry alone would have made `zmodload zsh/zpty`
// answer 0 while `zpty` itself was `command not found`. Both real callers on
// this machine are written `zmodload zsh/zpty 2>/dev/null || return`, so that
// 0 is exactly the answer that walks them past their own guard and into a
// call that cannot work. #3748 landed the builtin and the entry in one
// change, which is the same rule the sandbox ledger states for a gate: the
// entry lands *with* the feature, never in front of it.
var zmodloadFeatures = map[string][]string{
	zmodloadAlwaysLoaded: nil,
	"zsh/zutil":          {"b:zformat", "b:zparseopts", "b:zregexparse", "b:zstyle"},
	"zsh/zle":            {"b:bindkey", "b:vared", "b:zle"},
	// Both of `zsh/sched`'s features are here, which makes it the second
	// module after `zsh/datetime` that loads because everything it names is
	// implemented rather than because a rule forgave it. See sched.go.
	"zsh/sched": {"b:sched", "p:zsh_scheduled_events"},
	"zsh/complete": {
		"b:compadd", "b:compset",
		"c:after", "c:between", "c:prefix", "c:suffix",
	},
	"zsh/computil": {
		"b:comparguments", "b:compdescribe", "b:compfiles", "b:compgroups",
		"b:compquote", "b:comptags", "b:comptry", "b:compvalues",
	},
	// All four implemented, which is the only module here that can say so:
	// three clock reads and a formatter, none of which needs a seam this
	// shell has not got. See datetime.go.
	"zsh/datetime": {"b:strftime", "p:EPOCHSECONDS", "p:EPOCHREALTIME", "p:epochtime"},
	"zsh/terminfo": {"b:echoti", "p:terminfo"},
	"zsh/termcap":  {"b:echotc", "p:termcap"},
	// One parameter and nothing else, and the whole of the module. See
	// langinfo.go, where the one key answered under every locale and the
	// fifty-four answered only in the C locale are separated out.
	"zsh/langinfo": {"p:langinfo"},
	// No features at all — `zmodload -lF zsh/nearcolor` lists nothing — and
	// the whole of the module is what loading it does: a hex triplet is
	// written as the nearest palette color from then on. See
	// interp.NearestPaletteColor and nearColorsLoaded.
	"zsh/nearcolor": {},
	// The pair whose **reference** loads the module — see watchpair.go, and
	// loadWatchModuleOnAReference for the grid that says it is a reference
	// and not a write.
	//
	// The reference names a third feature this shell has not: measured
	// 2026-09-28, `zmodload zsh/watch; zmodload -lF zsh/watch` there is
	// `+b:log`, `+p:WATCH`, `+p:watch`. `log` is the builtin that writes the
	// watch report, and there is no login watch here for it to report — so
	// it is left out rather than listed and refused, which is what a `b:`
	// feature this shell does not hold would make the whole load do. The
	// same run says the **auto**-load brings only the parameters anyway:
	// after `watch=(a b)` the listing is `-b:log`, `+p:WATCH`, `+p:watch`.
	"zsh/watch": {"p:WATCH", "p:watch"},
	// Two parameters over the tables `zle` and `bindkey` already keep. See
	// zleparameter.go, and #1618 for the plugin that would not load at all
	// while this module refused.
	"zsh/zleparameter": {"p:keymaps", "p:widgets"},
	// Forty-seven math functions and not one builtin or parameter, which
	// makes it the module the math-function kind of feature was measured
	// for. All forty-seven are implemented; see dialect/zsh/modules/mathfunc.
	"zsh/mathfunc": {
		"f:abs", "f:acos", "f:acosh", "f:asin", "f:asinh", "f:atan",
		"f:atanh", "f:cbrt", "f:ceil", "f:copysign", "f:cos", "f:cosh",
		"f:erf", "f:erfc", "f:exp", "f:expm1", "f:fabs", "f:float",
		"f:floor", "f:fmod", "f:gamma", "f:hypot", "f:ilogb", "f:int",
		"f:j0", "f:j1", "f:jn", "f:ldexp", "f:lgamma", "f:log", "f:log10",
		"f:log1p", "f:log2", "f:logb", "f:nextafter", "f:rand48", "f:rint",
		"f:scalb", "f:signgam", "f:sin", "f:sinh", "f:sqrt", "f:tan",
		"f:tanh", "f:y0", "f:y1", "f:yn",
	},
	// All nine implemented since #1749, which makes it the third module here
	// that loads because everything it names is present rather than because
	// a rule forgave a missing builtin. See systemio.go, systemlock.go and
	// systemseek.go.
	"zsh/system": {
		"b:syserror", "b:sysopen", "b:sysread", "b:sysseek", "b:syswrite",
		"b:zsystem", "f:systell", "p:errnos", "p:sysparams",
	},
	// One builtin and the whole of the module: a wait on descriptors, which
	// is what a prompt theme's worker sleeps on. See zselect.go.
	"zsh/zselect": {"b:zselect"},
	// No features at all, measured: `zmodload -lF zsh/complist` on a loaded
	// one writes nothing at status 0, where the same question about
	// `zsh/main` is a refusal. So this entry is not zsh/main's and must not
	// read as it — see zmodloadFeatureless. What the module actually leaves
	// behind is two keymaps, and complist.go is the whole of what this shell
	// does and does not claim of it.
	moduleComplist: nil,
	// One builtin under two names, and the second name is the reason this
	// module is written `-F` by everything that uses it. See statmodule.go:
	// `zstat` is implemented and `stat` is deliberately not, because a shell
	// that registered `stat` would shadow /usr/bin/stat for every script it
	// ran.
	"zsh/stat": {"b:stat", "b:zstat"},
	// Three builtins: `ulimit`, which this shell had already, and `limit`
	// and `unlimit`, which are the same limits addressed by word rather
	// than by letter. Measured 2026-09-26, `zmodload -lF zsh/rlimits` is
	// `+b:limit`, `+b:ulimit` and `+b:unlimit`. See rlimits.go (#4736).
	"zsh/rlimits": {"b:limit", "b:ulimit", "b:unlimit"},
	// One builtin and the whole of the module: a `local` whose binding the
	// functions the declaring call invokes read straight past. Measured
	// 2026-09-26, `zmodload -lF zsh/param/private` on a loaded one is
	// `+b:private` and nothing else.
	//
	// The entry lands *with* the builtin and the visibility rule behind it,
	// which is this table's rule and matters here for the reason it matters
	// for a condition: a `private` that declared an ordinary local would
	// load the module, answer 0, and leave every callee reading a name the
	// script had gone out of its way to keep from it. See zsh.go, where the
	// word is registered, and interp/privatescope.go for the rule (#4738).
	//
	// The reference reaches the word without this line at all — it autoloads
	// the module off the first `private` — so `zmodload zsh/param/private`
	// there is a script being explicit rather than a script switching
	// something on. Here it is the ordinary question this table answers:
	// every feature the module names is present, so it loads.
	"zsh/param/private": {"b:private"},
	// One infix condition and nothing else: `[[ subject -regex-match
	// expression ]]`, a POSIX extended regular expression rather than a
	// PCRE. Measured 2026-09-26 on zsh 5.9.2, `zmodload -lF zsh/regex` is
	// `+C:regex-match` and nothing else — the capital letter being what
	// separates an infix condition from a completion one.
	//
	// The entry lands *with* the condition, which is the rule this table is
	// written by and matters most for a feature of this kind: a condition
	// has no call site to refuse at, so `[[ x -regex-match y ]]` on a shell
	// without it is not `command not found` but a test that quietly answers
	// something. See interp.Semantics.RegexMatchCondition, where the eleven
	// rows against `=~` are (#4739).
	"zsh/regex": {"C:regex-match"},
	// One builtin, and a Unix-domain socket is the whole of it. See
	// socketmodule.go.
	"zsh/net/socket": {"b:zsocket"},
	// One builtin, and a command on a pseudo-terminal of its own is the
	// whole of it. Measured — `zmodload -lF zsh/zpty` is `+b:zpty` and
	// nothing else. See zpty.go, and note that on a platform with no
	// pseudo-terminal the builtin is not registered and this module refuses
	// with it.
	"zsh/zpty": {"b:zpty"},
	// One parameter and the whole of the module: the filesystem read and
	// written as an association. Measured — `zmodload -lF zsh/mapfile` is
	// `+p:mapfile` and nothing else. See mapfile.go, where the gates are,
	// and note that this is the one module whose every route into the
	// filesystem arrives through *expansion* rather than through a command.
	"zsh/mapfile": {"p:mapfile"},
	// Nine file operations under eighteen names: the plain spellings and the
	// `zf_` ones, which are the same commands. The `zf_` half is implemented
	// and the plain half is not, for the reason `zsh/stat` gives — see
	// dialect/zsh/modules/files/files.go, where the split is argued rather than assumed.
	"zsh/files": {
		"b:chgrp", "b:chmod", "b:chown", "b:ln", "b:mkdir", "b:mv", "b:rm",
		"b:rmdir", "b:sync",
		"b:zf_chgrp", "b:zf_chmod", "b:zf_chown", "b:zf_ln", "b:zf_mkdir",
		"b:zf_mv", "b:zf_rm", "b:zf_rmdir", "b:zf_sync",
	},
	// The largest of them, and the one a plugin manager leans on hardest:
	// 33 parameters and not one builtin. Measured 2026-09-07 as
	// `zmodload -lF zsh/parameter` against zsh 5.9.2, and held name for name
	// by TestTheThreeRostersAccountForTheModuleExactlyOnce.
	"zsh/parameter": {
		"p:aliases", "p:builtins", "p:commands", "p:dirstack",
		"p:dis_aliases", "p:dis_builtins", "p:dis_functions",
		"p:dis_functions_source", "p:dis_galiases", "p:dis_patchars",
		"p:dis_reswords", "p:dis_saliases", "p:funcfiletrace",
		"p:funcsourcetrace", "p:funcstack", "p:functions",
		"p:functions_source", "p:functrace", "p:galiases", "p:history",
		"p:historywords", "p:jobdirs", "p:jobstates", "p:jobtexts",
		"p:modules", "p:nameddirs", "p:options", "p:parameters",
		"p:patchars", "p:reswords", "p:saliases", "p:userdirs",
		"p:usergroups",
	},
}

// zmodloadFeatureless is the modules that do not support features at all, as
// distinct from the ones that support them and name none.
//
// Measured, and the difference is a status: `zmodload -lF zsh/main` is
// “module `zsh/main' does not support features“ at 1, where the same command
// about a loaded `zsh/complist` writes nothing at 0. Both have an empty entry
// in the table above, so the emptiness cannot tell them apart and this says
// which is which. It was one case while `zsh/main` was the only module that
// had ever reached it (#2090).
var zmodloadFeatureless = map[string]bool{
	zmodloadAlwaysLoaded: true,
}

// zmodloadHasFeature reports whether this shell already provides one feature.
//
// A builtin, a parameter and a math function are asked of the runner, so the
// answer moves when the shell does rather than when somebody remembers to edit
// a list. A condition has no registry to ask, so it counts as missing: a
// module counted as loaded on the strength of a feature nobody can find is the
// silent success this builtin exists to avoid.
func zmodloadHasFeature(r *interp.Runner, feature string) bool {
	kind, name, ok := strings.Cut(feature, ":")
	if !ok {
		return false
	}
	switch kind {
	case "b":
		return r.KnownBuiltin(name)
	case "p":
		// A withdrawn parameter is still one this shell has: the selection
		// took it out of the tables and kept what was in them, so `+p:name`
		// can put it back. The same split the builtin arm makes, where
		// KnownBuiltin goes on saying yes for a name that is not currently
		// in the lookup (#1841).
		//
		// The third arm is `dirstack`, and it is the one kind of provided
		// parameter the runner cannot recognize on its own: it is an
		// ordinary array that the shell itself maintains — see
		// dialect/zsh/prelude.go — so nothing about the name's storage tells
		// it apart from an array a script wrote. Semantics.PushedDirectories-
		// Parameter is the dialect saying which name that is, which keeps
		// this the runner's own answer rather than a second roster beside
		// the one above. Without it, `zmodload zsh/parameter` refused with
		// `dirstack is not implemented yet` the moment the parameter started
		// working, which is the gate reading "unregistered" as "missing"
		// (#4592).
		//
		// The fourth arm is a parameter whose module has not been loaded
		// yet, which is the one kind that is genuinely not registered and
		// is still not missing: `$langinfo` does not exist until `zmodload
		// zsh/langinfo`, and the `zmodload` that would bring it is exactly
		// the command this test is about to answer. Without it the gate
		// closed on the module that opens it — `langinfo is not implemented
		// yet` from the load itself. See gatedparameters.go (#4922).
		//
		// The fifth is a parameter the **shell itself maintains**, which
		// nothing above recognizes: it is not a producer, it has not been
		// withdrawn, and its module is not gated — `$WATCH` and `$watch` are
		// the two, and they are `zsh/watch`'s own features. Without it
		// `zmodload zsh/watch` refused with `WATCH and watch are not
		// implemented yet`, which is the gate reading "has not arrived" as
		// "is not here" — the same shape the fourth arm was added for.
		//
		// The **mark** and not the deferral, and that is measured rather
		// than tidier: the first load refers to the module's parameters, so
		// a deferral test says yes once and no afterwards, and a second
		// `zmodload zsh/watch` is a silent 0 in the reference where it
		// refused here. See interp.Runner.ShellOwnParameter (#4998).
		return r.DynamicParameter(name) || r.ParameterWithdrawn(name) ||
			(name != "" && name == r.Semantics.PushedDirectoriesParameter) ||
			zshGatedParameterModule(name) != "" || r.ShellOwnParameter(name)
	case "f":
		return r.KnownMathFunction(name)
	case "c":
		// A condition, which the feature listing names without its leading
		// dash — `c:prefix` is `[[ -prefix … ]]`. Asked of the runner like
		// the other three kinds, so the gate opens by itself the day a
		// dialect answers one (#3042).
		return r.KnownCondition("-" + name)
	case "C":
		// An **infix** condition, which the listing spells with a capital
		// letter where a completion condition gets a small one: measured on
		// zsh 5.9.2, 2026-09-26, `zmodload -lF zsh/complete` is `+c:prefix`
		// and `zmodload -lF zsh/regex` is `+C:regex-match`. Two kinds, two
		// questions, so a module cannot load on the strength of a condition
		// of the other shape.
		return r.KnownInfixCondition("-" + name)
	}
	return false
}

// zmodloadHolds reports whether a feature's absence should keep its module
// from loading.
//
// One question, asked of the feature rather than of the shell's progress:
// **would a script that depended on this be told?** A builtin is told by
// `command not found` at the word that ran it, so a missing one never holds —
// however many of its neighbors exist. A parameter is told when it has been
// registered as absent, and is not when it has not: an unregistered one reads
// `0` at status 0 and holds its module shut, which is the case the rule was
// written for and the only one left in it.
//
// The runner is asked rather than a list consulted, so the gate opens by
// itself the day a dialect names one — the same property the implemented half
// has through zmodloadHasFeature.
func zmodloadHolds(r *interp.Runner, feature string) bool {
	kind, name, ok := strings.Cut(feature, ":")
	if !ok {
		return true
	}
	switch kind {
	case "b":
		return false
	case "p":
		return !r.AbsentParameter(name)
	case "c":
		// A condition has no word that runs it and no registry a script can
		// ask, so a module holding one shut would change nothing a script
		// sees: `[[ -nosuch x ]]` is looked up by *name* when the condition
		// runs and refused there (#4261), which is the grammar's answer and
		// not this table's. It holds the module shut for the same reason an
		// unregistered parameter does — nothing downstream would say a word.
		return true
	}
	return true
}

// zmodloadNamed is the features one `-F` command switched on **by name**, and
// it is the other half of the rule zmodloadHolds states (#1634).
//
// A builtin never holds a module shut because a script is told about a
// missing one at the word that runs it. That reasoning was arrived at for
// `zmodload <module>`, where the module's feature list is the *shell's*
// inference of what the script might want — `zi.zsh` writes `zmodload
// zsh/zutil || return 1` and calls three of the four, so refusing over
// `zregexparse` stops a file for something it never touches.
//
// **`-F` is not that question.** The caller has written the feature down:
//
//	zmodload -F zsh/stat b:zstat || return
//	zmodload -F zsh/files b:zf_rm || return
//
// Those are two real lines, from a prompt theme and a plugin manager, and both
// are guards. Measured against zsh 5.9.2, what they are guarding on is exact:
// `zmodload -F zsh/files b:zf_rm` at status 0 is followed by a `zf_rm` that
// runs, and `zmodload -F zsh/files -b:zf_rm` — the same feature switched off —
// leaves `zf_rm` not a builtin at all. So in zsh the status of that line *is*
// the answer to "have I got this command", which is why the line is written as
// a guard and not as a hint.
//
// A shell that answered 0 there without the builtin would be telling the
// script the one thing the script asked, wrongly, and the `|| return` it wrote
// would not fire. That is the silent success this builtin exists to avoid, and
// it outweighs the argument for the plain form: nothing here is being inferred
// on the script's behalf, so there is no feature it did not ask for to be held
// hostage over.
//
// The refusal that results names the builtin rather than the module —
// “failed to load module `zsh/stat': stat is not implemented yet“ — which is
// also the whole of what changes for a caller who was going to be refused
// anyway. It names the thing somebody would have to write.
//
// Only the features switched **on** by this command are in the set. A module
// loaded whole and then narrowed with `-F zsh/zutil -b:zparseopts` keeps three
// features the caller never named this time, and those follow the plain rule,
// which is the rule they were loaded under.
func zmodloadNamed(specs []string) map[string]bool {
	named := make(map[string]bool, len(specs))
	for _, word := range specs {
		if feature, on := zmodloadSpec(word); on {
			named[feature] = true
		}
	}
	return named
}

// zmodloadMissing is which of the features handed to it this shell does not
// have *and will not load without*, in the order they were given — which is
// the order the table names them and therefore the order zsh's own `-lF`
// listing writes, so a refusal reads against that listing.
//
// A list rather than a module name, because `-F` asks the same question of a
// *subset*: `zmodload -F zsh/complete b:compadd` is a script naming the one
// feature it wants, and the five it did not name have no bearing on whether
// it gets it. See zmodloadSelect.
//
// A builtin the shell has not got is absent from this list on purpose and is
// still absent from the shell: `zmodload zsh/zutil` succeeds and
// `zregexparse` is `command not found` on the line that calls it. The two
// statements are consistent because the second one is the loud half — see
// zmodloadHolds. A parameter registered as absent is out of this list for the
// same reason and by the same test, and `$jobstates` refuses at the expansion
// that reads it.
//
// **named is the features this command switched on by name**, which are
// judged whatever kind they are — see zmodloadNamed. Empty for a plain load,
// where nothing was named.
func zmodloadMissing(r *interp.Runner, features []string, named map[string]bool) []string {
	var missing []string
	for _, f := range features {
		if (named[f] || zmodloadHolds(r, f)) && !zmodloadHasFeature(r, f) {
			_, name, _ := strings.Cut(f, ":")
			missing = append(missing, name)
		}
	}
	return missing
}

// zmodloadEditorLoads is what an interactive shell with a terminal has
// loaded that a script has not, and **when** each one arrives.
//
// Measured 2026-09-22 through `zsh/zpty`, driving zsh 5.9.2 and asking
// `zmodload -e NAME` from a `~/.zshrc` and again after it:
//
//	                          zsh/zle   zsh/complete
//	prompt, or after the rc      0           0
//	*during* the rc              0           1
//	interactive, no terminal     1           1
//	not interactive              1           1
//
// Two rules, not one, and the second row is the whole reason this is a table
// rather than a list. A `~/.zshrc` runs **before** `zsh/complete` is there
// and **after** `zsh/zle` is, so a rule that named one moment for both would
// have been wrong for one of them wherever it was put — which is exactly the
// shape the first version of this change had, and it was wrong in the case
// that matters: an rc file is where a plugin binds its widgets.
//
// **A terminal decides it, not a prompt loop.** The issue this comes from
// (#4233) has `-f -i -c` answering 1 in both shells, and that reading is off
// a pipe: on a pty the same `-f -i -c` is 0 for both modules, because the
// shell is interactive and has a terminal and it makes no difference that no
// prompt is ever drawn. So the condition is the pair this shell already keeps
// — see [interp.Runner.Interactive] and [interp.Runner.Terminal], which is
// the same pair zleOption's own set refuses on — and not whether the editor
// has been handed to the runner. [interp.Runner.EditLine] was the first
// answer here and cannot be it: the front end sets that seam *after* the
// startup files have run, so an rc file asking about `zsh/zle` would still
// have been told 1 and F-Sy-H would still have unbound itself.
//
// The seven other modules in the same measurement — `zsh/zleparameter`,
// `zsh/parameter`, `zsh/complist`, `zsh/terminfo` among them — are 1 in every
// row, so they stay a script's to ask for.
//
// **Still through the gate.** Both pass zmodloadLoad's rule today —
// `zmodload zsh/zle` and `zmodload zsh/complete` are each 0 here — so nothing
// is being claimed for the editor that the feature table would refuse a
// script. It is asked rather than asserted for the reason the rest of this
// file is: if a feature is ever withdrawn, the module goes back to refusing,
// by the same sentence, at a prompt as well as in a script.
var zmodloadEditorLoads = map[string]func(r *interp.Runner) bool{
	// There before the first startup file, which is what #4233 turns on:
	// `add-zle-hook-widget` guards itself with `zmodload -e zsh/zle` and
	// every plugin that binds a widget calls it from an rc file.
	//
	// Once its module has loaded, that is, which at a prompt is before the
	// first startup file when the editor's option is on — and not at all
	// under `-fiV +Z` until something loads it (#5524). See zleboot.go.
	"zsh/zle": lineEditorBooted,
	// And this one is not there yet while a startup file is running. Asked
	// of the call stack rather than of a flag, because "a file the shell is
	// in" is already a frame here — see [interp.Frame.Startup], which marks
	// the run-commands file, the login profile and `$ENV` alike.
	"zsh/complete": func(r *interp.Runner) bool { return lineEditorStarted(r) && !zmodloadInStartupFile(r) },
}

// zmodloadInStartupFile reports whether the shell is running a startup file
// right now — an rc, a profile, `$ENV` — at any depth, so a function an rc
// calls is still inside it.
func zmodloadInStartupFile(r *interp.Runner) bool {
	for _, f := range r.CallStack() {
		if f.Startup {
			return true
		}
	}
	return false
}

// zmodloadStartedWith is the modules this shell has without anything asking —
// `zsh/main`, and what being an interactive shell on a terminal brought.
//
// See zmodloadEditorLoads for the measurement, for why a terminal rather than
// a prompt decides it, and for why the editor is asked through the same
// feature gate a script goes through.
func zmodloadStartedWith(r *interp.Runner) []string {
	started := []string{zmodloadAlwaysLoaded}
	if !r.Interactive || !r.Terminal {
		return started
	}
	for _, m := range zmodloadEditorNames {
		if !zmodloadEditorLoads[m](r) {
			continue
		}
		if len(zmodloadMissing(r, zmodloadFeatures[m], nil)) == 0 {
			started = append(started, m)
		}
	}
	// Sorted here as well as below, because this is a listing too the moment
	// it is more than one name — measured at a prompt, zsh writes
	// `zsh/compctl`, `zsh/complete`, `zsh/main`, `zsh/zle` in that order.
	//
	// `zsh/compctl` is the one of those four this shell does not claim. It
	// has no entry in the table above, and the rule an entry lands under is
	// that it arrives *with* the feature rather than in front of it: a name
	// listed as loaded is a script told that `compctl` is there to call.
	sort.Strings(started)
	return started
}

// zmodloadEditorNames is zmodloadEditorLoads in a fixed order, because a map
// has none and this set is walked to build a listing.
var zmodloadEditorNames = []string{"zsh/complete", "zsh/zle"}

// zmodloadLoaded is the modules loaded now, sorted — which is the order
// zsh's listing is in.
//
// A store that was never written means the shell as it started, which is
// `zsh/main` alone in a script and `zsh/zle` and `zsh/complete` besides at a
// prompt — see zmodloadStartedWith. An *empty* store is not the same thing
// and must not read as the default: `zmodload -u zsh/main` succeeds and
// empties the listing in zsh, so the emptied set has to survive being written.
func zmodloadLoaded(r *interp.Runner) []string {
	stored, ok := r.GetArray(zmodloadStore)
	if !ok {
		stored = zmodloadStartedWith(r)
	}
	out := append([]string(nil), stored...)
	// The editor's module loads by being used as well as by being asked for —
	// a `bindkey` in a script loads it, measured: `zmodload -e zsh/zle` is 1
	// before and 0 after. See zleboot.go.
	if lineEditorBooted(r) && !slices.Contains(out, "zsh/zle") {
		out = append(out, "zsh/zle")
	}
	// Sorted because that is the order zsh's listing is in. This was once
	// unobservable — only a module with no features loaded, and there is
	// exactly one of those — and it is observable now: `zsh/datetime` has
	// all four of its features here, so `zmodload zsh/datetime; zmodload`
	// writes two names and the order is the shell's answer rather than a
	// map's (#1154).
	sort.Strings(out)
	return out
}

// zmodloadSetLoaded records that a module is loaded, or that it is not.
func zmodloadSetLoaded(r *interp.Runner, module string, loaded bool) {
	// The editor's module creates its parameter as it loads, once. See
	// zleboot.go.
	if module == "zsh/zle" {
		if loaded {
			bootLineEditor(r)
		} else {
			unbootLineEditor(r)
		}
	}
	kept := make([]string, 0, len(zmodloadLoaded(r))+1)
	for _, m := range zmodloadLoaded(r) {
		if m != module {
			kept = append(kept, m)
		}
	}
	if loaded {
		kept = append(kept, module)
	}
	r.SetArray(zmodloadStore, kept)
	// Loading a capability module reaches it, which is half of what decides
	// which reading of the terminal's description a script is handed. See
	// terminalsetup.go.
	if loaded && (module == "zsh/terminfo" || module == "zsh/termcap") {
		advanceTerminalSetup(r, listingCapabilities)
	}
}

// zmodloadFeatureStore is which of a module's features are switched on, for
// the modules `-F` has narrowed. An association from the module's name to its
// enabled features, joined by spaces, under a name no script can reach — the
// same idiom as zmodloadStore above and cloned into a subshell for the same
// reason.
//
// **A module absent from this table has all its features on**, which is what
// a plain `zmodload zsh/zutil` leaves behind and is not the same as an entry
// holding the empty string. `zmodload -F zsh/zutil` with no features named
// loads the module with every one of them *off* — measured, and it is the
// line `_fzf_completion` writes as `zmodload -F zsh/compctl` — so the empty
// selection has to survive being written, exactly as the emptied module
// listing does.
const zmodloadFeatureStore = ".zsh.zmodload.features"

// zmodloadEnabled is the features of a module that are on now.
//
// Three answers, and which of them applies is the whole of what makes `-F` a
// selection in one case and a delta in the other.
//
// A module that is **not loaded** has nothing on, so the first `-F` at it
// starts from silence and turns on only what it names. That answer is also
// what makes an unload need no cleanup of its own: an entry left in the store
// for a module nobody has loaded cannot be reached, because every reader is
// this function. A module **loaded whole** has everything on, so a later `-F`
// moves only the features it names and leaves the rest — measured, `zmodload
// zsh/zutil; zmodload -F zsh/zutil -b:zparseopts` leaves the other three
// standing. A module **`-F` has already narrowed** has whatever it was left
// with.
func zmodloadEnabled(r *interp.Runner, module string) []string {
	if !containsWord(zmodloadLoaded(r), module) {
		return nil
	}
	if selected, ok := r.GetAssoc(zmodloadFeatureStore); ok {
		if list, narrowed := selected[module]; narrowed {
			return strings.Fields(list)
		}
	}
	return zmodloadFeatures[module]
}

// zmodloadNarrow records which of a module's features are on.
//
// What was on is read **before** the store is written, because the
// enforcement below is a transition — see zmodloadEnforce, where the rows
// are. Reading it afterwards would say every feature had always been in the
// state it is now being put into, which is the same as not asking.
func zmodloadNarrow(r *interp.Runner, module string, features []string) {
	was := zmodloadEnabled(r, module)
	selected, _ := r.GetAssoc(zmodloadFeatureStore)
	if selected == nil {
		selected = map[string]string{}
	}
	selected[module] = strings.Join(features, " ")
	r.SetAssoc(zmodloadFeatureStore, selected)
	zmodloadEnforce(r, module, was, features)
}

// zmodloadEnforce makes the *table* agree with the selection: a builtin the
// selection leaves off is taken out of it, and one it puts back is put back.
//
// Recording the selection is not the whole of what `-F` does. Measured on zsh
// 5.9.2, 2026-09-10:
//
//	zmodload zsh/zutil
//	zmodload -F zsh/zutil -b:zparseopts
//	zparseopts -D a:      zsh:1: command not found: zparseopts    127
//	zstyle -s x y z                                               1
//
// so the three features left on still answer and the one left off is not
// there at all — and it comes back, at 1 rather than 127, on either
// `+b:zparseopts` or a plain `zmodload zsh/zutil`. This shell recorded the
// selection, reported it truthfully through `-lF`, and left every builtin
// callable (#1635).
//
// The feature name *is* the builtin name — `b:zparseopts` — so nothing here
// keeps a second table of features to functions. That table is what the issue
// was wary of, and it is the kind that drifts from the registrations it
// copies; [interp.Runner.SetBuiltinWithdrawn] keeps the builtin instead, so
// putting one back needs nothing to have been remembered.
//
// The `p:` features go the same way through a seam of their own (#1841), and
// the two seams differ in the one way the shell does. A deselected *builtin*
// refuses — `command not found` — where a deselected *parameter* says nothing
// at all. Measured on zsh 5.9.2, 2026-09-10, with one function defined:
//
//	zmodload zsh/parameter
//	zmodload -F zsh/parameter -p:functions
//	${#functions}    0        ${+functions}   0
//	${functions[f]}  (empty)  ${(k)functions} (empty)
//
// all at status 0, and `parameters=(a b)` after `-p:parameters` *assigns*
// where ours answered `read-only variable`. So the name becomes an ordinary
// unset one rather than an absent one: [interp.Runner.SetAbsentParameter]
// would refuse by name, which is a diagnostic where the shell being copied is
// silent. See interp.Runner.SetParameterWithdrawn.
//
// A `c:` feature is left alone, for the reason it was left alone when the
// module was built: a condition has no registry to withdraw from. An `f:`
// feature is **not** left alone any more — it was, while the forty-seven
// stood from startup and there was nothing for a selection to take; once
// #5060 gated them the selection has to move them like the other two kinds.
//
// # A feature is withdrawn on the way *off*, not for being off
//
// The rule is a transition and not a state, which is why `was` is here at all
// — and getting that wrong took names away that the module had never brought.
// A name that is present before its module is loaded is that shell's
// **autoloadable stub**, the distinction #4997 turns on; a selection that
// never had the feature on has not replaced the stub, so there is nothing for
// it to take. Measured 2026-09-28 on `/opt/homebrew/bin/zsh` — zsh 5.9.2
// (aarch64-apple-darwin25.4.0), `go version -m` says *not a Go executable*
// for it — `-f` from a script file under `env -i PATH=/usr/bin:/bin
// TERM=dumb` with a scratch `HOME`, one shell per row:
//
//	                                                      zsh   before
//	-F zsh/zutil b:zstyle          whence -w zparseopts    b     none
//	-F zsh/zutil b:zstyle
//	  -F zsh/zutil -b:zformat      whence -w zformat       b     none
//	-F zsh/parameter p:funcstack   ${+functions}           1     0
//	-F zsh/zleparameter p:keymaps  ${+widgets}             1     0
//
//	zmodload zsh/zutil
//	  -F zsh/zutil -b:zparseopts   whence -w zparseopts    none  none
//	zmodload zsh/parameter
//	  -F zsh/parameter -p:functions ${+functions}          0     0
//
// **The second row is the one that says it is a transition rather than "the
// module is not loaded".** The module *is* loaded there, narrowed to one
// feature, and `-b:zformat` names a feature that was already off — so nothing
// moves. The last two rows are the controls and they are the same spellings
// over a feature that really was on.
//
// A gated name needs no exemption and gets none: `strftime` and `zf_mkdir`
// are registered withdrawn at startup, so a selection that leaves them off
// leaves them exactly as they were, which is the answer both shells give
// (#5045).
func zmodloadEnforce(r *interp.Runner, module string, was, selected []string) {
	on := make(map[string]bool, len(selected))
	for _, f := range selected {
		on[f] = true
	}
	before := make(map[string]bool, len(was))
	for _, f := range was {
		before[f] = true
	}
	for _, f := range zmodloadFeatures[module] {
		kind, name, ok := strings.Cut(f, ":")
		if !ok {
			continue
		}
		// Off and staying off is not a withdrawal. Only the two edges are:
		// on puts the name back, and on-to-off takes it away.
		if !on[f] && !before[f] {
			continue
		}
		switch kind {
		case "b":
			r.SetBuiltinWithdrawn(name, !on[f])
		case "p":
			r.SetParameterWithdrawn(name, !on[f])
		case "f":
			// The third kind, and it joined the other two when startup
			// began withdrawing them: a math function the selection leaves
			// off is `unknown function` inside the expression that called
			// it. See dialect/zsh/modules/mathfunc/gated.go (#5060).
			r.SetMathFunctionWithdrawn(name, !on[f])
		}
	}
}

// zmodloadRelease puts a module's builtins back the way this runner was
// built, which is what an unload does here.
//
// **Not "take the module's builtins away".** That was the first reading and
// the panel refuses it. Measured on zsh 5.9.2, 2026-09-12, loading a module
// and immediately unloading it:
//
//	zsh/files     rm: command      zf_rm: none
//	zsh/stat      stat: command    zstat: none
//	zsh/datetime  strftime: none   ${+EPOCHSECONDS} 0
//	zsh/zutil     zstyle: builtin  zparseopts: builtin
//
// Three modules lose their builtins and `zsh/zutil` keeps every one of them,
// at status 0, with `zmodload` afterwards listing `zsh/complete` and
// `zsh/zle` that nothing asked for. Whatever that is, it is not a rule this
// shell can state, and copying "unload removes the builtins" would have
// turned `zmodload -u zsh/zutil; zstyle` from 0 into `command not found`.
//
// The rule that survives every row is the narrower one: **an unload undoes
// the load, and nothing else.** A name this shell registers withdrawn goes
// back to withdrawn — which is `rm: command` and `stat: command`, the rows
// #1670 exists for — and a name it registers outright stays registered,
// which is `zstyle: builtin` and also the long-standing `zf_rm: builtin`
// that dialect/zsh/modules/files/files.go argues for on its own grounds. So this is strictly the
// state before the load, and no row moves that was not the load's doing.
func zmodloadRelease(r *interp.Runner, module string) {
	withdrawn := zmodloadWithdrawnAtStart(module)
	for _, f := range zmodloadFeatures[module] {
		if kind, name, ok := strings.Cut(f, ":"); ok && kind == "b" {
			r.SetBuiltinWithdrawn(name, withdrawn[f])
		}
	}
	// And the other rosters, through the same rule: a parameter or a math
	// function this shell has only because the module brought it goes back to
	// not being there. The three are one piece of bookkeeping read three
	// times, which is why they are in one function — a module half-unloaded
	// is a state neither shell has (#5025, #5060).
	releaseGatedParameters(r, module)
	mathfunc.Release(r, module)
}

// zmodloadWithdrawnAtStart is the features a module provides whose names this
// runner registers **withdrawn**, which is the state an unload puts them back
// into.
//
// Two rosters, and they are two because the reasons are: the plain spellings
// of a builtin that is an ordinary command on every machine, which a script
// gets only by asking for the module (#1670), and the module builtins that do
// not exist at all in a fresh shell (#4997). Both are derived from the tables
// that write the startup state rather than listed again here, so the day a
// tenth file operation is added it is in both places at once — and the second
// roster is why this function had to be read again: #5029 *moved* the startup
// state, and a release that restores "the way this runner was built" from a
// stale roster restores a state that is no longer it (#5025).
func zmodloadWithdrawnAtStart(module string) map[string]bool {
	out := map[string]bool{}
	for _, name := range zshWithdrawnPlainNames(module) {
		out["b:"+name] = true
	}
	for _, name := range zshGatedBuiltins[module] {
		out["b:"+name] = true
	}
	return out
}

// zmodloadWiden puts a module back to all-features-on, which is what a plain
// load leaves behind.
//
// Measured: `zmodload -F zsh/zutil +b:zstyle; zmodload zsh/zutil; zmodload -lF
// zsh/zutil` writes `+` against all four, so a whole load is not a no-op on a
// module that is already loaded narrowed. An unload does not call this — see
// zmodloadUnload for why one rule is enough.
func zmodloadWiden(r *interp.Runner, module string) int {
	// Before anything is forgotten, for the reason zmodloadNarrow reads it
	// first: the enforcement is a transition. A module that is not loaded yet
	// has nothing on, so a first whole load is every feature going *on* and
	// no withdrawal at all.
	was := zmodloadEnabled(r, module)
	selected, ok := r.GetAssoc(zmodloadFeatureStore)
	if !ok {
		// Nothing has been narrowed, so there is no selection to forget —
		// but the table still has to be made to agree. A module's plain
		// spellings are registered withdrawn (`rm` from `zsh/files`, `stat`
		// from `zsh/stat`), and a plain load is precisely what switches them
		// on, so the enforcement is the work here rather than the bookkeeping
		// (#1670).
		//
		// **The producer guard belongs here too**, and it was only on the
		// branch below. A module has to have been narrowed at some point for
		// a selection to exist, so a *first* load — the ordinary case, with
		// no `-F` anywhere in the script — took this branch and never asked
		// whether it was about to take a name the script holds. Measured on
		// zsh 5.9.2, a function whose `local EPOCHSECONDS=mine` is followed
		// by `zmodload zsh/datetime`: the reference writes
		// `Can't add module parameter`, answers **2**, and leaves the name
		// unset once the function returns, where this shell was silent at 0
		// and owned the name afterwards.
		if kept, code := zmodloadRestorable(r, module, zmodloadFeatures[module]); code != 0 {
			zmodloadNarrow(r, module, kept)
			return code
		}
		zmodloadEnforce(r, module, was, zmodloadFeatures[module])
		return 0
	}
	// A producer the script has taken the name of cannot go back, and the
	// module stays narrowed by exactly that much — measured, `-lF` after a
	// refused whole load still writes the one feature off. See
	// zmodloadRestorable.
	if kept, code := zmodloadRestorable(r, module, zmodloadFeatures[module]); code != 0 {
		zmodloadNarrow(r, module, kept)
		return code
	}
	delete(selected, module)
	r.SetAssoc(zmodloadFeatureStore, selected)
	zmodloadEnforce(r, module, was, zmodloadFeatures[module])
	return 0
}

// zmodloadRestorable is the guard on putting a producer back: a `p:` feature
// whose name the script has since assigned to cannot be re-selected, and the
// module says so rather than standing over it.
//
// Measured 2026-09-11 on zsh 5.9.2, deselecting `p:parameters`, assigning
// `parameters=(a b)` and selecting it again:
//
//	<file>:4: Can't add module parameter `parameters': parameter already exists
//	<file>:zsh/parameter:4: error when adding parameter `parameters'
//	status 2, and `-lF` still writes `-p:parameters`
//
// Four things in that, and each had to be measured rather than guessed:
//
//   - **The selection does not happen.** The listing afterwards still has the
//     feature off, so this is a refusal and not a complaint about one that
//     went through anyway.
//   - **The rest of the line does.** `+p:parameters +p:functions` on one
//     command leaves `functions` selected and reports 2, so the refusal is
//     per feature.
//   - **A plain load meets it too.** `zmodload zsh/parameter` widens a
//     narrowed module, so it is the same restore and the same two lines —
//     which is why this is here rather than in zmodloadSelect, and why both
//     routes read it.
//   - **Two sentences, and the second names the module.** The first is the
//     shell's, with no name in the location; the second is the *module's*,
//     which is a location this builtin writes nowhere else. See
//     interp.Runner.DiagnoseAsf.
//
// A name the script has since `unset` is free again and restores in silence
// at 0, measured — so the question is whether the name holds a value now and
// not whether it ever did.
func zmodloadRestorable(r *interp.Runner, module string, selected []string) ([]string, int) {
	kept, status := make([]string, 0, len(selected)), 0
	for _, f := range selected {
		kind, name, ok := strings.Cut(f, ":")
		// Either reading of "this load cannot have the name", and the second
		// is keyed on the feature being **off** rather than on the script
		// holding it.
		//
		// A feature already on is one the module owns, so the load adds
		// nothing and there is no clash to report even where a local is
		// shadowing it — measured, `zmodload -F zsh/datetime p:EPOCHSECONDS`
		// and then a whole load inside a function holding a
		// `local EPOCHSECONDS` is **silent at 0** in the reference. Keying
		// this on "the script holds the name" alone made that row refuse,
		// which is a regression the first draft of this guard shipped past.
		//
		// A feature that is off is one the load has to *add*, and there the
		// reference refuses and answers 2 — which is the ordinary first load
		// the branch above had never been asking about.
		adding := !slices.Contains(zmodloadEnabled(r, module), f)
		if ok && kind == "p" && (r.WithdrawnParameterTaken(name) ||
			(adding && parameterHeldByTheScript(r, name))) {
			// **Two sentences for the clash, and which one depends on where
			// the name lives.** A local says so; anything else is the plain
			// wording. Measured 2026-09-30 on zsh 5.9.2 from a script file,
			// reading the first of the two lines:
			//
			//	local in the function that loads      local parameter exists
			//	local in an *outer* function          local parameter exists
			//	a global at the top level             parameter already exists
			//	typeset -g inside a function          parameter already exists
			//
			// The second row is the one that decides the rule, and the suite
			// chunk cannot: it has the local and the load in one function, so
			// the innermost scope and "some live scope" agree there and only
			// the nested pair tells them apart. It is the wider question, so
			// ParameterAttributes.Local is the right reader — that field is
			// documented for exactly this, "a caller's local is that binding
			// for every frame under it" — rather than a second walk of the
			// scope stack here.
			what := "parameter already exists"
			// The second return is dropped rather than checked: this is
			// reached only for a name WithdrawnParameterTaken has just found
			// *set*, so it is always held, and a mutant on the check survived
			// by construction. A name that were not held answers with the
			// zero attributes, whose Local is false, which is the wording
			// this line already starts with.
			if a, _ := r.ParameterAttributes(name); a.Local {
				what = "local parameter exists"
			}
			r.DiagnoseAsTheShellf("Can't add module parameter `%s': %s\n", name, what)
			r.DiagnoseAsf(module, "%s: error when adding parameter `%s'\n", module, name)
			status = 2
			continue
		}
		kept = append(kept, f)
	}
	return kept, status
}

// zmodloadSpec reads one `[+-]feature` operand: the feature it names and
// whether it is being switched on.
//
// A bare name means `+` — measured, `zmodload -F zsh/zutil b:zstyle` is the
// spelling every real caller uses and it switches the feature on. The sign is
// stripped before the name is looked up, which is also what puts `-` in the
// complaint about `zmodload -F zsh/zutil -- b:zstyle`: `--` after the module
// name is an operand like any other, and what is left of it is one character
// that names no feature.
func zmodloadSpec(word string) (feature string, on bool) {
	switch {
	case strings.HasPrefix(word, "+"):
		return word[1:], true
	case strings.HasPrefix(word, "-"):
		return word[1:], false
	}
	return word, true
}

// zmodloadCheckSpecs reports the first operand that names no feature of the
// module, having stripped its sign.
//
// **Every operand is checked before any is applied**, which is measured and
// is the half a first reading would get wrong: `zmodload -F zsh/zutil
// +b:zstyle +b:nosuch` complains about the second and leaves the module
// *unloaded*, so the good spec in front of the bad one buys nothing. A shell
// that applied as it went would load the module and enable `zstyle`.
func zmodloadCheckSpecs(module string, specs []string) (bad string, ok bool) {
	features := zmodloadFeatures[module]
	for _, word := range specs {
		feature, _ := zmodloadSpec(word)
		if !containsWord(features, feature) {
			return feature, false
		}
	}
	return "", true
}

// zmodloadOpts is what the letters asked for.
type zmodloadOpts struct {
	exists   bool // -e: ask rather than load
	unload   bool // -u
	commands bool // -L: the listing as the commands that would make it
	features bool // -F: act on features rather than on the module
	list     bool // -l: list them, only allowed with -F
	silent   bool // -s: no complaint about a module that will not load
	quietIf  bool // -i: no complaint about one already in the state asked for
	depends  bool // -d: the dependency table rather than the module itself
	autoload bool // -a: register builtins to load from a module on first use
	// builtinKind is `-b`, the kind of thing `-a` and `-u` act on. Builtins
	// are the default, so beside either it changes nothing, and on its own
	// it is refused. See zmodloadautoload.go.
	builtinKind bool
	// param is `-P name`: the array a feature listing is put into instead of
	// being written. Empty for every call that did not spell the letter.
	// See zmodloadFeatureParameter.
	param string
}

// zmodloadLetters are the letters implemented here, and
// zmodloadUnimplemented the ones zsh has and this shell does not — autoloaded
// conditions, math functions and parameters (`-c`, `-f`, `-p`), module aliases
// (`-A`, `-R`), pattern arguments (`-m`), and `-I` and `-P`. Each is named as
// missing rather than as unknown, so a script can tell a shell that lacks one
// from a typo.
//
// `-d` has left the second set for the first (#4449): the dependency table is
// a record this builtin can keep whether or not a module can be dlopened, and
// zmodloadDepends is the whole of it. `-a` and `-b` have left it for the
// builtin half of autoloading; see zmodloadautoload.go.
//
// **`-P` has left it too** (#4969) and is in neither set, because it takes an
// argument: it is read by its own arm of the option loop, the way a letter
// with an operand has to be. It is where a feature listing goes rather than a
// second listing — see zmodloadFeatureParameter.
//
// Anything outside both sets is `bad option: -q` and 1, measured against
// twenty-two letters zsh does not have.
const (
	zmodloadLetters       = "eulLFsidab"
	zmodloadUnimplemented = "AcfImpR"
)

func registerZmodload(r *interp.Runner) {
	r.Register("zmodload", zmodloadBuiltin)
	// `-regex-match` is zsh/regex's, and present only while that module is
	// loaded with the condition on; `=~` loads the module on first use.
	// Measured on zsh 5.9.2, 2026-12-01: `[[ x -regex-match x ]]` is `unknown
	// condition: -regex-match` at 2 in a fresh `zsh -f`, 0 after `zmodload
	// zsh/regex` or after any `=~`, and `zmodload -e zsh/regex` is 0 once an
	// `=~` has run (#7140).
	r.SetInfixConditionLoaded(func(r *interp.Runner, op string) bool {
		return slices.Contains(zmodloadEnabled(r, "zsh/regex"), "C:"+strings.TrimPrefix(op, "-"))
	})
	r.SetRegexOperatorLoads(func(r *interp.Runner) {
		if !slices.Contains(zmodloadLoaded(r), "zsh/regex") {
			zmodloadSetLoaded(r, "zsh/regex", true)
		}
	})
}

func zmodloadBuiltin(r *interp.Runner, _ context.Context, args []string) int {
	opts, rest, code := zmodloadOptions(r, args)
	if code != 0 {
		return code
	}
	if code := zmodloadFeatureParameterRefusal(r, opts); code != 0 {
		return code
	}
	if opts.builtinKind && !opts.autoload && !opts.unload {
		r.Diagnosef("-b, -c, -f, and -p must be combined with -a or -u\n")
		return 1
	}
	switch {
	case opts.exists && zmodloadCrowds(opts):
		// **`-e` is not a letter that composes**, and the set it refuses is
		// measured rather than "everything else": `-es` is 0 and `-eF` is the
		// feature query below, while `-eu`, `-eL`, `-ei` and `-ed` are this
		// one sentence at 1 (#4603). It is asked **before** the `-l` rule
		// under it, which is what the grid says — `-el` is *`-l is only
		// allowed with -F`* and `-eli` is this sentence, so `-l` is not one
		// of the letters `-e` objects to and `-i` is.
		r.Diagnosef("-e cannot be combined with other options\n")
		return 1
	case opts.list && !opts.features:
		// Measured: `-l` alone is refused rather than treated as a listing.
		r.Diagnosef("-l is only allowed with -F\n")
		return 1
	case opts.unload && opts.features:
		// Measured, and worded as zsh words it: the letters it names are all
		// letters zsh has, and the sentence is about the combination rather
		// than about any one of them. The other four reach the refusal for
		// an unimplemented letter first, so `-u` is the one that gets here.
		r.Diagnosef("-b, -c, -f, -p and -u cannot be combined with -F\n")
		return 1
	case opts.depends:
		return zmodloadDepends(r, opts, rest)
	case opts.exists && opts.features:
		// The module is required, the way it is for `-lF` and unlike `-LF`.
		if len(rest) == 0 {
			r.Diagnosef("-F requires a module name\n")
			return 1
		}
		return zmodloadFeatureExists(r, rest[0], rest[1:])
	case opts.exists:
		return zmodloadExists(r, rest)
	case opts.features:
		return zmodloadFeatureCommand(r, opts, rest)
	case opts.unload && (opts.autoload || opts.builtinKind):
		return zmodloadUnautoload(r, rest)
	case opts.autoload && len(rest) == 0:
		return zmodloadAutoloadListing(r, opts.commands)
	case opts.autoload:
		// With operands `-L` is not a listing and is not consulted:
		// `zmodload -La m1 b1` registers, at 0.
		return zmodloadAutoload(r, rest)
	case opts.unload && len(rest) == 0:
		r.Diagnosef("what do you want to unload?\n")
		return 1
	case opts.unload:
		return zmodloadUnload(r, opts, rest)
	case len(rest) == 0:
		return zmodloadListing(r, opts.commands)
	case opts.commands:
		// `-L` with modules named writes nothing at all — measured, and for
		// a loaded module as much as for one that is not: with an operand
		// the letter is asking what a module *autoloads*, which is `-a`'s
		// table and refused by name here. Status 0 either way.
		return 0
	}
	// Every module is attempted, and one that will not load does not stop
	// the ones after it: measured, `zmodload zsh/zutil zsh/nosuch
	// zsh/parameter` complains once and leaves `zsh/parameter` loaded, with
	// status 1 for the one that failed.
	status := 0
	for _, m := range rest {
		if code := zmodloadLoad(r, opts, m); code != 0 {
			status = code
		}
	}
	return status
}

// zmodloadOptions reads the leading option words.
func zmodloadOptions(r *interp.Runner, args []string) (opts zmodloadOpts, rest []string, code int) {
	rest = args
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		if rest[0] == "-" {
			// A bare sign ends the options as `--` does, and is not a module
			// name: measured 2026-10-16 on zsh 5.9.2, `zmodload -` is the
			// listing at 0 and `zmodload - zsh/datetime` loads the module.
			rest = rest[1:]
			break
		}
		word := rest[0]
		rest = rest[1:]
		if word == "--" {
			break
		}
		for i := 1; i < len(word); i++ {
			letter := word[i]
			switch {
			case letter == 'P':
				// The array a listing goes into, whose name may ride the
				// letter or be the next word: measured, `-PA` and `-P A`
				// both fill `A`.
				name := word[i+1:]
				if name == "" {
					if len(rest) == 0 {
						r.Diagnosef("argument expected: -P\n")
						return opts, nil, 1
					}
					name, rest = rest[0], rest[1:]
				}
				opts.param = name
				i = len(word)
			case strings.IndexByte(zmodloadLetters, letter) >= 0:
				setZmodloadLetter(&opts, letter)
			case strings.IndexByte(zmodloadUnimplemented, letter) >= 0:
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

func setZmodloadLetter(opts *zmodloadOpts, letter byte) {
	switch letter {
	case 'e':
		opts.exists = true
	case 'u':
		opts.unload = true
	case 'l':
		opts.list = true
	case 'L':
		opts.commands = true
	case 'F':
		opts.features = true
	case 's':
		opts.silent = true
	case 'i':
		opts.quietIf = true
	case 'd':
		opts.depends = true
	case 'a':
		opts.autoload = true
	case 'b':
		opts.builtinKind = true
	}
}

// zmodloadLoad is one module, and the whole of the judgement this builtin
// makes: it is loaded when this shell has every feature the module names, and
// refused by the names of the ones it does not.
//
// A module already loaded is loaded again without a word, measured — and `-i`
// is therefore about a complaint this shell does not make rather than about
// the status, which is why the letter is accepted and changes nothing here.
// It is not inert everywhere: on the unload path the same letter is what
// makes an unload idempotent, and zmodloadUnload has the grid that separates
// "the letter `-i`" from "any quieting letter" from "the unload itself".
// It is not *without work*, which is what a first reading had: a whole load
// puts back every feature `-F` had switched off, so it is the one command
// that widens a narrowed module. See zmodloadWiden.
func zmodloadLoad(r *interp.Runner, opts zmodloadOpts, module string) int {
	if code, refused := zmodloadNameRefused(r, opts, module); refused {
		return code
	}
	return zmodloadLoadDepending(r, opts, module, nil)
}

// zmodloadNameRefused refuses a module name spelled with a character no
// module name has, before anything is loaded, and reports the status.
//
// The spelling is asked first and the module second: measured 2026-10-16 on
// zsh 5.9.2, `-f`, a character at a time inside `zsh/a?b` — letters, digits,
// `_` and `/` reach the load and its `failed to load module`, and a space,
// `;`, `-`, `.`, `:`, `+`, `*` or a non-ASCII letter is the sentence
// `invalid module name` instead. That refusal **ends the shell** at 1 — the line
// after it does not run, `|| echo` is not reached, a function's caller does
// not resume and `( … )` is 1 — unless `-s` is written, where it is a silent
// 1 and the script carries on. An empty name, `//` and a leading digit are
// spelled well enough and fail to load (#6787).
func zmodloadNameRefused(r *interp.Runner, opts zmodloadOpts, module string) (int, bool) {
	if zmodloadNameWellSpelled(module) {
		return 0, false
	}
	if opts.silent {
		return 1, true
	}
	r.DiagnoseAsTheShellf("invalid module name `%s'\n", module)
	r.StopTheScript(1)
	return 1, true
}

// zmodloadNameWellSpelled is whether every byte of a module name is an ASCII
// letter, a digit, `_` or `/`.
func zmodloadNameWellSpelled(module string) bool {
	for i := 0; i < len(module); i++ {
		c := module[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '/':
		default:
			return false
		}
	}
	return true
}

// zmodloadLoadDepending is zmodloadLoad with the chain of modules already
// being loaded on its way down, so a declaration that leads back to one of
// them is a cycle rather than a recursion that never ends.
//
// **A declaration is not a record.** `zmodload -d M dep` used to write a row
// and nothing more, so a module loaded with everything it declared still
// missing — which is the silent success the rest of this file is written to
// avoid, arrived at from the one direction the feature gate cannot see
// (#4740).
//
// Measured 2026-09-26 on zsh 5.9.2 (`-f`, `env -i PATH=/usr/bin:/bin`), one
// probe at a time, reading the module listing afterwards:
//
//	-d zsh/datetime zsh/stat            both load, zsh/stat is in the listing
//	-d zsh/datetime zsh/stat zsh/zpty   both deps load, in the order declared
//	-d zsh/datetime zsh/nosuchmod       the dep fails; zsh/datetime is NOT
//	                                    loaded and the status is 1
//	-d zsh/datetime zsh/nosuchmod zsh/stat
//	                                    the walk stops at the first failure,
//	                                    so zsh/stat is not loaded either
//	-d zsh/nosuchmod zsh/stat           the dep loads and **stays** loaded
//	                                    when the module itself then fails
//	-d zsh/datetime zsh/stat; -d zsh/stat zsh/zpty
//	                                    transitive: all three load
//
// So the dependency is loaded **first**, in declaration order, the walk stops
// at the first one that will not load, the module is not loaded when one
// fails, and nothing is rolled back.
//
// A dependency already loaded is stepped over rather than loaded again, which
// is measured from the other side: `zmodload zsh/stat` and then
// `zmodload zsh/datetime` declaring it is a silent 0 with one of each in the
// listing.
//
// `-e` does not take this route at all: `zmodload -d zsh/datetime zsh/stat;
// zmodload -e zsh/datetime` is 1 with nothing loaded, so the letter asks
// about the module and does not act on the declaration. Neither does `-u`:
// unloading a module leaves its dependency standing.
func zmodloadLoadDepending(r *interp.Runner, opts zmodloadOpts, module string, loading []string) int {
	if containsWord(loading, module) {
		// A cycle, and this one ends the shell rather than reporting: the
		// line after it does not run and `(zmodload a)` in a subshell is 1.
		// Measured, `-s` does not silence it and the name is always the one
		// `zmodload` was asked for rather than the module the walk came back
		// to — `-d a b; -d b c; -d c a` then `zmodload b` is `;b`.
		//
		// The stray `;` in front of the name is the reference's, measured on
		// every shape above and reproduced rather than tidied: this sentence
		// is what a script looking for the failure would grep for.
		r.DiagnoseAsTheShellf("circular dependencies for module ;%s\n", loading[0])
		r.StopTheScript(1)
		return 1
	}
	for _, dep := range zmodloadDependencies(r, module) {
		if containsWord(zmodloadLoaded(r), dep) {
			continue
		}
		if code := zmodloadLoadDepending(r, opts, dep, append(loading, module)); code != 0 {
			// The module is not loaded and the dependencies already loaded
			// on the way here are left standing, both measured.
			return code
		}
	}
	return zmodloadLoadItself(r, opts, module)
}

// zmodloadLoadItself is the judgement about one module, with its declared
// dependencies already dealt with by the caller.
func zmodloadLoadItself(r *interp.Runner, opts zmodloadOpts, module string) int {
	features, known := zmodloadFeatures[module]
	if !known {
		// A module this shell has no part of. Not worded as though the
		// module did not exist — most of the ones that reach here are real
		// zsh modules — but as what it is here: not implemented.
		if !opts.silent {
			r.DiagnoseAsTheShellf("failed to load module `%s': not implemented yet\n", module)
		}
		return 1
	}
	if missing := zmodloadMissing(r, features, nil); len(missing) > 0 {
		if !opts.silent {
			r.DiagnoseAsTheShellf("failed to load module `%s': %s\n",
				module, zmodloadShortfall(missing, len(features)))
		}
		return 1
	}
	// The widening is where a whole load can fail for a reason of its own,
	// and its status is this command's: measured, `zmodload zsh/parameter`
	// over a name the script has taken is 2 rather than 0. The module is
	// still loaded, and still narrowed by the feature that would not go back.
	code := zmodloadWiden(r, module)
	zmodloadSetLoaded(r, module, true)
	zmodloadSettlePromises(r, module)
	zmodloadRefersToItsParameters(r, module)
	return code
}

// zmodloadUnload is `-u`: forget that a module was loaded.
//
// **`no such module` means "not loaded", not "no such name"** — measured, and
// it is the one thing here that a first reading got wrong. `zmodload -u
// zsh/mathfunc` is `no such module zsh/mathfunc` and 1 for a module zsh
// certainly ships, and the same line after the module has been loaded is
// silence and 0. So `-u` says nothing about whether a name exists, and a
// list of the modules zsh ships — which the first version of this file
// carried, to tell "absent here" from "no such thing anywhere" — turned out
// to answer no question this builtin asks. It is gone.
//
// **An unload undoes the load**, which it did not have to before #1670 made a
// module's plain spellings reachable: with `rm` registered withdrawn until
// `zmodload zsh/files` switches it on, an unload that left it switched on
// would have been the one route by which this shell kept an `rm` builtin
// where zsh has none. Measured on zsh 5.9.2, 2026-09-12:
//
//	zmodload zsh/files; zmodload -u zsh/files;  whence -w rm   rm: command
//	zmodload zsh/files;                         whence -w rm   rm: builtin
//
// It is *undo the load* and not *take the module's builtins away* — see
// zmodloadRelease, where the four modules that decide the difference are
// measured.
//
// **Parameters go back too**, through releaseGatedParameters on that same
// path. This sentence used to say they were "not touched at all, also
// measured there", which was wrong twice over and wrong against the evidence
// it was citing: the table in zmodloadRelease carries the row
// `zsh/datetime  strftime: none  ${+EPOCHSECONDS} 0`, which is the reference
// losing the parameter, and releaseGatedParameters is called four lines below
// that table. Measured again here, 2026-09-30: `${+EPOCHSECONDS}` goes 1 → 0
// on unload in this shell and in zsh 5.9.2 alike. The code was right the
// whole time; the comment sent an investigation of #5158 at this function
// and at zmodloadEnforce, both of which were already correct (#5206).
//
// **`-i` beside it means idempotent, and it is the one letter that does**
// (#4588). The letter is not "ignore errors": measured on zsh 5.9.2,
// 2026-09-26, `-i` changes nothing about a module that fails to load, a
// feature a module does not have, or `-lF` on a module that is not loaded yet
// — each still complains, with the same sentence and the same 1. What it
// changes is exactly the complaint that the module is *already in the state
// asked for*, and on the unload path that is "not loaded":
//
//	zmodload -u  zsh/zpty     no such module zsh/zpty, status 1
//	zmodload -us zsh/zpty     no such module zsh/zpty, status 1
//	zmodload -ui zsh/zpty     silent, status 0
//
// The first two rows are the control and they are what says this is keyed on
// the **letter** rather than on the condition: `-s` is the other quieting
// letter this builtin has and it does nothing here. The rows above, keyed the
// other way — `-i` held fixed while the operation moves — are what says it is
// not keyed on the letter alone. Both halves are needed, because a rule that
// silenced `-u` on its own would make a bare unload of a module nobody loaded
// look like a success, and every row of the grid says it is not.
//
// It is quiet **and** 0, not one or the other, and the status is per command
// rather than per module: `zmodload -ui a b` with neither loaded is 0.
func zmodloadUnload(r *interp.Runner, opts zmodloadOpts, modules []string) int {
	status := 0
	for _, m := range modules {
		if !containsWord(zmodloadLoaded(r), m) {
			if !opts.quietIf {
				r.Diagnosef("no such module %s\n", m)
				status = 1
			}
			continue
		}
		zmodloadSetLoaded(r, m, false)
		// Take the builtins out of the table. zmodloadEnforce with an empty
		// selection is exactly that, and reusing it is what keeps unloading
		// and deselecting one rule: whatever `-b:` means for a name, `-u`
		// means for all of them.
		zmodloadRelease(r, m)
		// The narrowing is deliberately *not* cleared here. It would be a
		// second rule saying what zmodloadEnabled's first line already says
		// — a module that is not loaded has nothing on — and the entry left
		// behind cannot be read by anything, because every reader goes
		// through that function. Clearing it as well passed every test with
		// the clearing removed, which is what a redundant rule looks like:
		// one notion of whose features these are, not two that can drift.
	}
	return status
}

// zmodloadExists is `-e`: ask whether the modules are loaded and say nothing.
// Every one of them must be, measured — `zmodload -e zsh/zutil zsh/nosuch`
// is 1 with `zsh/zutil` loaded.
func zmodloadExists(r *interp.Runner, modules []string) int {
	loaded := zmodloadLoaded(r)
	for _, m := range modules {
		if !containsWord(loaded, m) {
			return 1
		}
	}
	return 0
}

// zmodloadCrowds is the letters `-e` refuses to stand beside, and it is a
// measured list rather than "any other letter" (#4603).
//
// Measured 2026-09-26 on zsh 5.9.2, run `-f`, a letter at a time against
// `zmodload -e? zsh/main`:
//
//	-es   silent, 0            -eu   -e cannot be combined with other options, 1
//	-eF   the feature query    -eL   the same sentence, 1
//	-em   silent, 0            -ei   the same sentence, 1
//	-eA   silent, 0            -ed   the same sentence, 1
//	-el   -l is only allowed with -F, 1
//
// The left column is the control and is what makes this a list: a rule that
// refused every letter beside `-e` would take `-es` with it, and `-es` is a
// spelling both shells accept. `-m` and `-A` are letters this shell has not
// got, so they reach the not-implemented refusal before any of this; they are
// in the table because they are what says the accepted set is not just `-s`.
//
// `-l` is the one that has to be named rather than reasoned about: it is not
// in this set — `-el` reaches the rule about `-l` — and `-eli` is this
// sentence, so the check runs in front of that rule and lets `-l` through.
func zmodloadCrowds(opts zmodloadOpts) bool {
	return opts.unload || opts.commands || opts.quietIf || opts.depends
}

// zmodloadFeatureExists is `-Fe`: whether a module's features are in the
// state the operands name, said with a status and nothing else.
//
// Three readings of one operand, and the third is the one that makes this a
// query rather than a selection (#4599). Measured 2026-09-26 on zsh 5.9.2,
// run `-f`, with `zsh/zutil` loaded and `-b:zstyle` deselected:
//
//	zmodload -Fe zsh/zutil  b:zstyle   0    has the module got this feature
//	zmodload -Fe zsh/zutil +b:zstyle   1    is it on
//	zmodload -Fe zsh/zutil -b:zstyle   0    is it off
//
// so a **bare** name asks after the feature's existence and a **signed** one
// asks after its state. That is the opposite of zmodloadSpec's rule, where a
// bare name means `+` — measured for the selection and true there — and
// reading the operands with that rule is what made every row of this query
// agree by accident. This shell answered 0 to all four rows of the issue's
// table, including for a feature no module has, and row A was right for the
// wrong reason.
//
// The rest is measured the same way:
//
//   - A module that is **not loaded** is 1, whatever the operands.
//   - A module that supports no features at all is 1: `zmodload -Fe zsh/main`
//     is 1 where `zmodload -e zsh/main` is 0, and a loaded `zsh/complist` —
//     which supports features and has none — is 0.
//   - **No operands** is 0 for a loaded module, so the letters alone are
//     `-e`'s own question.
//   - Every operand must hold: `+p:EPOCHSECONDS -p:epochtime` is 1 with both
//     on, and a word that names no feature of the module is 1 whatever its
//     sign.
func zmodloadFeatureExists(r *interp.Runner, module string, specs []string) int {
	if !containsWord(zmodloadLoaded(r), module) || zmodloadFeatureless[module] {
		return 1
	}
	features := zmodloadFeatures[module]
	on := make(map[string]bool, len(features))
	for _, f := range zmodloadEnabled(r, module) {
		on[f] = true
	}
	for _, word := range specs {
		feature, want := zmodloadSpec(word)
		if !containsWord(features, feature) {
			return 1
		}
		if zmodloadSigned(word) && on[feature] != want {
			return 1
		}
	}
	return 0
}

// zmodloadSigned says whether an operand carried a sign, which is the half of
// a `-Fe` operand zmodloadSpec throws away. See zmodloadFeatureExists for why
// the distinction only exists on that path: everywhere else a bare name means
// `+`, measured, and there is nothing for this to tell apart.
func zmodloadSigned(word string) bool {
	return strings.HasPrefix(word, "+") || strings.HasPrefix(word, "-")
}

// zmodloadDependStore is the dependency table `-d` writes: an association
// from a module's name to the modules it depends on, joined by spaces, under
// a name no script can reach — the same idiom as zmodloadStore and cloned
// into a subshell for the same reason.
const zmodloadDependStore = ".zsh.zmodload.depends"

// zmodloadDepends is `-d`, which is four commands on one letter (#4449).
//
// Measured 2026-09-26 on zsh 5.9.2, run `-f`:
//
//	zmodload -d M dep…     declare, silently, 0
//	zmodload -d M          report M's dependencies as `M: dep dep`, 0
//	zmodload -d            report every module that has any, sorted by name
//	zmodload -Ld / -dL M   the same as the `zmodload -d M dep…` that made it
//	zmodload -ud M dep…    take those dependencies away
//	zmodload -ud M         take all of M's away
//	zmodload -ud           `what do you want to unload?`, 1
//
// The declare-and-report pair is what makes the letter discriminating: a `-d`
// that only reported would print nothing for a fresh module and agree with a
// fresh zsh, because a module with no declared dependency prints nothing in
// either shell.
//
// A declaration **adds** rather than replaces — measured, two `-d zsh/zle`
// commands naming different modules leave both — and it says nothing about
// whether either name is a module this shell has: `zmodload -d zsh/nosuchmod
// zsh/alsonot` is 0 and the pair is in the listing afterwards. So this is a
// table of names and not a claim about what will load.
//
// **The table this shell starts with is empty, and zsh's is not.** A fresh
// zsh reports seven rows — `zsh/zutil: zsh/complete` among them — which are
// facts about the module set it ships rather than about the dependency
// machinery, and two of the seven name modules this shell has no part of.
// Adopting them would put one module's fate in another's hands on the load
// path below, which is a measurement about *loading* and not the one this
// issue asked for; it stays out until somebody takes that question on.
func zmodloadDepends(r *interp.Runner, opts zmodloadOpts, args []string) int {
	if opts.unload {
		return zmodloadUndepend(r, args)
	}
	switch {
	case len(args) == 0:
		for _, m := range zmodloadDependNames(r) {
			zmodloadDependLine(r, opts, m)
		}
		return 0
	case len(args) == 1:
		zmodloadDependLine(r, opts, args[0])
		return 0
	}
	module, deps := args[0], args[1:]
	kept := zmodloadDependencies(r, module)
	for _, d := range deps {
		if !containsWord(kept, d) {
			kept = append(kept, d)
		}
	}
	zmodloadSetDependencies(r, module, kept)
	return 0
}

// zmodloadUndepend is `-ud`: a dependency taken back out of the table.
//
// A module on its own loses all of them, and a name that was never in the
// table is removed in silence at 0 — measured, `zmodload -ud zsh/a zsh/nosuch`
// is 0 with `zsh/a`'s other dependency left standing.
func zmodloadUndepend(r *interp.Runner, args []string) int {
	if len(args) == 0 {
		r.Diagnosef("what do you want to unload?\n")
		return 1
	}
	module, deps := args[0], args[1:]
	if len(deps) == 0 {
		zmodloadSetDependencies(r, module, nil)
		return 0
	}
	var kept []string
	for _, d := range zmodloadDependencies(r, module) {
		if !containsWord(deps, d) {
			kept = append(kept, d)
		}
	}
	zmodloadSetDependencies(r, module, kept)
	return 0
}

// zmodloadDependLine writes one module's row, in whichever of the two shapes
// the letters asked for, and writes nothing at all when the module has no
// dependencies — measured, `zmodload -d zsh/nodeps` and `zmodload -dL
// zsh/nodeps` are both silence at 0.
func zmodloadDependLine(r *interp.Runner, opts zmodloadOpts, module string) {
	deps := zmodloadDependencies(r, module)
	if len(deps) == 0 {
		return
	}
	if opts.commands {
		zmodloadPrintf(r, "zmodload -d %s %s\n", module, strings.Join(deps, " "))
		return
	}
	zmodloadPrintf(r, "%s: %s\n", module, strings.Join(deps, " "))
}

// zmodloadDependencies is what a module has been declared to depend on, in
// the order the declarations arrived — measured, a second `-d` appends rather
// than sorting.
func zmodloadDependencies(r *interp.Runner, module string) []string {
	table, ok := r.GetAssoc(zmodloadDependStore)
	if !ok {
		return nil
	}
	return strings.Fields(table[module])
}

// zmodloadSetDependencies records a module's dependencies, and takes its row
// out of the table when there are none left — so that the bare listing does
// not write a name with nothing after it.
func zmodloadSetDependencies(r *interp.Runner, module string, deps []string) {
	table, _ := r.GetAssoc(zmodloadDependStore)
	if table == nil {
		table = map[string]string{}
	}
	if len(deps) == 0 {
		delete(table, module)
	} else {
		table[module] = strings.Join(deps, " ")
	}
	r.SetAssoc(zmodloadDependStore, table)
}

// zmodloadDependNames is every module with a dependency, sorted — which is
// the order zsh's own listing is in, measured with four modules declared out
// of alphabetical order.
func zmodloadDependNames(r *interp.Runner) []string {
	table, ok := r.GetAssoc(zmodloadDependStore)
	if !ok {
		return nil
	}
	names := make([]string, 0, len(table))
	for m := range table {
		names = append(names, m)
	}
	sort.Strings(names)
	return names
}

// zmodloadListing is the bare form and `-L`: the loaded modules, as names or
// as the commands that would load them.
func zmodloadListing(r *interp.Runner, commands bool) int {
	for _, m := range zmodloadLoaded(r) {
		if commands {
			zmodloadPrintf(r, "zmodload %s\n", m)
			continue
		}
		zmodloadPrintf(r, "%s\n", m)
	}
	return 0
}

// zmodloadFeatureCommand is `-F`, and its three forms are three different
// commands sharing one letter: `-lF` lists a module's features, `-LF` writes
// the listing as the command that would reproduce it, and `-F` on its own
// **selects** which of them the module exposes.
//
// The third is what a plugin manager writes and what this builtin refused
// outright until #1619 — `zmodload -F zsh/stat b:zstat || return` and
// `zmodload -F zsh/parameter p:functions` are lines from two real ones, and
// `-F without -l is not implemented yet` is not an answer either can act on.
//
// **`-F` narrows the question rather than conjuring a feature.** A feature
// here is a builtin or a parameter this shell either has or has not, and
// `+zparseopts` cannot make one — which is why the letter looked
// unimplementable. But that is not what a caller writes it for: `zmodload -F
// zsh/complete b:compadd` is a script naming the one feature of six that it
// wants, and the answer to *that* is a question this shell can answer.
// Narrowing therefore moves the verdict, and moves it in the direction a
// script needs — `zmodload zsh/complete` is refused here for four conditions
// nobody can find, and the narrowed form does not have to be.
//
// And it takes a feature *away*: a module narrowed to one builtin leaves the
// others not callable, measured as `command not found` at 127 — see
// zmodloadEnforce, which is where that half lives. It was recorded and
// reported through `-lF` and not enforced, so a script that narrowed a module
// went on using what it had just switched off (#1635).
//
// The parameter half is not enforced. A deselected `p:functions` reads as
// empty in that shell rather than refusing, which is a different seam from
// the absent-parameter one, and is #1841.
func zmodloadFeatureCommand(r *interp.Runner, opts zmodloadOpts, args []string) int {
	if opts.commands && len(args) == 0 {
		// `-LF` alone is the whole shell's selection, one line per loaded
		// module that has features — measured, and the one form of `-F` that
		// does not want a module name. `-lF` alone is refused, which is the
		// asymmetry below and is also measured.
		for _, m := range zmodloadLoaded(r) {
			if len(zmodloadFeatures[m]) == 0 {
				continue
			}
			zmodloadFeatureListing(r, opts, m, nil)
		}
		return 0
	}
	if len(args) == 0 {
		// The operand is required by the letter and not by the builtin: a
		// bare `zmodload` with no letters at all is a listing and 0. Asked
		// before everything below so that the missing operand is what a bare
		// `-F` is told about, which is what zsh says too, and `-lF` and `-eF`
		// with nothing after them say the same. `-LF` is the exception and
		// is answered above.
		r.Diagnosef("-F requires a module name\n")
		return 1
	}
	module, specs := args[0], args[1:]
	if code, refused := zmodloadNameRefused(r, opts, module); refused {
		return code
	}
	if opts.list || opts.commands {
		return zmodloadFeatureListing(r, opts, module, specs)
	}
	return zmodloadSelect(r, opts, module, specs)
}

// zmodloadSelect is `-F` without a listing letter: load the module with the
// features named switched on, and the ones not named left as they were.
//
// The starting point is the whole of what makes this a selection rather than
// a set of deltas, and it depends on one thing — whether the module is loaded
// already. It is not, so `zmodload -F zsh/zutil b:zstyle` starts from nothing
// on and finishes with `zstyle` alone; it is, so `zmodload zsh/zutil;
// zmodload -F zsh/zutil -b:zparseopts` starts from all four and finishes with
// three. Both measured, and zmodloadEnabled is where the two answers live.
//
// Nothing is applied until every operand has been checked, which is measured
// and is the difference between a refusal and a half-loaded module.
func zmodloadSelect(r *interp.Runner, opts zmodloadOpts, module string, specs []string) int {
	features, known := zmodloadFeatures[module]
	switch {
	case !known:
		// The same sentence a plain load gives, because it is the same fact
		// about the same module: this shell has no part of it. `-s` silences
		// it there and here.
		if !opts.silent {
			r.DiagnoseAsTheShellf("failed to load module `%s': not implemented yet\n", module)
		}
		return 1
	case zmodloadFeatureless[module]:
		// `zsh/main`, which is loaded and has nothing to select from.
		// Measured as the shell speaking rather than the builtin, which is
		// the other way round from the `-lF` listing's identical sentence —
		// so the two paths keep their own locations.
		//
		// The test is the featureless set rather than an empty feature list,
		// because `zsh/complist` has an empty list and is not this case:
		// measured, `zmodload -F zsh/complist` loads it at 0.
		r.DiagnoseAsTheShellf("module `%s' does not support features\n", module)
		return 1
	}
	if bad, ok := zmodloadCheckSpecs(module, specs); !ok {
		r.DiagnoseAsTheShellf("module `%s' has no such feature: `%s'\n", module, bad)
		return 1
	}
	on := make(map[string]bool, len(features))
	for _, f := range zmodloadEnabled(r, module) {
		on[f] = true
	}
	for _, word := range specs {
		feature, enable := zmodloadSpec(word)
		// Last spec wins: measured, `+b:zstyle -b:zstyle` leaves it off.
		on[feature] = enable
	}
	// In the table's order, which is the order `-lF` writes and the order
	// `-LF` replays, so a selection reads against the listing it produces.
	selected := make([]string, 0, len(features))
	for _, f := range features {
		if on[f] {
			selected = append(selected, f)
		}
	}
	if missing := zmodloadMissing(r, selected, zmodloadNamed(specs)); len(missing) > 0 {
		if !opts.silent {
			r.DiagnoseAsTheShellf("failed to load module `%s': %s\n",
				module, zmodloadShortfall(missing, len(selected)))
		}
		return 1
	}
	// A `p:` feature the script has since taken the name of will not go
	// back, and the rest of the line still does. See zmodloadRestorable.
	selected, code := zmodloadRestorable(r, module, selected)
	zmodloadNarrow(r, module, selected)
	zmodloadSetLoaded(r, module, true)
	zmodloadRefersToItsParameters(r, module)
	return code
}

// zmodloadFeatureListing is `-lF` and `-LF`: what a module exposes now, as a
// list of features or as the command that would reproduce it.
//
// A module that is not loaded has no features to list — measured, `module
// 'zsh/zutil' is not yet loaded` and 1, with the builtin named in the
// location, which is where this shell puts it. `zsh/main` reaches that same
// refusal in zsh for a different stated reason; here it is refused for having
// no features to list, which is the same answer and one rule.
//
// The operands after the module are a filter, and they are compared to the
// feature names *as written*. So a bare `b:zstyle` narrows the listing to one
// line and a signed `+b:zstyle` narrows it to none, which is measured and
// looks like a slip until the two rules are separated: the sign is stripped to
// decide whether the operand names a feature at all, and is not stripped again
// to decide which lines it matches.
func zmodloadFeatureListing(r *interp.Runner, opts zmodloadOpts, module string, filters []string) int {
	features := zmodloadFeatures[module]
	switch {
	case !containsWord(zmodloadLoaded(r), module):
		r.Diagnosef("module `%s' is not yet loaded\n", module)
		return 1
	case zmodloadFeatureless[module]:
		// Loaded and with nothing to list, which is `zsh/main` and its
		// own measured sentence rather than the one above. A loaded
		// `zsh/complist` is the other empty list and falls through to write
		// no lines at status 0, which is measured.
		r.Diagnosef("module `%s' does not support features\n", module)
		return 1
	}
	if bad, ok := zmodloadCheckSpecs(module, filters); !ok {
		r.Diagnosef("module `%s' has no such feature: `%s'\n", module, bad)
		return 1
	}
	on := make(map[string]bool, len(features))
	for _, f := range zmodloadEnabled(r, module) {
		on[f] = true
	}
	if opts.commands {
		line := "zmodload -F " + module
		var words []string
		for _, f := range features {
			if on[f] && (len(filters) == 0 || containsWord(filters, f)) {
				line += " " + f
				words = append(words, f)
			}
		}
		if zmodloadFeatureParameterFill(r, opts, words) {
			// `-P` with `-L`: the words this command line carries after the
			// module name, which is the listing without its signs and
			// without the disabled features. See
			// zmodloadFeatureParameterRefusal.
			return 0
		}
		// With a newline, which zsh writes only when the last feature in the
		// module's list happens to be one of the enabled ones — measured
		// byte for byte, and a line that ends in a space and stops is not a
		// behavior to reproduce. It is the one place here that answers what
		// zsh meant rather than what it did.
		zmodloadPrintf(r, "%s\n", line)
		return 0
	}
	var lines []string
	for _, f := range features {
		if len(filters) > 0 && !containsWord(filters, f) {
			continue
		}
		sign := "-"
		if on[f] {
			sign = "+"
		}
		lines = append(lines, sign+f)
	}
	if zmodloadFeatureParameterFill(r, opts, lines) {
		// `-P` with `-l`: the signed names, which is exactly what this
		// listing writes one to a line.
		return 0
	}
	for _, line := range lines {
		zmodloadPrintf(r, "%s\n", line)
	}
	return 0
}

func zmodloadPrintf(r *interp.Runner, format string, args ...any) {
	_, _ = fmt.Fprintf(r.Out(), format, args...)
}

// zmodloadShortfall says what a module is short of, and it is two sentences
// rather than one because a module can be short of three features or of
// thirty-three.
//
// Naming them is the honest-refusal convention and it is what a person can
// act on — `zparseopts` and two others is a to-do list. Thirty-three names on
// one line is not: `zsh/parameter` names thirty-three features, all of them
// parameters, and none of them are here. So beyond a handful the count speaks
// instead, and it still says the two numbers that matter — how much is
// missing and how much there is — which is the difference between a module
// this shell has part of and one it has none of.
func zmodloadShortfall(missing []string, total int) string {
	if len(missing) <= zmodloadNamedShortfall {
		return joinNames(missing) + " " + isOrAre(len(missing)) + " not implemented yet"
	}
	return fmt.Sprintf("%d of its %d features are not implemented yet", len(missing), total)
}

// zmodloadNamedShortfall is how many missing features are named one by one
// before the count speaks for them.
//
// Six, measured against the table: every module this shell has *part* of
// names four or fewer — `zsh/zutil` four, `zsh/zle` three, `zsh/terminfo`
// and `zsh/termcap` two — so a module with a gap is always named in full.
//
// **Nothing in the table reaches the count today**, and that is worth writing
// down rather than deleting the branch over. `zsh/parameter` was the one that
// did — twenty-eight missing parameters on one line is not something anyone
// can read — and since #1146 those twenty-eight refuse by name instead, so it
// loads and is short of nothing. The rule it settles is still the right one
// for the next large module, and dropping it would mean rediscovering that a
// thirty-name refusal is unreadable. A mutant that lowers this number
// survives; that is the shape of a rule with nothing left to apply it to, and
// it is noted rather than papered over — the same call zmodloadLoaded's sort
// makes a few lines up.
const zmodloadNamedShortfall = 6

// joinNames writes a list of names the way a sentence does: commas between
// all but the last two and `and` before the last, so a refusal naming three
// missing builtins reads as a sentence rather than as a slice.
func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// isOrAre agrees the verb with the list joinNames wrote.
func isOrAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// zshWithdrawnPlainNames is which of a module's builtin names this runner
// registers withdrawn. Each module answers for itself, beside its own
// registration, so the two cannot drift apart.
func zshWithdrawnPlainNames(module string) []string {
	switch module {
	case "zsh/files":
		return files.PlainNames()
	case "zsh/stat":
		return statPlainNames()
	}
	return nil
}

// zmodloadRefersToItsParameters is the load counting as a reference to every
// parameter the module names.
//
// These parameters arrive on the script's first reference — see
// deferredparameters.go — and an explicit load is one, which is measured
// rather than reasoned from what a load "ought" to mean. zsh 5.9.2, 2026-09-27,
// from a script file, in a shell that has read none of the names:
//
//	zmodload zsh/parameter; unset funcstack      read-only variable: funcstack
//	unset funcstack                              silent 0
//	zmodload zsh/zleparameter; unset widgets     read-only variable: widgets
//
// The **listing** is a separate question and this does not settle it: after
// the same `zmodload zsh/parameter`, `typeset -p builtins` still writes
// nothing there while `typeset -p keymaps` after `zmodload zsh/zleparameter`
// writes its row. That split is not materialization and is #4864's, so what
// is modeled here is the arrival and nothing else.
func zmodloadRefersToItsParameters(r *interp.Runner, module string) {
	// And, before any of that, the parameters that do not exist at all until
	// this load: a module whose own declaration names no autoloadable
	// parameter brings its names into being here rather than at startup.
	// Ahead of the arrival below because a name that is not registered has
	// nothing to arrive — see gatedparameters.go (#4922).
	installGatedParameters(r, module)
	for _, feature := range zmodloadFeatures[module] {
		if name, ok := strings.CutPrefix(feature, "p:"); ok {
			r.ReferToParameter(name)
		}
	}
}

// `-P name` is **where a feature listing goes**: the features fill that array
// instead of being written to standard output.
//
// It is a redirection of a listing that already exists rather than a second
// format, which is what the two refusals say — the letter means nothing
// without the listing it redirects, and it says so twice, in a measured
// order. Measured 2026-09-28 on zsh 5.9.2 under `-f` from a script file:
//
//	zmodload -P p zsh/zutil       -P is only allowed with -F          1
//	zmodload -L -P p              -P is only allowed with -F          1
//	zmodload -F -P p zsh/zutil    -P can only be used with -l or -L   1
//
// `-F` is asked about first, so `-L -P p` — which has one of the two the
// second sentence names — still reports the first. Both are status 1.
//
// **The array is the listing's own words, and the two listings differ.**
// After `zmodload zsh/zutil`:
//
//	zmodload -F -l -P p zsh/zutil   p=(+b:zformat +b:zparseopts +b:zregexparse +b:zstyle)
//	zmodload -F -L -P q zsh/zutil   q=(b:zformat b:zparseopts b:zregexparse b:zstyle)
//
// `-l` puts the signed feature names, which is exactly what it writes one to a
// line. `-L` puts the words its command line carries **after the module
// name** — so the signs are off and a *disabled* feature is not there at all:
// with `-F zsh/zutil -b:zstyle` first, `-l` gives four elements with a `-` on
// the last and `-L` gives three. So this is the same split the two listings
// already have, read through the array rather than through the output.
//
// The array is replaced wholesale, an operand after the module still filters
// it, and a module that is not loaded is the listing's own refusal with the
// array left alone.
func zmodloadFeatureParameterRefusal(r *interp.Runner, opts zmodloadOpts) int {
	if opts.param == "" {
		return 0
	}
	if !opts.features {
		r.Diagnosef("-P is only allowed with -F\n")
		return 1
	}
	if !opts.list && !opts.commands {
		r.Diagnosef("-P can only be used with -l or -L\n")
		return 1
	}
	if !isIdentifier(opts.param) {
		// A name nothing may be stored under, and the one complaint this
		// builtin makes that carries **no builtin name** and ends the
		// script. Measured 2026-09-28: `zmodload -F -l -P 1bad zsh/zutil` is
		// `z.zsh:7: not an identifier: 1bad` — the bare location the
		// assignment machinery uses rather than the `z.zsh:zmodload:7:`
		// every other refusal here carries — and nothing after it runs.
		//
		// The fatality is the half a `$?` cannot see and is the half that
		// matters: a script that wrote a bad name and carried on would go
		// on to read an array nothing filled. It is reproduced.
		//
		// **The bare location is not**, and that is recorded rather than
		// left to be found: every complaint a registered builtin makes here
		// is located at the builtin, so this one reads
		// `z.zsh:zmodload:7: not an identifier: 1bad`. Writing a line with
		// no builtin name in it is not something a dialect can ask for —
		// there is no seam for it — and inventing one for a single refusal
		// would be a second location machinery beside the one every other
		// sentence in this file goes through.
		r.RefuseBuiltinUsagef("", "not an identifier: %s\n", opts.param)
		return r.ExitStatus()
	}
	return 0
}

// zmodloadFeatureParameterFill puts a listing's lines into the array `-P`
// named, and reports whether it did — false for a call that never wrote the
// letter, which is every other call.
func zmodloadFeatureParameterFill(r *interp.Runner, opts zmodloadOpts, words []string) bool {
	if opts.param == "" {
		return false
	}
	r.SetArray(opts.param, words)
	return true
}

// nearColorsLoaded says `zsh/nearcolor` is loaded, which is what makes this
// shell write a hex triplet as the nearest palette color. Measured on zsh
// 5.9.2: `print -P '%F{#ff0000}x'` is `ESC[38;2;255;0;0m` before
// `zmodload zsh/nearcolor` and `ESC[38;5;196m` after it, and a
// `region_highlight` element's `fg=#ff0000` reads back `fg=196`.
func nearColorsLoaded(r *interp.Runner) bool {
	return containsWord(zmodloadLoaded(r), "zsh/nearcolor")
}

// nearColorCount is what interp.Runner.SetNearestColors asks: 0 where
// `zsh/nearcolor` is not loaded, and otherwise the terminal's own count of
// colors, read from the stored reading of its description without moving
// the shell's terminal setup (see terminalsetup.go) — and -1, which interp
// maps onto no palette, where the description has no count. Measured on
// zsh 5.9.2: which palette a triplet lands in follows `$TERM` (#5496).
func nearColorCount(r *interp.Runner, tables *capabilityTables) int {
	if !nearColorsLoaded(r) {
		return 0
	}
	stored, _ := tables.readings(r)
	n, err := strconv.Atoi(stored.terminfo["colors"].Str)
	if err != nil || n <= 0 {
		return -1
	}
	return n
}
