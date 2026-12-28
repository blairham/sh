// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax

// commandWrapper is the one word a declaration's reading passes through
// where [Dialect.DeclarationThroughCommand] says it does.
const commandWrapper = "command"

// declarationMayStandAfter reports whether a word read after these command
// words stands where a declaration utility's own name may: first, or behind
// nothing but `command` where the dialect passes the reading through it.
func (p *Parser) declarationMayStandAfter(args []*Word) bool {
	if len(args) == 0 {
		return true
	}
	if !p.dialect.DeclarationThroughCommand {
		return false
	}
	for _, w := range args {
		if !p.writtenAsCommandWrapper(w) {
			return false
		}
	}
	return true
}

// declaringWord is the position among a command's words of the declaration
// utility whose operands may be array literals, or -1 where there is none.
// It is the first word, or the first after the `command` words in front of
// it where [Dialect.DeclarationThroughCommand] lets the reading through them
// (#8054).
func (p *Parser) declaringWord(args []*Word) int {
	i := 0
	if p.dialect.DeclarationThroughCommand {
		for i < len(args) && p.writtenAsCommandWrapper(args[i]) {
			i++
		}
	}
	if i == len(args) || !p.declarationWordWritten(args[i].Spans) {
		return -1
	}
	return i
}

// writtenAsCommandWrapper reports whether w is `command`, written the way
// the declaration utility after it must be: quoting allowed where that is
// allowed, an expansion never. An option — `-p`, `--` — is not this word,
// and so ends the reading, as measured.
func (p *Parser) writtenAsCommandWrapper(w *Word) bool {
	var buf [len(commandWrapper)]byte
	b, ok := p.declarationSpelling(buf[:0], w.Spans)
	return ok && string(b) == commandWrapper
}
