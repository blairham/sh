// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// HISTSIZE declared with a base other than ten is still the list's size, and
// assigning it returns (#7793).
//
// The integer attribute renders the value in its base, so after
// `typeset -i 16 HISTSIZE=100` the stored text is `16#64`. What decides
// whether the assignment ends is whether the floor written back is compared
// with that text or with the number it stands for: compared as text, `100`
// never equals `16#64`, every write sent the assignment message again, and the
// shell spun until it was killed. Minimal pair, both on zsh 5.9.3 under
// `zsh -f -c`: `typeset -i HISTSIZE=100; echo ok` writes `ok` here and there,
// and `typeset -i 16 HISTSIZE=100; echo ok` writes `ok` there and hung here.
//
// Every want below is the real binary's output, measured 2026-12-26 on zsh
// 5.9.3 with `-f -c`.
//
// The rows run in a **child process** with a deadline, because on a tree
// without the fix the loop is Go recursion that no context can stop: run in
// this process it would have spun for the rest of the package. The child is
// this test binary re-entered (TestHistSizeBaseHelperProcess), killed when
// the deadline passes, so a regression is a fast failure rather than a hang.
func TestHistSizeInAnotherBaseIsStillTheSize(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		{"the issue's own case", `typeset -i 16 HISTSIZE=100; echo $HISTSIZE`, "16#64\n"},
		{"a second base", `typeset -i 8 HISTSIZE=100; echo $HISTSIZE`, "8#144\n"},
		{"the control: base ten", `typeset -i HISTSIZE=100; echo $HISTSIZE`, "100\n"},
		// The floor still applies, and is written back in the base.
		{"the floor in a base", `typeset -i 16 HISTSIZE=0; echo $HISTSIZE`, "16#1\n"},
		// The size in force is the number, not the base: `16#2` is two, where
		// a scan of the text would read sixteen and keep all three.
		{"the size is the number", "typeset -i 16 HISTSIZE=2\n" + fcAdds(3) + "fc -l 1\n", "    2  b\n    3  c\n"},
		// A local copy in a base, and the outer value back after it.
		{"a local in a base", `f() { local -i 16 HISTSIZE=50; echo $HISTSIZE; }; f; echo $HISTSIZE`, "16#32\n30\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := runHistSizeChild(t, c.src); got != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, got, c.want)
			}
		})
	}
}

// histSizeBaseSource carries the script to the child. SH_TEST_-prefixed
// because that prefix is the module's re-execution channel (internal/testenv).
const histSizeBaseSource = "SH_TEST_HISTSIZE_BASE_SRC"

// TestHistSizeBaseHelperProcess is **not a test**: it is the child
// runHistSizeChild starts, and skips anywhere else.
func TestHistSizeBaseHelperProcess(t *testing.T) {
	src, ok := os.LookupEnv(histSizeBaseSource)
	if !ok {
		t.Skip("not the helper process")
	}
	out, _ := runZsh(t, t.TempDir(), src)
	fmt.Printf("<<<%s>>>", out)
}

// runHistSizeChild runs src in a re-entered copy of this binary and gives back
// what the shell wrote, failing the test if the child outlives its deadline.
// Every row ends in milliseconds, so the deadline is far from anything a slow
// runner reaches.
func runHistSizeChild(t *testing.T, src string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHistSizeBaseHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), histSizeBaseSource+"="+src)
	raw, err := cmd.Output()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("%s: the shell did not return within the deadline", src)
	}
	if err != nil {
		t.Fatalf("%s: child: %v\n%s", src, err, raw)
	}
	text := string(raw)
	start, end := strings.Index(text, "<<<"), strings.LastIndex(text, ">>>")
	if start < 0 || end < start {
		t.Fatalf("%s: the child wrote no result: %q", src, text)
	}
	return text[start+3 : end]
}
