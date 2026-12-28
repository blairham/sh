// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"os"
	"path/filepath"
	"testing"
)

// An array-literal operand is put back at the position it was written at in
// the matched list, not in the unmatched one. When a pattern ahead of it
// matches two names, the operand's name follows both of them. Measured
// 2026-12-28 against GNU bash 5.3.20 under `env -i PATH=/usr/bin:/bin`, in a
// directory holding y1 and y2. The position is the one simpleCommand moves
// once the pathname stage has run over the held words (#6768). See
// interp/operandwrittenorder.go.
func TestAnArrayOperandFollowsTheNamesAPatternAheadOfItMatched(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{
			"a pattern ahead",
			`set -x; typeset y* a=(1 2) z=3; echo "${a[1]}"`,
			"+ a=('1' '2')\n+ typeset y1 y2 a z=3\n+ echo 2\n2\n",
		},
		{
			"a pattern on both sides",
			`set -x; typeset y* a=(1 2) z=3 y*; echo "${a[1]}"`,
			"+ a=('1' '2')\n+ typeset y1 y2 a z=3 y1 y2\n+ echo 2\n2\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"y1", "y2"} {
				if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			out, _ := runBash(t, dir, c.src)
			if out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
