// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax

// The syntax tree, shaped by docs/spec/grammar/commands.md. Three of its
// decisions are consequences of measurements rather than of taste, and each is
// noted where it appears:
//
//   - Every compound command carries its own redirections.
//   - A simple command's redirections are lifted out of the word list, because
//     they may appear anywhere among the arguments.
//   - `for` distinguishes an absent word list from an empty one.

// Node is anything in the tree.
type Node interface {
	Pos() Pos
	End() Pos
}

// File is a whole parsed input.
type File struct {
	Stmts []*Stmt
	Last  Pos

	// Refused is a failure that gives up **this line** rather than the file,
	// and it is nil for every line that read cleanly.
	//
	// One construct raises it: a syntax error inside a compound assignment's
	// parentheses, where the shell that has them reads the parentheses as
	// part of a word and their contents as a list of their own. A failure in
	// that list is reported, the command it belongs to is thrown away
	// unrun — the function `f() { a=(p & q); }` is *not* defined — and the
	// shell goes on reading at the next line. See
	// Dialect.CompoundAssignmentErrorGivesUpTheLine for the panel.
	//
	// Only NextLine hands one back, because only a shell reading a program as
	// it runs it has a next line to go on to. Parse, which reads the whole
	// file at once and runs none of it, carries the first one into the
	// parser's own error instead: there, the refusal *is* the answer, which is
	// what `bash -n` reports and exits 1 for.
	Refused error

	// Substitutions are the command substitutions read while this file was
	// parsed, in reading order, for a dialect that parses their bodies with
	// the line that holds them. Empty for every other dialect and for a file
	// holding none.
	//
	// The parser cannot parse a body itself: a body is read with the alias
	// tables, the options and the dialect as the *shell* holds them at that
	// moment, and none of those are here. So what crosses is the list, and
	// the shell reads each body before it runs the line — which is the whole
	// of [Dialect.SubstitutionBodyRead] (#2857).
	//
	// Spans rather than pointers into the tree, because a span read out of an
	// expansion's operand is copied on its way into the word that holds it
	// and a pointer taken here would name the copy that was left behind.
	// Nothing writes through them; the list is an index, not a second tree.
	Substitutions []Span

	// CarriedHeredocs are the substitutions on this file's lines whose own
	// text opened a here-document it could not feed, and the operators whose
	// bodies the lexer holding the *enclosing* command went on to read from
	// the lines after it.
	//
	// Empty in every dialect but the two that read a body that way; see
	// [Dialect.HeredocBodyFromAfterTheCommand] for the panel and
	// [Lexer.carryHeredocsOut] for the seam. A list beside the tree rather
	// than a field on [Span], and that is a **size** decision and not a
	// design preference: a Span is 64 bytes, which is a Go size class, and a
	// startup keeps 185,000 of them — a slice header on it costs 3MB of
	// resident memory to carry a list that is empty on all but a handful.
	// See TestTheTwoShapesATreeIsMadeOfStayWithinTheirBudget.
	CarriedHeredocs []CarriedHeredoc

	// EndsOfInput are the substitutions on this file's lines in whose body
	// the input ended inside a here-document before the rest of it arrived —
	// at a prompt, in the dialect that ends one body per end of input. The
	// body is read again when it runs, and this is how that read ends its
	// documents where the read of the line did. See [Parser.EndsOfInputAt]
	// (#6309). A list beside the tree for the reason CarriedHeredocs is one.
	EndsOfInput []SubstitutionEnds
}

// SubstitutionEnds is where the input ended inside one substitution's body.
type SubstitutionEnds struct {
	// At is where the substitution opened, which is what matches this to its
	// span when the body is read again. See [CarriedHeredoc.At].
	At Pos
	// Offsets are into the span's Value, in the order the ends happened.
	Offsets []int
}

// CarriedHeredoc is one substitution's carried here-document operators.
//
// The elements are pointers into a tree nobody keeps, and deliberately: a
// body lands in `Redirect.Heredoc` at the newline that ends the enclosing
// command, which is after the span has been copied into the word holding it,
// and reading through the pointer is what makes the hand-off work at all.
// Nothing here writes to them.
type CarriedHeredoc struct {
	// At is where the substitution opened, which is what matches this to a
	// span at expansion time — a position rather than a pointer, for the
	// reason [File.Substitutions] holds spans rather than pointers.
	At Pos
	// Redirs are the operators, in the order the text opened them, which is
	// the order their bodies follow the enclosing command in.
	Redirs []*Redirect
}

// Pos returns where the first statement starts, or Last for a file that
// holds none.
func (f *File) Pos() Pos {
	if len(f.Stmts) == 0 {
		return f.Last
	}
	return f.Stmts[0].Pos()
}

// End returns Last, where the input ended.
func (f *File) End() Pos { return f.Last }

// Stmt is one entry in a list: an and-or expression and how it was terminated.
type Stmt struct {
	Expr Expr
	// Background is set when the statement ended with `&` rather than `;` or
	// a newline. It belongs to the statement rather than to the command,
	// because `a && b &` backgrounds the whole and-or.
	Background bool

	// Disown is set when the terminator was `&!` or `&|` rather than `&`,
	// where the dialect has them: the job is started in the background and
	// then let go of, so no listing shows it and nothing waits for it by
	// number.
	//
	// Always with Background, never instead of it — the two spellings are
	// `&` plus a disowning, which is why this is a second bool rather than a
	// third state of the first. A dialect without the operators never sets
	// it.
	Disown bool

	// Coprocess is set when the terminator was `|&` in the dialect that
	// spells a coprocess that way: the statement is started in the
	// background with a pipe on each of its named streams, and the shell
	// keeps the near ends.
	//
	// Always with Background, for the same reason Disown is and with the
	// same shape: `|&` is `&` plus two pipes, so this is a second bool
	// rather than a third state of the first. It sits on the *statement*
	// because the operator terminates the whole and-or — measured,
	// `echo A && cat |&` puts `echo A`'s output where a later `read -p`
	// finds it. A dialect without [Dialect.CoprocPipeOperator] never sets
	// it.
	Coprocess bool

	Semi Pos

	// Term is which token terminated the statement, where Semi is only
	// where it stood.
	//
	// Two facts, and a listing needs both. `a;` and a newline after `a` put
	// the terminator in different places but they are the same *position*
	// question, and Semi answers it for both — so a reader holding the tree
	// alone cannot say which of the two was written, and a printer following
	// the source has nothing to follow but the line numbers. Measured, that
	// is the wrong thing to follow: the engine that re-reads a `$( … )` body
	// and writes it back separates two statements by the terminator, so
	// `$(a;` newline `b)` comes back `$(a; b)` on one line and `$(a` newline
	// `b)` keeps its two. See [Terminator] for the rows.
	//
	// A `&` is not one of the values, because Background already says so and
	// a second field saying it again is a second thing to keep true.
	Term Terminator

	// Text is the source this statement was written as, and is recorded only
	// for a background one.
	//
	// Only there because that is the only place a shell has to show a
	// command back to someone long after reading it: a `jobs` listing names
	// what is running, and by then the words have been expanded, the
	// process has been started, and nothing else remembers how it was
	// spelled. Every other node can be re-read from the input it came from,
	// so paying for the text everywhere would be paying for one case.
	Text string
}

