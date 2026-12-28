// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"io"
	"strconv"
	"strings"
	"time"
)

// readCall is one `read`: the operands and letters it was given, and what the
// steps in front of the read settle from them — the stream, the delimiter, the
// counts, the array and the deadline. biRead builds one and asks its steps in
// the order the builtin asks its questions, so a step that refuses the line
// stops it exactly where the single function used to.
type readCall struct {
	r      *Runner
	args   []string
	opts   string
	optArg map[byte]string

	// The `name?prompt` operand's prompt, and whether there was one.
	operandPrompt string
	prompted      bool

	// The coprocess's descriptor when `-p` names it as the source, else -1.
	coprocSource int
	// The stream, the number it was named by, and the stream before anything
	// stands something else in for it.
	in     io.Reader
	readFd int
	stream io.Reader

	delim     byte
	wideDelim string

	// -n and -N: the count, or -1 for none, and whether it is exact.
	count int
	exact bool

	// -k and -q.
	keys      int
	readsKeys bool
	query     bool

	// The array to fill, whether one was asked for at all, and whether it was
	// asked for by bash's -a.
	array   string
	named   bool
	letterA bool

	// -t, as a duration, and whether it was given.
	timeout time.Duration
	timed   bool

	// The context the read's waits are bound to, whether -r keeps the
	// backslashes, and what -e and -E echo.
	ctx  context.Context
	raw  bool
	echo readEcho

	// Whether -z took the source from the editor buffer stack, whether the
	// number is stuck at its end so nothing is read at all, and the blocks
	// held of a regular file.
	buffered bool
	stuck    bool
	inBlocks *heldRead

	// The segment read, its literal mask, the end it reached, and what was
	// left of the bytes a given-up read kept.
	text string
	lits []bool
	end  int
	left string

	// Whether the name being filled is the shell's own REPLY rather than one
	// the script wrote, and whether a freeze refused a write the builtin went
	// on past. Both are read by readFill and by the status.
	defaulted bool
	refused   bool

	// The status the end reports, and the fields a read that ended short
	// keeps in the dialect that keeps only the complete ones.
	status        int
	complete      []string
	keepsComplete bool

	// Where the filling stops, and the bad name it stops at, if any; and
	// whether the -A spelling clears the names after its array.
	fill      int
	badName   string
	bad       bool
	clearRest bool
}

// newReadCall is a read of args under the letters the option reader found,
// with nothing settled yet.
func newReadCall(ctx context.Context, r *Runner, args []string, opts string, optArg map[byte]string) readCall {
	return readCall{
		r: r, ctx: ctx, args: args, opts: opts, optArg: optArg,
		coprocSource: -1, delim: '\n', count: -1, timeout: -1,
	}
}

// settle asks, in order, every question in front of the read itself, and
// reports the status to return where one of them ends the builtin.
//
// A step that only a letter or a `?` reaches is behind its own test here, so
// that `read -r line` in a loop pays a lookup for each and not a call.
func (c *readCall) settle() (int, bool) {
	if len(c.args) > 0 && strings.Contains(c.args[0], "?") {
		if code, stop := c.splitPromptOperand(); stop {
			return code, true
		}
	}
	if code, stop := c.openStream(); stop {
		return code, true
	}
	if code, stop := c.judgeBeforeReading(); stop {
		return code, true
	}
	if prompt, ok := c.optArg['p']; ok || c.prompted {
		c.writePrompts(prompt, ok)
	}
	if word, ok := c.optArg['d']; ok {
		c.readDelimiter(word)
	}
	// Every count is a letter the option reader recorded, so a read with none
	// of the four asks nothing there.
	if strings.ContainsAny(c.opts, "nNkq") {
		if code, stop := c.readCounts(); stop {
			return code, true
		}
	}
	if name, ok := c.optArg['a']; ok {
		c.array, c.named, c.letterA = name, true, true
	}
	if strings.Contains(c.opts, "A") {
		if code, stop := c.readArrayLetter(); stop {
			return code, true
		}
	}
	if word, ok := c.optArg['t']; ok {
		return c.readDeadline(word)
	}
	return 0, false
}

