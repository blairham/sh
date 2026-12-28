// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/blairham/sh/syntax"
)

// The step of a redirection list that opens a file: every operator that is
// not a seek, a body or a duplication. Like the steps in redirsteps.go it
// says whether the list stops there (#7907).

// redirOpen is an open as the list has read it, and then as it is made. The
// loop fills the first group; open settles the second before the names are
// walked, and a name can move fd and flags for the names after it.
type redirOpen struct {
	// fd is the descriptor written, or -1 for both streams; fdVar is the
	// `{name}` that picks one instead.
	fd    int
	fdVar string
	// names is what the target came to, and name the same words joined.
	names []string
	name  string
	// truncateAtEnd is `<>;`, and numbered a csh `N>&word` on a descriptor
	// of its own. See applyRedirList.
	truncateAtEnd, numbered bool

	flags       int
	persists    bool
	bothStreams bool
}

// open makes an open redirection with operator op. A non-nil error is the
// list's own, for an operator nothing here makes.
func (l *redirList) open(ctx context.Context, rd *syntax.Redirect, op syntax.Kind, o redirOpen) (stop bool, err error) {
	r := l.r
	o.flags, o.fd, stop, err = l.openFlags(rd, op, o.fd, o.numbered)
	if stop || err != nil {
		return stop, err
	}
	if rd.N == nil && o.flags == os.O_RDONLY {
		o.fd = 0
	}
	if rd.N == nil && op == syntax.TokLessGreat {
		// Standard input, as a plain `<` is, in the standard and in six of
		// the seven columns; standard output in ksh93u+, for every command
		// alike and for `exec`. Asked here and only here, where no number was
		// written: `0<>f` and `3<>f` are what they say everywhere. See
		// Semantics.BareReadWriteRedirectionIsStandardOutput.
		o.fd = 0
		if r.ask(r.sem().BareReadWriteRedirectionIsStandardOutput,
			"a `<>` with no descriptor number opening standard output") {
			o.fd = 1
		}
		if r.unspecified {
			r.redirErr = true
			return true, nil
		}
	}
	if o.fdVar == "" && (o.fd == 1 || o.fd == -1) {
		// Standard output, alone or with standard error. See bodyOutput.
		// Before the save, which is taken with the output already on its
		// number: `echo $(true >/dev/null; exec {v}</dev/null; echo $v)` is 12
		// in ksh93u+, the save's 12 given back after.
		r.needsBodyOutput()
	}
	if o.fdVar == "" && l.holds != nil {
		l.holds.saveForAnOpen(o.fd, o.name)
		// A join of the stream's targets or sources, where the open goes one
		// way: `<>` is left alone as the join leaves it, and `&>` joins its
		// two streams inside saveBothForAnOpen.
		switch {
		case o.fd < 0:
		case o.flags == os.O_RDONLY:
			l.holds.join(o.fd, true)
		case o.flags&os.O_RDWR == 0:
			l.holds.join(o.fd, false)
		}
	}
	// Whether a descriptor the shell picks outlives the command is the axis
	// ksh93 answers alone, and it is asked once for the redirection rather
	// than once per name: it is a question about the operator.
	if o.fdVar != "" && l.fdVarMayOpen(&o) {
		return true, nil
	}

	// One redirection per name, which is one name in every shell but the one
	// that fans a target out — see redirectTarget, which is where the several
	// come from and where the two axes that allow them are asked. The
	// descriptor is the same number for all of them, so the fan-out and
	// fan-in below join them exactly as two redirections written out would
	// be joined; `{name}` is the exception and takes a fresh number per name,
	// leaving the variable holding the last, which is measured. The
	// both-streams operators, which a `{name}` reaches in one dialect only —
	// the others read `{v}&>` as a word, and refuse `{v}>&word` before
	// anything is opened.
	o.bothStreams = o.fd == -1
	for _, name := range o.names {
		if l.openOne(ctx, rd, op, &o, name) {
			return true, nil
		}
	}
	return false, nil
}