// Terminator is which token ended a statement — see [Stmt.Term].
//
// Three values and not four: a statement ended with `&`, `&!`, `&|` or `|&`
// is a [TerminatedByNothing] one carrying Background, since the operator is
// already recorded there and the terminator question has the same answer
// whichever of the four was written.
type Terminator uint8

const (
	// TerminatedByNothing is a statement with no terminator of its own: the
	// last of a body, one closed by the `}` or `)` around it, one ended by a
	// `&`, and one whose own body took the separator — see the parser's
	// bodyTookTerm, which hands the inner statement's answer out with it.
	TerminatedByNothing Terminator = iota

	// TerminatedBySemicolon is a `;` written after the statement.
	TerminatedBySemicolon

	// TerminatedByNewline is a line break written after the statement, which
	// includes the one a comment line stands before: a comment is not in the
	// tree, so what terminated `a` in `a # c` and a newline is the newline.
	TerminatedByNewline
)

// Pos returns where the statement's expression starts.
func (s *Stmt) Pos() Pos { return s.Expr.Pos() }

// End returns Semi, the position of the statement's terminator, when one was
// recorded, and where the expression ends otherwise.
func (s *Stmt) End() Pos {
	if s.Semi.IsValid() {
		return s.Semi
	}
	return s.Expr.End()
}

// Expr is an and-or expression: either a single pipeline or a binary tree of
// them.
type Expr interface {
	Node
	exprNode()
}

// BinaryExpr is `x && y` or `x || y`.
//
// The two operators share one precedence level and associate left, so
// `a || b && c` parses as `(a || b) && c`. Giving `&&` a tighter binding is
// C's rule and produces no output for `true || echo A && echo B`, which every
// shell prints B for.
type BinaryExpr struct {
	X     Expr
	Op    Kind // TokAndAnd or TokOrOr
	OpPos Pos
	Y     Expr
}

// Pos returns where the left operand starts.
func (b *BinaryExpr) Pos() Pos { return b.X.Pos() }

// End returns where the right operand ends.
func (b *BinaryExpr) End() Pos  { return b.Y.End() }
func (b *BinaryExpr) exprNode() {}

// Pipeline is one or more commands joined by `|`.
//
// Cmds is empty for a bare negation — a `!` with no pipeline after it, which
// [Dialect.BareNegationReach] says where a dialect takes. Nothing runs and the
// negation inverts a success, so the status is 1. That node is the reason
// Bang and Stop are both recorded: it is the one shape whose extent is the
// keyword run rather than a command.
type Pipeline struct {
	// Negated records a leading `!`, which applies to the whole pipeline
	// rather than to its first command: `! true | false` exits 0.
	//
	// False for an *even* run of them where [Dialect.RepeatedNegationToggles]
	// says each inverts the one before it, so it does not stand in for "a `!`
	// was written": `! !` is a bare negation that negates nothing.
	Negated bool
	Bang    Pos
	// Stop is the end of the last `!`, for a bare negation that has no
	// command to end at — the same fact [TimeClause.Stop] carries for a bare
	// `time`. Set whenever a `!` is read, and unset where none was.
	Stop Pos
	Cmds []Command
}

// Pos returns the position of the `!` when the pipeline is negated or bare,
// and where its first command starts otherwise.
func (p *Pipeline) Pos() Pos {
	if len(p.Cmds) == 0 || (p.Negated && p.Bang.IsValid()) {
		return p.Bang
	}
	return p.Cmds[0].Pos()
}

// End returns where the last command ends, or Stop for a bare negation.
func (p *Pipeline) End() Pos {
	if len(p.Cmds) == 0 {
		return p.Stop
	}
	return p.Cmds[len(p.Cmds)-1].End()
}
func (p *Pipeline) exprNode() {}

// TimeClause is `time [-p] [pipeline]`: the pipeline runs whole and the shell
// writes how long it took to its own standard error — which is why the report
// of `time true 2>&1 | wc -l` is not counted: the redirection belongs to an
// element inside the pipeline and the report lands outside it.
//
// It is an expression rather than a command because that is where it binds:
// the whole pipeline and nothing past it. `time true && echo ok` times `true`
// alone.
type TimeClause struct {
	// Negated records a `!` written before `time`, which negates the timed
	// pipeline's status — `! time true` is 1 and still reports. A `!` after
	// `time` is the pipeline's own and lives on it.
	Negated bool
	Bang    Pos
	Time    Pos
	// Posix is the `-p` flag, which switches the report to the POSIX format.
	// Read only where [Dialect.TimePosixFlag] says so; elsewhere a `-p` is
	// the first word of the pipeline.
	Posix    bool
	PosixPos Pos
	// Pipeline is what is timed: a *Pipeline, another *TimeClause, or nil
	// for a bare `time`, which runs nothing and still reports.
	Pipeline Expr
	// Stop is the end of the last keyword token, for a bare `time` that has
	// no pipeline to end at.
	Stop Pos
}

// Pos returns the position of the `!` when one came first, and of the `time`
// keyword otherwise.
func (t *TimeClause) Pos() Pos {
	if t.Negated {
		return t.Bang
	}
	return t.Time
}

