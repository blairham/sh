// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// A quoted slice of a whole array read through a name reference slices the
// array the reference names, field by field, exactly as a slice of that array
// does. The reference decides: whether the name it reads holds a list, not
// whether the reference itself does.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, identical every
// run (#7856). This shell sliced the characters of the joined value, so
// `"${k[@]:4}"` was `r s t u`, and unquoted it split that into four fields;
// at offset 1 the split happened to give bash's answer back.
func TestASliceThroughAReferenceSlicesTheArray(t *testing.T) {
	const b = `b=(p q r s t u); declare -n k=b; `
	for _, c := range []struct{ name, src, want string }{
		{"offset", b + `printf '[%s]' "${k[@]:1}"`, "[q][r][s][t][u]"},
		{"later offset", b + `printf '[%s]' "${k[@]:4}"`, "[t][u]"},
		{"offset and length", b + `printf '[%s]' "${k[@]:2:2}"`, "[r][s]"},
		{"star joins the slice", b + `printf '[%s]' "${k[*]:1}"`, "[q r s t u]"},
		{"negative offset", b + `printf '[%s]' "${k[@]: -2}"`, "[t][u]"},
		{"a chain of references", b + `declare -n kk=k; printf '[%s]' "${kk[@]:2}"`, "[r][s][t][u]"},
		{"a local reference", `f(){ local -n z=$1; printf '[%s]' "${z[@]:1}"; }; b=(p q r); f b`, "[q][r]"},
		{
			"a sparse array counts its subscripts",
			`b=([0]=p [5]=q [9]=r); declare -n k=b; printf '[%s]' "${k[@]:5}" "${k[@]:1:1}"`,
			"[q][r][q]",
		},
		{"unquoted", b + `printf '[%s]' ${k[@]:4}`, "[t][u]"},
		// Controls: a reference to a scalar still slices its characters, and
		// the array itself was right all along.
		{"a reference to a scalar", `m=xyz; declare -n j=m; printf '[%s]' "${j[@]:1}"`, "[yz]"},
		{"the array itself", b + `printf '[%s]' "${b[@]:4}"`, "[t][u]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, st := runBash(t, t.TempDir(), c.src)
			if out != c.want || st != 0 {
				t.Errorf("%s\n got %q (status %d)\nwant %q", c.src, out, st, c.want)
			}
		})
	}
}
