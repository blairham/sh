// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package embed_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blairham/sh/embed"
)

// newShell starts a shell in a directory of the test's own, with a TMPDIR of
// its own, so nothing it does reaches the real user's state.
func newShell(t *testing.T, dialect string, opts ...embed.Option) *embed.Shell {
	t.Helper()
	env := []string{"TMPDIR=" + t.TempDir(), "HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	all := append([]embed.Option{embed.WithDir(t.TempDir()), embed.WithEnv(env)}, opts...)
	sh, err := embed.New(dialect, all...)
	if err != nil {
		t.Fatalf("New(%q): %v", dialect, err)
	}
	t.Cleanup(func() { sh.Close(context.Background()) })
	return sh
}

func TestEveryListedDialectStarts(t *testing.T) {
	t.Parallel()
	names := embed.Dialects()
	if len(names) != 7 {
		t.Fatalf("Dialects() = %v, want seven names", names)
	}
	for _, name := range names {
		sh := newShell(t, name)
		status, out, err := sh.Eval(context.Background(), `echo ok`)
		if err != nil || status != 0 || out != "ok\n" {
			t.Errorf("%s: echo ok gave (%d, %q, %v)", name, status, out, err)
		}
	}
}

func TestAnUnknownDialectIsAnError(t *testing.T) {
	t.Parallel()
	if _, err := embed.New("fish"); err == nil || !strings.Contains(err.Error(), "bash") {
		t.Errorf("New(fish) = %v, want an error naming the dialects", err)
	}
}

// The agent builtin: its operands without the name, the status it returns,
// the pipe it is on, the file it is redirected to, and a command
// substitution around it.
func TestABuiltinSeesTheStreamsTheScriptGaveIt(t *testing.T) {
	t.Parallel()
	for _, dialect := range []string{"bash", "zsh", "ksh", "dash"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			sh := newShell(t, dialect)
			var calls [][]string
			sh.Register("ai", func(_ context.Context, io embed.IO, args []string) int {
				calls = append(calls, args)
				in, _ := readAll(io.Stdin)
				_, _ = io.Stdout.Write(bytes.ToUpper(in))
				_, _ = io.Stderr.Write([]byte("note\n"))
				return len(args)
			})
			ctx := context.Background()

			status, out, err := sh.Eval(ctx, `printf 'diff' | ai review now`)
			if err != nil || status != 2 || out != "DIFF" {
				t.Errorf("pipe: (%d, %q, %v), want (2, \"DIFF\", nil)", status, out, err)
			}
			if len(calls) != 1 || strings.Join(calls[0], ",") != "review,now" {
				t.Errorf("args = %q, want [review now]", calls)
			}

			_, out, _ = sh.Eval(ctx, `x=$(echo hi | ai); echo "got $x"`)
			if out != "got HI\n" {
				t.Errorf("substitution: %q", out)
			}

			_, out, _ = sh.Eval(ctx, `echo abc | ai >f 2>/dev/null; cat <f; echo "status $?"`)
			if out != "ABC\nstatus 0\n" {
				t.Errorf("redirection: %q", out)
			}
		})
	}
}

func TestRegisterReplacesADialectBuiltin(t *testing.T) {
	t.Parallel()
	sh := newShell(t, "bash")
	sh.Register("echo", func(_ context.Context, io embed.IO, _ []string) int {
		_, _ = io.Stdout.Write([]byte("mine\n"))
		return 0
	})
	if _, out, _ := sh.Eval(context.Background(), `echo hi`); out != "mine\n" {
		t.Errorf("echo gave %q", out)
	}
}

// The router predicate: 0 matches, non-zero does not, and a rule that does not
// parse is told apart from a rule whose command exited with the syntax status.
func TestAPredicateSeparatesNoMatchFromABrokenRule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cases := []struct {
		rule    string
		status  int
		parse   bool
		comment string
	}{
		{`[ 25 -gt 20 ]`, 0, false, "match"},
		{`[ 5 -gt 20 ]`, 1, false, "no match"},
		{`exit 2`, 2, false, "the syntax status from a command is not a parse failure"},
		{`if then`, 2, true, "a broken rule"},
	}
	for _, c := range cases {
		sh := newShell(t, "bash")
		status, err := sh.Run(ctx, c.rule)
		if status != c.status || errors.Is(err, embed.ErrParse) != c.parse {
			t.Errorf("%s: %q gave (%d, %v), want status %d, parse error %v",
				c.comment, c.rule, status, err, c.status, c.parse)
		}
	}
}

func TestAParseFailureDoesNotEndTheShell(t *testing.T) {
	t.Parallel()
	sh := newShell(t, "bash")
	ctx := context.Background()
	if _, err := sh.Run(ctx, `v=1; if then`); !errors.Is(err, embed.ErrParse) {
		t.Fatalf("err = %v, want ErrParse", err)
	}
	status, out, err := sh.Eval(ctx, `echo next`)
	if err != nil || status != 0 || out != "next\n" {
		t.Errorf("after a parse failure: (%d, %q, %v)", status, out, err)
	}
}

func TestStateCarriesFromOneInputToTheNext(t *testing.T) {
	t.Parallel()
	sh := newShell(t, "zsh")
	ctx := context.Background()
	if _, err := sh.Run(ctx, `v=kept; f() { echo "f $v"; }; mkdir d; cd d`); err != nil {
		t.Fatal(err)
	}
	_, out, err := sh.Eval(ctx, `f; echo "${PWD##*/}"`)
	if err != nil || out != "f kept\nd\n" {
		t.Errorf("second input: (%q, %v)", out, err)
	}
}

