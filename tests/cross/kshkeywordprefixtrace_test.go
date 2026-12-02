// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// A prefix to a `function`-form call over a readonly name is a cell of the
// call's own, and ksh93 writes its trace line behind the call like any other
// prefix's.
//
// Measured 2026-12-02 on ksh93u+ from a script file and under `-c` (#7494).
func TestAKeywordCallsPrefixOverAFrozenNameIsTraced(t *testing.T) {
	for _, tc := range []struct {
		src, want string
	}{
		{"readonly v=x; function g { :; }; set -x; v=ab g; set +x", "+ g\n+ v=ab\n"},
		{"readonly v=x; function g { echo in=$v; }; set -x; v=ab g; set +x", "+ g\n+ v=ab\nin=ab\n"},
		{"readonly v=x; function g { :; }; set -x; v=ab w=cd g; set +x", "+ g\n+ v=ab\n+ w=cd\n"},
		{"readonly v=x; function g { :; }; set -x; w=cd v=ab g; set +x", "+ g\n+ w=cd\n+ v=ab\n"},
		{"readonly v=x; function g { :; }; set -x; v=$((1+1)) g; set +x", "+ g\n+ v=2\n"},
		// The controls: an unfrozen name, and a program, whose prefix over a
		// frozen name ksh93 writes too.
		{"function g { :; }; set -x; v=ab g; set +x", "+ g\n+ v=ab\n"},
		{"readonly v=x; set -x; v=ab true; set +x", "+ true\n+ v=ab\n"},
	} {
		for _, route := range []interp.Route{interp.RouteScriptFile, interp.RouteCommandString} {
			t.Run(tc.src, func(t *testing.T) {
				out, _, err := presets["ksh"].Combined(t,
					dialecttest.Base{Dir: t.TempDir(), Route: route}, tc.src+"\n")
				if err != nil {
					t.Fatal(err)
				}
				if out != tc.want {
					t.Errorf("answered %q, want %q", out, tc.want)
				}
			})
		}
	}
}
