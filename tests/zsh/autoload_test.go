// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `autoload`, measured against zsh 5.9.2 (2026-09-06) under `env -i` with a
// scratch HOME and no startup files.

// fpathDir makes a directory of autoloadable files and returns its path.
func fpathDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The whole of the ordinary use: the declaration is silent and 0, **the name
// is a function at once**, and the call is what reads the file. The file's
// contents are the function's *body*, so its `$*` is the call's arguments.
func TestAutoloadDefinesTheNameAtOnceAndReadsTheFileOnTheCall(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"myfunc": `print -r -- "myfunc ran with [$*]"`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -Uz myfunc
print -r -- "1 decl st=$?"
whence -w myfunc
myfunc a b
print -r -- "2 call st=$?"
myfunc again
typeset -f myfunc`)
	want := "1 decl st=0\nmyfunc: function\nmyfunc ran with [a b]\n2 call st=0\n" +
		"myfunc ran with [again]\n" +
		"myfunc () {\n\tprint -r -- \"myfunc ran with [$*]\"\n}\n"
	if out != want || st != 0 {
		t.Errorf("autoload = %q (status %d), want %q", out, st, want)
	}
}

// A name whose file is not on `$fpath` fails **at the call**, not at the
// declaration — which is the whole shape of the builtin and the thing a
// resolve-now implementation would get wrong while passing every other line.
//
// And the failure is located at the call as well as timed by it: line 4 is
// where `nosuchfn` is written, and the stub that did the looking is not a
// frame anybody can open (#1994).
func TestAutoloadFailsAtTheCallAndNotAtTheDeclaration(t *testing.T) {
	t.Parallel()
	out, st := runZsh(t, t.TempDir(), `fpath=()
autoload -Uz nosuchfn
print -r -- "decl st=$?"
nosuchfn 2>&1
print -r -- "call st=$?"`)
	want := "decl st=0\nzsh:4: nosuchfn: function definition file not found\ncall st=1\n"
	if out != want || st != 0 {
		t.Errorf("a missing file = %q (status %d), want %q", out, st, want)
	}
}

// `$fpath` is searched in order and the first file wins.
func TestAutoloadTakesTheFirstFileOnFpath(t *testing.T) {
	t.Parallel()
	first := fpathDir(t, map[string]string{"pick": `print -r -- FIRST`})
	second := fpathDir(t, map[string]string{"pick": `print -r -- SECOND`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+first+` `+second+`)
autoload -Uz pick
pick`)
	if out != "FIRST\n" || st != 0 {
		t.Errorf("the fpath order = %q (status %d), want %q", out, st, "FIRST\n")
	}
	out, st = runZsh(t, t.TempDir(), `fpath=(`+second+` `+first+`)
autoload -Uz pick
pick`)
	if out != "SECOND\n" || st != 0 {
		t.Errorf("the fpath order reversed = %q (status %d), want %q", out, st, "SECOND\n")
	}
}

// A directory on `$fpath` that has no such file is a search that goes on
// rather than a failure, which is what makes a stale entry harmless.
func TestAutoloadWalksPastADirectoryWithoutTheFile(t *testing.T) {
	t.Parallel()
	empty := t.TempDir()
	realPath := fpathDir(t, map[string]string{"later": `print -r -- FOUND`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+empty+` /nonexistent-dir `+realPath+`)
autoload -Uz later
later`)
	if out != "FOUND\n" || st != 0 {
		t.Errorf("a stale fpath entry = %q (status %d), want %q", out, st, "FOUND\n")
	}
}

// `+X` resolves now and does **not** run, which is the difference between the
// two signs of the same letter.
func TestPlusXResolvesWithoutRunning(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"noisy": `print -r -- RAN`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -Uz noisy
autoload +X noisy
print -r -- "resolved st=$?"
typeset -f noisy
noisy`)
	want := "resolved st=0\nnoisy () {\n\tprint -r -- RAN\n}\nRAN\n"
	if out != want || st != 0 {
		t.Errorf("+X = %q (status %d), want %q", out, st, want)
	}
}