// openFlags is what op opens a file with, and the descriptor it lands on as
// far as the operator decides it: both streams for the `&>` family unless
// numbered.
func (l *redirList) openFlags(
	rd *syntax.Redirect, op syntax.Kind, fd int, numbered bool,
) (flags, fdOut int, stop bool, err error) {
	r := l.r
	switch op {
	case syntax.TokGreat, syntax.TokClobber, syntax.TokClobberBang:
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if r.noclobber && op == syntax.TokGreat {
			// Under `set -C` a plain `>` refuses to truncate a file that
			// already exists. `>|` is the documented override, and is the one
			// operator on this list that means the same thing in every shell
			// measured; `>!` is that same override in its other spelling
			// rather than a second operator, and which spellings exist was
			// settled by the grammar flag long before the token arrived here.
			flags |= os.O_EXCL
		}
	case syntax.TokDGreat, syntax.TokDGreatClobber, syntax.TokDGreatBang:
		flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		if op == syntax.TokDGreat {
			// One dialect puts noclobber on `>>` as well: appending to a name
			// that is not there is a refusal rather than a new file. Dropping
			// O_CREATE is the whole of it — the open then fails with ENOENT
			// and the ordinary cannot-create wording says what happened, which
			// is what that dialect prints. `>>|` and `>>!` are the override,
			// and keep the flag.
			blocks, unanswered := r.noclobberBlocksAppend()
			if unanswered {
				r.redirErr = true
				return 0, fd, true, nil
			}
			if blocks {
				flags &^= os.O_CREATE
			}
		}
	case syntax.TokGreatSemi:
		// The command writes into a file of its own, so this is an ordinary
		// create-and-truncate — of the temporary, not of the target, which is
		// not opened at all. `set -C` is measured not to reach it: `set -C;
		// echo x >; f` over an existing `f` replaces it in ksh93, which
		// follows from the target never being truncated.
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	case syntax.TokLess:
		flags = os.O_RDONLY
	case syntax.TokLessGreat:
		// `<>` opens for reading and writing, creating the file and never
		// truncating it — `exec 3<> state` keeps what the file held.
		// Unanimous and POSIX. Which descriptor it is with no number in front
		// is not: see open.
		flags = os.O_RDWR | os.O_CREATE
	case syntax.TokAmpGreat, syntax.TokAmpGreatClobber, syntax.TokAmpGreatBang,
		syntax.TokAmpDGreat, syntax.TokAmpDGreatClobber, syntax.TokAmpDGreatBang,
		syntax.TokDGreatAmp, syntax.TokGreatAmpClobber, syntax.TokGreatAmpBang,
		syntax.TokDGreatAmpClobber, syntax.TokDGreatAmpBang:
		// Both streams to one file, and the override marker reaches these two
		// operators as well in the one dialect that has it: `&>|`, `&>!`,
		// `&>>|` and `&>>!` are the same exemption `>|` is.
		//
		// The five spelled with the ampersand last land here too and not
		// beside here, because they are the same operators: `>>&` is `&>>`
		// and `>&|` is `&>|`, measured row for row over both streams, a
		// numeric target, a `-` target, `set -C` either way and an append onto
		// seeded contents. A second case would be a second copy of this one
		// to keep in step. See syntax.Dialect.ReversedAmpersandRedirect.
		appending := op == syntax.TokAmpDGreat ||
			op == syntax.TokAmpDGreatClobber || op == syntax.TokAmpDGreatBang ||
			op == syntax.TokDGreatAmp ||
			op == syntax.TokDGreatAmpClobber || op == syntax.TokDGreatAmpBang
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		switch {
		case appending:
			flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
			if op == syntax.TokAmpDGreat || op == syntax.TokDGreatAmp {
				// The same axis: `&>>` is an append, and the dialect that puts
				// noclobber on `>>` puts it here too.
				blocks, unanswered := r.noclobberBlocksAppend()
				if unanswered {
					r.redirErr = true
					return 0, fd, true, nil
				}
				if blocks {
					flags &^= os.O_CREATE
				}
			}
		case op == syntax.TokAmpGreat && r.noclobber:
			// `set -C` refuses this truncation exactly as it refuses a plain
			// `>`, and unanimously: `set -C; : > f; echo hi &> f` is a refusal
			// in all six of the panel, each in its own words. The override is
			// spelled after the whole operator rather than inside it — `>|&`
			// is a syntax error in all six, which is what the corpus first
			// recorded and then over-generalized — but `&>|` and `&>!` are
			// not, so the exemption is a token of its own and lands on the
			// cases beside this one.
			flags |= os.O_EXCL
		}
		if !numbered {
			fd = -1
		}
	default:
		return 0, fd, false, fmt.Errorf("not implemented yet: the %s redirection", rd.Op)
	}
	return flags, fd, false, nil
}

