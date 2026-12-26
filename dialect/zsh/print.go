// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"context"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/blairham/sh/interp"
)

// `print` is this shell's richer `echo`, and it is *not* ksh93's builtin under
// the same spelling. Measured 2026-09-05 against zsh 5.9.2 and ksh93u+ side by
// side, under LC_ALL=C, and the two disagree in every part that could differ:
//
//   - The letters. `-l`, `-N`, `-m`, `-o`, `-O`, `-i`, `-z`, `-S`, `-b`, `-c`,
//     `-C`, `-D`, `-a`, `-P`, `-x` and `-X` are this shell's and ksh93 has
//     none of them; `-e` is a *bad option* here, where ksh93 uses it to put
//     escape expansion back — this shell spells that only inside `-R`.
//   - The escape set. `\1` is a byte here and two characters in ksh93; `\e`,
//     `\x41`, `A`, `\U00000041`, `\M-a` and `\C-a` are escapes here and
//     literal text there; and an escape this shell does not know loses its
//     backslash — `\z` prints `z` here and `\z` in ksh93. It is a superset of
//     what this shell's own `echo` expands, which stops at `\e` and `\x`: the
//     bare-octal, `\M-` and `\C-` forms and the backslash-dropping default are
//     `print`'s alone.
//   - Every wording, and the status. A usage complaint is 1 here with no usage
//     line after it, where ksh93 prints one and exits 2.
//
// The separator and the terminator are two settings rather than one, which is
// what makes `-l` and `-N` compose the way they were measured to:
//
//	          separator   terminator
//	default   " "         "\n"
//	-l        "\n"        "\n"
//	-N        "\0"        "\0"
//	-lN       "\n"        "\0"
//	-n        (unchanged) ""
//
// Measured option by option, and the ones this shell has that are not
// implemented here are refused by name rather than accepted and ignored:
//
//   - `-r` prints the operands raw. `-R` is raw *and* switches the parsing of
//     every **later** word to echo's: only a word made of `e` and `n` is an
//     option there, `-e` puts the expansion back, and anything else — `--`
//     included — is an operand. Letters after `R` in the *same* bundle are
//     still read as print's own, which is why `-Rl` lists one per line and
//     `-R -l` prints `-l` as a word.
//   - `-n` withholds the terminator, `-l` separates with newlines, `-N`
//     separates and terminates with NULs.
//   - `-u fd` aims the output at a descriptor, the number attached or the next
//     word. A word that is no number is `number expected after -u: q`; a
//     number nothing is open at is `bad file number: 9`; a number open for
//     reading is `bad mode on fd 3`, where the 3 is not the number asked
//     about but the lowest free one from 3 up — see printDuplicateNumber.
//     All three are 1. Descriptor 0 is a number like any other here: `print
//     -u0 a 0>f` writes to the file (#5551).
//   - `-m` takes the first operand as a pattern and prints only the operands
//     matching it; with no operand at all it is `no pattern specified`, 1.
//   - `-o` sorts the operands, `-O` sorts them in reverse and `-i` folds case
//     while doing it. `-O` is not the later-wins opposite of `-o` but a
//     reversing bit on top of it: `print -O -o` and `print -Oo` both sort
//     descending, measured. The order recorded is
//     the byte order this repository's oracle measures under LC_ALL=C; in a
//     collating locale the shell answers the locale rather than itself.
//   - `-s` and `-S` write to a history this shell does not keep here, and `-z`
//     to a line editor that is not running: the operands are consumed and the
//     answer is 0, which is what non-interactive zsh answers too. `-S` takes
//     at most one operand — `option -S takes a single argument`, 1.
//   - `-p` writes to the coprocess `coproc` started, and is the measured
//     `-p: no coprocess` at 1 when none is running — the same shape `read -p`
//     answers, in the same words.
//   - `-f format` hands the whole command to printf — format reused over the
//     operands, no terminator added.
//   - `--` and a lone `-` both end the options, and so does a dash with a
//     digit straight after it — `print -1` prints `-1`. See
//     printNumberOperand.
//
// An unknown letter is `bad option: -q` at 1, with nothing printed.
//
// One edge is recorded rather than claimed. `print -m '['` is `bad pattern:
// [` at 1 there; the core's matcher treats an unterminated bracket as this
// dialect's fatal pattern, which abandons the script, so the pattern is
// checked here first and refused with the measured wording and status.

// printLetters are the option letters implemented here.
const printLetters = "rRnlNmoOiszSpufPDc"

// printUnimplemented are the letters zsh's print has that this one does not:
// the column layouts (`-a`, `-c`, `-C`), the bindkey-style escapes (`-b`),
// assignment to a parameter (`-v`) and the tab-expanding pair (`-x`, `-X`).
//
// `-D` has left this list and joined printLetters above: it writes each
// operand back with its leading directory replaced by the `~name` that stands
// for it, and the table that lookup needs is the one `hash -d` already writes
// (#4444). A letter in both lists is refused as missing while it works, and a
// letter in neither is `bad option` for something this shell has.
//
// **`-C` has left it too** (#4967): it takes a number and lays the operands
// out in that many columns, filled down. It is not in printLetters either,
// because it is one of the three letters that take an argument — see the
// `f`/`u`/`C` arm of the option reader. `-c`, the terminal-width layout,
// has left as well (#5957); `-a`, the *across* fill, stays here.
const printUnimplemented = "ab"

// registerPrint installs the builtin.
func registerPrint(r *interp.Runner) {
	r.Register("print", printBuiltin)
}

// printOptions is what the option words asked for.
type printOptions struct {
	// columns is `-C n`: how many columns the operands are laid out in,
	// filled down. Zero is no layout at all, which is every `print` that
	// did not write the letter. See printcolumns.go.
	columns int
	// screen is `-c`: as many columns as `$COLUMNS` allows, filled down.
	// See printcolumns.go.
	screen   bool
	raw      bool
	echoMode bool
	noTerm   bool
	lineSep  bool
	nulSep   bool
	match    bool
	sortDesc bool
	sorted   bool
	fold     bool
	history  bool
	single   bool
	editor   bool
	prompt   bool
	named    bool
	// fdNamed says the descriptor was asked for by number — `-u3`, or the
	// coprocess `-p` — rather than being this builtin's own standard output.
	// It is what tells `bad mode on fd N` from silence: see printWriteFailed.
	fdNamed   bool
	format    string
	hasFormat bool
	fd        int
	// assign is `-v name`: the text goes into the parameter rather than out
	// to a stream. See printBuiltin.
	assign string
	// leadingTabs and allTabs are `-x n` and `-X n`, the tab stops a tab is
	// expanded to — at the start of an operand, or anywhere. See
	// expandTabs.
	leadingTabs, allTabs int
}

