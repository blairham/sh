// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestEveryReadOptionPathFills walks the paths a `read` takes through the
// builtin in this dialect — each option letter, the stream it reads, how the
// line is split and what end it reached — and reads back what each left in its
// names and its status.
//
// It exists for #7907, so that the builtin can be split into its steps with a
// row standing on each one; the letters here are the ones this dialect spells
// differently from bash: -A, -k, -z, -e, -p and the `name?prompt` operand.
//
// Measured 2026-12-28 on zsh 5.9.3 (`/opt/homebrew/bin/zsh`) under `env -i
// PATH=/usr/bin:/bin`, invoked as `zsh -f -c` with argv[0] `zsh`, one line per
// row.
func TestEveryReadOptionPathFills(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, out, errs string }{
		{"-r keeps the backslashes", `read -r x y <<< 'a\b c\d e'; echo -E "[$x][$y] st=$?"`, `[a\b][c\d e] st=0`, ""},
		{"a backslash escapes", `read x y <<< 'a\ b\\c d'; echo -E "[$x][$y] st=$?"`, `[a b\c][d] st=0`, ""},
		{"a backslash-newline joins", `print -n 'a\\\nb c\n' | { read x y; echo -E "[$x][$y] st=$?"; }`, `[ab][c] st=0`, ""},
		{"-d", `read -d : x <<< 'ab cd:ef'; echo "[$x] st=$?"`, `[ab cd] st=0`, ""},
		{"-k from a descriptor", `exec 3<<< 'abcd'; read -k 2 -u 3 x; echo "[$x] st=$?"`, `[ab] st=0`, ""},
		{"-t with the line there", `read -t 1 x y <<< 'ab cd'; echo "[$x][$y] st=$?"`, `[ab][cd] st=0`, ""},
		{"-u", `exec 3<<< 'p q'; read -u 3 x y; echo "[$x][$y] st=$?"`, `[p][q] st=0`, ""},
		{"-u on a closed descriptor", `read -u 7 x; echo "st=$?"`, `st=1`, ""},
		{"-A", `read -A arr <<< ' p  q r '; echo "${#arr[@]} [${arr[1]}][${arr[3]}] st=$?"`, `4 [p][r] st=0`, ""},
		{
			"-A with a second operand", `b=keep; read -A arr b <<< 'p q'; echo "[${arr[*]}] [$b] st=$?"`,
			`[] [keep] st=1`, "zsh:read:1: only one array argument allowed",
		},
		{"-A with no name fills reply", `read -A <<< 'p q'; echo "[${reply[*]}] st=$?"`, `[p q] st=0`, ""},
		{"-A on an empty line", `read -A arr <<< ''; echo "${#arr[@]} st=$?"`, `1 st=0`, ""},
		{"the prompt operand", `read 'v?P: ' <<< 'val'; echo "[$v] st=$?"`, `[val] st=0`, ""},
		{"-p with no coprocess", `read -p x; echo "st=$?"`, `st=1`, "zsh:read:1: -p: no coprocess"},
		{"-s", `read -s x <<< 'secret'; echo "[$x] st=$?"`, `[secret] st=0`, ""},
		{"-e echoes and fills nothing", `read -e x <<< 'shown'; echo "[$x] st=$?"`, "shown\n[] st=0", ""},
		{"IFS splits", `IFS=: read -r a b <<< 'x:y:z'; echo "[$a][$b] st=$?"`, `[x][y:z] st=0`, ""},
		{"the last name takes the remainder", `read -r a b <<< '  x  y  z  '; echo "[$a][$b] st=$?"`, `[x][y  z] st=0`, ""},
		{"fewer fields than names", `x=keep; read -r a x <<< 'one'; echo "[$a][$x] st=$?"`, `[one][] st=0`, ""},
		{"the end with a partial line", `print -n abc | { read x; echo "[$x] st=$?"; }`, `[abc] st=1`, ""},
		{"the end with nothing", `x=keep; read x < /dev/null; echo "[$x] st=$?"`, `[] st=1`, ""},
		{"a bare read trims REPLY", `read <<< '  hi  '; echo "[$REPLY] st=$?"`, `[hi] st=0`, ""},
		{"a bad first name", `read 1bad <<< 'x'; echo "st=$?"`, "", "zsh:1: not an identifier: 1bad"},
		{"a bad later name", `read a 1bad c <<< 'X Y Z'; echo "[$a][$c] st=$?"`, "", "zsh:1: not an identifier: 1bad"},
		{"-z", `print -z one two; read -z a b; echo "[$a][$b] st=$?"`, `[one][two] st=0`, ""},
		{"-z with nothing pushed", `read -z l; echo "[$l] st=$?"`, `[] st=1`, ""},
		{"-z into an array reports 1", `print -z one two; read -z -A arr; echo "[${arr[*]}] st=$?"`, `[one two] st=1`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			driver.MainArgs(zshWriting(&out, &errs), []string{"zsh", "-f", "-c", c.src})
			if want := readRowLine(c.out); out.String() != want {
				t.Errorf("out %q, want %q", out.String(), want)
			}
			if want := readRowLine(c.errs); errs.String() != want {
				t.Errorf("errs %q, want %q", errs.String(), want)
			}
		})
	}
}

// readRowLine is a row's text with its closing newline, or nothing.
func readRowLine(s string) string {
	if s == "" {
		return ""
	}
	return s + "\n"
}
