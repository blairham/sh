// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package gatedfs is the gated filesystem the zsh dialect reads and writes
// through: every open, stat, listing and change asks the runner's gate first.
// It is internal to dialect/zsh, so its exported names are not public API.
package gatedfs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/blairham/sh/interp"
)

// Every system call `zsh/files` makes about a path the script named, with the
// gate asked first.
//
// The module is nine builtins whose whole purpose is modifying the
// filesystem, and until #1819 not one of them asked anything: each called the
// `os` package directly, so a policy of `default deny` still let `zf_rm`
// delete what it was pointed at, `zf_mkdir` create outside the boundary, and
// `zf_ln` hard-link a denied file into an allowed directory — after which its
// contents read back normally, because a hard link is a second name rather
// than a link a resolving walk could notice.
//
// That was not an oversight by the module's author so much as the shape
// #1808 describes: a dialect holds no Boundary, so the guard that reads every
// package which opens files never read this one, and `AllowOpen` was the only
// seam a dialect had — an open, which none of these nine performs.
//
// # The wrappers are the whole discipline
//
// Nothing below calls the `os` package with a script-chosen path except
// through one of these, and the module calls the `os` package nowhere else.
// That is what makes the property checkable by reading one file rather than
// by auditing nine command implementations, and it is why even the probes are
// here: `zf_rm nosuch` and `zf_rmdir notadir` answer from an `Lstat`, and an
// ungated one is an oracle for exactly what the policy hides.

// MayModify asks whether the script may change what is at this path.
//
// The path is the operand as the script wrote it, resolved against the
// shell's own directory rather than the process's — see shellPath, which is
// the difference between the file the script meant and whatever that name
// happens to be beside the program that embedded this shell.
func MayModify(r *interp.Runner, ctx context.Context, path string) bool {
	return r.AllowModify(ctx, ShellPath(r, path))
}

// WriteWhole replaces what is at a path with the bytes given, asking the
// gate about the path first.
//
// `zcompile` is the caller and the only one: it produces a whole file at a
// name the script chose, which is a modification of that name whether or not
// anything was there before.
//
// The removal in front of the write is not tidiness. The mode is read-only —
// zsh's compiled files are 0444 and this matches — so a second `zcompile`
// over an existing product would be refused by the permissions the first one
// set. Measured on zsh 5.9.2: compiling the same file twice in a row
// succeeds, so the removal is what makes this shell agree.
//
// One AllowModify for the name covers both calls: they are one replacement,
// and asking twice about the same path would only put a second identical
// entry in the audit log.
func WriteWhole(r *interp.Runner, ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	resolved := ShellPath(r, path)
	if !r.AllowModify(ctx, resolved) {
		return ErrGateRefused
	}
	_ = os.Remove(resolved)
	return os.WriteFile(resolved, data, mode)
}

// ErrGateRefused is a refusal by the *gate*, which AllowModify has already
// reported in the same words a refused redirection gets. It is distinct from
// whatever the kernel says about a write it declined, because the caller must
// tell them apart: one has been spoken about and the other has not, and
// reporting the first again says it twice while swallowing the second says
// nothing at all. Returning fs.ErrPermission for both did the second — a
// `zcompile` into an unwritable directory failed silently where zsh says
// `can't write zwc file`.
var ErrGateRefused = errors.New("refused by the policy")

// MayModifyTargetPath is fileMayModify for an operation that **follows a
// symbolic link** to do its work, which `chmod` and `chown` do unless `-h`
// said otherwise.
//
// Checking the operand alone would be a hole rather than a check: a link
// inside an allowed directory pointing at a denied file is a name the policy
// permits and an object it does not, so `zf_chmod 777 ./link` would change
// the mode of the thing the rule was written to protect. So the chain is
// walked and **every hop is asked about**, the final object included.
//
// A run with no gate is unaffected beyond the readlink calls: AllowModify
// answers yes for everything when nothing is watching, so this neither
// refuses nor reorders anything a shell without a policy used to do.
//
// The walk is bounded because a symbolic link may point at itself. The bound
// is the platform's own answer to that — the kernel gives up too — and a
// chain longer than this is left to the system call, which reports the loop
// in the words the script expects.
//
// It takes the path already resolved rather than the operand, which is
// #1669's doing: every caller holds a filePlace now, and resolving its name a
// second time is the thing `-s` exists to stop. See dialect/zsh/internal/gatedfs/place.go.
func MayModifyTargetPath(r *interp.Runner, ctx context.Context, at string) bool {
	for hop := 0; hop < fileLinkHops; hop++ {
		if !r.AllowModify(ctx, at) {
			return false
		}
		info, err := os.Lstat(at)
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			// Not a link, or gone: either way there is no next hop, and the
			// error is the system call's to report in its own words.
			return true
		}
		dest, err := os.Readlink(at)
		if err != nil {
			return true
		}
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(at), dest)
		}
		at = dest
	}
	return true
}