func TestExitEndsTheShellAndCloseRunsTheExitTrapOnce(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	sh := newShell(t, "bash", embed.WithIO(nil, &out, nil))
	ctx := context.Background()
	if _, err := sh.Run(ctx, `trap 'echo bye' EXIT`); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("the EXIT trap ran between inputs: %q", out.String())
	}
	if status := sh.Close(ctx); status != 0 || out.String() != "bye\n" {
		t.Errorf("Close: (%d, %q)", status, out.String())
	}
	if sh.Close(ctx); out.String() != "bye\n" {
		t.Errorf("a second Close ran the trap again: %q", out.String())
	}
	if _, err := sh.Run(ctx, `echo late`); !errors.Is(err, embed.ErrClosed) {
		t.Errorf("Run after Close: %v, want ErrClosed", err)
	}

	sh2 := newShell(t, "bash")
	if status, err := sh2.Run(ctx, `exit 3`); status != 3 || err != nil {
		t.Errorf("exit 3: (%d, %v)", status, err)
	}
	if status, err := sh2.Run(ctx, `echo late`); status != 3 || !errors.Is(err, embed.ErrExited) {
		t.Errorf("Run after exit: (%d, %v), want (3, ErrExited)", status, err)
	}
}

// exec and a self-aimed fatal signal end the script and never the process
// holding it: this test reaching its last line is the assertion.
func TestTheShellNeverTakesOverTheProcess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sh := newShell(t, "bash")
	if _, err := sh.Run(ctx, `exec true`); err != nil {
		t.Errorf("exec: %v", err)
	}
	sh2 := newShell(t, "bash")
	status, _ := sh2.Run(ctx, `kill -TERM $$`)
	if status == 0 {
		t.Errorf("kill -TERM $$ left status 0")
	}
}

func TestNilStreamsAreEmptyRatherThanTheProcesses(t *testing.T) {
	t.Parallel()
	sh, err := embed.New("bash")
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close(context.Background())
	if _, err := sh.Run(context.Background(), `read -r x; echo "[$x]"; echo err >&2`); err != nil {
		t.Errorf("run: %v", err)
	}
	// Nothing to compare on the process's streams from inside the test, so
	// the claim checked is the one Eval can see: the input was empty.
	if _, out, _ := sh.Eval(context.Background(), `read -r x; echo "[$x] $?"`); out != "[] 1\n" {
		t.Errorf("read from an empty stdin: %q", out)
	}
}

func TestACanceledContextStopsTheInput(t *testing.T) {
	t.Parallel()
	sh := newShell(t, "bash")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := sh.Run(ctx, `while :; do :; done`)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want DeadlineExceeded", err)
	}
	if _, out, err := sh.Eval(context.Background(), `echo after`); err != nil || out != "after\n" {
		t.Errorf("after the cancellation: (%q, %v)", out, err)
	}
}

// Two shells in one process, run at once, each with its own directory and its
// own traps. #7044, #7052 and #4499 are the regressions this rests on.
func TestTwoShellsRunAtOnceAndStayApart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dirs := []string{t.TempDir(), t.TempDir()}
	outs := []*bytes.Buffer{{}, {}}
	shells := make([]*embed.Shell, 2)
	for i := range shells {
		shells[i] = newShell(t, "bash", embed.WithDir(dirs[i]), embed.WithIO(nil, outs[i], nil))
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, sh := range shells {
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := []string{"a", "b"}[i]
			_, errs[i] = sh.Run(ctx, `trap 'echo `+name+` caught' USR1
trap '' INT
mkdir sub && cd sub && : > here.`+name+`
kill -USR1 $$
echo "$PWD"`)
		}()
	}
	wg.Wait()
	for i, name := range []string{"a", "b"} {
		if errs[i] != nil {
			t.Fatalf("shell %s: %v", name, errs[i])
		}
		want := name + " caught\n" + filepath.Join(dirs[i], "sub") + "\n"
		if got := outs[i].String(); !sameDir(got, want) {
			t.Errorf("shell %s wrote %q, want %q", name, got, want)
		}
		if _, err := os.Stat(filepath.Join(dirs[i], "sub", "here."+name)); err != nil {
			t.Errorf("shell %s: %v", name, err)
		}
	}
	// One shell's trap is not the other's.
	_, out, _ := shells[0].Eval(ctx, `trap -p INT USR1`)
	_, out2, _ := shells[1].Eval(ctx, `trap - USR1; trap -p USR1; echo .`)
	if !strings.Contains(out, "echo a caught") || out2 != ".\n" {
		t.Errorf("traps crossed: %q / %q", out, out2)
	}
	if _, out, _ = shells[0].Eval(ctx, `trap -p USR1`); !strings.Contains(out, "echo a caught") {
		t.Errorf("shell b's trap reset reached shell a: %q", out)
	}
}

// sameDir compares output holding a directory, allowing for /var and
// /private/var naming one directory on macOS.
func sameDir(got, want string) bool {
	norm := func(s string) string { return strings.ReplaceAll(s, "/private/var/", "/var/") }
	return norm(got) == norm(want)
}
