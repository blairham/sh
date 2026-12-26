// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The subject of an expansion that writes marks is the value's own text even
// when it holds the code points those marks are spelled in. A subject
// `a\ufdee(cmd)b` under `${s:s/a/$b/}` ran `cmd`. A subject holding U+FDEF
// under `${s:s/x/?/}`, or a value holding it in a `${(q):-…}` operand, opened
// a glob qualifier that ran on the files it matched. zsh 5.9.2 under `-f`
// runs neither: the first prints `Q\ufdee(cmd)b`, and the qualifier is text
// in the other two (#7602).
func TestAMarkedSubjectHoldingMarkCodePointsIsText(t *testing.T) {
	t.Parallel()
	const qualifier = "\uFDEF*\uFDEF(e:REPLY=RAN:\uFDEF)"
	for _, tc := range []struct{ name, value, src string }{
		{"a deferred replacement", "a\uFDEE(echo FIRED)b", `b=Q; print -r -- ${s:s/a/$b/}`},
		{"a live replacement", "x" + qualifier, `print -r -- ${s:s/x/?/}`},
		{"a flag group's operand", qualifier, `print -r -- ${(q):-a$s}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for f, body := range map[string]string{"v": tc.value + "\n", "xay": "", "xby": "", "axay": ""} {
				if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, _ := runZsh(t, dir, "IFS= read -r s <v; "+tc.src)
			// Run, the command's output stands in the value's place and the
			// qualifier's text is gone, so either word appears without the
			// text around it.
			if strings.Contains(got, "FIRED") && !strings.Contains(got, "echo FIRED") ||
				strings.Contains(got, "RAN") && !strings.Contains(got, "REPLY=RAN") {
				t.Errorf("the value ran: %q", got)
			}
			if !strings.Contains(got, "\uFDEE") && !strings.Contains(got, "\uFDEF") {
				t.Errorf("the value lost its code points: %q", got)
			}
		})
	}
	// Control: the same constructs over a value without them still write
	// their marks, so the replacement defers and the pattern character stays
	// live.
	dir := t.TempDir()
	for _, f := range []string{"xay", "xby"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := runZsh(t, dir, `s=xQy; b=W; c=xa.y; print -r -- ${s:s/Q/?/} ${(q):-xa*} ${(U)c:s/a/$b/}`)
	if want := "xay xby xay X.Y\n"; got != want {
		t.Errorf("control: got %q, want %q", got, want)
	}
}
