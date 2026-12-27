// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package blocks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/blairham/sh/internal/boundary"
	"github.com/blairham/sh/internal/event"
	"github.com/blairham/sh/internal/secret"
)

// IndexName is the flat index older stores wrote, and this version only ever
// reads.
//
// Kept because a store is somebody's record and an upgrade must not lose the
// front of it. Records go to a dated shard now — see IndexPath — and this file
// holds everything written before that change, which makes it the oldest part
// of any store that has one. Nothing appends to it again, so it stops growing
// on the first run of this version and is the one part of a store `rm` still
// cannot take a slice of.
const IndexName = "index.jsonl"

// bodyDir is where a block's output is kept, sharded by date underneath.
//
// By date rather than by a prefix of the id, and the reason is retention:
// nothing in the shell ever deletes a record, so a person's own `rm -rf
// body/2026/08` has to be the answer, and a date is the only sharding somebody
// can act on. Sharding on the id would be uniform and useless — the front of
// an id is a timestamp, so every block in an eighteen-minute window shares its
// first eight characters.
const bodyDir = "body"

// A Store is one session's view of the block store.
//
// The zero value is a store that is turned off: every method succeeds and
// writes nothing, which is what a session with no home, an empty
// SH_BLOCKS_DIR, or an empty HISTFILE has. That is a state to arrive at
// deliberately and often, so it costs a nil check rather than an error path at
// every call site.
type Store struct {
	// dir is the store's root. Empty is the off state.
	dir string
	// bound is the session's gate and event sink, because this store is inside
	// the boundary rather than beside it: SH_BLOCKS_DIR is a shell variable,
	// so a line typed at the prompt chooses the path, and an open a script can
	// aim is an open a policy is entitled to refuse.
	bound boundary.Boundary
	// session identifies the shell that wrote a record. Nothing in the event
	// stream carries one, and an append-only file that several shells write to
	// is unreadable without it.
	session string

	// mu guards the index handle and everything about writing a line to it. A
	// Store is reached from the prompt loop and, once output capture exists,
	// from whatever closes a block, so the file handle is shared state.
	mu sync.Mutex
	// index is opened on the first append rather than at session start. A
	// shell that is opened and closed without running anything leaves no file
	// behind, which is what makes turning the feature on cost nothing to
	// somebody who never uses it.
	index  *os.File
	opened bool
	// shard is the dated index the open handle is appending to, so a session
	// that runs past midnight notices that its records now belong in the next
	// day's file rather than filing them under the day it started.
	shard string
}

// Open prepares a store rooted at dir.
//
// An empty dir is the off switch and gives back a zero Store, which every
// method tolerates. Nothing is created here: the directory and the index are
// made when the first record is appended.
func Open(dir string, b boundary.Boundary, session string) *Store {
	if dir == "" {
		return &Store{}
	}
	return &Store{dir: dir, bound: b, session: session}
}

// Session is the id of the shell this store is writing as.
func (s *Store) Session() string {
	if s == nil {
		return ""
	}
	return s.session
}

