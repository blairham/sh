// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// **ksh93 stores `${x[sub]:=word}` where its read landed**, reading a
// subscript that named the bare element a second time and refusing a second
// answer that names any other with `bad substitution`; bash and zsh evaluate
// the subscript again for the store. And ksh93's aimed `:?` calls an element
// it does not aim at null. Measured 2026-12-25 under `-c` on ksh93u+
// 2012-08-01, bash 5.3.20 and zsh 5.9.3, with an EXIT trap printing `i` and
// the elements at 1 and 2 (#7652). Each row is the output, or the
// diagnostic's tail, and then the trap's line.
func TestTheAssignOperatorStoresWhereTheReadLandedInKsh(t *testing.T) {
	rows := []struct {
		src            string
		ksh, bash, zsh string
	}{
		{
			`i=1; echo ${x[i++]:=v}`,
			"v\ni=2 [v] []\n", "v\ni=3 [] [v]\n", "v\ni=3 [] [v]\n",
		},
		{
			`i=0; echo ${x[i++]:=v}`,
			"${x[i++]:=v}: bad substitution\ni=2 [] []\n", "v\ni=2 [v] []\n", "v\ni=2 [v] []\n",
		},
		{
			`x=(a b c); i=0; echo ${x[i++]:=v}`,
			"${x[i++]:=v}: bad substitution\ni=2 [b] [c]\n", "a\ni=1 [b] [c]\n", "v\ni=2 [v] [b]\n",
		},
		{
			`i=-1; echo ${x[++i]=v}`,
			"${x[++i]=v}: bad substitution\ni=1 [] []\n", "v\ni=1 [v] []\n", "v\ni=1 [v] []\n",
		},
		{
			`: ${x[3]:?}`,
			"x: parameter null\ni= [] []\n",
			"x[3]: parameter null or not set\ni= [] []\n",
			"x[3]: parameter not set\ni= [] []\n",
		},
		{
			`i=3; : ${x[i]:?}`,
			"x: parameter null\ni=3 [] []\n",
			"x[i]: parameter null or not set\ni=3 [] []\n",
			"x[i]: parameter not set\ni=3 [] []\n",
		},
		// The control: the bare element of a name with no value.
		{
			`: ${x[0]:?}`,
			"x: parameter not set\ni= [] []\n",
			"x[0]: parameter null or not set\ni= [] []\n",
			"x[0]: parameter not set\ni= [] []\n",
		},
	}
	for _, c := range rows {
		for name, want := range map[string]string{"ksh": c.ksh, "bash": c.bash, "zsh": c.zsh} {
			out, _, err := presets[name].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString},
				`trap 'echo "i=$i [${x[1]-}] [${x[2]-}]"' EXIT; `+c.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if got := afterTheSpeaker(fromTheExpansion(out)); got != want {
				t.Errorf("%s: %s: got %q, want %q", name, c.src, got, want)
			}
		}
	}
}

// fromTheExpansion drops the shell's name and location from the front of a
// bad-substitution line, which names the expansion rather than a parameter.
func fromTheExpansion(out string) string {
	lines := strings.SplitAfter(out, "\n")
	for i, l := range lines {
		if j := strings.Index(l, ": ${"); j >= 0 && strings.HasSuffix(l, "bad substitution\n") {
			lines[i] = l[j+2:]
		}
	}
	return strings.Join(lines, "")
}
