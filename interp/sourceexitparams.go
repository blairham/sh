// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// exitKeepsTheFilesOperands reports that a sourced file is being left by an
// `exit` that ends the shell, in the dialect that leaves the file's own
// operands standing for the EXIT trap to read. See
// Semantics.ExitLeavesASourcedFilesOperands.
func (r *Runner) exitKeepsTheFilesOperands() bool {
	return r.ctl == controlExit &&
		r.ask(r.sem().ExitLeavesASourcedFilesOperands, "`exit` leaving a sourced file's operands for the EXIT trap")
}
