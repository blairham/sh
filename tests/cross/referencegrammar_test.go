// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A resolved reference is read in the grammar of the shell resolving it, even
// when another shell in the same program has already read the same text.
//
// `a[(r)+1]` is a subscript flag and a pattern in zsh and an arithmetic index
// in bash, so the one text names nothing in the first and the second element
// in the second. The parse of such a text is kept for the next read of it
// (#6423), and a kept parse that forgot which grammar made it hands one
// shell the other's reading. The rows run zsh, then bash, then zsh again, so
// a stale parse is met in both directions.
//
// Measured 2026-12-27 under `-c`, zsh 5.9.3 and bash 5.3.20:
//
//	zsh   a=(x y z); r=1; v='a[(r)+1]'; print -r -- "[${(P)v}]"   []
//	bash  a=(x y z); r=1; v='a[(r)+1]'; echo "[${!v}]"            [z]
func TestAReferenceIsReadInItsOwnShellsGrammar(t *testing.T) {
	rows := []struct{ shell, src, want string }{
		{"zsh", `a=(x y z); r=1; v='a[(r)+1]'; print -r -- "[${(P)v}]" "[${(P)v}]"`, "[] []\n"},
		{"bash", `a=(x y z); r=1; v='a[(r)+1]'; echo "[${!v}]" "[${!v}]"`, "[z] [z]\n"},
		{"zsh", `a=(x y z); r=1; v='a[(r)+1]'; print -r -- "[${(P)v}]"`, "[]\n"},
	}
	for _, row := range rows {
		out, _, err := presets[row.shell].Combined(t, dialecttest.Base{Dir: t.TempDir()}, row.src)
		if err != nil {
			t.Fatalf("%s: %v", row.shell, err)
		}
		if out != row.want {
			t.Errorf("%s: %s = %q, want %q", row.shell, row.src, out, row.want)
		}
	}
}
