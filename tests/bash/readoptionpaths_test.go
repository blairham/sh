// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestEveryReadOptionPathFills walks the paths a `read` takes through the
// builtin — each option letter, the stream it reads, how the line is split and
// what end it reached — and reads back what each left in its names and its
// status.
//
// It exists for #7907, so that the builtin can be split into its steps with a
// row standing on each one: a refactor that drops an option's argument, an
// early stop or a status on any path fails a row of its own.
//
// Measured 2026-12-28 on bash 5.3.20 (`/opt/homebrew/bin/bash`) under `env -i
// PATH=/usr/bin:/bin`, invoked as `bash -c` with argv[0] `bash`, one line per
// row. Each row prints one line on standard output and at most one on standard
// error.
func TestEveryReadOptionPathFills(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, out, errs string }{
		{"-r keeps the backslashes", `read -r x y <<< 'a\b c\d e'; echo "[$x][$y] st=$?"`, `[a\b][c\d e] st=0`, ""},
		{"a backslash escapes", `read x y <<< 'a\ b\\c d'; echo "[$x][$y] st=$?"`, `[a b\c][d] st=0`, ""},
		{"a backslash-newline joins", `printf 'a\\\nb c\n' | { read x y; echo "[$x][$y] st=$?"; }`, `[ab][c] st=0`, ""},
		{"-r ends at a backslash-newline", `printf 'a\\\nb c\n' | { read -r x y; echo "[$x][$y] st=$?"; }`, `[a\][] st=0`, ""},
		{"-d", `read -d : x <<< 'ab cd:ef'; echo "[$x] st=$?"`, `[ab cd] st=0`, ""},
		{"-d with an empty argument is NUL", `printf 'a\nb\0c' | { read -d '' x; echo "[$x] st=$?"; }`, "[a\nb] st=0", ""},
		{"-n", `read -n 2 x <<< 'abcd'; echo "[$x] st=$?"`, `[ab] st=0`, ""},
		{"-n stops at the delimiter", `read -n 5 x <<< 'ab'; echo "[$x] st=$?"`, `[ab] st=0`, ""},
		{"-n 0", `read -n 0 x <<< 'abcd'; echo "[$x] st=$?"`, `[] st=0`, ""},
		{"-N", `read -N 3 x y <<< 'a b c'; echo "[$x][$y] st=$?"`, `[a b][] st=0`, ""},
		{"-N short at the end", `printf 'ab' | { read -N 4 x; echo "[$x] st=$?"; }`, `[ab] st=1`, ""},
		{"a bad count", `read -n x v <<< 'ab'; echo "st=$?"`, `st=1`, "bash: line 1: read: x: invalid number"},
		{"-t with the line there", `read -t 1 x y <<< 'ab cd'; echo "[$x][$y] st=$?"`, `[ab][cd] st=0`, ""},
		{"a bad timeout", `read -t abc x <<< 'ab'; echo "st=$?"`, `st=1`, "bash: line 1: read: abc: invalid timeout specification"},
		{"-u", `exec 3<<< 'p q'; read -u 3 x y; echo "[$x][$y] st=$?"`, `[p][q] st=0`, ""},
		{
			"-u on a closed descriptor", `read -u 7 x; echo "st=$?"`, `st=1`,
			"bash: line 1: read: 7: invalid file descriptor: Bad file descriptor",
		},
		{
			"a bad -u", `read -u z x; echo "st=$?"`, `st=1`,
			"bash: line 1: read: z: invalid file descriptor specification",
		},
		{"-a", `read -a arr <<< ' p  q r '; echo "${#arr[@]} [${arr[0]}][${arr[2]}] st=$?"`, `3 [p][r] st=0`, ""},
		{"-a ignores the operands", `b=keep; read -a arr b <<< 'p q'; echo "[${arr[*]}] [$b] st=$?"`, `[p q] [keep] st=0`, ""},
		{"-a refuses an element", `read -a 'A[0]' <<< 'x y'; echo "st=$?"`, `st=1`, "bash: line 1: read: `A[0]': not a valid identifier"},
		{"-a keeps an escaped separator", `IFS=: read -a arr <<< 'a\:b:c'; echo "${#arr[@]} [${arr[0]}] st=$?"`, `2 [a:b] st=0`, ""},
		{"-a on an empty line", `read -a arr <<< ''; echo "${#arr[@]} st=$?"`, `0 st=0`, ""},
		{"-p off a terminal", `read -p 'P> ' x <<< 'v'; echo "[$x] st=$?"`, `[v] st=0`, ""},
		{"-s", `read -s x <<< 'secret'; echo "[$x] st=$?"`, `[secret] st=0`, ""},
		{"IFS splits", `IFS=: read -r a b <<< 'x:y:z'; echo "[$a][$b] st=$?"`, `[x][y:z] st=0`, ""},
		{"IFS with a trailing separator", `IFS=: read -r a b <<< 'x:y:'; echo "[$a][$b] st=$?"`, `[x][y] st=0`, ""},
		{"the last name takes the remainder", `read -r a b <<< '  x  y  z  '; echo "[$a][$b] st=$?"`, `[x][y  z] st=0`, ""},
		{"fewer fields than names", `x=keep; read -r a x <<< 'one'; echo "[$a][$x] st=$?"`, `[one][] st=0`, ""},
		{"the end with a partial line", `printf 'abc' | { read x; echo "[$x] st=$?"; }`, `[abc] st=1`, ""},
		{"the end with nothing", `x=keep; read x < /dev/null; echo "[$x] st=$?"`, `[] st=1`, ""},
		{"a bare read fills REPLY whole", `read <<< '  hi  '; echo "[$REPLY] st=$?"`, `[  hi  ] st=0`, ""},
		{"a bad first name", `read 1bad <<< 'x'; echo "st=$?"`, `st=1`, "bash: line 1: read: `1bad': not a valid identifier"},
		{
			"a bad later name", `read a 1bad c <<< 'X Y Z'; echo "[$a][$c] st=$?"`, `[X][] st=1`,
			"bash: line 1: read: `1bad': not a valid identifier",
		},
		{"a readonly name", `readonly ro; read ro <<< 'x'; echo "st=$?"`, `st=1`, "bash: line 1: ro: readonly variable"},
		{"a reference", `t=1; declare -n rf=t; read rf <<< 'v'; echo "[$t] st=$?"`, `[v] st=0`, ""},
		{"an element", `read 'B[1]' <<< 'v w'; echo "[${B[1]}] st=$?"`, `[v w] st=0`, ""},
		{"a bundle", `read -ra arr <<< 'a\b c'; echo "[${arr[0]}] st=$?"`, `[a\b] st=0`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			driver.MainArgs(bashShell(&out, &errs), []string{"bash", "-c", c.src})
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