// End returns where the timed pipeline ends, or Stop for a bare `time`.
func (t *TimeClause) End() Pos {
	if t.Pipeline != nil {
		return t.Pipeline.End()
	}
	return t.Stop
}
func (t *TimeClause) exprNode() {}

// Command is a simple command, a compound command, or a function definition.
type Command interface {
	Node
	commandNode()
}

// Word is one word: a sequence of spans, because quoting is recorded per span
// and not per word.
type Word struct {
	Spans []Span
	Start Pos
	Stop  Pos
}

// Pos returns where the word starts.
func (w *Word) Pos() Pos { return w.Start }

// End returns where the word ends.
func (w *Word) End() Pos { return w.Stop }

// IsQuoted reports whether any span of the word was quoted. A word can be
// partly quoted, so this is not "the word was written in quotes" — and for a
// condition's right operand it is what separates a pattern from a literal.
func (w *Word) IsQuoted() bool {
	if w == nil {
		return false
	}
	for _, s := range w.Spans {
		if s.Quoting != Unquoted {
			return true
		}
	}
	return false
}

// Literal joins the spans, which is the word with its quote characters
// removed and nothing else done. Meaningful only where no expansion applies.
func (w *Word) Literal() string {
	if w == nil {
		return ""
	}
	// The two shapes that need no work at all, and between them they are
	// nearly every word a script contains: `cmd`, `-x`, `"$x"` and `name` are
	// all one span, and a span's value is already the string this returns.
	// Joining them allocated a byte slice and then a string for every one —
	// 17.5MB of a 154MB interactive startup, all of it a copy of something
	// the tree already held.
	switch len(w.Spans) {
	case 0:
		return ""
	case 1:
		return w.Spans[0].Value
	}
	var b []byte
	for _, s := range w.Spans {
		b = append(b, s.Value...)
	}
	return string(b)
}

// ArrayElem is one element of `name=( … )`: a word, or a literal of its own.
//
// A struct rather than a bare word because one dialect lets an element *be* a
// literal — `a=( (1 2) (3 4) )` is a two-element array whose elements are
// arrays, which is that shell's multi-dimensional array. A parallel list
// beside Elems would have been cheaper and is the shape this tree keeps
// getting wrong: a reader that forgets a second list compiles and is silently
// wrong, where a reader that has not been taught about a new field does not
// compile at all.
//
// Both are set where the element names a subscript *and* the value it names
// is a literal — `a=( [0]=(1 2) )`, where the word is the `[0]=` head and the
// literal is what goes under the key.
type ArrayElem struct {
	// Word is the element where it is an ordinary word, which is every
	// element in every dialect but one, and the `[sub]=` head where the
	// element names where its value goes.
	Word *Word
	// Nested is the literal standing where an element goes, and nil where the
	// element is a word. IsArray is true on it and Name is empty; its own
	// Elems may nest again, to any depth — `a=( ( (1 2) (3) ) (4) )` is
	// three levels and reads back as one.
	//
	// An [Assign] rather than a list of its own so that the inner literal is
	// the same node the outer one is, positions and all, and so that the
	// reading that tells an array literal from a compound variable's body has
	// one place to record its answer. See [Dialect.NestedArrayLiteral].
	Nested *Assign
}

// Pos returns where the element's word, or its nested list, starts.
func (e *ArrayElem) Pos() Pos {
	if e.Word != nil {
		return e.Word.Pos()
	}
	return e.Nested.Pos()
}

// End returns where the element's word, or its nested list, ends.
func (e *ArrayElem) End() Pos {
	if e.Word != nil {
		return e.Word.End()
	}
	return e.Nested.End()
}

// WordElem is one element that is an ordinary word, which is how every
// element list that cannot nest is built.
func WordElem(w *Word) *ArrayElem { return &ArrayElem{Word: w} }

// WordElems is a whole list of them, for the callers that have words already.
func WordElems(ws []*Word) []*ArrayElem {
	if ws == nil {
		return nil
	}
	out := make([]*ArrayElem, len(ws))
	for i, w := range ws {
		out[i] = WordElem(w)
	}
	return out
}