// The two signs are two commands rather than one with a flag, and the four
// answers say so: `+X` with nothing is silence and 0, `-X` with nothing is
// `bad autoload`, `-X` with a *name* is `bad autoload` too — it never takes
// one — and `+X` with a name it cannot find is the not-found message.
//
// `bad autoload` **ends the script**, so the two `-X` lines are each inside a
// subshell, which gives up the subshell alone, and the last line is one at the
// top level that nothing after it survives. Measured on zsh 5.9.2
// (2026-10-03) with this script byte for byte: the same eight lines and an
// exit of 1. This shell reported and ran on until then.
func TestTheTwoSignsOfXAreTwoCommands(t *testing.T) {
	t.Parallel()
	out, st := runZsh(t, t.TempDir(), `fpath=()
autoload +X
print -r -- "1 plus-none st=$?"
( autoload -X ) 2>&1
print -r -- "2 minus-none st=$?"
( autoload -X foo ) 2>&1
print -r -- "3 minus-name st=$?"
autoload +X missing 2>&1
print -r -- "4 plus-missing st=$?"
autoload -X 2>&1
print -r -- "5 never"`)
	want := "1 plus-none st=0\n" +
		"zsh:autoload:4: bad autoload\n2 minus-none st=1\n" +
		"zsh:autoload:6: bad autoload\n3 minus-name st=1\n" +
		"zsh:8: missing: function definition file not found\n4 plus-missing st=1\n" +
		"zsh:autoload:10: bad autoload\n"
	if out != want || st != 1 {
		t.Errorf("the two signs = %q (status %d), want %q at 1", out, st, want)
	}
}

// `-X` acts on the function it is running inside, which is what the stub
// uses and what makes it work from a hand-written function too — and it
// **runs** what it loaded, on the same call.
//
// Both halves, because for a long time only the first one happened: the name
// was redefined and the body never ran, so `LOADED` was missing and the
// builtin still answered 0. That is the whole of #1580. The stub every
// plugin loader writes is `builtin autoload -X` and nothing else, so a `-X`
// that only redefines makes every function loaded through one a no-op that
// reports success — and the loader above it reads the silence as a refusal.
//
// The line after it still runs, with `$?` holding what the body returned.
// So `-X` is not a return: it is a load, a call, and a status.
func TestMinusXResolvesTheFunctionItIsInsideAndRunsIt(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"inner": `print -r -- LOADED`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
inner() { builtin autoload -X; print -r -- "after st=$?"; }
inner
typeset -f inner`)
	want := "LOADED\nafter st=0\ninner () {\n\tprint -r -- LOADED\n}\n"
	if out != want || st != 0 {
		t.Errorf("-X inside a function = %q (status %d), want %q", out, st, want)
	}
}

// The loaded body is called with the *replaced* function's arguments, and
// its status is what the builtin answers.
//
// The arguments are the half a plausible fix drops: `-X` takes no operands of
// its own, so there is nothing in the builtin's own words to pass on and the
// positional parameters have to come from the call being replaced. A body run
// with no arguments looks right in every test that does not print `$*`.
func TestMinusXRunsTheBodyWithTheCallsArgumentsAndStatus(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{
		"inner": "print -r -- \"BODY [$*] n=$#\"\nreturn 7\n",
	})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
inner() { builtin autoload -X; print -r -- "after st=$?"; }
inner a "b c"
print -r -- "call st=$?"`)
	want := "BODY [a b c] n=2\nafter st=7\ncall st=0\n"
	if out != want || st != 0 {
		t.Errorf("-X arguments = %q (status %d), want %q", out, st, want)
	}
}

// The call is nested inside the function it replaced rather than a rewinding
// of it, which is visible in the scope: a `local` the stub set before the
// `-X` is readable from the loaded body.
//
// Measured on zsh 5.9.2, and it is the difference between calling the new
// definition from where the builtin stands and unwinding to the caller first.
// A fix that did the second answers everything above identically and this one
// with an empty value.
func TestMinusXRunsTheBodyInsideTheStubsScope(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"inner": `print -r -- "sees [$secret]"`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
inner() { local secret=hidden; builtin autoload -X; }
inner`)
	want := "sees [hidden]\n"
	if out != want || st != 0 {
		t.Errorf("-X scope = %q (status %d), want %q", out, st, want)
	}
}

// A file that is found but is not a body this shell can read gets its own
// complaint, not "not found" — saying otherwise would send somebody looking
// for a file that is right there.
//
// The parse error itself, as zsh 5.9.2 writes it — `badfn:1: parse error
// near 'fi'` — at the function's name and the file's own line (#5148).
func TestAFileThatIsNotAFunctionBodyIsItsOwnComplaint(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"badfn": "if then fi fi\n"})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -Uz badfn
badfn 2>&1
print -r -- "call st=$?"`)
	want := "badfn:1: parse error near `fi'\ncall st=1\n"
	if out != want || st != 0 {
		t.Errorf("a bad body = %q (status %d), want %q", out, st, want)
	}
}

