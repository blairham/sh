// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"io"
	"slices"
	"strings"
	"sync"
)

// Two things ksh93 does with a NUL byte that a counted `read` meets (#7216),
// each an axis of its own:
//
//   - Semantics.CountedReadEndsItsValueAtANul: a NUL that a `read -n` or
//     `read -N` takes is counted like any other byte, and it ends the value.
//     `-n` keeps what came before the first NUL and goes on reading to its
//     count or its delimiter. `-N` keeps nothing at all.
//   - Semantics.CountedReadStopTurnsTheNextNewlineIntoANul: a `-n` read of a
//     regular file that stops on its count, and not on its delimiter or the
//     end, turns the next newline the shell holds of that file into a NUL.
//     The file is not changed: `cat <&3` after it prints the newline.
//
// The second is what made #7216 look lawless. Every row there is the first
// rule followed by what a NUL does to the read that meets it: a line read
// drops it, so `read -n 4; read m` over `abcdef\nxyz\n` joins `ef` to `xyz`;
// a `-n 9` keeps `ef` and reads on through `xyz\n`; a `-N 5` keeps nothing.
// A literal NUL in the file gives the same rows, byte for byte.
//
// "The next newline the shell holds" is a newline in the 64 KiB block ksh93
// read last. Its blocks start where the shell first read the file, or where
// it read the file again after something else had, and follow on from there.
// A newline past that block is untouched. Measured 2026-12-26 on ksh93u+
// 2012-08-01, `-c`, three runs a row, with a line of zeros of the given
// length, then `xyz` and `qrs`:
//
//	where the -n 4 read was     the next newline at   the next line read
//	offset 100                  65535                 joined to xyz
//	offset 100                  65536                 xyz alone
//	offset 60000                70000                 xyz alone
//	offset 70000                80000                 joined to xyz
//	offset 65530, as -n 10      66000                 joined to xyz
//	offset 65532                66000                 xyz alone
//	offset 1000, dd read first  66000                 joined to xyz
//
// What ksh93 holds goes when the shell starts a program, runs its `sleep`, or
// makes a timed `read`. A builtin, a function, `eval`, a command
// substitution with no program in it, and a subshell keep it. A copy of the
// descriptor, `: <&3` or `exec 4<&3`, lets go of that one file and no other;
// a copy of any other descriptor keeps it. A file that is
// opened again starts afresh, and so does a pipe, which ksh93 does not hold.
// See readBuffers.

// readBufferBlock is the size of the block ksh93 reads a file in.
const readBufferBlock = 64 << 10

// readBuffers is what this shell keeps of ksh93's blocks: for each regular
// file a `read` has read, where its block starts, where the last read of it
// ended, and the offsets that read as NUL. A pointer the shell and its clones
// share, since a subshell's read of a file is the shell's in ksh93, and one
// lock, since a background job's read may run beside the shell's.
type readBuffers struct {
	mu    sync.Mutex
	files map[seekableFile]*readBuffer
}

// readBuffer is one file's block.
type readBuffer struct {
	start, end int64
	nuls       []int64
}

// readBuffersFor is the shell's readBuffers, made the first time a read asks
// in the dialect that keeps them, and nil in every other.
func (r *Runner) readBuffersFor() *readBuffers {
	if r.readBuffers == nil && r.sem().CountedReadStopTurnsTheNextNewlineIntoANul == Yes {
		r.readBuffers = &readBuffers{}
	}
	return r.readBuffers
}

// dropReadBuffers lets go of every block, as ksh93 does when it starts a
// program, runs its `sleep` or makes a timed `read`. Nothing reads as NUL
// after it, and the next read of each file starts a block of its own.
func (r *Runner) dropReadBuffers() {
	b := r.readBuffers
	if b == nil {
		return
	}
	b.mu.Lock()
	clear(b.files)
	b.mu.Unlock()
}

// forgetReadBuffer lets go of the block of src, a descriptor being copied,
// as ksh93 does for the file of a descriptor it duplicates.
func (r *Runner) forgetReadBuffer(src any) {
	b := r.readBuffers
	if b == nil {
		return
	}
	f, ok := src.(io.Reader)
	if !ok {
		return
	}
	sf, ok := rewindableFile(f)
	if !ok {
		return
	}
	b.mu.Lock()
	delete(b.files, sf)
	b.mu.Unlock()
}

