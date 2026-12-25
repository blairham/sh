// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// **A subscript with blanks in it is evaluated as often as one without.**
// Measured 2026-12-25 under `-c` on bash 5.3.20, bash 3.2.57, ksh93u+
// 2012-08-01 and zsh 5.9.3, with an EXIT trap printing `i`. The rows hold the
// arithmetic fixed and move only the blanks; the `:?` rows are ksh93's second
// read of a bare subscript, which needs the first read's number and names
// the subscript as written (#7649, #7197).
func TestASpacedSubscriptIsReadOnce(t *testing.T) {
	rows := []struct {
		src            string
		ksh, bash, zsh string
	}{
		{`x=(a b c); i=0; echo ${x[i++]:-d}`, "a\ni=1\n", "a\ni=1\n", "d\ni=1\n"},
		{`x=(a b c); i=0; echo ${x[ i++ ]:-d}`, "a\ni=1\n", "a\ni=1\n", "d\ni=1\n"},
		{`x=(a b c); i=0; echo ${x[ i++ ]-d}`, "a\ni=1\n", "a\ni=1\n", "d\ni=1\n"},
		{
			`i=0; : ${x[ i++ ]:?}`,
			"x[ i++ ]: parameter not set\ni=2\n",
			"x[ i++ ]: parameter null or not set\ni=1\n",
			"x[ i++ ]: parameter not set\ni=1\n",
		},
		{
			`i=0; : ${x[i++]:?}`,
			"x[i++]: parameter not set\ni=2\n",
			"x[i++]: parameter null or not set\ni=1\n",
			"x[i++]: parameter not set\ni=1\n",
		},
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