// `-X` acts on the **innermost** function, not the outermost. One frame deep
// cannot tell the two apart, and this is the shape that can: `inner` called
// from `outer` must replace `inner`. Walking the call stack the wrong way
// round replaced the *caller* with the callee's file, and nothing caught it —
// the generated stub uses `+X NAME` and never comes through that path, so
// only a hand-written `-X` reaches it.
//
// `INNER` is printed because the replacement is followed by a call — see
// TestMinusXResolvesTheFunctionItIsInsideAndRunsIt — so this row says which
// function was replaced *and* that the right one ran.
func TestMinusXResolvesTheInnermostFunction(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"inner": `print -r -- INNER`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
inner() { builtin autoload -X; print -r -- "after st=$?"; }
outer() { inner; }
outer
typeset -f inner
typeset -f outer`)
	want := "INNER\nafter st=0\n" +
		"inner () {\n\tprint -r -- INNER\n}\n" +
		"outer () {\n\tinner\n}\n"
	if out != want || st != 0 {
		t.Errorf("a nested -X = %q (status %d), want %q", out, st, want)
	}
}

// The bare form lists the names still waiting, and only those: a name that
// has been called is an ordinary function and this builtin has nothing left
// to say about it.
func TestBareAutoloadListsOnlyTheNamesStillWaiting(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"loaded": `print -r -- x`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -Uz loaded pending
loaded >/dev/null
plainfn() { print -r -- p; }
autoload`)
	if st != 0 {
		t.Fatalf("status = %d, want 0", st)
	}
	if !strings.Contains(out, "pending () {") {
		t.Errorf("got %q, want the waiting name listed", out)
	}
	for _, unwanted := range []string{"loaded () {", "plainfn () {"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("%q in %q, want only the names still waiting", unwanted, out)
		}
	}
}

// The letters. `-U` and `-z` are accepted and change nothing — an autoloaded
// file is parsed with this shell's own grammar either way, and every real
// script writes them. The letters zsh has and this shell does not are named as
// missing, and the rest are `bad option`. `-k` has left the missing ones: the
// ksh style is built (#5140), and its rows are in autoloadksh_test.go.
func TestAutoloadLetters(t *testing.T) {
	t.Parallel()
	out, _ := runZsh(t, t.TempDir(), `autoload -Uz ok1 2>&1
print -r -- "1 Uz st=$?"
autoload -t f 2>&1
print -r -- "2 t st=$?"
autoload -k f 2>&1
print -r -- "3 k st=$?"
autoload -w f 2>&1
print -r -- "4 w st=$?"
autoload -Q f 2>&1
print -r -- "5 Q st=$?"`)
	want := "1 Uz st=0\n" +
		"zsh:autoload:3: -t is not implemented yet\n2 t st=1\n" +
		"3 k st=0\n" +
		"zsh:autoload:7: -w is not implemented yet\n4 w st=1\n" +
		"zsh:autoload:9: bad option: -Q\n5 Q st=1\n"
	if out != want {
		t.Errorf("the letters = %q, want %q", out, want)
	}
}

// An absolute path as the name declares its base name, and the path itself
// is no function: called by the path it is the file, which is not executable
// here, so `permission denied` at 126; called by the base name it runs, with
// `$fpath` emptied, under all three letters — `-R` included, which resolves
// at the declaration and finds the file. Measured 2026-10-02 on zsh 5.9.2
// (#5392). This test used to say the absolute form was refused like the
// relative one (#1999); the measurement behind that was of a relative path,
// and the relative half is still refused — see
// TestAutoloadOfAnAbsolutePathDefinesItsBaseName.
func TestAnAbsoluteAutoloadPathIsNoFunctionButItsBaseNameIs(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"direct": `print -r -- BYPATH`})
	path := filepath.Join(fp, "direct")
	for _, letters := range []string{"-Uz", "-rUz", "-RUz"} {
		t.Run(letters, func(t *testing.T) {
			out, _ := runZsh(t, t.TempDir(), `fpath=()
autoload `+letters+` `+path+`
`+path+` 2>/dev/null; print -r -- "path st=$?"
direct`)
			if want := "path st=126\nBYPATH\n"; out != want {
				t.Errorf("%s = %q, want %q", letters, out, want)
			}
		})
	}
}

// The two autoload *styles* on one line. `-z` is zsh's and `-k` is ksh's, and
// zsh refuses the pair before it says anything about either letter — which is
// what a caller sees, because `add-zsh-hook` hands its letters straight to
// `autoload`. Measured 2026-09-12 on zsh 5.9.2 (#2149).
func TestAutoloadRefusesTheTwoStylesTogether(t *testing.T) {
	t.Parallel()
	out, _ := runZsh(t, t.TempDir(), `autoload -k kf 2>&1
print -r -- "1 k st=$?"
autoload -Uzk kf 2>&1
print -r -- "2 Uzk st=$?"
autoload -zk kf 2>&1
print -r -- "3 zk st=$?"
autoload -kz kf 2>&1
print -r -- "4 kz st=$?"
autoload -kU kf 2>&1
print -r -- "5 kU st=$?"`)
	// The first and last rows are zsh's own answers, which this test's
	// comment always recorded and which this shell gives now that `-k` is
	// built rather than refused by name (#5140).
	want := "1 k st=0\n" +
		"zsh:autoload:3: invalid option(s)\n2 Uzk st=1\n" +
		"zsh:autoload:5: invalid option(s)\n3 zk st=1\n" +
		"zsh:autoload:7: invalid option(s)\n4 kz st=1\n" +
		"5 kU st=0\n"
	if out != want {
		t.Errorf("the two styles = %q, want %q", out, want)
	}
}