// fileLinkHops bounds the chain fileMayModifyTarget walks. Darwin follows 32
// and Linux 40, so refusing to walk further than the shorter of the two hands
// the rest to the kernel, which reports ELOOP the way every shell does.
const fileLinkHops = 32

// MayRead asks whether the script may reach the contents at a path.
//
// `zf_ln` is the caller and the reason this is a read rather than a write: a
// hard link does not copy anything, but it puts the object inside whatever
// directory the new name is in, and every later read of that name is then
// allowed on its own merits. The contents cross the boundary when the link is
// made, so that is where the question belongs (#1819).
func MayRead(r *interp.Runner, ctx context.Context, path string) bool {
	return r.AllowReadPath(ctx, ShellPath(r, path))
}

// LstatPath is os.LstatPath through the gate, with the probe semantics the rest
// of the shell's probes have: a path the policy hides is answered exactly as
// a path that is not there.
//
// Every one of the nine starts with one of these — `rm` to learn whether the
// operand is a directory, `ln` and `mv` to learn whether the source exists,
// `rmdir` to refuse a name that is not a directory — and each answer is a
// fact about a file the script may not otherwise touch.
func LstatPath(r *interp.Runner, ctx context.Context, path string) (fs.FileInfo, error) {
	at := ShellPath(r, path)
	if !r.AllowProbe(ctx, at) {
		return nil, NotThere("lstat", at)
	}
	return os.Lstat(at)
}

// StatPath is os.StatPath through the gate, for the one caller that asks about
// what a link points at: `fileIsDir` deciding whether a destination is a
// directory to put things in.
func StatPath(r *interp.Runner, ctx context.Context, path string) (fs.FileInfo, error) {
	at := ShellPath(r, path)
	if !r.AllowProbe(ctx, at) {
		return nil, NotThere("stat", at)
	}
	return os.Stat(at)
}

// NotThere is what a refused probe answers with: the kernel's own errno
// for a path that is not there, not fs.ErrNotExist, so that a caller printing
// the reason prints the same sentence for both. A refusal that could be told
// apart from a missing file is an oracle for what the policy hides — the rule
// interp/fsgate.go states and every caller inherits.
func NotThere(op, path string) error {
	return &fs.PathError{Op: op, Path: path, Err: syscall.ENOENT}
}

// The gate asked about a place rather than about an operand.
//
// Each is the same question the path-shaped one asks and is answered from the
// place's resolved name: what the policy decides is *where in the filesystem*
// a script is reaching, which is a fact about the name and not about how the
// walk got there. What the place changes is the call that follows — see
// dialect/zsh/internal/gatedfs/place.go.

// MayModifyAt asks the gate whether p may be modified.
func MayModifyAt(r *interp.Runner, ctx context.Context, p Place) bool {
	return r.AllowModify(ctx, p.Full)
}

// MayModifyTargetAt is MayModifyTargetPath asked of p.
func MayModifyTargetAt(r *interp.Runner, ctx context.Context, p Place) bool {
	return MayModifyTargetPath(r, ctx, p.Full)
}

// LstatAt is p's Lstat through the gate: a place the gate will not let a
// probe see answers as not there.
func LstatAt(r *interp.Runner, ctx context.Context, p Place) (fs.FileInfo, error) {
	if !r.AllowProbe(ctx, p.Full) {
		return nil, NotThere("lstat", p.Full)
	}
	return p.Lstat()
}

// ReadDirAt is the listing through the gate. `zf_rm -r` and the recursive
// `zf_chmod` are the callers, and enumerating a directory is the thing
// ActionReadDir exists to cover: a recursive removal that could list a denied
// tree has learned its shape even where every unlink in it is refused.
func ReadDirAt(r *interp.Runner, ctx context.Context, p Place) ([]os.DirEntry, error) {
	if !r.AllowList(ctx, p.Full) {
		return nil, NotThere("open", p.Full)
	}
	return p.ReadDir()
}