// Assign is `name=value` in a command prefix or on its own.
type Assign struct {
	// Operand marks an assignment written *after* the command word rather
	// than in front of it — `local a=(x y)` rather than `a=1 cmd`. The two
	// are different things wearing one syntax: a prefix assignment is the
	// command's environment, and this one is an argument to a utility that
	// takes assignments.
	//
	// Only the array form is ever parsed this way. `local a=1` stays an
	// ordinary word, which is the path every shell's scalar case has always
	// taken here and which expands by its own rules.
	Operand bool

	Name  string
	Value *Word // nil for a bare `name=`
	// Elems is `name=( … )`, and IsArray distinguishes an empty array from a
	// bare `name=` — `a=()` and `a=` are different states, exactly as an
	// absent `for` list differs from an empty one.
	Elems   []*ArrayElem
	IsArray bool
	// Members is the body of a **compound variable** literal — `c=(a=1 b=2)`,
	// whose parentheses hold a list of declarations rather than a list of
	// elements. IsArray is true alongside it, because the two readings share
	// one spelling and only the first word inside tells them apart; see
	// [Dialect.CompoundVariableDeclarators] for what decides.
	//
	// Each item is the simple command it was written as, so `a=1 b=2` is one
	// item carrying two assignments and `typeset -i n=5` is one carrying the
	// declaration word, its options, and the assignment it makes. Nothing
	// else may stand there: a body item whose command word is not a
	// declarator is a syntax error while reading, which is the shell's own
	// answer.
	//
	// Nil where the literal was read as an array, which is every dialect but
	// one and every literal whose first word is not an assignment.
	Members []*SimpleCmd
	// Index is the subscript of `name[i]=value`, nil otherwise.
	Index *Word
	// IndexFlags is the parenthesized flag group that subscript opened with,
	// where the dialect has them — `a[(r)y]=Q` replaces the element whose
	// value is `y`. The operand behind the group is IndexFlags.Arg, and Index
	// still holds the whole subscript as written, so a reader that does not
	// know about groups sees what the source said.
	IndexFlags *SubscriptFlags
	// IndexRange is the subscript read as a **pair** whose ends carry flag
	// groups of their own — `a[(r)q,(r)r]=v` replaces the span from the
	// element holding `q` to the one holding `r` — and nil where neither end
	// opens with one. The same reading ParamExpr.IndexRange is on the read
	// side, asked of the same text by the same function; an unflagged pair
	// stays the arithmetic reader's to split, as it always was.
	IndexRange *SubscriptRange
	// Member is the dotted member path written after the subscript's closing
	// bracket — `.p` in `a[1].p=9`, `.q.r` in `a[1].q.r=4` — with its leading
	// dot and empty where none was written.
	//
	// It is the one place a subscript and a dotted name meet. A member of an
	// *unsubscripted* compound needs nothing here, because `.` is a name byte
	// where the dialect has the construct and the whole of `c.p` is the Name;
	// after a `]` there is no name left to run on, so the member has to be
	// carried beside the subscript and joined to it once the subscript has a
	// value. See [Dialect.DottedName], and [ParamExpr.Member], which is the
	// same field on the reading side.
	Member string
	// EmptySubscript says brackets were written after the name with nothing
	// at all between them — `a[]=v` — which Index cannot record: the
	// subscript came to no spans, so the node is otherwise identical to the
	// one a bare `a=v` produces.
	//
	// It is the *written* brackets and not a subscript that came out empty.
	// `a[$i]=v` with an empty `$i` is a subscript whose text expanded to
	// nothing, which is the arithmetic reader's question and a different
	// answer in every column; `a[""]=v` is a subscript holding the empty
	// string, which is a key in one dialect and zero in another. Only
	// brackets the source wrote empty set this.
	//
	// Every shell that has arrays refuses the construct, and they do not
	// agree on how — see interp.Semantics.EmptySubscriptToAnAssignment and
	// [Dialect.EmptyAssignSubscriptIsASyntaxError], which is the column that
	// refuses it while reading (#3949).
	EmptySubscript bool
	// IndexText is the subscript as it was written, before any expansion —
	// the text between the brackets, and empty where none were.
	//
	// A diagnostic that quotes a subscript back quotes what was *typed*:
	// `i=-9; a[$i]=q` is `a[$i]: bad array subscript` in the column that
	// reports it, not `a[-9]`. By the time that is known the word has been
	// expanded and nothing left in the tree remembers the spelling — the
	// same reason Redirect.Text exists, and the same shape.
	//
	// Only what stands between the brackets, so a reader adds the name and
	// the brackets itself, exactly as it does for the expanded reading — and
	// all of it, blanks included: measured 2026-10-16 on bash 5.3.20,
	// `a[ -9 ]=x` is `a[ -9 ]: bad array subscript`, and `a[ @ ]=x` is not
	// the whole-array spelling there or in ksh93u+ but arithmetic that
	// refuses `@ ` (#6866).
	IndexText string
	// Leading holds the subscripts written *before* Index, in written order,
	// where the grammar lets an assignment's name carry several:
	// `a[1][2]=v` carries `1` here and `2` in Index. Nil is one subscript,
	// which is every assignment in every other dialect.
	//
	// Index is the last one and not the first, exactly as it is for
	// [ParamExpr.Leading], and for the same reason: every question anything
	// asks about a subscripted assignment — whether it is a range, whether
	// it names a key, what a refusal quotes back — is a question about the
	// *final* subscript, because that is the one the value lands under. The
	// leading ones only say what it lands *in*.
	//
	// See [Dialect.ChainedAssignSubscript].
	Leading []LeadingIndex
	// Append is `name+=value`, which adds to what is there rather than
	// replacing it — and adds to the *end* of an array rather than to its
	// first element.
	Append bool
	Start  Pos
	Stop   Pos
}

// Pos returns where the assignment starts.
func (a *Assign) Pos() Pos { return a.Start }

// End returns where the assignment ends.
func (a *Assign) End() Pos { return a.Stop }

// Redirect is one redirection.
type Redirect struct {
	// N is the file descriptor written immediately before the operator, or
	// nil. The adjacency is the rule: `echo 1>b` has one, `echo 1 >b` does
	// not and the 1 is an argument.
	N     *Word
	Op    Kind
	OpPos Pos
	// Text is the target as it was written, before any expansion.
	//
	// One dialect names it in a diagnostic — `$e: ambiguous redirect`, where
	// `$e` is what was typed and not what it came to — and by the time that
	// is known the word has been expanded and there is nothing left that
	// remembers how it was spelled. Same reason a background statement keeps
	// its text.
	Text string

	// Word is the target: a filename, a descriptor for `>&`, or a here-string
	// body. For a here-document it is the delimiter.
	Word *Word
	// Heredoc is the body, which is read from the lines after the command
	// rather than from the token stream. Nil for every redirection that is
	// not a here-document — including `<<<`, which shares a prefix with `<<`
	// and nothing else: a here-string's input is its Word, on the same line.
	Heredoc *Word
	// HeredocAtEOF says the body ran to the end of the input because the
	// delimiter never arrived. It is a fact about the text rather than a
	// dialect's choice — every shell in the panel takes the body as
	// everything to the end and runs the command — and it is recorded
	// because one thing about that body is *not* unanimous: whether it gains
	// the newline its last line never had. See
	// interp.Semantics.UnterminatedHeredocGainsATrailingNewline, which is the
	// only reader; a terminated here-document's body always ends in one, so
	// this is the only shape where the question exists (#1020).
	HeredocAtEOF bool

	// PipeBoth records a redirection nobody wrote: the `2>&1` that a `|&`
	// after this command stands for. The operator is the source text and
	// this is what it means, which is why the meaning is here rather than
	// on the pipeline — the redirection has to be the command's *last*, and
	// the command's own list is the only place that can say so.
	//
	// Kept marked so the printer writes `|&` back rather than the
	// redirection, and so anything reading the tree can tell what the script
	// said from what the grammar added.
	PipeBoth bool
}

// Pos returns where the descriptor number starts when one was written, and
// the operator's position otherwise.
func (r *Redirect) Pos() Pos {
	if r.N != nil {
		return r.N.Pos()
	}
	return r.OpPos
}

// End returns where the target word ends, or the operator's position when
// there is no word.
func (r *Redirect) End() Pos {
	if r.Word != nil {
		return r.Word.End()
	}
	return r.OpPos
}