// begin is a read of f starting at offset at. It hands back the offsets from
// at onward that read as NUL. A read that does not start where the last one
// ended, or starts past the block, starts a block of its own.
func (b *readBuffers) begin(f seekableFile, at int64) []int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.files == nil {
		b.files = map[seekableFile]*readBuffer{}
	}
	e := b.files[f]
	if e == nil || e.end != at || at >= e.start+readBufferBlock {
		var kept []int64
		if e != nil && e.end == at {
			kept = e.nuls
		}
		e = &readBuffer{start: at, end: at, nuls: kept}
		b.files[f] = e
	}
	i, _ := slices.BinarySearch(e.nuls, at)
	e.nuls = e.nuls[i:]
	return slices.Clone(e.nuls)
}

// finish is a read of f ending at offset at: the block moves on by whole
// blocks to hold the last byte the read took.
func (b *readBuffers) finish(f seekableFile, at int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.files[f]
	if e == nil {
		return
	}
	if at > e.start {
		e.start += (at - 1 - e.start) / readBufferBlock * readBufferBlock
	}
	e.end = at
}

// plant turns the first newline of f at or after offset at and inside its
// block into a NUL, passing over the ones already turned.
func (b *readBuffers) plant(f seekableFile, at int64) {
	ra, ok := f.(io.ReaderAt)
	if !ok {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.files[f]
	if e == nil || e.end != at {
		return
	}
	limit := e.start + readBufferBlock
	buf := make([]byte, 4096)
	for off := at; off < limit; {
		n, err := ra.ReadAt(buf[:min(int64(len(buf)), limit-off)], off)
		for i := range n {
			if buf[i] != '\n' {
				continue
			}
			p := off + int64(i)
			j, found := slices.BinarySearch(e.nuls, p)
			if found {
				continue
			}
			e.nuls = slices.Insert(slices.Clone(e.nuls), j, p)
			return
		}
		if n == 0 || err != nil {
			return
		}
		off += int64(n)
	}
}

// nulsAt is a byte source that hands out a NUL for each byte of the file at
// one of nuls, counting from offset at.
func nulsAt(next func() (byte, int), at int64, nuls []int64) func() (byte, int) {
	return func() (byte, int) {
		c, ev := next()
		if ev != evByte {
			return c, ev
		}
		for len(nuls) > 0 && nuls[0] < at {
			nuls = nuls[1:]
		}
		if len(nuls) > 0 && nuls[0] == at {
			c = 0
		}
		at++
		return c, ev
	}
}

// cutAtANul is what a counted read keeps of text in the dialect where a NUL
// ends its value: a `-n` read what came before the first NUL, and a `-N`
// read nothing at all. literal is cut with it.
func cutAtANul(text string, literal []bool, exact bool) (string, []bool) {
	i := strings.IndexByte(text, 0)
	if i < 0 {
		return text, literal
	}
	if exact {
		return "", nil
	}
	if len(literal) > i {
		literal = literal[:i]
	}
	return text[:i], literal
}

// heldRead is one `read` of a regular file in the dialect that keeps
// readBuffers: the file, where the read started, and the offsets it will
// read as NUL.
type heldRead struct {
	b    *readBuffers
	f    seekableFile
	at   int64
	nuls []int64
}

// holdRead starts a read of in, a regular file, in the dialect that keeps
// readBuffers, and is nil everywhere else. A timed read lets go of every
// block first, as ksh93 does.
func (r *Runner) holdRead(in io.Reader, timed bool) *heldRead {
	b := r.readBuffersFor()
	if b == nil {
		return nil
	}
	if timed {
		r.dropReadBuffers()
	}
	f, ok := rewindableFile(in)
	if !ok {
		return nil
	}
	at, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil
	}
	return &heldRead{b: b, f: f, at: at, nuls: b.begin(f, at)}
}

// source is next with the read's NULs in it.
func (h *heldRead) source(next func() (byte, int)) func() (byte, int) {
	if h == nil || len(h.nuls) == 0 {
		return next
	}
	return nulsAt(next, h.at, h.nuls)
}

// finish ends the read once what it did not take is given back, and turns
// the next newline into a NUL where it stopped on its count.
func (h *heldRead) finish(stoppedOnItsCount bool) {
	if h == nil {
		return
	}
	at, err := h.f.Seek(0, io.SeekCurrent)
	if err != nil {
		return
	}
	h.b.finish(h.f, at)
	if stoppedOnItsCount {
		h.b.plant(h.f, at)
	}
}
