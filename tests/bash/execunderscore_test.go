// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// **`exec` hands its program no `_` but the one its own prefix writes**
// (#7463). Measured 2026-12-02 on GNU bash 5.3.20 under `env -i
// PATH=/usr/bin:/bin`; every row is what bash wrote. An exported `_` is not
// handed on, a `_=v` prefix on the `exec` is, as written, and `exec -c`
// hands on nothing at all; a program started any other way finds its own
// path there, which the control holds.
func TestExecHandsOnlyItsPrefixUnderscore(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"an exported _ is withheld", `export _=ex; (exec env) | grep -c '^_='`, "0\n"},
		{"the prefix goes on", `(_=zz exec env) | grep '^_='`, "_=zz\n"},
		{"the prefix wins over an exported _", `export _=ex; (_=yy exec env) | grep '^_='`, "_=yy\n"},
		{"inside a function", `f() { _=zz exec env; }; (f) | grep '^_='`, "_=zz\n"},
		{"exec -c hands on nothing", `(_=zz exec -c env) | grep -c '^_='`, "0\n"},
		{"control: not through exec", `export _=ex; env | grep -c '^_=/'`, "1\n"},
	} {
		if got, _ := runBashCommandString(t, c.src); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
