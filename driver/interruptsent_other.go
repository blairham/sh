// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package driver

// Only darwin's kernel lets the wait for a program get ahead of a SIGINT or a
// SIGTERM the program sent: see interruptsent_darwin.go. Elsewhere nothing is
// noted, and the end of a hold, or of a wait a death could give up, waits for
// nothing more than the flush already does.

func heldForInterrupts(int) bool { return false }

func noteInterruptsSent() {}

func noteDeathsSent() {}

func interruptsSent() int64 { return 0 }

func deathsSent() int64 { return 0 }

func forgetSignalsSent() {}
