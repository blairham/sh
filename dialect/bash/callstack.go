// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash

import (
	"slices"
	"strconv"

	"github.com/blairham/sh/interp"
)

// The three arrays bash keeps in step about where a script is.
//
//	BASH_SOURCE   the file each frame was read from
//	FUNCNAME      the function each frame is in
//	BASH_LINENO   the line each frame was called from
//
// `${BASH_SOURCE[0]}` is how a script finds its own directory, which is the
// first thing a great many of them do — bats stops on it before printing
// anything at all.
//
// The stack is the core's and the names are bash's. zsh spells the same
// state `funcstack` and `funcfiletrace`, ksh93 has `.sh.fun`, and dash has
// none of it, which is why nothing under interp/ says any of these words.
func registerCallStack(r *interp.Runner) {
	r.SetDynamicArray("BASH_SOURCE", func(r *interp.Runner) []string {
		frames := r.CallStack()
		out := make([]string, 0, len(frames))
		for _, f := range frames {
			out = append(out, f.File)
		}
		return out
	})

	r.SetDynamicArray("FUNCNAME", func(r *interp.Runner) []string {
		frames := r.CallStack()
		// Absent where no **function** has been entered, rather than empty,
		// which is a different thing to a script testing it: bash documents
		// this as existing only inside a function, and a sourced file is not
		// one however many frames it has put on the stack.
		//
		// Measured 2026-09-22 on bash 5.3.20 from a script file, with a
		// script sourcing `a.inc`, `a.inc` sourcing `b.inc`, and `b.inc`
		// calling a function `q`:
		//
		//	in a.inc     ${FUNCNAME[@]} empty, ${#BASH_SOURCE[@]} 2
		//	in b.inc     empty, 3
		//	in q         `q source source main`, 4
		//	in a `g` sourcing from inside `h`   `source g h main`
		//
		// So the `source` frames are in the array the moment a function is
		// anywhere on the stack, and so is the script's own `main` — and
		// neither is there while the stack holds nothing but sourced files.
		// The companion arrays do not follow it: BASH_SOURCE and BASH_LINENO
		// count every frame in all four of those rows, which is why this is
		// the only one of the three that asks.
		if !slices.ContainsFunc(frames, interp.Frame.IsFunction) {
			return nil
		}
		out := make([]string, 0, len(frames))
		for _, f := range frames {
			if f.Name == "" {
				// The script's own frame, which bash calls `main`. Only
				// there when the shell was given a file: `-c` reports the
				// function alone.
				out = append(out, "main")
				continue
			}
			out = append(out, f.Name)
		}
		return out
	})

	// The other two, which are a *record* rather than a view of the stack:
	// they are kept only while extended debugging is on, and what is in them
	// is what was in them when each call was entered. See
	// interp/callarguments.go, and Runner.SetRecordsCallArguments for what
	// turning the record on does to the frame it is turned on in.
	//
	// BASH_ARGC is one count per call, innermost first; BASH_ARGV is every
	// argument of every call in one list, and it is a **stack** — the
	// innermost call's last argument is element 0. Measured on bash 5.3.15,
	// 2026-09-14: `g(){ …; }; f(){ g x y z; }; f a b` under `shopt -s
	// extdebug` answers `3 2 0` and `z y x b a`, where the trailing `0` is
	// the top level's own arguments under `-c` with no operands (#2476).
	r.SetDynamicArray("BASH_ARGC", func(r *interp.Runner) []string {
		frames := r.CallArguments()
		out := make([]string, 0, len(frames))
		for _, args := range frames {
			out = append(out, strconv.Itoa(len(args)))
		}
		return out
	})

	r.SetDynamicArray("BASH_ARGV", func(r *interp.Runner) []string {
		// Never nil: the parameter **exists** with no calls recorded, where
		// FUNCNAME does not, and a listing tells the two apart by exactly
		// that. Measured 2026-09-18 on bash 5.3.20 at the top level,
		// `declare -a BASH_ARGV=()` against `declare -a FUNCNAME` with no
		// `=`. See declarationOf's produced-array branch.
		if flat := r.CallArgumentsFlat(); flat != nil {
			return flat
		}
		return []string{}
	})

	// Four of the five refuse `unset`, and FUNCNAME is the one that does not
	// — see Runner.RefuseUnset for the measurement.
	for _, name := range []string{"BASH_SOURCE", "BASH_LINENO", "BASH_ARGV", "BASH_ARGC"} {
		r.RefuseUnset(name)
	}

	// And the same four take an assignment at status 0 and discard it, the
	// way BASHPID and GROUPS do (see shellparameters.go): the producer goes
	// on answering. Measured 2026-10-05 on bash 5.3.20, `env -i`, `-c`:
	//
	//	BASH_LINENO=(z); declare -p BASH_LINENO     declare -a BASH_LINENO=()
	//	BASH_SOURCE=(z), BASH_ARGV=(z)              the same, `=()`
	//	BASH_ARGC=(z); declare -p BASH_ARGC         ([0]="0")
	//	f(){ BASH_SOURCE=(z); declare -p …; }; f    the producer's frames
	//	BASH_ARGV[3]=x, BASH_LINENO+=(z)            0, and nothing stored
	//	read -a BASH_ARGV <<< "a b"                 nothing stored
	//
	// where this stored each write and listed it back (#6053). A writer is
	// what a produced array a script may assign to needs — see
	// interp.Runner.SetDynamicArrayWriter — and these four discard.
	//
	// One row is recorded and not modeled: after `BASH_ARGC=(z)` at the top
	// level, a function's `declare -p BASH_ARGC` reads `([0]="0")` where it
	// reads `()` with no assignment made.
	for _, name := range []string{"BASH_SOURCE", "BASH_LINENO", "BASH_ARGV", "BASH_ARGC"} {
		r.SetDynamicArrayWriter(name, func(*interp.Runner, []string) {})
	}

	// And how the five list back, which a produced parameter has to be told:
	// `declare -p FUNCNAME` was `FUNCNAME: not found` at 1 from a name the
	// same shell answers `${FUNCNAME[0]}` for, so the listing and the
	// expansion disagreed about whether the name existed (#3099).
	//
	// No letters to state — the `-a` a listing writes comes from the elements
	// being an array — so the declaration is empty and its whole job is to
	// put the name into a listing at all. Measured 2026-09-18 on bash 5.3.20:
	// `declare -a BASH_SOURCE=([0]="p3.sh")` from a script, `declare -a
	// FUNCNAME` with no `=` at the top level where the parameter is absent
	// rather than empty, and `declare -a BASH_ARGV=()` for one that is empty.
	for _, name := range []string{
		"FUNCNAME", "BASH_ARGC", "BASH_ARGV",
	} {
		r.SetDynamicDeclaration(name, interp.ProducedDeclaration{Array: true, LocalIsRefused: true})
	}

	// Two of the five write their elements in the operand-less listing as
	// well, which is the per-parameter fact ProducedDeclaration.ListsItsElements
	// is for. Measured 2026-09-20 on bash 5.3.20, a script file whose only
	// line is `declare -p`, under `env -i PATH=/usr/bin:/bin LC_ALL=C`:
	//
	//	declare -a BASH_ARGC=()
	//	declare -a BASH_ARGV=()
	//	declare -a BASH_LINENO=([0]="0")
	//	declare -a BASH_SOURCE=([0]="p.sh")
	//	declare -a DIRSTACK=()
	//	declare -a FUNCNAME
	//	declare -a GROUPS=()
	//
	// The withholding is real and not an empty parameter: the *named*
	// `declare -p BASH_ARGC` in the same shell writes `([0]="0")`. So the
	// line is drawn per name, exactly as it is for PIPESTATUS, and these two
	// are on the other side of it.
	//
	// All five refuse a function's own declaration — see
	// ProducedDeclaration.LocalIsRefused. Measured 2026-12-27 on bash 5.3.20
	// and 3.2.57, `f(){ local FUNCNAME; echo $? $FUNCNAME; }; f` writes
	// `local: FUNCNAME: variable may not be assigned value` and `1 f` (#7881).
	for _, name := range []string{"BASH_SOURCE", "BASH_LINENO"} {
		r.SetDynamicDeclaration(name, interp.ProducedDeclaration{
			Array: true, ListsItsElements: true, LocalIsRefused: true,
		})
	}

	r.SetDynamicArray("BASH_LINENO", func(r *interp.Runner) []string {
		frames := r.CallStack()
		out := make([]string, 0, len(frames))
		for _, f := range frames {
			// Nothing called the script, so its own frame reports 0 — which
			// is what the zero Line already holds.
			out = append(out, strconv.Itoa(f.Line))
		}
		return out
	})
}
