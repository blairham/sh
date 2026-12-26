// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A value holding U+FDE8–U+FDEB is the value's own text wherever it is
// expanded. These are the code points the tilde-through marks are spelled in.
// Read as marks, they were dropped from every word and assignment in every
// dialect, and one in front of a `~` expanded the value as a home. Measured
// 2026-12-25: bash 5.3.20 keeps `x=$'a\ufde8b'` at three characters through
// `y=$x`, and zsh 5.9.2 prints a read line `\ufdeb~[foo]` back as it was,
// with no lookup (#7602). The rows hold the construct fixed and move only the
// code point.
func TestAValueHoldingATildeMarkIsText(t *testing.T) {
	for _, mark := range []string{"\uFDE8", "\uFDE9", "\uFDEA", "\uFDEB"} {
		value := "a" + mark + "~/x"
		src := `read -r x <v
echo "$x"; echo $x; y=$x; echo "$y"; z=b:$x; echo "$z"
echo "${x#a}"; case "$x" in "$x") echo self;; esac`
		want := value + "\n" + value + "\n" + value + "\nb:" + value + "\n" +
			mark + "~/x\nself\n"
		for name, p := range presets {
			t.Run(name+"/"+value, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "v"), []byte(value+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				out, _, err := p.Combined(t, dialecttest.Base{Dir: dir, Vars: map[string]string{"HOME": "/H"}}, src)
				if err != nil {
					t.Fatal(err)
				}
				if out != want {
					t.Errorf("got %q, want %q", out, want)
				}
			})
		}
	}
}

// The tilde-through marks a word writes are still read: the same prefixes
// written in the source come to a home in the dialects that read a name
// through a quote, as they did before (#7602).
func TestATildeWrittenThroughAQuoteStillExpands(t *testing.T) {
	out, _, err := presets["zsh"].Combined(t, dialecttest.Base{
		Dir: t.TempDir(), Vars: map[string]string{"HOME": "/H"},
	}, `e=; echo ~"/x" ~$e/y; v=~"/x":~"/y"; echo $v; echo ${q:-~"/z"}; case /H/x in ~"/x") echo arm;; esac`)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/H/x /H/y\n/H/x:/H/y\n/H/z\narm\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

// A value holding one of the tilde marks' code points is the value's own text
// in a word that wrote tilde marks too. There the two were the same text by
// the time the marks were read, so `e=; y=~$e$x` with x `/\ufde9b` lost the
// value's character in zsh, and ksh lost a U+FDE8 the same way. Measured
// 2026-12-26 with HOME=/H: zsh 5.9.3 writes `/H` and the value whole for all
// three spellings below, and bash 5.3, ksh93u+ and dash leave the `~` and the
// value whole, for every code point from U+FDE7 to U+FDEF (#7602).
func TestAValueBesideAWrittenTildeMarkIsText(t *testing.T) {
	src := "e=\nread -r x <v\ny=~$e$x; z=~\"$e\"$x; set -- ~$e$x\nprintf '%s|%s|%s\\n' \"$y\" \"$z\" \"$1\"\n"
	for c := '\uFDE7'; c <= '\uFDEF'; c++ {
		value := "/" + string(c) + "b"
		for name, p := range presets {
			head := "~"
			if name == "zsh" {
				head = "/H"
			}
			t.Run(name+"/"+value, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "v"), []byte(value+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				out, _, err := p.Combined(t, dialecttest.Base{Dir: dir, Vars: map[string]string{"HOME": "/H"}}, src)
				if err != nil {
					t.Fatal(err)
				}
				if want := head + value + "|" + head + value + "|" + head + value + "\n"; out != want {
					t.Errorf("got %q, want %q", out, want)
				}
			})
		}
	}
}