// splitPromptOperand settles the prompt operand: `read "v?Name: "` reads into
// v and writes `Name: ` where there is a terminal to write it to. Two of the
// six spell it, it is the *first* operand alone — `read v "w?p"` is a bad name
// `w?p` in both of them — and it has to be settled here, in front of
// everything that looks at a name, because the word a shell judges is the
// part before the `?`. Before the array letter takes its own operand too:
// `read -A "arr?p"` prompts and fills arr in both shells that have the form.
//
// Asked only when there is a `?` to split at, which settle checks. The axis
// decides nothing for `read v`, and an axis reported where it decides nothing
// is a refusal a script cannot act on.
func (c *readCall) splitPromptOperand() (int, bool) {
	r := c.r
	style := r.sem().ReadPromptOperand
	switch style {
	case ReadOperandIsAllName:
	case ReadPromptNeedsANameBeforeIt, ReadPromptAloneNamesTheDefault:
		name, text, _ := strings.Cut(c.args[0], "?")
		c.operandPrompt, c.prompted = text, true
		if name == "" && style == ReadPromptAloneNamesTheDefault {
			// Nothing in front of the `?` names the default, which is the
			// shape the idiom is usually written in. Dropping the operand is
			// what reaches it: the bare-`read` rule below is the one that
			// knows what the default is called.
			c.args = c.args[1:]
			break
		}
		// A fresh slice: builtinOptionsArg hands back a view of the caller's
		// words, and writing the split name into element zero of that would
		// rewrite the command line the trace prints.
		c.args = append([]string{name}, c.args[1:]...)
	default:
		r.diagf("%s\n", r.unanswered("what a `?` in `read`'s first operand means"))
		r.status = 2
		r.unspecified = true
		return 2, true
	}
	return 0, false
}

// openStream settles what the read reads.
//
// -p rides the optstring's shape the way -n does: `p:` takes a prompt,
// handled once the stream is known, and a bare `p` names the coprocess as the
// source. With one running the letter reads from its near end; with none it
// is the measured refusal — the dialect's words, status 1, and the variables
// untouched, which is the part that separates this from a read that reached
// its input and failed.
//
// Otherwise the stream is standard input, or the descriptor -u names —
// resolved against the shell's own table, where `exec 5<file` put it.
func (c *readCall) openStream() (int, bool) {
	r := c.r
	if _, ok := c.optArg['p']; !ok && strings.Contains(c.opts, "p") {
		fd, running := r.CoprocRead()
		if !running {
			r.diagf("%s\n", Wording(r.diag().ReadNoCoprocess, "read: -p: no coprocess"))
			return 1, true
		}
		c.coprocSource = fd
	}
	c.in = r.In()
	if c.coprocSource >= 0 {
		if rd, open := r.readerForFd(c.coprocSource); open {
			// Wrapped so the end of the coprocess's output is noticed where
			// it happens. One dialect keeps the read end past the reaping and
			// lets go of it exactly here — see Semantics.ReapedCoprocessEnds
			// — and end-of-file is not a state the descriptor is in, only
			// something a read came back with.
			c.in = &coprocReader{Reader: rd, r: r}
		}
	}
	if word, ok := c.optArg['u']; ok {
		fd, numeric := atoi(word)
		if !numeric || fd < 0 {
			return r.readBadNumberFor(r.diag().ReadBadDescriptorSpec, word, 'u'), true
		}
		c.readFd = fd
		rd, open := r.readerForFd(fd)
		if !open {
			// Three answers with one status: bash and ksh93 complain in their
			// own words and zsh says nothing, so an empty wording is the
			// dialect's answer rather than a gap to paper over.
			if w := r.diag().ReadBadFileDescriptor; w != "" {
				// Through Wording for the format handling alone — the
				// fallback is never reached, because an empty wording is an
				// answer here: one shell reports this failure in silence.
				r.diagf("%s\n", Wording(w, w, word))
			}
			return 1, true
		}
		c.in = rd
	}
	if w := r.diag().ReadFromAClosedDescriptor; w != "" && streamIsClosed(c.in) {
		// Not the end of the input but no input at all, which two dialects
		// say out loud. See Diagnostics.ReadFromAClosedDescriptor.
		r.diagf("%s\n", Wording(w, w, strconv.Itoa(c.readFd)))
		return 1, true
	}
	// The stream readFd names, before anything below stands something else
	// in for it: what a `-n` read that finds it at its end sticks, in the
	// dialect where that sticks. See countedreadend.go.
	c.stream = c.in
	return 0, false
}

