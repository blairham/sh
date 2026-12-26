// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package embed is the stable way to run this shell inside another program.
//
// It is a facade over driver, interp and the dialect packages, and it is the
// only one of them with a compatibility promise: **embed follows semantic
// versioning from its first tag.** syntax, interp, driver, repl and the
// dialect packages change daily and promise nothing. A program that needs to
// build on the shell across releases imports this package and nothing else
// from this module.
//
// Three things are what the surface is for:
//
//   - registering commands written in Go, so a host program's own verbs can
//     sit inside loops, pipelines and command substitutions;
//   - running a script as a predicate, where exit status 0 means "yes";
//   - running a line a person typed, in a shell that keeps its variables,
//     functions, traps and working directory from one line to the next.
//
// The surface is kept small on purpose. A builtin sees its arguments and its
// three streams and nothing of the interpreter, which is what lets the
// interpreter keep changing underneath it. A need for more, such as setting
// a variable from a builtin, is met by a narrow addition here when it is real.
//
// # Library behavior
//
// A Shell never takes over the process. `exec` does not replace it, a fatal
// signal a script sends itself does not kill it, `umask` does not change the
// process's mask, and a trap that ignores a signal does not change the
// process's signal dispositions. Nil streams are empty rather than the process's own. Two
// Shells in one program are independent: each has its own working directory,
// environment, variables, functions and traps, and they may run at the same
// time on different goroutines.
//
// One Shell is not safe for concurrent use. It is one shell, and it runs one
// input at a time.
package embed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/blairham/sh/dialect/ash"
	"github.com/blairham/sh/dialect/bash"
	"github.com/blairham/sh/dialect/dash"
	"github.com/blairham/sh/dialect/ksh"
	"github.com/blairham/sh/dialect/zsh"
	"github.com/blairham/sh/driver"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// ErrParse is returned when a line of the input did not parse.
//
// Lines before it have run, as they do in a shell, and the shell's own
// diagnostic has been written to its standard error. The status returned
// beside it is the dialect's status for a syntax error. Test for it with
// errors.Is: a predicate that does not parse is a broken rule, not a rule
// that did not match.
var ErrParse = errors.New("embed: input did not parse")

// ErrExited is returned when an input is given to a shell that has already
// exited, through `exit` or a fatal signal. The status beside it is the one
// the shell exited with.
var ErrExited = errors.New("embed: shell has exited")

// ErrClosed is returned when an input is given to a shell after Close.
var ErrClosed = errors.New("embed: shell is closed")

