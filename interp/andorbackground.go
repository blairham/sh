// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"

	"github.com/blairham/sh/syntax"
)

// In the dialect where an `&` ending an and-or list binds to the list's last
// pipeline, everything before that pipeline runs in this shell, in the
// foreground, and only the pipeline the list reaches last becomes the job.
// See Semantics.AmpersandBindsToTheLastPipeline for the measurements.
//
// The list runs through expr like any other, so `set -e`, the ERR trap and
// the short circuit judge its operands exactly as they judge a foreground
// list's. Only the last step changes: where expr would run the final operand,
// theJobFor hands it back as a statement of its own and expr starts that as
// the job instead. A list that stops short of its last pipeline starts no job
// at all, and leaves the status it stopped at: `false && cmd &` is 1, with
// `$!` untouched.

// backgroundsOnlyItsLast says st is an `&` statement whose and-or list runs
// here up to its last pipeline.
func (r *Runner) backgroundsOnlyItsLast(st *syntax.Stmt) bool {
	if _, chain := st.Expr.(*syntax.BinaryExpr); !chain || st.Coprocess {
		return false
	}
	return r.sem().AmpersandBindsToTheLastPipeline == Yes
}

// listBehindItsLast runs st's list in this shell, with its last pipeline
// marked to become the job. The mark is keyed on the list itself, so a list a
// trap or a call runs in the meantime cannot take it.
func (r *Runner) listBehindItsLast(ctx context.Context, st *syntax.Stmt) error {
	saved := r.goesBehind
	r.goesBehind = st
	defer func() { r.goesBehind = saved }()
	return r.sublistExpr(ctx, st.Expr)
}

// theJobFor is the statement to start as the job in place of running x's
// final operand, or nil where x is not the list listBehindItsLast marked. The
// job is the marked statement with the final operand as its command, so it is
// listed and numbered as that pipeline: `x=1 && /bin/sleep 1 &` lists as
// `/bin/sleep 1`.
func (r *Runner) theJobFor(x *syntax.BinaryExpr) *syntax.Stmt {
	st := r.goesBehind
	if st == nil || st.Expr != x {
		return nil
	}
	r.goesBehind = nil
	job := *st
	job.Expr = x.Y
	return &job
}

// startTheLastAsTheJob starts job, the last pipeline of the list x, as the
// job. It is armed as the operand it is, so a DEBUG firing the list already
// made here is the job's: the job makes none of its own, which is the count
// zsh gives, `print h && print i &` firing once and in the shell. The arm is
// not left behind, since nothing here consumes it.
func (r *Runner) startTheLastAsTheJob(ctx context.Context, x *syntax.BinaryExpr, job *syntax.Stmt) error {
	r.armSublistOperand(x.Y)
	defer func() { r.sublistOperand = false }()
	return r.background(ctx, job)
}