// judgeBeforeReading judges the first operand before the stream is *read*, in
// the dialects that judge it there. Observable only through the input — a
// refusal that comes first leaves the line for the next reader — which is why
// it is an axis rather than a placement this file could pick.
//
// Asked in this order, and only here: an operand that *is* a name is filled
// the same way whichever answer the dialect gives, so the two orders differ
// over a bad name and nowhere else.
//
// Behind the option handling rather than in front of it, because an option's
// complaint comes first: ksh93 spells `-p` as the coprocess flag and answers
// `read -p 'PROMPT ' v` with `read: no query process`, not with a complaint
// about the operand `PROMPT ` its own option left standing. In front of the
// prompt, so that nothing is written to a terminal for a read that is not
// going to happen.
func (c *readCall) judgeBeforeReading() (int, bool) {
	r, args := c.r, c.args
	if len(args) > 0 && !r.isReadName(args[0]) {
		if r.unspecified {
			return 2, true
		}
		if r.ask(r.sem().ReadRefusesABadNameBeforeReading,
			"`read` judging its first operand before it reads") {
			return r.badReadName(args[0]), true
		}
		if r.unspecified {
			return 2, true
		}
	} else if bad := r.firstBadReadName(args); bad > 0 {
		// A bad name further along. Most of the panel reads first and fills
		// the names in front of it; one shell judges the whole list before it
		// reads anything, so nothing is filled and the line is left. See
		// Semantics.ReadJudgesEveryNameBeforeReading.
		if r.unspecified {
			return 2, true
		}
		if r.ask(r.sem().ReadJudgesEveryNameBeforeReading,
			"`read` judging every operand before it reads") {
			return r.badReadName(args[bad]), true
		}
		if r.unspecified {
			return 2, true
		}
	}
	return 0, false
}

// writePrompts writes the prompt: to standard error, no newline, and only when
// the stream being read is a terminal — both measured in both shells whose -p
// takes an argument, and the second half from both sides: a pipe gets no
// prompt, and neither does a -u descriptor on a file while the terminal sits
// untouched on standard input. Raw rather than through the diagnostic path,
// because a prompt carries no location in any shell.
//
// The operand's prompt is written on the same terms as the option's, and
// measured the same way: `printf 'x\n' | zsh -c 'read "v?p"'` writes nothing
// and still reads into v, so the split is unconditional and only the writing
// is for a terminal.
//
// prompt is -p's argument, and given says there was one.
func (c *readCall) writePrompts(prompt string, given bool) {
	if given && inputIsTerminal(c.in) {
		c.r.noticef("%s", prompt)
	}
	if c.prompted && inputIsTerminal(c.in) {
		c.r.noticef("%s", c.operandPrompt)
	}
}

// readDelimiter settles the delimiter: a newline unless -d renamed it. The
// argument's first character speaks — `read -d xy` stops at the x in every
// shell with the letter — and an empty argument means NUL in the two measured
// saying so. (ksh93 reads through a NUL instead; seeing that difference takes
// a NUL in the input, which is also what it takes to care.)
//
// And where the first character is more than one byte, all of them, in the
// dialect that reads the locale's characters here. See
// Semantics.ReadDelimiterIsTheLocalesCharacter.
//
// word is -d's argument; settle calls this only when there is one.
func (c *readCall) readDelimiter(word string) {
	c.delim = 0
	if word != "" {
		c.delim = word[0]
		c.wideDelim = c.r.readDelimiterCharacter(word)
	}
}

// readCounts settles the counts: -n reads at most N characters, still stopping
// at the delimiter; -N reads exactly N, the delimiter ordinary, backslash
// ordinary, and the text handed over whole rather than split. Then -k and -q,
// which count the terminal's characters.
func (c *readCall) readCounts() (int, bool) {
	r := c.r
	if word, ok := c.optArg['n']; ok {
		n, numeric := atoi(word)
		if !numeric || n < 0 {
			return r.readBadNumberFor(r.diag().ReadBadCount, word, 'n'), true
		}
		c.count = n
	}
	if word, ok := c.optArg['N']; ok {
		n, numeric := atoi(word)
		if !numeric || n < 0 {
			return r.readBadNumberFor(r.diag().ReadBadCount, word, 'N'), true
		}
		c.count, c.exact = n, true
	}
	// A count of zero is the one count the shells read two ways: as a count,
	// which reads nothing, or as no count at all, which reads on to the
	// delimiter. See Semantics.ReadCountOfZeroIsNoCount.
	if c.count == 0 && !c.exact {
		if r.ask(r.sem().ReadCountOfZeroIsNoCount,
			"`read -n 0` reading on as though no count were given") {
			c.count = -1
		}
		if r.unspecified {
			return r.status, true
		}
	}

	// -k is the third count and is not one of these two: it reads characters
	// from the *terminal*, nothing is a terminator, and one name is filled
	// with the lot. readkeys.go holds the measurements and the reading; what
	// is here is where it joins the rest of the builtin.
	c.keys, c.readsKeys = readKeyCount(c.opts, c.optArg)
	if c.readsKeys && c.keys < 0 {
		// Its own wording, measured: `read -k2v x` is `number expected after
		// -k: 2v` where a bad `-t` is the dialect's ReadBadNumber. The
		// attached form is the only way to reach it — a *word* that is not a
		// number was never the argument, it is the name to read into.
		r.diagf("%s\n", Wording(r.diag().ReadBadOptionNumber,
			"read: number expected after -%[1]s: %[2]s", "k", c.optArg['k']))
		return 1, true
	}

	// -q is the same read with a verdict on the end: one key from the same
	// terminal, and whether it was a yes. It rides the letter rather than an
	// axis because the other four shells in the panel have no `-q` at all —
	// measured, each refuses it — and it composes with -k rather than
	// replacing it, so the count is settled here and the judging happens
	// where the characters land. See readQueryInto.
	c.query = strings.Contains(c.opts, "q")
	if c.query && !c.readsKeys {
		c.readsKeys, c.keys = true, 1
	}
	return 0, false
}

