// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"syscall"

	"github.com/blairham/sh/internal/opened"
)

// Every stat, link read and directory read in the interpreter comes through
// here, so the whole category passes the gate and reaches the event stream. It
// matters because a probe is an oracle: `[ -f /etc/shadow ]` learns something
// real about the filesystem, `echo /**` enumerates it, and a PATH search stats
// a candidate in every directory PATH names — none of which a policy could
// see, let alone refuse, while these went to the os package directly.
//
// That claim has to be re-checked against the code rather than read, and it
// was false once: `cd -P` and `pwd -P` handed a script-chosen path to
// filepath.EvalSymlinks, which lstats and reads every component of it through
// the os package. A policy hiding a subtree could not stop `cd -P` walking
// into it and reporting what it found, and nothing recorded the walk. The
// resolution loop in physicalpath.go replaced that call, so the sentence above
// is a statement about the code again.
//
// A refusal is quiet, unlike a refused exec or open. Those stop a command
// that cannot honestly run without them, and say so; a probe's caller only
// wants an answer, and "no such file" is one. The gate hiding a path and the
// kernel not having it are indistinguishable on purpose — the deny semantics
// are documented on ActionStat and ActionReadDir, and every caller inherits
// them by treating the error exactly as it treats a missing path.
//
// Each of these hands its path to opened.AtHeld rather than to the os package
// directly, so a path built from a directory no name reaches any more — see
// dirNow — is resolved from the descriptor the shell holds on it. Everywhere
// else that is the os call and a prefix test.
//
// The nil-nil fast path is load-bearing: glob descent and PATH lookup are
// hot, and a Runner with no Gate and no Sink must pay two nil checks and
// nothing else.

// stat is os.Stat through the gate.
func (r *Runner) stat(path string) (os.FileInfo, error) {
	if r.Gate == nil && r.Events == nil {
		return opened.AtHeld(path, os.Stat)
	}
	if r.probeDenied(r.act(Action{Kind: ActionStat, Path: path})) {
		// The errno the kernel gives for a path that is not there, not
		// fs.ErrNotExist: a caller that prints the reason must print the
		// same sentence for both, or the refusal identifies itself.
		return nil, &fs.PathError{Op: "stat", Path: path, Err: syscall.ENOENT}
	}
	return opened.AtHeld(path, os.Stat)
}

// enterable asks whether a directory could be *entered*, which is the question
// a chdir asks and a stat does not.
//
// A directory with no execute bit stats perfectly well and cannot be entered,
// so `cd` reading the stat moved the runner into one the whole panel refuses —
// leaving a working directory nothing can be resolved against, and every
// relative path afterwards failing with a reason that names the path rather
// than the `cd` that should have failed (#1492).
//
// It is a stat to the policy, and asked about the directory rather than about
// the path below it: what a script named is the directory, and a rule written
// against that name must still match.
func (r *Runner) enterable(dir string) error {
	if r.Gate == nil && r.Events == nil {
		return statEntering(dir)
	}
	if r.probeDenied(r.act(Action{Kind: ActionStat, Path: dir})) {
		return &fs.PathError{Op: "stat", Path: dir, Err: syscall.ENOENT}
	}
	return statEntering(dir)
}

// statEntering is the operating system half of enterable.
//
// Resolving a path *through* a directory needs execute permission on it, which
// is exactly what chdir needs and exactly what a stat of the directory itself
// does not ask for. So the question is put by naming the directory's own entry
// rather than the directory, and the kernel answers with the errno the panel
// prints: EACCES for a directory that may not be entered, ENOTDIR for an
// operand that is not one, ENOENT for one that is not there.
//
// Not a chdir, because only the runner's own directory moves — a Runner is
// embedded in other programs and two of them in one process must not fight
// over one working directory. See biCd.
func statEntering(dir string) error {
	// Join would clean the "/." away, and the entry is the whole question.
	_, err := opened.AtHeld(dir+string(os.PathSeparator)+".", os.Stat) //nolint:gocritic // see above
	return err
}

