// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh

import (
	"strconv"
	"strings"
	"testing"
)

// The number arithmetic reads the version as is the date the version's own
// text names, so the two cannot drift apart when the version moves (#8024).
func TestTheVersionNumberIsTheDateTheTextNames(t *testing.T) {
	t.Parallel()
	fields := strings.Fields(kshVersion)
	date := strings.ReplaceAll(fields[len(fields)-1], "-", "")
	if date != strconv.Itoa(kshVersionDate) {
		t.Errorf("the text names %q and the number is %d", fields[len(fields)-1], kshVersionDate)
	}
}
