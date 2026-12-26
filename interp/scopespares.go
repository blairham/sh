// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// scopeSpares holds the records of scopes that have closed, emptied, for the
// next scope or declaration to write into.
//
// A scope keeps what a declaration displaced in a record per name — see
// scoperecords.go — and each one is an allocation, as is the list that holds
// them. When the records were a table per kind, `local a` made about thirty
// allocations for one name (#6361); keeping the closed scope's records for
// the next call makes a declaration cost the writes it does and not the
// storage it writes into. This is the variable-store sibling of what #6100
// did for the option table.
//
// What a scope sees is unchanged: a scope still starts with no records, and
// is handed a spare only at the moment it would have made one.
//
// Per runner, and never shared: a clone starts with none (see ownTables), so a
// subshell running beside its parent cannot be handed a table the parent is
// writing. A popped scope is released only by the runner popping it, after
// everything that reads its tables has run.
type scopeSpares struct {
	records []*shadowRecord
	lists   [][]*shadowRecord
	// indexes are closed scopes' indexes of their records by name, emptied.
	// A scope keeps one once it holds more than recordIndexAt records, and a
	// function declaring sixty names made one and grew it four times on every
	// call — the table, its rehashes and the clearing of each new one were
	// about a third of what that declaration block cost (#6423). An emptied
	// map keeps the room it grew to, so the next call's index is written
	// into rather than made.
	indexes []map[string]*shadowRecord
	// names is the list a return gathers the names to put back into. See
	// Runner.popScope, which takes it for the length of one unwind.
	names []string
	// scopes are closed scopes themselves, emptied: a function call opens
	// one, so keeping them makes a call that declares nothing allocate
	// nothing for its scope. Released by whoever pushed the scope, once it
	// has read the last thing it needs off it — callFuncInPlace reads the
	// trap record after the unwind.
	scopes []*scope
	// turns are finished declaration operand walks, emptied. The column that
	// stores every operand in turn starts one for every declaration it runs,
	// and each is over a kilobyte, most of it the room four holds are saved
	// into. Released by the command that started it, once it has put back
	// what the walk held — see Runner.simpleCommand.
	turns []*operandsInTurn
}

// takeScope is an empty scope, a kept one where there is one.
func (s *scopeSpares) takeScope() *scope {
	if n := len(s.scopes); n > 0 {
		sc := s.scopes[n-1]
		s.scopes[n-1] = nil
		s.scopes = s.scopes[:n-1]
		return sc
	}
	return &scope{}
}

// releaseScope empties a closed scope and keeps it for the next call, with
// the room its return hooks had: nearly every call registers one.
func (s *scopeSpares) releaseScope(sc *scope) {
	hooks := sc.onReturn
	clear(hooks)
	*sc = scope{onReturn: hooks[:0]}
	if len(s.scopes) < maxScopeSpares {
		s.scopes = append(s.scopes, sc)
	}
}

// takeTurn is an empty operand walk, a kept one where there is one.
func (s *scopeSpares) takeTurn() *operandsInTurn {
	if n := len(s.turns); n > 0 {
		t := s.turns[n-1]
		s.turns[n-1] = nil
		s.turns = s.turns[:n-1]
		return t
	}
	return new(operandsInTurn)
}

// releaseTurn empties a finished operand walk, so nothing its holds saved is
// kept alive, and keeps it for the next declaration. Walks nest only as deep
// as a declaration runs inside another's operands, so a few are kept.
func (s *scopeSpares) releaseTurn(t *operandsInTurn) {
	if t == nil {
		return
	}
	*t = operandsInTurn{}
	if len(s.turns) < maxTurnSpares {
		s.turns = append(s.turns, t)
	}
}

// maxTurnSpares bounds the kept operand walks.
const maxTurnSpares = 8

// maxScopeSpares bounds each list. A call stack deeper than this holds more
// records at once than are kept, and the surplus is left to the collector, so
// one deep recursion does not pin its records for the life of the shell.
const maxScopeSpares = 256

// takeRecord is an empty record, a kept one where there is one.
func (s *scopeSpares) takeRecord() *shadowRecord {
	if n := len(s.records); n > 0 {
		rec := s.records[n-1]
		s.records[n-1] = nil
		s.records = s.records[:n-1]
		return rec
	}
	return new(shadowRecord)
}

// takeRecordList is an empty list to hold a scope's records.
func (s *scopeSpares) takeRecordList() []*shadowRecord {
	if n := len(s.lists); n > 0 {
		l := s.lists[n-1]
		s.lists[n-1] = nil
		s.lists = s.lists[:n-1]
		return l
	}
	return make([]*shadowRecord, 0, 4)
}

// takeRecordIndex is an empty index for a scope's records, a kept one where
// there is one. n is how many records it is about to hold.
func (s *scopeSpares) takeRecordIndex(n int) map[string]*shadowRecord {
	if k := len(s.indexes); k > 0 {
		m := s.indexes[k-1]
		s.indexes[k-1] = nil
		s.indexes = s.indexes[:k-1]
		return m
	}
	return make(map[string]*shadowRecord, n)
}

// maxIndexSpares bounds the kept indexes: one is held per open scope that
// declared past recordIndexAt, so this is a call depth, not a count of calls.
const maxIndexSpares = 32

// maxKeptIndex is the most names an index may have held and still be kept. A
// map keeps the room it grew to, so one call that declared thousands of names
// would otherwise pin that room for the life of the shell.
const maxKeptIndex = 1024

// releaseScopeTables hands the closed scope's records back for reuse, emptied
// so that nothing they held is kept alive by the list, and clears the scope's
// own fields so nothing reads a record through the closed scope.
func (r *Runner) releaseScopeTables(sc *scope) {
	s := &r.spares
	if m := sc.recordIndex; m != nil && len(m) <= maxKeptIndex && len(s.indexes) < maxIndexSpares {
		clear(m)
		s.indexes = append(s.indexes, m)
	}
	for i, rec := range sc.records {
		if len(s.records) < 4*maxScopeSpares {
			*rec = shadowRecord{}
			s.records = append(s.records, rec)
		}
		sc.records[i] = nil
	}
	if sc.records != nil && len(s.lists) < maxScopeSpares {
		s.lists = append(s.lists, sc.records[:0])
	}
	sc.records, sc.recordIndex = nil, nil
}
