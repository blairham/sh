// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import "runtime"

// The shell runs its script on the process's first thread, the one Linux
// calls the thread-group leader, and stays there.
//
// # Why
//
// A signal sent to the process, as `/bin/kill -USR1 $$` sends one, is the
// kernel's to hand to one of its threads, and Linux hands it to the leader
// whenever the leader can take it (complete_signal). A shell written in C has
// one thread, so its handler runs before the wait for `/bin/kill` returns,
// and `trap 'echo U' USR1; /bin/kill -USR1 $$; echo b` writes `U b` every
// time in bash, ksh, zsh and dash.
//
// Without this, the leader is just one of the runtime's threads. The script
// can be waiting on another one, and the kernel posts the signal to the
// leader, which may be parked and not yet scheduled when the wait for
// `/bin/kill` returns. Nothing in user space can see a signal the kernel has
// posted to a thread that has not run yet: settleWhatAChildSent drains what
// the runtime holds, and the runtime does not hold it. Under full load that
// was about 1 run in 3000 answered a command late (#7380).
//
// With the script's goroutine locked here, the thread blocked in wait4 is the
// leader. The kernel posts the signal to it and wakes it, and the leader runs
// the runtime's handler on its way out of the system call, before the reaped
// status reaches the shell. The handler queues the signal in the runtime, and
// settleWhatAChildSent then waits for that queue to reach the shell's channel.
//
// # What it does not cover
//
// Only the wait the shell makes on its own goroutine. When an EXIT trap or a
// job notice has the wait run on a helper goroutine (awaitForegroundCommand),
// that goroutine is not on the leader. Those paths keep the residual.
//
// # Linux only
//
// The preference for the leader is Linux's. macOS hands a process signal to
// any thread that has it unblocked, so the lock would buy nothing there, and
// it measured 0 late in 1000 under load before this.
//
// # Why an init
//
// The runtime runs every init on the first thread, and an init that calls
// LockOSThread is the one documented way to keep main, and so Main, on it.
// Locking later, from Main, would lock whatever thread main had been moved
// to by then.
func init() { runtime.LockOSThread() }
