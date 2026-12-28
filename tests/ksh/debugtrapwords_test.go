// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// The DEBUG trap fires once a simple command's words are expanded, it fires
// inside a `function` body as well as a POSIX one, and its action reads the
// expanded command in `${.sh.command}`. Measured 2026-12-28 on ksh93u+
// 2012-08-01, `-c`, five runs a row, every run identical (#8001).

func runKshDebug(t *testing.T, src string) (string, int) {
	t.Helper()
	out, st, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: t.TempDir()}, src)
	if err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	return out, st
}

type kshDebugRow struct {
	name, src, want string
	st              int
}

func checkKshDebugRows(t *testing.T, rows []kshDebugRow) {
	t.Helper()
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			out, st := runKshDebug(t, tc.src)
			if out != tc.want || st != tc.st {
				t.Errorf("%s = %q (status %d), want %q (status %d)", tc.src, out, st, tc.want, tc.st)
			}
		})
	}
}

// **What the action can see of the command's own expansion decides**: the
// words' side effects are in place when it runs, a redirection's are not. See
// interp.Semantics.DebugTrapFiresOnceTheWordsAreExpanded.
func TestADebugTrapFiresOnceTheWordsAreExpanded(t *testing.T) {
	checkKshDebugRows(t, []kshDebugRow{
		{"a word", `i=0; trap 'echo "T i=$i"' DEBUG; echo $((i+=1))`, "T i=1\n1\n", 0},
		{
			"a function's argument",
			`i=0; trap 'echo "T i=$i"' DEBUG; f() { :; }; f $((i+=1))`,
			"T i=1\nT i=1\n", 0,
		},
		{
			"assignments alone, once stored",
			`i=0; trap 'echo "T i=$i x=$x"' DEBUG; x=$((i+=1)); :`,
			"T i=1 x=1\nT i=1 x=1\n", 0,
		},
		// The controls: a redirection is expanded after the firing, and a
		// word that fails to expand ends the command with no firing. The
		// redirection is one that cannot open, since one that opens fires a
		// second time in ksh93u+, which this shell does not model.
		{
			"a redirection's target",
			`i=0; trap 'echo "T i=$i"' DEBUG; echo hi >nodir/f$((i+=1)); echo "i=$i"`,
			"T i=0\nksh: nodir/f1: cannot create [No such file or directory]\nT i=1\ni=1\n", 0,
		},
		{"a failed expansion", `trap "echo T" DEBUG; x=; echo ${x:?boom}; echo after`, "T\nksh: x: boom\n", 1},
	})
}

// A `function` body fires the caller's DEBUG trap and lists it. A body that
// sets the trap leaves its caller the empty action, or no trap where it had
// none. See interp.Runner.debugTrapAtTheReturnOfAKeywordCall.
func TestADebugTrapFiresInsideAFunctionBody(t *testing.T) {
	checkKshDebugRows(t, []kshDebugRow{
		{"the function form", `function f { echo in; }; trap "echo T" DEBUG; f; echo out`, "T\nT\nin\nT\nout\n", 0},
		{"listed inside", `trap "echo T" DEBUG; function f { trap; }; f`, "T\nT\ntrap -- 'echo T' DEBUG\n", 0},
		{
			"set inside, emptied at the return",
			`trap "echo T" DEBUG; function f { trap "echo U" DEBUG; echo in; }; f; echo out; trap`,
			"T\nT\nU\nin\nout\ntrap -- '' DEBUG\n", 0,
		},
		{
			"set inside where none was",
			`function f { trap "echo T" DEBUG; echo in; }; f; echo out; trap`,
			"T\nin\nout\n", 0,
		},
		// The control: a POSIX-form body is no scope for traps.
		{
			"the POSIX form",
			`trap "echo T" DEBUG; f() { trap "echo U" DEBUG; echo in; }; f; echo out`,
			"T\nT\nU\nin\nU\nout\n", 0,
		},
	})
}

// `${.sh.command}` is the expanded command, each field written so it reads
// back as one, and unset outside an action.
func TestShCommandNamesTheExpandedCommand(t *testing.T) {
	checkKshDebugRows(t, []kshDebugRow{
		{
			"quoting",
			`trap 'print -r -- "C=[${.sh.command}]"' DEBUG; echo "a  b" c; set -- "p q" r; echo "" e'f'g`,
			"C=[echo 'a  b' c]\na  b c\nC=[set -- 'p q' r]\nC=[echo '' efg]\n efg\n", 0,
		},
		{
			"an assignment and a word",
			`trap 'echo "C=${.sh.command}"' DEBUG; x=1; echo "$x" z`,
			"C=x=1\nC=echo 1 z\n1 z\n", 0,
		},
		{"unset outside an action", `echo "[${.sh.command-U}]"`, "[U]\n", 0},
		{
			"emptied once the action is over",
			`trap : DEBUG; echo a; trap - DEBUG; echo "[${.sh.command}]"`,
			"a\n[]\n", 0,
		},
	})
}

// Every firing leaves its command's line in `${.sh.lineno}`, and a word
// expanded before the firing reads the line the last one left. See
// interp.Runner.WriteTheCommandsLine.
func TestADebugFiringLeavesItsLineInShLineno(t *testing.T) {
	checkKshDebugRows(t, []kshDebugRow{
		{
			"a loop, a call and a word after it",
			"trap 'echo \"T${.sh.lineno}\"' DEBUG\nfor i in 1\ndo\n\techo \"a${.sh.lineno}\"\ndone\n" +
				"function f {\n\techo \"f${.sh.lineno}\"\n}\n\nf\necho \"x${.sh.lineno}\"\n",
			"T2\nT4\na2\nT10\nT7\nf10\nT11\nx10\n", 0,
		},
		// The control: with no trap, nothing writes it but the call.
		{
			"no trap",
			"echo \"[${.sh.lineno}]\"\nfunction f { :; }\nf\necho \"[${.sh.lineno}]\"\n",
			"[0]\n[3]\n", 0,
		},
	})
}
