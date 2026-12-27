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
	r := newTestRunner(t, &Runner{})
	modes := []int{
		os.O_RDONLY,
		os.O_WRONLY | os.O_CREATE | os.O_TRUNC,
		os.O_WRONLY | os.O_CREATE | os.O_APPEND,
	}
	for _, flags := range modes {
		f, done := r.OpenNullRaisedForTest(flags)
		if !done || f == nil {
			t.Fatalf("flags %#x: not opened here", flags)
		}
		// Through Control rather than Fd, which would put the file in
		// blocking mode as a side effect and so answer the question asked
		// below on its own.
		var fd int
		var fdFlags, flFlags uintptr
		var fdErr, flErr syscall.Errno
		conn, err := f.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Control(func(raw uintptr) {
			fd = int(raw)
			fdFlags, _, fdErr = syscall.Syscall(syscall.SYS_FCNTL, raw, syscall.F_GETFD, 0)
			flFlags, _, flErr = syscall.Syscall(syscall.SYS_FCNTL, raw, syscall.F_GETFL, 0)
		})
		if fd < floor || fd >= ceiling {
			t.Errorf("flags %#x: descriptor %d, outside the band [%d, %d)", flags, fd, floor, ceiling)
		}
		if fdErr != 0 || fdFlags&syscall.FD_CLOEXEC == 0 {
			t.Errorf("flags %#x: not closed on exec (%#x, %v)", flags, fdFlags, fdErr)
		}
		if flErr != 0 || flFlags&syscall.O_NONBLOCK != 0 {
			t.Errorf("flags %#x: non-blocking (%#x, %v)", flags, flFlags, flErr)
		}
		if f.Name() != "/dev/null" {
			t.Errorf("flags %#x: named %q", flags, f.Name())
		}
		_ = f.Close()
	}
}
