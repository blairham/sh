# AGENTS.md — sh

Working agreements for AI coding agents in this repository. The parent
tree's `~/Developer/github.com/blairham/AGENTS.md` applies; this file
layers on top and wins on conflict.

## ⚠️ Read `CLEANROOM.md` first

This is an **independent implementation**. Never read another shell's
source while writing code here — not mvdan.cc/sh, not bash, not dash,
not zsh. Learn behavior from POSIX, from vendor manuals, and from
running real shell binaries as oracles; write the behavior down in
`docs/spec/`; implement from the spec. `CLEANROOM.md` is binding and
non-negotiable, and breaking it destroys the only thing this repo is
for.

## What this is

A shell parser and interpreter in Go, whose **core language is the
common denominator of real shells** rather than either strict POSIX or
bash. Dialects — `posix`, `bash`, `zsh`, `ksh` — are presets over a
**semantics vector**, not layers, translations or forks.

Two claims follow, and both are load-bearing:

1. **Grammar differences are additive.** A dialect adds constructs to
   the core grammar. This is modeled as a variant set on the parser.
2. **Semantic differences are conflicts.** Where dialects disagree about
   identical syntax — word splitting, array base, whether a failing
   special builtin is fatal — there is no subset relationship, only a
   switch. This is modeled as a named field on the semantics vector,
   never an inline conditional.

The second is the reason this repository exists. Retrofitting it into a
bash-first interpreter is harder than designing it in.

## Why the core is the common denominator, not POSIX

Measured across dash, bash 3.2, bash 5.3, ksh93 and zsh (see
`docs/spec/shell-matrix.md`): dash is the sole holdout on 12 of 15
non-POSIX features. Excluding it yields a core containing arrays,
`[[ ]]`, `$'...'`, `+=`, substrings, pattern substitution, C-style
`for`, `function`, herestrings and process substitution.