// readArrayLetter settles the array: bash's -a names it in the option's
// argument and ignores any operands after it; ksh93 and zsh spell it -A and
// take the name as the first operand, clearing the names that follow. The
// letters differ, so the behaviors can ride them without an axis.
//
// named says an array was asked for at all, which the name cannot say: `read
// -a ""` names an empty one, and bash 5.3.20 and 3.2.57 refuse it as not a
// valid identifier, quoting the empty word, at 1 where reading it as no array
// filled REPLY at 0.
//
// settle takes -a's argument itself, and asks this only for the -A spelling,
// which takes the array's name from the operands.
func (c *readCall) readArrayLetter() (int, bool) {
	r := c.r
	if len(c.args) == 0 {
		// No name for the letter to apply to, which the two shells with the
		// `-A` spelling answer differently — so this one question rides an
		// axis where the rest of the array rules ride the letter. zsh fills
		// the array `reply`, which is a *different* parameter from the
		// `REPLY` a bare `read` fills and not merely the same rule in another
		// case; ksh93 drops the letter and falls through to the bare read
		// below.
		name, isArray := r.readArrayDefaultName()
		if r.unspecified {
			return r.status, true
		}
		if isArray {
			c.array, c.named = name, true
		}
		return 0, false
	}
	c.array, c.named, c.args = c.args[0], true, c.args[1:]
	if len(c.args) > 0 {
		// A second operand, which is the one place the two shells with this
		// letter part company: one refuses the line outright and the other
		// clears the names behind the array. See
		// Semantics.ReadArrayTakesOneNameOnly, and note that the refusal comes
		// before the read — nothing is filled, nothing is cleared, and the
		// input is left for the next reader.
		if r.ask(r.sem().ReadArrayTakesOneNameOnly,
			"`read -A` refusing a second operand") {
			r.diagf("%s\n", Wording(r.diag().ReadOnlyOneArray,
				"read: only one array argument allowed"))
			return 1, true
		}
		if r.unspecified {
			return r.status, true
		}
	}
	return 0, false
}

// readDeadline settles the timeout, if the dialect has the letter: seconds,
// fractions allowed. Zero and expiry land in the same place — nothing read in
// the time given — and what that reports is the dialect's number.
//
// word is -t's argument; settle calls this only when there is one.
func (c *readCall) readDeadline(word string) (int, bool) {
	r := c.r
	secs, err := strconv.ParseFloat(word, 64)
	if err != nil {
		// Not a written number. One column reads the argument as an
		// *expression* instead — the same shape UlimitOperandIsArithmetic
		// records at the other builtin — so `read -t abc` there is an unset
		// name, which is nought, and times out at once in silence. The axis
		// is asked here and not in front of the plain reading, so `read -t 3`
		// never puts the question.
		n, ok := r.readTimeoutArithmetic(word)
		if r.unspecified {
			return r.status, true
		}
		if !ok {
			return r.readBadNumberFor(r.diag().ReadBadTimeout, word, 't'), true
		}
		secs = n
	}
	if secs < 0 {
		return r.readBadNumberFor(r.diag().ReadBadTimeout, word, 't'), true
	}
	c.timeout, c.timed = time.Duration(secs*float64(time.Second)), true
	return 0, false
}