// separator and terminator are the two settings the table above records.
func (o printOptions) separator() string {
	switch {
	case o.lineSep:
		return "\n"
	case o.nulSep:
		return "\x00"
	default:
		return " "
	}
}

func (o printOptions) terminator() string {
	switch {
	case o.noTerm:
		return ""
	case o.nulSep:
		return "\x00"
	default:
		return "\n"
	}
}

// printWrite writes what `print` made, handed to the stream as `echo` hands
// its words: each word, the separator between two, and the terminator. A
// layout replaces the words, and goes as one write; so does text an escape
// changed, which interp.Runner.WriteBuiltinWords sees for itself. See
// interp.Semantics.BuiltinOutputGoesThroughAStdioBuffer.
func printWrite(r *interp.Runner, out io.Writer, opts printOptions, words []string, text string) error {
	if opts.laidOut() {
		words = nil
	}
	_, err := r.WriteBuiltinWords(out, text, words, opts.separator(), opts.terminator())
	return err
}

func printBuiltin(r *interp.Runner, ctx context.Context, args []string) int {
	opts := printOptions{fd: 1}
	rest, code := readPrintOptions(r, args, &opts)
	if code >= 0 {
		return code
	}
	if opts.match {
		var ok bool
		if rest, ok = printMatching(r, rest); !ok {
			return 1
		}
		if opts.hasFormat && len(rest) == 0 {
			// A format with nothing left to format writes nothing, where
			// the words alone still write their terminator: measured
			// 2026-10-02 on zsh 5.9.2, `print -m -f 'fmt\n' z a` writes
			// nothing at 0 and `print -m z a` an empty line.
			return 0
		}
	}
	if opts.named {
		// After the pattern and before the sort, which is measured both
		// ways: `print -D -m '/tmp*'` matches the operand as it was written,
		// and `print -D -o /var /tmp/x` comes out `/var ~foo/x` — an order
		// only the abbreviated spellings have, since the written ones sort
		// the other way round.
		rest = printNamedDirectories(r, rest)
	}
	if opts.sorted {
		printSort(rest, opts)
	}
	switch {
	case opts.single && len(rest) > 1:
		r.Diagnosef("option -S takes a single argument\n")
		return 1
	case opts.history:
		// `-s` puts the operands in the history list as one entry, joined
		// with a space the way the words of a command line are. That list is
		// the dialect's rather than the prompt's — see fchistory.go, and
		// #2283 for why a script has one at all — and `fc -W` is what writes
		// it out. Nothing is written to the output.
		//
		// The operands are **expanded** on the way, exactly as they are on
		// every other road out of this builtin, and `-r` turns that off here
		// too. Measured 2026-09-21 on zsh 5.9.2: `print -s 'g\ch' 'i'`
		// remembers `g` alone, so `\c` ends the entry and takes the operand
		// after it; `print -s 'e\ax'` remembers the bell; `print -sP '%%/'`
		// remembers `%/`; and `print -rs 'e\tf'` remembers the two
		// characters. This used to join the operands as they were written,
		// so the list held the text from before the expansion (#4104).
		//
		// The space is the separator whatever else was asked for — measured,
		// `-l`, `-N` and `-n` change nothing here — and there is no
		// terminator, so an entry never ends in a newline of its own.
		entry, ok, _, refused := printJoined(r, opts, rest, " ")
		if !ok {
			return 1
		}
		if refused {
			// Reported before the entry joins the list, which is the order
			// the writing road has for the same pair.
			r.RefuseCodePoint()
		}
		fcRemember(r, entry)
		if refused {
			return r.ExitStatus()
		}
		return 0
	case opts.editor:
		// The editor buffer stack, which is a script-visible thing with or
		// without an editor running: nothing is written and the operands
		// become one entry for `read -z` to take off. This was a no-op —
		// right about the writing and wrong about the stack, which is the
		// half a `read -z` has a producer for. See editorbuffer.go (#4966).
		//
		// The same join the history side above uses, and for the same reason
		// stated there: a space between the operands whatever else was asked
		// for, and no terminator, so an entry never ends in a newline of its
		// own.
		entry, ok, _, refused := printJoined(r, opts, rest, " ")
		if !ok {
			return 1
		}
		if refused {
			// Reported before the entry joins the stack, which is the order
			// the writing road and the history road both have.
			r.RefuseCodePoint()
		}
		pushEditorBuffer(r, entry)
		if refused {
			return r.ExitStatus()
		}
		return 0
	}
	if opts.assign != "" && opts.fdNamed {
		// Measured 2026-10-02 on zsh 5.9.2: `print -v x -u2 hi` writes this
		// and stores nothing.
		r.Diagnosef("-p or -u not allowed with -s, -S, -v, or -z\n")
		return 1
	}
	if opts.hasFormat {
		return printFormatted(r, ctx, opts, rest)
	}
	if opts.assign != "" {
		return printAssigned(r, ctx, opts, rest)
	}
	out, ok := r.WriterForFd(opts.fd)
	if opts.fdNamed {
		// A number the script named is looked up as one: nothing open there
		// is one refusal, and something open that will not take a write is
		// the other, even at 0. See printDuplicateNumber.
		var open bool
		out, open = r.DescriptorForWriting(opts.fd)
		if !open {
			r.Diagnosef("bad file number: %d\n", opts.fd)
			return 1
		}
		if out == nil {
			r.Diagnosef("bad mode on fd %d\n", printDuplicateNumber(r))
			return 1
		}
		// A descriptor the script named is not the stream the shell's
		// sentence for a failed write is about. See
		// interp.Runner.BuiltinWritesToItsOwnDescriptor.
		r.BuiltinWritesToItsOwnDescriptor()
	} else if !ok {
		r.Diagnosef("bad file number: %d\n", opts.fd)
		return 1
	}
	text, ok, refused := printText(r, opts, rest)
	if opts.laidOut() {
		// The column layout, which replaces the join rather than decorating
		// it: `-l` and `-N`'s separators do not reach it and `-n` takes no
		// terminator off it. See printcolumns.go.
		text, ok, refused = printColumnLines(r, opts, rest)
	}
	if !ok {
		return 1
	}
	if refused {
		// Reported once, here, however many escapes the operands held — and
		// before the text, which is the order the two streams come out in:
		// the shell that refuses has read the word before `print` writes
		// anything. The status is the builtin sites' zero rather than the
		// expansion sites' one, and the script is abandoned either way.
		r.RefuseCodePoint()
	}
	if err := printWrite(r, out, opts, rest, text); err != nil {
		return printWriteFailed(r, opts.fd, opts.fdNamed, err)
	}
	if refused {
		// The status the refusal left, which is the zero measured at
		// every builtin site rather than a failure this builtin decided.
		return r.ExitStatus()
	}
	return 0
}

