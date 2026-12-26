// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "testing"

// TestEveryLocaleVariableBeginsWithAnL holds storesPlainly to the shortcut it
// takes: it asks about the locale variables only for a name that begins with
// an L (#6423), so a locale variable spelled any other way would be stored
// plainly and never reach the charset it decides.
func TestEveryLocaleVariableBeginsWithAnL(t *testing.T) {
	for _, v := range localeVariables {
		if v == "" || v[0] != 'L' {
			t.Errorf("locale variable %q does not begin with L; storesPlainly would not ask about it", v)
		}
	}
}