// Dir is the store's root, and empty when the store is off.
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// Append writes one record.
//
// The record is filled in with the schema version and this session's id, so a
// caller cannot get either wrong, and it is written as a single Write under
// O_APPEND: that is what lets two shells share the file without either of them
// locking it or losing the other's lines. A record longer than the
// filesystem's atomic write could in principle be torn by a concurrent writer,
// and Load skips a line that will not parse — which is the property JSON Lines
// was chosen for.
//
// A command line carrying a credential is not written at all: no record and no
// body. The credential essentially *is* the command — `export TOKEN=…` is
// nothing else — so a record of it with the value taken out recalls nothing
// anyone wanted, and the block store must not become the copy of the history
// that the history file refused to keep. This is the same rule the line file
// applies, on the same table, at the same point.
//
// Nothing is reported to the caller about that refusal, because the prompt has
// already said so at the moment the line was typed, which is where a person
// can act on it.
func (s *Store) Append(ctx context.Context, r Record) error {
	if s == nil || s.dir == "" {
		return nil
	}
	if _, found := secret.Default().Match(r.Command); found {
		return nil
	}
	r.V, r.Session = Version, s.session
	line, err := encode(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.indexFile(ctx, r.Start)
	if f == nil {
		return err
	}
	_, err = f.Write(line)
	return err
}

// Output is what a block printed, as the caller measured it.
//
// Text is what will be kept and Bytes is what the command actually wrote, which
// is larger when Truncated is set. The two are separate because the record
// reports the true size: a consumer looking at a body has to be able to tell
// whether it is looking at all of one.
type Output struct {
	Text      string
	Bytes     int64
	Truncated bool
}

// Record writes one block: its body first, then the record that names it.
//
// One entry point rather than two calls in the right order, because the order
// is the invariant. A command line carrying a credential is refused here,
// before anything is written, so the body of a block that will not be recorded
// is never created — a store that wrote the output and then declined the record
// would leave the interesting half on disk with nothing pointing at it.
//
// The body first and the record second, so that a record naming a body always
// has one. The reverse order leaves a window where a shell that died between
// the two writes has a record pointing at a file that was never made; a body
// with no record is invisible instead, and is what the date-sharded layout
// makes easy to sweep up.
func (s *Store) Record(ctx context.Context, r Record, out Output) error {
	if s == nil || s.dir == "" {
		return nil
	}
	if _, found := secret.Default().Match(r.Command); found {
		return nil
	}
	if out.Text != "" {
		path, err := s.WriteBody(ctx, r.ID, r.Start, out.Text)
		if err != nil {
			return err
		}
		if path != "" {
			r.Output, r.OutputBytes = path, out.Bytes
			r.Truncated, r.Streams = out.Truncated, StreamsMerged
		}
	}
	return s.Append(ctx, r)
}

// indexFile is the open shard, opened on first use and reopened when the date
// moves.
//
// Opened once and kept, rather than opened per record: a record is written
// after every command, and a shell that opened and closed a file each time
// would be paying for this at the prompt. The append mode is what makes the
// shared handle safe anyway — the offset is taken at the write, not at the
// open, so a second shell appending in between does not overwrite anything.
//
// The shard is chosen by the time the block *started*, which is also what
// names its body, so the two halves of a record are always filed under the
// same date and one `rm -rf` takes both. A session left open overnight
// therefore rolls over on its first command of the new day rather than filing
// a week of work under the Monday it was started on — which is the failure
// that would have made the sharding useless for exactly the long-lived
// sessions it is for.
//
// A refusal is remembered as an open that produced no file, so a policy that
// hides the store is asked once rather than at every command. Remembered per
// shard, because a new day is a new path and a policy is entitled to answer
// about it differently.
func (s *Store) indexFile(ctx context.Context, start time.Time) (*os.File, error) {
	rel := IndexPath(start)
	if s.opened && s.shard == rel {
		return s.index, nil
	}
	if s.index != nil {
		// Yesterday's shard. Closed rather than leaked, and its error dropped:
		// every record was written with one Write, so there is nothing
		// buffered to lose and nothing a caller could do about a failed close.
		_ = s.index.Close()
		s.index = nil
	}
	s.opened, s.shard = true, rel
	path := filepath.Join(s.dir, filepath.FromSlash(rel))
	// 0700 and 0600: a block store is a record of what someone typed and what
	// it printed, which is not something to leave readable by everyone on the
	// machine. The history file already sets that bar.
	f, err := s.bound.OpenFile(ctx, boundary.File{
		Path:    path,
		Flags:   os.O_APPEND | os.O_CREATE | os.O_WRONLY,
		Perm:    0o600,
		Parents: true,
	})
	if errors.Is(err, boundary.ErrRefused) {
		// Refused, and silently: a policy that hid the store meant for it not
		// to be written, and the sink has the refusal.
		return nil, nil //nolint:nilnil // A refused store is silence, not an error.
	}
	if err != nil {
		return nil, err
	}
	s.index = f
	return f, nil
}

// Close releases the index.
//
// No flush and no sync: every record was written with one Write, so there is
// nothing buffered in this process to lose. A shell that is killed keeps
// everything up to the last completed command, which is the case where the
// record is most wanted and is the reason a record is written when a block
// closes rather than when the session ends.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index == nil {
		return nil
	}
	f := s.index
	s.index, s.opened, s.shard = nil, false, ""
	return f.Close()
}

// BodyPath is where a block's output goes, relative to the store.
//
// Relative because that is what the record carries: a store somebody moved,
// copied out of a backup, or mounted somewhere else still resolves.
func BodyPath(id string, t time.Time) string {
	return filepath.ToSlash(filepath.Join(bodyDir, t.UTC().Format("2006/01/02"), id+".out"))
}