// The line a plugin manager writes, in the shape it writes it — and the one
// that cost two diagnostics, because the refused declaration was followed by
// a call to a name nothing had defined.
func TestTheDeclarationAndCallAPluginManagerWrites(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{
		"is-at-least": `[[ $1 == 5.1 ]] && return 0; return 1`,
	})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
builtin autoload -Uz is-at-least
is-at-least 5.1 && print -r -- NEW || print -r -- OLD`)
	if out != "NEW\n" || st != 0 {
		t.Errorf("the plugin manager's two lines = %q (status %d), want %q", out, st, "NEW\n")
	}
}

// A name that is already a function is left alone — measured 2026-09-07
// against zsh 5.9.2 under `env -i` and `-f`.
//
// It is the second reason a stock function fails to autoload, and it was found
// while measuring the first (#1250). A real startup file declares a name it
// may already have: a plugin manager writes `builtin autoload -Uz is-at-least`
// and runs it again on every reload, and this shell answered the second
// declaration by replacing the working function with a stub — so the *next*
// call said `function definition file not found` about a function that was
// right there. The stub is the record, so writing one over a real body is not
// a note about the name, it is losing it.
//
// Three observables in one script, because they are three ways to be wrong:
// the body survives, the declaration is still 0, and the name is gone from the
// bare listing — a shell that kept the record while keeping the body would
// pass the first two and list a function it had not marked.
func TestAutoloadLeavesAFunctionThatIsAlreadyDefined(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"myfunc": `print -r -- "from the file"`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
myfunc() { print -r -- "the body it already had" }
autoload -Uz myfunc
print -r -- "decl st=$?"
myfunc
print -r -- "call st=$?"
autoload
print -r -- "listing ends"`)
	want := "decl st=0\nthe body it already had\ncall st=0\nlisting ends\n"
	if out != want || st != 0 {
		t.Errorf("a redundant declaration = %q (status %d), want %q", out, st, want)
	}
}

// And `+X` on such a name refuses rather than resolving over it: status 1,
// nothing on either stream, and the body still the one it had.
//
// Silent because that is what was measured, and a status because `+X` was
// asked to do something and did not. Only the plus sign asks this — `-X` is
// the opposite case by construction, since the function it replaces is the one
// it is running inside and that always has a body.
func TestResolveNowRefusesAFunctionThatIsAlreadyDefined(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"myfunc": `print -r -- "from the file"`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
myfunc() { print -r -- "the body it already had" }
autoload -Uz +X myfunc 2>&1
print -r -- "resolve st=$?"
myfunc`)
	want := "resolve st=1\nthe body it already had\n"
	if out != want || st != 0 {
		t.Errorf("+X over a definition = %q (status %d), want %q", out, st, want)
	}
}

// `-r` searches `$fpath` at the **declaration** and fixes the path, where a
// plain declaration searches at the call. Rewriting `$fpath` in between is
// what tells the two apart, and it is the whole reason the letter cannot be
// accepted and ignored: a plugin manager that moves `$fpath` between
// declaring a name and calling it means the earlier file.
func TestDashRFixesThePathAtTheDeclaration(t *testing.T) {
	t.Parallel()
	first := fpathDir(t, map[string]string{"f": `print -r -- FIRST`})
	second := fpathDir(t, map[string]string{"f": `print -r -- SECOND`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+first+`)
autoload -r f
print -r -- "decl st=$?"
fpath=(`+second+`)
f`)
	want := "decl st=0\nFIRST\n"
	if out != want || st != 0 {
		t.Errorf("-r across an fpath swap = %q (status %d), want %q", out, st, want)
	}
	out, st = runZsh(t, t.TempDir(), `fpath=(`+first+`)
autoload f
fpath=(`+second+`)
f`)
	if out != "SECOND\n" || st != 0 {
		t.Errorf("a plain declaration across the same swap = %q (status %d), want %q", out, st, "SECOND\n")
	}
}

// What `-r` fixes is the *path*, not the contents: the file is still read at
// the call, so an edit made after the declaration is the body that runs.
func TestDashRFixesThePathAndNotTheContents(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"f": `print -r -- ORIGINAL`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -r f
print -r -- 'print -r -- EDITED' > `+filepath.Join(fp, "f")+`
f`)
	if out != "EDITED\n" || st != 0 {
		t.Errorf("an edit after -r = %q (status %d), want %q", out, st, "EDITED\n")
	}
}