// fdVarMayOpen asks what a `{name}` asks before any file is opened for it,
// and settles whether the number it picks outlives the command. It says
// whether the list stops.
func (l *redirList) fdVarMayOpen(o *redirOpen) (stop bool) {
	r := l.r
	// A frozen name, in the dialects that look at it before the open and
	// before `set -C` looks at it. The read's target is named to it as it is
	// to the store below. See Runner.fdVarFrozenRefusedFirst.
	readTarget := ""
	if o.flags&os.O_WRONLY == 0 && len(o.names) > 0 {
		readTarget = o.names[0]
	}
	if r.fdVarFrozenRefusedFirst(o.fdVar, readTarget) {
		r.redirErr = true
		return true
	}
	// `set -C` protects the *name* in one shell, and it is checked here —
	// before any file is opened — because the reference creates nothing when
	// it refuses. See Runner.fdVarWouldBeClobbered.
	if held, would := r.fdVarWouldBeClobbered(o.fdVar); would &&
		r.ask(r.sem().NoclobberProtectsAnFdVariable,
			"a noclobber shell refusing to overwrite a name holding an open descriptor") {
		if w := r.diag().FdVariableWouldBeClobbered; w != "" {
			r.diagf("%s\n", fmt.Sprintf(w, o.fdVar, held))
		}
		r.status = 1
		r.redirErr = true
		return true
	}
	// The session's own switch can only take the descriptor back sooner,
	// never keep it longer — see Runner.FdVariableDescriptorOutlivesTheCommand.
	o.persists = r.fdVarOutlivesItsCommand()
	if r.unspecified {
		r.redirErr = true
		return true
	}
	return false
}

