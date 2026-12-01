// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"fmt"
	"unicode"
)

// visibleRune is a character decoded under a UTF-8 locale, written the way
// the one shell that writes a word visibly writes it: as itself where the
// character prints, and otherwise in an escaped form — `\M-` and the caret
// form for U+0080–U+00FF, `\uXXXX` in the rest of the Basic Multilingual
// Plane, `\UXXXXXXXX` above it, the hex in lower case. `${(V)x}` and every
// diagnostic that names a word agree on each row. Measured 2026-10-15 and
// 2026-12-01 on zsh 5.9.2 on macOS, `LANG=en_US.UTF-8`:
//
//	U+0080, U+0085, U+009F   \M-^@, \M-^E, \M-^_
//	U+00AD                   \M--
//	U+0378, U+200B, U+2028   \u0378, \u200b, \u2028
//	U+FEFF, U+FFFF           \ufeff, \uffff
//	U+1FFFE                  \U0001fffe
//	U+00A0, U+3000, U+E0001  written as they are
//
// where this shell wrote every one raw (#6725).
//
// Whether a character prints is the platform C library's answer in the
// reference, and that is the part that cannot be copied whole. A sweep of
// every code point through `${(V)}` against Go's unicode.IsPrint disagreed on
// 158,612 code points in 256 ranges, and they split two ways. In 237 ranges
// the reference escapes what Go prints: characters assigned in Unicode
// versions newer than the table macOS's libc carries, which a different libc
// would answer differently again — so those follow the Unicode this shell is
// built with, a choice of this implementation and not a measurement. In 19
// ranges the reference prints what Go does not, and those are a fixed list of
// characters rather than a version: printedAnyway holds them.
func visibleRune(u rune) string {
	switch {
	case u < 0x80:
		return niceRangeChar(u)
	case runePrints(u):
		return string(u)
	case u <= 0xff:
		return `\M-` + niceRangeChar(u-0x80)
	case u <= 0xffff:
		return fmt.Sprintf(`\u%04x`, u)
	}
	return fmt.Sprintf(`\U%08x`, u)
}

// runePrints is unicode.IsPrint, widened by the ranges the reference prints
// and Go does not. See visibleRune.
func runePrints(u rune) bool {
	return unicode.IsPrint(u) || unicode.Is(printedAnyway, u)
}

// printedAnyway is every range the reference writes as itself and Go's
// unicode.IsPrint does not class as printing: spaces other than U+0020, the
// format characters that carry a visible mark, the private-use areas and the
// tag characters. Measured by the sweep visibleRune describes.
var printedAnyway = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x00a0, Hi: 0x00a0, Stride: 1},
		{Lo: 0x0600, Hi: 0x0605, Stride: 1},
		{Lo: 0x061c, Hi: 0x061c, Stride: 1},
		{Lo: 0x06dd, Hi: 0x06dd, Stride: 1},
		{Lo: 0x08e2, Hi: 0x08e2, Stride: 1},
		{Lo: 0x1680, Hi: 0x1680, Stride: 1},
		{Lo: 0x2000, Hi: 0x200a, Stride: 1},
		{Lo: 0x202f, Hi: 0x202f, Stride: 1},
		{Lo: 0x205f, Hi: 0x2064, Stride: 1},
		{Lo: 0x2066, Hi: 0x2069, Stride: 1},
		{Lo: 0x3000, Hi: 0x3000, Stride: 1},
		{Lo: 0xe000, Hi: 0xf8ff, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x110bd, Hi: 0x110bd, Stride: 1},
		{Lo: 0x1bca0, Hi: 0x1bca3, Stride: 1},
		{Lo: 0x1d173, Hi: 0x1d17a, Stride: 1},
		{Lo: 0xe0001, Hi: 0xe0001, Stride: 1},
		{Lo: 0xe0020, Hi: 0xe007f, Stride: 1},
		{Lo: 0xf0000, Hi: 0xffffd, Stride: 1},
		{Lo: 0x100000, Hi: 0x10ffff, Stride: 1},
	},
}
