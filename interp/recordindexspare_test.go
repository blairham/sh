// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"bytes"
	"context"
	"reflect"
	"testing"
	"unsafe"

	"github.com/blairham/sh/syntax"
)

// TestAKeptRecordIndexHoldsOnlyItsOwnScope: a scope that declares more than
// recordIndexAt names keeps an index of its records, and a closed scope's
// index is kept for the next one (scopeSpares.indexes). An index handed on
// with a record still in it would make the next call find a shadow it never
// took — a name it then would not declare, or would put back wrongly.
//
// So twelve names are declared by one call, twelve others by the next, and
// the second call nests a third that redeclares the first call's names: every
// outer value has to come back, and every name the earlier calls declared has
// to be free again at the top.
func TestAKeptRecordIndexHoldsOnlyItsOwnScope(t *testing.T) {
	var out, errOut bytes.Buffer
	sem := PosixSemantics()
	sem.CallerLocalsReachTheCallee = Yes
	r := newTestRunner(t, &Runner{Stdout: &out, Stderr: &errOut, Semantics: &sem})
	src := `a1=A1 b1=B1
f() { local a1=1 a2=1 a3=1 a4=1 a5=1 a6=1 a7=1 a8=1 a9=1 a10=1 a11=1 a12=1; }
h() { local a1=3 a2=3 a3=3 a4=3 a5=3 a6=3 a7=3 a8=3 a9=3 a10=3 a11=3 a12=3; echo "h:$a1:$a12"; }
g() { local b1=2 b2=2 b3=2 b4=2 b5=2 b6=2 b7=2 b8=2 b9=2 b10=2 b11=2 b12=2; h; echo "g:$b1:$b12:$a1"; }
f; g; f; g
echo "top:$a1:$b1:${a2-unset}:${b2-unset}"
`
	f, err := syntax.Parse(src, syntax.Core())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	want := "h:3:3\ng:2:2:A1\nh:3:3\ng:2:2:A1\ntop:A1:B1:unset:unset\n"
	if out.String() != want || errOut.Len() != 0 {
		t.Fatalf("wrote %q and %q, want %q and nothing", out.String(), errOut.String(), want)
	}
	if len(r.spares.indexes) == 0 {
		t.Fatal("no index was kept: the case never reached the spare it is about")
	}
	for _, m := range r.spares.indexes {
		if len(m) != 0 {
			t.Fatalf("a kept index still holds %d records", len(m))
		}
	}
}

// TestAKeptRecordIndexIsReused: the second call of a function declaring past
// recordIndexAt writes into the index the first one left, rather than making
// and growing one of its own.
func TestAKeptRecordIndexIsReused(t *testing.T) {
	var errOut bytes.Buffer
	sem := PosixSemantics()
	r := newTestRunner(t, &Runner{Stderr: &errOut, Semantics: &sem})
	run := func(src string) {
		t.Helper()
		f, err := syntax.Parse(src, syntax.Core())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Run(context.Background(), f); err != nil {
			t.Fatal(err)
		}
	}
	run(`many() { local n1=1 n2=1 n3=1 n4=1 n5=1 n6=1 n7=1 n8=1 n9=1 n10=1` +
		` n11=1 n12=1 n13=1 n14=1 n15=1 n16=1 n17=1 n18=1 n19=1 n20=1; }`)
	kept := func() unsafe.Pointer {
		t.Helper()
		if errOut.Len() != 0 || len(r.spares.indexes) != 1 {
			t.Fatalf("the declarations wrote %q and kept %d indexes, want nothing and one",
				errOut.String(), len(r.spares.indexes))
		}
		return reflect.ValueOf(r.spares.indexes[0]).UnsafePointer()
	}
	run("many")
	first := kept()
	run("many")
	if kept() != first {
		t.Error("the second call made an index of its own rather than writing into the one the first left")
	}
}