// openOne opens one name of an open redirection's target and puts the file
// where the redirection says. A name that names the command's own standard
// input opens nothing and is not a stop.
func (l *redirList) openOne(
	ctx context.Context, rd *syntax.Redirect, op syntax.Kind, o *redirOpen, name string,
) (stop bool) {
	r := l.r
	if o.fdVar != "" {
		l.pickTheNamesNumber(o, name)
	}
	// A name that is not there is not a relative one. Joining it to the
	// working directory turns "no name" into *the directory*, which then
	// opens: `cd /tmp; cat < $unset` read the directory rather than failing,
	// and only because the shell had been told where it was. Every shell
	// reports that it cannot open "". atDir is where that rule lives now — it
	// was written here first, and the file tests had the identical bug
	// because the rule had not reached the resolution they shared (#1189).
	if r.restricted && o.flags != os.O_RDONLY && !r.restrictedTakesAProcessSubstitution(op, rd.Word) {
		// A restricted shell writes nowhere it was not already writing. Every
		// operator that *opens* a file to write is refused — `>`, `>>`, `>|`,
		// `<>`, `&>` and `&>>` — and a descriptor duplication is not one of
		// them: measured, `echo x >&2` and `echo x 2>&1` are silent at 0 in a
		// restricted shell while `echo x > f` and `echo x &> f` are this
		// sentence at 1. So the test is the open and its direction, which is
		// what `flags` already holds, rather than a list of tokens that would
		// have had to be kept in step with the parser.
		//
		// Input is untouched for the same reading: `cat < f`, a here-document
		// and a here-string are all silent at 0, and none of the three opens
		// anything to write.
		//
		// The word as the script wrote it, before atDir joins it to the
		// working directory — measured, `echo x > f` names `f`. And the
		// command does not run: r.redirErr is what stops it, exactly as an
		// unopenable target does.
		r.restrictedRedirect(restrictedRedirectWord(rd, name))
		r.status = restrictedStatus
		r.redirErr = true
		return true
	}
	path := r.atDir(name)
	if op == syntax.TokLessGreat {
		if direction, ok := r.ownPipeDirection(path); ok &&
			r.ask(r.sem().ReadWriteRedirectionTakesTheSubstitutionsEnd,
				"`<>` onto a process substitution taking the substitution's own end") {
			// The substitution's end in its own direction, which is what the
			// read-and-write open stands for here. A pipe's end will not
			// reopen for both, so asking for both is the refusal the other
			// columns write. See
			// Semantics.ReadWriteRedirectionTakesTheSubstitutionsEnd.
			o.flags = direction
		}
	}
	// `< /dev/stdin` and `< /dev/fd/0` are the command's own standard input,
	// which is not the process's here: a here-string or a pipe into a
	// function is a stream this shell holds and never put on descriptor 0,
	// so opening the path read what the process was started with. `f() {
	// read l < /dev/stdin; }; f <<<x` reads `x` in bash 5.3.20, zsh 5.9.2
	// and ksh93u+, and read nothing here (#3404). So it is the duplication
	// `<&0` already is, and nothing is opened — the same reading `.` takes
	// (#3402).
	if o.flags == os.O_RDONLY && o.fdVar == "" && (path == "/dev/stdin" || path == "/dev/fd/0") {
		if o.fd > 2 {
			l.saveFds()
		}
		if err := r.dupFd(o.fd, "0", "", false, l.opened); err != nil {
			r.diagf("%v\n", err)
			r.status = r.redirectFailureStatus()
			r.redirErr = true
			return true
		}
		r.redirWrote(o.fd)
		return false
	}
	action := r.act(Action{Kind: ActionOpen, Path: path, Write: o.flags != os.O_RDONLY})
	// Unless the path is a pipe this shell made for a substitution in this
	// very command: `cmd > >(inner)` redirects to a name the interpreter
	// chose, so a policy refusing it refuses the construct rather than an
	// access the script asked for. ownPipe carries the argument. The open
	// still happens and is still recorded below.
	if !r.ownPipe(path) && !r.allowed(ctx, action) {
		// A refused open is an open that did not happen, and the command must
		// not run without it. Returning quietly let it run with the stream it
		// was redirecting *away from*: `echo x > denied` wrote to the terminal
		// and reported success, which is the shape of failure a gate exists
		// to prevent — the write goes somewhere the script did not ask for and
		// nothing says so.
		//
		// The status is the one any unopenable redirect gives, because that
		// is what this is to the script. A caller that needs to tell a
		// refusal from a failure has the event, which says which it was.
		r.status = r.redirectFailureStatus()
		r.redirErr = true
		return true
	}

	// `>;` never opens the target. The command writes into a temporary file
	// in the target's **own directory**, and the rename at the end of the
	// command is what makes the write visible — so a command that fails
	// leaves the target exactly as it was, and one that fails over a target
	// that did not exist creates nothing.
	//
	// Beside the target rather than in a temporary directory, because a
	// rename across filesystems is not a rename: it would be a copy with a
	// window in the middle, which is the one thing this operator exists to
	// avoid.
	//
	// Under `exec` the redirection outlives the command, so there is no end
	// for the rename to happen at and no status for it to read. ksh93
	// refuses that text outright — `exec >; f` is a syntax error there — and
	// this shell has no parse rule keyed on a command's name, so it opens the
	// target directly instead. The divergence is a refusal we do not make;
	// what it must not be is a temporary file nothing ever renames or
	// removes.
	renameTo := ""
	if op == syntax.TokGreatSemi && r.redirectForBuiltin != "exec" {
		renameTo, path = path, renameOnSuccessTemp(path)
		// Gated as its own open, because it is its own file: the target's
		// permission was asked about above and this is a second name in the
		// same directory. Both have to be allowed for the write to happen,
		// which is the honest reading — a policy that may see this directory
		// at all sees both.
		action = r.act(Action{Kind: ActionOpen, Path: path, Write: true})
		if !r.allowed(ctx, action) {
			r.status = r.redirectFailureStatus()
			r.redirErr = true
			return true
		}
	}
	// A background job's pid is settled before an open that may never
	// return, so that `&` can hand the shell back. See
	// settleBackgroundJobBeforeABlockingOpen: this is where a job whose first
	// act blocks would otherwise leave the shell waiting for a pid that is
	// not coming.
	r.settleBackgroundJobBeforeABlockingOpen(path)
	// The file, opened and already moved out of the way of the numbers a
	// substitution is published from. See Runner.openRaised.
	f, fellBack, err := r.openRaised(ctx, &action, path, o.flags)
	if errors.Is(err, errRefused) {
		// The gate let the *name* through and refused what the name reached —
		// a link into a denied place. Reported here rather than through
		// allowed(), and reported with the name the script wrote: see
		// verifyOpened for why the audit record and the diagnostic say
		// different things. To the script this is the refusal above, word for
		// word.
		r.reportRefusal(action)
		r.status = r.redirectFailureStatus()
		r.redirErr = true
		return true
	}
	if err != nil {
		l.reportAFailedOpen(ctx, action, err, fellBack, op, o.flags, name)
		return true
	}
	// The open that happened, not only the one that failed: an audit trail
	// fed by the error path alone held every file the shell could not open
	// and none it could.
	r.emit(ctx, Event{Kind: EventAccess, Action: action})
	// The name as the script named it, kept for the one caller that has to
	// word a failure of its own *after* this succeeded. See
	// Runner.openedName.
	r.openedName = name
	// And only now the number, because the order is measured: under a limit
	// of twenty, `exec 20>fresh` complains and the file is there afterwards.
	// The open happens and the descriptor it produces is what cannot be moved
	// to the number the script asked for.
	if r.refuseFdOverLimitFor(o.fdVar, o.fd, name) || r.unspecified {
		_ = f.Close()
		r.redirErr = true
		return true
	}
	switch {
	case o.truncateAtEnd && !o.persists:
		// The cut is the close, for the reason the rename below is: one
		// closer, so the file is closed once.
		l.closers = append(l.closers, truncateOnSuccess{r: r, f: f, serial: r.stmtSerial})
	case renameTo != "":
		// The rename is the close, and it has to be *this* closer rather than
		// an extra one beside it: closing the file twice is what a plain
		// closer and a rename closer together would do. See renameOnSuccess,
		// which reads the status the command ended at.
		l.closers = append(l.closers, renameOnSuccess{
			r: r, f: f, temp: path, target: renameTo,
		})
	case !o.persists:
		// A descriptor that outlives the command must not be closed when it
		// ends, which is the same exemption `exec` already has — exec skips
		// every closer.
		l.closers = append(l.closers, f)
	}
	return l.putTheOpenedFile(o, f, name)
}

