// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strconv"
	"strings"

	"github.com/blairham/sh/syntax"
)

// The `${~spec}` flag: a tilde written between the `${` and the parameter,
// which makes the *result* of the substitution eligible for tilde expansion
// and filename generation. One grammar in the panel has the construct, so
// what it means here is that shell's answer, measured and recorded in
// docs/spec/grammar/parameter-expansion.md.
//
// It is two halves that happen to share a character, and they are answered in
// two different places because they already have two different homes:
//
//   - The pattern half is the question GlobExpansionResults answers for every
//     expansion, so the flag *overrides that answer* for one expansion rather
//     than carrying a mechanism of its own. That is what makes it reach the
//     scalar path, the list path, the flag-group path and a pattern operand
//     without four copies of the rule.
//   - The tilde half has no existing axis — no shell in the panel expands a
//     tilde out of a value by default — so it is applied here, to the head of
//     the text the expansion came to, in the positions where a written tilde
//     would have expanded.
//
// Nothing about it is a runner option. The state lives on the node, which is
// where it belongs: the decision is per expansion and reading it off a field
// that `$-` reports would answer for the option while it was flipped, which
// is the mistake #1041 made with `noglob` and had to undo.

// tildeFlagParity is the effective answer the written tildes give, and whether
// they gave one at all.
//
// Parity and not a toggle: measured under `GLOB_SUBST` both ways, one tilde is
// yes and two are no from either starting point. Quoting suppresses the whole
// construct, exactly as it suppresses ordinary filename generation, so a
// quoted span never has an answer of its own.
func tildeFlagParity(s syntax.Span) (Answer, bool) {
	if s.Kind != syntax.ParamExp || s.Param == nil ||
		s.Param.TildeFlags == 0 || s.Quoting != syntax.Unquoted {
		return Unspecified, false
	}
	if s.Param.TildeFlags%2 == 1 {
		return Yes, true
	}
	return No, true
}

// globSubstAnswer is the answer to "is the result of this expansion a
// pattern", for one span: the dialect's, unless the span carries written
// tildes, which decide it outright in either direction.
func (r *Runner) globSubstAnswer(s syntax.Span) Answer {
	if a, ok := tildeFlagParity(s); ok {
		return a
	}
	return r.sem().GlobExpansionResults
}

// tildeHalfOn reports whether this span's result takes the tilde half: where
// its written tildes say so, and where they say nothing, where the dialect
// both globs the result of an unquoted parameter expansion or command
// substitution and gives a globbed result the filename expansion a written
// word gets. Both axes are read rather than asked: no is every column's
// answer to the second but one, and a dialect leaving the first unanswered
// globs nothing (#7774).
func (r *Runner) tildeHalfOn(s syntax.Span) bool {
	if a, ok := tildeFlagParity(s); ok {
		return a == Yes
	}
	if s.Quoting != syntax.Unquoted || (s.Kind != syntax.ParamExp && s.Kind != syntax.CommandSubst) {
		return false
	}
	return r.sem().GlobExpansionResults == Yes && r.sem().GlobbedResultTakesFilenameExpansion == Yes
}

// tildeHeadPattern is the tilde half for an expansion that begins a pattern
// operand — a `[[ ]]` right-hand side, a `case` arm, a trim — holding v. The
// directory a leading `~` names is matched as text and what follows it as a
// pattern, the split tildeSplit keeps for a written tilde: with `x='~/*'`
// under `globsubst`, `[[ $HOME/q == $x ]]` matches. ok is false where the
// half does not apply or the tilde names nothing, which leaves the caller its
// ordinary reading.
func (r *Runner) tildeHeadPattern(s syntax.Span, head bool, v string) (string, bool) {
	if !head || v == "" || v[0] != '~' || r.shFileExpansion || !r.tildeHalfOn(s) {
		return "", false
	}
	dir, tail, ok, miss := r.tildeSplit(v)
	if !ok {
		r.refuseTilde(miss)
		return "", false
	}
	tailText, live := r.expansionPattern(tail, syntax.Unquoted, Yes)
	if !live {
		tailText = escapePatternMetaIn(tailText, r.markedMeta())
	}
	return escapePatternMetaIn(dir, r.markedMeta()) + tailText, true
}

