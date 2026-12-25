// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **The name `exec -a` gives reaches every program started while that
// `exec` is set up and run** — Semantics.ExecNameReachesTheProgramsItsCommandStarts.
// Measured 2026-12-25 on zsh 5.9.3 under `env -i PATH=/usr/bin:/bin zsh -f
// -c`, each program asking for `$0` (#7121). The discriminating pairs hold
// the program fixed and move only whether it starts inside the `exec`'s
// command: the same `/bin/sh` is `zz` in the function and `/bin/sh` after
// the subshell that ran it.
func TestExecNameReachesTheProgramsItsCommandStarts(t *testing.T) {
	t.Parallel()
	const p = `/bin/sh -c 'echo $0'`
	for _, tc := range []struct{ name, src, want string }{
		{"a function's programs", `f() { ` + p + `; ` + p + `; }; exec -a zz f`, "zz\nzz\n"},
		{"and only while the exec runs", `f() { ` + p + `; }; (exec -a zz f); ` + p, "zz\n/bin/sh\n"},
		{"a substitution among its words", `exec -a zz /bin/echo $(` + p + `)`, "zz\n"},
		{"a substitution behind a builtin", `exec -a zz echo $(` + p + `)`, "zz\n"},
		{"a pipeline and a subshell in the function", `f() { ( ` + p + ` ); ` + p + ` | cat; }; exec -a zz f`, "zz\nzz\n"},
		{"an empty name is a name", `f() { ` + p + `; }; exec -a '' f`, "\n"},
		{"a nearer -a wins", `f() { exec -a yy /bin/sh -c 'echo $0'; }; exec -a zz f`, "yy\n"},
		{"over the dash modifier", `f() { - /bin/sh -c 'echo $0'; }; exec -a zz f`, "zz\n"},
		{"over exec -l", `f() { exec -l /bin/sh -c 'echo $0'; }; exec -a zz f`, "zz\n"},
		{"an exported ARGV0 wins over it", `f() { ARGV0=qq /bin/sh -c 'echo $0'; }; exec -a zz f`, "qq\n"},
		{"control: exec -l names only its own", `exec -l /bin/echo $(` + p + `)`, "/bin/sh\n"},
		{"control: no exec", `: ; - /bin/sh -c 'echo $0'`, "-/bin/sh\n"},
	} {
		out, _, err := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, "PATH=/usr/bin:/bin\n"+tc.src)
		if err != nil {
			t.Fatal(err)
		}
		if out != tc.want {
			t.Errorf("%s: %s = %q, want %q", tc.name, tc.src, out, tc.want)
		}
	}
}

// And the trace writes the name as it names the program: `+f:0> zz in`,
// measured on zsh 5.9.3 (#7121).
func TestExecNameInForceIsTraced(t *testing.T) {
	t.Parallel()
	out, _, err := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()},
		"PATH=/usr/bin:/bin\nset -x\nf() { /bin/echo in; }\nexec -a zz f\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := "+zsh:4> f\n+f:0> zz in\nin\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}