// WriteBody writes a block's output and returns the path to record.
//
// The text is redacted rather than refused, which is the other half of the
// split the secret table is built for: dropping a two-hundred-kilobyte build
// log because one line of it echoed a token destroys exactly what the person
// wanted to keep. The command line is the case that gets dropped whole, and
// Append does that.
//
// An empty path comes back when the store is off or the write was refused, and
// the caller records a block with no output — which is a state it has to
// handle anyway, since a body file can be deleted after the fact.
func (s *Store) WriteBody(ctx context.Context, id string, t time.Time, text string) (string, error) {
	if s == nil || s.dir == "" || text == "" {
		return "", nil
	}
	rel := BodyPath(id, t)
	full := filepath.Join(s.dir, filepath.FromSlash(rel))
	redacted, _ := secret.Default().Redact(text)
	err := s.bound.WriteFile(ctx,
		boundary.File{Path: full, Perm: 0o600, Parents: true}, []byte(redacted))
	if errors.Is(err, boundary.ErrRefused) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return rel, nil
}

// Body reads back what a block printed.
//
// A missing file is not an error. Nothing in the shell deletes a body, so the
// only way one goes is that a person removed it — which the date-sharded
// layout is built to make easy — and a block whose output has been cleaned up
// is a block with no output, exactly like one recorded with capture off.
func (s *Store) Body(ctx context.Context, r Record) (string, bool) {
	if s == nil || s.dir == "" || r.Output == "" {
		return "", false
	}
	full := filepath.Join(s.dir, filepath.FromSlash(r.Output))
	b, err := s.bound.ReadFile(ctx, full)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// Load reads the last n records, oldest first.
//
// Bounded, in time and in memory, by reading the newest shard backwards and
// stopping as soon as it has n. That is the half of #2275 the layout alone did
// not fix: this used to decode every record in the store into a slice and
// *then* keep the last n, so `-blocks-show 1` cost 3.5 s and 1.1 GB of
// resident memory on a store of 1.3M records — against a comment in cmd/sh
// promising that naming a block costs the same after a year of use as it does
// on the first morning. The result was bounded and the read was not.
//
// Shards are walked newest first and the flat index older stores wrote is read
// last, since it holds only what was written before the sharding. The store is
// never rewritten and never trimmed by the shell, so what bounds a *reader* is
// still all the bounding there is — this makes that bound mean something.
//
// A line that will not parse is skipped rather than ending the read. That is
// the property JSON Lines was chosen for: a torn write costs one record, and a
// record from a future schema version is skipped by decode rather than here —
// Load reports what it read and the caller decides what it understands.
func (s *Store) Load(ctx context.Context, n int) []Record {
	if s == nil || s.dir == "" || n <= 0 {
		return nil
	}
	var recs []Record
	for rel := range s.shards(ctx) {
		recs = s.tail(ctx, rel, n, recs)
		if len(recs) >= n {
			break
		}
	}
	// Read newest first because that is the direction a bounded read has to go
	// in; handed back oldest first because that is the order a log is read and
	// the order every caller was written against.
	slices.Reverse(recs)
	return recs
}

// ErrNoSuchBlock is what Find reports when nothing matches.
var ErrNoSuchBlock = errors.New("no such block")

// Find resolves the way a person names a block: an id, or how far back it is.
//
// Two forms rather than one, because the obvious third does not work here.
// Prefix matching — natural for a content-addressed id — is useless when the
// front of an id is a timestamp: an eight-character prefix is shared by every
// block in an eighteen-minute window. So a *recency number* is the short form,
// `1` being the most recent, and it is told from an id by length, which means
// the two coexist without a flag to say which was meant.
//
// The search reads at most limit records, which bounds what naming a block
// costs on a store that has been accumulating for a year.
func (s *Store) Find(ctx context.Context, name string, limit int) (Record, error) {
	recs := s.Load(ctx, limit)
	if n, ok := recency(name); ok {
		if n <= 0 || n > len(recs) {
			return Record{}, ErrNoSuchBlock
		}
		return recs[len(recs)-n], nil
	}
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].ID == name {
			return recs[i], nil
		}
	}
	return Record{}, ErrNoSuchBlock
}

// recency reads the "how far back" form: a run of decimal digits, shorter than
// an id.
//
// The length test is the whole of the disambiguation and it is not decoration.
// base32hex's alphabet begins with the ten digits, so an id *can* be all
// digits — vanishingly unlikely and not impossible — and a rule that read only
// the characters would one day resolve a real id as the twelfth-most-recent
// block. An id is always exactly event.IDLength characters and a recency number is
// never that long, so the two sets do not meet.
func recency(name string) (int, bool) {
	if name == "" || len(name) >= event.IDLength {
		return 0, false
	}
	n := 0
	for _, r := range name {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
		if n > 1<<30 {
			// Further digits cannot name a block and would overflow eventually.
			return 1 << 30, true
		}
	}
	return n, true
}
