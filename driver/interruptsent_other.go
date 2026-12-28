// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package driver

// darwin's kernel lets the wait for a program get ahead of a SIGINT or a
// SIGTERM the program sent, and can be asked about it: see
// interruptsent_darwin.go. Linux's lets it get ahead too and cannot be asked
// what was sent, only what is still in flight, which settleDeaths waits out
// for a TERM and settleInterrupts for a SIGINT (signalinflight_linux.go, #7935,
// #7956). Elsewhere nothing is noted, and the end of a hold, or of a wait a
// death could give up, waits for nothing more than the flush already does.

func heldForInterrupts(int) bool { return false }

func noteInterruptsSent() {}

func noteDeathsSent() {}

func interruptsSent() int64 { return 0 }

func deathsSent() int64 { return 0 }

func forgetSignalsSent() {}