// SimpleCmd is assignments, arguments and redirections.
//
// The three are interleaved in the source and separated here, because a
// redirection may appear before the command name or between its arguments —
// `>b echo hi` and `echo one >b two` both work — so they cannot be modeled as
// a suffix.
type SimpleCmd struct {
	Assigns []*Assign
	Args    []*Word
	Redirs  []*Redirect
	// Precommands are the reserved words taken away in front of this
	// command — see [Dialect.ReservedPrecommands]. They are kept rather than
	// dropped because printing a tree has to print the program that was
	// read: dropping the word would leave `nocorrect mv a b` printing as
	// `mv a b`, which is a different program in a shell that corrects
	// spelling.
	//
	// Nothing that *runs* the command reads them. That is the point of the
	// class: a word the grammar removes is a word the command cannot see.
	Precommands []*Word
	// DeclaresByReservedWord says the command word is one of
	// [Dialect.DeclarationReservedWords] and an operand is an assignment,
	// which a listing marks with a blank at the end. A fact read off the
	// words, so a tree printed and read again says it again.
	DeclaresByReservedWord bool
	Start                  Pos
	Stop                   Pos
}

// Pos returns where the command starts.
func (c *SimpleCmd) Pos() Pos { return c.Start }

// End returns where the command ends.
func (c *SimpleCmd) End() Pos     { return c.Stop }
func (c *SimpleCmd) commandNode() {}

// redirs is embedded in every compound command, because a redirection on one
// applies to everything inside it: `{ …; } >f` and `for … done >f` both work.
type redirs struct {
	Redirs []*Redirect
}

func (r *redirs) redirList() []*Redirect { return r.Redirs }

func (c *SimpleCmd) redirList() []*Redirect { return c.Redirs }

// mergesStderr reports whether c ends in the redirection a `|&` stands for.
//
// Asked of the command to the *left* of a bar, which is the one that carries
// it: a pipeline's spelling is recoverable from the tree rather than recorded
// twice, so nothing can record the two halves and disagree.
func mergesStderr(c Command) bool {
	if f, ok := c.(*FuncDecl); ok {
		// A definition holds its redirections on its body, which is where
		// the parser puts the written ones too.
		return f.Body() != nil && mergesStderr(f.Body())
	}
	h, ok := c.(interface{ redirList() []*Redirect })
	if !ok {
		return false
	}
	rs := h.redirList()
	return len(rs) > 0 && rs[len(rs)-1].PipeBoth
}

// Redirections are the redirections written on a command, or nil for a kind
// of command that cannot carry any.
//
// Exported because a *definition's* redirections are part of what the
// function is, and a caller outside this package has to be able to ask: one
// shell's `$functions` value keeps the braces when there are any, because
// they follow the closing one and there would otherwise be nowhere for them
// to go. See interp.Runner.FunctionBodyText.
//
// A definition delegates to its body, which is where the parser puts them —
// the same hand-off mergesStderr makes, for the same reason.
func Redirections(c Command) []*Redirect {
	if f, ok := c.(*FuncDecl); ok {
		if f.Body() == nil {
			return nil
		}
		return Redirections(f.Body())
	}
	h, ok := c.(interface{ redirList() []*Redirect })
	if !ok {
		return nil
	}
	return h.redirList()
}

// Subshell is `( list )`, which runs in a child shell so its assignments do
// not escape.
type Subshell struct {
	List  []*Stmt
	Start Pos
	Stop  Pos
	redirs
}

// Pos returns where the subshell starts.
func (c *Subshell) Pos() Pos { return c.Start }

// End returns where the subshell ends.
func (c *Subshell) End() Pos     { return c.Stop }
func (c *Subshell) commandNode() {}

// Group is `{ list; }`, which runs in the current shell.
type Group struct {
	List  []*Stmt
	Start Pos
	Stop  Pos
	redirs
}

// Pos returns where the group starts.
func (c *Group) Pos() Pos { return c.Start }

// End returns where the group ends.
func (c *Group) End() Pos     { return c.Stop }
func (c *Group) commandNode() {}

// TryClause is `{ … } always { … }`, the try-always block.
//
// The two halves are lists rather than [Group] nodes, the way an [IfClause]'s
// branches are: the braces are mandatory punctuation of this production, so a
// nested group node would carry no fact the construct does not already state —
// and a list is what lets `break` inside the try half reach the loop around
// the whole construct rather than a group standing in the way.
//
// Redirs belongs to the construct and not to either half, which is measured:
// `{ echo t; } always { echo a; } > /dev/null` sends *both* halves there, and
// a redirection written after the try half instead ends it, so that spelling
// is a parse error. See [Dialect.TryAlways] for the grammar.
type TryClause struct {
	// Try is the first half, run first and whatever happens.
	Try []*Stmt
	// Always is the second half, run however the first half ended.
	Always []*Stmt
	Start  Pos
	Stop   Pos
	redirs
}

// Pos returns where the clause starts.
func (c *TryClause) Pos() Pos { return c.Start }

// End returns where the clause ends.
func (c *TryClause) End() Pos     { return c.Stop }
func (c *TryClause) commandNode() {}

// IfClause is `if … then … [elif …] [else …] fi`.
//
// Cond is a list rather than a single command, and its *last* command decides:
// `if false; true; then` takes the branch.
type IfClause struct {
	Cond  []*Stmt
	Then  []*Stmt
	Elifs []*Elif
	Else  []*Stmt
	// HasElse distinguishes `else` with an empty body from no `else` at all.
	HasElse bool
	Start   Pos
	Stop    Pos
	redirs
}

// Pos returns where the `if` clause starts.
func (c *IfClause) Pos() Pos { return c.Start }

// End returns where the `if` clause ends.
func (c *IfClause) End() Pos     { return c.Stop }
func (c *IfClause) commandNode() {}

// Elif is one `elif … then …` in a chain.
type Elif struct {
	Cond  []*Stmt
	Then  []*Stmt
	Start Pos
}

// Pos returns where the `elif` branch starts.
func (e *Elif) Pos() Pos { return e.Start }

// End returns where the branch's last `then` statement ends, or Start when
// it has none.
func (e *Elif) End() Pos {
	if len(e.Then) > 0 {
		return e.Then[len(e.Then)-1].End()
	}
	return e.Start
}