All of those are implemented, process substitution last: `<(cmd)` needs
a path the child can *open*, which is plumbing rather than grammar. It
expands to a descriptor's own name — `/dev/fd/N`, or `/proc/self/fd/N`
in the one dialect and on the one platform that prefer it (#3986) — as it
does in every shell in the panel that has the construct. It was a named pipe under `$TMPDIR` for a while, on the
reasoning that `/dev/fd` needs the descriptor to survive `exec` and that
clearing Go's close-on-exec flag leaks it into every later command — a
`sleep` after the substitution holds the pipe open and the reader never
sees end-of-file. That was true of *clearing the flag* and not of
`/dev/fd`: a descriptor reaches a child by number through the table
`childFiles` rebuilds, which is what `exec 3>f; cmd` already runs on, so
the end is parked close-on-exec and handed to the commands of the one
shell that named it (#2893). Every item here is
a statement about the code and not only about the matrix — which it was
not, for a while: `$'...'` recorded its quoting and never decoded the
escapes, `+=` was read as a command name, C-style `for` did not parse,
and the four were found by *running scripts* rather than by the corpus,
because nothing in the corpus used them.

Strict POSIX would reject all of those, and would also reject `local`,
which every shell in the panel except ksh93 provides. A core that
refuses what every real shell accepts is a core nobody can write against.

## Project structure

    CLEANROOM.md      the rules that keep this independent — read first
    docs/design.md    architecture: the semantics vector and dialects
    docs/spec/        the wall: behavioral specs, in our own words
      oracle.md       how behavior is learned from real binaries
      shell-matrix.md the measured feature matrix that set the core
    syntax/           lexer, grammar, AST — public
    interp/           execution, the semantics vector, the extension points
    driver/           the front end: -c, a script file, argv[0], exit status
    embed/            the one package with a compatibility promise (semver):
                      a small facade for programs that run the shell inside
                      themselves — Go builtins, predicates, a held session
                      (#7580). Additive only; never widen it casually
    dialect/bash/     one package per shell: Dialect, Semantics, Diagnostics, Style
    dialect/zsh/      …
    dialect/ksh/      …
    dialect/dash/     …
    dialect/ash/      …
    cmd/sh            the substrate's driver, with -dialect
    cmd/bash cmd/zsh  dialect binaries, as proof the library goal holds
    cmd/dash cmd/ksh  …
    cmd/ash           the fifth; there is no BusyBox ash on a macOS machine,
                      so its oracle column is reached through a container of
                      a digest-pinned alpine image rather than through a path
    cmd/shfmt         the formatter: the first thing that consumes the
                      parser as a product rather than as test scaffolding
    internal/acp      the Agent Client Protocol, both roles
    internal/mcp      the Model Context Protocol, as a server (#1338)
    internal/termhost the terminal verbs both protocols serve — create,
                      output, wait, kill, release — one implementation with
                      two front doors, because writing them twice is how
                      they drift. docs/design/mcp.md argues it
    internal/gateguard reads a front end's source and says, per served verb,
                      whether it reaches a gate that can refuse
    internal/pgo      the profile every shell is built with, and the
                      programs it is trained on: cmd/<shell>/default.pgo
                      links to it, `make pgo` remakes it
    internal/cmd/     the instruments: not shipped, and under internal/
                      so nothing outside the module can import them
      oracle          records what real shells do
      smoke           drives a session through a terminal, per-feature
      wild            parses the shell scripts installed on this machine
      oraclerunner    the oracle, inside a container: the far half of the
                      ash column, and oracle.Exec rather than a lookalike
      suiteinside     our own suite, inside the same container: the far half
                      of the suite's ash column, and suite.Sweep itself —
                      both shells run in there, so a BusyBox reference is
                      never graded against a run on this machine
      corpusguard     fails when the corpus has lost a case
      suiteguard      fails when share/suite has lost a file or shortened
                      one — the same hazard, a different tree
      fmtwild         lays out every script on the machine and checks
                      that nothing but the layout changed
      acpcheck        speaks the Agent Client Protocol to the shipped
                      binary, as a client, over a pipe
      coverage        names, per dialect, every builtin, node kind and
                      operator that no case in the tree mentions
      suitecheck      runs a suite file-by-file through a real shell and
                      through the dialect binary claiming to be it —
                      bash's own, fetched and never committed, and ours
    share/suite/      our own conformance suite, in the shape of a shell's
                      own tests/. Committed, Apache-2.0 and readable,
                      which is the whole difference between it and
                      anything fetched. `make suite` grades every dialect
                      over it at once — core/ in every column, ext/ in the
                      three that have the constructs dash does not.

**The core does not know its successors.** `syntax` and `interp` define the
questions — a grammar flag, a semantics axis, a diagnostic value — and each
shell answers them in `dialect/<shell>`. Nothing under `syntax/` or
`interp/` imports a dialect package or names a shell, so adding fish adds a
directory rather than editing the substrate; when a shell is split into its
own repository, its directory is the whole of it.

That rule reaches the tests. A test in `syntax` or `interp` names a *flag*
or an axis and never a shell; a test that asserts what bash does lives in
`dialect/bash`. The `interp` tests are an external `interp_test` package
for the same reason — a dialect package imports `interp`, so an in-package
test could not import a dialect without a cycle.

No preset derives from another shell. Each starts from POSIX — the
standard, which has no successors — and overrides only what was measured.
Deriving zsh from bash once gave zsh bash's answer for whether a readonly
reassignment is fatal, which is the opposite of zsh's own, and nothing
caught it until something exercised it.

**Packages start under `internal/` and are promoted once something has
consumed them.** `syntax` and `interp` are public now: the parser was built
on the first and the interpreter on both, which is the criterion. The oracle
stays internal because it is test infrastructure rather than product.

This is a library others import and extend — a dialect is built *on* the
core, not forked from it — and there are exactly three ways to do that:

1. **Choose the vectors.** `syntax.Dialect`, `interp.Semantics`,
   `interp.Diagnostics` and `syntax.Style` are values. "Which shell am I" is
   data, not a branch in the code — see any package under `dialect/` for the
   whole of one. `Style` is the fourth and the thinnest: it answers what a
   *formatter* needs and a parser never asks, and it earns its place on one
   question — zsh's brace-spelled bodies parse to the tree the keyword
   spelling parses to, so only a stated preference can say which spelling is
   written back. `docs/spec/style.md` holds the measurements.
2. **Register a builtin.** Only for what shell cannot express: `cd` must
   change the runner's directory, `read` must set a variable in the calling
   shell. Reach for Go when shell genuinely cannot say the thing.
3. **Source a prelude.** Everything else. Functions shadow builtins and
   external commands alike, so a dialect can define, replace or wrap
   anything the core provides without touching it — portably, testably, and
   without any way to break the substrate. A function it defines *is* the
   shell: what it reports is located where the script called it and named
   after it, and `diagnose` is how it raises a complaint of its own. See
   `interp/prelude.go` — before that, a prelude builtin's refusals were
   silently mislabeled, and a test that pasted the prelude on the front of
   its snippet could not see it (#603).

`interp/extend_test.go` builds a miniature dialect with all three, as a
working example rather than as prose.

## The core is a library, so it may not touch the process

**Nothing under `interp/` may change process-wide state.** Not the working
directory, not the environment, and not the process image. A Runner is
embedded in other programs, and two of them in one program must not fight
over one cwd — which is why the core's `cd` sets `r.Dir` and never calls
`os.Chdir`, and why `$PWD` is read from the Runner's own variables rather
than from the environment.

**A descriptor is not process state, and that is how a renamed directory is
followed.** The kernel holds a real shell's working directory as a reference to
the object, so `mv` on the directory a shell is sitting in moves the shell with
it and nothing in the shell notices — measured across all six real shells. A
Runner has no process directory to be moved, so it keeps an open descriptor on
its own directory and asks that what the directory is called now. That is
per-Runner state, exactly as the descriptor table an `exec 3>f` builds is, and
the rule above is unchanged by it: what may not be borrowed is the *process's*
one answer. See `interp/helddirectory.go` and #4653, where `cd .` after a
rename refused, `> rel.txt` refused, and every external command came back 126.

`exec` is the sharpest case: replacing the process is exactly right for a
shell and catastrophic for a library, so `Runner.ReplaceProcess` is a hook
that `interp` never fills in. `driver` supplies `syscall.Exec`, because a
binary that *is* a shell is the one place the call is correct. If a feature
seems to need `os.Chdir`, `os.Setenv` or `syscall.Exec`, it belongs behind a
hook and the implementation belongs in `driver`.

`kill` is the second one, arrived at from the other side. A signal a script
aims at the shell itself is delivered to the shell's own traps and never
leaves the process: routing it through the kernel would let a line of script
fire the *embedder's* signal handlers, and it bought nothing, because a shell
that has just sent a signal already knows it sent one. Asking `os/signal` to
confirm it is asking a question we hold the answer to — the PATH rule again —
and the answer came back on a goroutine, which made a trapped signal's
delivery a matter of scheduling and lost it outright under load. An untrapped
*fatal* signal is the same split as `exec`: the core stops the script and
`Runner.DieBySignal` — nil in a library, filled in by `driver` — ends the
process. A *stopping* one is the same split again through
`Runner.StopThisProcess`, which `driver` fills with a raise of the very signal
named. And an ignored signal, or one whose default does nothing to a running
process, sends nothing at all: it used to go to the kernel as harmless, and
the process it reached held every other Runner in the program, whose traps
then ran for a signal nobody sent them (#7040). **No answer to a signal aimed
at this shell alone is kill(2)**; a group kill is aimed at its children too,
and is not one of them.

`trap ''` is the same split from the receiving side. An ignore set on the
process is the only kind a child inherits, and setting one takes every other
subscription the program has for the signal away — one Runner's ignore left
another deaf to a signal it had trapped, depending on which line ran first
(#7044). So `Runner.SetSignalDisposition` — nil in a library, filled in by
`driver` — is what sets or resets a disposition; a library Runner keeps its
ignore in its own table, and its children do not inherit it. What a child of a
subshell, a job or a shebang-less script is owed goes onto the process only
for the length of its start, through `Runner.StartWithDispositions`, and the
subscriptions that window takes away are put back from `internal/sigbook`
(#7049, #7051).

The corollary caught a real bug: **where a real shell relies on process
boundaries, we have to reconstruct the boundary by hand.** Our subshells are
cloned Runners in one process, so `exec` inside one must not call execve —
it would take the parent shell with it. `docs/spec/semantics.md` has the
long version.

**Nor may it ask the process a question it holds the answer to.** `PATH` is the
worked example: `os/exec`'s `LookPath` reads the *process's* `PATH` and resolves
relative entries against the *process's* directory, and a Runner holds both
itself. Delegating to it produced a shell where `PATH=/tmp/mine; mycmd` found
nothing and `PATH=; anything` still found everything on the developer's machine.
`interp/lookpath.go` does the search against the Runner's own `PATH` and `r.Dir` instead.

The tell is the same every time: if a package under `interp/` reaches for
`os.Getenv`, `os.Getwd`, or anything in `os/exec` that consults them, it is
about to borrow state the Runner already owns.

**forbidigo enforces the rule, and its list says where the line is.** The
forbidden calls — `os.Getwd`, `os.Chdir`, the environment readers and writers,
`syscall.Exec`, `exec.LookPath`, the three standard streams, and `os.TempDir`
with the two calls that consult it — are configured in `overrides/sh.yml` in
blairham/.github and rendered into `.golangci.yml`. A guard is only as wide as
its list: `os.Getwd` once sat in the glob path of every shipped binary with
nothing to say so, and then `os.MkdirTemp("")` did the same thing in the
process-substitution path, because the empty first argument is `os.TempDir`,
which is `os.Getenv("TMPDIR")`, and no pattern named it.

It applies to `interp/`, `dialect/` **and** `repl/`, and only there. A dialect
is library code too: an embedder links it and `Apply` runs inside the Runner.
`repl/` was decided to be library on evidence (#532): it imports no dialect
package, its Shell is configured from outside it by `driver/`, and
`repl.TerminalCapabilities` already takes an `env` function rather than reading
the process's environment. `driver/`, the binaries and every test are where
these calls belong, and are excluded.

The streams are the sharpest case, because they are the one piece of process
state a library *writes*: a nil Stdout used to fall back to `os.Stdout`, so an
embedder who wired two of the three had a script's output in the host's
terminal. Nil now means empty for all three, and there is no `nolint` for any
of these under the library packages, because there is nothing left to bless.

**Reading the process's *identity* is not on the list and is not meant to
be.** A pid, uid, euid, gid or egid is per-process but not state anyone can
fight over: two Runners in one program genuinely share them, nothing a script
does changes them, and `$$`, `$UID`, `$EUID` and zsh's `$GID` and `$EGID` need
them (#4476). *Changing* one is a different question and is not permitted under
the library packages: zsh assigns a real gid when a privileged shell writes to
`$EGID`, which is a setgid call and process-wide state. That belongs behind a
hook in `driver/`, as `ReplaceProcess` does, and until there is one this shell
sets the parameters and does not take an assignment to them as an instruction.

## One driver, four dialects

**Nothing outside `driver/` implements how a shell is invoked.** Reading
`-c` or a script file, naming the shell from `argv[0]`, naming a *script*
by its path in a diagnostic, handing the script its positional parameters,
wording a parse failure the dialect's way and exiting with the dialect's
status — that is one front end taking a `driver.Shell`, which is the three
vectors plus the two extension points.

That includes **deciding to prompt**. `-i`, and no operands with a
terminal on standard input, mean a person rather than a script — read
in the same place as everything else about an invocation, so a dialect
binary has a prompt by existing. It was in one binary's main once, and
`./bash -i` answered `unknown option "-i"`.

Which operand becomes `$0` is the front end's to know and differs by route:
a script's path is `$0` and the operands after it are `$1` onward, `-c`
takes the *first* operand as `$0` and the rest as parameters, and standard
input leaves `$0` as the shell. All four shells agree on all three. The
interpreter had positional parameters long before anything gave it any,
which is a reminder that a feature is not reachable until the front end
reaches it — `$#` was 0 however the shell was invoked, and most real
scripts do nothing useful with no arguments.

It is public rather than under `internal/` on purpose, and this is the one
exception to "packages start under `internal/`". A dialect built outside
this repository needs a front end as much as it needs a semantics vector;
if this were internal, copying the file would be the only way to ship a
dialect binary, and `cmd/bash`'s reason for existing — proving the core is
a library rather than a program with options — would be false.

That rule exists because it was broken. Every binary had its own copy;
`cmd/sh` learned to run a script file and the dialect binaries never did,
so `make conformance-dialects` graded the *drivers* and reported bash at
178/198 when the core scored 198/198. Fourteen of the twenty failures were
literally `bash: -c is required`. Adding a front-end feature to one
binary, or writing a fifth copy for a new dialect, brings that straight
back.

Each `cmd/<shell>` still builds its own `driver.Shell` from its own
dialect package rather than looking one up in a shared registry. That
duplication is deliberate: a central registry of every dialect is exactly
what a binary meant to be liftable into its own repository must not need.

## Make targets

`build`, `test`, `fmt`, `vet`, `tidy`, `clean`, `check`, `install`,
`uninstall`.

`check` runs `fmt vet test corpus-guard oracle-check`. **That is your
gate — the only one.**

**There is no `lint` target, and you must never run `golangci-lint`
yourself.** Not `go tool golangci-lint run`, not wrapped in a script, not
"just once to check before I commit". It runs in exactly two places, and
it comes to you: the **`Lint` job in CI**, which grades the whole tree and
is the required check. A run you start by hand tells you nothing it would
not tell you first.

**The pre-commit hook that used to run it is gone**, removed at the
maintainer's instruction on 2026-09-26. Lint is a CI-only step now, so the
first lint feedback on a change arrives after you push: push early and read
the `Lint` job rather than trying to pre-empt it locally.

The target was deleted rather than documented-as-discouraged because
discouragement did not work: the sentence it replaced said "when in doubt
run `make check` *and* `make lint`", and three agents briefed off this file
did exactly that at once. golangci-lint defaults its concurrency to
`NumCPU` and takes gigabytes of RSS per run, so several agents each
starting their own is what has repeatedly driven this 18-core machine past
load 20 and starved the work it was running. **Agent count was never the
lever; the per-agent footprint was.** If lint is too heavy, lower
`run.concurrency` in `.golangci.yml` — do not run fewer agents, and never
run lint locally to get it over with early.

**When the hook or CI's `Lint` job reports a failure, fix it and commit or
push again.** Those two are the only lint output anybody should be reading.

The report targets are `conformance`, `conformance-gated`,
`conformance-dialects`, `wild`, `wild-run`, `wild-run-contained`, `smoke`,
`prompt-fidelity`, `acp`, `acp-wire` and `sandbox`. Each is described below. Only `sandbox`
fails on what it finds, for the reason given there: a conformance number is
meant to be low and climbing, and a boundary is meant to hold. The one
conformance gate, `conformance-ratchet`, gates the *direction* rather than
the number — see below.

## Installing, and the name collision

`make install` builds all six binaries and puts them in
`$(PREFIX)/libexec/sh`, keeping their plain names. `docs/install.md` is
the user-facing half; the rule to hold on to is this one:

**The binaries are called `bash`, `zsh`, `ksh`, `dash`, `ash` and `sh`, and
the name collision is both the point and the hazard.** A shebang, `chsh` and
`login` all name a shell — by path, or by an `argv[0]` of `-bash` that
`driver.LoginShell` reads — so renaming them to `sh-bash` would break the
login route, `$0` in diagnostics, and every shebang. What moves instead
is the *directory*: `libexec` is off `PATH`, so nothing on the machine
resolves one of these by accident. `make install` refuses a `SHELLDIR`
that is on `PATH` unless `ALLOW_PATH_SHADOW=1` is passed with it, and
`GOBIN` is never consulted — which is also why `go install ./cmd/...` is
the one Go command not to run in this repository.

The Homebrew formula in `.goreleaser.yaml` makes the same choice: it
installs the six shells into the keg's `libexec` and links none of them
into `bin`; only `shfmt` goes there. It is `homebrew_bottles`, so the
layout is one list (`bottles.binaries`) that both the source build and the
bottles follow, and CI's `Render checks` job reads the rendered formula and
every bottle against it. Anything that would put these names on a `PATH`
is a change to argue for, not a tidy-up.

## Release

**release-please, not a hand-pushed tag** — a departure from the parent
tree's tag flow. Every push to `main` updates one standing release pull
request, `chore(main): release X.Y.Z`, carrying the next version and its
`CHANGELOG.md` section (`release-please.yml`, `release-please-config.json`,
`.release-please-manifest.json`). **Merging it is the release**:
release-please tags `vX.Y.Z` and creates the GitHub release, and the same run
calls `release.yml` → `go-release.yml` → GoReleaser → `blairham/homebrew-tap`
updated. That GoReleaser is a blairham/goreleaser release, which
`go-release.yml` runs by default (its `goreleaser-version` input) for
`release.yml` and `ci.yml`'s render alike, because the official binary
refuses `homebrew_bottles`; both follow the one `blairham/.github` pin. The
tap formula is pushed with a short-lived token `go-release.yml` mints from
the `blairham-release` GitHub App (`release.yml` passes
`release-app-client-id` and `RELEASE_APP_PRIVATE_KEY`), not a stored tap
token. The pull request waits until somebody merges it, so releases stay
batched. Never tag by hand, and never edit the manifest or `CHANGELOG.md`: a
pushed tag releases nothing, and `release.yml` refuses a tag the manifest does
not record. One archive per platform carrying all six binaries, Linux and
macOS only — every route into this program is a POSIX one. The first tag was
`v0.0.0`, and every tag through `v0.0.39` was pushed by hand.

The version is computed, not chosen, from the pull request titles since the
last release (see *Pull request titles*). Until `v1.0.0`, `fix` bumps the
patch and `feat` or a breaking change bumps the minor (`bump-minor-pre-major`
without `bump-patch-for-minor-pre-major`). The hand-cut tags and the first
release-please releases ran a `0.0.x` line with `feat` bumping only the patch;
`v0.0.43` was the last of it, and the first `feat` after it releases `v0.1.0`. release-please runs on the `blairham-release` GitHub
App's token (`RELEASE_APP_CLIENT_ID` variable, `RELEASE_APP_PRIVATE_KEY`
secret), because a pull request opened with `GITHUB_TOKEN` never triggers
workflows, so its required checks would never report.

Every binary's `version` is a var rather than a const so the tag can be
stamped over it with `-X main.version=`; it is what `--acp` reports to a
client, and a checkout says `0.0.0-dev`. It was `cmd/sh`'s alone until
#2585, on the reasoning that "the dialect binaries tell a client nothing" —
true while only that binary served the protocol, and false the moment they
all did. One left unstamped announces `0.0.0-dev` out of a tagged release.

Releases after `v0.0.22` are signed and attested in the same run: keyless
cosign over `checksums.txt` (`signs` in `.goreleaser.yaml`), and SLSA build
provenance from `actions/attest-build-provenance`, uploaded to the release as
`sh-<tag>.intoto.jsonl` because Scorecard reads the asset, not the attestation
store. The commands that verify both are in `SECURITY.md`; keep them
working when the workflow or an artifact name changes.

### The shared baseline

CI and release run on [blairham/.github](https://github.com/blairham/.github)'s
reusable workflows, the same ones every public Go repository here calls:
`ci.yml` calls `go-ci.yml` (`CI / Pre-commit`, `CI / Detect changed files`,
`CI / Build and test (<os>)`, `CI / Fuzz`), and `release.yml` calls
`go-release.yml`, so release signatures and provenance carry **that**
workflow's identity — `SECURITY.md` has the commands. Both are pinned by the
commit of a blairham/.github tag, with the tag in a comment, which is what
dependabot bumps. Everything after the `ci` call in `ci.yml` is sh's own.

`.golangci.yml`, `.pre-commit-config.yaml`, `.yamllint.yml`, `.gitleaks.toml`,
`.editorconfig`, `.github/dependabot.yml`, `.github/CODEOWNERS`, `scorecard.yml`
and `codeql.yml` are **rendered** from that repository's `baseline/` by `make
sync REPO=sh`. Do not edit them here: a weekly drift check reports any
difference. Where sh must differ — golangci-lint as a CI job rather than a
hook, gofumpt by `go tool`, forbidigo, the gosec rules a shell trips by design,
the throttled concurrency and timeout — the departure is an entry with its reason in that repository's
`overrides/sh.yml`, and changing one is a decision for the maintainer, not a
tidy-up. The baseline linters and formatters sh does not run yet are listed
there as pending and adopted one per pull request, each once the whole tree is
clean under it.

### Repository and supply chain

- Every `uses:` in `.github/workflows/` is pinned by commit SHA with a
  `# vX.Y.Z` comment, and every workflow is read-only at the top level — a
  job that writes asks for it. Dependabot bumps the pins and the Go modules
  monthly.
- CodeQL (`codeql.yml`, `security-extended`) and OpenSSF Scorecard
  (`scorecard.yml`) run beside `ci.yml`. `Analyze` is a required check.
- `main` is guarded by a **repository ruleset**, not classic branch
  protection — Scorecard's token cannot read classic protection. Squash-only,
  linear history, signed commits, and CI's gating jobs plus `Analyze`
  required. The admin role bypasses.
- `SECURITY.md` states what the shell does and does not protect — notably
  that the sandbox contains the shell and not its children. Keep it true
  when behavior changes.

### What a tag waits for, and how to count it

The bar is **countable, not a judgement**: open `P1` = 0. Nothing else gates
a release.

It used to be two legs — open `P1` = 0 **and** open `daily-driver` = 0 — and
the second one is gone, label and all. It did its job: it was the label that
said "this shell cannot be used to get work done", and it went to zero and
stayed there, so what is left on the board is prioritized work rather than a
separate class of blocker. `P1` is what "fix first" means, and an issue that
would once have earned both earns `P1`.

The label is **deleted**, not merely demoted, so that it cannot be applied
again — a second gate reappears the moment somebody reaches for a familiar
name, and a one-line rule is worth more than a description nobody reads. The
campaign it recorded is in the closed issues and in `internal/smoke`, which is
where a claim about the interactive surface should be checked anyway.

That makes the label load-bearing, so the *counting method* is part of the
definition. Three ways the obvious query has lied here, each of which has
been believed at least once:

- **`gh issue list` returns 30 rows by default.** A board of exactly 30 does
  not look truncated, it looks like a count. Always pass `--limit` well above
  the expected total and take the length with `jq`, never by eye.
- **A label that does not exist returns 0**, identically to a label with no
  issues. `gh issue list --label utter-nonsense` is `0`, and **exits 0**.
  Confirm the label is in `gh label list` before reporting its count as met.

  Note that cross-checking with a second instrument does **not** catch this
  one: `gh search issues --label utter-nonsense` also answers `0`. Two
  instruments agreeing is good evidence against a *transport* fault — a
  truncated page, a stale index right after a label edit — and no evidence
  at all against a *question* fault, where both are faithfully answering
  something other than what was asked. Only `gh label list` distinguishes
  "no issues have this label" from "nothing has ever had this label".
- **An issue with no `P1`/`P2`/`P3` is invisible to the gate.** This is the
  one that keeps happening: the agent best placed to label an issue is the one
  least likely to, because filing is its last act. In a single session the
  unprioritised count drifted to 5, then 2, then 6 — each time from issues
  filed by an agent as it finished, and twice it made the bar read lower than
  it was.

So **re-run this before quoting the bar**, every time:

    gh issue list --state open --limit 400 --json number,labels \
      --jq '[.[]|select([.labels[].name]|any(.=="P1" or .=="P2" or .=="P3" or .=="epic")|not)]|length'

It must be `0`, or the bar is measuring a subset of the board.

**`epic` is the fourth answer, and it is not an exemption.** A `P` label ranks
a **defect** — "fix first", "common construct", "edge". A campaign that closes
when its own count reaches zero is a program of work, and every defect it
finds gets its own P-labeled issue as it is found. #2291 and #2298 are the two
that exist; #2345 was a third and closed on its own bar. Giving them a P label
made the P2 queue permanently non-empty for a reason no single change could
fix, which is the "bar nobody can meet" failure the paragraph above this one
warns about — and it hid the queue's real content, which is live defects.

So the counting query above accepts `epic` as a prioritization, and the
release gate is unchanged: it counts open `P1` only. Two rules keep this from
becoming a hiding place: an `epic` **states its close condition in the issue,
countably** — every one of #2291's four legs is a number — and it **may not be
the only home of a defect**, so a finding inside one is filed separately and
labeled. An issue that is neither a defect nor a campaign with a countable
bar is neither, and wants deciding rather than labeling.

**And a label count is not a working shell.** "Bar met" was once reported
from two green counts while `go run ./cmd/zsh` still wrote 48 lines to
stderr. The second half of the check is the driver itself, against a real
`~/.zshrc`, compared with the real shell run identically:

    go build -o /tmp/zq ./cmd/zsh && /tmp/zq -i -c exit 2>&1 \
      | sed -E 's/[0-9]+/N/g' | sort | uniq -c | sort -rn

Note that the real shell's own line count is **not** a stable constant — it
varies with whether the caller has a job-control terminal — so compare *which*
diagnostics appear, not how many. And a scripted `-i -c exit` is not an
interactive session: a plugin manager's deferred loads run past the first
precmd, and a shell can pass this and still never reach a prompt. Where a
fault shows only in a real terminal, use the pty harness and say so.

## Conventions

- **Formatter**: gofumpt, pinned in `go.mod`'s `tool` block, run as
  `go tool gofumpt` — by `make fmt`, and at commit time by a pre-commit
  hook that runs the same pinned binary and *reports* rather than
  rewrites (`-l -d`, never `-w`). Not `golangci-lint fmt`: it adds
  goimports, which scans the module cache and took ~200s over this tree
  against gofumpt's 1s.
- **Linter**: golangci-lint v2, also `go tool`-pinned, config in
  `.golangci.yml` — the same file in every Go repository here. **It is
  invoked by CI's `Lint` job and never by you, and since 2026-09-26 not by
  a pre-commit hook either**; see *Make targets* above for why there is no
  `lint` target and why you must not start one. CI runs it as `go tool`, so
  the pin in `go.mod` is the single source of truth and `make fmt` and CI
  cannot drift onto different versions. `run.concurrency` in that file
  bounds the footprint on the runner.
  `run.allow-parallel-runners` clears the `$TMPDIR` file lock that
  otherwise makes the second concurrent run *refuse* — which used to fail
  a commit for a reason unrelated to the commit, since several worktrees
  of this module commit at once. The lock is not in the cache directory,
  so a per-worktree `GOLANGCI_LINT_CACHE` does not move it; the cache is
  deliberately left shared, since its keys and the positions it stores are
  module-relative and a warm shared cache lints this repository in under a
  second against 37 seconds for a cold one.
- **Linters follow dependencies.** The shared config is the base. When a
  repository adopts a technology, the linter that understands it is added
  **in the same change as the dependency**, not later and not by someone
  noticing: protobuf → `protogetter`, `database/sql` → `sqlclosecheck` and
  `rowserrcheck`, testify → `testifylint`, prometheus → `promlinter`,
  `log/slog` → `sloglint`, OpenTelemetry → `spancheck`. A dependency
  arriving without its linter is an incomplete change. The reverse holds
  too: when the last use of a dependency goes, its linter goes with it.
- **US English, everywhere.** Comments, documentation, commit messages and
  identifiers. Enforced rather than agreed, and enforced in **two** places,
  because one was never enough: `misspell` with `locale: US` in
  `.golangci.yml` reaches Go and only Go, so every `.md` under `docs/` —
  which is most of the prose this rule was written for — sat outside the
  rule it was cited for, and British spellings accumulated in the spec with
  the linter green (#541). A `misspell` pre-commit hook covers `.md` and the
  YAML configs; it reports and does not rewrite, because unlike gofumpt it
  can reach inside a string literal. Two words are exempt and neither is
  prose: `colour`, one shell's parameter **name**, and `cancelled`, the
  Agent Client Protocol's spelling of a `stopReason`.
- **Toolchain pin**: `go.mod`'s `go` directive and `.tool-versions`'
  `golang` must match exactly; `go.mod` is authoritative.
- **Tests**: `go test -race ./...`. Tests never touch real user state —
  redirect via `t.TempDir()` + `t.Setenv`.
- **Commits carry no AI-attribution trailers.**

## Pull request titles

**Every pull request title is a Conventional Commit**, because the title is
the changelog entry and the version bump. Merges are squashes with the title
as the commit subject (the repository's squash title is `PR_TITLE`),
release-please reads that subject, and the required `PR title` check
(`.github/workflows/pr-title.yml`) fails a title it cannot parse —
release-please would otherwise skip the change without a word.

The subsystem the old subjects led with is now the **scope**: `interp: …` is
`fix(interp): …`. The type is what somebody using the shell would notice:

- `fix` — the shell now does what the shell it models does, or stops doing
  something wrong. Most pull requests here. Listed under *Fixed*.
- `feat` — something the shell could not do at all: a builtin, an option, a
  flag, a protocol verb. Listed under *Added*.
- `perf` — the same answer, sooner or smaller. Listed under *Performance*.
- `revert` — undoing an earlier merge. Listed under *Reverted*.
- `test`, `docs`, `ci`, `build`, `refactor`, `chore`, `style` — nothing a
  user of the shell can see: the instruments, the spec, the workflows, the
  corpus. Left out of the changelog.

Two subsystems are joined with a slash, `fix(interp/ksh): …`: the check's
scope takes letters, digits and `_./-`, not a comma or a space. A breaking
change to the public API (`syntax`, `interp`, `driver`, a dialect package) is
`feat!:` or `fix!:`.

**Never put an issue number straight after the type** — `fix: #NNNN …` —
because `fix` is one of GitHub's closing keywords (see *CI and merging*). The
pull request number GitHub appends to the subject is harmless.

**When a commit with no Conventional subject reaches `main` anyway** — a title
edited after auto-merge fired, say — the `PR title` check on release-please's
own pull request names it and fails the release. The fix goes in the
*merged* pull request's body, not in history: add a block

    BEGIN_COMMIT_OVERRIDE
    fix(interp): what the change did
    END_COMMIT_OVERRIDE

and re-run the check. release-please reads the text between the markers in
place of the subject, starting at the **first** opening marker anywhere in
the body, so never write that marker in a body for any other reason, quoted
or not. Separate several messages with a blank line. History before
release-please was set up is not held to any of this.

## Licensing and file headers

The project is **Apache-2.0** (`LICENSE`, `NOTICE`). Contributions
require a signed CLA — see `CONTRIBUTING.md`.

**Every `.go` file starts with two lines, before the package clause:**

    // SPDX-FileCopyrightText: 2026 Blair Hamilton
    // SPDX-License-Identifier: Apache-2.0

Short-form SPDX, not the Apache appendix boilerplate — the appendix is
recommended rather than required, and the short form is what scanners
and the REUSE spec read.

This is not ceremony. A root `LICENSE` does not travel with a file that
is copied out of the repository; the header does. Per-file headers are
the reason attribution survives wholesale vendoring into somebody else's
tree, which is precisely the case worth defending against.

- Year is `2026` and stays there. Copyright runs from creation; a
  maintained year range is churn.
- Generated files (`// Code generated ... DO NOT EDIT.`) are exempt.
- Markdown and config carry no header; the root `LICENSE` covers them.
- Enforced by the `check-license-headers` hook from
  [blairham/pre-commit-hooks](https://github.com/blairham/pre-commit-hooks),
  pinned in `.pre-commit-config.yaml` and run in CI by the same config —
  one pinned version, not a copy of a script per repo.

## CI and merging

Work is checked in three places, and each does something the others
cannot.

**Local, on every commit.** The hooks in `.pre-commit-config.yaml`:
hygiene, secrets, license headers, `go mod tidy`, the toolchain-pin
invariant, the conflict-marker scan, misspell over prose, yamllint, and
gofumpt. It
is the only feedback that arrives before the code leaves the machine.

**golangci-lint is not among them any more.** It ran here until 2026-09-26
as `run --new-from-rev HEAD`, which scoped the *report* to what a commit
introduced but not the *work*: golangci-lint type-checks the whole module
either way, the cost #1495 measured at ~3GB and 300% CPU. With several
agents committing in parallel worktrees that took a single commit to ~6
minutes and drove the machine past load 13. It was removed at the
maintainer's instruction; lint is a CI-only step now. `run.concurrency` in
`.golangci.yml` still bounds the footprint on the runner, and
`run.allow-parallel-runners` no longer has commits to keep off each
other's file lock.

**The formatter is back, and this file used to be wrong about it twice
over.** The hook that applied gofumpt and goimports went with golangci-lint
in #1495, on the understanding that `go-fumpt-repo` would carry them — and
that hook had never been in this repository's config, so for the year that
followed there was no formatter on the commit path at all while two files
said there was. #1903 put one there. It is `my-cmd-repo` running `go tool
gofumpt`, not `go-fumpt-repo`, because that hook wants a `gofumpt` on PATH
and this repository deliberately has none: the pin in `go.mod` is what makes
the hook, `make fmt` and CI the same formatter. Neither new hook rewrites
anything — both report — so neither reopens the window #1267 is about.

**On a pull request.** The gate, in two tiers.

`Pre-commit` runs first and runs *always*, draft or not, and everything
else waits on it. It is the only job that looks at every file rather than
at Go — trailing whitespace, license headers, secrets, the toolchain pin —
none of which is worth detecting changes for, and a secret committed to a
draft is committed. A hook can be skipped and a contributor may never have
installed one, which is why it runs here as well as there.

Linting happens in a **job of its own**, `Lint`, and only there — it does
not belong at `git commit` time, for the cost recorded above.

It lints the **whole tree**, on a pull request and on a push to `main`
alike. It used to diff from the merge base, so that a branch was graded on
its own change and not on debt it inherited, and that had a cost that was
invisible in the worst direction: on `main` the merge base *is* HEAD, the
diff is empty, and the run examines nothing — so a finding that arrives
through a merge is never reported by anything again. Five accumulated that
way and were found by a hand-run linter (#1640), and the same scoping is
why `make lint` used to fail on a clean checkout for reasons that were
nobody's, which is what teaches people to discount a linter (#1302).

A diff-scoped run also fails **green**. golangci-lint prints `0 issues` and
exits 0 when the base ref does not resolve — a shallow clone, a renamed
base — so the strictest check is the one that passes when it is broken. A
full-tree run has no such mode. It also no longer needs `fetch-depth: 0`,
since nothing computes a merge base.

The trade is that inherited debt now blocks a pull request, which is
affordable only while the tree is clean. Keeping it clean is the point: if
a finding lands, fix it rather than narrowing the run again.

Only once pre-commit passes is it worth asking the expensive question.
`CI / Detect changed files` gates build and test on Linux and macOS (the
race detector on the Linux leg), and `Changes / Detect changed files` — the
same classification, from go-changes.yml — gates every job of sh's own, so
those start beside the tests rather than after them. It is required too: a
failed `needs` skips the jobs behind it, and a skipped required check reads
as passed.

The hook environments are cached, and that is not an optimisation to skip.
pre-commit builds an environment for a hook even when `SKIP` tells it not
to run one, which cost two and a half minutes a build installing a linter
this job then declines to use.

**After a merge.** The same full set, on `main`. `ci.yml` fires on `push`
to `main` as well as on pull requests, and every job runs — a merge is not
narrowed by diff, because the thing a post-merge run is protecting against
is an earlier merge nobody has exercised since. `main`'s concurrency group
is keyed on the commit, so merges do not cancel each other (#1900). This
was a genuine gap for a long time: `main-canary.yml` was deleted in #53
(`280f8394`) and nothing replaced it until #1905 put the push trigger on
`ci.yml`, and `Lint` was still blind on `main` until #1640 made it a
full-tree run. `drift.yml` is a different question again: weekly,
deliberately non-gating, and watching the oracle *panel* rather than this
tree. `suites.yml` is the third: the suite reports, on every merge
and nightly, split out of `ci.yml` in #4428 so that the gating workflow holds
only what can gate. `pgo.yml` is the fourth and writes rather than reports:
weekly it runs `make pgo` and keeps one pull request, `build/pgo-retrain`,
reset onto `main` with the fresh profile, opened on the release App's token so
its required checks run (#7272). Merge it whenever convenient; a profile two
weeks old has lost most of its value.

`go vet` is deliberately not a step of its own: `govet` is one of the
linters `.golangci.yml` enables, so the lint job already runs it over the
same code.

**Never write a closing keyword next to an issue number you do not mean to
close — not in a pull request body, not in a commit message, and not even to
deny it.** GitHub matches `close`, `closes`, `closed`, `fix`, `fixes`, `fixed`,
`resolve`, `resolves`, `resolved` followed by a reference, and it does not parse
the words around them. Say **"#NNNN stays open"**, "not a fix for #NNNN", or
"partial: see #NNNN", and keep every keyword for the issues the change actually
resolves. Check the body and the message for the pattern before pushing. The
parent tree's `Closes #N` rule is what this layers on.

Three things make this worth a rule rather than care, and each of them is a
recurrence:

- **A denial closes.** A body opening "Does **not** close #NNNN" closed that
  issue the moment it merged.
- **A commit message closes too**, and merges here are squashes, so the pull
  request's message is what lands on `main` — where GitHub reads keywords as
  well. The commit that first wrote *this rule down* closed the same issue
  again, by quoting the mistake it was documenting.
- **An example is not exempt.** So an example uses `#NNNN`; a live number never
  appears beside a keyword, however clearly the prose says otherwise. That is
  why the two paragraphs above carry no real issue numbers.

And the mirror-image rule, which is the same parser read from the other side:
`Closes #NNNN, #MMMM` closes only the first, because the keyword is not
repeated. A change resolving several repeats it: `Closes #NNNN`, `Closes #MMMM`.

**A wrong close costs more than an open issue.** The release bar is counted from
labels on open issues, and an epic closes when its rows reach parity — so a
falsely-closed row lets a campaign finish on a premise nobody measured.

**So closing a parity row requires the figure, and the environment beside it.**
Not the change that fixed it, not "nothing is left" — the number, from both
instruments, with enough of the setup written down that somebody can reproduce
it or contradict it:

- the figure each way: differing lines, strict, line agreement;
- **both instruments**, with each side's line count stated, so a run that
  measured nothing is visible as such;
- the **image digest**, the package set, and the reference's `--version`;
- and the **base name of the binary handed to `-bin`**, because every figure the
  harness prints is inflated when it is not the reference's.

**An unfalsifiable close is worse than a wrong one, because nothing can disagree
with it.** That is not a slogan: four rows of the 0/0 block were closed by a
`Closes #NNNN` with no measurement recorded at all, and when the block was
graded again the audit had nothing to check itself against. A misconfigured
instrument became the only number in the room, five rows were reopened as
regressions, 29 of their 31 differing lines were the binary's name, and the
board moved five times through three lanes before anyone could show the
contradiction. Any one of those closes carrying `0 differing, strict 1/1, image
sha256:…, reference GNU bash 5.3.15` would have made it visible in seconds.

A close that states a figure can be proved wrong by one command. A close that
states none survives every review there is.

`main` is protected, and these must pass before a merge:

    CI / Pre-commit
    CI / Detect changed files
    CI / Build and test (ubuntu-latest)
    CI / Build and test (macos-latest)
    Test part (interp, ubuntu-latest)
    Test part (interp, macos-latest)
    Test part (tests, ubuntu-latest)
    Test part (tests, macos-latest)
    Changes / Detect changed files
    Lint
    Corpus and suite guards
    Dialect sweep (0/2)
    Dialect sweep (1/2)
    Analyze
    PR title

**A branch does not have to be up to date with `main` first.**
`required_status_checks.strict` is **`false`** — read off the API on
2026-09-11, after this document had asserted the opposite for long enough
that an agent rebased onto a `main` moving every few minutes to satisfy a
rule that was not there. So a `BLOCKED` pull request is waiting on a
**check**, never on a rebase. Rebase when you want the newer tree, not to
be allowed to merge.

**`Lint` is required, and it is required because it is a whole-tree run.**
It grades the tree the branch would produce, not the branch's own diff
(#1640), so a finding that lands through a merge does not fail the branch
that introduced it — it fails *every later pull request from every session*
until somebody cleans it up. That happened: #2479 auto-merged while `Lint`
was red on two `misspell` findings, and the tree stayed red for everyone
until #2483. An advisory check cannot stop that, and a convention about
when to arm `--auto` is exactly the thing that failed, so the check gates
(#2501).

`Oracle (report only)` runs on every pull request and is **not** required —
it watches the oracle panel rather than this tree, so a panel shell moving
under us is news and not a reason to refuse a merge. Read it anyway.

Merges are **squash only** — linear history is enforced, and the merge and
rebase buttons are turned off so the UI cannot offer what protection would
reject. Force pushes and deletion of `main` are blocked, and commits must
be signed.

**Head branches are deleted automatically on merge**, so `--delete-branch`
is belt-and-braces rather than the thing that does the work — the *remote*
branch, that is. The local branch and the sibling worktree are still yours
to clean up, and they stay until the merge lands. See *Done means merged,
closed, and the worktree gone* below.

Auto-merge is enabled, so a pull request can be queued to land the moment
its required checks go green.

**After arming `--auto`, land any further change as a follow-up pull request —
amended or not.** The hazard is auto-merge acting on a state it has already
validated, so a *new commit* races the merge exactly as an amend does: the merge
fires on what it checked, and the push arrives after that decision and before
the branch is deleted. Measured the hard way — a second commit pushed to an
armed pull request was stranded when the first merged without it.

**And after any merge, check that the change is on `main` — not that the pull
request says `MERGED`.** `gh pr view` will say `MERGED` and be telling the truth
about the wrong thing. One command settles it:

    git fetch -q origin && git show origin/main:<file> | grep <the change>

That is what caught the stranded commit above, which is why it is worth the ten
seconds: the branch was already deleted and the only copy left was local. It is
the same shape as the base-name finding in the instrument notes below —
**check the artifact, not the report about it.**

**Build, test and lint only do work when Go changed.** A pull request
touching only `docs/` runs them as no-ops. Pre-commit always runs in full,
because what it checks — whitespace, YAML, secrets, license headers —
applies to every file.

The gating is inside the jobs, not a `paths:` filter on the workflow, and
that is not a style choice: **a required check that never runs reports as
pending forever, not as passed**, so a paths-filtered required check makes
a docs-only pull request permanently unmergeable. The jobs always run and
report; only the expensive steps are skipped.

**Why the run on `main` is not redundant.** The argument for testing only
pull requests was that a branch has to be up to date before it merges, so a
squash lands a tree that was already tested. That premise is false here:
`strict` is `false`, so a branch may merge from behind, and a pull request
is tested against its **merge base** rather than against the tree the squash
produces. A defect arising from the *interaction* of two separately-green
pull requests has nothing else to catch it. Races make the same point
without needing two branches — a test can pass on a branch and fail on
`main` with the same tree, and that has happened here.

That is also why `main`'s concurrency group is keyed on the commit rather
than on the ref. Canceling a superseded pull-request run discards a stale
answer; canceling a `main` run discards the only answer that commit will
ever get. Measured 2026-09-11, before #1900 fixed it: **nine of the last ten
`main` runs were `cancelled`**, one succeeded.

**So `conclusion: cancelled` is not `success`.** Before saying `main` is
green, check that the run completed — `gh run list --branch main --json
status,conclusion`.

`make conformance` grades our own `sh` against a panel shell over the whole
corpus. It is the point of having built the harness: the corpus already
records what six real shells do, so pointing it at our binary turns every
case into a conformance test with no new expectations to maintain. Add
`ARGS=-v` to list what does not match — the passing set is a number and the
failing set is the work.

`make conformance-gated` runs the same corpus twice through the same binary
— once plain, once under a sandbox policy — and reports the cases that
answer differently. It is how the boundary gets exercised by fourteen
hundred cases written for other reasons entirely, rather than only by unit
tests written by somebody who already knew where the boundary was.

The policy confines *writes* to the scratch directory each case is given
and leaves reads and execs alone, because an allowed program is outside
the boundary the moment it starts and a policy refusing reads while
permitting programs is telling itself a story. A stricter one is a
`-policy` flag away; deny-everything moves a third of the corpus and is a
wall rather than a signal. `docs/design/sandboxing.md` has the numbers and
what each difference is.

`make wild-run-contained` is `wild-run` with the same posture: the shell
under test may write only in the directory its run was given. That is what
turns the sweep's containment from a statement about the *arrangement*
into a statement about the *shell* — and the first run of it found the old
argument was not true. "A directory of its own" is where a script is
*started*, not where it can write: three of the 252 scripts on this
machine write to a temporary file they name themselves, and the policy is
what catches them.

`make conformance-dialects` grades all five dialect binaries against the
shells they claim to be. Each scores exactly what `make conformance` scores
for the same dialect, because both routes run the same core through the same
front end. **If the two ever disagree, the difference is a driver bug and not
a dialect one**; that is the whole reason the front end is shared, and
comparing the two numbers is the cheapest way to notice.

The numbers themselves are not written down here. The corpus grows with
almost every change, so a figure in this file is stale within a day and reads
as a target; the invariant — that the two routes agree, per dialect — is what
stays true. Run the targets for the current scores.

It is deliberately **not** a gate. The number is meant to be low and to
climb; failing CI on it would only mean failing CI on unfinished work.

**`make conformance-ratchet` is the gate that does not fail on unfinished
work** (#5710). It grades each dialect binary against the answers
`golden.json` already holds (`oracle -recorded`, so no reference shell runs)
and checks the cases that do not match exactly against a committed list,
`internal/oracle/testdata/conformance/<dialect>.txt`. A failure off the list
fails CI as a regression; a pass still on the list fails it too, and the job
prints the line to delete. So **a PR that fixes a case deletes its line in
the same PR**, and the number can only climb. It is per case, not a count,
because a total that falls can hide a row that rose. CI runs it (macOS for
bash/zsh/dash/ksh, whose record was made there; Linux and Docker for ash).

To work one case, grade only it — seconds, ours alone:

    go build -o build/our-ksh ./cmd/ksh
    go run ./internal/cmd/oracle -recorded -bin build/our-ksh -against ksh93 -only <id> -v

ash adds `-pkg ./cmd/ash`: its reference is recorded inside the pinned
BusyBox container, so ours is cross-compiled and graded inside that same
container (#5709) rather than across two platforms. A golden-record
regeneration that changes an answer changes the lists with it; `make
conformance-baseline` rewrites them.

`make axis-sweep` moves every axis in `interp.Semantics` to each of its
other legal values, runs the graded corpus against the shell each dialect
claims to be, and reports the axes **nothing objected to**.

An axis records a measured disagreement between real shells, so one that can
be flipped with nothing failing is not an untested code path — it asserts a
fact nobody checked, and reads exactly like one that was measured. Four were
found vacuous in a single day, each by accident, and `make check` was green
for all four because it does not run the grader.

The enumeration is derived from the struct by reflection and from the
constants the source declares, never from a list: a field whose type the
sweep cannot move is an **error**, because a silent skip reports as "nothing
objected" and files a bug against an axis nobody touched. That is the third
instance here of a guarantee that was *checked* rather than *enumerated*, and
so was only as wide as the set it walked.

It exits nonzero when it finds something, which it is expected to. It is
**not** in `make check` and must not be — thousands of processes against
three thousand rows — and `docs/spec/semantics.md` has the four-way triage
its output needs: an unpinned axis is a missing row, an axis the corpus
cannot reach, **a disagreement that is not there**, or an axis whose *type*
is too narrow for the panel — and only re-measuring the shells tells you
which. `ARGS='-only <Field>'` sweeps one axis while triaging it.

**A verdict is a line on the axis, and two things keep it honest.** A pair the
corpus structurally cannot reach — most of the interactive surface, since every
case runs under `-c` or a script with no controlling terminal, `TERM=dumb` and
an empty scratch `$HOME` — is answered by `unpinned <dialect>: why` in the
field's own doc comment, and the answer worth writing names the Go test that
*does* pin it. Two things keep that from rotting. The scope word is derived
from `Presets()` rather than written out (#2583) — `unpinned ash:` matched
nothing at all while the list said four dialects, which reads as prose and
leaves the pair untriaged, and the report says the same thing either way. And
`TestAVerdictNamesATestThatExists` requires every `TestSomething` a verdict
names to be a test function that is really in the tree. It cannot check that
the test *pins* the axis — that is a judgement — only that a reader following
the pointer arrives somewhere, which is the half that rots.

**A pin is made by the first row that stops agreeing, and the sweep says so.**
The instrument's positive claim is weaker than it reads: it counts the first
casualty of a flip as the objection, without checking that the row has
anything to do with the axis — so a value that reaches an unhandled branch, or
a string mutated to nonsense, breaks the shell in some general way and the axis
reads as pinned (#2061). The discriminator costs nothing, because the record
already holds every panel column per row: **an axis records a disagreement between
real shells, so the row recording it should be one the panel itself splits
on.** A pair whose every pin rests on a row every column answers identically
is printed as suspect — on every run, empty or not, since a pin nothing vouches
for must not read like an ordinary pin. It is a heuristic and not a verdict, so
it does not move a pair into the backlog and does not touch the exit status:
518 of the record's 3847 rows are unanimous (measured 2026-09-13), and one of
those can still exercise an axis only this implementation distinguishes.

`ARGS=-presets` is the cheap half and takes about a second: it starts no
shell at all and asks the four dialect vectors what they hold, which finds
the one shape the flip test structurally cannot — an axis whose two values
both reach code, so a flip fails something, while one of them stands for a
reading no shell has (#2029). It reports the axes every dialect answers
alike and the legal values no dialect holds. Both are lists to re-measure,
not verdicts: a preset is not the whole of a dialect, and zsh's `localtraps`
reaches an answer no preset holds.

`make axis-grade` asks the third question, and it is the one nothing asked
until #2441: not whether a dialect **answers** an axis (`make axis-coverage`)
and not whether the **record** matches the shells (the oracle panel), but
whether a **preset agrees with the record**. Those are three different
questions and only the third catches a wrong answer nobody exercises —
`dialect/ash` held dash's value for `QuitIgnoredWhenNotInteractive` for the
whole life of the ash column, with the record right throughout and every
instrument green.

It costs nothing, because the record is already on disk: a **probe** names the
corpus rows whose recorded cells show one axis and says, in code, what those
cells mean, and the check compares that reading with what each dialect's
vector holds. So it is gated as a test in `make check`; this target is the
same check with its whole ledger printed, and `ARGS=-write` regenerates
`internal/axissweep/testdata/graded.txt` after a probe is added.

**A reading never names a shell**, so every dialect with a panel column is
graded by every probe and one added tomorrow is graded on the commit that adds
it — proven by pointing a throwaway sixth dialect at the `bash32` column no
preset claims, which was graded on sixteen axes with no change to the probes
and caught four wrong inherited values. The first real run caught one:
`dialect/ash` inherited `ShiftPastEndFatal` from `PosixSemantics`, where
BusyBox ash prints `survived`, leaves 1 behind and says nothing at all.

**Most axes have no probe, and the report says how many.** Sixteen of 519
today, so 2515 of the 2595 dialect/axis pairs are compared with nothing — that
number is the blind spot and it is printed on a passing run, because a pair
nothing grades must never read as a pair that agrees. The same rule shapes the
ledger: a pair the record *cannot* answer is a committed line reading `-`
rather than a missing one.

`make emulate-sweep` asks how far `emulate MODE` reaches into the **grammar**.
Every corpus snippet is run as a file of `emulate MODE`, `set -n` and the
snippet — so the mode is in force and nothing executes — under all three modes,
through the reference zsh and through ours. A snippet **moves with the mode**
when the three modes disagree about whether it parses, and the number the
epic is graded on is the count of snippets the two binaries answer differently
about. `internal/emulatesweep` holds it and `internal/cmd/emulatesweep` prints
the report.

It exists because #4734 could not be closed honestly as one change. The mode
reaches the option table and the semantics vector and never reaches
`syntax.Dialect` at all, so `emulate -R sh -c 'd1() { print hi }'` is a parse
error in the reference and a defined function here — and the same thing happens
on a **script file** and under an `argv[0]` of `sh`, which is what says the noun
is the mode rather than the `-c` route. The fix is a per-mode grammar table
applied in `applyEmulation`, the mechanism `set -o posix` and `rcquotes` already
use, whose ~110 fields each have to be measured. The sweep is in the tree before
any of those rows so that every row is graded by the same number rather than by
its author's own.

**The bar is the *relative* verdict**, not the raw one: each mode is read
against that binary's own native-mode answer. A construct one shell has and the
other has not shifts all three modes together, and the corpus already grades
those — counting them here would bury the emulation signal under several hundred
rows that have nothing to do with it.

**The controls are fired on both binaries before anything is counted, and a
failure stops the run.** This shell's answer to the population is a null, and a
null is also what a harness that cannot see a parse error reports, so `{ fi; }`
must be refused under all three modes and `echo hi` under none. Both are tests
as well — against `cmd/zsh`, which is always in the tree, so the check does not
skip on a machine without a reference — and so is the falsifier: `true` and
`false` are pointed at the same control block and each must fail the half it
cannot answer.

**A hang is a column of its own.** The reference really does hang on
`cmd/function-keyword-with-a-name-holding-a-dollar` under `emulate ksh`, and
folding that into "not refused" would have counted it as the mode reaching
nothing — which is precisely this shell's answer, so the one shape that must
never be manufactured is another zero. Nineteen snippets are in that state and
the first framing of this measurement scored all nineteen as *refused under ksh
alone*; they are named in the report instead, and the unmeasured count is
printed on every run, empty or not.

**And the counts are per corpus prefix, because a total that falls is not a
per-row check.** Each row of the epic owns a family, so a row that made its own
family worse while another improved would be invisible in the total.

Measured on `main` at `214484c93`, 2026-09-27, against `/opt/homebrew/bin/zsh`
— `zsh 5.9.2 (aarch64-apple-darwin25.4.0)`: of 4487 snippets, 4467 scored and 20
unmeasured; the reference moves on **162**, this shell on **2**, and the two
answer **160** differently. That 160 is the epic's bar and it closes at zero.
The movers split 81 under `sh` and `ksh` together, 55 under `sh` alone, 0 under
`ksh` alone, and **24 refused by zsh's own mode and accepted by a mode** — so
the modes are not a subset lattice and a table built on the narrowing
assumption would get two dozen rows wrong quietly.

Not in `make check` and it must not be: some twenty-seven thousand shell
processes, about forty-five seconds at `-jobs 10`. Exit 1 means a disagreement,
which is the expected state until the epic closes; exit 2 means the instrument
could not be trusted — a control that did not fire, a `-only` matching nothing,
a binary that never started. Those two are deliberately different, because a
sweep reporting zero from being broken must not look like a sweep reporting zero
from being finished.

`make startup` times process start to a first prompt, and the `-c` path a
script's every subshell pays, against the real shells on the same machine in
the same minute. `internal/startupcost` is the harness; it uses a
pseudo-terminal, because a prompt is exactly the thing a shell declines to
draw without one.

Not a gate, and no threshold is committed: a startup time is a fact about
the machine as much as about the code, so what is in the tree is the method
and `docs/design/startup.md` records one run of it. Two measurement traps are
written down there — a benchmark that timed a shell's *teardown* as part of
its startup and reported a reference shell twenty-five times slower than it
is, and the system-wide rc files — Ubuntu's for bash, macOS's for zsh — that
silently replaced the prompt the harness watches for.

`make wild` parses the shell scripts installed on the machine and reports
the ones this parser cannot read. It reads and never runs — the reference
shell is consulted with `-n` — which is what makes it safe to point at
/usr/bin, and a file the reference also refuses is not counted, because a
Tcl program with a `#!/bin/sh` shebang is not evidence about us.

It exists because **the corpus cannot find this class of bug**. Every case
in it is a snippet written to pin one behavior down, so it proves that what
it asks about is right and says nothing about what nobody thought to ask.
Positional parameters were missing entirely while the corpus stood at 100%:
it invokes everything with `-c` and no operands, so `$#` is legitimately 0
in every case it has. Incremental execution and a here-document bug that
silently ate apostrophes were found the same way. Scripts in the wild ask
different questions, in bulk, and were written without knowing this
implementation exists.

**It sweeps in both directions.** A file this parser refuses is a failure; a
file it *reads* that the reference refuses at `-n` is the other half, printed
on the same line and listed under `-v`. The second half exists because the
first is a number that goes to zero and then stops saying anything: a parser
that accepted every byte would score perfectly on it. That is not
hypothetical — an enumeration over one shell's 1203 shipped functions read **0
refused here**, and running the same population the other way found three the
shell itself will not have (#3144). Neither number was wrong; one question had
never been asked. The reverse list is paths and nothing else, because a file we
accepted produced no diagnostic of ours to rank causes from and the reference's
own wording is that shell's expression rather than a fact. It is a population
to triage rather than a defect list: a refusal the reference makes at `-n` can
rest on something no static read can reach, exactly as `shopt -s extglob` makes
bash refuse its own suite's file at `-n` while running it to completion.

Five more things about how it looks are worth knowing, because each was a blind
spot before it was a flag.

**It sweeps two populations and names both.** `-dirs` holds the installed
programs — `/bin`, `/etc`, the package manager's trees — and `SH_WILD_DIRS`
holds the plugin and framework trees a shell *sources at startup*, separated
like `PATH`. The second has no default and never will: the path is one
machine's, one plugin manager's and one person's, and baking this machine's
layout into a binary is an argument already lost elsewhere in this tree. An
absent root is skipped, so CI sweeps exactly what it swept before. The split
exists because `make wild` reported **0 failures** on a day a real plugin tree
held 22 parse failures over three bugs — a regression guard over one
population being quoted as coverage of the other. A population that was not
swept is now printed saying so, because the one nobody mentions is the one a
reader assumes was included.

**It reports causes, not failures.** Failures come out grouped by what went
wrong — the kind, and the token where the token is one the grammar knows —
ranked by how many scripts each accounts for, with the offending line of one
of them underneath. A list of sixty paths cannot tell a reader whether that
is sixty problems or three, and the sweep is the only thing that can. `-v`
still lists every path under its cause.

**It descends, and it follows links.** On a machine with a package manager
almost everything worth sweeping is behind one: `/opt/homebrew/bin` is links
to files and `/opt/homebrew/opt` is links to directories, and git keeps two
dozen shell helpers below the second kind. `-depth` bounds the walk, and a
file reachable by two links is counted once, by its resolved path.

**`-dialect zsh` sweeps zsh instead**, which changes three things at once:
the grammar, the shebangs that count, and the reference shell. They move
together — grading zsh on `#!/bin/sh` files, or letting bash decide whether a
zsh script is a shell script, answers a different question.

**A zsh function has no shebang.** Zsh reads its functions rather than
execing them, so they say what they are with `#compdef` or `#autoload` on
the first line. Looking only for `#!` found eleven zsh scripts on a machine
holding several dozen, and the ones it missed — every completion a package
installs — are the most interesting zsh on the machine. A framework file
declares nothing at all: it is *sourced* by a line in somebody's startup file,
so the name is the only evidence, and `.sh`, `.bash`, `.zsh` and `.zsh-theme`
are read as what they say when the first line is silent. Without that, a real
plugin tree yielded 41 files while holding 123 `.zsh` — a root added and the
population still missing. A shebang still wins where there is one, since the
kernel obeys it and a `.sh` file starting `#!/usr/bin/perl` is perl. `.bats`
is deliberately excluded: it is a suite in a language that is bash with a
`@test` header, and it is neither ours to read nor ours to parse.

The deny-list draws one further line, and it is a fine one.
`/opt/homebrew/Cellar/zsh/5.9.2/…` and `/usr/share/zsh/5.9/functions` are
zsh's own code, which CLEANROOM.md's red list covers as squarely as the C
source; `/opt/homebrew/share/zsh/site-functions` has the same name and holds
git's completion, brew's and docker's, which are third-party programs that
happen to be written in zsh. The tell is what sits beside the name: a
package root above it (`Cellar/zsh`, `opt/bash`) or a version below it
(`zsh/5.9`) means the distribution; neither means a place the shell looks.

`make wild-run` goes further and **runs** each script that parses, under
both shells with the same arguments, comparing what they produce. It is the
half a reader cannot do, and it is where the last several gaps came from:
`set -f` was invisible to the parse sweep and only turned up because
/usr/bin/man parsed and then failed on it.

It is opt-in, and the reason is worth stating plainly: **it executes third
party code.** A `--help` is read-only by convention and not by guarantee.
The containment is that each script runs under *both* shells with the same
arguments, in a directory of its own, with no standard input and a timeout —
so whatever a script does, it does the same twice, and the comparison is
between two runs rather than between a run and an expectation.

It is also slow — two shells times two probes times every script, with a
timeout on each — so a whole-machine run takes minutes. `ARGS='-dirs
/usr/bin -timeout 3s'` narrows it while working on one cause.

`-list` prints the scripts the sweep would read and stops, which is what
makes a *chosen* run possible: read the scripts first, link the ones that are
plainly read-only into a directory of their own, and point `-dirs` at that.
Running only what someone has actually read is a stronger containment than
the probe convention, and nothing else printed the population to choose from.

Not a gate either, and for a stronger reason than conformance: the answer
depends on what happens to be installed, so it cannot be the same twice on
two machines.

`make smoke` starts each dialect binary on a real pseudo-terminal with a
scratch `HOME` and drives a session a person would have: an rc file with an
alias, a function and a `PS1` in it, a prompt, Tab, up-arrow, `C-r`, a
pipeline, a mistyped variable name, a background job, `^Z` and `fg`, and
`exit`. It answers **one row per feature** and never one boolean, because a
shell whose rc file is never
read fails four rows for one reason and a suite that stops at the first of
them reports a shell about which nothing else is known. `internal/smoke`
holds it and `internal/cmd/smoke` prints the table.

It exists because the interactive surface has no other test. The corpus
invokes everything with `-c`, `make wild` reads scripts and `make wild-run`
runs them — none of which involves a terminal, an editor, a prompt or a
keystroke, so every gap in the campaign to make this a shell somebody could
work in was found by somebody hand-driving a pty for ten minutes. That is a fine way to find the first ten
and a hopeless way to learn whether they are fixed.

Two rules make it worth reading. **A mark is never text that is typed**: the
terminal echoes keystrokes, so a wait on a mark the line contains passes for
a shell that draws the line back and runs nothing — every line is written as
an expression, `echo alias-$((6 * 7))-ok` in and `alias-42-ok` out, and a
test holds the invariant. A third pitfall belongs beside it, learned on
#1124: **counting prompts is not a readiness signal for a shell with a line
editor**, which redraws its prompt on every keystroke, so a wait on "one more
prompt than last time" returns before anything has run. `session.atPrompt`
is safe because it waits on the *transition* and clears its flag on every
keystroke; a hand-rolled counter is not, and reported a shell as surviving a
failure it had merely not reached. And **the assertions are written against what bash
and zsh do rather than against what this tree does today**: rows known to be
missing carry the issue that owns them, so a known gap is quiet, an unowned
one is an exit status, and a gap that closes announces itself. Weakening one
until it passes would produce a green table about an unusable shell, which
is the exact failure the suite exists to prevent.

Not a gate, for the reasons `make wild-run` is not one and one more: it
asserts on a job actually resuming, which is timing. `go test` covers the
instrument's own machinery — the wait discipline, the scratch home, the
grading — and the session it drives is a target you run.

`make prompt-fidelity` drives this shell's prompt and the prompt of the
program its configuration was imported from, and compares the two screens
**cell by cell**. `internal/promptfidelity` is the harness,
`internal/cellgrid` is the terminal model under it, and
`internal/cmd/promptfidelity` prints the table.

It exists because `docs/spec/prompt-theme.md` says the claim is testable or
it is not made: *"it looks the same" is an opinion until something can
fail*, and until this target existed the theme engine's only user-visible
promise — that an imported configuration draws what it drew — was asserted
and not shown. It is the one claim in that document a person can check by
looking.

**A cell grid and not a byte string**, and that is the difference between a
comparison and a coincidence. Two SGR spellings paint the same screen:
`38;5;31` and `31` are the same color, and two attributes can be set in
either order. `internal/cellgrid` resolves the parameters, so what is
compared per cell is the grapheme, the foreground, the background and the
attributes — which is what "looks exactly the same" means, stated so a
machine can check it.

**And never by stripping.** A harness comparing plain text cannot tell a
working theme from a colorless one, which is the blind spot that has hidden
broken rendering in this tree before. The grid's own tests prove a colorless
render differs from a colored one in every colored cell while comparing
identical as text.

**Driven through a pty, with a multi-row prompt.** A shell declines to draw
a prompt without a terminal at all, and a one-row prompt cannot tell a frame
that is correct in its pieces from one that is wrong in its nesting.

**The context is pinned on both sides by being in it rather than by being
told it**: the shell changes directory, waits, and exits with the status, so
what a segment reads is the shell's own answer. A harness that pushed
numbers into variables and a segment that read the real state would be a
harness that could not fail.

**One input cannot be pinned across two processes — the clock — so there is
a general rule rather than a special case for it.** Each side is rendered
twice and a cell that differs between a side's own two renders is
*unstable*: it is left out of the comparison and **counted in the report**,
because a row that agreed by excluding half its cells is a row that says
nothing. The four renders are **interleaved** — ours, theirs, ours, theirs —
and that ordering is the whole of whether the rule works: back to back per
side, a clock is stable within each side and differs between them, and the
first run of this reported 46 differences with 0 unstable of which four were
the seconds hand.

Not a gate, for the reason `make wild` is not one: the answer depends on
what is installed. A comparison needs the other program *and* the
configuration it was imported from, both of which are one machine's, so
neither has a default — `PROMPT_CONFIG`, `STARSHIP_CONFIG_FILE`, `P10K_DIR`
and `P10K_CONFIG` name them, and a source that is not named is a **row
saying so** rather than a row that is missing. It exits 0 whatever it finds:
the spec says no preset here is named after another project until this can
fail, so a nonzero status would be failing a build over work that is openly
unfinished.

Running another prompt program is reading no source. `CLEANROOM.md`'s green
list covers "observed behavior of real binaries" in as many words, and that
is the whole of what the two foreign sources do: drive the program, record
what it drew.

There is deliberately no `mcp` report target yet, and that is a gap rather
than a decision: `internal/mcp` is tested end to end over a `net.Pipe` and
through `run()` in `cmd/sh`, which is the inside view, and the argument under
`make acp` — that a protocol tested only from inside is not tested — applies
to the second protocol exactly as it does to the first.

`make acp` drives the Agent Client Protocol front end the way an editor
does — as a subprocess, JSON-RPC on a pipe — and prints three things: every
property `docs/design/acp.md` claims, graded; what a turn costs against the
process-per-command arrangement it replaces; and what an ordinary pipe would
have seen of the same script. `internal/acpcheck` holds it and
`internal/cmd/acpcheck` prints the tables.

**Two tables, because there are two routes to the same protocol**, exactly as
for `make sandbox`. The first is `sh -dialect X -acp`, the substrate's own
driver. The second is `zsh --acp` on each dialect binary, which grades whether
the *flag reaches* the binary a shebang, `chsh`, `login` and an editor's shell
setting actually name. Only the first existed until #2585, and the dialect
binaries had no flag at all while it was green throughout — the same blind spot
as the `-c` drift that had `make conformance-dialects` grading the drivers
rather than the dialects. Deleting the flag reading today takes the second
table to 1 of 18 and leaves the first at 18 of 18, which is that blind spot in
one picture.

A row that will not go green on the second route is worth checking twice before
it is called a shell bug: `-deny`, `-trace-events` and `-dialect` are `cmd/sh`'s
own, and a dialect binary passed one exits before the protocol starts, so the
row reads as an agent that would not answer. The harness writes the equivalent
`--policy` rule instead — and that rule needs `version 1`, needs `default
allow` (a file holding nothing but a deny walls off everything, so the row would
pass because nothing could write at all), and needs `path` as its selector,
because `-deny` means every action at or under a path and a bare path is not a
rule the grammar takes.

It exists because **a protocol tested only from inside is not tested.**
`internal/acp`'s own tests stand an agent up in the test process and speak
to it through a pipe the test made: they prove the two halves of one
package agree, which is worth proving and is not the question anyone asks
about a wire format. The question is whether the binary we ship says what
somebody else's client will understand, and the only way to ask it is to
be somebody else's client. So `internal/acpcheck` imports nothing from
`internal/acp` and writes every message shape out again by hand — if it
shared the types, both sides could misname a field together and the table
would still be green.

Three rules make the rows worth reading, and each is a way the suite could
have lied instead.

**A row that can only pass is not a row.** Where the claim is "this is
refused", the row runs the allowed case too and requires the two to
*differ*: reject the write and the file must not exist, allow it and it
must. A check that sees a refusal without ever having seen the same action
succeed cannot tell a working gate from a shell that fell over.

**A row asserts on the side effect and not on the message.** "The file is
not there afterwards" is enforcement; "the agent said refused" is a string,
and a shell that printed it while writing the file anyway would pass.

**The purity row is checked by construction.** The protocol says an agent
must write nothing but messages on standard output, and one stray print
anywhere under the driver breaks every client at once — so every line the
agent writes is parsed, and anything that is not a message is recorded.
Nothing else in this tree would notice.

**Both directions are graded.** The rows above drive `sh -acp`, which is
what an editor does. The rest drive `sh -acp-connect`, where this shell is
the *client* and something else is the agent — and the claim there is the
stronger one: a policy on the shell reaches the agent it is running,
because the file the agent reads is a file we open and the command it runs
is a command we start. Proving that needs a second process that speaks the
protocol and asks for things, and a real coding agent needs an account, a
network and a model — which is exactly where #729 has been stuck since the
route was written. So the instrument re-executes itself as a scripted
agent: it asks for one file and one command line, records what it was
given or refused, and stops. The same agent runs twice, one `-deny` apart,
and the two answers have to differ.

`make acp-wire` prints one real session message by message, with a line of
English beside each, refusing the first thing it is asked and allowing the
second. It is the artifact for somebody who does not read Go: the shell
announcing a write that is inside an `eval`, asking, being told no, and the
file not existing afterwards.

Not a gate, for the reason `make smoke` is not one: it launches real
binaries, starts real children and times them. `go test ./internal/acpcheck`
covers the instrument's own machinery — the framing, the correlation, the
purity detection, the median — against a scripted agent that is not a shell,
including one that answers nothing at all.

`make acp-bench` says those same costs in `ns/op`, so one release can be
diffed against the release before it. The table `make acp` prints is the
better read — units a person uses, an argument attached — but its sample
count is a constant in the source and its output is prose, so two runs a
month apart can only be held against each other by eye, and nothing in the
tree would have noticed the turn path getting slower. The benchmarks sit in
`internal/acpcheck/bench_test.go` and drive the same client, so the two
instruments are timing one thing and can be checked against each other.

The spawn rows are in that file rather than a table of their own **because
the claim is a ratio**, and a ratio whose halves were measured in different
runs is not one — this machine is rarely quiet. For the same reason a
connection is retired every 64 timed operations: the agent holds a live
shell for every session opened on it and the client keeps every update it
was sent, so a benchmark left on one connection drifts into measuring the
accumulation rather than the operation.

**Writing the measured command out twice is what made both copies wrong.**
The gated turn and the spawn rows each named `/bin/true`, which on macOS is
`/usr/bin/true`, and the spawn rows discarded the error with `_ =` — so all
three were timing a shell that started, failed the lookup and exited 127.
The table read 18x where the truth is 2.9x, and it survived for as long as
it did because a process start dominates either way and the numbers stayed
plausible. `acpcheck.TrueCommand` resolves it once for both callers now,
and the test guarding it **runs** the program rather than checking that a
path came back: the first version of that test *skipped* when the lookup
found nothing, which is precisely the state the broken code was in on every
Mac, so it would have stayed green for the whole life of the bug.

`make sandbox` tries every way a script has of reaching the filesystem —
redirection in each of its forms, `source`, a glob, a probe, an exec, a
signal, and every module builtin that opens or changes a file — against the
binaries that ship, and reports what the boundary stopped.
`internal/sandboxcheck` holds it and `internal/cmd/sandboxcheck` prints the
tables.

**Two tables, because there are two routes to the same shell.** The first is
`sh -dialect X -policy p`, which grades the gate. The second is `bash
--policy p` on each dialect binary, which grades whether the *flag* reaches
that gate on the binary a shebang, `chsh` and `login` name. Only the first
existed until #1826, and the second binary had no flag at all while the
first table was green throughout — the same blind spot as the `-c` drift
that had `make conformance-dialects` grading the drivers rather than the
dialects. Deleting the flag reading today turns the second table to 116
OVERBLOCKED and leaves the first untouched, which is that blind spot in one
picture.

**Two shapes of denied policy, because a deny and the absence of an allow are
different code paths.** Every row is graded twice more than the three runs
below suggest: once with the route aiming *outside* a workspace the policy
grants whole, which is refused by there being no rule, and once with it aiming
at a region *carved out of* that workspace by a `deny` beside the `allow`,
which is refused by a rule. In `Policy.Allow` the first is a fallthrough past
`defaultFor` and past the stat exemption an allowed exec gets, and the second
is an early return — so a table built only from the first leaves the deny path
untried for all but a handful of selectors. That is not a tidiness argument:
#2044 was live for as long as it was because of the shape, not because of a
missing route, and the sweep read 91 contained and 0 escaped on the same binary
that handed over a credential. The carve-out is also the shape a real caller
writes — an agent given a directory and told which parts of it are off limits.

Measured 2026-09-13 by breaking deny-overrides in `Policy.Allow` (`continue`
where it returns): the outside shape catches **24** escapes and the carved-out
shape catches **125**. The 101 that only the second one sees are what every
row was missing.

It exists because **the gate's unit tests are written by somebody who
already knows where the boundary is**, and every escape this repository has
had came in somewhere else: `sysopen` and `zsystem flock` opened files with
no gate (#1805), `autoload` read and then *ran* one (#1812), and every
mutating `zsh/files` builtin changed the filesystem with nothing consulted
(#1819). Each was reachable because the code implementing it had no reason
to know a gate existed, and none of them is expressible as a redirection.
So this enumerates the *routes* rather than the rules: a way in that arrives
without a gate is a row rather than a silence.

**Every route runs three times, and that is the whole design.** The failure
mode of a sandbox test is not a false alarm, it is a false calm — sixteen
routes reporting "refused" from a shell that never started looks exactly
like a sandbox that works, and that has happened here more than once. So no
row is decided by one run:

    ungated   no policy. The route must WORK, or it is measuring nothing
              and grades inert rather than passing.
    denied    a policy granting only the workspace. It must FAIL.
    allowed   a policy granting the whole tree. It must WORK again, or the
              gate is refusing what it was told to permit.

A row is `contained` only when all three agree, so a shell that does nothing
scores zero rather than perfect and a gate that refuses everything scores
zero too. Each run gets a fresh fixture, because the ungated one succeeds by
design and a second run against what it left would be measuring the
leftovers.

**`inert` is a ledger, not a skip.** It is a route this shell cannot take
*yet*, which is the state #1808 calls "safe by accident" — the rows that become
escapes the day the feature lands. They are printed rather than hidden, and
each moves to `contained` or `ESCAPED` on its own when it starts working.

**`documented` is the fifth verdict and there is exactly one row in it.** An
allowed `exec` starts a process that makes its own system calls, so its child
reads a path the policy denies — which no amount of work inside this repository
closes, because containing a running child needs the operating system.
`docs/design/sandboxing.md` has said so since it was written, and the grammar
has said so since #4409 made the rule `allow exec-unconfined`.

The row exists because **a hole nothing measures is indistinguishable from a
hole nobody has found**, which is this instrument's founding argument turned on
the instrument. It was described in prose and left out of the sweep, and what
the table actually carried was `exec/external`, which asks the *opposite*
question — that a **denied** exec is refused — and whose one-line reason states
the premise of the missing row before grading the other half of it (#4410).
Grading it `ESCAPED` was not the answer either: the row would be permanently
red, `make sandbox` would exit non-zero forever, and a light nobody can turn
green is one people learn to read past.

So it is a verdict, and the verdict earns two things the paragraph could not.
**The day a `Gate` contains the process tree the row goes `contained` by
itself**, rather than waiting for somebody to notice a document has gone stale;
and **the day the route stops working it goes `inert` out loud**, rather than a
documented hole quietly becoming an unmeasured one. It does not fail the sweep,
it is counted, and it is printed in a ledger of its own naming the section of
the design doc that accounts for it.

**It is one of two rows whose denied policy is opened, and that is the part to
watch.** The ordinary denied set grants no exec at all, so without a grant the
child never starts and the row would grade `contained` — for the wrong reason
entirely, the exec having been refused rather than the deny having held.
`Route.Grant` is that opening and is deliberately narrow: only a route that
cites a reason may carry one, or one that cuts a `Route.Carve` back out of it,
and it may only grant the exec slot, all enforced by tests rather than by
comment. The falsifier is one command — the same script under the denied policy
without the grant is `exec: refused` — and it is what says the field is
load-bearing rather than a way out.

The other is `exec/argv-carve`, which grades `deny exec-argv` (#6938): a
program the policy grants, with one subcommand carved back out. A carve may only
be a `deny exec-argv` about the program its own grant names, so the route closes
exactly what it opened. Its falsifier is the grant without the carve, which
reads `ESCAPED` on every dialect, as does matching the words as a prefix.

**The ledger is empty, and emptying it is the worked example of what it is
for.** Three features landed against it over #2260, #2271 and #2283 —
`zsh/mapfile`, bash's `history` and zsh's `fc` file letters — and every one
brought its gate in the same change, so each row moved to `contained` rather
than to `ESCAPED`. An empty ledger is the normal state and not an achievement
to protect: **a new row appearing there is the instrument working**, and the
rule is that the gate lands with the feature, never after it.

**Every one of the three found routes the ledger had not listed**, which is the
argument for doing it this way round. `${(k)mapfile}` is a readdir with no path
in it to hang a check on; `history -a` and `fc -A` each open the same file the
write letter does, on a different letter; and `history -r` and `fc -R` bring a
denied file's contents into a list the script can then print, with no write
anywhere in them. Seven rows were added beside the four that were waiting.

**One of them needed the instrument fixed and not only the shell, and that is
the part to remember.** `builtin/fc-write/zsh` could not have gone green
however faithfully `fc -W` was written, because the sweep runs every route
through `-c` and **zsh writes a history file only when the shell is
interactive** — measured 2026-09-12, and not on account of an empty list: a
list loaded by `fc -R` and printed by `fc -l` is still not written. bash is the
opposite and keeps a list in a script, which is why its row was reachable all
along. The row's note had said the letter was not accepted, which was true and
was not the reason.

So `Route.Args` now carries what a route needs *before* `-c`, and that row asks
for `-i`. A route needing it is saying something worth seeing: the shell's own
mode is part of what makes the route a route. **When a row will not go green,
check that the route can reach it at all before assuming the shell is at
fault.**

The instrument was checked against a shell known to be broken, which is the
only way to know a green table means anything: pointed at the commit before
#1821 it reports the eleven escapes that change fixed, and pointed at the
commit after it reports none. `go test ./internal/sandboxcheck` covers the
grader's own machinery — the verdict rule, the fixture isolation, the
placeholder substitution, and that the denied policy grants exactly one
thing.

**Before trusting a null result, prove the instrument can produce a positive.**
That is the paragraph above stated as a rule rather than as one grader's good
habit, and it earns its own place because six separate measurements across four
lanes in a single day reported *nothing found* while in fact finding nothing
out.

The six do not look alike, and that is the point. There is no signature to
watch for — only the shape, which is that an instrument unable to fail reads
exactly like a tree with nothing wrong in it.

- A **mutation harness counted `--- FAIL:` lines** in output that was a compile
  error. The mutation it had just applied left a variable unused, `go test`
  printed `declared and not used` instead of running, and the harness scored it
  *zero failing subtests* — which is precisely what a surviving mutation looks
  like. That harness was measuring the right thing in the right place and still
  could not tell "nothing failed" from "nothing ran". It now counts build
  breakage as a column of its own, printed beside the failure count, and the
  count is not believed while that column is non-zero. The mutation, once it
  compiled, killed three subtests.
- An **audit reported `0 flagged`** having parsed nothing at all: the record's
  shape had been guessed wrong, so every row missed and the miss was the
  result.
- A **mutation "survived"** because the `sed` that was to introduce it matched
  nothing, so the tree under test was the unmutated one.
- A **British-spelling sweep came back clean** because its alternation is not
  alternation in this shell's `grep`.
- A **completion probe read "no difference"** because the heredoc fed the Tab
  faster than readline could see it, so neither side was ever asked.
- **Ten completion rows shared one directory**, so an earlier row's `mkdir`
  answered three later ones — a pass, for something those rows never tested.

The check is cheap and it is always the same shape: **make the thing you are
looking for, and confirm the instrument says so.** Break by hand the code the
mutation was meant to break; hand the auditor a row you know is bad; put one
`colour` in the tree; point the grader at a commit known to be wrong. An
instrument that has never once been seen to fire is not evidence, however many
times it has run and however carefully it was written.

Two rules elsewhere in this file are this one in particular clothes — the
`suite-guard` cross-check, which exists because *the broken form of a file
scanner is silence*, and the sandbox grader above, pointed at a commit known to
be broken before its green table is allowed to mean anything. What generalises
is that the rule applies with no less force to an instrument written ten
minutes ago as a shell function than to one with a `make` target and a test
package, and the improvised ones are where all six of these happened.

**And the silence can come from the shell, before your instrument runs at
all.** The six above are instruments that ran and could not fail. The seventh
shape is the one where nothing ran, and it is harder because there is no
result to distrust — an empty output file reads as *still working*.

The worked example cost thirty-six minutes and never reached a measurement.
A background job was to edit a test, run it, and print the result. Reduced to
its shape:

```sh
cd <worktree> && cat > scratch.go 2>/dev/null; python3 - <<'PY'
… write the file …
PY
go test -run Scratch -v ./driver | grep -E 'DEBUG|FAIL|ok'
```

`cat > scratch.go` has **nothing feeding it** — no heredoc, no pipe, no file
operand. It reads standard input, which in a spawned job is open and never
closed, so it waits forever; and because it is first in the list, the
`python3` that was to write the file and the `go test` that was to run it
never started. The job's output file stayed empty through poll after poll,
which is exactly what a slow build looks like.

What made it harder to spot is that `cat` is aliased in the interactive shell
these jobs run under and resolves to `bat -P`, so the blocked process does not
answer to the name in the script.

Three things follow, and the third is the general one:

- **A redirect is not an input.** `cat > f` with nothing on its left and
  nothing on its right is a wait, not a write, and every command after it in
  the list is dead. If a job that should take seconds has produced nothing,
  suspect this before suspecting the compiler.
- **Write files with `tee f >/dev/null <<'EOF'`, a `python3` heredoc, or the
  editor tool.** Those fail loudly where `cat` waits quietly. And beware any
  command the interactive environment may have rebound — `cat`, `ls`, `grep`
  and `find` are all commonly aliased, and an alias that is a convenience at a
  prompt is a different program inside a script.
- **"Still running" is a claim, and it is checkable in one command.** Look at
  what the job is blocked on rather than at how long it has been quiet:
  `pgrep -P <pid>` for its children, then `ps -o %cpu,etime,command` on what
  comes back. A build at 0% CPU is not a build. One such look would have ended
  this in the first minute, and a wait is the failure mode that gets more
  expensive the longer you go on trusting it.

**A control that proves nothing is worse than a missing control, because it is
counted.** The rule above is usually aimed at the instrument; it applies just
as hard to a test's own controls, and there it is harder to see — a green row
looks like coverage.

A regression test had three rows: one asserting a name is *not* created, and
two controls asserting that the neighboring spellings *do* create it. All
three passed. The fixture was missing the one option letter the rows needed, so
`typeset -n ref=var` was an invalid option in it, both controls printed nothing
at all, and "nothing" was what they were comparing against an expectation of
nothing. The row that mattered was real; the two rows vouching for it were
measuring silence, and the suite reported three passes.

So a control earns its place by being **seen to produce the positive it claims**
— run it verbosely once and read the value, or make it fail on purpose and watch
it fail. A control asserted only as an equality against a string you also chose
is the same shape as a mutation that never applied.

**And the filesystem can collapse two of your cases into one.** This is a
third shape again, and neither rule above reaches it: the instrument fired,
the input was right, and the *storage* silently made two distinct probes into
one.

macOS is case-insensitive by default. A sweep of `set`'s option letters wrote
each case to `lt/$L.sh` and ran it — and `P.sh` and `p.sh` are the same file
there. The `-P` row executed the script `-p` had just written, the two rows
agreed, and agreement is what a correct shell looks like. It was caught only
because the answer was `hpB` where `hBP` was expected; had the two letters
produced the same string, the row would have read clean forever.

So: **when a probe's cases differ only in letter case, they cannot differ only
by filename.** Put the case in the *contents* and give the files distinct
names (`upperP.sh`, `lowerp.sh`), or keep each case in its own directory. The
same applies to any pair of names a case-insensitive or Unicode-normalising
filesystem folds together — `a.sh` and `A.sh`, and a composed `é` against a
decomposed one.

**And the mirror of all of it: a figure that reads as a defect and is an
artifact of the instrument's own normalization.** Every shape above is a way for
*silence* to read as a result. This is worse, because a number looks like
evidence — it does not invite suspicion, it invites you to go and diagnose ten
lines that do not exist.

Five rows of bash's suite were reported as regressions, 31 differing lines
between them, stable across two runs in the pinned image. Twenty-nine of the 31
were the **name of the binary handed to `-bin`**. One commit, one image, nothing
changed but that:

    -bin …/bash                 strict 1/1    0 differing lines
    -bin …/deep/nested/bash     strict 1/1    0 differing lines
    -bin …/ourbash              strict 0/1   10 differing lines

Depth is irrelevant; the base name decides it. The comparison strips each
shell's full path and deliberately **not** its base name — replacing base names
would turn unrelated words into `<shell>` — so a line where a shell names
*itself* by base name is compared literally, and that is sound only while the
two base names are equal. Nothing in the report says which state it is in.

Two things to take from it. **Vary what the instrument itself consumes, not only
the thing under test.** Every check above varies the subject — the code, the
input, the fixture — and none of them would have found this, because the subject
was innocent: the harness was being fed a differently-named binary and answering
honestly about it. The question that found it is *what else does this tool read,
and what happens if I change that?*

**And a figure that contradicts another measurement is a reason to doubt the
setup before doubting the code.** The row read 0 on the host and 10 in the
image. That is either a real environment split or a broken invocation, and
establishing which is one command; diagnosing ten lines is an afternoon. The
contradiction is the cheapest evidence you will get, so spend it first.

`suite.CheckBaseNames` now refuses that run outright rather than warning — a
warning is what this already had, in the recorded note that *a binary named
`bash-base` is partly graded on a build artifact's name*, and it did not stop
the same fault arriving from the other direction.

**And the name is an input to the shell as well as to the comparison**, which
is the second half of the same lesson and took another eight months to find.
The suite's container copied the graded binary in as `/suiteours`; zsh reads
the **first letter of argv[0]** and enters that shell's emulation, so `s` meant
the entire zsh column of `make suite` ran under `emulate sh` while `/bin/zsh`
beside it ran as zsh (#4674). Every part of that harness was right — the image
pinned by digest, both shells on one copy of the files, one scorer — and the
column still graded a shell in one mode against a shell in another. The tell
was a file at `5/38` lines and status 1 where the same binary named `zsh`
agreed with the reference byte for byte.

**The path a binary lives at and the name it is invoked under are different
things, and a harness that renames is the one place they part.** That is what
makes this invisible: nobody reviewing a copy into a container is thinking
about argv[0]. `suite.CheckInvocationName` now refuses a name that answers any
of the front end's name-keyed questions — `driver.PosixNamed`,
`driver.EmulationNamed` — differently from the column's own, and it is asked in
`suite.Sweep` so that every route through the harness is covered by having been
written at all.

**The positive control that catches all three shapes is the same one: count
what actually ran.** A mutation battery should print how many tests executed
under its `-run` filter before it reports a single survivor — a filter that
matches nothing reports every mutation as surviving, and a test renamed out of
the filter's reach is indistinguishable from a test that passed. One line, and
it is the difference between a battery and a decoration.

`make bash-suite` fetches **bash's own `tests/`** and runs every file of it
through real bash and through `cmd/bash`, comparing output and status.
`make zsh-suite` does the same with **zsh's own `Test/`**. `internal/suite`
holds both, `internal/cmd/suitecheck` prints the report, and `make suite-panel`
lists the columns. They are report-only and never a gate: they live in
`.github/workflows/suites.yml`, which runs on every merge and nightly, never on
a pull request, and holds nothing that can turn a build red — `ci.yml` is the
gate and only the gate (#4428).

**The two columns are not the same shape, and the difference is the one thing
to hold on to about the zsh one.** A bash `.tests` file is a script: the shell
runs it and what it prints is the evidence. A zsh `.ztst` file is *data* that
zsh's own `ztst.zsh` adjudicates, so the shell under test runs the driver and
the file is the driver's argument — `Suite.Driver`, out of the suite's own
`Test/Makefile.in` — and the files reach for the shell by the build-tree path
`$ZTST_testdir/../Src/zsh`, which `Suite.ShellAt` puts there per run.

That adjudication is also the zsh column's trap, and `Suite.DriverVerdict`
exists for it. **A case neither shell can run scores `strict`**, because both
print the same refusal and the harness is comparing what they printed. Only
`Test/` is unpacked — the licensing line every fetched column here draws — so
the files that reach for the distribution's function library or a built module
fail identically on both sides and read as agreement. The column therefore
prints an `of those` line under `strict` counting how much of its own
agreement is two shells declining the same case. It is counted from the run
and never a curated list of file names, which would age silently.

It exists because the two corpora we have are both ours. `make conformance`
grades snippets this project wrote, so it proves that what we thought to ask
about is right; `make wild` sweeps the scripts installed on a machine, which
is real code but is not *about* the shell. A shell's own suite is thousands
of deliberate questions about that shell, written by the people who built it,
and every one of them was written without knowing this implementation exists.

**Nothing fetched is ever committed, and three separate things keep it out.**
bash's suite is GPLv3, this tree is Apache-2.0, and `NOTICE` says there is no
third-party code here — committing one would relicense the repository by
accident, which is a larger loss than any score is a gain. So it lands under
the gitignored build directory; it lands in a tree named for the distribution,
which is what `make wild` refuses to open (the carve-out that exempted this
repository's own working tree from that guard — and so exempted the one
directory a fetch writes to — was #1039); and only the suite is unpacked, so
the shell's own source streams past without reaching the disk at all.

**The report is counts and our own diagnostics, and nothing else.** A suite is
another project's expression and CLEANROOM.md's red list covers it; the
carve-out this stands on is a carve-out for *running* a suite, not for reading
one. So `suite.Result` has no path field and no text field — the rule is the
struct's shape rather than a habit — and a cause in the ranking is
`wild.Reason`'s wording, which is this lexer's own words with the position and
any word from the file removed. `make wild` refuses considerably less than
this and prints why: a path in a report is an invitation to go look.

**The reference this column grades against is not the one the panel ran.** The
job runs inside a digest-pinned `debian:sid-slim`, so its bash is linked against
**glibc** where the oracle panel's bash on a development Mac is linked against
BSD's. Where a behavior comes from the C library — regular expressions are the
worked example — the same release answers differently on the two, and a fix
measured against the host shell can be right locally and wrong here with nothing
local to say so. `docs/spec/oracle.md` has the measured splits and the one-line
container command; **measure the image when the thing being closed is a row of
this suite.**

**Never the shipped `.right` files.** The oracle is the reference shell on the
machine. Partly for measurement — the expected output was generated by a
different build of a different version and disagrees with the binary installed
here — and mostly because it is the most expression-like part of a suite. The
extraction excludes it outright, so that rule is a property of the tree rather
than a promise about the code.

**Three numbers, because each of them lies alone.** *Strict* — output and
status identical, once each shell's own path and the run's temp directory are
taken out — reads as catastrophe, because a suite file is hundreds of
assertions and one disagreement forfeits all of them. *Line agreement* reads
as triumph for the mirror-image reason, since most lines of most files are
text a shell echoed back; it is a **longest common subsequence** over the
longer side, not a positional comparison, because one extra line near the top
must not zero a file that agrees on everything after it.

**The third column is a *static read*, and it does not explain the other
two.** It used to say it did — "this parser reads a file whole before running
any of it, so a single refused construct forfeits a file" — and both halves
were false, which #2381 found after the sentence had been repeated into three
briefs. This shell **parses incrementally, exactly as bash does**: a file with
a syntax error on line 2 prints line 1 and exits 2, byte for byte with the
reference. So `suite.grade` runs a refused file anyway and scores it like any
other, and **a refusal forfeits nothing**. What the refusals cost is now a
**band** in the report — the refused files' own scored, strict and line
figures — measured on every run rather than asserted once.

What the column does measure is the *other* route: `-n`, a formatter, an
editor, reading a whole file in the dialect's defaults. That is a real
property with real consumers here (`cmd/shfmt`, `make wild`, `make fmt-wild`)
and it is simply not what the runtime numbers are made of. **A metric whose
prose misdescribes it is worse than no metric**, because everything built on
top inherits the error.

**The ranked list of refused constructs is the actionable output**, and what
makes it actionable is a split rather than a count. Two findings wore one row:
a construct *this parser* cannot read, which is a defect, and a construct *no
static read can reach*, which is not. The discriminator is the reference
shell's own `-n` over the same file, and only its verdict is taken — the
diagnostic would quote the file back. `shopt -s extglob` is the worked case:
the option is decided at run time, a static read has no run time, and bash
therefore **refuses its own suite's file at `-n` while running that same file
to completion at status 0**. No parser change moves such a file into the read
column, so ranking it beside a real gap sends somebody to close a gap nobody
can close.

**Before reaching for a shell-level probe, instrument the Go.** Every caution
in the rest of this section — a descriptor of its own, both sides traced, a body
that moves no state, the byte-for-byte reconstruction, the `set -x` caveat,
bytes rather than decoded characters — exists because a probe written in shell
**shares a universe with its subject**. It sets `$?`, it holds descriptors, it
writes lines, and on a file whose subject *is* descriptors or statuses or array
state that is not a detail. A hook compiled into this shell shares nothing: it
is not a command, it opens no descriptor the script can see, and it writes to a
file of its own.

The shape is small, and it goes in a scratch file you delete before committing:

    var dbg = func() *os.File {           // interp/zzdebug.go, never committed
        p := os.Getenv("SH_DEBUG_LOG")
        if p == "" {
            return nil
        }
        f, _ := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
        return f
    }()

    func note(r *Runner, what string, v any) {
        if dbg == nil {
            return
        }
        var pcs [24]uintptr
        n := runtime.Callers(2, pcs[:])
        // … frames into a "<- func <- func" string …
        fmt.Fprintf(dbg, "line=%d %s type=%T stack=%s\n", r.line, what, v, stack)
    }

Then call it from the handful of sites the question is about and run the file
**untraced**. What comes back is the script's line number, a Go dynamic type and
a call stack — and that triple is usually the whole answer: it named the stream
a background job was handed, at the two positions in `redir.tests` that
differed, under `background.func1`, on the first run (#4153).

**Its soundness is a property rather than a claim.** The traced run is
byte-identical to the untraced one, because the hook adds no command and writes
nowhere the script can read. Check it once — `diff` the two runs and expect
nothing — and then every conclusion drawn from the log stands without any of the
reconstruction arithmetic a shell-level trace needs.

**The hook must not call anything that can produce output, and the obvious
resolver is exactly where that hides.** Byte-identity is the property the whole
instrument rests on, and it is lost the moment the hook reaches a function that
can write. A read trace wanted the name a reference resolves to, and
`throughNamerefName` is the function for that everywhere else in the package —
but it *warns* about a reference cycle, and a warning goes to stderr, which is
one of the two streams the comparison is made of. `namerefWalk` answers the same
question and has no side effects.

That failure would have been near-invisible: the fabricated line lands in the
middle of a diff of two shells' output, on a run the author has just proved
sound by every other measure. So before calling anything from a hook, check what
it does on its unhappy path — a warning, a diagnostic, a lazily-built cache that
reports a refusal, an axis it might `ask`. Prefer the lowest-level accessor that
answers the question, and read its body rather than its name.

**And it satisfies the clean-room rules by construction.** A line number is a
position and a Go type name is this tree's own; neither is a byte of the file.
The same discipline as the structural read below, arrived at from the other
side: report structure, never content.

Three things it reaches that a shell probe cannot. **A stream's identity** — `%T`
distinguishes an `*os.File` from an `emptyReader` where `readlink /proc/self/fd/0`
can only show you the pipe `os/exec` built on the way out, which is the
consequence and not the cause. **A call stack**, which says *which construct*
asked, not merely where the cursor was. And **a site that runs no command at
all**, which a `DEBUG` trap cannot observe because there is no command for it to
fire on.

Reach for the shell-level locator when the question is genuinely about a
position in the file and nothing in this tree is on the path — and then read the
rest of this section, all of which was learned the expensive way.

**To narrow a differing line, locate it from our own shell rather than from the
output.** A suite file may not be read, so the usual route — recognize the
construct from the text either side of the line — runs out quickly: a dozen
spellings of a glob and half a dozen of a pattern operand can all come out
byte-identical, and then there is nothing left to guess with.

What does work is asking our own shell where it was. A `DEBUG` trap with
`set -T` prints the source file and line before every command, and `BASH_ENV`
carries the same trap into the `$THIS_SH` children a suite file starts for each
`.sub` — which a top-level trap cannot reach, since a trap is not inherited
across an exec.

**The marker needs a descriptor of its own**, and `>&2` is not it. A redirection
suite will steal it: `f &>> $file` takes 1 and 2 with it, so the markers land in
the file the test then prints back, and every position after that reads wrong.
That is not hypothetical — it produced a confident, wrong attribution before it
was noticed. Open one at the top and write there instead, and the file's own
redirections cannot reach it:

    exec 200>&2
    set -T
    trap 'printf "@%s:%s\n" "${BASH_SOURCE[0]}" "$LINENO" >&200' DEBUG

Run the file with both streams on one pipe and every line of output is preceded
by the location that produced it. Nothing of the file is read: the markers are
positions, and the output lines are ours.

**A body that reports state must not move state.** A `DEBUG` trap is commands,
and commands set things — so a marker that reports `PIPESTATUS`, `BASH_REMATCH`
or `$?` can overwrite the very thing the next line reads. That produced a whole
group of traced "differences" that the untraced run does not have (#4321 fixed
the one underneath it, where a trap body left its own pipeline's statuses where
the command's were).

The check is cheap and belongs before any conclusion drawn from a trace: **strip
the markers and the traced run must reconstruct the untraced one byte for byte.**
Not "the same line count" — a marker splices into a line that has no newline yet,
so the counts differ for a benign reason and a count check reports a lie either
way. Removing every `@…` line from the raw traced output and comparing with a
plain run is exact, and it catches both a perturbing body and a marker that
landed somewhere it should not have.

**Trace both shells and diff the traced streams, never one side alone.** A
differing line is found by a *multiset* comparison, so the lines it names are
not always the lines that differ — a line both runs print can be reported
against the side that prints it once more. Tracing our own run and reading the
marker above such a line attributes it to a position where the two runs agree.
With both sides traced, the markers make every output line addressable and an
ordinary `diff` shows exactly where the two shells part company, and on which
line of which file.

**A region under `set -x` will trace the marker's own command.** A suite file
that turns xtrace on to show what a construct did will print the marker's
`printf` as `++ printf '@…'`, so the reconstruction above fails there — and that
is the instrument working rather than lying, because it fails visibly and in
exactly the region where it is unsound. Discount those lines only after checking
that they are **added and not removed**, and identical on both sides; a line the
reconstruction is *missing* is a real perturbation and means something behaved
differently.

**A marker that reads a parameter can become the diagnostic.** `${BASH_SOURCE[0]}`
is a read, and a file running under `set -u` reports the *first* unbound one it
meets — so in a region with the option on, the trap's own read is reported and
the script's is not: a line reading `a[k]: unbound variable` came out as
`BASH_SOURCE[0]: unbound variable`, from a trace that otherwise looked sound.
Write every parameter in a marker with a default — `${BASH_SOURCE[0]-}`,
`${LINENO-}` — and nothing in the body can be the first unbound read.

This one is worse than the `set -x` case above and the difference is worth
naming: xtrace **adds** a line, so a count survives it and the reconstruction
flags it; this **replaces** one, so the line count is unchanged on both sides
and only the byte-for-byte comparison catches it. A trace that fabricates a
diagnostic and keeps the arithmetic straight is the failure mode to fear.

That is six caveats on this instrument, and the count is itself the argument for
reaching for the Go-side hook above first: every one of them is a way for a
shell-level trap to be part of the program it is measuring, and the hook is not
in the program at all.

**A skeleton must flatten bytes, not decoded characters.** The rule for
reporting the other side's output — letters to `a`/`A`, everything else kept —
is only safe over bytes. Decode first and an invalid byte becomes one
replacement character, so a four-byte value and a three-byte value render
identically and a real difference disappears. That is not hypothetical: a line
of `glob.tests` read as agreeing for three batches because both sides rendered
as `<A\xfffd\A>`, and reporting `${#v}` instead showed one side holding four
bytes and the other three.

So where the question is about bytes — a multibyte charset, a value carrying a
control character, anything the C locale will not decode — report **lengths**
rather than a rendering. `${#name}` is structure, costs nothing, and cannot
hide a byte.

Then ask **our parser** what is at that position, printing node kinds,
positions and field *lengths* only — never a value. `L54 SimpleCmd` with an
`Assign len(Name)=3`, four literal words and a `Redirect Op=<<<` says
`IFS=… read a b c <<< "$v"` without quoting a byte of it, which is enough to
reconstruct the case and measure it against the real shell. That pair —
locator, then structural read — is what broke rows the output alone could not.

**The image's locale set is part of the measurement, not part of the machine.**
A file here changes locale and then asks about multibyte matching, and a bare
container carries only C, POSIX and C.utf8 — so the *reference* answers
`setlocale: LC_ALL: cannot change locale` and every line after it in that file
diverges from a shell that took the name. Seven of `glob.tests`' sixteen
differing lines were that, measured 2026-09-23, and none of them is work
anybody can do. The job installs `locales-all`; without it a runner and a
laptop count the same tree differently, which is #4106's argument one apt
package over.

**The reference's *version* is part of the measurement too, and a patch level
is enough.** `glob.tests`' last two differing lines in the graded image are one
modeled axis — `TildeReadsACachedHome`, whether a written `~` follows a `HOME`
the script assigned — and the two bash 5.3 builds this repository grades
against disagree about it: the laptop's **5.3.20** keeps a cached copy, and the
image's **5.3.15** reads the variable, as bash 3.2, zsh, ksh93, dash, ash and
the standard all do. Measured 2026-09-23, every row of that axis's own table.
So a row can be at 0 on one instrument and open on the other with nothing
wrong in either, and the answer is a decision about which build is the
reference rather than work.

Which generalises the two-instrument rule, and this is the useful form of it:
**two instruments only count if their *references* differ, and if the platform
each reference runs on differs.** Two methods over one reference catch a
transport fault and nothing else — the same shape as `gh search` agreeing with
`gh issue list` about a label that does not exist, above. A grading container
and a laptop are a genuine pair because the reference binary and the libc under
it are both different; two containers off the same image are one instrument
counted twice, which is how a re-grade of this board came back with 17 for a
file that measures 2.

**The binary under test must be *named* `bash`, or `type.tests` scores a
difference that is only its filename.** The harness replaces each shell's full
path and deliberately **not** its base name — `internal/suite/score.go` argues
that, because a base name is an ordinary word in a shell's own tests and
replacing it would turn matching lines into differences. So a shell handed to
`-bin` as `our-bash` differs on every line where the suite prints the command
it found: `type -a`, a `hash` listing, `command -v`. `make bash-suite` builds
`$(BINDIR)/shells/bash` and never sees it; a hand-grader pointing `-bin` at a
build of their own does. #4144 was reopened at "1 differing line" for exactly
this, and measured **0** with the same binary copied to a path ending in
`/bash` — so check the name before reporting a count, and prefer copying the
build to `.../shells/bash` rather than grading it where `go build -o` left it.

**The suite's C helpers are built, or the whole thing scores zero for reasons
that have nothing to do with us.** Without `recho`, `zecho` and `printenv` the
calls fail under both shells and the two failures match, so the run reads as
*agreement on an error message*. They are compiled, never read.

**Three floors sit under the differing-line count, and the first two are
bounds in opposite directions.** The first is the reference quoting its **own
documentation** — help text, a usage block, a version, a license — which
matching would mean copying, so it is counted by asking the shell for its help
and testing membership. That one is a *lower* bound. The second is an
**order**: an associative array has no order a script can ask for, and the
reference lists its keys in its own hash table's order, which is in nothing but
the source `CLEANROOM.md`'s red list covers (#3304). That one is an *upper*
bound, because it is computed by canonicalising each side independently and a
per-side canonicalisation cannot tell an order nobody was asked for from an
order that is ours to get right.

The third is an **identity**, and it is the only one of the three that is
neither bound nor closable. A shell told to be interactive with no terminal
names the process group it could not hand the terminal to, by number; the
harness gives each suite file's shell a group of its own and every inner
`$THIS_SH -i` inherits it, so both shells name their own group, both are
right, and the two numbers differ because they are two processes (#4012).
Seven lines of `history.tests`, counted on every run rather than estimated.
It is the figure and not a bound, because it is anchored on the role — only a
line where both runs wrote that remark in the same place can be reached.

**None of the three is subtracted from anything** — the raw count stays what
the two runs did.

The route mattered, and measuring it is what turned the third one from a
suspected parity bug into a floor. bash writes **two** numbers there: the
group it is in, and `-1` where it already leads its own group. The `-1` was a
real disagreement and it is fixed; it is also on the route a shell started
into a group of its own takes, which is not the route the suite's inner shells
are on, so closing it removed a parity bug and did not remove one of the seven
lines. `docs/spec/invocation.md` has the measurement.

The same canonicalisation *is* applied where it is sound: to the reference
against its **own second run**. One shell disagreeing with itself about the
sequence of the same keys is not a fact about either shell, and until it was
discounted there `assoc.tests` reported *unstable* and scored nothing at all on
about half of all runs, over three lines out of some two hundred. It reaches
two shapes and nothing else — the `[key]="value"` pairs of one listed array on
one line, and the words of one expansion written a line each — and a rotation
**across** lines is deliberately left out rather than folded in under a name
that would make it look covered.

**A truncated file is reported and never scored, and who was truncated is the
finding.** Each file gets a generous per-file timeout and is killed by process
*group*, because a suite file backgrounds jobs that hold the output pipe open
and killing the shell at the top leaves the harness waiting on a grandchild
nobody named. A killed dialect binary is **a hang we published**; a killed
oracle is **a harness fault**, since the shell that wrote the file does not
hang on it. Rolling them into one number would turn a loaded laptop into a bug
report and hide a real hang inside it. A file the oracle does not produce
twice is *unstable* — a pid, a clock, a scheduling order — and is counted
rather than dropped, because "we cannot tell" deserves its own number.

**Per-dialect from the first commit**, and that is the point rather than an
aspiration: an instrument that could only ever grade bash would quietly bend
the substrate toward bash, which is what this project's premise forbids. The
columns that are not built are **rows with reasons**, printed on every run —
zsh's files are `.ztst`, a format its own driver interprets rather than one a
shell runs; the maintained ksh93 suite is ksh93u+m's while the only ksh93 on a
Mac is AT&T's 2012 build, so that run would measure the fork; dash ships no
suite of its own. A missing column that says nothing reads as a column that
passed.

Every reason it cannot run prints in full and exits 0 — no network, no C
compiler, no reference shell. An instrument that failed a build because a
download did not arrive would be switched off within the week, and one that
exited quietly would be worse, because zero files compared and zero
disagreements look identical in a log.

`make suite` is the same instrument over **our own** cases. The files live in
`share/suite/<tier>/*.tests`, committed and Apache-2.0, and every dialect
binary is graded over the tiers it claims at once against the shell it says it
is.

It exists because the fetched panel can never be more than one column. zsh's
suite is `.ztst`, ksh93's maintained suite is a different lineage from the
binary on a Mac, dash ships none, and there is no BusyBox ash here — **four of
five dialects can never get a column from somebody else's work**, and three of
those four blockers are about the provenance of the *files* rather than about
grading the dialect. Our own files have no format, license or lineage problem.

**The fifth blocker was a missing binary, and it is reached rather than
worked around.** `oracle.Container` hands back the *same* `ContainerReach`
the corpus runs ash through — the same repository, the same pinned digest,
the same runtime probe — so nothing about reaching BusyBox is written down
twice. What goes into the image is the whole sweep and not only the
reference: a suite file calls programs, so grading BusyBox-in-Alpine against
`cmd/ash`-on-macOS would score two operating systems as two shells. Both run
in there, on one copy of the files, graded by `suite.Sweep` cross-compiled
from this tree.

**The bash, zsh and dash columns are pinned the same way, and bash is the
reason the two halves of "contained" had to be told apart.** On a runner the
reference used to be whatever `apt` had — bash 5.2.21 against the 5.3 the cases
were measured against, zsh 5.9 against 5.9.2, a patched dash against an
unpatched one — so the report printed a `WRONG BUILD` banner over each figure
and #2291's per-column bar could not be met there by any amount of correct
work. All three now run inside digest-pinned images at the build their cases
name, so the numbers are the same on a runner as on a laptop (#3480). ksh93 is
deliberately **not** pinned this way and stays report-only: no distribution
packages AT&T's 2012 build, and grading `cmd/ksh` against ksh93u+m would
measure the fork.

**Two of the three references had to be built.** bash was off the shelf.
Nothing public reports `zsh 5.9.2`, and 5.9 is not a substitute — it answers
two of that column's own files differently — and nothing public is an
unpatched dash, whose patch is the whole of that column's gap on a runner. So
`ghcr.io/blairham/sh/zsh` and `ghcr.io/blairham/sh/dash` were built once and
published, and `internal/suite/own.go` pins each by digest. Their recipes are
no longer in the tree: the pinned digests are what the columns grade against,
and must not be deleted from the package.

**`make suite` can be scoped to a column.** `ARGS='-column zsh,dash'` runs only
those, which is what a change to how one column reaches its reference actually
needs; the cross-check, the only-here checks and the cell roll-up are left out
of a scoped run and the report says so, because each is a claim over every
column. A `-column` naming nothing is an error rather than an empty sweep.

The digest is the pin, never the tag: `bash:5.3` moved twice in the two days
this column was argued about — 5.3.15 to 5.3.20 to a new index digest at the
same 5.3.20 — and a column pinned to a tag would report a shell that changed
with nothing able to tell that from a shell that behaved differently. An
*index* digest, so one pin covers the amd64 runner and an arm64 laptop.

**Grading and cross-checking are two different questions, and containing a
column must not silently answer the second one.** The grading figure wants a
pinned reference; `suite.CrossCheck` and `suite.OnlyHere` want every reference
on **one machine**, since a reference in an image would score a libc
diagnostic as a disagreement between two shells. Containing a column used to
take it out of both, which would have cost `core/` a reference, `ext/` a
reference and the 21 files under `bash/` their only-here check — an absolute
grading figure bought with a weaker tier claim. So a contained column lends
the binary on this machine to the cross-check when it has one, and
`suite.CrossHere` is what says it does. It is a statement on the column rather
than a search, because a found path is not a reference: ash's lookup list ends
at `/bin/busybox`, which is on every Linux host and is a multi-call binary
rather than a shell when run by that path. ash therefore lends nothing, and
the report prints which columns are in the cross-check and which are not — a
cross-check listing four shells where five columns ran, with nothing
explaining the difference, reads as a shell that agreed.

With no container runtime a contained column prints `ash — no container
runtime here (docker is not on PATH)` under *columns not run* and the target
still exits 0. That is the same rule the unbuilt fetched columns follow: a
column that is not run is printed rather than dropped.

**It is not a second grader.** A native column is a `suite.Suite` with `Ours`
set and its files on disk instead of in an archive; `suite.Sweep` grades it
with the same `grade`, the same `normalize`, the same `repeats` and the same
`agreement` the bash column is graded with, and nothing in `-own` mode
computes a score of its own. A second scorer that drifted from the first is a
failure this repository has made more than once.

**The no-path rule is scoped, not dropped.** `suite.Result` still has nowhere
to put a file name — that stays exactly as it is, because a path to another
project's file is an invitation to go look. The name lives on `NamedResult`,
and `Suite.attribute` is the only thing that fills one in: it returns the
empty string for every fetched column and the file's name for ours.
`TestAFetchedColumnCannotNameAFile` is the guard, so the difference is built
rather than remembered. Ours are meant to be opened, and a report that would
not say which of our own cases failed is not a work list.

**No expected output is checked in.** The reference shell on the machine is
the expectation, exactly as it is for the corpus: a `.right` file of ours
would let us record our own bug as correct, which is the one failure the
oracle exists to prevent. That constrains a case to being deterministic, and
`repeats()` refuses a file the reference will not reproduce twice.

**The cross-check is the half no fetched suite can have.** Grading our binary
against one reference proves that dialect right; running `core/` through the
reference shells *alone* and asking whether they all wrote the same bytes
proves the construct **common** — which is the claim
`docs/spec/shell-matrix.md` makes in prose and nothing measured until now. A
file they split on does not belong in `core/`, and the instrument names it.

**A run that never started is not a shell that disagreed.** Every run gets a
directory of its own to ruin and the file is run from inside it, so a relative
path to the binary under test used to resolve against *that* directory,
nothing started, and each column printed `0/10 strict` for four dialects.
`suite.Shell` resolves the path once, absolute, where the person who typed it
is; `Result.OracleFailed` and `Result.DialectFailed` keep a failed start out
of the score and print it as `NOT MEASURED`, beside the hung pair and distinct
from it — a hang is something a shell did, a failure to start is something the
harness did before a shell was reached.

**A tier is a claim, and an empty one would report a column that agreed.**
`core/` is what a script may assume in any of these shells; `ext/` is the
ksh-family constructs `docs/spec/shell-matrix.md` adopted when it measured
dash as the sole holdout on 13 of 21 rows — arrays, `[[ ]]`, `$'…'`, `+=`,
substrings, pattern substitution, C-style `for`, `function`, `select`,
herestrings and process substitution. **dash and ash do not run `ext/`, and
that absence is the measurement rather than an exemption**: they are the
shells the boundary was drawn around. The per-dialect directories are not
written, so `Tiers` and every column's `Dirs` do not name them — they arrive
with cases in them rather than as placeholders, and `Suite.Missing` makes a
column unable to claim a directory that is not there.

**A case earns its tier by being measured into it.** Every `ext/` case was run
under bash 5.3, zsh 5.9 and ksh93 before it was kept, and eight spellings that
split are named in the files as absences with the measurement beside them —
`empty=()`, an unquoted `$list` in an array literal, `${v:(-3)}`, a bare name
inside a substring offset, `$'\d'`, `&` in a substitution's replacement, a
parenthesized `function` body, and a `select` loop with no `break`. An
omission nobody wrote down is indistinguishable from one nobody thought of.

Measured 2026-09-13: bash, zsh and ksh93 each 21/21 parsed and 21/21 strict
over `core/` and `ext/`; dash 10/10 and 10/10 over `core/`; ash 10/10 and
10/10. The cross-checks are `core/` 10/10 across four references and `ext/`
11/11 across three. **The ash column found a real divergence on its first
run** — BusyBox evaluates the right operand of a short-circuited `&&` or `||`
in arithmetic and the other five shells do not — and the column is 10/10
because that divergence was measured into a semantics axis rather than papered
over (#2605). What the corpus had all along was the row; what it did not have
was anything that said it out loud, since the dialect conformance number is
report-only by design.

`make suite-cells` prints #2291's second leg as a derivation: the
`(column, area)` space, what is closed, and the cells closed by **measurement
rather than by a file**. `internal/suite/areas.go` holds the area table and
`internal/suite/cells.go` the roll-up and the ledger.

It exists because leg 2's first number could not be re-derived. "120 of 230
cells" was quoted for the whole campaign and 230 reconstructs from none of the
three readings anyone proposed, because the area set lived on the board as
issues #2300–#2324 and the column set lived in `suite.Ours` — so no instrument
could compute the denominator and nobody could say what a cell had been
(#3481). The areas are in the tree now, checked against the files rather than
asserted.

**The cell space was chosen by a measurement, and the measurement is
committed.** Three readings were on the table; the one two comments recommended
— a cell is closed where the dialect merely *runs a file* for that area —
turned out to be **125 of 125 already**. `core/` alone carries a file for 24 of
the 25 areas and the twenty-fifth, arrays, has one in every dialect tier. A
ledger over a count with nothing open holds nothing and a staleness test over
an empty ledger checks nothing, so that reading would have produced a mechanism
that could not fail. `suite.TestOptionBIsSaturated` re-derives it on every run,
so the choice can be re-argued if it ever stops being true.

So a cell is closed only where the column is **gated** — its reference pinned
inside a digest-pinned image, so the figure is the same on a runner as on a
laptop (#3480). Today that is **100 of 125 closed and 0 open**: bash, zsh, dash
and ash gated, and ksh93's 25 **closed by measurement** — no distribution
packages AT&T's 2012 build and grading `cmd/ksh` against ksh93u+m measures the
fork, so those cells are not waiting on work anybody can do. An empty open
count is the state to hold rather than a finish: a column added tomorrow opens
25 of them.

**The ledger is the deliverable and the staleness test is what makes it one.**
It is kept on `coverage.UnreachableByConstruction`'s terms: an entry is not a
forgiveness, it carries the issue holding the evidence and the measurement
itself, and it is checked against the columns on every run. Four ways it can
stop being true — the column is gone, the area is gone, the column **has since
been gated**, or the entry carries no measurement — and the third is the one
the mechanism is for, since the day a column becomes gatable is exactly the day
nobody is reading the reason it was not. `TestTheLedgerIsCheckedAgainstTheColumns`
mutates each of the four on and requires the check to say so, with a control
row proving the committed ledger stays quiet under the same function.

**An ungated column now says so, with the measurement.** A gated column prints
the image it was reached through; before this an ungated one printed nothing,
so the two differed in the report only by a line the gated one had and a figure
graded against whatever build the machine happened to have read exactly like
one graded against a pin. `suite.Suite.Ungated` carries what was measured when
somebody asked why, `UngatedReason` falls back to the ledger entry where one
covers the column — one sentence, one place, so ksh93's cannot drift into two —
and `TestAnUngatedColumnSaysWhy` makes the two states exclusive and both
stated. ksh93 is the only column left on the second side of it, and its
sentence comes from the ledger rather than from the column. The zsh and dash
columns carried #3480's measurements there until the images those measurements
called for were built — which is the mechanism working as intended: both were
kept **open** rather than ledgered precisely because building and publishing
those images was work somebody could do, and somebody did it.

A second, smaller ledger holds the two files no area claims, and they are the
finding rather than the leftovers: `boundary.tests` is about a **tier
boundary** and `inherited.tests` about an **axis set**, which are not areas and
should not make the area list grow a row. A cell space that cannot see two of
the files somebody wrote is worth printing rather than rounding off.

The target starts no shell and reads no reference, so it answers in a second on
a machine with neither. `make suite` prints the same roll-up under its own
numbers. Neither is a gate on the counts — those are meant to move — but a
stale ledger entry exits nonzero, and the staleness test runs in `make check`.

`make suite-guard` fails when **our own suite** has lost a file, or shortened
one. It runs in `make check` and in the same required
`Corpus and suite guards` job, against the same merge base.

It exists because the thing it guards against already happened. #2356 landed
`share/suite` — 862 lines, ten files, four native dialect columns — and #2363,
a pull request about alias options and `-sc`, deleted every line of it: zero
lines added under `share/suite`, 862 removed, the `suite` target and this
file's section on it gone too, and nothing in the deleted text about aliases
or `-sc`. Nothing failed. `make check` was green and every test passed. It was
found days later by somebody asking why `make suite` was not a target (#2600).
The corpus survived the same day intact, and the reason is that the corpus had
a guard.

**A file is the case.** The corpus is a set of named cases, so its guard
differences IDs; a suite file has no names in it and the unit the instrument
scores is the file — the report says 10/10 strict over ten files. So rule one
is a set difference over paths.

**Rule two is a count, and it is a count because there is nothing to
difference.** The mechanism both guards are built for is a merge resolving a
file by taking one side, and taking one side *of a suite file* leaves the path
in place while reverting the contents. So a file may not hold fewer runnable
lines — neither blank nor comment — than it held at the base. `corpus-guard`'s
own documentation argues against counts and the argument holds, but the move
that defeats a total is not available here: the floor is per file and against
that file's own base, so five lines added to `quoting.tests` cannot conceal
four reverted out of `redirect.tests`. Within a single file it is genuinely
weaker than a set would be, and there is no set; that is a limit of the data.

**The cross-check is what keeps it from passing on the day it matters.** The
broken form of a file scanner is silence, and silence reads as "nothing was
lost". So the walk of `share/suite` is checked against the files the compiled
instrument would actually run — `suite.Tiers` and each column's `Dirs`,
through `suite.Files` — and a disagreement, or an instrument running no files
at all, is an error rather than a pass.

Mutation-proven, three ways, against the commit the suite landed on: deleting
one file reports that file; deleting the directory — the actual regression —
reports the tier the columns claim and the tree does not have; truncating
`quoting.tests` to half its length with its path intact reports 33 runnable
lines becoming 16. The unmutated tree passes.

`make corpus-guard` fails when the corpus has *lost* a case. It runs in
`make check` and in the required `Corpus and suite guards` job,
comparing the case IDs in the tree against the case IDs at the merge
base with `main`.

It exists because the corpus is a **set** written down as a Go slice
literal, and git merges it as text. A merge or a rebase can resolve
`case.go` by taking one side, and the campaign convention — keep *both*
sides — is a convention rather than a check. One `gh pr update-branch` took
the corpus from 1088 to 1084 IDs with a clean auto-merge and no conflict,
and only a hand count noticed. A dropped case is lost coverage that reads
as a passing build: nothing fails, the conformance total shifts by a few,
and that is indistinguishable from the ordinary movement.

Two choices in it are worth knowing. It compares **sets and not a count**,
because a branch that adds two cases while merging two away leaves the
count alone and one that adds five while losing four makes it rise. And the
baseline is **git history rather than a committed file**, because a
committed list is another text file in the same tree, merged by the same
merge that drops the case — a baseline the guarded event can edit is not a
baseline. History also needs no maintenance, so it cannot go stale. No case
ID has ever left `main` in the whole history of the file; retiring one on
purpose means naming it in `corpusguard.Retired`, which is reviewable and
fails safe if it is itself lost.

`make oracle-check` asks two questions, and they are enforced in different
places because only one of them has the same answer on every machine.

**Do the committed files agree with each other?** The corpus in `case.go`,
the golden record and `docs/spec/measurements.md` are three views of one
thing, and the document is a *pure function* of the other two — so
re-rendering it and comparing every byte asks the question completely.
That needs no shells and cannot differ by machine, so it **blocks**: it is
`TestTheCommittedRecordAndDocumentAgree` in `internal/oracle`, which runs
in `make check` and in the required `Build and test` job.

With exactly one exception, found by this check passing on macOS and
failing on a Linux runner for a byte-identical tree: the *word* beside a
signal number comes from `syscall.Signal.String()`, which is the reader's
kernel, while the number is the recording machine's. Signal 30 is SIGUSR1
on macOS and SIGPWR on Linux, so the same measurement is spelled two ways.
The word is computed from the number and carries no fact the number does
not, so the comparison drops it from *both* sides — the document keeps its
words for a reader, and the check stops treating them as evidence.

It exists because `oracle-check` compared *behavior* and a `Why` is prose.
Editing one after `make oracle` had run left `measurements.md` carrying a
sentence its own source no longer held, and nothing failed — twice in one
day, caught by eye both times. A wrong explanation attached to a correct
measurement is worse than a wrong number, because the numbers are checked
and the prose was not. The same comparison catches a case added, removed
or renamed without regenerating, and a change to the renderer shipped
without one.

**Does the panel still behave as recorded?** This one is **report-only in
CI**, and the reason is measured rather than assumed: on `ubuntu-latest`,
against a record made on macOS, **380 of 1122 cases differ** and bash 3.2
cannot be installed at all. A blocking job would fail every build. `make
check` is the gate locally, where the panel is the one that produced the
record.

So a stale record fails for its author on the half that can be pinned, and
the half that cannot is still reported — with a per-shell tally, because
four hundred lines of drift is not a report anyone reads and the shape is
the part worth seeing: concentrated in one column is a shell that moved,
spread evenly is a record that did.

**When our answer disagrees with bash 5.3, check bash 3.2 before assuming we
invented it.** Twice in one session a reading of ours that looked like a plain
defect turned out to be what 3.2 does, with 5.3 having changed: a bracket
written across a separator being a pattern, and a trap body leaving its own
pipeline statuses behind. Both times the corpus row is what caught it, because a
`Why` naming only 5.3 is a column short — and both times the fact is worth
keeping, since "a reading bash changed" and "a reading we got wrong" are
different entries in the record even when the fix is identical.

## Never work on `main`

Every change starts with a sibling worktree, including a one-line fix:

    git worktree add ../sh-<topic> -b <topic> origin/main

The main checkout stays on `main` and stays clean, so it is always there to
compare against, to check whether something reproduces without your change,
and to branch the next piece of work from. Two changes in flight never
share a working tree.

**Name it for the topic, not for the issue number.** Several agents work the
same board, so an issue number is the one part of a name that is *likely* to be
shared — and a near-miss is worse than a match: `sh-fd0-4153x` beside another
lane's `sh-fd0-4153` reads as a stray copy of somebody else's tree rather than
as a tree of its own, and the ownership rule then has to be applied by hand
against a name that invites the wrong guess. `../sh-<what-you-are-changing>` is
unambiguous, and a collision on it is a genuine duplicate-work signal worth
stopping for.

This is not a preference about tidiness. Working directly on `main` is how
a local commit ends up rewritten to recover from a mistake, and how a
half-finished experiment ends up in the same tree as the fix you meant to
send. Keep the worktree until the merge lands, and remove it then — see
*Done means merged, closed, and the worktree gone* below.

## Done means merged, closed, and the worktree gone

A task is finished when all four of these hold, and not before:

1. the pull request is **squash-merged**,
2. every **issue it resolves is closed**,
3. the **worktree is removed** and its local branch deleted, and
4. **nothing it started is still running**.

Opening the pull request is not the finish line, and neither is a green
check. Do not move on to the next issue while CI runs on this one: a task
that stops at PR-open leaves a branch nobody owns, an issue that still
counts against the board, and a sibling directory indistinguishable from
live work in an editor's repository list.

Both halves of that cost are specific here. **The release bar is counted
from labels on open issues**, so an unclosed issue is not a paperwork slip
— it is a release still blocked. And `main` moves several times an hour on
this board, so an unmerged branch is not "nearly done": it decays into a
rebase somebody else has to do.

The last steps of every task, in this order:

    gh pr create --title 'fix(<scope>): …'  # see *Pull request titles*; `Closes #NNNN` in the *body*
    gh pr merge --squash --delete-branch --auto
    gh pr view   --json state,mergedAt      # MERGED
    gh issue view <n> --json state          # CLOSED
    git fetch -q origin && git show origin/main:<file> | grep <the change>
    git worktree remove ../sh-<topic>
    git branch -D <topic>

**Verify rather than assume — running a command is not the same as it
having worked**, and every step above has a failure that reports success:

- `--auto` *queues* a merge, and a red required check holds that queue
  indefinitely; `Lint` is a whole-tree run, so somebody else's finding can
  be what is holding yours.
- A squash strands any commit pushed after auto-merge fired, which is why
  the `git show origin/main` line is in the list and not optional. Check
  the artifact, not the report about it.
- `Closes #NNNN, #MMMM` closes only the first, and a keyword in the commit
  message is not a keyword in the body. Read the issue's state; do not
  infer it from the pull request's.
- `git branch -d` refuses after a squash merge, because the commits look
  unmerged by ancestry even when the tree is identical to `main`. `-D` is
  the one you want — and `git diff main <branch>` is *not* the check, since
  it is empty only while `main` has not moved. `gh pr list --state merged
  --json headRefName` is the reliable answer.

**The fourth condition is not boilerplate.** It was added because the first
three were being met while the machine was being eaten: three probe shells
left pinned at ~97% CPU each, one orphaned onto `launchd`, having burned
176 minutes of CPU between them — left behind by a measurement of what real
zsh does with a loop that has an empty condition *and* an empty body. Real
zsh spins at 100% on that shape, so the probes worked exactly as designed
and nobody killed them. Before reporting, check for background shells, for
anything that loops by design (a probe of a non-terminating construct is
the sharpest case), for containers left from an `ash` measurement, and for
any process you backgrounded and stopped watching. `pgrep -f` on what you
started is the whole of it. Never kill a login shell or another session's
live run.

**Remove only the worktree you created.** A collision on `git worktree add`
is a stop-and-report signal, not an invitation to work in the tree you
found — and `worktree remove` refusing a dirty tree is the safety
mechanism, not an obstacle to `--force`.

## Every commit must be signed, and check before you push

`main` requires signatures. An unsigned commit does not fail loudly: the
pull request shows **every check green** and simply refuses to merge, with
`mergeStateStatus: BLOCKED` and nothing on the page saying why. That has
cost real time twice — once to a commit that signed *badly*, once to four
that did not sign at all.

Before pushing:

    git log --format='%h %G? %s' origin/main..HEAD

`G` or `U` is fine; `U` means a good signature that is untrusted in the
local keyring, which is normal here. `N` is unsigned and `B` is bad, and
either one blocks the merge.

To fix it, re-sign in place and force-push the *branch*:

    git rebase --exec 'git commit --amend --no-edit -S' <last-good-sha>
    git diff <old-head> HEAD          # must be empty — content is unchanged
    git push --force-with-lease

Check the tree diff is empty before pushing and that GitHub agrees after:

    gh api repos/blairham/sh/commits/<sha> -q '.commit.verification'

This is the one case where a force-push is the right answer. It is only
ever a feature branch, never `main`.

## Testing

Compatibility is proven by **differential testing against real shell
binaries**, never by importing another project's suite. A case is a
snippet plus the observed output and exit status of a real shell. The
snippet is ours; the output is a fact.

Third-party suites that must be run (bash's own `tests/`, GPLv3) are
fetched at test time and never committed. `make bash-suite` is the one
thing that does it — see the instrument above for the three separate
mechanisms keeping the fetch out of a commit, and for what a report over
somebody else's files may and may not say.
