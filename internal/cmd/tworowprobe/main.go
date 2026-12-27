// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Command tworowprobe drives a dialect binary through a pseudo-terminal with a
// two-row prompt and reports what reached the screen.
//
// #2469 fixed the ladder of upper rows a two-row prompt left behind, and
// measured it at the repl layer. This asks the same question of the shipped
// binary, which is the thing a person actually runs — components can each
// match the shell they imitate while the composition of them does not.
//
// It drives `bash` and not `zsh`: the prompt is handed over in the
// environment, and bash takes PS1 from there for an interactive shell where
// zsh does not, so a zsh run never reaches the prompt this waits for.
//
// -paste asks the other half, which is what the two-row run turned up on the
// way past: ours wrote no bracketed-paste mode around its prompt at all, so the
// markers below were injected by hand rather than by a terminal. That was
// #2775, and this is the reproducer it was filed from — the mode is written
// now, and both halves of a run against a built binary should read as real
// bash's do:
//
//	\x1b[?2004hUPPERROW\r\nREADY> echo one\r\n\x1b[?2004l\rone\r\n…
//	READY> \x1b[7mecho PASTED\x1b[27m
//
// The markers still go in by hand here, because the terminal on the other end
// of this pty is a Go program and not one that pastes.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/blairham/sh/internal/pty"
	"github.com/blairham/sh/internal/smoke"
)

const (
	upper = "UPPERROW"
	ready = "READY> "
)

func ps1(one bool) string {
	if one {
		return "PS1=" + ready
	}
	return "PS1=" + upper + "\n" + ready
}

func main() { os.Exit(run()) }

// run is the program, returning its exit status so that the deferred cleanup
// runs before the process ends.
func run() int {
	bin := flag.String("bin", "", "the dialect binary to drive")
	name := flag.String("name", "bash", "argv[0] to invoke it under")
	one := flag.Bool("one", false, "use a one-row prompt instead of two")
	paste := flag.Bool("paste", false, "send a bracketed paste instead of recalling history")
	flag.Parse()
	if *bin == "" {
		fmt.Fprintln(os.Stderr, "tworowprobe: -bin is required")
		return 2
	}

	home, err := os.MkdirTemp("", "tworow")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// Discarded on purpose, and the same way every other cleanup here
	// discards: this is a scratch home under the system temporary directory
	// and the run is about to end, so a failed removal has nobody to tell and
	// nothing to undo.
	defer func() { _ = os.RemoveAll(home) }()

	control, terminal, err := pty.Open()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := pty.SetSize(terminal, 24, 80); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	cmd := exec.CommandContext(context.Background(), *bin)
	cmd.Args = []string{*name}
	cmd.Dir = home
	cmd.Env = []string{
		"HOME=" + home,
		"PATH=/usr/bin:/bin",
		"TERM=xterm-256color",
		ps1(*one),
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal, terminal, terminal
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_ = terminal.Close()

	screen := smoke.Watch(control)
	if err := screen.Await(ready, 15*time.Second); err != nil {
		fmt.Fprintf(os.Stderr, "no two-row prompt arrived: %v\nscreen so far:\n%s\n", err, smoke.Readable(screen.Text()))
		return 1
	}
	atPrompt := strings.Count(screen.Text(), upper)

	// One line of history to recall, then the interaction #2469 measured:
	// three Ups, a Down, and a keystroke.
	send := func(s string) { _, _ = control.WriteString(s); time.Sleep(150 * time.Millisecond) }
	send("echo one\r")
	_ = screen.Await("one", 5*time.Second)
	send("echo two\r")
	_ = screen.Await("two", 5*time.Second)

	if *paste {
		send("\x1b[200~echo PASTED\x1b[201~")
		time.Sleep(600 * time.Millisecond)
		txt := screen.Text()
		if n := len(txt); n > 200 {
			txt = txt[n-200:]
		}
		fmt.Printf("after a bracketed paste, the line reads: %q\n", txt)
		send("Z")
		time.Sleep(400 * time.Millisecond)
		t2 := screen.Text()
		if n := len(t2); n > 120 {
			t2 = t2[n-120:]
		}
		fmt.Printf("then a plain Z keystroke:            %q\n", t2)
		send("\x03")
		send("exit\r")
		_ = cmd.Wait()
		return 0
	}
	before := strings.Count(screen.Text(), upper)
	send("\x1b[A")
	send("\x1b[A")
	send("\x1b[A")
	send("\x1b[B")
	send("x")
	time.Sleep(500 * time.Millisecond)
	after := strings.Count(screen.Text(), upper)

	send("\x03")
	send("exit\r")
	_ = cmd.Wait()

	fmt.Printf(
		"upper row on screen: %d at the first prompt, %d before the recall, %d after three Ups + a Down + a keystroke\n",
		atPrompt,
		before,
		after,
	)
	// Zero is the answer #2469 landed and the answer real bash gives; a
	// ladder of upper rows is what the bug looked like.
	fmt.Printf("the recall interaction added %d copies of the upper row (want 0)\n", after-before)
	fmt.Printf("\nlast of the screen:\n%s\n", smoke.Readable(smoke.LastLines(screen.Text(), 6)))
	txt := screen.Text()
	if n := len(txt); n > 260 {
		txt = txt[n-260:]
	}
	fmt.Printf("\nraw tail: %q\n", txt)
	return 0
}
