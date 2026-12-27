// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package interp_test

import (
	"testing"

	. "github.com/blairham/sh/interp"
)

// The null device is opened without the look openRegularRaised gives a
// regular file, which only ever sent it down the ordinary road (#6423). So
// what it is opened for still comes out the same: writes vanish, a read meets
// the end at once, a descriptor held on it takes the number written, and a
// substitution published beside a redirection of it is published where it
// would be with no redirection at all.
func TestTheNullDeviceIsOpenedAsBefore(t *testing.T) {
	if measuredInAQuietDescriptorTable(t) {
		return
	}
	src := `echo gone >/dev/null; read x </dev/null; echo "st=$? x=[$x]"
exec 3>/dev/null; echo gone >&3; echo kept 2>/dev/null; exec 3>&-
plain=$(echo <(true)); nulled=$(echo <(true) 2>/dev/null)
[ "$plain" = "$nulled" ] && echo same || echo "plain=$plain nulled=$nulled"`
	got := runOwnDescriptors(t, SavedStreamsAndPipeReadEndsTakeNumbers, src)
	if want := "st=1 x=[]\nkept\nsame\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