// LoopClause is `while … do … done` or `until … do … done`.
type LoopClause struct {
	// Until inverts the sense of the condition.
	Until bool
	Cond  []*Stmt
	Body  []*Stmt
	Start Pos
	Stop  Pos
	redirs
}

// Pos returns where the loop starts.
func (c *LoopClause) Pos() Pos { return c.Start }

// End returns where the loop ends.
func (c *LoopClause) End() Pos     { return c.Stop }
func (c *LoopClause) commandNode() {}

// ForClause is `for name [in words] do … done`.
type ForClause struct {
	// Names is the loop's variables, and there is always at least one. More
	// than one is zsh's — see [Dialect.ForMultipleNames] — and the loop then
	// takes that many words from the list on every pass, so the count is the
	// stride and not a decoration.
	//
	// A slice rather than a name and a tail, because a `for` binds a *list*
	// of names and one of them being first is not a fact about the language.
	// Two fields would have been two things to keep in step, and every reader
	// would have had to ask which it wanted.
	Names []string
	// Items is the word list. HasItems is what distinguishes an absent list
	// from an empty one, which is a real difference and not a nicety: with
	// `in` omitted the loop iterates the positional parameters, and with `in`
	// present and nothing after it, nothing. A nil slice cannot say which.
	Items    []*Word
	HasItems bool
	Body     []*Stmt
	// RefusedName is the word standing where a name belonged when it was not
	// one, in the dialect that checks it when the loop runs — see
	// [Dialect.ForNameCheckedWhenTheLoopRuns]. It is the source text, quotes
	// and expansion and all, because that is what the complaint quotes:
	// `for $n` refuses `$n` and not `n`.
	//
	// Set instead of Names rather than beside it: there is no name to bind,
	// so a clause carrying one would be a clause the interpreter could try
	// to run. Empty is the ordinary case and the only one in five of the six
	// dialects.
	RefusedName string
	// Header is `for i in 1 2` as written, kept for the same reason
	// ArithCmdClause keeps its expression: it is what a diagnostic quotes.
	// bash prints it under `set -x` unexpanded — `for i in $x`, quotes and
	// all — so nothing rebuilt from the tree would match it.
	Header string
	Start  Pos
	Stop   Pos
	redirs
}

// Pos returns where the `for` loop starts.
func (c *ForClause) Pos() Pos { return c.Start }

// End returns where the `for` loop ends.
func (c *ForClause) End() Pos     { return c.Stop }
func (c *ForClause) commandNode() {}

// SelectClause is `select name [in words] do … done`.
//
// The same shape as ForClause and not the same loop: the words are a menu
// rather than a sequence, the body runs once per *reply* rather than once per
// word, and the loop ends when the input does rather than when the list does.
// Sharing a node would have made every use of one ask which it was.
type SelectClause struct {
	Name string
	// RefusedName is ForClause.RefusedName for the menu loop, and the same
	// two shells check it at the same stage: measured, `select $n in a b`
	// and `select 1x in a b` parse in bash and ksh93 and are refused while
	// parsing by dash and zsh, exactly as the `for` spellings are.
	RefusedName string
	// Items and HasItems carry the same distinction as ForClause's: with `in`
	// omitted the menu is built from the positional parameters.
	Items    []*Word
	HasItems bool
	Body     []*Stmt
	// Header is `select x in a b` as written. See ForClause.Header.
	Header string
	Start  Pos
	Stop   Pos
	redirs
}

// Pos returns where the `select` loop starts.
func (c *SelectClause) Pos() Pos { return c.Start }

// End returns where the `select` loop ends.
func (c *SelectClause) End() Pos     { return c.Stop }
func (c *SelectClause) commandNode() {}

// AnonFunc is `() { … }` — a function with no name, defined and run where it
// stands, with the words after its body as its positional parameters.
//
// A function rather than a group, and the difference is observable: `local`
// inside one is local, `$#` counts the words after the body, and a `return`
// leaves it. Only the *name* is missing, which is why its own frame reports
// one the shell invents.
//
// # The two spellings are two productions
//
// `()` and `function` reach this one node and run through one path in the
// interpreter. **In the reference they are different productions**, and three
// issues in a row turned on which of the two was written — not on the body,
// not on the words, not on where any of it stood:
//
//   - the words and redirections behind the body interleave under `()` and do
//     not under `function` (#5079);
//   - `function` alone takes the next command as a body where `()` does not
//     (#5078);
//   - an unbracketed body keeps the caller's line numbering under `()` and is
//     renumbered under `function` (#5080).
//
// Each was found by writing the row again with the header word changed and
// measuring it, and each would otherwise have shipped correct for one
// spelling and backwards for the other. So: **anything measured on one
// spelling is unmeasured on the other until a row says otherwise**, and a
// grid over this node wants the header as an axis before it wants anything
// else.
//
// They do agree about some things, and the agreements are worth stating
// rather than assuming too: the frame's invented name, the file that frame
// reports (#5084), and the numbering of a body written in brackets are the
// same under both.
type AnonFunc struct {
	Body Command
	// Args are the words after the body, which become the positional
	// parameters of the call.
	Args  []*Word
	Start Pos
	// Keyword records that the `function` word was used in place of the
	// empty parameter list, which is the other spelling.
	Keyword bool
	// Bare records the keyword standing entirely alone — no name, no
	// parameter list and no body — which one grammar takes and the rest
	// refuse. See [Dialect.BareFunctionKeyword].
	//
	// Body is an empty group standing where the body was not written, so
	// that nothing reading a body finds nothing; this is the flag that says
	// the group is a placeholder rather than a `{ }` somebody typed, and the
	// two are not the same command. The measured difference is the status:
	// `false; function` leaves 1 behind, where `false; function { }` leaves
	// 0, because the first runs nothing at all.
	Bare bool
	redirs
}

// Pos returns where the anonymous function starts.
func (c *AnonFunc) Pos() Pos { return c.Start }