// pickTheNamesNumber picks the descriptor a `{name}` open lands on for one of
// its names.
func (l *redirList) pickTheNamesNumber(o *redirOpen, name string) {
	r := l.r
	// The shell picks the descriptor: the next free number from its base up,
	// clear of the single digits a script says `2>&1` about. Per name,
	// because a `{name}` target that came to several words takes a number
	// *each*: `v=(f g); exec {n}<$v` leaves `n` holding the second of two,
	// and `<&$n` reads the second file — measured on zsh 5.9.2, which is the
	// only shell that has both halves.
	//
	// The both-streams spelling holds one number of its own while the name's
	// is picked, and gives it up at once: `: {v}&>/dev/null {w}</dev/null;
	// echo $v $w` is `12 11` in zsh 5.9.2, as are `{v}&>>`, `{v}&>|` and the
	// csh `{v}>&/dev/null`, measured 2026-10-15 (#6665). Nothing else about
	// the open changes: the standard streams are left alone and the name's
	// number is the file.
	held := -1
	if o.bothStreams {
		held = r.holdNumber(false)
	}
	if sub := r.substitutionANameTakes(name, o.bothStreams); sub >= 0 {
		// The substitution's own number is the name's. See
		// substitutionANameTakes.
		o.fd = r.procSubs[sub].fd
		r.releaseConsumedSubstitution(sub)
	} else if o.bothStreams {
		// The name's number, held until the standard-error half below has
		// been accounted for: it is not anybody's until the file lands on it,
		// and both the save and the join below pick from the free numbers.
		o.fd = r.holdNumber(false)
	} else {
		o.fd = r.nextFreeFd(-1)
	}
	if o.bothStreams {
		// The standard-error half is a redirection of that stream reached,
		// exactly as the unnamed `&>`'s is in saveBothForAnOpen: saved on the
		// next free number where this list has not decided about the stream,
		// above the name's number and while the file's own is still held, and
		// kept for the command — `: {v}&>/dev/null {w}</dev/null
		// {u}</dev/null` is `12 11 14` in zsh 5.9.2, the 13 being that save.
		// Where the list has already reached the stream it is a join instead,
		// taken once the file's number is given back so that number is among
		// the three the first join holds: `{v}&>… {w}&>… {x}<…` is `12 14 17`,
		// `{v}&>… 2>/dev/null {x}<…` is `12 16`, `2>/dev/null {v}&>… {x}<…` is
		// `13 16`, and a third `{u}&>` adds `18 19`, one number for the join
		// and one for the name. Standard output is not reached: `{v}&>…
		// >/dev/null {x}<…` is `12 14`, a save. Measured 2026-10-27 (#6756).
		l.holds.save(2, false)
	}
	if held >= 0 {
		r.letGoOfNumber(held)
	}
	if o.bothStreams {
		l.holds.join(2, false)
		r.letGoOfNumber(o.fd)
	}
	l.holds.took(o.fd)
}

