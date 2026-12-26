// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"bytes"
	"os/signal"
	"strings"
	"syscall"
	"testing"

	"github.com/blairham/sh/driver"
)

// refusingOutput is a standard output that takes room bytes and refuses
// everything after them with err, as a file does past `ulimit -f` (EFBIG,
// with room the limit) and a pipe whose reader has gone does (EPIPE, with no
// room). A short write answers what it took and the error, as a write(2)
// retried by os.File does.
type refusingOutput struct {
	room int
	err  error
}

func (o *refusingOutput) Write(p []byte) (int, error) {
	if len(p) <= o.room {
		o.room -= len(p)
		return len(p), nil
	}
	n := o.room
	o.room = 0
	return n, o.err
}

// refusedWrite runs `trap 'echo c >&2' SIG; WRITE; echo after=$? >&2` with
// standard output refusing after room bytes, and answers standard error with
// its lines joined by `|` and each failed-write sentence shortened to E.
func refusedWrite(t *testing.T, sig string, room int, err error, write string) string {
	t.Helper()
	var errs bytes.Buffer
	sh := zshShell()
	sh.Stdout = &refusingOutput{room: room, err: err}
	sh.Stderr = &errs
	driver.MainArgs(sh, []string{
		"zsh", "-f", "-c",
		`x=${(l:100::x:)} w600=${(l:600::x:)} w1536=${(l:1536::x:)} w4000=${(l:4000::x:)} ` +
			`w1000=${(l:1000::x:)}; trap 'echo c >&2' ` + sig + `; ` + write + `; echo after=$? >&2`,
	})
	out := strings.TrimSpace(errs.String())
	for _, e := range []string{"write error: file too large", "write error: broken pipe"} {
		out = strings.ReplaceAll(out, e, "E")
	}
	return strings.ReplaceAll(out, "\n", "|")
}

// **A builtin's failed write is answered as a buffered stream of 1024 bytes
// answers it**, so the handler runs once for each write the stream tried and
// failed, the builtin's sentence and its failure come only from a closing
// flush that still had text, and that text is tried once more after the
// builtin (#7228, #7529). Every row was measured 2026-12-25 on zsh 5.9.3,
// `ulimit -f 1` and `exec >f` for the 512-byte room, and a pipe whose reader
// had gone for none. The output here refuses as those do, so nothing waits
// on a timer and no real signal is involved. See interp/stdiostream.go.
//
// The minimal pairs: holding the signal and the newline fixed, the word's
// size moves the answer (`echo -n` of 1535 bytes and of 1536 past the
// limit); holding the bytes fixed, splitting them into two words moves it
// (`echo -n "$w600" "$w600"` against `echo -n` of 1200 into the pipe); and
// `printf %s` of 4000 bytes against `printf %4000s x`, the same bytes once
// as a field and once as padding and a field.
func TestAFailedBuiltinWriteIsAnsweredAsABufferedStream(t *testing.T) {
	t.Cleanup(func() { signal.Reset(syscall.SIGPIPE, syscall.SIGXFSZ) })
	const pastTheLimit = 512
	for _, c := range []struct {
		sig, write string
		room       int
		want       string
	}{
		// #7228, past `ulimit -f`.
		{"XFSZ", `printf %4000s x`, pastTheLimit, "c|c|zsh:printf:1: E|zsh:1: E|c|after=1"},
		{"XFSZ", `echo "$w4000"`, pastTheLimit, "c|c|zsh:echo:1: E|zsh:1: E|c|after=1"},
		{"XFSZ", `printf %s "$w4000"`, pastTheLimit, "c|zsh:1: E|after=0"},
		{"XFSZ", `echo -n "$w1536"`, pastTheLimit, "c|zsh:1: E|after=0"},
		{"XFSZ", `echo -n "${w1536%x}"`, pastTheLimit, "c|zsh:echo:1: E|zsh:1: E|c|after=1"},
		{"XFSZ", `echo -n "$w600" "$w600"`, pastTheLimit, "c|c|zsh:echo:1: E|zsh:1: E|c|after=1"},
		{"XFSZ", `printf %5000s "$w1000"`, pastTheLimit, "c|c|c|zsh:printf:1: E|zsh:1: E|c|after=1"},
		{"XFSZ", `printf %5000s "$w600"`, pastTheLimit, "c|c|c|zsh:printf:1: E|zsh:1: E|c|after=1"},
		{"XFSZ", `printf %5000s "${w600:0:500}"`, pastTheLimit, "c|c|zsh:printf:1: E|zsh:1: E|c|after=1"},
		// #7529, into a broken pipe.
		{"PIPE", `echo -n "$w4000"`, 0, "c|zsh:1: E|after=0"},
		{"PIPE", `print -n "$w4000"`, 0, "c|zsh:1: E|after=0"},
		{"PIPE", `printf %s "$w4000"`, 0, "c|zsh:1: E|after=0"},
		{"PIPE", `echo -n "$w600$w600"`, 0, "c|zsh:1: E|after=0"},
		{"PIPE", `echo -n "$w600" "$w600"`, 0, "c|c|zsh:echo:1: E|zsh:1: E|c|after=1"},
		{"PIPE", `echo -n "$x"`, 0, "c|zsh:echo:1: E|zsh:1: E|c|after=1"},
		{"PIPE", `echo "$w4000"`, 0, "c|c|zsh:echo:1: E|zsh:1: E|c|after=1"},
		{"PIPE", `printf '%s\n%s\n' "$w4000" "$w4000"`, 0, "c|c|c|c|zsh:printf:1: E|zsh:1: E|c|after=1"},
	} {
		err := syscall.EFBIG
		if c.sig == "PIPE" {
			err = syscall.EPIPE
		}
		if got := refusedWrite(t, c.sig, c.room, err, c.write); got != c.want {
			t.Errorf("%s %s:\n got %s\nwant %s", c.sig, c.write, got, c.want)
		}
	}
}

