// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// runKshFiles writes each file under one directory, `$D` in a body standing
// for that directory, and runs the first as the script, named relative to
// that directory and through `sub/..` so that the path has to be made
// absolute and cleaned.
func runKshFiles(t *testing.T, files [][2]string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		body := strings.ReplaceAll(f[1], "$D", dir)
		if err := os.WriteFile(filepath.Join(dir, f[0]), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	var out, errs bytes.Buffer
	driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "sub/../" + files[0][0]})
	return strings.ReplaceAll(out.String()+errs.String(), dir, "$D"), dir
}

// `${.sh.file}` is the file the running command is in, made absolute and
// cleaned when the file was opened, and a function's is the file that defined
// it: **where the command was written decides**, not where it runs from.
// Measured 2026-12-28 on ksh93u+ 2012-08-01, five runs, every run identical;
// see interp.Runner.CurrentFilePath.
func TestTheShellsFileIsWhereTheCommandWasWritten(t *testing.T) {
	got, _ := runKshFiles(t, [][2]string{
		{"f.ksh", `echo "top=${.sh.file}"
function tf { echo "tf=${.sh.file}"; }
. $D/sub/inc.ksh
echo "back=${.sh.file}"
lf
tf
cd /
echo "cd=${.sh.file}"
eval 'echo "ev=${.sh.file}"'
echo "cs=$(echo ${.sh.file})"
`},
		{"sub/inc.ksh", `function lf { echo "lf=${.sh.file}"; }
echo "inc=${.sh.file}"
`},
	})
	want := "top=$D/f.ksh\ninc=$D/sub/inc.ksh\nback=$D/f.ksh\nlf=$D/sub/inc.ksh\n" +
		"tf=$D/f.ksh\ncd=$D/f.ksh\nev=$D/f.ksh\ncs=$D/f.ksh\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// And it is unset, not empty, where the shell is reading no file — a function
// defined under `-c` included — while a file sourced from there has one.
func TestTheShellsFileIsUnsetWithNoFile(t *testing.T) {
	inc := filepath.Join(t.TempDir(), "inc.ksh")
	if err := os.WriteFile(inc, []byte("echo \"inc=${.sh.file-U}\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := `echo "[${.sh.file-U}]"; function f { echo "[${.sh.file-U}]"; }; f; . ` + inc +
		`; [[ -v .sh.file ]]; echo $?`
	var out, errs bytes.Buffer
	driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", src})
	want := "[U]\n[U]\ninc=" + inc + "\n1\n"
	if got := out.String() + errs.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// `${.sh.lineno}` is the line the last call or sourced file left behind, and
// **the kind of unit decides** what it holds: a call of either spelling leaves
// its own line when it returns, a `function` call starts from that line and a
// `name()` call from 0, and a sourced file reads 1 and hands back what it
// found. Measured 2026-12-28 on ksh93u+ 2012-08-01, five runs a row, every run
// identical; see interp/callerline.go.
func TestTheCallerLineIsWhatTheLastUnitLeft(t *testing.T) {
	for _, c := range []struct{ name, script, want string }{
		{
			// The minimal pair: the same call from the same line, spelled
			// with the keyword and without it.
			"function", ":\n:\nfunction f { echo \"f${.sh.lineno}\"; }\nf\necho \"r${.sh.lineno}\"\n",
			"f4\nr4\n",
		},
		{
			"name()", ":\n:\ng() { echo \"g${.sh.lineno}\"; }\ng\necho \"r${.sh.lineno}\"\n",
			"g0\nr4\n",
		},
		{
			"top", "echo \"t${.sh.lineno-U}\"\n", "t0\n",
		},
		{
			// An assignment inside is overwritten by the return either way.
			"assigned inside",
			"function f { .sh.lineno=50; echo \"f${.sh.lineno}\"; }\ng() { .sh.lineno=60; }\n" +
				".sh.lineno=30\nf\necho \"r${.sh.lineno}\"\n.sh.lineno=31\ng\necho \"s${.sh.lineno}\"\n",
			"f50\nr4\ns7\n",
		},
		{
			"nested", ":\ng() {\n  echo \"g${.sh.lineno}\"\n  f\n  echo \"i${.sh.lineno}\"\n}\n" +
				"function f { echo \"f${.sh.lineno}\"; }\n:\ng\necho \"r${.sh.lineno}\"\n",
			"g0\nf4\ni4\nr9\n",
		},
		{
			"eval", "g() { :; }\neval \":\n:\ng\"\necho \"e${.sh.lineno}\"\n", "e3\n",
		},
		{
			"subshell", "g() { :; }\n:\n(g; echo \"s${.sh.lineno}\")\necho \"$(g; echo ${.sh.lineno})\"\n" +
				"echo \"t${.sh.lineno}\"\n",
			"s3\n4\nt0\n",
		},
		{
			"arithmetic", ".sh.lineno=2+3\necho \"${.sh.lineno}\"\n.sh.lineno=abc\necho \"${.sh.lineno}\"\n",
			"5\n0\n",
		},
	} {
		got, _ := runKshFiles(t, [][2]string{{"s.ksh", c.script}})
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A sourced file reads 1 on every line and puts back what it found, an
// assignment inside it included.
func TestTheCallerLineIsRestoredAfterASourcedFile(t *testing.T) {
	got, _ := runKshFiles(t, [][2]string{
		{"s.ksh", ".sh.lineno=33\n. $D/sub/inc.ksh\necho \"d${.sh.lineno}\"\n" +
			"function f { . $D/sub/inc.ksh; echo \"F${.sh.lineno}\"; }\nf\n"},
		{"sub/inc.ksh", "echo \"a${.sh.lineno}\"\n:\n.sh.lineno=50\necho \"b${.sh.lineno}\"\n"},
	})
	if want := "a1\nb50\nd33\na1\nb50\nF5\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// `${.sh.fun}` is absent where no function runs and none has been named, and
// set inside a call of either spelling. Measured 2026-12-28 on ksh93u+
// 2012-08-01, five runs, every run identical.
func TestTheFunctionNameIsAbsentOutsideACall(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`echo "[${.sh.fun-U}][${.sh.fun+S}]"; [[ -v .sh.fun ]]; echo $?`, "[U][]\n1\n"},
		{`function f { echo "[${.sh.fun-U}]"; }; f; echo "[${.sh.fun-U}]"`, "[f]\n[U]\n"},
		{`g() { echo "[${.sh.fun-U}]"; }; g`, "[g]\n"},
		{`function f { .sh.level=0; echo "[${.sh.fun-U}]"; }; f`, "[U]\n"},
		{`.sh.fun=; echo "[${.sh.fun-U}]"`, "[]\n"},
		{`. /dev/null; (echo "[${.sh.fun-U}]")`, "[U]\n"},
	} {
		var out, errs bytes.Buffer
		driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", c.src})
		if got := out.String() + errs.String(); got != c.want {
			t.Errorf("%s: %q, want %q", c.src, got, c.want)
		}
	}
}
