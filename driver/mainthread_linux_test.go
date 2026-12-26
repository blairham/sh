// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blairham/sh/internal/testenv"
)

// The shell waits for a foreground program on the process's first thread, the
// one Linux hands a signal sent to the process whenever it can take it. That is
// what makes `trap 'echo U' USR1; /bin/kill -USR1 $$; echo b` write `U b`
// every time, as bash, ksh, zsh and dash do: the thread blocked in wait4 is the
// one the kernel posts the signal to, so the runtime's handler runs before the
// wait returns (#7380). See mainthread_linux.go.
//
// The late answer itself is about 1 run in 3000 under full load, which no test
// can wait for. So this asks the kernel the question the fix turns on: which
// thread is in wait4. The shell half is taken in TestMain, on the main
// goroutine, which is where a dialect binary's Main runs.
//
// Without the lock it failed 50 runs in 50 in the pinned alpine image, idle
// and under 14 busy loops, but that is not a guarantee: an unlocked main
// goroutine could still be on the first thread when it reaches the wait, by
// chance.
func TestTheShellWaitsOnTheThreadLinuxHandsAProcessSignalTo(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	src := `/bin/sh -c 'printf r >"$1"; exec sleep 30' sh '` + ready + `'`
	cmd := exec.Command(os.Args[0])
	cmd.Env = testenv.WithoutRaceExitPause(append(os.Environ(), bgScript+"="+src))
	// A group of its own, so that the sleep goes with the shell at the end.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	defer func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}()

	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the program the shell started never wrote its ready file")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The program is running, so the shell is in wait4 or about to be.
	for {
		tid, err := threadInWait4(pid)
		if err != nil {
			t.Fatal(err)
		}
		if tid != 0 {
			if tid != pid {
				t.Errorf("the shell waits for its program on thread %d, want the first thread, %d", tid, pid)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no thread of the shell entered wait4")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// threadInWait4 returns the id of a thread of pid that is in wait4, or 0 when
// none is. /proc/PID/task/TID/syscall starts with the number of the system
// call the thread is blocked in.
func threadInWait4(pid int) (int, error) {
	tasks, err := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/task")
	if err != nil {
		return 0, err
	}
	for _, task := range tasks {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/task/" + task.Name() + "/syscall")
		if errors.Is(err, os.ErrNotExist) {
			// The thread exited between the listing and the read.
			continue
		}
		if err != nil {
			return 0, err
		}
		nr, _, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
		if nr == strconv.Itoa(syscall.SYS_WAIT4) {
			return strconv.Atoi(task.Name())
		}
	}
	return 0, nil
}