// With the signal ignored there is no handler to run, and the stream still
// decides the sentence and the status: `echo -n` of a word the stream writes
// straight out says only the shell's sentence and keeps 0, where the same
// word with a newline fails. Measured 2026-12-25 on zsh 5.9.3.
func TestAnIgnoredWriteSignalLeavesTheStreamToDecideTheSentence(t *testing.T) {
	t.Cleanup(func() { signal.Reset(syscall.SIGPIPE, syscall.SIGXFSZ) })
	for _, c := range []struct{ write, want string }{
		{`echo -n "$w4000"`, "zsh:1: E|after=0"},
		{`echo "$w4000"`, "zsh:echo:1: E|zsh:1: E|after=1"},
	} {
		got := refusedWrite(t, "XFSZ", 512, syscall.EFBIG, `trap '' XFSZ; `+c.write)
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.write, got, c.want)
		}
	}
}

// A format's own text reaches the stream a byte at a time, so every byte past
// the first buffer's worth is a write the stream tries and fails: 4000 bytes
// of format into a broken pipe run the handler 2978 times — 2976 bytes, the
// closing flush, and the retry after the builtin. Measured 2026-12-25 on zsh
// 5.9.3 with the reader gone, 2978 exactly, with both sentences and status 1.
func TestAFormatsOwnTextFailsAByteAtATime(t *testing.T) {
	t.Cleanup(func() { signal.Reset(syscall.SIGPIPE) })
	got := refusedWrite(t, "PIPE", 0, syscall.EPIPE, `printf "$w4000"`)
	n := 0
	for _, line := range strings.Split(got, "|") {
		if line == "c" {
			n++
		}
	}
	if n != 2978 ||
		!strings.HasSuffix(got, "|zsh:printf:1: E|zsh:1: E|c|after=1") {
		t.Errorf("printf \"$w4000\": %d handler runs, ending %q; want 2978, ending in both sentences",
			n, got[max(0, len(got)-60):])
	}
}
