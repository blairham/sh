// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// A stop inside a sourced file, `eval`'s text or a trap's action runs the EXIT
// trap as the outermost such text ends: every text inside it has been left,
// and its own `$1`, `BASH_SOURCE` and the redirections around it still stand.
// Under `-c` the string itself is the outermost text, so the trap runs once
// the shell is left. See Semantics.ExitTrapRunsInsideTheExitingText and
// Semantics.ExitTrapRunsAsTheOutermostTextEnds (#7134).
//
// Measured 2026-12-25 on bash 5.3.20 under `env -i PATH=/usr/bin:/bin`,
// reading standard output and the file `o`; script file and standard input
// alike. Before the change every row wrote the trap to standard output
// reading `top`.
func TestTheExitTrapRunsAsTheOutermostTextEnds(t *testing.T) {
	const trap = "trap 'echo T$1' EXIT\nset -- top\n"
	file, stdin, cmd := interp.RouteScriptFile, interp.RouteStandardInput, interp.RouteCommandString
	for _, c := range []struct {
		name      string
		route     interp.Route
		src       string
		out, file string
	}{
		{"a sourced file's operands", file, trap + ". ./inc.sh a\n", "Ta\n", ""},
		{"a sourced file's operands from standard input", stdin, trap + ". ./inc.sh a\n", "Ta\n", ""},
		{"a redirection around the `.`", file, trap + "{ . ./inc.sh a; } >o\n", "", "Ta\n"},
		{"the outer of two files", file, trap + ". ./a.sh a\n", "Ta\n", ""},
		{"a redirection around an eval", file, trap + "{ eval 'exit 0'; } >o\n", "", "Ttop\n"},
		{"a file inside an eval", file, trap + "{ eval '. ./inc.sh e'; } >o\n", "", "Ttop\n"},
		{"a redirection inside an eval", file, trap + "eval '{ . ./inc.sh e; } >o'\n", "Ttop\n", ""},
		{"set -e in the file", file, trap + "{ . ./errexit.sh a; } >o\n", "", "Ta\n"},
		{"a trap's action", file, trap + "{ trap 'exit 0' USR1; kill -USR1 $$; } >o\n", "", "Ttop\n"},
		{
			"a file a trap's action reads", file,
			trap + "{ trap '. ./inc.sh u' USR1; kill -USR1 $$; } >o\n", "", "Ttop\n",
		},
		{
			"a subshell's own texts", file,
			trap + "( trap 'echo I$1' EXIT; { . ./inc.sh a; } >o ); echo s\n", "s\nTtop\n", "Ia\n",
		},
		{
			"a subshell's own texts under -c", cmd,
			trap + "( trap 'echo I$1' EXIT; { . ./inc.sh a; } >o ); echo s\n", "s\nTtop\n", "Ia\n",
		},
		// A substitution's body is a text, and the outermost one in it.
		{
			"a file inside a substitution", file,
			trap + "x=$( trap 'echo I$1' EXIT; . ./inc.sh a ); echo \"x=$x\"\n", "x=Itop\nTtop\n", "",
		},
		// The -c string is the outermost text, so the trap runs once it is
		// left.
		{"a sourced file under -c", cmd, trap + "{ . ./inc.sh a; } >o\n", "Ttop\n", ""},
		{"a trap's action under -c", cmd, trap + "{ trap 'exit 0' USR1; kill -USR1 $$; } >o\n", "Ttop\n", ""},
		// Controls: a file the script leaves by returning, and one it falls
		// off the end of.
		{"a return from the file", file, trap + "{ . ./ret.sh a; } >o; echo after\n", "after\nTtop\n", ""},
		{"no stop", file, trap + "{ . ./none.sh a; } >o\n", "Ttop\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range map[string]string{
				"inc.sh":     "exit 0\n",
				"a.sh":       "{ . ./inc.sh b; } >o\n",
				"errexit.sh": "set -e\nfalse\n",
				"ret.sh":     "return 0\n",
				"none.sh":    ":\n",
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			out, _, err := preset.Combined(t, dialecttest.Base{Dir: dir, Route: c.route}, c.src)
			if err != nil {
				t.Fatalf("run %q: %v", c.src, err)
			}
			b, err := os.ReadFile(filepath.Join(dir, "o"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if out != c.out || string(b) != c.file {
				t.Errorf("wrote %q and %q into o, want %q and %q", out, b, c.out, c.file)
			}
		})
	}
}