// And fixed with no search left behind it: emptying `$fpath` outright
// between the declaration and the call changes nothing, because there is no
// second search to come up empty.
//
// zsh goes one further than this can — a fixed path whose *file* has been
// deleted is `function definition file not found` with a perfectly good
// replacement earlier on `$fpath`, rather than a fallback to it — but
// deleting a file mid-script wants an external command and this harness runs
// no external commands. The measurement is recorded on autoloadFixPath; what
// is asserted here is the half of it this harness can say.
func TestAFixedPathNeedsNoFurtherSearch(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"g": `print -r -- FIXED`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -r g
fpath=()
g
print -r -- "call st=$?"`)
	want := "FIXED\ncall st=0\n"
	if out != want || st != 0 {
		t.Errorf("a fixed path with $fpath emptied = %q (status %d), want %q", out, st, want)
	}
}

// A name `-r` cannot resolve is **not** fixed, and the letter says nothing
// about it: what is left behind is an ordinary deferred autoload, which the
// call then resolves against whatever `$fpath` says by then.
func TestDashRIsSilentAboutANameItCannotResolve(t *testing.T) {
	t.Parallel()
	later := fpathDir(t, map[string]string{"f": `print -r -- LATER`})
	out, st := runZsh(t, t.TempDir(), `fpath=()
autoload -r f
print -r -- "decl st=$?"
fpath=(`+later+`)
f`)
	want := "decl st=0\nLATER\n"
	if out != want || st != 0 {
		t.Errorf("-r on an unresolvable name = %q (status %d), want %q", out, st, want)
	}
}

// `-R` is the same declaration with that failure reported, at the
// declaration and about the function rather than the builtin.
func TestDashRCapitalReportsANameItCannotResolve(t *testing.T) {
	t.Parallel()
	out, st := runZsh(t, t.TempDir(), `fpath=()
autoload -R nosuchfn 2>&1
print -r -- "decl st=$?"`)
	want := "zsh:2: nosuchfn: function definition file not found\ndecl st=1\n"
	if out != want || st != 0 {
		t.Errorf("-R on an unresolvable name = %q (status %d), want %q", out, st, want)
	}
}

// A plain declaration after a `-r` one says "search at the call" and is
// taken at its word — the earlier fixed path does not go on answering.
func TestAPlainDeclarationForgetsAFixedPath(t *testing.T) {
	t.Parallel()
	first := fpathDir(t, map[string]string{"f": `print -r -- FIRST`})
	second := fpathDir(t, map[string]string{"f": `print -r -- SECOND`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+first+`)
autoload -r f
unfunction f
autoload f
fpath=(`+second+`)
f`)
	if out != "SECOND\n" || st != 0 {
		t.Errorf("a plain declaration after -r = %q (status %d), want %q", out, st, "SECOND\n")
	}
}

// The stub is **the letters the declaration was given, recorded** — the same
// builtin, acting on the function it is running inside — with `# undefined`
// above it, which is the shell saying what the function is rather than a
// comment in its body.
//
// Measured 2026-09-10 on zsh 5.9.2. Three names in one row because the shape
// of the wrong answer is a stub that says the same thing whatever it was
// asked for: a plain declaration is a bare `-X`, `-Uz` is `-XUz`, and the
// order is zsh's canonical one rather than the one that was written.
func TestAStubListsAsTheLettersItWasGiven(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"af": `print A`, "bf": `print B`, "cf": `print C`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload af
autoload -Uz bf
autoload -zU cf
functions af bf cf
print -r -- "st=$?"`)
	want := "af () {\n\t# undefined\n\tbuiltin autoload -X\n}\n" +
		"bf () {\n\t# undefined\n\tbuiltin autoload -XUz\n}\n" +
		"cf () {\n\t# undefined\n\tbuiltin autoload -XUz\n}\n" +
		"st=0\n"
	if out != want || st != 0 {
		t.Errorf("a stub's listing = %q (status %d), want %q", out, st, want)
	}
}

// And it is not a text arranged to look like one: the line the listing shows
// is a body this shell runs, so writing it out by hand and calling that
// function loads the file exactly as the declaration's own stub does.
//
// The mutation this catches is the one the trap is about — a listing taught
// to print zsh's words while the stub still behaves some other way. Here the
// listing's own words are handed back to the shell.
func TestTheListedStubIsABodyThatRuns(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"hf": `print -r -- "HF ran [$*]"`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
hf() {
	builtin autoload -XUz
}
hf one two
print -r -- "st=$?"
functions hf`)
	want := "HF ran [one two]\nst=0\nhf () {\n\tprint -r -- \"HF ran [$*]\"\n}\n"
	if out != want || st != 0 {
		t.Errorf("a hand-written stub = %q (status %d), want %q", out, st, want)
	}
}

