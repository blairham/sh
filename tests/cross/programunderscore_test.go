// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **A program finds its own path in `_`, in bash, zsh and ksh93** —
// Semantics.ProgramIsHandedItsPathAsUnderscore. Measured 2026-12-01 under
// `-c`: bash 5.3.20 and zsh 5.9.2 hand `env` `_=/usr/bin/env` run plainly,
// with a `_=zz` prefix, after `export _=ex`, in a function and through
// `command`; ksh93u+ hands the same path tagged `*$$*`; dash 0.5.12 and
// BusyBox ash hand nothing until `_` is set and then what it was set to
// (#7123). The path is replaced by P and the number by N, so the rows read
// the same on any machine.
func TestAProgramIsHandedItsPathAsUnderscore(t *testing.T) {
	src := "PATH=/usr/bin:/bin\np=$(command -v env)\nshow() { grep '^_=' | sed -e \"s|$p|P|\" -e 's/[0-9][0-9]*/N/'; }\n" +
		"env | show\n_=zz env | show\nexport _=ex\nenv | show\nf() { env | show; }\nf\ncommand env | show\n"
	path := "_=P\n_=P\n_=P\n_=P\n_=P\n"
	assigned := "_=zz\n_=ex\n_=ex\n_=ex\n"
	for name, want := range map[string]string{
		"bash": path,
		"zsh":  path,
		"ksh":  "_=*N*P\n_=*N*P\n_=*N*P\n_=*N*P\n_=*N*P\n",
		"dash": assigned,
		"ash":  assigned,
	} {
		out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		if err != nil {
			t.Fatal(err)
		}
		if out != want {
			t.Errorf("%s: got %q, want %q", name, out, want)
		}
	}
}

// **`exec -c` hands its program its path as `_` in ksh93 alone** —
// Semantics.ExecClearedReplacementIsHandedItsPathAsUnderscore. Measured
// 2026-12-25 under `env -i PATH=/usr/bin:/bin`: ksh93u+ prints the tagged
// path whatever `_` held, zsh 5.9.3, GNU bash 5.3.20 and bash 3.2 print
// nothing at all (#7537).
func TestExecDashCHandsItsProgramItsPathAsUnderscore(t *testing.T) {
	src := "PATH=/usr/bin:/bin\np=$(command -v env)\n(exec -c env) | sed -e \"s|$p|P|\" -e 's/[0-9][0-9]*/N/'\n" +
		"(_=zz exec -c env) | sed -e \"s|$p|P|\" -e 's/[0-9][0-9]*/N/'\nexport _=ex\n(exec -c env) | wc -l | tr -d ' '\n"
	for name, want := range map[string]string{
		"bash": "0\n",
		"zsh":  "0\n",
		"ksh":  "_=*N*P\n_=*N*P\n1\n",
	} {
		out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		if err != nil {
			t.Fatal(err)
		}
		if out != want {
			t.Errorf("%s: got %q, want %q", name, out, want)
		}
	}
}

// **`exec -c` keeps the exec's own prefix in ksh93 alone** —
// Semantics.ExecClearedEnvironmentKeepsTheExecsPrefix. Measured 2026-12-25
// under `env -i PATH=/usr/bin:/bin`: ksh93u+ hands `FOO=1` and `A=1 B=2`,
// GNU bash 5.3.20, bash 3.2.57 and zsh 5.9.3 hand nothing (#7621). The pair
// holds the name fixed: exported and not written in front of the `exec`,
// FOO goes in every column; written there, unexported or over an exported
// value, it stays in ksh93. `_` is #7537's and filtered out here.
func TestExecDashCKeepsTheExecsOwnPrefix(t *testing.T) {
	src := "PATH=/usr/bin:/bin\nexport E=1\n" +
		"(FOO=1 exec -c env) | grep -v '^_=' | sort\necho :\n" +
		"(B=2 A=1 exec -c env) | grep -v '^_=' | sort\necho :\n" +
		"(export FOO=x; exec -c env) | grep -v '^_=' | sort\necho :\n" +
		"(export FOO=x; FOO=1 exec -c env) | grep -v '^_=' | sort\necho :\n" +
		"(FOO=1 exec -c printenv FOO); echo $?\n"
	for name, want := range map[string]string{
		"bash": ":\n:\n:\n:\n1\n",
		"zsh":  ":\n:\n:\n:\n1\n",
		"ksh":  "FOO=1\n:\nA=1\nB=2\n:\n:\nFOO=1\n:\n1\n0\n",
	} {
		out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		if err != nil {
			t.Fatal(err)
		}
		if out != want {
			t.Errorf("%s: got %q, want %q", name, out, want)
		}
	}
}

// **`exec` hands its program its path as `_` in zsh and ksh93, and bash
// hands it nothing** — Semantics.ExecReplacementIsHandedItsPathAsUnderscore.
// Measured 2026-12-01, `(exec env) | grep ^_=`: zsh 5.9.2 prints the path,
// ksh93u+ the tagged path, and bash 5.3.20 prints nothing (#7123).
func TestExecHandsItsProgramItsPathAsUnderscore(t *testing.T) {
	src := "PATH=/usr/bin:/bin\np=$(command -v env)\n(exec env) | grep '^_=' | sed -e \"s|$p|P|\" -e 's/[0-9][0-9]*/N/'\necho done\n"
	for name, want := range map[string]string{
		"bash": "done\n",
		"zsh":  "_=P\ndone\n",
		"ksh":  "_=*N*P\ndone\n",
	} {
		out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		if err != nil {
			t.Fatal(err)
		}
		if out != want {
			t.Errorf("%s: got %q, want %q", name, out, want)
		}
	}
}
