// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A prefix's substitution, and the prefix's own line, trace into the stream
// the command's redirections opened. Measured 2026-12-28 on ksh93u+, five
// runs each from `-c` and from a script file: the contrast to the dialect
// that keeps the prefix's trace where it was (#8099). See
// interp/prefixtraceahead.go.
func TestAPrefixsTraceFollowsTheRedirections(t *testing.T) {
	t.Parallel()
	const src = `set -x; v=$(echo t >&2) true 2>err; set +x; echo "err=[$(<err)]"`
	const want = "+ true\n+ 2> err\nerr=[+ echo t\n+ 1>& 2\nt\n+ v='']\n"
	out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
	if out != want || st != 0 {
		t.Errorf("%q:\n got %q, status %d\nwant %q, status 0", src, out, st, want)
	}
}
