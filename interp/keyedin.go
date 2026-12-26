// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// keyedIn reports whether m has an entry for k, answering an empty table
// without asking it. The per-name questions a declaration and its return ask
// (shadowsNothing, storesPlainly, emptyShadowReturnsPlainly) consult a dozen
// tables of attribute payloads and records that are empty in nearly every run,
// and a lookup in an empty map is still a call into the runtime; the length is
// a load (#6423).
func keyedIn[K comparable, V any](m map[K]V, k K) bool {
	if len(m) == 0 {
		return false
	}
	_, ok := m[k]
	return ok
}

// flagIn is keyedIn for a table of marks, where the entry's value is the
// answer.
func flagIn[K comparable](m map[K]bool, k K) bool {
	return len(m) != 0 && m[k]
}
