// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"os"
	"path/filepath"
	"testing"
)

// A value holding U+FDEF or U+FDED — the code points liveMark and equalsMark
// are spelled in — is the value's own text wherever it is expanded. Read as
// marks, U+FDEF left the character after it live, so a value could open a
// glob qualifier that runs a command on an unquoted `$x`, and U+FDED at the
// head of a field read the rest as `=cmd`. zsh 5.9.2 under `-f` prints every
// one of these values back as it was read (#7602). The controls are the same
// constructs written in the source, which keep their meaning.
func TestAValueHoldingALiveOrEqualsMarkIsText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, value, src, want string }{
		{
			"U+FDEF before a glob qualifier",
			"x\uFDEF*\uFDEF(e:REPLY=ran:\uFDEF)",
			`echo $x; echo "$x"; a=($x); echo ${#a}`,
			"x\uFDEF*\uFDEF(e:REPLY=ran:\uFDEF)\nx\uFDEF*\uFDEF(e:REPLY=ran:\uFDEF)\n1\n",
		},
		{
			"U+FDEF before a pattern character",
			"x\uFDEF?y",
			`echo $x; [[ xay == "$x" ]] && echo matched; echo done`,
			"x\uFDEF?y\ndone\n",
		},
		{
			"U+FDED before an equals",
			"\uFDED=nosuchcmd",
			`echo $x; echo "$x"; for i in $x; do echo $i; done`,
			"\uFDED=nosuchcmd\n\uFDED=nosuchcmd\n\uFDED=nosuchcmd\n",
		},
		{
			"control: the constructs written in the source",
			"",
			`print -n >xay; print -n >xby; s=xQy; echo ${s:s/Q/?/} ${${s:s/Q/?/}}; ` +
				`echo ${(q):-=}nosuchcmd`,
			"xay xby xay xby\nzsh:1: nosuchcmd not found\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "v"), []byte(tc.value+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"xay", "xby"} {
				if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, _ := runZsh(t, dir, "read -r x <v; "+tc.src)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