// tildeFlagHead applies the flag's tilde half to text that begins a word.
//
// head is whether anything has been accumulated in front of this text in the
// word being built. Nothing has, for `${~t}` and for `${empty}${~t}`, and
// something has for `x${~t}` — which is the same limit this implementation's
// literal tilde expansion has, since both ask about the head of a word.
func (r *Runner) tildeFlagHead(s syntax.Span, head bool, text string) string {
	if !head || !r.tildeHalfOn(s) {
		return text
	}
	return r.substitutedFileValue(text)
}

// tildeFlagElements applies the tilde half to the elements of a list.
//
// The first element joins whatever precedes it in the word, so it is at a head
// only when head says so. Every later element is a field of its own and is
// therefore at its own head, measured: `a=('~/zz' '~/qq'); X${~a[@]}` is
// `X~/zz` and the expanded `~/qq`.
func (r *Runner) tildeFlagElements(s syntax.Span, head bool, elems []string) []string {
	if !r.tildeHalfOn(s) || len(elems) == 0 {
		return elems
	}
	out := make([]string, len(elems))
	for i, el := range elems {
		if i == 0 && !head {
			out[i] = el
			continue
		}
		out[i] = r.substitutedFileValue(el)
	}
	return out
}

// substitutedFileValue is the filename expansion a value substituted under
// the flag gets: its `~`, and in the one shell that has it its `=cmd`.
// Measured 2026-10-02 on zsh 5.9.2 (#5155): `foo='=ls'; print ${~foo}` is
// `/bin/ls`, and under `shfileexpansion` — where filename expansion came
// before the substitution and is over — `=ls`, and `~/x` stays `~/x`.
func (r *Runner) substitutedFileValue(v string) string {
	if r.shFileExpansion {
		return v
	}
	v = r.tildeValue(v)
	if len(v) > 1 && v[0] == '=' && r.sem().EqualsExpansion == Yes {
		if path, ok := r.equalsPath(v[1:]); ok {
			return path
		}
	}
	return v
}

// tildeValue replaces a leading `~` in one value with the directory it names.
//
// The body of expandTilde, lifted out so the written tilde and the substituted
// one cannot drift apart: `~`, `~+` and `~-` resolve, `~user` is left as
// written because this package carries no user database, and anything past the
// first slash is the tail.
func (r *Runner) tildeValue(v string) string {
	dir, tail, ok, miss := r.tildeSplit(v)
	if !ok {
		r.refuseTilde(miss)
		return v
	}
	return dir + tail
}

