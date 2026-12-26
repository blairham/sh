// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"regexp"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **A job starting unmarks the jobs that had already finished** —
// interp.Semantics.AJobStartingUnmarksTheFinishedOnes (#7723). Whether the
// job had ended when the later job started decides, not whether it has ended
// by the `jobs`. The first two rows hold "ended by the listing" fixed and
// differ only in that.
//
// A job's end is awaited by polling `kill -0` until it is gone, then a
// foreground `/usr/bin/true`, rather than by a fifo or a timer. Measured
// 2026-12-26 under `-c` on GNU bash 5.3.20 with these very scripts, three
// runs each. Before this change the first row listed `[1]-` and the third
// listed `[2]-`.
func TestAJobStartingUnmarksTheFinishedOnes(t *testing.T) {
	const gone = `until ! kill -0 $p 2>/dev/null; do :; done; /usr/bin/true; `
	const k = `/bin/sh -c 'until [ -e go ]; do :; done; exit 1'`
	spaces := regexp.MustCompile(`  +`)
	for _, c := range []struct{ name, src, want string }{
		{
			"ended before the next started",
			`/usr/bin/false & p=$!; ` + gone + `/bin/sleep 5 & jobs; kill $!`,
			"[1] Exit 1 /usr/bin/false\n[2]+ Running /bin/sleep 5 &\n",
		},
		{
			"ended after the next started",
			k + ` & p=$!; /bin/sleep 5 & : >go; ` + gone + `jobs; kill $!`,
			"[1]- Exit 1 " + k + "\n[2]+ Running /bin/sleep 5 &\n",
		},
		{
			"two ended before the next",
			`/usr/bin/false & p=$!; ` + gone + `/usr/bin/true & p=$!; ` + gone + `/bin/sleep 5 & jobs; kill $!`,
			"[1] Exit 1 /usr/bin/false\n[2] Done /usr/bin/true\n[3]+ Running /bin/sleep 5 &\n",
		},
		{
			"the newest finished keeps the plus",
			`/usr/bin/false & p=$!; ` + gone + `/bin/sleep 5 & q=$!; /usr/bin/true & p=$!; ` + gone + `jobs; kill $q`,
			"[1] Exit 1 /usr/bin/false\n[2]- Running /bin/sleep 5 &\n[3]+ Done /usr/bin/true\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _, err := preset.Combined(t, dialecttest.Base{
				Env: []string{"PATH=/usr/bin:/bin"}, Dir: t.TempDir(),
			}, c.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if got := spaces.ReplaceAllString(out, " "); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
