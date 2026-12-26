// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import "os"

// controllingTerminalPath is the name every process reaches its own
// controlling terminal by, whatever device that terminal is.
const controllingTerminalPath = "/dev/tty"

// controllingTerminalName is interp.Runner.ControllingTerminal for a shell that is
// the process: whether `/dev/tty` opens, and that name where it does.
//
// The answer is the path and not the device behind it, which is measured:
// zsh 5.9.3 under `script -q /dev/null`, with standard input on the null
// device and standard output and error on a file, reports `$TTY` as
// `/dev/tty` rather than the pseudo-terminal's own name, and empty with no
// controlling terminal at all (#7741). Opened and closed again rather than
// held, so a session that loses its terminal is not answered from a stale
// descriptor. Outside the policy gate for the reason controllingTerminal in
// foreground_unix.go gives: the path is fixed here, never by a script, and
// nothing is read through it.
func controllingTerminalName() (string, bool) {
	f, err := os.Open(controllingTerminalPath)
	if err != nil {
		return "", false
	}
	_ = f.Close()
	return controllingTerminalPath, true
}