// tildeSplit is tildeValue with the seam still visible: the directory the
// tilde named, and the text that followed it, rather than the two joined.
//
// A pattern needs the two apart, because they are worth different things in
// it. Measured on zsh 5.9.2 with `HOME=/tmp/p78home/a*b`, both directories
// present:
//
//	[[ '/tmp/p78home/a*b' == ~ ]]    true
//	[[ '/tmp/p78home/axxb' == ~ ]]   false
//	[[ "$HOME/abc" == ~/a* ]]        true
//
// So the directory is matched as text — its own metacharacters are not live —
// while the tail after it is a pattern like any other. Joining them first and
// escaping the result would lose the second row; not escaping at all would
// lose the first.
//
// ok is false where nothing expanded, which leaves the caller the word as
// written: a `~user` this package has no database for, a `~-` in a shell with
// no $OLDPWD, and a `~` in a run with no $HOME. miss is set where the dialect
// refuses what was left, which the caller reports once it has settled on
// this reading; see tildeMiss.
func (r *Runner) tildeSplit(v string) (dir, tail string, ok bool, miss tildeMiss) {
	if !strings.HasPrefix(v, "~") {
		return "", "", false, tildeMiss{}
	}
	rest := v[1:]
	name := rest
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		name, tail = rest[:i], rest[i:]
	}
	// What a warning about the name quotes after it: the tail here, unless
	// the caller holds more of the word than this. See tildeWarnTail.
	if r.tildeWarnTail == "" {
		r.tildeWarnTail = tail
		defer func() { r.tildeWarnTail = "" }()
	}
	switch name {
	case "+", "-":
		// `~+` is $PWD and `~-` is $OLDPWD in three of the four, and only
		// when the variable is set: a fresh shell's `~-` stays literal.
		if dir, ok := r.tildeDirVar(name); ok {
			return dir, tail, true, tildeMiss{}
		}
		return "", "", false, tildeMiss{}
	case "":
		// The one place a bare `~` becomes a home, which is why the column
		// that answers it from a copy of HOME rather than from the variable
		// is asked here and nowhere else — a second site answering
		// differently is the shape #2298 keeps finding. See
		// interp/cachedhome.go, and interp/tildenohome.go for what the
		// columns do when there is no home to read at all.
		home, ok := r.homeForAWrittenTilde()
		if !ok {
			return "", "", false, tildeMiss{}
		}
		return home, tail, true, tildeMiss{}
	}
	// A **number** names an entry of the directory stack rather than a home,
	// and is asked before the name tables below it for the reason the digits
	// make plain: no user is called `1`, and a shell with the tilde answers
	// it out of state no lookup of a name can reach. See
	// Runner.directoryStackTilde and Semantics.DirectoryStackParameter.
	if dir, ok, bracketed := r.dynamicDirectoryTilde(name); bracketed {
		if !ok {
			return "", "", false, tildeMiss{}
		}
		return dir, tail, true, tildeMiss{}
	}
	if dir, ok, isIndex := r.directoryStackTilde(name); isIndex {
		if !ok {
			return "", "", false, r.unresolvedStackTilde()
		}
		return dir, tail, true, tildeMiss{}
	}
	// What is left is a name, and two different things wear one. A **named
	// directory** is this shell's own table — `hash -d name=dir` writes it —
	// and is asked first, measured: on zsh 5.9.2, 2026-09-14,
	// `hash -d root=/tmp; print -r -- ~root` is `/tmp` where the same line
	// without the assignment is `/var/root`.
	if dir, ok := r.namedDir(name); ok {
		return dir, tail, true, tildeMiss{}
	}
	// And `~user` is the user database's answer, which this package does not
	// read for itself: Runner.UserHomeDir carries it, and with no hook the
	// word is left alone rather than guessed at.
	if r.UserHomeDir != nil {
		if dir, ok := r.UserHomeDir(name); ok {
			return dir, tail, true, tildeMiss{}
		}
		return "", "", false, r.unresolvedTilde(name)
	}
	return "", "", false, tildeMiss{}
}

