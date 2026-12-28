// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package tests_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// A name may hold the locale's letters and digits past ASCII here, as in
// zsh. Measured 2026-10-02 on ksh93u+ 2012-08-01, `env -i PATH=/usr/bin:/bin
// LC_ALL=en_US.UTF-8 ksh -c 'hähä=3; ä1=4; echo $hähä $ä1 ${hähä}; typeset
// ñ=2; echo $ñ'` writes `3 4 3` and `2`. See
// interp.Semantics.NamesTakeTheLocalesLetters (#5153).
func TestANameHoldsTheLocalesLetters(t *testing.T) {
	var out, errs strings.Builder
	sh := shell()
	sh.SystemStartupDirectory = t.TempDir()
	sh.Stdout, sh.Stderr = &out, &errs
	sh.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "LC_ALL=en_US.UTF-8"}
	driver.MainArgs(sh, []string{"ksh", "-c", "hähä=3; ä1=4; echo $hähä $ä1 ${hähä}; typeset ñ=2; echo $ñ"})
	if got, want := out.String(), "3 4 3\n2\n"; got != want || errs.Len() != 0 {
		t.Errorf("got %q, %q, want %q", got, errs.String(), want)
	}
}

// A name that opens with a letter past ASCII is a name at every route that
// reads one (#7996). Each row is ksh93u+ 2012-08-01's, measured 2026-12-28
// under `env -i PATH=/usr/bin:/bin LC_ALL=en_US.UTF-8 ksh -c`, five runs per
// row, all identical, with nothing on standard error.
func TestANameOpeningPastASCIIIsANameAtEveryRoute(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"an assigning default", "é=v; echo ${ü-d} ${ü:=n} $ü", "d n n\n"},
		{"the -v test", "é=v; [[ -v é ]] && echo set; [[ -v ü ]] || echo unset", "set\nunset\n"},
		{"a braced subscript", "typeset -a é=(2 3); echo ${é[1]} ${#é[@]}", "3 2\n"},
		{"a reference aimed at one", "é=v; typeset -n r=é; echo $r", "v\n"},
		{"the name-prefix list", "é=v; echo \"[${!é*}]\"", "[]\n"},
		{"unset of an element", "typeset -a é=(2 3); unset 'é[0]'; echo ${é[@]}", "3\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out, errs strings.Builder
			sh := shell()
			sh.SystemStartupDirectory = t.TempDir()
			sh.Stdout, sh.Stderr = &out, &errs
			sh.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "LC_ALL=en_US.UTF-8"}
			driver.MainArgs(sh, []string{"ksh", "-c", c.src})
			if got := out.String(); got != c.want || errs.Len() != 0 {
				t.Errorf("%s\n got %q, %q\nwant %q", c.src, got, errs.String(), c.want)
			}
		})
	}
}
