// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A field with quoted bytes in it skips the glob stage when nothing in it is
// pattern syntax (#6423), and these rows hold the edge of that shortcut: a
// quoted pattern byte stays text, and an unquoted one beside quoted text
// still globs. The directory holds names that every quoted spelling below
// would match if its quoting were lost, so a shortcut that admitted too much
// prints a filename where the text belongs, or the text where a filename
// belongs.
//
// Measured 2026-12-27 against zsh 5.9.3 (aarch64-apple-darwin27.2.0), `zsh -f`
// on each line, in a directory holding exactly these four names.
func TestAQuotedFieldGlobsOnlyWhereItIsUnquoted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, n := range []string{"ab", "a b", "a#", "x?y"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, src, want string }{
		{"quoted pattern bytes are text", `print -r -- "a*" "a?" "x?y" "a[b]" "a(b)"`, "a* a? x?y a[b] a(b)\n"},
		{"quoted text with a space is itself", `print -r -- "a b" "a @b" "A b"`, "a b a @b A b\n"},
		{"an unquoted star beside quoted text globs", `print -r -- "a "* "a"#*`, "a b a#\n"},
		{"and beside a quoted expansion", `v='a b'; print -r -- "$v"* "$v"`, "a b a b\n"},
		{"a quoted escape is text", `print -r -- "q\*r" "c\d"`, `q\*r c\d` + "\n"},
		{"extendedglob bytes quoted stay text", `setopt extendedglob; print -r -- "a#" "^a" "a~b"`, "a# ^a a~b\n"},
		// The control: the same bytes unquoted are a pattern here.
		{"unquoted, the same bytes glob", `print -r -- a* x?y`, "a b a# ab x?y\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: dir}, tc.src)
			if err != nil {
				t.Fatalf("run %q: %v", tc.src, err)
			}
			if out != tc.want {
				t.Errorf("%s = %q, want %q", tc.src, out, tc.want)
			}
		})
	}
}
