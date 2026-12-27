// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/driver"
)

// A refused `select` store ends the shell here, as a bare assignment over the
// same frozen name does. Measured 2026-12-27 on zsh 5.9.2, `-f`, from a script
// file, three runs with every run identical: the refusal and nothing after it,
// at 1 (#7913). See Semantics.SelectRefusedStoreEndsOnlyTheLoop.
func TestZshSelectIntoAFrozenNameEndsTheShell(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "s.zsh")
	src := "readonly a\nselect a in c; do :; done <<< 1; echo \"end $?\"\necho next $?\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	sh := zshShell()
	sh.Stdout, sh.Stderr = &out, &errs
	if code := driver.MainArgs(sh, []string{"zsh", "-f", path}); out.String() != "" || code != 1 {
		t.Errorf("out %q at %d, want nothing at 1 (err %q)", out.String(), code, errs.String())
	}
}
