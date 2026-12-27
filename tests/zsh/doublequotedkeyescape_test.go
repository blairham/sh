// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A double-quoted associative key keeps its quotes, so the escapes inside
// them come back as well. Which escapes come back is decided by the escaped
// character, and the set is the same one that decides for an unquoted key.
// Measured 2026-12-26 on zsh 5.9.3 under `-f` and `LC_ALL=C`, from a script
// file, listing every key in `(o)` order: the backslash before `"` stays and the one before `]` or `(`
// goes. Here `"q\"X"` came out as `"q"X"`, and `"a]b"` as `"a\]b"` (#7803).
// A search operand is rendered the same way and keeps every escape it was
// given: with `"a\"b"` and `"a"b"` both in the array, zsh finds the first, and
// ours found the second. The control is a key read back by the spelling that
// stored it, which agreed before this change and still does.
func TestADoubleQuotedKeyKeepsTheEscapesItWasWrittenWith(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src, want string }{
		{
			"stored keys",
			`typeset -A h; b=X; h["q\"$b"]=1; h["a\]b"]=1; h["a\(b"]=1; h["a\*b"]=1; ` +
				`h["a\\\\b"]=1; h["a\\\(b"]=1; h["a\\\"b"]=1; h["\$b\"$b"]=1; h["a\}b"]=1; ` +
				`for k in ${(ok)h}; do print -r -- "$k"; done`,
			`"$b\"X"` + "\n" + `"a(b"` + "\n" + `"a\(b"` + "\n" + `"a\*b"` + "\n" +
				`"a\\"b"` + "\n" + `"a\\b"` + "\n" + `"a]b"` + "\n" + `"a}b"` + "\n" + `"q\"X"` + "\n",
		},
		{
			"control: read back by the same spelling",
			`typeset -A h; b=X; h["q\"$b"]=1; h["a\]b"]=2; print -r -- ${h["q\"$b"]} ${h["a\]b"]}`,
			"1 2\n",
		},
		{
			"a search operand keeps the escaped quote",
			`a=(x 'a"b' '"a\"b"' '"a"b"'); print ${a[(i)"a\"b"]}`,
			"3\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runZsh(t, t.TempDir(), tc.src); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
