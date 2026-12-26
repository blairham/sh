// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// Two more stores that reach setVar with nothing for its road to do: an
// arithmetic store into an ordinary name or an ordinary integer, and a `for`
// loop's variable.
//
// `(( n = n | 4 ))`, `(( i++ ))`, `for line in "${list[@]}"`: storePlace and
// the loop each answer their own questions first, and then hand the text to
// setVar, whose road is the one a bare assignment takes and asks about thirty
// questions about the name. Every one of them answers "nothing to do" for a
// name storesPlainly accepts; the plain store in interp/plainstore.go already
// leans on that for `x=0`. What is left is the store itself: the held
// environment copy let go, the scope lint where it is on, and the value put.
// Each caller then does what it did after setVar — writePlace marks an
// arithmetic store for allexport, the loop marks its name by its own axis.
//
// F-Sy-H's highlighter makes some seventy arithmetic stores a call on its
// non-git buffers, nearly all into its own `integer` locals, and walks loops
// of a few dozen passes on the git ones (#6423).
//
// **The integer attribute** adds attributeFolded's fold, which for the text
// an arithmetic store hands over is a round trip. The text is a decimal
// numeral the evaluator wrote, so the fold learns no base from it (there is no
// radix in it, and the name has none to keep), reads it back as the same
// number, and writes that number out in base ten, which is the text it was
// handed. The conditions are the fold's, read from its code:
//   - no output format: a `[#16]` answer is not decimal, and the fold parses
//     it back;
//   - a machine integer and not a float, whose text an integer name folds to
//     its whole part;
//   - no base on the name, which would render the number in it.
//
// The most negative integer needs no condition of its own: its numeral is a
// minus in front of a number one past the largest, and the fold reads it back
// to the same number all the same, and the differential test named below stores it
// both ways and compares.
//
// A loop's value is any text at all, so the loop takes only names with no
// attribute, where the fold does nothing.
//
// **The loop's hidden-kind watch** is skipped with the road. setLoopName
// starts one around its store so that a pass retyping a hidden name forgets
// the hide (storeForgetsARetypedHide). A watch records only a name carrying
// the hide attribute, which storesPlainly refuses, so for a name it accepts
// the watch starts, records nothing and ends having changed nothing — and it
// allocated a closure on every pass.
//
// Two tests stand against a question added tomorrow:
// TestAPlainArithStoreAnswersAsTheFullRoadDoes runs a script over each of
// these states with the routes on and off and requires the same output, and
// TestTheFullRoadOfAnAssignmentIsTheOneThePlainStoreWasCheckedAgainst lists
// what setVarAs and attributeFolded reach, so a change to either fails it.

// plainArithStoreShortcut switches both routes on. A variable so a test can
// run the same script with every such store taking the full road.
var plainArithStoreShortcut = true

// storedArithPlainly makes the store storePlace's tail would make through
// setVar, where every question on that road answers "nothing to do", and
// reports whether it did. text is formatArith(v).
func (r *Runner) storedArithPlainly(name, text string, v arithNum) bool {
	if !plainArithStoreShortcut || r.arithOutput != nil || v.float || v.wide {
		return false
	}
	if !r.storesPlainly(name, attrInteger|plainStoreClears) || r.integerBaseNamed(name) != 0 {
		return false
	}
	r.plainArithStores++
	r.putPlainly(name, text)
	return true
}

// storedLoopNamePlainly is the same for a loop's variable, which takes any
// text and so takes only a name with no attribute to fold it through.
func (r *Runner) storedLoopNamePlainly(name, value string) bool {
	if !plainArithStoreShortcut || !r.storesPlainly(name, plainStoreClears) {
		return false
	}
	r.plainLoopStores++
	r.putPlainly(name, value)
	return true
}

// putPlainly is what setVarAs does for a name storesPlainly accepted, in the
// order it does it.
func (r *Runner) putPlainly(name, value string) {
	r.releaseEnvCopy(name)
	if !r.scopeWarningsAreOff() {
		r.warnAboutTheScope(name, scopeWarningScalar)
	}
	r.attrClear(name, attrDeclaredEmpty)
	r.varsPut(name, value)
}

// plainStoreClears is the one attribute a plain store takes a name with and
// takes off it: the mark a valueless declaration leaves where it set the name
// to the empty string (Runner.declareEmpty). Nothing on setVarAs's road reads
// it; the road clears it, after the questions and before the store, and the
// plain stores clear it in the same place. Without it the first store after
// every `local x` took the full road — about seventy of them in each of
// F-Sy-H's git highlight calls (#6423).
//
// Passed to storesPlainly as an attribute the caller deals with itself, which
// is what that argument is for. A valueless redeclaration passes it too and
// leaves the mark alone: the full road clears it in setVarAs and the
// declaration sets it again straight after, so the two end in the same state
// — and where the declaration does not set it again (an owned standing
// empty), declarationOwnsTheStandingEmpty has already cleared it.
const plainStoreClears = attrDeclaredEmpty
