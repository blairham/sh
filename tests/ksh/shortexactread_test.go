// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAShortExactReadAtTheEndGivesBackWhatItTook: a `read -N` that comes up
// short at the end of its input leaves its name empty and gives what it took
// back. On a regular file the bytes go back to the file, so every later
// reader has them; on a pipe the next `read` of the number has them (#7220).
// Measured 2026-12-01 on ksh93u+ 2012-08-01, `-c`, every row, with `f`
// holding `ab`. See interp.Semantics.ReadExactCountShortAtTheEndKeepsWhatItTook.
func TestAShortExactReadAtTheEndGivesBackWhatItTook(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		// The issue's own rows.
		{
			"a pipe",
			`printf ab | { read -r -N 4 l; echo st=$? "l=[$l]"; read -r m; echo st=$? "m=[$m]"; }`,
			"st=1 l=[]\nst=1 m=[ab]\n",
		},
		{
			"a file",
			`exec 3<f; read -r -N 4 -u3 l; echo st=$? "l=[$l]"; read -r -u3 m; echo st=$? "m=[$m]"`,
			"st=1 l=[]\nst=1 m=[ab]\n",
		},

		{
			"a count of one twice",
			`exec 3<f; read -r -N 4 -u3 l; read -r -N 1 -u3 m; read -r -N 1 -u3 n; echo "[$m][$n]"`,
			"[a][b]\n",
		},
		{"split into fields", `printf "a b" | { read -r -N 4 l; read -r x y; echo "[$x][$y]"; }`, "[a][b]\n"},
		{"given back to the file", `exec 3<f; read -r -N 4 -u3 l; cat <&3`, "ab"},
		{"a copy of the number", `exec 3<f; read -r -N 4 -u3 l; exec 4<&3; read -r -u4 m; echo "[$m]"`, "[ab]\n"},
		{"an append after it", `exec 3<f; read -r -N 4 -u3 l; printf cd >> f; read -r -u3 m; echo "[$m]"`, "[abcd]\n"},
		{"once only", `exec 3<f; read -r -N 4 -u3 l; read -r -u3 m; read -r -u3 n; echo st=$? "[$m][$n]"`, "st=1 [ab][]\n"},
		{"not to a pipe's next reader", `printf ab | { read -r -N 4 l; cat; echo "|st=$?"; }`, "|st=0\n"},
		{"short again", `printf ab | { read -r -N 4 l; read -r -N 4 m; read -r n; echo "[$m][$n]"; }`, "[][ab]\n"},

		// The controls. A full count keeps its bytes, and an empty input has
		// nothing to give back.
		{"a full count", `exec 3<f; read -r -N 2 -u3 l; read -r -u3 m; echo "[$l][$m]"`, "[ab][]\n"},
		{"nothing at all", `printf "" | { read -r -N 4 l; echo st=$? "[$l]"; read -r m; echo "[$m]"; }`, "st=1 []\n[]\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "f"), []byte("ab"), 0o600); err != nil {
				t.Fatal(err)
			}
			if out, st := runKsh(t, dir, "PATH=/usr/bin:/bin; "+c.src); out != c.want || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.want)
			}
		})
	}
}