// Dialects lists the names New accepts, sorted.
func Dialects() []string {
	names := make([]string, 0, len(dialects))
	for name := range dialects {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// dialects is what each name builds. core and posix have no prelude and
// register nothing.
var dialects = map[string]func() driver.Shell{
	"core": func() driver.Shell {
		return driver.Shell{
			Dialect: syntax.Core(), Semantics: interp.CoreSemantics(),
			Diagnostics: interp.CoreDiagnostics(),
		}
	},
	"posix": func() driver.Shell {
		return driver.Shell{
			Dialect: syntax.POSIX(), Semantics: interp.PosixSemantics(),
			Diagnostics: interp.PosixDiagnostics(),
		}
	},
	"bash": func() driver.Shell {
		return driver.Shell{
			Dialect: bash.Dialect(), Semantics: bash.Semantics(),
			Diagnostics: bash.Diagnostics(), Register: bash.Apply,
			Prelude: bash.Prelude(), PreludeTree: bash.PreludeTree(),
			PromptStyle: bash.PromptStyle(),
		}
	},
	"zsh": func() driver.Shell {
		return driver.Shell{
			Dialect: zsh.Dialect(), Semantics: zsh.Semantics(),
			Diagnostics: zsh.Diagnostics(), Register: zsh.Apply,
			Prelude: zsh.Prelude(), PreludeTree: zsh.PreludeTree(),
			PromptStyle: zsh.PromptStyle(),
		}
	},
	"ksh": func() driver.Shell {
		return driver.Shell{
			Dialect: ksh.Dialect(), Semantics: ksh.Semantics(),
			Diagnostics: ksh.Diagnostics(), Register: ksh.Apply,
			Prelude: ksh.Prelude(), PromptStyle: ksh.PromptStyle(),
		}
	},
	"dash": func() driver.Shell {
		return driver.Shell{
			Dialect: dash.Dialect(), Semantics: dash.Semantics(),
			Diagnostics: dash.Diagnostics(), Register: dash.Apply,
			Prelude: dash.Prelude(), PromptStyle: dash.PromptStyle(),
		}
	},
	"ash": func() driver.Shell {
		return driver.Shell{
			Dialect: ash.Dialect(), Semantics: ash.Semantics(),
			Diagnostics: ash.Diagnostics(), Register: ash.Apply,
			Prelude: ash.Prelude(), PromptStyle: ash.PromptStyle(),
		}
	},
}

// Option configures a Shell at New.
type Option func(*config)

type config struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	dir            string
	env            []string
}

// WithIO sets the shell's three streams. A nil stream is empty: a reader with
// nothing in it, or a writer that discards. Without this option all three are
// empty.
func WithIO(stdin io.Reader, stdout, stderr io.Writer) Option {
	return func(c *config) { c.stdin, c.stdout, c.stderr = stdin, stdout, stderr }
}

// WithDir sets the shell's starting working directory. Without it the shell
// starts in the process's working directory as it is when New is called. A
// `cd` in the shell moves the shell and never the process.
func WithDir(dir string) Option {
	return func(c *config) { c.dir = dir }
}

// WithEnv sets the environment the shell starts with, as NAME=value entries
// in the shape os.Environ returns. Without it the environment is empty, so
// PATH is unset and only builtins and functions can be found by name: pass
// os.Environ() to inherit the program's own.
func WithEnv(env []string) Option {
	return func(c *config) { c.env = slices.Clone(env) }
}

// IO is the three streams a builtin runs with. They are wherever the script
// pointed them, so a builtin in a pipeline reads the pipe and a builtin under
// `> f` writes the file. None of them is nil.
type IO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Builtin is a command written in Go.
//
// args are the operands, without the command's name: `greet a b` gives
// {"a", "b"}. The returned int is the command's exit status. ctx is canceled
// when the input it runs in is canceled.
type Builtin func(ctx context.Context, io IO, args []string) int

// Shell is one shell, held open across inputs.
type Shell struct {
	s      *driver.Session
	closed bool
	status int
}

// New starts a shell of the named dialect. The names are those Dialects
// lists. The dialect's own startup, its prelude, has run by the time New
// returns; no startup file of the user's is read.
func New(dialect string, opts ...Option) (*Shell, error) {
	build, ok := dialects[dialect]
	if !ok {
		return nil, fmt.Errorf("embed: unknown dialect %q: want one of %s",
			dialect, strings.Join(Dialects(), ", "))
	}
	var c config
	for _, o := range opts {
		o(&c)
	}
	sh := build()
	sh.Name = dialect
	// Never the process: driver reads nil streams and a nil environment as
	// the process's own, which is right for a shell binary and wrong here.
	sh.Stdin, sh.Stdout, sh.Stderr = orEmpty(c.stdin), orDiscard(c.stdout), orDiscard(c.stderr)
	sh.Env = c.env
	if sh.Env == nil {
		sh.Env = []string{}
	}
	sh.Dir = c.dir
	sh.KeepProcess = true
	s, status := driver.NewSession(sh)
	if s == nil {
		return nil, fmt.Errorf("embed: the %s dialect did not start (status %d)", dialect, status)
	}
	return &Shell{s: s}, nil
}

func orEmpty(r io.Reader) io.Reader {
	if r == nil {
		return strings.NewReader("")
	}
	return r
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// Register adds a builtin, or replaces one of the same name, including one
// the dialect provides. It takes effect from the next input.
func (s *Shell) Register(name string, b Builtin) {
	s.s.Runner().Register(name, func(r *interp.Runner, ctx context.Context, args []string) int {
		return b(ctx, IO{
			Stdin:  orEmpty(r.Stdin),
			Stdout: orDiscard(r.Stdout),
			Stderr: orDiscard(r.Stderr),
		}, args)
	})
}

// Run runs src as one input and returns the status the shell is left with.
// What src sets — variables, functions, traps, the working directory — is
// there for the next input.
//
// The error is nil for an input that ran, whatever its status. Otherwise it
// is ErrParse, ErrExited, ErrClosed, or ctx's own error when ctx
// was canceled or its deadline passed during the run.
func (s *Shell) Run(ctx context.Context, src string) (int, error) {
	if s.closed {
		return s.status, ErrClosed
	}
	if s.s.Exited() {
		return s.s.Runner().ExitStatus(), ErrExited
	}
	status := s.s.Run(ctx, src)
	if err := ctx.Err(); err != nil {
		return status, err
	}
	if s.s.ParseFailed() {
		return status, ErrParse
	}
	return status, nil
}

// Eval is Run with the shell's standard output captured and returned rather
// than written to the stream WithIO gave. Standard error is not captured.
//
// It is the shape a predicate or a `$(…)`-style query wants. A background job
// the input started and left running writes to the shell's own standard
// output after Eval returns, not to the captured text.
func (s *Shell) Eval(ctx context.Context, src string) (int, string, error) {
	r := s.s.Runner()
	var out bytes.Buffer
	saved := r.Stdout
	r.Stdout = &out
	defer func() { r.Stdout = saved }()
	status, err := s.Run(ctx, src)
	return status, out.String(), err
}

// Close ends the shell: the EXIT trap runs, once, and what the shell made for
// itself is removed. It returns the status the shell would exit with. Calling
// it again returns the same status and does nothing.
func (s *Shell) Close(ctx context.Context) int {
	if !s.closed {
		s.closed = true
		s.status = s.s.Close(ctx)
	}
	return s.status
}