// `# undefined` is not a comment. A function written by hand with that line
// first lists without it, because a listing is printed from the tree and the
// tree holds no comments — so the marker cannot be arranged by giving the
// stub a cleverer body, and a name that has been called loses it.
func TestTheUndefinedMarkerIsNotAComment(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"df": `print D`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
ef() {
	# undefined
	print E
}
functions ef
autoload -Uz df
df
functions df`)
	want := "ef () {\n\tprint E\n}\n" + "D\n" + "df () {\n\tprint D\n}\n"
	if out != want || st != 0 {
		t.Errorf("the marker = %q (status %d), want %q", out, st, want)
	}
}

// `$functions` holds a *third* text for a stub: the same line without the
// indentation, without the marker and without the emulation letter. Measured
// — `autoload -Uz f` lists as `-XUz` and reads back as `-XU`.
func TestAStubReadsBackThroughTheAssociationWithoutTheEmulationLetter(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"gf": `print G`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -Uz gf
print -r -- "[${functions[gf]}]"
gf
print -r -- "[${functions[gf]}]"`)
	want := "[builtin autoload -XU]\nG\n[\tprint G]\n"
	if out != want || st != 0 {
		t.Errorf("the association = %q (status %d), want %q", out, st, want)
	}
}

// A name waiting to be defined is not an ordinary function and does not say
// it is. The control is in the row, because the wording that matters is the
// *difference* between the two.
func TestAnUndefinedFunctionSaysItIsOne(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"jf": `print J`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -Uz jf
kf() { print K; }
whence -v jf
whence -v kf
type jf`)
	want := "jf is an autoload shell function\nkf is a shell function from zsh\n" +
		"jf is an autoload shell function\n"
	if out != want || st != 0 {
		t.Errorf("the sentence = %q (status %d), want %q", out, st, want)
	}
}

// `-r` records the *directory* into the stub, so the listing carries it and
// the stub still runs: the operand replaces the search rather than joining
// it, which is what makes a fixed path fixed.
func TestAFixedPathIsWrittenIntoTheStub(t *testing.T) {
	t.Parallel()
	first := fpathDir(t, map[string]string{"lf": `print FIRST`})
	second := fpathDir(t, map[string]string{"lf": `print SECOND`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+first+`)
autoload -rUz lf
functions lf
fpath=(`+second+`)
lf`)
	want := "lf () {\n\t# undefined\n\tbuiltin autoload -XUz " + first + "\n}\nFIRST\n"
	if out != want || st != 0 {
		t.Errorf("-r's stub = %q (status %d), want %q", out, st, want)
	}
}

// The directory `-X` is given wins outright: a name that is not in it is not
// found, however much of `$fpath` would have had it. And two operands are
// too many, which is the letter's own complaint rather than `bad autoload`.
//
// The location names **`autoload`** and not the `builtin` that reached it.
// Measured 2026-09-11 on zsh 5.9.2: `nf:autoload: -X: too many arguments`,
// where this test asserted `nf:builtin:` until #1968 — the expectation had
// recorded the defect rather than the shell.
func TestMinusXTakesOneDirectoryAndNoMore(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"mf": `print FROM_FPATH`, "nf": `print N`})
	other := fpathDir(t, map[string]string{"mf": `print FROM_OPERAND`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
mf() { builtin autoload -XU `+other+`; print -r -- "after=$?" }
mf
nf() { builtin autoload -XU `+fp+` `+other+`; print -r -- "after=$?" } 2>&1
nf 2>&1
print -r -- "st=$?"`)
	want := "FROM_OPERAND\nafter=0\nnf:autoload: -X: too many arguments\nafter=1\nst=0\n"
	if out != want || st != 0 {
		t.Errorf("-X with a directory = %q (status %d), want %q", out, st, want)
	}
}

// `+X` with no operands lists, exactly as a bare declaration does — measured,
// and the opposite of what this builtin's own note claimed until it was
// asked.
func TestPlusXWithNoOperandsLists(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"pf": `print P`})
	out, st := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -Uz pf
