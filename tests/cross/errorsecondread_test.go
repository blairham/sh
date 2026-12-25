// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// **ksh93 reads the subscript of `${x[sub]?}` and `${x[sub]:?}` a second time
// when the first evaluation named the bare element**, and refuses with the
// brackets as written when the second names any other; bash and zsh read it
// once. Measured 2026-12-25 under `-c` on ksh93u+ 2012-08-01, bash 5.3.20,
// bash 3.2.57 and zsh 5.9.3, with an EXIT trap printing `i` (#7197). Each
// row is the diagnostic's tail, or the output, and then `i`.
func TestTheErrorOperatorReadsABareSubscriptAgainInKsh(t *testing.T) {
	rows := []struct {
		src            string
		ksh, bash, zsh string
	}{
		{
			`i=0; : ${x[i++]:?}`,
			"x[i++]: parameter not set\ni=2\n",
			"x[i++]: parameter null or not set\ni=1\n",
			"x[i++]: parameter not set\ni=1\n",
		},
		{
			`i=0; : ${x[i++]?boom}`,
			"x[i++]: boom\ni=2\n", "x[i++]: boom\ni=1\n", "x[i++]: boom\ni=1\n",
		},
		{
			`i=-1; : ${x[++i]:?}`,
			"x[++i]: parameter not set\ni=1\n",
			"x[++i]: parameter null or not set\ni=0\n",
			"x[++i]: parameter not set\ni=0\n",
		},
		{
			`x=(a b c); i=0; echo ${x[i++]:?}`,
			"x[i++]: parameter not set\ni=2\n", "a\ni=1\n", "x[i++]: parameter not set\ni=1\n",
		},
		// The controls: the first evaluation landing elsewhere, a second read
		// landing on the bare element again, a substitution that runs once,
		// and the `-` operator.
		{`x=(a b c); i=1; echo ${x[i++]?}`, "b\ni=2\n", "b\ni=2\n", "a\ni=2\n"},
		{
			`i=0; : ${x[i]:?}`,
			"x: parameter not set\ni=0\n",
			"x[i]: parameter null or not set\ni=0\n",
			"x[i]: parameter not set\ni=0\n",
		},
		{
			`i=0; : ${x[$((i++))]:?}`,
			"x: parameter not set\ni=1\n",
			"x[$((i++))]: parameter null or not set\ni=1\n",
			"x[$((i++))]: parameter not set\ni=1\n",
		},
		{`x=(a b c); i=0; echo ${x[i++]:-d}`, "a\ni=1\n", "a\ni=1\n", "d\ni=1\n"},
	}
	for _, c := range rows {
		for name, want := range map[string]string{"ksh": c.ksh, "bash": c.bash, "zsh": c.zsh} {
			out, _, err := presets[name].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString},
				`trap 'echo "i=$i"' EXIT; `+c.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if got := afterTheSpeaker(out); got != want {
				t.Errorf("%s: %s: got %q, want %q", name, c.src, got, want)
			}
		}
	}
}

// afterTheSpeaker drops the shell's name and location from the front of a
// diagnostic line, so a row compares what the refusal says.
func afterTheSpeaker(out string) string {
	lines := strings.SplitAfter(out, "\n")
	for i, l := range lines {
		if j := strings.LastIndex(l, ": x"); j >= 0 {
			lines[i] = l[j+2:]
		}
	}
	return strings.Join(lines, "")
}
