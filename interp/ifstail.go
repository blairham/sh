// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strings"

// The tail of the field-splitting rule, which is the one part of it the panel
// does not agree on. See Semantics.TrailingSeparatorEndsAField for the
// measurements; this file is where the answer is asked and applied.
//
// It sits beside the splitter rather than inside it because the splitter is a
// pure function four call sites share and this is a question only a Runner can
// put. What the answer does to a split is exactly one empty field at the end
// and nothing else, so the pure rule stays whole and this is a step after it.

// splitFieldsAsking is the field-splitting stage with that question asked:
// splitFieldsEdges, and then the field a trailing non-whitespace separator
// opens where the dialect says it opens one. No caller carries a literal mask,
// so every byte of s is a candidate separator.
func (r *Runner) splitFieldsAsking(s, ifs string, ifsSet, keepEdges, escaped bool) []string {
	space := r.ifsSpace(ifs)
	out := splitFieldsEdges(s, nil, ifs, space, ifsSet, keepEdges, escaped, r.countsTheLocalesWideUnits)
	return r.trailingSeparatorField(out, s, nil, ifs, ifsSet, keepEdges, escaped)
}

// splitFieldsAsk is splitFieldsAsking for the callers that have no escape
// mask and no edge-keeping rule in force, which is every expansion but
// `${=spec}`. Their string is a field in the escaped form, which is what an
// expansion result is carried as; see splitFieldsAt on why that has to be
// said rather than detected.
func (r *Runner) splitFieldsAsk(s, ifs string, ifsSet bool) []string {
	fields, _ := r.splitFieldsAskEdge(s, nil, ifs, ifsSet)
	return fields
}

// splitFieldsAskEdge is splitFieldsAsk with the closing delimiter's answer
// reported beside the fields: openEnd says the value ended on a delimiter and
// no field was written for it, so the field it closes is closed by whatever
// the word does next.
//
// The two are one call because they are one answer. Where the axis above says
// a trailing separator opens a field, the split holds that field already and
// there is nothing left open; where it says the separator is absorbed, the
// boundary it marked is still to be recorded. Asking the axis a second time
// beside the split would both double the question and let the two answers
// disagree.
// boundary is the list-boundary mask, and nil for every caller but the one
// dialect reading that has boundaries at all — see interp/listboundary.go.
func (r *Runner) splitFieldsAskEdge(
	s string,
	boundary []bool,
	ifs string,
	ifsSet bool,
) (fields []string, openEnd bool) {
	out, openEnd := splitFieldsOpenEnd(
		s,
		nil,
		boundary,
		ifs,
		r.ifsSpace(ifs),
		ifsSet,
		false,
		true,
		r.countsTheLocalesWideUnits,
	)
	fields = r.trailingSeparatorField(out, s, nil, ifs, ifsSet, false, true)
	return fields, openEnd && len(fields) == len(out)
}

// splitFieldsAskPlain is splitFieldsAsk for the two callers whose string is
// not in the escaped form: `${!prefix*}`, whose fields are variable names,
// and a transform over `$*`, whose elements are joined and split as the text
// they came to. Both are measured right as they stand — bash gives `A\` and
// `B` for `${*@U}` over `a\:b` under `IFS=:`, and so do we — and reading
// their backslashes as marks would take a character off each.
func (r *Runner) splitFieldsAskPlain(s, ifs string, ifsSet bool) []string {
	return r.splitFieldsAsking(s, ifs, ifsSet, false, false)
}

// trailingSeparatorField adds the field the closing separator opens, to a
// split that has already happened.
//
// It is separate from splitFieldsAsking for `read`, which splits once and uses
// the fields two ways. An array target takes them as fields, where this
// question is live at every count. A list of names takes the last one as the
// remainder of the *line* — text rather than a field — and there the extra
// field changes a value only when it carries the count from one field per name
// to one more than there are names: `IFS=: read x y` on `a:b:` is `b` where
// the separator is absorbed and `b:` where it opens a field. So `read`'s names
// call this at that count and not otherwise, which is the caller's guard and
// not one this function can put.
//
// Two guards here, and both are what keeps the axis off the ordinary script
// rather than an optimization. It is asked only where the two readings differ — a
// closing run of separators holding a non-whitespace one — so a whitespace IFS
// never reaches it and neither does a value ending in anything else. And under
// the edge-keeping rule of a quoted `${=spec}` the field behind the last
// separator is there already, so there is nothing to decide and asking would
// add a second one.
func (r *Runner) trailingSeparatorField(
	fields []string,
	s string,
	literal []bool,
	ifs string,
	ifsSet, keepEdges, escaped bool,
) []string {
	if keepEdges || !trailingRunSeparates(s, literal, ifs, r.ifsSpace(ifs), ifsSet, escaped) {
		return fields
	}
	if !r.ask(r.sem().TrailingSeparatorEndsAField,
		"a trailing IFS separator opening a field of its own") {
		return fields
	}
	return append(fields, "")
}

// The two questions `read` asks on top of that, both of which only its own
// splitting can see. See Semantics.ReadTrailingWhitespaceEndsAField and
// Semantics.ReadNoFieldsIsOneEmptyElement for the measurements.

// readFieldsTail is trailingSeparatorField with `read`'s extra question:
// whether a closing run of IFS *whitespace* opens a field of its own as well.
//
// It is `read`'s and not the splitter's because the splitter's answer was
// measured on an expansion and is the other way: zsh absorbs trailing
// whitespace in `${=v}` — `x=" a "` is one field — and opens a field for it in
// `read`. One shell, two answers, same IFS, so it cannot be one field.
//
// Asked only where the closing run is whitespace *and* holds no non-whitespace
// separator, because the run with one in it has already been decided above and
// asking again would add a second empty field.
func (r *Runner) readFieldsTail(fields []string, s string, literal []bool, ifs string, ifsSet bool) []string {
	if out := r.trailingSeparatorField(fields, s, literal, ifs, ifsSet, false, false); len(out) != len(fields) {
		return out
	}
	if r.unspecified || !trailingRunIsWhitespace(s, literal, ifs, r.ifsSpace(ifs)) {
		return fields
	}
	if !r.ask(r.sem().ReadTrailingWhitespaceEndsAField,
		"a closing run of IFS whitespace opening a field of its own in `read`") {
		return fields
	}
	return append(fields, "")
}

// trailingRunIsWhitespace reports whether the value ends in an unescaped run
// of IFS whitespace and nothing else.
//
// The mirror of trailingRunSeparates: that one answers whether the closing run
// holds a separator the panel disagrees about, and this one whether the run is
// there at all with only whitespace in it. An escaped separator is data and
// ends the run, the same rule the other follows, so `read -A` on `a\ ` is one
// field in every reading.
// No guard for an IFS set to nothing and none for an IFS that is unset, and
// both are provable rather than overlooked: with `IFS=` the membership test at
// the end can never succeed, and Runner.ifs already hands an unset IFS back as
// the default three characters. Either as a line of its own was a branch no
// mutation could kill.
func trailingRunIsWhitespace(w string, literal []bool, ifs, space string) bool {
	i := len(w) - 1
	if i < 0 || (i < len(literal) && literal[i]) {
		return false
	}
	c := w[i]
	if !isIFSWhitespace(c, space) {
		return false
	}
	return strings.IndexByte(ifs, c) >= 0
}