// printAssigned is `print -v name`: the text the words make, stored in the
// parameter through `printf -v`, so a name with a subscript, a refused name
// and a frozen one are answered the way that builtin answers them — and the
// two do answer alike, measured: `not an identifier: 1x` and `read-only
// variable: r` from both.
//
// The terminator is not stored for the joined form or for `-N`, and is for
// `-l` and the column layouts. Measured 2026-10-02 on zsh 5.9.2, read back
// with `print -rn -- "$x"`:
//
//	print -v x a b         `a b`       print -v x -N a b    `a\0b`
//	print -v x -l a b      `a\nb\n`    print -v x -c a b    `a\nb\n`
//	print -v x -n hello    `hello`     print -v x           empty
func printAssigned(r *interp.Runner, ctx context.Context, opts printOptions, rest []string) int {
	text, ok, refused := printText(r, opts, rest)
	if opts.laidOut() {
		text, ok, refused = printColumnLines(r, opts, rest)
	}
	if !ok {
		return 1
	}
	if refused {
		r.RefuseCodePoint()
	}
	if !opts.laidOut() && !opts.lineSep {
		text = strings.TrimSuffix(text, opts.terminator())
	}
	printf, found := r.Builtin("printf")
	if !found {
		return 1
	}
	code := r.StoreAsPrint(func() int { return printf(r, ctx, []string{"-v", opts.assign, "%s", text}) })
	if code != 0 || !refused {
		return code
	}
	return r.ExitStatus()
}

// printWriteFailed says what a write that did not happen was refused for.
//
// The one refusal measured, and the one this exists for, is a descriptor open
// for reading: zsh 5.9.2, 2026-09-10, with `zmodload zsh/system`, a file of
// text, `sysopen -u ro f` — which opens read-only with no direction letter —
// and `print -u $ro -- nope`:
//
//	zsh:print:1: bad mode on fd 3    st=1
//
// Before this the write went to a descriptor that could not take it, the error
// was discarded, and the answer was 0 with nothing written (#1751). A script
// writing to the wrong one of two descriptors it holds was told nothing at
// all, and the bytes went nowhere.
//
// The mode is read from the refusal rather than asked for in advance, because
// a descriptor's mode is not a thing this shell's table records: what it holds
// is a stream, and only the write can say whether the file behind it will take
// one. EBADF on a descriptor the table *does* hold is that answer — the number
// is open here and the file will not be written — and it is what this shell's
// sentence is about. `bad file number` is the other complaint and is already
// answered above, where the number names nothing at all.
//
// **And the sentence belongs to a descriptor that was named.** EBADF has a
// second cause — this builtin's own standard output being closed or opened for
// reading by the command's redirections — and the reference says nothing at all
// about that one. Measured 2026-09-29 on zsh 5.9.2, script files under `env -i
// PATH=/usr/bin:/bin`:
//
//	print foo >&-            	silent, status 0
//	print foo 1>&-           	silent, status 0
//	print foo 1</etc/hosts   	silent, status 0
//	exec 3</etc/hosts; print foo 1>&3	silent, status 0
//	print -u1 foo >&-        	`bad file number: 1`, status 1
//	print -u3 foo 3>&-       	`bad file number: 3`, status 1
//	sysopen -u ro f; print -u $ro x  	`bad mode on fd 3`, status 1
//
// So the same closed descriptor answers differently depending on whether the
// command named it, which is why the flag is carried rather than the number
// alone. Writing `bad mode on fd 1` for a `print` whose stdout was closed was
// this shell's own invention and is what `A04redirect.ztst` stops on under
// `'>&-' redirection`.
//
// **Not silence in every ambient case**, which is recorded rather than claimed:
// where fd 1 was closed *before* the command — `{ print foo } >&-`, or `exec
// 1>&-` — the reference writes `write error: bad file descriptor` with no
// builtin in the location, and still leaves status 0. That is the shell's own
// stream complaint rather than this builtin's, it is on #4436, and this change
// moves those rows from the wrong sentence at the wrong status to no sentence
// at the right one.
//
// Any other error is left as it was: what this shell says for a write that
// fails for some other reason is unmeasured, and inventing a second sentence
// under the first one's wording would be a guess wearing a measurement.
func printWriteFailed(r *interp.Runner, fd int, named bool, err error) int {
	if named && errors.Is(err, syscall.EBADF) {
		r.Diagnosef("bad mode on fd %d\n", printDuplicateNumber(r))
		return 1
	}
	// Not this builtin's sentence, and not nothing either: the shell has one
	// for a write to a stream something *else* closed, and swallowing the
	// error here is what kept it from being said. `echo` and `printf` record
	// the failure and get it; `print` handled the error itself and dropped it.
	// See interp.Runner.BuiltinWriteFailed.
	r.BuiltinWriteFailed(err)
	return 0
}

