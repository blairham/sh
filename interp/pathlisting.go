// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"os"
	"sync"
	"time"
)

// pathListings remembers what each PATH directory held the last time the
// command table was filled from it, so a refill reads again only the
// directories that have changed since.
//
// The table is emptied by every assignment to PATH (see
// forgetEveryHashedCommand), and a shell that reads `$commands` afterwards
// fills it from every directory again. A plugin manager prepends a directory
// at a time, so a real start fills the same forty directories four times over
// to pick up one new one each time — measured 2026-12-26 on the maintainer's
// configuration (#6363), four fills of 2.3–3.8 ms, of which reading the
// directories is about 1.8 ms and asking each one whether it changed is 0.05
// ms. The table itself is still emptied and filled exactly as before; only
// the reading of a directory nothing has touched is skipped.
//
// A directory is taken as unchanged when it is the same file (device and
// inode) with the same modification time and size as when it was read. Adding,
// removing or renaming an entry changes the directory's modification time, so
// that is the question that decides whether the names can have moved. One
// thing would defeat it: a change landing in the same timestamp tick as the
// read, on a filesystem whose clock is coarse. So a listing is kept only once
// the directory's modification time is settle older than the moment the read
// began — any later change then carries a later time, whatever the
// filesystem's granularity, and a directory modified within that window is
// simply read again every time.
//
// Shared by a Runner and its subshells, which run concurrently, so it carries
// its own lock. Two Runners that are not clones of each other do not share
// one, for the reason the command table itself is not shared.
type pathListings struct {
	mu   sync.Mutex
	dirs map[string]pathListing
}

type pathListing struct {
	info  os.FileInfo
	names []string
}

// pathListingSettle is how much older than a read a directory's modification
// time has to be before the listing is kept. Two seconds is the coarsest
// timestamp granularity in common use (FAT); a margin over it costs nothing,
// because the directories on PATH change rarely and a recent one is read
// again rather than trusted.
const pathListingSettle = 3 * time.Second

// pathDirNames is readDirNames for a PATH directory, answered from what it
// held last time where the directory has not changed since. The slice is
// shared and must not be written to.
func (r *Runner) pathDirNames(dir string) ([]string, error) {
	if r.pathListings == nil {
		r.pathListings = &pathListings{}
	}
	return r.pathListings.names(dir)
}

func (l *pathListings) names(dir string) ([]string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	kept, ok := l.dirs[dir]
	l.mu.Unlock()
	if ok && sameDirectoryState(kept.info, info) {
		return kept.names, nil
	}
	began := time.Now()
	names, err := readPathDir(dir)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	if info.ModTime().Before(began.Add(-pathListingSettle)) {
		if l.dirs == nil {
			l.dirs = map[string]pathListing{}
		}
		l.dirs[dir] = pathListing{info: info, names: names}
	} else {
		delete(l.dirs, dir)
	}
	l.mu.Unlock()
	return names, nil
}

// readPathDir is the read pathListings saves, a variable so that a test can
// count how often it happens.
var readPathDir = readDirNames

func sameDirectoryState(was, now os.FileInfo) bool {
	return os.SameFile(was, now) && was.ModTime().Equal(now.ModTime()) && was.Size() == now.Size()
}