autoload +X
print -r -- "st=$?"`)
	want := "pf () {\n\t# undefined\n\tbuiltin autoload -XUz\n}\nst=0\n"
	if out != want || st != 0 {
		t.Errorf("+X with nothing = %q (status %d), want %q", out, st, want)
	}
}

// A **relative** `$fpath` entry is resolved against the directory the *shell*
// is in, which is not the directory the process is in.
//
// Measured 2026-09-11 on zsh 5.9.2 with `/tmp/fp/a/f1` on disk:
//
//	cd /tmp/fp; fpath=(a); autoload -Uz f1; f1     ->  A version
//
// where this shell answered `f1:1: f1: function definition file not found`.
// The read went through os.ReadFile on the bare `a/f1`, so it was resolved
// against the *process's* directory — the one a Runner deliberately does not
// own, and the one a second Runner embedded in the same program does not
// share. AGENTS.md calls it the PATH rule; `.` and every redirection already
// resolve through Runner.atDir, and the whole-file seam a dialect's builtin
// reads through did not (#1968).
//
// The test turns on the two directories differing: the shell is put in a
// scratch directory with `fns/` under it, while the process stays in the
// package's own directory, where no `fns` exists. An implementation that
// reaches for the process's cwd finds nothing here and passes in a test that
// happens to run from the right place.
func TestARelativeFpathEntryIsResolvedAgainstTheShellsDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fns := filepath.Join(dir, "fns")
	if err := os.MkdirAll(fns, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fns, "rf"), []byte(`print -r -- "rf ran"`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, st := runZsh(t, dir, `fpath=(fns)
autoload -Uz rf
rf
print -r -- "st=$?"`)
	want := "rf ran\nst=0\n"
	if out != want || st != 0 {
		t.Errorf("a relative entry = %q (status %d), want %q", out, st, want)
	}
}

// A complaint raised by a body `autoload` has just read is the **function's**,
// not the builtin's.
//
// Measured 2026-09-11 on zsh 5.9.2 with a file holding a call to a command
// that is not there, run from a script file:
//
//	errf:2: command not found: nosuchcmd_abc
//
// which is the same location a function written in the script gets, and this
// shell wrote `errf:builtin:2:` for the autoloaded one. The stub a
// declaration writes is `builtin autoload -X`, so the builtin that reached
// the body was still on the record while the body ran and the dialect that
// names a builtin in the location named it. The body is the script's code,
// and to the script there is no builtin in the picture at all (#1968).
//
// A function defined the ordinary way is asserted beside it, because the two
// lines being *identical* is the claim: an implementation that fixed the
// autoloaded one by dropping the builtin from every location would pass half
// of this and lose `zsh:cd:1:` everywhere else.
func TestADiagnosticFromAnAutoloadedBodyIsNotTheBuiltinsFunc(t *testing.T) {
	t.Parallel()
	fp := fpathDir(t, map[string]string{"errf": "print -r -- one\nnosuchcmd_abc\n"})
	out, _ := runZsh(t, t.TempDir(), `fpath=(`+fp+`)
autoload -Uz errf
errf
plainf() {
  print -r -- one
  nosuchcmd_abc
}
plainf`)
	want := "one\nerrf:2: command not found: nosuchcmd_abc\none\nplainf:2: command not found: nosuchcmd_abc\n"
	if out != want {
		t.Errorf("a loaded body's complaint = %q, want %q", out, want)
	}
}

// `builtin NAME` puts **NAME** in the location, not `builtin`.
//
// Measured 2026-09-11 on zsh 5.9.2:
//
//	builtin cd /nope/nope   zsh:cd:1: no such file or directory: /nope/nope
//	builtin shift 5         zsh:shift:1: shift count must be <= $#
//	builtin nosuchbuiltin   zsh:1: no such builtin: nosuchbuiltin
//
// This shell said `zsh:builtin:1:` for the first two — the word the script
// wrote to *reach* a builtin standing in for the one it reached. The third is
// the case that has no builtin speaking at all, and it was already right;
// asserted here so that naming the operand does not start naming a name that
// is not a builtin.
//
// It is on zsh's own autoload path rather than a corner: every stub a
// declaration writes is `builtin autoload -X`, so every complaint from a
// resolution came out named after `builtin` (#1968).
func TestBuiltinNamesTheBuiltinItRanInTheLocation(t *testing.T) {
	t.Parallel()
	out, _ := runZsh(t, t.TempDir(), `builtin cd /nope/nope
builtin shift 5
builtin nosuchbuiltin`)
	want := "zsh:cd:1: no such file or directory: /nope/nope\n" +
		"zsh:shift:2: shift count must be <= $#\n" +
		"zsh:3: no such builtin: nosuchbuiltin\n"
	if out != want {
		t.Errorf("`builtin NAME`'s locations = %q, want %q", out, want)
	}
}

// `-r` records the directory it *resolved to*, so a relative `$fpath` entry
// stays fixed after the shell moves.
//
// The second route into a function file, and the one a fix to the first does
// not reach: autoloadFile hands ReadFileGated the written path and reads it
// there and then, where `-r` writes the path down and reads it again later.
// Measured 2026-09-11 on zsh 5.9.2 with `fns/rf` under the shell's directory:
//
//	cd D/w; fpath=(fns); autoload -rUz rf; cd /; rf
//	zsh    builtin autoload -XUz D/w/fns   in the stub, and the call runs
//	ours   builtin autoload -XUz fns       and the call is not found
//
// Both halves are asserted, because the stub is the *reason* and the call
// after the move is the consequence: an implementation that recorded an
// absolute path and looked it up relatively again would pass the first.
func TestAFixedPathIsRecordedAbsoluteSoItSurvivesACd(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fns := filepath.Join(dir, "fns")
	if err := os.MkdirAll(fns, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fns, "rf"), []byte(`print -r -- "rf ran"`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, st := runZsh(t, dir, `fpath=(fns)
