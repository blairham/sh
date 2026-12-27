// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package interp_test

import (
	"os"
	"syscall"
	"testing"

	. "github.com/blairham/sh/interp"
)

// The null device is opened without the look openRegularRaised gives a
// regular file, which only ever sent it down the ordinary road, and then by a
// bare open rather than that road (#6423). So what it is opened for still
// comes out the same: writes vanish, a read meets the end at once — for a
// child as for the shell — a descriptor held on it takes the number written, and a
// substitution published beside a redirection of it is published where it
// would be with no redirection at all.
func TestTheNullDeviceIsOpenedAsBefore(t *testing.T) {
	if measuredInAQuietDescriptorTable(t) {
		return
	}
	src := `echo gone >/dev/null; read x </dev/null; echo "st=$? x=[$x]"
exec 3>/dev/null; echo gone >&3; echo kept 2>/dev/null; exec 3>&-
/bin/cat </dev/null; echo "cat=$?"; echo gone | /bin/cat >/dev/null; echo "w=$?"
exec 4>/dev/null; echo gone | /bin/cat >&4; echo "held=$?"; exec 4>&-
plain=$(echo <(true)); nulled=$(echo <(true) 2>/dev/null)
[ "$plain" = "$nulled" ] && echo same || echo "plain=$plain nulled=$nulled"`
	got := runOwnDescriptors(t, SavedStreamsAndPipeReadEndsTakeNumbers, src)
	if want := "st=1 x=[]\nkept\ncat=0\nw=0\nheld=0\nsame\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The bare open hands back what the ordinary road did: a descriptor in the
// band a substitution's park steps over, closed on exec, and in blocking mode,
// which is the mode a program it is handed to expects (#6423). Nothing a script
// prints can see the number, which is what a body parking beside it races
// against, so it is asked of the file.
func TestTheNullDeviceLandsInTheBand(t *testing.T) {
	floor, ceiling := PrivateBandForTest()
	r := &Runner{}
	for _, flags := range []int{os.O_RDONLY, os.O_WRONLY | os.O_CREATE | os.O_TRUNC, os.O_WRONLY | os.O_CREATE | os.O_APPEND} {
		f, done := r.OpenNullRaisedForTest(flags)
		if !done || f == nil {
			t.Fatalf("flags %#x: not opened here", flags)
		}
		fd := int(f.Fd())
		if fd < floor || fd >= ceiling {
			t.Errorf("flags %#x: descriptor %d, outside the band [%d, %d)", flags, fd, floor, ceiling)
		}
		if got, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0); errno != 0 || got&syscall.FD_CLOEXEC == 0 {
			t.Errorf("flags %#x: not closed on exec (%#x, %v)", flags, got, errno)
		}
		if got, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFL, 0); errno != 0 || got&syscall.O_NONBLOCK != 0 {
			t.Errorf("flags %#x: non-blocking (%#x, %v)", flags, got, errno)
		}
		if f.Name() != "/dev/null" {
			t.Errorf("flags %#x: named %q", flags, f.Name())
		}
		_ = f.Close()
	}
}