// printText is the whole of what one `print` writes.
//
// Escapes are expanded per operand rather than over the joined text, which is
// what `print 'a\' t` measures: the trailing backslash stays a backslash
// instead of joining the next operand's letter into an escape. A `\c` ends the
// command's output where it stands — the rest of that operand, every operand
// after it, and the terminator.
//
// `-P` runs the prompt escapes over each operand **after** the backslash
// escapes and never over their own result, which is measured both ways round:
// `print -P '\045n'` is the user's name — the `\045` became a `%` and the
// prompt pass then read `%n` — while `print -P '%%n'` is the two characters
// `%n`, because the `%` that `%%` produced is not looked at again. `-r`
// suppresses the backslash pass and leaves this one: `print -rP 'a\tb %n'`
// keeps the backslash and expands the name.
//
// The second result is false where an escape was refused, and the refusal has
// already been written. Nothing is printed in that case — a `print` that
// wrote the operands it managed and then complained would leave a script
// holding a line it could not tell apart from a whole one.
func printText(r *interp.Runner, opts printOptions, words []string) (text string, ok, refused bool) {
	text, ok, stopped, refused := printJoined(r, opts, words, opts.separator())
	if !ok {
		return "", false, false
	}
	if stopped && !refused {
		// `\c` ends the output where it stands, terminator and all.
		return text, true, false
	}
	if opts.allTabs > 0 {
		text = expandTabs(text, 0, opts.allTabs, false)
	}
	// A refusal keeps the terminator: measured 2026-09-11 under `LC_ALL=C`,
	// `print -- 'a\u00e9Z'` leaves `61 0a` and abandons the script.
	return text + opts.terminator(), true, refused
}

// printJoined expands the operands and joins them with sep.
//
// The whole of what this builtin's two roads share: one writes the result and
// `-s` remembers it. One helper and not two, because what goes wrong here is
// not a rule written wrongly — it is a rule written in one place and missing
// from the other, which is exactly what `-s` was (#4104).
//
// stopped says a `\c` ended the text where it stands, which is what decides
// whether a terminator follows it; refused says an escape named a character
// this locale cannot represent, which the caller reports once and which
// abandons the script. The text before either is still the text.
func printJoined(
	r *interp.Runner,
	opts printOptions,
	words []string,
	sep string,
) (text string, ok, stopped, refused bool) {
	var b strings.Builder
	for i, w := range words {
		if i > 0 {
			b.WriteString(sep)
		}
		expanded, stop, no := w, false, false
		if !opts.raw {
			expanded, stop, no = expandPrintEscapes(r, w)
		}
		if no {
			// The text before the escape. The refusal itself is the
			// caller's to report, once.
			b.WriteString(expanded)
			return b.String(), true, false, true
		}
		if opts.prompt {
			var ok bool
			if expanded, ok = r.PromptExpand(expanded); !ok {
				return "", false, false, false
			}
		}
		if opts.leadingTabs > 0 {
			expanded = expandTabs(expanded, textColumn(b.String()), opts.leadingTabs, true)
		}
		b.WriteString(expanded)
		if stop {
			return b.String(), true, true, false
		}
	}
	return b.String(), true, false, false
}

// expandTabs turns tabs into the spaces that reach the next stop, counting
// columns in characters from the last newline, with the text starting at
// column at. leading stops at the first character that is not a tab, which is
// `-x`: measured 2026-10-02 on zsh 5.9.2, `print -x4 a $'\tb'` is `a   b` —
// the tab at the start of its operand, counted from where the operand
// starts — and a tab at the start of a line inside one, while `print -x4
// $'a\tb'` and `print -x4 $' \tc'` keep their tabs. `-X` expands every one: `print -X4 $'ab\tc\tdefg\th'` is `ab  c
// defg    h`, and `print -X3 $'\u00e9\tx'` is `é  x`, a character being the
// columns it is drawn in: `print -X8 $'one\tＺＳＨ\tthree'` puts two spaces
// after the three wide letters, which take two columns each.
func expandTabs(s string, at, every int, leading bool) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := at
	// open says the tabs here are still leading ones: at the start of the
	// text, or after a newline in it.
	open := true
	for _, c := range s {
		switch {
		case c == '\t' && (open || !leading):
			n := every - col%every
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		case c == '\n':
			col, open = 0, true
		default:
			col += interp.DisplayColumns(string(c))
			open = false
		}
		b.WriteRune(c)
	}
	return b.String()
}

// textColumn is the column the end of s stands at: the columns a terminal
// draws since its last newline.
func textColumn(s string) int {
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return interp.DisplayColumns(s)
}

// printMatching is `-m`: the first operand is a pattern and the rest are kept
// only where they match it.
func printMatching(r *interp.Runner, rest []string) ([]string, bool) {
	if len(rest) == 0 {
		r.Diagnosef("no pattern specified\n")
		return nil, false
	}
	pattern, operands := rest[0], rest[1:]
	if unterminatedBracket(pattern) {
		// The core's matcher makes this dialect's fatal pattern out of an
		// unterminated bracket, which abandons the script; the builtin's own
		// answer is a refusal it returns from.
		r.Diagnosef("bad pattern: %s\n", pattern)
		return nil, false
	}
	kept := make([]string, 0, len(operands))
	for _, w := range operands {
		if r.MatchPattern(pattern, w) {
			kept = append(kept, w)
		}
	}
	return kept, true
}

// unterminatedBracket reports a `[` that never closes, which is the one
// pattern shape this shell rejects outright. A `!` or `^` directly after the
// bracket negates and a `]` directly after that is a member rather than the
// terminator, so `[]]` closes and `[]` does not.
func unterminatedBracket(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '[':
			j := i + 1
			if j < len(s) && (s[j] == '!' || s[j] == '^') {
				j++
			}
			if j < len(s) && s[j] == ']' {
				j++
			}
			for ; j < len(s); j++ {
				if s[j] == ']' {
					break
				}
			}
			if j >= len(s) {
				return true
			}
			i = j
		}
	}
	return false
}

// printSort is `-o`, `-O` and `-i`. Byte order, which is the order the panel
// gives under the LC_ALL=C the oracle runs in.
func printSort(words []string, opts printOptions) {
	key := func(s string) string {
		if opts.fold {
			return strings.ToLower(s)
		}
		return s
	}
	sort.SliceStable(words, func(i, j int) bool {
		a, b := key(words[i]), key(words[j])
		if opts.sortDesc {
			return a > b
		}
		return a < b
	})
}