autoload -rUz rf
functions rf
cd /
rf
print -r -- "st=$?"`)
	want := "rf () {\n\t# undefined\n\tbuiltin autoload -XUz " + fns + "\n}\nrf ran\nst=0\n"
	if out != want || st != 0 {
		t.Errorf("a fixed relative path = %q (status %d), want %q", out, st, want)
	}
}

// A missing function file is reported **where the call was made**, and never
// inside the stub the declaration left behind (#1994).
//
// The stub is one line the shell wrote and no script ever saw, so a location
// inside it is a name and a line that point at nothing anybody can open: a
// real startup file produced eight of these, every one of them `is-at-least:1:`
// or `add-zsh-hook:1:`. Measured against zsh 5.9.2 on 2026-09-11 with the name
// declared and no file for it.
//
// Depth is the whole of the test, because the two candidate locations are the
// same string at the top of a one-line probe. The control is `command not
// found` written in the same places: that was already byte-identical, so these
// locations existed and this route was not reaching them.
func TestAMissingFunctionFileIsLocatedAtTheCall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	t.Run("inside a function, the line within it", func(t *testing.T) {
		out, st := runZsh(t, dir, `fpath=()
autoload -Uz zzmissing
o() {
  print -r -- inO
  zzmissing
}
o 2>&1
print -r -- "st=$?"`)
		want := "inO\no:2: zzmissing: function definition file not found\nst=1\n"
		if out != want || st != 0 {
			t.Errorf("from a function = %q (status %d), want %q", out, st, want)
		}
	})

	t.Run("the innermost function and not the outermost", func(t *testing.T) {
		out, st := runZsh(t, dir, `fpath=()
autoload -Uz zzmissing
p() {
  zzmissing
}
o() {
  p
}
o 2>&1
print -r -- "st=$?"`)
		want := "p:1: zzmissing: function definition file not found\nst=1\n"
		if out != want || st != 0 {
			t.Errorf("from a nested call = %q (status %d), want %q", out, st, want)
		}
	})

	t.Run("a sourced file names the file and not the caller", func(t *testing.T) {
		inc := filepath.Join(dir, "inc.zsh")
		if err := os.WriteFile(inc, []byte("print -r -- inInc\nzzmissing\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, st := runZsh(t, dir, `fpath=()
autoload -Uz zzmissing
print -r -- top
source `+inc+` 2>&1
print -r -- "st=$?"`)
		want := "top\ninInc\n" + inc + ":2: zzmissing: function definition file not found\nst=1\n"
		if out != want || st != 0 {
			t.Errorf("from a sourced file = %q (status %d), want %q", out, st, want)
		}
	})

	t.Run("a declaration is located where it stands", func(t *testing.T) {
		// `-R` reports at the *declaration*, which is not a call and keeps
		// the location it is written on: line 2, not line 4.
		out, st := runZsh(t, dir, `fpath=()
autoload -RUz zzmissing 2>&1
print -r -- "st=$?"
print -r -- tail`)
		want := "zsh:2: zzmissing: function definition file not found\nst=1\ntail\n"
		if out != want || st != 0 {
			t.Errorf("a -R declaration = %q (status %d), want %q", out, st, want)
		}
	})
}

// At the top level of a **script file** the same failure names the function
// rather than the script, and still counts the caller's line (#1994).
//
// That row is `$0` and not a rule about stubs: this dialect's `$0` is the call
// the shell is inside, the shell is inside the stub, and the top level of a
// script is the one place a location falls back to `$0`. Measured, and pinned
// by the third probe — `unsetopt function_argzero` turns the row into the
// script's own path, which no reading about stubs would predict.
func TestAMissingFunctionFileAtTheTopOfAScriptNamesTheFunction(t *testing.T) {
	t.Parallel()
	out := runZshScriptFile(t, `print -r -- before
autoload -Uz zzmissing
zzmissing
print -r -- "st=$?"`, "/tmp/rc.zsh")
	want := "before\nzzmissing:3: zzmissing: function definition file not found\nst=1\n"
	if out != want {
		t.Errorf("from the top of a script = %q, want %q", out, want)
	}
}