// reportAFailedOpen says that name could not be opened with flags, err being
// why, and fails the redirection.
func (l *redirList) reportAFailedOpen(
	ctx context.Context, action Action, err error, fellBack bool, op syntax.Kind, flags int, name string,
) {
	r := l.r
	r.emit(ctx, Event{Kind: EventError, Action: action, Err: err})
	// Two verbs, positional because the shells order them differently: %[1]s
	// is the name as written and %[2]s the reason. Two wordings because two
	// of the four say "create" rather than "open" when the redirect was
	// making the file. The noclobber fallback creates nothing, and one
	// dialect words it as the open it is: see openThroughNoclobber.
	creating := flags != os.O_RDONLY &&
		(!fellBack || !r.diag().NoclobberFallbackIsAnOpen)
	format, fallback := r.diag().CannotOpen, "cannot open %[1]s: %[2]s"
	if creating {
		format, fallback = r.diag().CannotCreate, "cannot create %[1]s: %[2]s"
	}
	if r.noclobber && (op == syntax.TokGreat || op == syntax.TokAmpGreat) &&
		errors.Is(err, fs.ErrExist) &&
		r.diag().NoclobberRefusal != "" {
		// Half the panel has a sentence for this one refusal — the file `set
		// -C` would not overwrite — and the other half words it as any other
		// failed create, which is what an empty wording leaves in place.
		format = r.diag().NoclobberRefusal
	}
	if name == "" && r.diag().EmptyRedirectTarget != "" {
		// One dialect says something shorter for a name that is not there,
		// and says it the same way in both directions.
		r.diagf("%s\n", Wording(r.diag().EmptyRedirectTarget, "", name))
	} else {
		r.diagf("%s\n", Wording(format, fallback,
			name, r.diag().openReason(err, creating)))
	}
	r.status = r.redirectFailureStatus()
	r.redirErr = true
}