// readPrintOptions reads the leading option words. A code of -1 means run;
// anything else is the answer, already reported.
func readPrintOptions(r *interp.Runner, args []string, opts *printOptions) (rest []string, code int) {
	rest = args
	for len(rest) > 0 {
		word := rest[0]
		if !strings.HasPrefix(word, "-") || word == "-" || printNumberOperand(word) {
			break
		}
		if opts.echoMode {
			// After `-R`, the parsing is echo's: only a word made of `e` and
			// `n` is an option, and `--` is an operand like anything else.
			if strings.Trim(word[1:], "en") != "" {
				break
			}
		} else if word == "--" {
			rest = rest[1:]
			return rest, -1
		}
		// `-e` is echo's letter and is reachable only in a word that was
		// already in echo mode when it started: `print -R -e` puts the
		// expansion back, and `print -Re` is `bad option: -e`.
		echoWord := opts.echoMode
		rest = rest[1:]
		letters := word[1:]
		for i := 0; i < len(letters); i++ {
			letter := letters[i]
			switch {
			case letter == '-':
				// A dash inside a bundle is an option letter this builtin
				// accepts and does nothing with, which is not the same rule
				// as the lone `-` word above: that word ends the options.
				//
				// The two are told apart by `print - -n x`, which prints
				// `-n x` — so the word really did end the options rather
				// than being an inert letter with `-n` still an option after
				// it — while `print -n-r x` prints `x` with no newline, so
				// `-n` and `-r` both applied around a dash that did nothing.
				// Measured 2026-09-12 on zsh 5.9.2.
				//
				// Without it a heading like `print "--- x ---"` stopped on
				// the dash and named it, where the shell reads both dashes
				// as letters and stops on the space after them (#1708).
			case letter == 'e' && echoWord:
				opts.raw = false
			case letter == 'f' || letter == 'u' || letter == 'C' || letter == 'v' || letter == 'x' || letter == 'X':
				arg, more, ok := printOptionArgument(r, letter, letters[i+1:], rest)
				if !ok {
					return nil, 1
				}
				rest = more
				if code := applyPrintArgument(r, letter, arg, opts); code >= 0 {
					return nil, code
				}
				i = len(letters)
			case strings.IndexByte(printLetters, letter) >= 0:
				if code := setPrintLetter(r, letter, opts); code >= 0 {
					return nil, code
				}
			case strings.IndexByte(printUnimplemented, letter) >= 0:
				r.Diagnosef("-%c is not implemented yet\n", letter)
				return nil, 1
			default:
				r.Diagnosef("bad option: -%c\n", letter)
				return nil, 1
			}
		}
	}
	if len(rest) > 0 && rest[0] == "-" {
		rest = rest[1:]
	}
	return rest, -1
}

// printNumberOperand reports a word that looks like an option and is not one:
// a dash with a **digit** straight after it, which this shell's `print` reads
// as the first operand and not as a bundle of letters.
//
// It is the first character after the dash that decides, and nothing else.
// Measured 2026-09-10 on zsh 5.9.2 with no startup files, where `print -1`,
// `print -12`, `print -1x`, `print -0` and `print -1.5` each print themselves
// and `print -r -1` prints `-1` — so the word is not a *number*, it merely
// starts with a digit, and a letter word before it is still an option word.
// The rule is one-sided: a digit that is not first is an option letter in that
// shell as it is here, and `print -n1` is `bad option: -1` in both.
//
// A `+` leads an operand too, and needs no test — the loop only ever looks at
// a word beginning with a dash.
//
// The word *ends* the options rather than being passed over, which is what
// `print -1 -r` measures: both words print, so the second is an operand and
// was never read as a letter.
//
// Without this, anything printing a negative number without `--` in front of
// it drew a complaint about an option nobody wrote (#1652).
func printNumberOperand(word string) bool {
	return len(word) > 1 && word[1] >= '0' && word[1] <= '9'
}

// printOptionArgument reads the argument of `-f` or `-u`: attached to the
// letter, or the next word.
func printOptionArgument(
	r *interp.Runner,
	letter byte,
	attached string,
	rest []string,
) (arg string, more []string, ok bool) {
	if attached != "" {
		return attached, rest, true
	}
	if len(rest) == 0 {
		r.Diagnosef("argument expected: -%c\n", letter)
		return "", nil, false
	}
	return rest[0], rest[1:], true
}

// applyPrintArgument stores what `-f` or `-u` was given. A code of -1 means
// carry on.
func applyPrintArgument(r *interp.Runner, letter byte, arg string, opts *printOptions) int {
	if letter == 'v' {
		opts.assign = arg
		return -1
	}
	if letter == 'x' || letter == 'X' {
		// A tab stop every n columns. Measured 2026-10-02 on zsh 5.9.2:
		// `print -x0 a` is `positive integer expected after -x: 0` at 1.
		n, err := strconv.Atoi(arg)
		if err != nil || n <= 0 {
			r.Diagnosef("positive integer expected after -%c: %s\n", letter, arg)
			return 1
		}
		if letter == 'x' {
			opts.leadingTabs = n
		} else {
			opts.allTabs = n
		}
		return -1
	}
	if letter == 'f' {
		opts.format, opts.hasFormat = arg, true
		return -1
	}
	if letter == 'C' {
		// How many columns, and the two refusals it can make. See
		// printcolumns.go.
		return printColumnCount(r, arg, opts)
	}
	fd, err := strconv.Atoi(arg)
	if err != nil {
		r.Diagnosef("number expected after -u: %s\n", arg)
		return 1
	}
	if fd < 0 {
		r.Diagnosef("bad file number: %d\n", fd)
		return 1
	}
	opts.fd, opts.fdNamed = fd, true
	return -1
}

// setPrintLetter applies one flag letter. A code of -1 means carry on; `-p` is
// the one letter whose whole answer is a refusal.
func setPrintLetter(r *interp.Runner, letter byte, opts *printOptions) int {
	switch letter {
	case 'r':
		opts.raw = true
	case 'R':
		opts.raw, opts.echoMode = true, true
	case 'n':
		opts.noTerm = true
	case 'l':
		opts.lineSep = true
	case 'N':
		opts.nulSep = true
	case 'm':
		opts.match = true
	case 'o':
		opts.sorted = true
	case 'O':
		opts.sorted, opts.sortDesc = true, true
	case 'i':
		opts.fold = true
	case 's':
		opts.history = true
	case 'S':
		opts.history, opts.single = true, true
	case 'z':
		opts.editor = true
	case 'P':
		opts.prompt = true
	case 'D':
		opts.named = true
	case 'c':
		opts.screen = true
	case 'p':
		fd, running := r.CoprocWrite()
		if !running {
			r.Diagnosef("-p: no coprocess\n")
			return 1
		}
		opts.fd, opts.fdNamed = fd, true
	}
	return -1
}