// End is the body's end, or the parentheses' own start where there is no
// body, which is [FuncDecl.End]'s answer for the same reason: a nameless
// function whose body never came keeps its node — the parentheses were read
// and the error is what the caller acts on — so a nil body here is a normal
// product of a failed parse rather than a malformed tree. It was unreachable
// while `()` with nothing after it was read as an empty subshell, and the
// extent walk through an enclosing construct crashed on the first input that
// made one (#3961).
func (c *AnonFunc) End() Pos {
	if c.Body == nil {
		return c.Start
	}
	return c.Body.End()
}
func (c *AnonFunc) commandNode() {}

// RepeatClause is `repeat N; do … done`, and the shorter spellings the same
// dialect gives every loop.
//
// A count rather than a condition, which is what makes it a construct of its
// own rather than a `for` in disguise: the word is evaluated as an arithmetic
// expression once, before the first iteration, and a count that is not a
// number or is not positive runs the body no times at all.
type RepeatClause struct {
	Count *Word
	Body  []*Stmt
	// Header is `repeat N` as written. See ForClause.Header.
	Header string
	Start  Pos
	Stop   Pos
	redirs
}

// Pos returns where the `repeat` loop starts.
func (c *RepeatClause) Pos() Pos { return c.Start }

// End returns where the `repeat` loop ends.
func (c *RepeatClause) End() Pos     { return c.Stop }
func (c *RepeatClause) commandNode() {}

// CoprocClause is `coproc [NAME] command`: the command runs in the
// background with a pipe on each of its named streams, and the shell keeps
// the near ends in the array the name names.
type CoprocClause struct {
	// Name is what the coprocess was called, or empty for the default. A
	// name can only be written before a compound command: with a simple one
	// the first word is the command itself.
	//
	// Set only where the word was written as a bare unquoted name. Anything
	// else the grammar admits there lands in NameWord instead.
	Name string
	// NameWord is the word standing where the name belongs when it was not
	// written as a bare name — `coproc $v { … }`, `coproc "q" { … }`, and
	// every word that is no name at all. The shell with this construct
	// **expands that word and judges the result when the clause runs**,
	// which is why the tree keeps the word rather than its text: measured
	// 2026-09-17 on bash 5.3.20, `v=q; coproc $v { … }` puts the near ends
	// in `q`, and `coproc @ { … }` reports that `@` is not an identifier and
	// runs nothing.
	//
	// Beside Name rather than replacing it, the shape [FuncDecl.NameWord]
	// already has: the bare-name case is nearly every coprocess anyone
	// writes, and a word there would make every reader expand before it
	// could ask what the name was.
	NameWord *Word
	Cmd      Command
	Coproc   Pos
	Stop     Pos
}

// Pos returns the position of the `coproc` keyword.
func (c *CoprocClause) Pos() Pos { return c.Coproc }

// End returns where the coprocess's command ends.
func (c *CoprocClause) End() Pos     { return c.Stop }
func (c *CoprocClause) commandNode() {}

// CaseClause is `case word in … esac`.
type CaseClause struct {
	Word  *Word
	Items []*CaseItem
	// Header is `case $v in` as written. See ForClause.Header.
	Header string
	Start  Pos
	Stop   Pos
	redirs
}

// Pos returns where the `case` clause starts.
func (c *CaseClause) Pos() Pos { return c.Start }

// End returns where the `case` clause ends.
func (c *CaseClause) End() Pos     { return c.Stop }
func (c *CaseClause) commandNode() {}

// CaseItem is one `pattern | pattern) list ;;` arm.
type CaseItem struct {
	Patterns []*Word
	Body     []*Stmt
	// Term is TokDSemi, TokSemiAmp, TokDSemiAmp or TokSemiPipe. They are
	// separate operators rather than one "case extension": `;&` is core,
	// `;;&` is bash only, and `;|` is zsh's spelling of `;;&` — kept as its
	// own Kind because the two spellings are mutually exclusive, so a tree
	// that folded them together could not be printed back in either shell.
	Term    Kind
	TermPos Pos
	Start   Pos
	// Grouped says the arm's list was written inside its parenthesis in a
	// dialect that reads that list as one pattern, which is how it is
	// listed: zsh 5.9.2 writes `( a | b )` back as `(a|b)` and `c | d)` as
	// `(c | d)`, and under `emulate sh`, where the parenthesis is only the
	// arm's, `(one|two)` as `(one | two)`. Measured 2026-10-02 (#5138). See
	// Dialect.CasePatternListSpansBlanks, the flag that option moves.
	Grouped bool
}

// Pos returns where the item starts.
func (i *CaseItem) Pos() Pos { return i.Start }

// End returns TermPos, the position of the item's terminator.
func (i *CaseItem) End() Pos { return i.TermPos }

// ForArithClause is `for ((init; cond; post)) do … done`.
//
// A separate node from ForClause rather than a variant of it, because it
// iterates on a condition rather than over a list: the two share a keyword
// and nothing else.
type ForArithClause struct {
	Init, Cond, Post ArithExpr
	// InitText, CondText and PostText are the three parts as written. A part
	// containing an expansion has no tree until it runs, so the text is what
	// the interpreter reads it from.
	InitText, CondText, PostText string
	Body                         []*Stmt
	Header                       string
	Start, Stop                  Pos
	redirs
}

// Pos returns where the arithmetic `for` loop starts.
func (c *ForArithClause) Pos() Pos { return c.Start }

// End returns where the arithmetic `for` loop ends.
func (c *ForArithClause) End() Pos     { return c.Stop }
func (c *ForArithClause) commandNode() {}

// ArithCmdClause is `(( expr ))` used as a command.
//
// It exits 0 when the expression is non-zero, which is the reverse of the
// usual convention and is unanimous across the panel.
type ArithCmdClause struct {
	// Expr is the source text, kept because it is what a diagnostic quotes.
	Expr string
	// Parsed is the expression tree.
	Parsed ArithExpr
	Start  Pos
	Stop   Pos
	redirs
}

// Pos returns where the `((` command starts.
func (c *ArithCmdClause) Pos() Pos { return c.Start }

// End returns where the `((` command ends.
func (c *ArithCmdClause) End() Pos     { return c.Stop }
func (c *ArithCmdClause) commandNode() {}

