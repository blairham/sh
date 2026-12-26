// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"maps"
	"syscall"
)

// What a shell that is not interactive does with a signal it was started
// ignoring. POSIX lets such a shell refuse to change one, and four of the
// six columns do.
//
// Measured 2026-12-26, the shell started by a parent that ignores HUP (and
// separately INT), in a process group of its own, under `-c`:
//
//	                                          dash, ash  bash 5.3   ksh93u+   zsh 5.9.3
//	kill -s HUP $$; echo alive                alive      alive      alive     alive
//	trap                                      nothing    '' SIGHUP  nothing   nothing
//	trap 'echo H' HUP; trap; kill -s HUP $$   'echo H'   '' SIGHUP  '' HUP    'echo H'
//	  … and what then runs                    after      after      after     H after
//	trap - HUP; trap; kill -s HUP $$          after      '' SIGHUP  after     killed
//	trap 'echo H' HUP; trap - HUP; trap; …    after      '' SIGHUP  '' HUP    killed
//	trap '' HUP; trap - HUP; trap             nothing    '' SIGHUP  '' HUP    nothing
//	trap 'echo H' HUP; /bin/dash -c 'kill
//	  -s HUP $$; echo childok'                childok    childok    childok   killed
//
// ash is BusyBox 1.37.0 in the pinned image. bash 3.2.57 keeps the ignore as
// well and lists none of it. The parent's ignore is what decides: the same
// scripts under a parent that leaves HUP at its default run the handler and
// die of the untrapped signal in every column.
//
// The first row is every column's, so it is no axis: an untrapped signal the
// shell was born ignoring is ignored when the script sends it too. The rest
// is Semantics.TrapOverAnIgnoreOnEntry.
//
// Interactive, the columns answer differently again — bash 5.3 and zsh run
// the handler and die of the untrapped signal under `-i`, and dash and ksh93
// answer as above — and that is not modeled: an interactive shell here
// answers as it did before this file.

// TrapOverAnIgnoreOnEntryAnswer is what `trap` does to a signal a shell that
// is not interactive was started ignoring. See
// Semantics.TrapOverAnIgnoreOnEntry.
type TrapOverAnIgnoreOnEntryAnswer int

const (
	// TrapOverAnIgnoreOnEntryUnspecified is no answer, and is read as
	// TrapOverAnIgnoreOnEntryTakes, which is what this package did before
	// the question was asked.
	TrapOverAnIgnoreOnEntryUnspecified TrapOverAnIgnoreOnEntryAnswer = iota
	// TrapOverAnIgnoreOnEntryTakes is zsh: a trap replaces the ignore as it
	// would any other disposition, and `trap -` hands the signal back to its
	// default action.
	TrapOverAnIgnoreOnEntryTakes
	// TrapOverAnIgnoreOnEntryIsListedNotRun is dash and BusyBox ash: a
	// handler is listed and never runs, `trap -` takes the listing away, and
	// the signal stays ignored throughout.
	TrapOverAnIgnoreOnEntryIsListedNotRun
	// TrapOverAnIgnoreOnEntryIsAnIgnore is ksh93: a handler is listed as the
	// ignore, `''`, and from the first `trap` that sets anything the ignore
	// stays listed, `trap -` included; a `trap -` before any is listed
	// lists nothing. The forked-boundary
	// version of the same answer is Semantics.ForkedTrapKeepsAnArrivedIgnore.
	TrapOverAnIgnoreOnEntryIsAnIgnore
	// TrapOverAnIgnoreOnEntryStands is bash 5.3: the ignore is listed from
	// the start, and nothing `trap` is asked to do changes that listing.
	TrapOverAnIgnoreOnEntryStands
)

func (a TrapOverAnIgnoreOnEntryAnswer) String() string {
	switch a {
	case TrapOverAnIgnoreOnEntryTakes:
		return "takes"
	case TrapOverAnIgnoreOnEntryIsListedNotRun:
		return "is listed, not run"
	case TrapOverAnIgnoreOnEntryIsAnIgnore:
		return "is an ignore"
	case TrapOverAnIgnoreOnEntryStands:
		return "stands"
	}
	return "unspecified"
}

