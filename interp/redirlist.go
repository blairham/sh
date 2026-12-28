// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"io"
	"maps"
)

// redirList is one redirection list while applyRedirList makes it: what the
// list has opened and saved so far, which every redirection in it reads and
// the command's end puts back. One value rather than a set of locals so that
// the steps of the list can be methods rather than closures over them (#7907).
type redirList struct {
	r     *Runner
	holds *redirHolds
	// closers is what the command's end runs, in order, to undo the list.
	closers []io.Closer
	// opened is what this command has already aimed each stream at, so a
	// second redirection of the same one can be combined with the first where
	// the dialect combines them. See applyRedirList.
	opened map[int]io.Writer
	// sources is the same set for the other direction.
	sources map[int]io.Reader
	// modes is the direction each descriptor has been joined in so far,
	// where the dialect joins at all. See joinModes.
	modes *joinModes

	// The streams as the list found them, which the command's end puts
	// back. A move's close for keeps writes into these. See closeMovedSource.
	savedOut, savedErr io.Writer
	savedIn            io.Reader

	// The descriptor table is restored the same way the streams are, and by
	// the same mechanism that lets `exec`'s outlive the command: copy on the
	// first write, and a closer that puts the original back. `exec` skips
	// every closer, so what it wrote stays written.
	//
	// Held on the list rather than in the closer because a move under
	// FdMoveDuplicatesThenCloses has to reach *into* the save: the source's
	// close is not a redirection the command takes back, so the table that is
	// put back afterwards must not have it either. See closeMovedSource.
	fdsTouched                bool
	savedFds                  map[int]any
	savedExecFds, savedDupFds map[int]bool
	savedReadMarks            map[int]readMark

	// fdVarsHeld is what the `{name}` stores of a command that is a process
	// of its own overwrote. See setFdVar.
	fdVarsHeld fdVarsInTheCommand
}

// redirListStreams is the closer that puts back the streams a list found. A
// one-pointer value, so making it an io.Closer allocates nothing.
type redirListStreams struct{ l *redirList }

func (s redirListStreams) Close() error {
	l, r := s.l, s.l.r
	r.Stdout, r.Stdin, r.Stderr = l.savedOut, l.savedIn, l.savedErr
	r.forgetReadMarkOfAnotherStdin(l.savedIn)
	return nil
}

// redirListFds is the closer that puts back the descriptor table a list
// saved. See saveFds.
type redirListFds struct{ l *redirList }

func (s redirListFds) Close() error {
	l, r := s.l, s.l.r
	r.fds, r.execFds, r.dupFds = l.savedFds, l.savedExecFds, l.savedDupFds
	r.readMarks = l.savedReadMarks
	return nil
}

// saveFds copies the descriptor table on the list's first write to it, and
// adds the closer that puts the original back.
func (l *redirList) saveFds() {
	if l.fdsTouched {
		return
	}
	r := l.r
	l.fdsTouched = true
	l.savedFds = r.fds
	// The marks travel with the table, because they are about the table: a
	// command that redirects a number `exec` had opened is using that number
	// for itself, and when the command ends the number goes back to being
	// `exec`'s. Likewise a copy a command made over a number is that
	// command's, and the number is what it was again after.
	l.savedExecFds, l.savedDupFds, l.savedReadMarks = r.execFds, r.dupFds, r.readMarks
	r.fds = maps.Clone(r.fds)
	r.execFds = maps.Clone(r.execFds)
	r.dupFds = maps.Clone(r.dupFds)
	r.readMarks = maps.Clone(r.readMarks)
	l.closers = append(l.closers, redirListFds{l})
}