// accessible asks whether this process may read, write or execute a path,
// which is what `-r`, `-w` and `-x` ask and what a stat of the path does not
// answer.
//
// **It does not ask the gate, and that is the one thing to know about it.**
// Its caller has already put the path through [Runner.stat] — the existence
// half of the same test — and a denied path fails there with ENOENT, so the
// probe is refused before this is reached. Asking again would record *two*
// stat events for one `[ -w x ]` where `[ -f x ]` records one, which
// TestAProbeIsAnEvent pins for the `-f` spelling and its neighbor below
// pins for this one. An unreachable second gate is also a branch no test
// could fail, which is the standing this tree gives such code.
//
// **The mode bits are not this question and are wrong in both directions.**
// Measured 2026-09-28 against `/opt/homebrew/bin/zsh` — zsh 5.9.2
// (aarch64-apple-darwin25.4.0), `go version -m` says *not a Go executable*
// for it — from a script file under `env -i PATH=/usr/bin:/bin` with a
// scratch `HOME` and stdin at `/dev/null`, both shells reporting `id -u` of
// 501:
//
//	                                        mode bits  zsh 5.9.2
//	[[ -w /etc ]]     drwxr-xr-x root       yes        no
//	[[ -w / ]]        drwxr-xr-x root       yes        no
//	[[ -r /etc/…passwd ]]  -rw------- root  yes        no
//	[[ -x /var/root ]]     drwxr-x--- root  yes        no
//	a file at mode 400 with an ACL granting
//	  this user write                       no         **yes**
//
// The last row is the one that says this is not "a path somebody else owns
// answers no": the file is *this* user's, its mode has no `w` in it at all,
// and both the kernel and the reference call it writable because an ACL says
// so. A fix keyed on ownership gets that backwards, and a fix that answered
// no for everything unowned would pass the four rows above it (#5049).
func (r *Runner) accessible(path string, mode uint32) bool {
	return pathAccessible(path, mode)
}

// lstat is os.Lstat through the gate: the same question about the link
// itself, so it is the same action to the policy.
func (r *Runner) lstat(path string) (os.FileInfo, error) {
	if r.Gate == nil && r.Events == nil {
		return opened.AtHeld(path, os.Lstat)
	}
	if r.probeDenied(r.act(Action{Kind: ActionStat, Path: path})) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: syscall.ENOENT}
	}
	return opened.AtHeld(path, os.Lstat)
}

// readLink is os.Readlink through the gate. Reading where a link points is
// the same question about the link that lstat asks — what is this component,
// and what is behind it — so it is the same action to the policy, and a path
// the policy hides answers the way a path that is not a link answers.
func (r *Runner) readLink(path string) (string, error) {
	if r.Gate == nil && r.Events == nil {
		return opened.AtHeld(path, os.Readlink)
	}
	if r.probeDenied(r.act(Action{Kind: ActionStat, Path: path})) {
		return "", &fs.PathError{Op: "readlink", Path: path, Err: syscall.ENOENT}
	}
	return opened.AtHeld(path, os.Readlink)
}

