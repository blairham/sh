// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"os"
	"path/filepath"
	"testing"
)

// A value holding U+FDEE or U+FDEC — the code points pendingMark and
// headTokenMark are spelled in — is the value's own text wherever it is
// expanded. Read as a deferred `:s` replacement, `a\ufdee(cmd)b` ran `cmd`
// on every expansion of it and came to `ab`, and U+FDEC was dropped. The rows
// hold the value fixed and move only where it is expanded (#7602).
func TestAValueHoldingAPendingMarkIsText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, value string }{
		{"U+FDEE before a command substitution", "a\uFDEE(echo ran)b"},
		{"U+FDEE before a name", "a\uFDEEb"},
		{"U+FDEC", "a\uFDECb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := filepath.Join(t.TempDir(), "v")
			if err := os.WriteFile(f, []byte(tc.value+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			src := `read -r x <'` + f + `'; echo "$x"; echo $x; y=$x; echo "$y"; z="<$x>"; echo "$z"`
			out, _ := runGrammar(t, src, nil, nil)
			want := tc.value + "\n" + tc.value + "\n" + tc.value + "\n<" + tc.value + ">\n"
			if out != want {
				t.Errorf("got %q, want %q", out, want)
			}
		})
	}
}