// printFormatted is `-f`: printf with this command's operands. The core printf
// writes to the runner's standard output, so a descriptor `-u` moved off 1
// would need a seam printf does not have — refused out loud rather than sent
// to the wrong stream.
func printFormatted(r *interp.Runner, ctx context.Context, opts printOptions, rest []string) int {
	if opts.fd != 1 {
		r.Diagnosef("-f with -u is not implemented yet\n")
		return 1
	}
	printf, ok := r.Builtin("printf")
	if !ok {
		return 1
	}
	if opts.prompt {
		// `-P` reaches the *arguments* and not the format: measured on zsh
		// 5.9.2, `print -P -f '[%s]\n' '%n'` writes the login name between
		// the brackets and `print -P -f '%%n[%s]\n' y` writes `%n[y]`, the
		// format's own percent signs being printf's (#5150).
		expanded := make([]string, len(rest))
		for i, a := range rest {
			v, ok := r.PromptExpand(a)
			if !ok {
				return 1
			}
			expanded[i] = v
		}
		rest = expanded
	}
	if opts.assign != "" {
		// Stored as printf produced it, terminator and all: `print -f
		// '%s\n' -v x a b` stores `a\nb\n`, measured.
		return printf(r, ctx, append([]string{"-v", opts.assign, opts.format}, rest...))
	}
	return printf(r, ctx, append([]string{opts.format}, rest...))
}

// expandFlagArgumentEscapes is the same set read for an expansion flag's
// argument — the `(p)` flag's whole job — and it differs from `print`'s in
// exactly one place.
//
// `\c` ends `print`'s output where it stands, and in a flag argument it is an
// escape this shell does not know. Measured 2026-09-07 on zsh 5.9.2 with
// `a=(x y)`: `${(pj:A\cB:)a}` is `xAcBy`, so the backslash is dropped and the
// `c` kept, and `${(pj:\\c:)a}` is `x\cy`, where the doubled backslash is a
// backslash and the `c` after it is not an escape at all.
//
// Everything else is the same measurement, so this is the one decoder told
// which of the two it is rather than a second copy of it: `\101` is `A` in
// both, `\q` is `q` in both, and a trailing backslash is a backslash in both.
func expandFlagArgumentEscapes(r *interp.Runner, s string) string {
	out, _, refused := expandEscapes(s, escapeReading{
		bareOctal: true, printEscapes: true, codePoint: r.CodePointEscapeText,
	})
	if refused {
		// The refusal happens while a *word* is being expanded, so it is the
		// expansion site's status rather than a builtin's: measured
		// 2026-09-11 under `LC_ALL=C`, `a=(x y); print -- ${(pj:A\u00e9B:)a}`
		// writes `character not in range`, nothing on standard output, and
		// leaves 1 (#2021).
		r.RefuseCodePointExpanding()
	}
	return out
}

// expandPrintEscapes is the measured escape set, applied to one operand. The
// second result reports a `\c`, which ends the whole command's output where it
// stands.
func expandPrintEscapes(r *interp.Runner, s string) (text string, truncated, refused bool) {
	return expandEscapes(s, escapeReading{
		cTruncates: true, bareOctal: true, printEscapes: true,
		codePoint: r.CodePointEscapeText,
	})
}

// expandExpansionFlagEscapes is the third reading of the same set: the `(g)`
// expansion flag, whose delimited argument names which parts of it are live.
//
// The vendor manual gives the option letters as three additions to a base —
// `o` for octal escapes that need no leading zero, `e` for the `\M-t` family,
// `c` for `^X` — and says that in none of the readings is `\c` interpreted.
// Measured 2026-09-09 on zsh 5.9.2, which is where the base itself comes
// from, since "like the echo builtin" is a claim about *that* shell's echo:
//
//	value      ${(g::)v}  ${(g:o:)v}  ${(g:e:)v}  ${(g:c:)v}
//	X\tY       tab        tab         tab         tab
//	X\eY       escape     escape      escape      escape
//	X\EY       X\EY       X\EY        escape      X\EY
//	X\x41Y     XAY        XAY         XAY         XAY
//	X\101Y     X\101Y     XAY         X\101Y      X\101Y
//	X\0101Y    XAY        backspace1  XAY         XAY
//	X\u0041Y   XAY        XAY         XAY         XAY
//	X\cY       X\cY       X\cY        XcY         X\cY
//	X\M-AY     X\M-AY     X\M-AY      0xc1        X\M-AY
//	X\C-AY     X\C-AY     X\C-AY      0x01        X\C-AY
//	X\qY       X\qY       X\qY        XqY         X\qY
//	X^XY       X^XY       X^XY        X^XY        0x18
//
// Two rows are the discriminating ones and both are `o`. `\0101` is `A` in
// the base and a backspace followed by `1` under `o`, because `o` does not
// mean "octal as well" — it means the leading zero is not part of the escape,
// so the same three digits are read from a different place. And `\101` is
// text in every reading but that one. A `g` implemented as "process the
// escapes" answers both rows the way the base does and looks right on the
// other ten.
//
// `\c` is the row the manual is explicit about and the row a reader would
// otherwise get from `print`: it never truncates here, so under `e` it is an
// escape this shell does not know and loses its backslash, exactly as `\q`
// does, and in the other three readings it is two characters of text.
func expandExpansionFlagEscapes(r *interp.Runner, s, opts string) string {
	out, _, refused := expandEscapes(s, escapeReading{
		bareOctal:    strings.ContainsRune(opts, 'o'),
		printEscapes: strings.ContainsRune(opts, 'e'),
		caret:        strings.ContainsRune(opts, 'c'),
		codePoint:    r.CodePointEscapeText,
	})
	if refused {
		// Measured with the same word `(p)` is measured with, and the same
		// status: `v='a\u00e9Z'; printf '%s' ${(g::)v}` under `LC_ALL=C` is
		// `character not in range` and 1, with nothing written.
		r.RefuseCodePointExpanding()
	}
	return out
}

