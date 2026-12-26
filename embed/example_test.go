// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package embed_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/blairham/sh/embed"
)

// A host program's own verb, registered as a builtin, inside a loop and a
// pipeline the shell provides.
func ExampleShell_Register() {
	ctx := context.Background()
	sh, err := embed.New("bash", embed.WithIO(nil, os.Stdout, os.Stderr))
	if err != nil {
		panic(err)
	}
	defer sh.Close(ctx)

	// `ai PROMPT` reads its standard input, as `gh pr diff 42 | ai review`
	// would, and answers on standard output.
	sh.Register("ai", func(_ context.Context, io embed.IO, args []string) int {
		in, _ := readAll(io.Stdin)
		fmt.Fprintf(io.Stdout, "ai %s: %d bytes in\n", strings.Join(args, " "), len(in))
		return 0
	})

	_, _ = sh.Run(ctx, `for i in 1 2; do ai "fix #$i" </dev/null; done
printf 'diff text' | ai review`)
	// Output:
	// ai fix #1: 0 bytes in
	// ai fix #2: 0 bytes in
	// ai review: 9 bytes in
}

// A router rule's `when:` predicate: exit status 0 is a match, and a rule
// that does not parse is an error rather than a non-match.
func ExampleShell_Eval() {
	ctx := context.Background()
	match := func(rule string) string {
		sh, err := embed.New("posix")
		if err != nil {
			panic(err)
		}
		defer sh.Close(ctx)
		status, _, err := sh.Eval(ctx, rule)
		switch {
		case err != nil:
			return "broken rule"
		case status == 0:
			return "match"
		}
		return "no match"
	}
	fmt.Println(match(`[ 25 -gt 20 ]`))
	fmt.Println(match(`[ 5 -gt 20 ]`))
	fmt.Println(match(`[ 5 -gt 20` + "\n" + `if`))
	// Output:
	// match
	// no match
	// broken rule
}

func readAll(r io.Reader) ([]byte, error) { return io.ReadAll(r) }
