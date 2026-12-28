// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// `.sh.version` is a stored variable and `KSH_VERSION` a reference to it, so
// **which name a store goes through does not matter**: both read it back.
// Measured 2026-12-28 on ksh93u+ 2012-08-01 under `-c`, five runs a row,
// every run identical. The version sentence is written as V, so the rows do
// not carry this shell's own.
func TestTheVersionIsStoredAndKSHVersionRefersToIt(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`typeset -p KSH_VERSION`, "typeset -n KSH_VERSION=.sh.version\n"},
		{`echo "${!KSH_VERSION}"`, ".sh.version\n"},
		{`typeset -n | grep KSH`, "KSH_VERSION=.sh.version\n"},
		{`set | grep KSH_VERSION`, "KSH_VERSION=.sh.version\n"},
		{`[[ $KSH_VERSION == "${.sh.version}" ]] && echo same`, "same\n"},
		// The minimal pair: a store through each name, read through both.
		{`KSH_VERSION=bar; echo "${.sh.version}|$KSH_VERSION"`, "bar|bar\n"},
		{`.sh.version=foo; echo "${.sh.version}|$KSH_VERSION"`, "foo|foo\n"},
		{`.sh.version+=X; echo "${.sh.version}"`, "VX\n"},
		{`.sh.version=; echo "[${.sh.version-U}][$KSH_VERSION]"`, "[][]\n"},
		{`unset KSH_VERSION; echo "[${KSH_VERSION-U}][${.sh.version}]"`, "[U][]\n"},
		{`unset .sh.version; echo "[${.sh.version-U}][${KSH_VERSION-U}]"`, "[U][U]\n"},
		{`typeset -p .sh.version`, ".sh.version=V\n"},
		{`echo "$(.sh.version=in; echo $KSH_VERSION)|$KSH_VERSION"`, "in|V\n"},
	} {
		var out, errs bytes.Buffer
		driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", c.src})
		got := out.String() + errs.String()
		got = strings.ReplaceAll(got, "'"+kshVersionSentence(t)+"'", "V")
		got = strings.ReplaceAll(got, kshVersionSentence(t), "V")
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.src, got, c.want)
		}
	}
}

// No whole-shell listing shows a name stored under the shell's own namespace,
// the version included, while a name asked for by name is answered. Measured
// the same way.
func TestTheShellsOwnNamespaceIsNotListed(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`.sh.foo=1; .bar=2; set | grep -E '^\.'`, ".bar=2\n"},
		{`.sh.foo=1; typeset -p | grep -E 'sh\.'`, "typeset -n KSH_VERSION=.sh.version\n"},
		{`readonly .sh.foo=1; readonly -p | grep -c 'sh\.'`, "0\n"},
		{`.sh.foo=1; typeset -p .sh.foo`, ".sh.foo=1\n"},
	} {
		var out, errs bytes.Buffer
		driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", c.src})
		if got := out.String() + errs.String(); got != c.want {
			t.Errorf("%s: %q, want %q", c.src, got, c.want)
		}
	}
}

// kshVersionSentence is the version this shell starts with, read from it.
func kshVersionSentence(t *testing.T) string {
	t.Helper()
	var out, errs bytes.Buffer
	driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", `printf %s "${.sh.version}"`})
	if !strings.HasPrefix(out.String(), "Version ") {
		t.Fatalf("the version reads %q", out.String()+errs.String())
	}
	return out.String()
}