// FuncDecl is `name() compound` or `function name compound`.
//
// The body is a compound command rather than specifically a brace group, so it
// can be any of them and can carry its own redirections.
type FuncDecl struct {
	Name string
	// NameWord is the name as it was *written*, kept only where the dialect
	// expands one — see [Dialect.FunctionNameExpands]. Nil is the ordinary
	// case and means Name is the whole of it.
	//
	// It exists because Name is a string and the name may not be one until
	// the shell runs: `w=foo; _p_${w}() { … }` defines `_p_foo`, and the
	// literal text of that token is `_p_w`, which is a different function
	// and a plausible one. Flattening it was silent — status 0, a function
	// defined, and the one the script asked for missing.
	NameWord *Word
	// RefusedName is the word standing where a name belonged when it was not
	// one, in the dialects that check it where the definition runs — see
	// [Dialect.FunctionNameCheckedWhenTheDefinitionRuns]. It is the source
	// text, quotes and expansion and all, because that is what the complaint
	// quotes: `function _p_${w}` refuses `_p_${w}` and not `_p_w`.
	//
	// Set instead of Name rather than beside it, exactly as
	// [ForClause.RefusedName] is: there is no name to bind, so a declaration
	// carrying one would be a declaration the interpreter could define. Empty
	// is the ordinary case and the only one in four of the six dialects.
	RefusedName string
	// AlsoNamed holds the second and later names of a definition that gave
	// several — `function clipcopy clippaste { … }` — and is empty for the
	// one-name definition every dialect has. See
	// [Dialect.FunctionMultipleNames].
	//
	// The extra names live only in the declaration and never in the function
	// table: a defined function has exactly one name, which is why this is a
	// field beside Name rather than Name becoming a list. The interpreter
	// makes one definition per name, and each of them answers `$0` with its
	// own — which is the whole of why a script writes this instead of two
	// definitions with the same body.
	AlsoNamed []FuncName

	// Keyword records that the `function` word was used, which is not
	// universal: dash rejects it, and ksh93 rejects the hybrid form with
	// parentheses as well.
	Keyword bool

	// BodyCommand is the body as the parser made it. Read it through
	// [FuncDecl.Body] and never directly: a tree read back from the parse
	// cache holds the body still encoded, and decodes it the first time
	// anything asks, so this field is nil on such a tree until then and
	// stays nil after (#6483). TestNothingReadsADefinitionsBodyField holds
	// every package to that.
	BodyCommand Command
	Start       Pos

	// SourceText is the definition as it was **written** — from the name
	// through the character that ended the statement — and is recorded only
	// where [Dialect.FunctionDefinitionIsSourceText] says the dialect writes
	// one back that way.
	//
	// Only there for the same reason [Stmt.Text] is only on a background
	// statement: every other node can be re-read from the input it came
	// from, and one shell's `typeset -f` is the one place a definition has
	// to be shown back long after the source was let go of. ksh93 reproduces
	// the characters, comments and odd spacing and all; the other five print
	// the tree through their own function layout and leave this empty.
	//
	// Empty is also what a hand-built tree has, and what a definition the
	// parser refused has, so a listing that reads it must fall back to the
	// layout rather than write nothing.
	SourceText string

	// deferred is the body still encoded, for a declaration read back from
	// the parse cache; see [FuncDecl.DeferBody].
	deferred *deferredBody
}

// FuncName is one name in a definition's name list, read the way a first name
// is read.
//
// The two fields are the same split [FuncDecl.Name] and [FuncDecl.NameWord]
// make, and for the same reason: a name holding an expansion is not text
// until the shell runs, and its literal spelling is a plausible wrong answer.
// Word is nil for the ordinary case, where Name is the whole of it.
type FuncName struct {
	Name string
	Word *Word
}

// Pos returns where the declaration starts.
func (c *FuncDecl) Pos() Pos { return c.Start }

// End is the body's end, or the declaration's own start where there is no
// body.
//
// A definition the parser refused keeps its node — the name and the
// parentheses were read, and the error is what the caller acts on — so a
// [FuncDecl] with a nil body is a normal product of a failed parse rather
// than a malformed tree. Two extent computations reach one through a failure
// and neither can know it did: a coproc takes its own end from the command
// after the word, and a short-form loop body takes it from the statement it
// read. Both dereferenced the body that was never there (#911).
//
// The extent is empty rather than wrong. Nothing downstream of a failed parse
// measures a declaration that has no body, and an empty extent at the name
// keeps the one invariant a reader may hold: Pos is never past End.
//
// A body that has not been decoded yet answers from the end it was encoded
// with, so that measuring a declaration does not decode it.
func (c *FuncDecl) End() Pos {
	if d := c.deferred; d != nil {
		return d.end
	}
	if c.BodyCommand == nil {
		return c.Start
	}
	return c.BodyCommand.End()
}

func (c *FuncDecl) commandNode() {}

// NamespaceClause is `namespace NAME { list }`, a name-resolution region over
// a compound named after it.
//
// One column in the panel has the word — ksh93 — and it is reserved there
// only where a command may begin, which is what
// [Dialect.NamespaceBlock] gates: `namespace=5` assigns and `echo namespace`
// prints the operand in all six columns, and both have to go on doing so.
//
// The body is a list rather than a [Group] node, the way a [TryClause]'s
// halves are: the braces are mandatory punctuation of this production, so a
// nested group node would carry no fact the construct does not already state.
// Redirections belong to the construct — `namespace ns { echo a; } > out`
// sends the body's output there, measured 2026-09-19 on ksh93u+ 2012-08-01.
type NamespaceClause struct {
	// Name is the word standing where the namespace's name belongs, **as it
	// was written** and never expanded.
	//
	// Measured rather than assumed: `n=ns; namespace $n { x=1; }` reports
	// `.$n: invalid variable name` and runs nothing, so the shell is judging
	// the text rather than a value. A word that is no name at all is
	// therefore carried here and refused when the clause runs, at status 1 —
	// `namespace .ns { x=1; }` is `.ns: is not an identifier` and not a parse
	// error, which is the same stage split [ForClause.RefusedName] records.
	Name  string
	List  []*Stmt
	Start Pos
	Stop  Pos
	redirs
}

// Pos returns where the `namespace` clause starts.
func (c *NamespaceClause) Pos() Pos { return c.Start }

// End returns where the `namespace` clause ends.
func (c *NamespaceClause) End() Pos     { return c.Stop }
func (c *NamespaceClause) commandNode() {}