// dropFdVarDescriptor takes back a descriptor the shell had picked for a
// `{name}` redirection whose name would not take the number.
//
// The open happened before the store was tried — it has to, since the number
// the name receives is the number the open produced — so a refused store
// leaves a descriptor nothing published and nothing can reach. Measured
// 2026-09-22 on bash 5.3.20: `readonly v=42` and then three refused `{v}>`
// redirections in a row, and the next `exec {q}</dev/null` still answers 10.
// Here it answered 13, because each refusal kept the number and the file
// behind it — which moves every descriptor a script picks afterwards.
//
// The file is closed only where this redirection owns the close. A
// descriptor that does *not* outlive its command already has its closer on
// the list, and closing it twice is what a second close here would be.
func (l *redirList) dropFdVarDescriptor(fd int, own io.Closer, persists bool) {
	r := l.r
	delete(r.fds, fd)
	delete(r.execFds, fd)
	delete(r.dupFds, fd)
	if persists && own != nil {
		_ = own.Close()
	}
}

// setFdVar stores a `{name}` redirection's number, and on a command that is a
// process of its own first takes what the store overwrites so the command's
// end can put it back. See fdvarexternal.go.
func (l *redirList) setFdVar(ref, value, readTarget string) bool {
	if restore := l.fdVarsHeld.beforeStore(l.r, ref); restore != nil {
		l.closers = append(l.closers, restore)
	}
	return l.r.setFdVar(ref, value, readTarget)
}

// storeFdVar is the last step of every `{name}` redirection that picked a
// descriptor — a file, a duplication, a here-document — and the one place all
// three settle the descriptor's fate: a refused store takes the descriptor
// back (dropFdVarDescriptor), and an accepted one on a descriptor that
// outlives its command is written into the table the command's end puts back,
// if one was saved.
//
// That last half is what a persisting descriptor had been missing. The table
// is saved whole, on the first redirection that touches it, so a `{name}`
// written behind such a redirection was installed into a copy the command's
// end then threw away: bash's `true 5>/dev/null {v}>/dev/null; true >&$v` is
// 0 and ours said `$v: Bad file descriptor`. The same throwaway is what a
// move's source has to be put back from (closeMovedSource), so a `{v}<&9-`
// that gives 9 back needs it too. Measured 2026-10-15 on bash 5.3.20 (#6626).
func (l *redirList) storeFdVar(fdVar string, fd int, own io.Closer, persists bool, readTarget string) bool {
	if !l.setFdVar(fdVar, itoa(fd), readTarget) {
		l.dropFdVarDescriptor(fd, own, persists)
		return false
	}
	if persists && l.fdsTouched {
		// Clone before writing: the saved table is the one the Runner had,
		// and a sibling may be holding it.
		l.savedFds = maps.Clone(l.savedFds)
		if l.savedFds == nil {
			l.savedFds = map[int]any{}
		}
		l.savedFds[fd] = l.r.fds[fd]
	}
	return true
}

// closeMovedSource is the second half of `N<&M-`: M is closed, and forKeeps
// says whether the command takes that back when it ends.
//
// No descriptor is really closed here. The move duplicated the source first,
// so the open file behind it has another name and ending it would take that
// one with it — the same rule `exec {s}>&1; exec {s}>&-` is about (#2127).
// Dropping the name is the whole of a move's close.
func (l *redirList) closeMovedSource(m int, forKeeps bool) {
	r := l.r
	switch m {
	case 0:
		r.Stdin = closedFd{}
		if forKeeps {
			l.savedIn = closedFd{}
		}
	case 1:
		r.redirectStdout(closedFd{})
		if forKeeps {
			l.savedOut = closedFd{}
		}
	case 2:
		r.Stderr = closedFd{}
		if forKeeps {
			l.savedErr = closedFd{}
		}
	default:
		if !forKeeps {
			// There has to be something to put the number back from. The
			// destination's own save is not enough: `0<&5-` writes a named
			// stream and never touches the table, and the relocating form
			// still owes 5 back when the command ends.
			l.saveFds()
		}
		delete(r.fds, m)
		delete(r.execFds, m)
		delete(r.dupFds, m)
		if forKeeps && l.fdsTouched {
			// Clone before writing: the saved table is the one the Runner
			// had, and a sibling may be holding it.
			l.savedFds = maps.Clone(l.savedFds)
			delete(l.savedFds, m)
			l.savedExecFds = maps.Clone(l.savedExecFds)
			delete(l.savedExecFds, m)
			l.savedDupFds = maps.Clone(l.savedDupFds)
			delete(l.savedDupFds, m)
		}
	}
}
