// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// What `unset` does to the *array* half of one of the shell's own ties when
// the scalar half is a local that is not hidden.
//
// A local of the scalar half displaces the array half with it (see
// shadowTiedHalf), but only as a mirror: the array half is not a local
// itself, and `${(t)path}` inside `f(){ local PATH=/x; }` says
// `array-tied-special`, with no `local` in it. So an `unset` that reaches the
// pair from inside the call takes the scalar's local away and the **outer**
// array half with it, and nothing the call's return puts back covers the
// array half. It stays unset after the return while the scalar half is the
// caller's again.
//
// Measured 2026-12-26 on zsh 5.9.3, `env -i PATH=/usr/bin:/bin`, `-f`, the
// same on `-c`, a script file and standard input, after
// `f(){ local PATH=/x; unset PATH; }; f` (#6838):
//
//	"[$path] [$PATH]"                 `[] [/usr/bin:/bin]`
//	"${+path} $#path"                 `0 0`
//	ls (on the caller's PATH)         found: the search reads the scalar
//	PATH=/a:/b; "[$path]"             `[]`, and ls is then not found
//	path=(/a /b); "[$path] [$PATH]"   `[/a /b] [/a:/b]`
//	unset PATH; PATH=/a; "[$path]"    `[/a]`
//	h(){ local PATH=/y; "[$path]"; }  `[]`, and `[]` after h returns
//	h(){ local PATH=/y; unset PATH;
//	     PATH=/q; "[$path]"; }        `[/q]`, and `[/usr/bin /bin]` after
//
// with these as the controls, each holding the shape fixed and moving one
// thing:
//
//	f(){ local -h PATH=/x; unset PATH; }   `$path` intact: the hidden local
//	                                       is not tied (#6822)
//	f(){ local path=(/x); unset PATH; }    `$path` intact: the array half is
//	                                       the one declared, so it is a
//	                                       local and its return restores it
//	f(){ local PATH=/x; unset path; }      `$path` gone: the same as `unset
//	                                       PATH`, from the other name
//	g(){ unset PATH; } called from f       `$path` gone: the scope that made
//	                                       the local decides, not the one
//	                                       running the `unset`
//
// So **which half the call declared** decides, not which name `unset` was
// given or which call ran it. FPATH and CDPATH answer the same way, so the
// rule is the pair's and not PATH's.
//
// The array half is then *orphaned*: unset, with the pairing kept. A write
// to the scalar half while it holds a value does not reach it, which is the
// `PATH=/a:/b` row; a write to the array half itself brings it back and
// writes the scalar, and so does a write to a scalar binding that an `unset`
// had left with no value — the `unset PATH; PATH=/a` row and the last `h`
// row, whose `PATH=/q` brings the caller's array half back with it. A
// declaration making a new scalar binding is neither, which is the first `h`
// row. Writing a held scalar not reaching a removed array half is the rule
// the wordless pairs already keep (pairHalfWasRemoved); this is how one of
// the worded pairs comes to be in that state.

// unsetOrphansTheArrayHalf reports whether an `unset` reaching tie t takes
// the outer array half away for good: the innermost scope holding a local of
// the scalar half holds the array half only as that local's mirror.
func (r *Runner) unsetOrphansTheArrayHalf(t tie) bool {
	if !t.special || t.wordless {
		return false
	}
	for i := len(r.scopes) - 1; i >= 0; i-- {
		sc := r.scopes[i]
		if !sc.shadowsValue(t.scalar) {
			continue
		}
		return sc.flag(flagTieMirrorOnly, t.array) && !sc.flag(flagTieMirrorOnly, t.scalar)
	}
	return false
}

// orphanTheArrayHalf records that the array half of t has been taken away
// past every call that only mirrored it, so each of those calls returns it
// with no value. Called after the `unset` has removed both live cells.
func (r *Runner) orphanTheArrayHalf(t tie) {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		rec := r.scopes[i].record(t.array)
		if rec == nil {
			continue
		}
		if !rec.holds(flagTieMirrorOnly) {
			// A call that declared the array half itself holds its own, and
			// what it displaced is not this pair's to take.
			break
		}
		if rec.holds(recArray) {
			rec.drop(recArray)
			rec.put(recArray, false)
		}
		if rec.holds(recValue) {
			rec.drop(recValue)
			rec.put(recValue, false)
		}
		// And the removal mark, which the return's restore of the attributes
		// would otherwise take off: without it `${(t)path}` named a kind
		// for a name with no value, where the reference writes nothing.
		sc := r.scopes[i]
		sc.onReturn = append(sc.onReturn, func() {
			if cur, ok := r.tieOf(t.array); ok && cur.orphaned {
				r.attrSet(t.array, attrRemoved)
			}
		})
	}
	t.orphaned = true
	r.tieNames(t)
}

// orphanedArrayHalfComesBack reports whether a write to name, about to be
// made, brings an orphaned array half back: name is the scalar half, and an
// `unset` had left the binding being written with no value. Read before the
// write, which is what clears the removal.
func (r *Runner) orphanedArrayHalfComesBack(name string) bool {
	t, ok := r.tieOf(name)
	return ok && t.orphaned && t.scalar == name && r.attrHas(name, attrRemoved)
}

// reviveTheArrayHalf ends an orphaning: the pairing is live again, and each
// call that mirrored the array half returns it split from the scalar it
// returns, which is the value the pair would have held had it never come
// apart.
//
// Split on the way out rather than written into the records now, because
// the scalar a call returns need not be in a record at all: one the shell
// was started with answers from its environment until something assigns it.
func (r *Runner) reviveTheArrayHalf(name string) {
	t, ok := r.tieOf(name)
	if !ok || !t.orphaned {
		return
	}
	t.orphaned = false
	r.tieNames(t)
	for i := len(r.scopes) - 1; i >= 0; i-- {
		sc := r.scopes[i]
		rec := sc.record(t.array)
		if rec == nil {
			continue
		}
		if !rec.holds(flagTieMirrorOnly) {
			break
		}
		sc.onReturn = append(sc.onReturn, func() {
			if v, set := r.getVar(t.scalar); set {
				r.mirrorScalarToArray(t.scalar, v)
			}
		})
	}
}