// directoryStackTilde resolves the numbered tilde — `~N`, `~+N` and `~-N` —
// against the dialect's directory stack.
//
// isIndex is the answer that keeps the two kinds of tilde apart, and it is
// what a bool alone could not say: a number that is past the end of the stack
// is **not** a name to go looking for afterwards. Measured on bash 5.3.20,
// `~3` over a stack of three entries comes back as the three characters it
// was written as, and no user database is asked — so a caller that read only
// "did not resolve" would go on to ask for a user called `3` and could be
// handed a home directory by a system that has one.
//
// The counting is [Semantics.DirectoryStackParameter]'s: `+N` from the top,
// where slot zero is the current directory, and `-N` from the bottom. A bare
// number is `+N`, which is the spelling scripts use.
func (r *Runner) directoryStackTilde(name string) (dir string, ok, isIndex bool) {
	param := r.sem().DirectoryStackParameter
	pushed := param == "" && r.sem().NumberedTildeReadsThePushedDirectories == Yes &&
		r.sem().PushedDirectoriesParameter != ""
	if param == "" && !pushed {
		return "", false, false
	}
	digits, fromBottom := name, false
	switch name[0] {
	case '+':
		digits = name[1:]
	case '-':
		digits, fromBottom = name[1:], true
	}
	if name[0] == '+' || name[0] == '-' {
		if r.NumberedTildeSwapsItsSigns != nil && r.NumberedTildeSwapsItsSigns(r) {
			// The option that swaps what `pushd +N` and `-N` count from
			// swaps the signed tildes with them, and leaves a bare `~N`
			// counting from the top. See Runner.NumberedTildeSwapsItsSigns.
			fromBottom = !fromBottom
		}
	}
	if digits == "" {
		return "", false, false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return "", false, false
		}
	}
	signed := name[0] == '+' || name[0] == '-'
	r.warnTruncatedTildeNumber(digits)
	if !signed && len(digits) > 2 && r.sem().ABareNumberedTildeOfThreeDigitsIsAName == Yes {
		// A name, which the lookups below the stack answer. See the axis.
		return "", false, false
	}
	// The shape is an index from here on, whatever the stack holds, so every
	// return below says so.
	n, err := strconv.Atoi(digits)
	if err != nil {
		// A numeral too long to be an index is past the end of every stack
		// there will ever be, which is the same answer as `~99`.
		return "", false, true
	}
	var entries []string
	if pushed {
		// The pushed directories hold every entry but the current one,
		// which is slot zero. See Semantics.NumberedTildeReadsThePushedDirectories.
		current := r.currentDirectoryForTheStack()
		more, _ := r.arrayElems(r.sem().PushedDirectoriesParameter)
		entries = make([]string, 0, 1+len(more))
		entries = append(entries, current)
		entries = append(entries, more...)
	} else {
		entries, _ = r.arrayElems(param)
	}
	if fromBottom {
		n = len(entries) - 1 - n
	}
	if n < 0 || n >= len(entries) {
		return "", false, true
	}
	return entries[n], true, true
}

// tildeFlagFields applies the `${~spec}` flag to the fields a substituted
// word came to — the operand of `${~x:-word}` and `${~x:+word}`.
//
// Both halves, and the pattern half is why it has to exist at all: the flag
// overrides quoting, so a quoted operand becomes a pattern where an unquoted
// one already was. Measured on zsh 5.9.2, 2026-09-08, in a directory holding
// `Xay` and `Xby` and with `~` naming a directory holding `zz`:
//
//	${~u:-"X[a-b]y"}   Xay Xby     the quotes do not stop the match
//	${~~u:-X[a-b]y}    Xay Xby     and the off parity does not either: the
//	                               operand's own metacharacters are written
//	                               rather than substituted, so they were
//	                               never the flag's to switch off
//	${~u:-"~/zz"}      HOME/zz     the tilde half reaches the operand too
//
// The middle row is the one that says where the flag stops. It is the same
// rule the scalar path follows through escapeResult — the flag decides
// whether the *result* reads as a pattern and leaves written text alone — so
// the marks stay put when the flag is off and come off when it is on.
//
// The tilde half is here rather than in the caller for the reason the pattern
// half is: the operand's fields never reach the split path where
// tildeFlagElements is applied, so `${~u:-"~/zz"}` was the text it was
// written as (#1500).
func (r *Runner) tildeFlagFields(s syntax.Span, head bool, fields []string) []string {
	if !r.tildeHalfOn(s) || len(fields) == 0 {
		return fields
	}
	// The marks come off before the tilde is looked for and the value's own
	// backslashes go back on after, which is exactly what escapeResult does
	// for an expansion whose result is a pattern: live metacharacters,
	// literal backslashes.
	plain := make([]string, len(fields))
	for i, f := range fields {
		plain[i] = globUnescape(f)
	}
	plain = r.tildeFlagElements(s, head, plain)
	for i, v := range plain {
		// No reading is chosen here: escapeValueBackslashes writes the mark
		// that records a value's backslash and commits to nothing, and
		// resolveValueBackslashes reads it once the whole field exists. This
		// is a round trip through the same form, so it has to produce the same
		// form (#1370).
		plain[i] = escapeValueBackslashes(v)
	}
	return plain
}

