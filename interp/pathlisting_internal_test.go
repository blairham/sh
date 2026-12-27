// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// countingPathReads swaps the directory read for one that counts, for the
// length of a test.
func countingPathReads(t *testing.T) *int {
	t.Helper()
	n := new(int)
	was := readPathDir
	readPathDir = func(dir string) ([]string, error) {
		*n++
		return was(dir)
	}
	t.Cleanup(func() { readPathDir = was })
	return n
}

func settledDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	return dir
}

func listedNames(t *testing.T, l *pathListings, dir string) []string {
	t.Helper()
	names, err := l.names(dir)
	if err != nil {
		t.Fatal(err)
	}
	names = slices.Clone(names)
	slices.Sort(names)
	return names
}

// TestAnUntouchedPathDirectoryIsReadOnce is the saving: a directory nothing
// has changed since it was listed is answered from the listing.
func TestAnUntouchedPathDirectoryIsReadOnce(t *testing.T) {
	reads := countingPathReads(t)
	dir := settledDir(t, "a", "b")
	var l pathListings
	for range 3 {
		if got := listedNames(t, &l, dir); !slices.Equal(got, []string{"a", "b"}) {
			t.Fatalf("names = %q", got)
		}
	}
	if *reads != 1 {
		t.Errorf("an unchanged directory was read %d times, want 1", *reads)
	}
}

// TestAChangedPathDirectoryIsReadAgain is the property the saving must not
// cost: an entry added after the listing is seen on the next one.
func TestAChangedPathDirectoryIsReadAgain(t *testing.T) {
	reads := countingPathReads(t)
	dir := settledDir(t, "a")
	var l pathListings
	listedNames(t, &l, dir)
	if err := os.WriteFile(filepath.Join(dir, "new"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := listedNames(t, &l, dir); !slices.Equal(got, []string{"a", "new"}) {
		t.Errorf("after adding an entry, names = %q", got)
	}
	if err := os.Remove(filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	if got := listedNames(t, &l, dir); !slices.Equal(got, []string{"new"}) {
		t.Errorf("after removing an entry, names = %q", got)
	}
	if *reads != 3 {
		t.Errorf("a directory changed twice was read %d times, want 3", *reads)
	}
}

// TestARecentlyModifiedPathDirectoryIsNotKept covers the coarse clock: a
// directory modified within the settle window of the read is read again every
// time, because a change in the same tick would leave its time unchanged.
func TestARecentlyModifiedPathDirectoryIsNotKept(t *testing.T) {
	reads := countingPathReads(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	var l pathListings
	listedNames(t, &l, dir)
	listedNames(t, &l, dir)
	if *reads != 2 {
		t.Errorf("a directory modified just now was read %d times, want 2", *reads)
	}
}

// TestAReplacedPathDirectoryIsReadAgain covers a directory moved over by
// another with the same time and size: a different file is a different
// listing.
func TestAReplacedPathDirectoryIsReadAgain(t *testing.T) {
	reads := countingPathReads(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "bin")
	other := filepath.Join(parent, "other")
	for _, d := range []string{dir, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "b"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for _, d := range []string{dir, other} {
		if err := os.Chtimes(d, old, old); err != nil {
			t.Fatal(err)
		}
	}
	var l pathListings
	listedNames(t, &l, dir)
	if err := os.Rename(dir, filepath.Join(parent, "gone")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, dir); err != nil {
		t.Fatal(err)
	}
	if got := listedNames(t, &l, dir); !slices.Equal(got, []string{"b"}) {
		t.Errorf("after the directory was replaced, names = %q", got)
	}
	if *reads != 2 {
		t.Errorf("a replaced directory was read %d times, want 2", *reads)
	}
}
