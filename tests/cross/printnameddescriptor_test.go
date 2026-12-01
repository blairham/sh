// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import "testing"

// TestAWriteToANamedDescriptorSaysOnlyTheBuiltinsSentence: `print -u N`
// writing past the file-size limit says the builtin's sentence and not the
// shell's sentence for the stream it found. That one is about the standard
// output a builtin writes to without being told, so a plain `print` over the
// same stream says both, and so does `echo` (#7229). Measured 2026-12-01 on zsh
// 5.9.2 with XFSZ ignored under `ulimit -f 1`: `exec 1>f; print -u1 …`,
// `exec 4>f; print -u4 …` and `print -u4 … 4>f` each write only
// `zsh:print:1: write error: file too large`, and `exec 1>f; print …` writes
// that and then `zsh:1: write error: file too large`, at 1 throughout.
func TestAWriteToANamedDescriptorSaysOnlyTheBuiltinsSentence(t *testing.T) {
	const builtin = "zsh:print:1: write error: file too large\n"
	const stream = "zsh:1: write error: file too large\n"
	for _, c := range []struct{ name, src, want string }{
		{"-u1", `trap '' XFSZ; print -u1 -r -- x; echo "after=$?" >&2`, builtin + "after=1\n"},
		{"-u4 onto it", `trap '' XFSZ; exec 4>&1; print -u4 -r -- x; echo "after=$?" >&2`, builtin + "after=1\n"},
		{
			"a later plain print", `trap '' XFSZ; print -u1 -r -- x; print -r -- x; echo "after=$?" >&2`,
			builtin + builtin + stream + "after=1\n",
		},

		// The controls: the standard output a builtin was not told about.
		{"a plain print", `trap '' XFSZ; print -r -- x; echo "after=$?" >&2`, builtin + stream + "after=1\n"},
		{
			"echo", `trap '' XFSZ; echo x; echo "after=$?" >&2`,
			"zsh:echo:1: write error: file too large\n" + stream + "after=1\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := pastTheFileSizeLimit(t, "zsh", c.src); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