// codePointText is one `\u` escape's text, through the reader the runner
// supplied. The second result is the refusal.
//
// nil is the decoder called with no runner behind it, which is only a test of
// the escape *set*: there the character is written, which is what every
// reading did before a locale was consulted anywhere.
func codePointText(how escapeReading, n int) (string, bool) {
	if how.codePoint == nil {
		return interp.EncodeCodePoint(n), false
	}
	return how.codePoint(n)
}

// escapeReading is which of the set's parts one reader has live.
//
// Four booleans rather than four decoders, because the set is one
// measurement: `\101` is `A` wherever octal is read bare, `\M-\C-a` is 0x81
// wherever the family is read at all, and a second copy of either is a second
// place for them to stop agreeing. The three callers above are the readings
// this shell actually has.
type escapeReading struct {
	// cTruncates says whether `\c` ends the output, which it does for an
	// operand of `print` and does not for the argument of an expansion flag
	// or for any reading of the `(g)` flag.
	cTruncates bool
	// bareOctal says whether `\NNN` is octal without a leading zero. When it
	// is not, only `\0NNN` is octal and the zero is not one of the digits.
	bareOctal bool
	// printEscapes says whether the `\M-x` and `\C-x` family is read, `\E` is
	// the escape character, and an escape this shell does not know loses its
	// backslash rather than keeping it. The four move together: they are what
	// `print` reads and this shell's `echo` does not.
	printEscapes bool
	// caret says whether `^X` is a control character, which only the `(g)`
	// flag's `c` option turns on.
	caret bool
	// codePoint turns one `\u` or `\U` escape's value into text, with the
	// locale consulted — interp.Runner.CodePointEscapeText. A closure rather
	// than a flag, because the answer is the dialect's *and* the runner's
	// variables, where expandEscapes is a pure function of its arguments.
	//
	// Every reading of this set has it, since all three read the escape;
	// nil is only the tests that call the decoder with no runner behind it,
	// and there the character is written the way it was before the locale
	// was consulted anywhere (#2021).
	codePoint func(int) (string, bool)
}

// expandEscapes is the escape set with the places it is read more than one way
// made parameters. See escapeReading, and expandExpansionFlagEscapes for the
// measurement behind each.
func expandEscapes(s string, how escapeReading) (text string, truncated, refused bool) {
	if strings.IndexByte(s, '\\') < 0 && (!how.caret || strings.IndexByte(s, '^') < 0) {
		// Nothing for any reading to act on: the loop below would copy the
		// text a byte at a time into a builder of its own. `print -l -- $a`
		// asks this of every element, so the copy was a tenth of printing a
		// 50,000-element list (#6362).
		return s, false, false
	}
	var b strings.Builder
	b.Grow(len(s))
	// The `\M-` and `\C-` prefixes read so far with no target yet. They are
	// what makes this one loop rather than a reader and a second reader for
	// the target: the target is *any* escape this reading has, so the way to
	// read it is to go round again.
	var pfx escapePrefixes
	// emit writes the byte an escape came to, through whatever prefixes are
	// waiting in front of it, and clears them.
	emit := func(base byte) {
		b.WriteByte(pfx.apply(base))
		pfx = pfx[:0]
	}
	// unknown is a backslash this reading cannot use: the letter alone where
	// the `\M-x` family is read — and there a prefix reaches it, measured —
	// and both characters where it is not, which is a reading with no
	// prefixes to reach anything.
	unknown := func(c byte) {
		if !how.printEscapes {
			b.WriteByte('\\')
			b.WriteByte(c)
			return
		}
		emit(c)
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '^' && how.caret && pfx.caretIsATarget() && i+1 < len(s) {
			// `^X` is the control character, and it is read where the
			// character is rather than behind a backslash. Measured:
			// `X^^^AY` under `c` is 0x1e then 0x01, so a `^` is as good a
			// target as a letter, and a trailing `^` with nothing after it
			// is a `^`.
			emit(controlByte(s[i+1]))
			i++
			continue
		}
		if s[i] != '\\' {
			emit(s[i])
			continue
		}
		if i+1 == len(s) {
			// A trailing backslash is a backslash — and a prefix in front of
			// one reaches it: measured, `print 'X\M-\'` is 0xdc.
			emit('\\')
			continue
		}
		i++
		switch c := s[i]; c {
		case 'a':
			emit('\a')
		case 'b':
			emit('\b')
		case 'c':
			if how.cTruncates {
				// The output ends here whatever was in front of it: measured,
				// `print 'X\M-\cY'` writes `X` and stops.
				return b.String(), true, false
			}
			// Not an escape here, so it falls to whichever rule the reading
			// has for one it does not know.
			unknown(c)
		case 'e':
			emit(0x1b)
		case 'E':
			// The capitalized spelling is `print`'s and not `echo`'s, so it
			// is text in a reading without the family. Measured: `X\EY`
			// under `${(g::)v}` is `X\EY` and under `${(g:e:)v}` is the
			// escape character.
			if !how.printEscapes {
				unknown(c)
				break
			}
			emit(0x1b)
		case 'f':
			emit('\f')
		case 'n':
			emit('\n')
		case 'r':
			emit('\r')
		case 't':
			emit('\t')
		case 'v':
			emit('\v')
		case '\\':
			emit('\\')
		case '0', '1', '2', '3', '4', '5', '6', '7':
			if !how.bareOctal {
				if c != '0' {
					// Without the zero it is not an escape at all.
					unknown(c)
					break
				}
				// The zero introduces the escape and is not one of the three
				// digits, which is what makes `\0101` an `A` here and a
				// backspace followed by `1` under `o`.
				v, at := readOctal(s, i+1)
				emit(v)
				i = at
				break
			}
			v, at := readOctal(s, i)
			emit(v)
			i = at
		case 'x':
			n, j := 0, i+1
			for j < len(s) && j <= i+2 && isPrintHexDigit(s[j]) {
				n = n*16 + printHexValue(s[j])
				j++
			}
			// `\x` with no digit after it is a NUL, measured.
			emit(byte(n))
			i = j - 1
		case 'u', 'U':
			width := 4
			if c == 'U' {
				width = 8
			}
			n, j := 0, i+1
			for j < len(s) && j <= i+width && isPrintHexDigit(s[j]) {
				n = n*16 + printHexValue(s[j])
				j++
			}
			// The core's reader rather than a rune, because the values this
			// shell writes are not all runes: a surrogate and anything past
			// the last code point were a replacement character here and are
			// the encoding itself there — `\ud800` is `ed a0 80` and
			// `\U110000` is `f4 90 80 80` in zsh 5.9.2, measured, where
			// Go's rune type refuses both (#1840) — and because the locale
			// decides whether the character can be written at all, which is
			// the same question `echo` asks through the same reader (#2021).
			text, no := codePointText(how, n)
			if no {
				// The text before the escape still stands; what the caller
				// does with it is the caller's, since `print` writes it and
				// an expansion flag's word never reaches a command.
				return b.String(), false, true
			}
			// Written as it stands, and a prefix waiting in front of it is
			// *not* spent on it: this escape is text rather than a byte, so
			// the prefix goes on to whatever comes next. Measured on zsh
			// 5.9.2, `print 'X\M-\u0041\tZ'` is `X`, `A`, 0x89, `Z` — the
			// meta bit reached the tab and not the `A` (#1643).
			b.WriteString(text)
			i = j - 1
		case 'M', 'C':
			if !how.printEscapes {
				unknown(c)
				break
			}
			// `\M-x` sets the high bit and `\C-x` takes the control
			// character; the dash is optional, so `\MY` is `\M-Y`. What the
			// prefix applies to is read by going round the loop again, so it
			// is any escape rather than one raw byte.
			pfx = append(pfx, c)
			if i+1 < len(s) && s[i+1] == '-' {
				i++
			}
		default:
			unknown(c)
		}
	}
	// A prefix the text ended before is dropped rather than written back.
	// Measured on zsh 5.9.2: `print 'X\M-'`, `print 'X\C-'`, `print 'X\M'`
	// and `print 'X\M-\M-'` all write `X` alone (#1643).
	return b.String(), false, false
}

