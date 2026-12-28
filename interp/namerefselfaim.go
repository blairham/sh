// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// refusedAsASelfAimWithNowhereToReferTo refuses a value that aims an unaimed
// reference at its own name, and reports whether it did, where there is no
// local scope for the reference to refer out of: the top level, or a
// POSIX-form function no `function` body called.
//
// **Whether a local scope exists here decides**, the same split the
// declaration spelling draws in namerefDeclaration (#7950), and asked of the
// same dialect: the one that refuses a reference reaching itself. Measured
// 2026-12-27 on ksh93u+ 2012-08-01 from script files, five runs a row, every
// run identical (#7964):
//
//	typeset -n z; z=z                         z: invalid self reference, the
//	                                          shell ends at 1
//	typeset -n z; typeset z=z / z+=z / export z=z / for z in z
//	                                          the same, spoken as the shell
//	typeset -n z; typeset -n y=z; y=z         the same: y aims z at itself
//	typeset -n z; (z=z); echo sub=$?          the refusal, and sub=1
//	typeset -n z; eval z=z; echo st=$?        the refusal, and st=1
//	f() { typeset -n x; x=x; }; f             the refusal, the shell ends
//	function g { f; }; f() { ... }; g         taken: g's scope is local
//	typeset -n z; function f { z=z; }; f      taken: f's scope is local
//	typeset -n z; z='z[1]'                    taken: an element of itself
//
// bash 5.3.20 takes the bare spelling with a `circular name reference`
// warning, which is Semantics.NamerefCycleIsRefused's other answer.
func (r *Runner) refusedAsASelfAimWithNowhereToReferTo(name, value string) bool {
	if value != name || r.outermostScopeHolding(name) != nil {
		// Some call holds the reference as a local, so there is a name outside
		// it to refer to. That is a `function` body's own, and also a
		// POSIX-form body's when a `function` body runs it, since `typeset`
		// declares into that body's scope: measured with `function g { f; }`.
		return false
	}
	if !r.ask(r.sem().NamerefCycleIsRefused, "a name reference that reaches itself") {
		return false
	}
	// Spoken as the shell whatever made the write, as the refusal of a
	// global's local aim is: `typeset z=z` is `line 1: z: …` with no
	// builtin's name, measured.
	r.DiagnoseAsTheShellf("%s\n", Wording(r.diag().NamerefSelfReference,
		"%[1]s: invalid self reference", name))
	r.assignFailed = true
	r.fatalQuiet()
	return true
}
