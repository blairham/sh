// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// TestADuplicationOntoANumberLastsForItsCommand — `N>&M` on a command gives N
// back as it was when the command ends: closed again if it was closed, and
// the file it held if it held one. bash 5.3.20 `-c`, measured 2026-12-28.
func TestADuplicationOntoANumberLastsForItsCommand(t *testing.T) {
	for _, c := range []struct{ name, src, out, errs string }{
		{
			"onto a closed number", `true 3>&1; echo x >&3; echo "st=$?"`,
			"st=1\n", "bash: line 1: 3: Bad file descriptor\n",
		},
		{
			"onto an open number", `exec 3>/dev/null; echo y 3>&1 >&3; echo z >&3; echo "st=$?"`,
			"y\nst=0\n", "",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, errs := runBashSplit(t, c.src+"\n")
			if out != c.out || errs != c.errs {
				t.Errorf("out %q err %q, want %q and %q", out, errs, c.out, c.errs)
			}
		})
	}
}
