// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"regexp"
	"strings"
	"testing"
)

// **A killed program's notice is located at a mark the construct around it
// set, in bash, and not at the program's own line** (#7619). A complete
// command at the top of the text sets the mark to the line it ends on, a
// function call to the line its body opens on, a `for` and a `case` to their
// own first line, and a `( … )`, inside the copy, to the line of its `)`.
// Nothing else moves it, and each of those puts it back.
//
// The construct decides, not the program's line: the pairs below hold the
// program on the same line and change only what it is inside.
//
// Measured 2026-12-25 on GNU bash 5.3.20, the same under `-c`, a script file
// and standard input; K is `/bin/sh -c 'kill -USR1 $$'`. Each row's lines are
// what bash wrote. Before this change, this shell wrote the line K is on in
// every row but the top-level ones.
func TestAKilledNoticeIsLocatedAtTheEnclosingMark(t *testing.T) {
	const k = `/bin/sh -c 'kill -USR1 $$'`
	// Not anchored: a select's `#? ` prompt is on the line before the notice.
	at := regexp.MustCompile(`bash: line ([0-9]+): `)
	for _, c := range []struct {
		name, script string
		lines        []string
	}{
		// A function call: the line its body opens on.
		{"in a function", "f() {\n:\nK\n}\n:\nf", []string{"1"}},
		{"at the top, the same line", ":\n:\nK\n:", []string{"3"}},
		{"a body opening on a later line", "h()\n{\n:; K\n}\nh", []string{"2"}},
		{"after a call has returned", "f() { :; }\ng() {\n:\nf\nK\n}\ng", []string{"2"}},
		// What moves the mark inside a function, and what does not.
		{"an if in a function", "f() {\n:\nif :; then\nK\nfi\n}\nf", []string{"1"}},
		{"a while in a function", "f() {\n:\nwhile :; do\nK\nbreak\ndone\n}\nf", []string{"1"}},
		{"a brace group in a function", "f() {\n:\n{\nK\n:\n}\n}\nf", []string{"1"}},
		{"a for in a function", "f() {\n:\nfor i in 1; do\nK\ndone\nK\n}\nf", []string{"3", "1"}},
		{"an arithmetic for in a function", "f() {\n:\nfor ((i=0;i<1;i++)); do\nK\ndone\n}\nf", []string{"1"}},
		{"a case in a function", "f() {\n:\ncase x in\nx)\nK\nesac\n}\nf", []string{"3"}},
		{"parentheses in a function", "f() {\n:\n(\nK\n:\n)\n}\nf", []string{"6"}},
		{"parentheses dying in a function", "f() {\n:\n( kill -USR1 $BASHPID )\n:\n}\nf", []string{"1"}},
		// The program the copy would have exec'd is the parentheses dying,
		// against K not being the tail just above.
		{"parentheses exec'ing K in a function", "f() {\n:\n(\n:\nK\n)\n}\nf", []string{"1"}},
		{"a parenthesized body exec'ing K", "f() (\n:\nK\n)\nf", []string{"1"}},
		{"a parenthesized body running K", "f() (\n:\nK\n:\n)\nf", []string{"5"}},
		// An and-or list is exec'd only where it is the whole list: the
		// number of statements decides, not the and-or list (#7696).
		{"parentheses exec'ing an and-or list in a function", "f() {\n:\n(\ntrue && K\n)\n}\nf", []string{"1"}},
		{"parentheses running an and-or list after a statement", "f() {\n:\n(\n:\ntrue && K\n)\n}\nf", []string{"6"}},
		// But a pipeline as the tail is a job the copy lists itself.
		{"a pipeline as the parentheses' tail", "f() {\n:\n(\n: | K\n)\n}\nf", []string{"5"}},
		{"a select in a function", "f() {\n:\nselect x in a; do\nK\nbreak\ndone <<<1\n}\nf", []string{"3"}},
		{"a pipeline in a function", "f() {\n:\n: | K\n}\nf", []string{"1"}},
		// At the top: the line the complete command ends on.
		{"an if at the top", ":\nif :; then\n:\nK\nfi", []string{"5"}},
		{"a for at the top", ":\nfor i in 1; do\n:\nK\ndone", []string{"2"}},
		{"a select at the top", ":\nselect x in a; do\n:\nK\nbreak\ndone <<<1", []string{"2"}},
		{"an and-or list at the top", "K &&\n:", []string{"2"}},
		// A wait is a command of its own and locates its own notice.
		{"a wait in a function", "f() {\n:\nK &\n:\nwait $!\n}\nf", []string{"5"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			script := strings.ReplaceAll(c.script, "K", k)
			_, _, errs := runInAGroup(t, "bash", script)
			matches := at.FindAllStringSubmatch(errs, -1)
			got := make([]string, 0, len(matches))
			for _, m := range matches {
				got = append(got, m[1])
			}
			if strings.Join(got, " ") != strings.Join(c.lines, " ") {
				t.Errorf("located at lines %q, want %q (stderr %q)", got, c.lines, errs)
			}
		})
	}
}
