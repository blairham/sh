// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package driver

// Linux is asked whether a TERM is still on its way to the runtime as a wait
// settles, and a SIGINT as a hold ends: see signalinflight_linux.go. darwin's
// kqueue counts sends instead (interruptsent_darwin.go), and elsewhere nothing
// is asked.
func awaitDeathsInFlight() {}

func awaitInterruptsInFlight() {}