// keepsTheIgnoreOnEntry reports whether this shell is still ignoring sig
// because the process was started ignoring it, whatever its trap table says.
// The caller holds s.mu.
func (r *Runner) keepsTheIgnoreOnEntry(s *signalState, name string, sig syscall.Signal) bool {
	return r.IgnoredOnEntry != nil && !r.Interactive && catchableSignal(sig) &&
		!s.entryIgnoreTaken[name] && r.IgnoredOnEntry(sig)
}

// trapOverAnIgnoreOnEntry is a top-level `trap` for a signal this shell
// still ignores because it was started ignoring it, and reports whether it
// has answered the command. When it has, the process's disposition is left
// alone: the ignore stays, and nothing subscribes, so neither the script nor
// another process can reach a handler, and a child still inherits the
// ignore. The caller holds s.mu. See Semantics.TrapOverAnIgnoreOnEntry.
func (r *Runner) trapOverAnIgnoreOnEntry(s *signalState, name string, sig syscall.Signal, body *string) bool {
	if !r.keepsTheIgnoreOnEntry(s, name, sig) {
		return false
	}
	switch r.sem().TrapOverAnIgnoreOnEntry {
	case TrapOverAnIgnoreOnEntryStands:
		// Listed from the start by listedTrapTable, and left as it is.
		return true
	case TrapOverAnIgnoreOnEntryIsAnIgnore:
		// A reset leaves the listing as it is: the ignore an earlier `trap`
		// listed stays listed, and one that nothing has listed stays
		// unlisted.
		if body != nil {
			s.traps[name] = ""
		}
		return true
	case TrapOverAnIgnoreOnEntryIsListedNotRun:
		if body == nil {
			delete(s.traps, name)
		} else {
			s.traps[name] = *body
		}
		return true
	}
	if s.entryIgnoreTaken == nil {
		s.entryIgnoreTaken = map[string]bool{}
	}
	s.entryIgnoreTaken[name] = true
	return false
}

// subshellTrapOverAnIgnoreOnEntry is what a subshell's `trap` sets, for a
// signal the shell above it still ignores because it was started ignoring
// it. A subshell has no disposition of its own here, so this is the listing
// alone, and it follows the shell's. Measured 2026-12-26 under a parent that
// ignores HUP:
//
//	(trap 'echo H' HUP; trap)
//
// lists the ignore in bash 5.3.20 and ksh93u+, and the handler in dash and
// zsh 5.9.3; with `trap - HUP` after the handler, bash and ksh93 still list
// the ignore, and `(trap - HUP; trap)` alone lists it in bash only.
func (r *Runner) subshellTrapOverAnIgnoreOnEntry(name string, sig syscall.Signal, body *string) *string {
	if r.IgnoredOnEntry == nil {
		return body
	}
	answer := r.sem().TrapOverAnIgnoreOnEntry
	if answer != TrapOverAnIgnoreOnEntryStands && answer != TrapOverAnIgnoreOnEntryIsAnIgnore {
		return body
	}
	s := r.sigs()
	s.mu.Lock()
	kept := r.keepsTheIgnoreOnEntry(s, name, sig)
	s.mu.Unlock()
	if !kept {
		return body
	}
	ignored := ""
	if body == nil {
		if action, set := r.traps[name]; answer == TrapOverAnIgnoreOnEntryStands || set && action == "" {
			return &ignored
		}
		return nil
	}
	return &ignored
}

// listedTrapTable is the trap table a listing reads: the one `trap` writes,
// and at the top level, in the dialect that lists an ignore the shell was
// started with, that ignore too.
func (r *Runner) listedTrapTable() map[string]string {
	t := r.trapTable()
	if r.traps != nil || r.IgnoredOnEntry == nil ||
		r.sem().TrapOverAnIgnoreOnEntry != TrapOverAnIgnoreOnEntryStands {
		return t
	}
	s := r.sigs()
	s.mu.Lock()
	defer s.mu.Unlock()
	var listed map[string]string
	for _, k := range knownSignals {
		if _, set := t[k.Name]; set || !r.keepsTheIgnoreOnEntry(s, k.Name, k.Sig) {
			continue
		}
		if listed == nil {
			listed = maps.Clone(t)
		}
		listed[k.Name] = ""
	}
	if listed == nil {
		return t
	}
	return listed
}
