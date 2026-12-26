// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// InteractivePipeAnswer is what an untrapped SIGPIPE does to an interactive
// shell. See Semantics.InteractivePipe.
type InteractivePipeAnswer int

const (
	// InteractivePipeUnspecified is no answer, and is read as the default
	// action, which is what this package did before the question was asked.
	InteractivePipeUnspecified InteractivePipeAnswer = iota
	// InteractivePipeKills is bash, ksh93, dash and BusyBox ash: the shell
	// dies of it, as a shell that is not interactive does in every column.
	InteractivePipeKills
	// InteractivePipeIgnoredAtATerminal is zsh: a shell that holds a terminal
	// — on standard input or output, or as its controlling terminal — does
	// nothing at all with it, and one that holds none ends at the
	// signal's number the way `exit` would, running its EXIT trap and exit
	// hook on the way.
	InteractivePipeIgnoredAtATerminal
)

func (a InteractivePipeAnswer) String() string {
	switch a {
	case InteractivePipeKills:
		return "kills"
	case InteractivePipeIgnoredAtATerminal:
		return "ignored at a terminal"
	}
	return "unspecified"
}

// pipeName is the name an untrapped SIGPIPE is asked about under.
const pipeName = "PIPE"

// interactivePipe reports what an untrapped SIGPIPE does to this shell, in
// the dialect where an interactive shell does not die of one: ignored says
// it does nothing, exits that it ends at the signal's number as `exit` would.
// Both false where it dies of it. Read rather than asked, as InteractiveAlarm
// is: a signal arriving is not the place to refuse a script.
func (r *Runner) interactivePipe() (ignored, exits bool) {
	if !r.Interactive || r.sem().InteractivePipe != InteractivePipeIgnoredAtATerminal {
		return false, false
	}
	// The terminal `$TTY` names, controlling terminal included and standard
	// error not: see heldTerminal for the measurement (#7741).
	if _, _, held := r.heldTerminal(); held {
		return true, false
	}
	return false, true
}
