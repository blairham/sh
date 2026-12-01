// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// **`-regex-match` is there only once zsh/regex is loaded**, and a use of
// `=~` loads it. Measured 2026-12-01 on zsh 5.9.2 (`/opt/homebrew/bin/zsh
// -f -c`, `env -i PATH=/usr/bin:/bin`), every row below byte for byte; ours
// answered the condition from the start, so the first and fifth rows printed
// `st=0` (#7140).
func TestTheRegexConditionNeedsItsModule(t *testing.T) {
	t.Parallel()
	const unknown = "zsh:1: unknown condition: -regex-match\n"
	for _, c := range []struct {
		src, out string
		st       int
	}{
		{`[[ x -regex-match x ]]; echo st=$?`, unknown, 2},
		{`if [[ x -regex-match x ]]; then echo y; fi; echo after`, unknown, 2},
		{`[[ x -regex-match x || x =~ x ]]; echo st=$?`, unknown, 2},
		{`zmodload zsh/regex; [[ x -regex-match x ]]; echo st=$?`, "st=0\n", 0},
		{`[[ x =~ x ]]; [[ x -regex-match x ]]; echo st=$?`, "st=0\n", 0},
		{`[[ x =~ x && x -regex-match x ]]; echo st=$?`, "st=0\n", 0},
		{`[[ x =~ x ]]; zmodload -e zsh/regex; echo e=$?`, "e=0\n", 0},
		{`zmodload zsh/regex; zmodload -u zsh/regex; [[ x -regex-match x ]]; echo st=$?`, unknown, 2},
		{`zmodload -F zsh/regex -C:regex-match; [[ x -regex-match x ]]; echo st=$?`, unknown, 2},
	} {
		out, st := runRegex(t, c.src)
		if out != c.out || st != c.st {
			t.Errorf("%s: got %q status %d, want %q status %d", c.src, out, st, c.out, c.st)
		}
	}
}