// escapePrefixes is the `\M-` and `\C-` prefixes standing in front of one
// escape, outermost first.
//
// A chain rather than a recursion because `\C-` does not undo `\M-`: measured
// on zsh 5.9.2, `\C-\M-A` and `\M-\C-A` are both 0x81, and `\C-\M-?` is 0x9f
// rather than the 0xff a control read as "delete, then set the high bit"
// would give. The bits are taken in turn, innermost first, and the control
// step keeps the high bit it finds.
type escapePrefixes []byte

// apply turns the byte an escape came to into the byte the prefixes in front
// of it make of it.
func (p escapePrefixes) apply(base byte) byte {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == 'M' {
			base |= 0x80
		} else {
			base = controlByte(base)
		}
	}
	return base
}

// caretIsATarget says whether a `^X` in front of these prefixes is read as the
// control character it is elsewhere.
//
// It is, except directly behind a `\C-`, which takes the `^` itself: measured
// under `${(g:ec:)v}`, `X\M-^AY` is 0x81 while `X\C-^AY` is 0x1e followed by
// an `A`. Reading the caret on both sides would answer the second row 0x01
// and look right on the first.
func (p escapePrefixes) caretIsATarget() bool {
	return len(p) == 0 || p[len(p)-1] == 'M'
}

// readOctal reads up to three octal digits from at, returning the byte they
// come to and the index of the last one consumed. A value above 255 is
// truncated to a byte, measured: `\400` under `o` is a NUL and `\777` is 0xff.
func readOctal(s string, at int) (byte, int) {
	n, j := 0, at
	for j < len(s) && j <= at+2 && s[j] >= '0' && s[j] <= '7' {
		n = n*8 + int(s[j]-'0')
		j++
	}
	return byte(n), j - 1
}

// controlByte is `\C-x`: `?` is delete and everything else keeps its low five
// bits, so `\C-@` is NUL and `\C-a` and `\C-A` are both 1.
//
// The high bit survives, which is what makes `\C-\M-A` 0x81 rather than 0x01 —
// and the `?` rule reads the character itself, so a `?` that already carries
// the high bit is not delete: measured, `\C-\M-?` is 0x9f.
func controlByte(c byte) byte {
	if c == '?' {
		return 0x7f
	}
	return c&0x1f | c&0x80
}

func isPrintHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func printHexValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	default:
		return int(c-'A') + 10
	}
}

// printNamedDirectories is `-D`: each operand written back with its leading
// directory replaced by the `~name` the shell was told stands for it, which is
// the substitution a prompt's working-directory code performs.
//
// The table is the one `hash -d` writes and the whole rule lives beside it, in
// interp/nameddir.go — which is also what the prompt reads, so the two cannot
// come to disagree about which of two names wins. An operand no entry covers
// is written back as it stands, so a `print -D` in a shell that was told
// nothing is `print -r` with extra steps.
//
// A copy rather than a rewrite in place: the operand slice is the caller's
// argument vector, and `-s` puts what comes out of here into the history.
func printNamedDirectories(r *interp.Runner, words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = r.AbbreviateNamedDirectory(w)
	}
	return out
}

// printDuplicateNumber is the number zsh names in `bad mode on fd N`, which is
// not the one the script asked for: it is the lowest descriptor from 3 up
// that nothing holds, where the shell's copy of the named one would land.
// Measured 2026-10-03 on zsh 5.9.2 under `-f -c` (#5551):
//
//	print -u0 a                          bad mode on fd 3
//	print -u5 a 5<f                      bad mode on fd 3
//	print -u3 a 3<f                      bad mode on fd 4
//	print -u1 a 1</dev/null 3>/dev/null  bad mode on fd 4
//	exec 3</dev/null 4</dev/null; print -u1 a 1</dev/null
//	                                     bad mode on fd 5
func printDuplicateNumber(r *interp.Runner) int {
	fd := 3
	for {
		if _, open := r.DescriptorForWriting(fd); !open {
			return fd
		}
		fd++
	}
}
