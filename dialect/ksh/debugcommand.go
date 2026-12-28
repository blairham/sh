// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh

import (
	"strings"

	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// registerDebugCommand produces `${.sh.command}`: inside a DEBUG action, the
// simple command it stands for once the words are expanded, each field
// written back so the shell would read it as that one field.
//
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`, five runs a row, every run
// identical, with `trap 'print -r -- "C=[${.sh.command}]"' DEBUG` (#8001):
//
//	echo "a  b" c           C=[echo 'a  b' c]
//	set -- "p q" r          C=[set -- 'p q' r]
//	echo "*"                C=[echo '*']
//	x=1                     C=[x=1]
//	echo "" e'f'g           C=[echo '' efg]
//	print -r -- a\\b        C=[print -r -- 'a\b']
//	x=1; echo "$x" z        C=[x=1], then C=[echo 1 z]
//
// Outside an action it is unset, `${.sh.command-U}` reading `U`, and what a
// script assigned to it reads back. A firing that does not stand for a simple
// command's words, a compound command's head, reads it the same way here.
func registerDebugCommand(r *interp.Runner) {
	// And every firing leaves its command's line in `${.sh.lineno}`. See
	// interp.Runner.WriteTheCommandsLine.
	r.SetBeforeDebugTrap(func(rr *interp.Runner) { rr.WriteTheCommandsLine() })
	r.SetDynamic(".sh.command", func(rr *interp.Runner) string {
		running := rr.RunningCommand()
		if rd := running.Redirect; rd != nil {
			// A redirection's own firing: `1> /dev/null`, `2>& 1`, and a
			// target written back as one field, `1> 's p'` (#8019).
			return interp.RedirectionText(rd, debugCommandField(running.Words[0]))
		}
		if running.Head != nil {
			return headText(running)
		}
		if running.Assignment {
			// One assignment's own firing, as it is: `x=a b` (#8019).
			return running.Words[0]
		}
		if words := running.Words; words != nil {
			words = withoutCommandWord(words)
			quoted := make([]string, len(words))
			for i, w := range words {
				quoted[i] = debugCommandField(w)
			}
			return strings.Join(quoted, " ")
		}
		v, _ := rr.Assigned(".sh.command")
		return v
	})
	r.SetDynamicPresence(".sh.command", func(rr *interp.Runner) bool {
		if running := rr.RunningCommand(); running.Words != nil || running.Head != nil {
			return true
		}
		_, ok := rr.Assigned(".sh.command")
		return ok
	})
}

// headText writes a compound head as its firing names it, from what it
// expanded to. Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c` and a script,
// five runs a row, every run identical, with `x=2` (#8020):
//
//	for i in a "b c"          for i in a, then for i in b c — the value bare
//	case "a b" in             case 'a b' in — the subject one field
//	(( $x+1 ))                ((  2+1  )) — the text as it expanded
//	for ((i=0;i<1;i++))       (( i=0 )), (( i<1 )), (( i++ ))
//	for ((;;))                (( 1 ))
func headText(running interp.RunningCommand) string {
	switch c := running.Cmd.(type) {
	case *syntax.ForClause:
		name := ""
		if len(c.Names) > 0 {
			name = c.Names[0]
		}
		return "for " + name + " in " + strings.Join(running.Head, " ")
	case *syntax.CaseClause:
		return "case " + debugCommandField(running.Head[0]) + " in"
	case *syntax.TestClause:
		// One primary, written already: `[[ a '==' b ]]`, `[[ !  -n x ]]`.
		return "[[ " + strings.Join(running.Head, " ") + " ]]"
	default:
		return "(( " + running.Head[0] + " ))"
	}
}

// withoutCommandWord takes a leading `command`, or `command -p`, off the
// words where a command name follows it: the firing names the command it
// runs. Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`, five runs a row,
// every run identical (#8019):
//
//	x=1 command true      C=[true], then C=[x=1]
//	command -p true       C=[true]
//	command -- true       C=[true]
//	command -v true       C=[command -v true]
func withoutCommandWord(words []string) []string {
	if len(words) < 2 || words[0] != "command" {
		return words
	}
	rest := words[1:]
	if rest[0] == "-p" {
		rest = rest[1:]
	}
	if len(rest) > 0 && rest[0] == "--" {
		rest = rest[1:]
	}
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return words
	}
	return rest
}

// plainName reports whether s is a letter or `_` followed by letters, digits
// and `_`.
func plainName(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '_' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return s != ""
}

// debugCommandField writes one field of `${.sh.command}`: as it is where
// nothing in it is special, in single quotes where nothing in it is a quote
// or a control character, and as `$'…'` otherwise.
func debugCommandField(w string) string {
	if w == "" {
		return "''"
	}
	// A field that reads as an assignment keeps its `name=` outside the
	// quotes. Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`, five runs,
	// every run identical: `echo y= "_a1=b c" "1a=b c" "a.b=c d"` fires
	// `[echo y= _a1='b c' '1a=b c' 'a.b=c d']` (#8019).
	if eq := strings.IndexByte(w, '='); eq > 0 && plainName(w[:eq]) {
		if eq == len(w)-1 {
			return w
		}
		return w[:eq+1] + debugCommandField(w[eq+1:])
	}
	plain, quotable := true, true
	for i := 0; i < len(w); i++ {
		c := w[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			strings.IndexByte("_-./=:,+@%", c) >= 0:
		case c == '\'' || c < 0x20 || c == 0x7f:
			plain, quotable = false, false
		default:
			plain = false
		}
	}
	switch {
	case plain:
		return w
	case quotable:
		return "'" + w + "'"
	}
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(w); i++ {
		switch c := w[i]; {
		case c == '\'' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c < 0x20 || c == 0x7f:
			b.WriteString(`\x`)
			b.WriteByte("0123456789abcdef"[c>>4])
			b.WriteByte("0123456789abcdef"[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}
