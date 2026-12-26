// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"testing"

	"github.com/blairham/sh/interp"
)

// GlobbedResultTakesFilenameExpansion decides whether a `~` that the value of
// a globbed expansion begins with is a tilde, at the head of a word and
// nowhere else, and it is read only where GlobExpansionResults says the
// result is a pattern at all (#7774). The two axes are held apart here, so a
// reading that keys the tilde on either one alone fails a row.
func TestAGlobbedResultsTildeFollowsItsOwnAxis(t *testing.T) {
	t.Parallel()
	const src = `HOME=/h; x='~/a'
y=$x; echo "assign:$y"
echo "word:" $x
y=pre$x; echo "mid:$y"
y="$x"; echo "quoted:$y"
y=$(echo '~'); echo "cmdsub:$y"
case /h/a in $x) echo case;; *) echo nocase;; esac
`
	for _, row := range []struct {
		name         string
		globs, tilde interp.Answer
		want         string
	}{
		{"both", interp.Yes, interp.Yes, "assign:/h/a\nword: /h/a\nmid:pre~/a\nquoted:~/a\ncmdsub:/h\ncase\n"},
		{"globbed only", interp.Yes, interp.No, "assign:~/a\nword: ~/a\nmid:pre~/a\nquoted:~/a\ncmdsub:~\nnocase\n"},
		{"tilde only", interp.No, interp.Yes, "assign:~/a\nword: ~/a\nmid:pre~/a\nquoted:~/a\ncmdsub:~\nnocase\n"},
	} {
		out, st := run(t, src, func(r *interp.Runner) {
			r.Semantics.GlobExpansionResults = row.globs
			r.Semantics.GlobbedResultTakesFilenameExpansion = row.tilde
		})
		if st != 0 || out != row.want {
			t.Errorf("%s: status %d, got:\n%s\nwant:\n%s", row.name, st, out, row.want)
		}
	}
}