// substitutedColonTildes expands the tilde after each colon inside one
// substituted value, which is the half of an assignment's colon rule that
// expandColonTildes cannot reach: that one walks the word's *literal* spans,
// so a colon and a tilde that arrived together out of a parameter were never
// looked at.
//
// Only a tilde-flagged expansion's text comes here. A plain one's does not,
// and that is the measured difference rather than an economy — on zsh 5.9.2
// with `u='a:~/zz'`, `q=${~u}` is the home directory and `q=${u}` is the two
// characters as written. Set against the flag's other half in tildeFlagHead,
// which answers for the tilde at the front of the value, this answers for the
// ones a colon put at the front of a segment.
//
// The segment runs to the next colon, since a colon both ends one and begins
// the next, and a segment that runs to the end of the text is expanded rather
// than held: what follows in the word is a slash or a colon or nothing in
// every shape that has an answer here. `a:${~y}abc` with `y='~'` is the
// exception and it is not one we can serve — zsh reads it as `~abc` and dies
// on a user it has no entry for, and `~user` is left as written throughout
// this package for want of a user database.
func (r *Runner) substitutedColonTildes(v string) string {
	if !strings.Contains(v, ":~") {
		return v
	}
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] != ':' || i+1 >= len(v) || v[i+1] != '~' {
			b.WriteByte(v[i])
			continue
		}
		b.WriteByte(':')
		end := len(v)
		if j := strings.IndexByte(v[i+1:], ':'); j >= 0 {
			end = i + 1 + j
		}
		seg := v[i+1 : end]
		if dir, tail, ok, miss := r.tildeSplit(seg); ok {
			b.WriteString(dir)
			b.WriteString(tail)
		} else {
			r.refuseTilde(miss)
			b.WriteString(seg)
		}
		i = end - 1
	}
	return b.String()
}

// tildeMiss is a `~name` that named nothing, in a dialect that refuses one:
// the name, held until the caller has chosen the reading it belongs to, since
// a word's prefix is read under two sets of closing bytes before one is
// taken. The zero value is no refusal.
type tildeMiss struct {
	name string
	// stack is a directory stack index past the end, which is refused in
	// words of its own. See unresolvedStackTilde.
	stack bool
}

// unresolvedStackTilde is the refusal for a numbered tilde past the end of
// the directory stack, on the same terms as unresolvedTilde. Measured
// 2026-10-03 on zsh 5.9.2 under -f: `print ~1; print after` with nothing
// pushed is `not enough directory stack entries.`, status 1, and the script
// stops, as `pushd -q /tmp; print ~3` and `~-3` are, and `setopt nonomatch`
// leaves the word. bash 5.3.20 leaves it as written (#5656).
func (r *Runner) unresolvedStackTilde() tildeMiss {
	if r.sem().UnresolvedTildeIsAnError != Yes || r.sem().GlobNoMatchIsError != Yes {
		return tildeMiss{}
	}
	return tildeMiss{stack: true}
}

