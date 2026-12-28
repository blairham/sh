// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// SetArithmeticNumber gives a name a number that arithmetic reads in place of
// its value, until the name is unset.
//
// One dialect's version parameter is the case. Its text names the release
// and is not a number, and arithmetic reads it as the release date instead,
// which is how a script checks the version. Measured 2026-12-28 on ksh93u+
// 2012-08-01, under `-c` and from a script file, five runs a row:
//
//	echo $((.sh.version))                       20120801
//	.sh.version=7; echo $((.sh.version))        20120801
//	x=.sh.version; echo $((x))                  20120801
//	v=${.sh.version}; echo $((v))               arithmetic syntax error
//	KSH_VERSION=3; echo $((KSH_VERSION))        20120801
//	unset .sh.version; .sh.version=5; $((…))    5
//
// So **the name decides, until it is unset**. Assigning a new value does not
// change the number, and neither does a local of the name. Reaching the name
// through a reference or through another name's value is still reaching the
// name. A copy of the text is just text. Once the name is unset, it is an
// ordinary variable again (#8024).
func (r *Runner) SetArithmeticNumber(name string, n int) {
	if r.arithNumbers == nil {
		r.arithNumbers = map[string]int{}
	}
	r.arithNumbers[name] = n
}

// arithNumberOf is the number arithmetic reads for a name, if the name has
// one. A reference is followed first, because reaching the name through one
// is reaching the name.
func (r *Runner) arithNumberOf(name string) (int, bool) {
	if len(r.arithNumbers) == 0 {
		// Every shell but one, and every name in that one but one.
		return 0, false
	}
	n, ok := r.arithNumbers[r.throughNameref(name)]
	return n, ok
}