// readDir is os.ReadDir through the gate. A denied directory reads as empty,
// which is what the error below means to every caller: nothing to descend
// into, nothing to match.
//
// Unlike its neighbors it opens the directory itself rather than handing the
// path to os.ReadDir, and the reason is the one verifyopen.go sets out: a
// name is not an object, so the listing is taken from a descriptor whose
// object the gate has agreed to. `echo link/*` enumerating a denied directory
// through a link is the bug that closes, and it is worth closing here because
// a listing is the loudest oracle the filesystem has.
//
// A refusal at that second point is the quiet one the first is, for the same
// reason and with the same error: to a glob a directory the policy hides is a
// directory that is not there, and it must not be able to tell the two apart
// by whether a link was involved.
func (r *Runner) readDir(path string) ([]os.DirEntry, error) {
	if r.Gate == nil && r.Events == nil {
		return r.dirEntries(path)
	}
	action := r.act(Action{Kind: ActionReadDir, Path: path})
	if r.Gate != nil && r.Gate.Allow(r.ctx, action) == Deny {
		r.emit(r.ctx, Event{Kind: EventDenied, Action: action})
		return nil, &fs.PathError{Op: "readdirent", Path: path, Err: syscall.ENOENT}
	}
	if r.Gate == nil {
		// Watching without gating: there is nothing a verification could
		// refuse, so the standard library's one-call form stands.
		r.emit(r.ctx, Event{Kind: EventAccess, Action: action})
		return r.dirEntries(path)
	}
	reached, err := opened.Open(path, os.O_RDONLY, 0)
	if err != nil {
		// The attempt is the auditable act — a directory that is not there is
		// the ordinary case for a glob — so it is recorded, and there was no
		// descriptor to learn anything more from.
		r.emit(r.ctx, Event{Kind: EventAccess, Action: action})
		return nil, err
	}
	f := reached.File
	defer func() { _ = f.Close() }()
	if !r.verifyOpened(r.ctx, &action, reached) {
		return nil, &fs.PathError{Op: "readdirent", Path: path, Err: syscall.ENOENT}
	}
	// Recorded here rather than beside the consultation above, unlike this
	// file's other probes: a listing is the one that opens something, so
	// waiting until the descriptor is in hand is what lets the record say
	// where the name went. See Action.Resolved.
	r.emit(r.ctx, Event{Kind: EventAccess, Action: action})
	entries, err := f.ReadDir(-1)
	// Sorted, because os.ReadDir sorts and every caller here was written
	// against that: a glob's expansion is in name order and would otherwise
	// come out in whatever order the directory happens to be stored in.
	//
	// In this shell's order rather than in a comparison of its own, so a
	// listing read through the gate and one read without it cannot come back
	// differently ordered — see shellOrder.
	//
	// It used to say here that a mutation changing this order alone survives,
	// because every pathname expansion sorted what it matched before handing
	// it over. **That is no longer true**: one dialect's sort parameter has a
	// value which asks for the order the directory itself gave — see
	// Semantics.SortOrderVariable — and under it this order is exactly what a
	// script sees. So the sort is skipped rather than undone, which is the
	// only way to give that value an honest answer.
	r.sortEntries(entries)
	return entries, err
}

// dirEntries is the standard library's listing, unsorted, so that the sort
// below is this file's single decision about order rather than one taken here
// and taken again by os.ReadDir.
func (r *Runner) dirEntries(path string) ([]os.DirEntry, error) {
	f, err := opened.AtHeld(path, os.Open)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	entries, err := f.ReadDir(-1)
	r.sortEntries(entries)
	return entries, err
}

// sortEntries puts a listing in this shell's order, and leaves it in the
// directory's where a script has asked for that.
//
// In this shell's order rather than in a comparison of its own, so a listing
// read through the gate and one read without it cannot come back differently
// ordered — see shellOrder.
func (r *Runner) sortEntries(entries []os.DirEntry) {
	if r.globUnsorted {
		return
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return shellOrder(a.Name(), b.Name()) })
}

// probeDenied consults the gate about a probe and emits the record either
// way. It does not report and does not touch the status — the refusal is the
// caller's to fold into whatever a missing path already means there.
func (r *Runner) probeDenied(a Action) bool {
	if r.Gate != nil && r.Gate.Allow(r.ctx, a) == Deny {
		r.emit(r.ctx, Event{Kind: EventDenied, Action: a})
		return true
	}
	r.emit(r.ctx, Event{Kind: EventAccess, Action: a})
	return false
}

// openQuietlyDenied consults the gate about an open whose refusal the caller
// reports through a diagnostic path of its own, rather than through the
// generic refusal allowed() prints. `.` is the caller: a file it may not read
// is reported the way a file it cannot read is, fatality axis included.
func (r *Runner) openQuietlyDenied(a Action) bool {
	if r.Gate != nil && r.Gate.Allow(r.ctx, a) == Deny {
		r.emit(r.ctx, Event{Kind: EventDenied, Action: a})
		return true
	}
	return false
}

// errRefused is the reason a gate's refusal reads as, where it is routed
// through a diagnostic that prints one.
var errRefused = errors.New("refused")
