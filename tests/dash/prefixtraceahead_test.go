// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package dash_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A prefix's substitution traces into the stream the command's redirections
// opened. Measured 2026-12-28 on dash 0.5.12, five runs each from `-c` and
// from a script file: the contrast to the dialect that keeps the prefix's
// trace where it was (#8099). See interp/prefixtraceahead.go.
func TestAPrefixsTraceFollowsTheRedirections(t *testing.T) {
	t.Parallel()
	const src = `set -x; v=$(echo t >&2) true 2>err; set +x; ` +
		`while IFS= read -r l; do echo "err: $l"; done <err`
	const want = "+ v= true\n+ set +x\nerr: + echo t\nerr: t\n"
	out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
	if out != want || st != 0 {
		t.Errorf("%q:\n got %q, status %d\nwant %q, status 0", src, out, st, want)
	}
}