// putTheOpenedFile puts f, opened for one name of an open redirection, on
// the descriptor the redirection says.
func (l *redirList) putTheOpenedFile(o *redirOpen, f *os.File, name string) (stop bool) {
	r := l.r
	switch o.fd {
	case -1:
		w := r.eachTarget(-1, f, l.opened)
		r.Stdout, r.Stderr = w, w
	case 0:
		r.Stdin = r.eachSource(0, f, l.sources)
		r.noteOpenedStdin()
	case 1:
		r.redirectStdout(r.eachTarget(1, f, l.opened))
	case 2:
		r.Stderr = r.eachTarget(2, f, l.opened)
	default:
		// A descriptor beyond the three named streams goes into the table,
		// where `>&N` finds it. `default` used to land on stdout, so `exec
		// 3>out.txt` sent every later `echo` into the file — then it was
		// refused outright, and now the number is kept.
		if !o.persists {
			l.saveFds()
		}
		// And a number repeated in one redirection list joins its targets
		// exactly as a named stream does, under the dialect that joins them:
		// `exec 3>a 3>b; echo hi >&3` fills both files in zsh 5.9.2 and only
		// `b` in the other five, and `exec 3<fa 3<fb; cat <&3` reads both in
		// order there. Measured 2026-09-12.
		//
		// The named streams have had this since #1261 and a numbered one had
		// not, which is #734's third residue: the fan-out was written where
		// the switch happened to land rather than for every descriptor, so the
		// same script said different things about 1 and about 3.
		//
		// Which direction to join is the open's own flags. `<>` is left alone
		// deliberately: it is one descriptor that both reads and writes, and
		// joining one half of it would model half of the pair.
		var held any = f
		switch {
		case o.flags == os.O_RDONLY:
			held = r.eachSource(o.fd, f, l.sources)
		case o.flags&os.O_RDWR == 0:
			held = r.eachTarget(o.fd, f, l.opened)
		}
		r.setFd(o.fd, held)
		r.redirWrote(o.fd)
		if o.fdVar != "" {
			// A file opened for reading is named to the store, for the one
			// dialect that adds a line about it when the name refuses the
			// number. See Diagnostics.FdVariableReadonlyReadOpen.
			readTarget := ""
			if o.flags&os.O_WRONLY == 0 {
				readTarget = name
			}
			if !l.storeFdVar(o.fdVar, o.fd, f, o.persists, readTarget) {
				r.redirErr = true
				return true
			}
			if o.bothStreams {
				// And standard error goes to the name's file with it, joining
				// what the list already aimed there, while standard output is
				// left alone: `print -u2 err {v}&>f` writes `err` into f and
				// `echo hi {v}&>f` still prints `hi`, and `2>g {v}&>f` fills
				// both, measured 2026-10-15 on zsh 5.9.2 (#6665). Put back
				// with the command's other streams unless the command is
				// `exec`.
				r.Stderr = r.eachTarget(2, f, l.opened)
			}
		}
	}
	if o.numbered {
		// The csh form on a descriptor that is not standard output is `N>
		// word 2>&N` and not the both-streams `&> word`: the file lands on the
		// number the script named, and standard error is pointed at it as
		// well. Measured on zsh 5.9.2, 2026-09-13, with a command writing `O`
		// to stdout and `E` to stderr in an empty directory: `3>&qq` and
		// `0>&qq` put `E` in the file and leave `O` on the terminal, where
		// `1>&qq` and the bare `>&qq` take both.
		//
		// `2>&qq` writes `E` *twice*, and that falls out rather than being
		// arranged: the second target for standard error is the descriptor
		// the first one just opened, so the shell that writes to every target
		// of a stream writes to this one twice. `unsetopt multios` leaves one
		// copy, which is the same axis answering the other way.
		r.Stderr = r.eachTarget(2, f, l.opened)
	}
	return false
}