// unresolvedTilde is the refusal for a name neither the named directories nor
// the user database answered, where Semantics.UnresolvedTildeIsAnError says
// so and an unmatched pattern is an error too: `nonomatch` leaves the word as
// written. Measured 2026-10-03 on zsh 5.9.2 under -f:
//
//	print ~nosuch; print after       no such user or named directory: nosuch,
//	                                 status 1, and the script stops
//	print ~no.such ~no-such ~9a      each refused: a name is letters, digits,
//	                                 `.`, `_` and `-`
//	print ~no@such ~a,b ~a=b         each as written, being no name at all
//	setopt nonomatch; print ~nosuch  ~nosuch, and on
//	setopt nullglob; print ~nosuch   refused all the same
//
// A number is a directory stack entry rather than a name and is not refused
// here. Read as `== Yes`, so a dialect that leaves the word never reaches the
// pattern axis.
func (r *Runner) unresolvedTilde(name string) tildeMiss {
	if r.sem().UnresolvedTildeIsAnError != Yes || r.sem().GlobNoMatchIsError != Yes ||
		!tildeLooksUpTheName(name) && !r.bareNumeralIsAName(name) {
		return tildeMiss{}
	}
	return tildeMiss{name: name}
}

// tildeLooksUpTheName reports whether a tilde prefix is a name the lookup is
// asked about: letters, digits, `.`, `_` and `-`, a byte past ASCII counting
// as a letter (`~é` is refused, measured), and not a directory stack index.
func tildeLooksUpTheName(name string) bool {
	digits := strings.TrimLeft(name, "+-")
	if len(name)-len(digits) <= 1 && strings.Trim(digits, "0123456789") == "" {
		// Empty, or a stack index: `~1`, `~+2`, `~-0`.
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 0x80 || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '.' || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// refuseTilde reports a tilde the dialect refuses and ends what a failed
// expansion ends. It reports whether there was one.
func (r *Runner) refuseTilde(m tildeMiss) bool {
	if m.name == "" && !m.stack {
		return false
	}
	if r.ctl == controlExit || r.ctl == controlAbandon {
		// Refused already: an assignment's value is read for its tilde
		// twice, and the refusal leaves the tilde there to be read again.
		return true
	}
	if m.stack {
		r.diagf("not enough directory stack entries.\n")
	} else {
		r.diagf("no such user or named directory: %s\n", m.name)
	}
	r.failedExpansion()
	return true
}

// currentDirectoryForTheStack is slot zero of a directory stack built from
// the pushed directories: `$PWD`, as `dirs` prints it, and the runner's own
// directory where the script has unset it.
func (r *Runner) currentDirectoryForTheStack() string {
	if v, ok := r.getVar("PWD"); ok && v != "" {
		return v
	}
	return r.workDir()
}

// warnTruncatedTildeNumber says so where a numbered tilde's digits do not fit
// a 64-bit count, in the dialect with a sentence for it: one fewer than the
// digits written, and the rest of the word from the first digit. Measured
// 2026-10-03 on zsh 5.9.2 under -f: `~99999999999999999999/x` (twenty
// digits) warns `number truncated after 19 digits: 99999999999999999999/x`,
// and the nineteen of `~9223372036854775808` and of `~9999999999999999999`
// after 18. The count is truncatedPositionDigits's, which is the length less
// one only while the run is at most a digit past what fits: twenty-one nines
// are `after 19 digits` too, measured 2026-10-16 (#6743).
// A warning and not a refusal: what the tilde then comes to is the lookup's
// answer (#5694).
func (r *Runner) warnTruncatedTildeNumber(digits string) {
	wording := r.diag().NumberedTildeTruncated
	if wording == "" {
		return
	}
	if read, cut := truncatedPositionDigits(digits); cut {
		r.diagf("%s\n", Wording(wording, "", read, digits+r.tildeWarnTail))
	}
}

// bareNumeralIsAName reports a bare numeral of three or more characters in
// the dialect that reads one as a user name rather than a stack index. See
// Semantics.ABareNumberedTildeOfThreeDigitsIsAName.
func (r *Runner) bareNumeralIsAName(name string) bool {
	return len(name) > 2 && strings.Trim(name, "0123456789") == "" &&
		r.sem().ABareNumberedTildeOfThreeDigitsIsAName == Yes
}
