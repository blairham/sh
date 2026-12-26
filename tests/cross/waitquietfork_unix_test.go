// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"strconv"
	"syscall"
	"testing"
)

// **A `wait` for a job a signal ended stays quiet when a fork the shell waited
// for after the death reaped it first, in ksh93 and dash** (#7503). dash forks
// for a `( … )` and a command substitution whatever runs in them; ksh93 does
// not fork one that runs only builtins. Both fork a pipeline's elements.
//
// The construct decides, not what runs in it: each row puts one command in the
// same place between the `kill` and the `wait`, and `true` there is the
// control that reaps nothing.
//
// Measured 2026-12-25 on ksh93u+ 2012-08-01 and dash, `/bin/sleep 3 & /bin/sleep
// 0.3; kill -USR1 $!; <x>; wait $!`. Every row is what the shell named did.
// These rows have nothing between the `kill` and <x>, which dash answers the
// same way. Before this change, this shell wrote the notice on every dash row
// and on both ksh93 pipeline rows.
func TestAWaitIsQuietAfterAForkedSubshellsReap(t *testing.T) {
	// ksh93 writes a signal's status as 256 and the number.
	status := map[string]string{
		"dash": "st=" + strconv.Itoa(128+int(syscall.SIGUSR1)) + "\n",
		"ksh":  "st=" + strconv.Itoa(256+int(syscall.SIGUSR1)) + "\n",
	}
	for _, c := range []struct {
		dialect, x string
		notice     bool
	}{
		{"dash", "( : )", false},
		// The same `:` in a group, which is no fork: the parentheses decide.
		{"dash", "{ :; }", true},
		{"dash", "x=$(:)", false},
		{"dash", "x=$(echo a)", false},
		{"dash", ": | :", false},
		{"dash", "true", true},
		{"ksh", "( : )", true},
		{"ksh", "x=$(:)", true},
		{"ksh", ": | :", false},
		{"ksh", "{ :; } | :", false},
		{"ksh", "true", true},
	} {
		t.Run(c.dialect+" "+c.x, func(t *testing.T) {
			script := "/bin/sleep 5 & kill -USR1 $!; " + c.x + "; wait $!; echo st=$?"
			_, out, errs := runInAGroup(t, c.dialect, script)
			if st := status[c.dialect]; out != st {
				t.Errorf("wrote %q, want %q (stderr %q)", out, st, errs)
			}
			if got := errs != ""; got != c.notice {
				t.Errorf("wrote %q to stderr, want a notice: %v", errs, c.notice)
			}
		})
	}
}
