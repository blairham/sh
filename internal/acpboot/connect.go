// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package acpboot

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/blairham/sh/driver"
	"github.com/blairham/sh/internal/acp"
	"github.com/blairham/sh/internal/boundary"
	"github.com/blairham/sh/internal/event"
	"github.com/blairham/sh/internal/sigbook"
	"github.com/blairham/sh/internal/termhost"
	"github.com/blairham/sh/repl"
)

// `sh -acp-connect CMD...`: the other direction. This shell launches a coding
// agent and is the environment it runs inside.
//
// The reason to do it this way round rather than let the agent read files for
// itself is the whole thesis of the gate: an agent under an editor opens what
// it likes and nobody sees it, and an agent under this shell can be told to
// ask — so `sh -deny /etc -acp-connect …` refuses the agent a directory, and
// `-trace-events` shows every file it was given. That is a policy on an agent,
// enforced by a shell, which is a thing no editor can offer.
//
// The agent is launched exactly as the registry says to launch it:
//
//	sh -acp-connect npx @google/gemini-cli --acp
//	sh -acp-connect npx @agentclientprotocol/claude-agent-acp
//	sh -acp-connect npx @agentclientprotocol/codex-acp
//
// Prompts are read from standard input, a line at a time, and what the agent
// says comes back on standard output — unless `-acp-prompt FILE` names one
// whole prompt instead, which is sent as a single turn before the shell exits.
// See readPrompt.
//
// Authentication is the first thing that happens rather than the last: two of
// the three published agents refuse a session with -32000 until it has, so
// `-acp-auth ID` names one of the methods the agent advertised and settles it
// between the handshake and the session. Which method is a person's choice and
// there is no default, because a client that picked a credential path on
// somebody's behalf would be guessing about their account.
//
// Terminal auth is the half a shell is unusually well placed to serve, and it
// is not a message: the client runs the agent's own command *again*, with the
// method's extra arguments, on the terminal this shell is already attached to.
// That is why it is offered only when this process has one — see terminalAuth.
//
// A person answers here, where a person actually is. A permission request the
// agent makes is put to them at the terminal, and so is an elicitation — the
// protocol's own way of asking a human for something that is not permission.
// -acp-allow still answers everything without asking, and a run with no
// terminal refuses everything, because nobody to ask is a denial.

// connectACP drives an agent and returns the status to exit with.
func connectACP(self, dash string, sh driver.Shell, allow bool, authMethod, promptFile string, argv []string) int {
	if len(argv) == 0 {
		fmt.Fprintf(os.Stderr, "%s: %sacp-connect needs the command that starts an agent\n", self, dash)
		return serveFailure
	}
	// The same gate and sink a shell here would have been given, so -deny and
	// -trace-events reach the agent's accesses exactly as they reach a
	// script's — and the prompt file's, below.
	//
	// The session is the front end's, and this route makes its own: nothing
	// here goes through driver, which is where a shell's run is normally
	// named, so without one every record of what the agent was allowed would
	// belong to no run.
	bound := boundary.Boundary{Gate: sh.Gate, Events: sh.Events, Session: runID(sh)}

	// The prompt is read before the agent is started, so a file that is not
	// there, holds nothing, or is one the policy refuses costs no launch, no
	// handshake and no turn.
	var next prompts
	if promptFile != "" {
		text, err := readPrompt(context.Background(), bound, promptFile, os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %sacp-prompt: %v\n", self, dash, err)
			return serveFailure
		}
		next = whole(text)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	agent := exec.CommandContext(ctx, argv[0], argv[1:]...)
	// Its own group, so that ending it ends what it started; and ending it
	// is bounded, so that an agent which does not leave when its input
	// closes cannot keep this shell waiting. See endAgent.
	ownGroup(agent)
	agent.Cancel = func() error { return signalGroup(agent) }
	agent.WaitDelay = agentKillDelay
	toAgent, err := agent.StdinPipe()
	if err != nil {
		return fail1(self, "agent input: %v", err)
	}
	fromAgent, err := agent.StdoutPipe()
	if err != nil {
		return fail1(self, "agent output: %v", err)
	}
	logs, err := agent.StderrPipe()
	if err != nil {
		return fail1(self, "agent diagnostics: %v", err)
	}
	if err := agent.Start(); err != nil {
		return fail1(self, "%s: %v", argv[0], err)
	}
	// Forwarded rather than ignored. An agent that will not start says why
	// there — measured, an agent that cannot authenticate writes its reason
	// to standard error and answers a bare code on the wire.
	go acp.Stderr(logs, os.Stderr, "agent: ")

	// One reader for the whole session: the prompt loop and every question an
	// agent asks a person take their lines from it, and never at the same
	// time. Two scanners on one descriptor would each buffer whatever they
	// read, so a line meant for one would sit unread inside the other.
	in := bufio.NewScanner(os.Stdin)
	tty := askable(promptFile, os.Stdin, os.Stderr)
	if next == nil {
		next = lines(in)
	}

	client := &acp.Client{
		Info: acp.Implementation{Name: self, Title: self, Version: sh.ReportedVersion()},
		// The point of the exercise: the agent's file access is ours to
		// gate, and only if we offer to do it for them.
		Files: true,
		// And the sharper half of it. An agent not told it can ask us to run
		// something runs it itself, and there is no argv for any gate to see.
		Terminals: true,
		// See bound, above: one boundary for the prompt and the agent alike.
		Boundary: bound,
		Update:   func(n acp.SessionNotification) { renderUpdate(self, n) },
		// The person is at this end of the connection, and this is the one
		// reader they answer on — the prompt loop's own, shared rather than
		// duplicated. See answerer for why that is safe.
		Answer: answerer(self, allow, tty, in),
		Elicit: form(self, tty, in),
		// Nil where this process has no terminal, which is also what withholds
		// the capability: an agent is told we can run a terminal login only
		// where we can.
		Relaunch: terminalAuth(self, argv, os.Stdin, os.Stdout),
		// A command line the agent sends is run by this shell rather than
		// exec'd as a filename, which is what makes the gate above reach the
		// commands *inside* it. See interpreter.
		Interpret: Interpreter(sh),
	}
	client.Connect(fromAgent, toAgent)
	go func() { _ = client.Serve(ctx) }()

	// The conversation runs beside a watch for the signals that end it
	// early, because the agent is in a group of its own now and a ^C at the
	// terminal no longer reaches it: the shell has to end it, and it cannot
	// do that from inside a read of standard input that will not return.
	//
	// Through the book, because a command the agent asks for may start with
	// one of these ignored, and the window that arranges that takes every
	// subscription the process has for it. See internal/sigbook.
	sigs := make(chan os.Signal, 1)
	sigbook.Notify(sigs, endSignals...)
	defer sigbook.Stop(sigs)
	talked := make(chan int, 1)
	go func() { talked <- talk(self, dash, ctx, client, authMethod, next) }()

	var status int
	select {
	case status = <-talked:
		endAgent(agent, toAgent, cancel, agentGrace)
	case sig := <-sigs:
		status = signalStatus(sig)
		endAgent(agent, toAgent, cancel, 0)
	}
	return status
}

// How long an agent is given to leave by itself once its input has closed,
// and then how long it is given to answer a SIGTERM before its group is
// killed. Variables so a test can shorten them.
var (
	agentGrace     = 2 * time.Second
	agentKillDelay = 2 * time.Second
)

// endAgent closes the agent's input and makes sure it is gone, in bounded
// time, along with everything it started.
//
// End of input is the protocol's own way to say the session is over, and an
// agent that honors it is waited for. One that does not — the npx launch of
// claude-code-acp is one, measured in #6935 holding the shell for as long as
// anyone cared to wait — is sent SIGTERM as a group after grace, which is what
// canceling the context does through agent.Cancel; WaitDelay then bounds the
// wait for that, and the group is killed whatever happened, since a leader
// that left can still have left a grandchild behind.
func endAgent(agent *exec.Cmd, toAgent io.Closer, cancel context.CancelFunc, grace time.Duration) {
	_ = toAgent.Close()
	stop := time.AfterFunc(grace, cancel)
	_ = agent.Wait()
	stop.Stop()
	killGroup(agent)
}

// Interpreter runs one command line on a shell built like this one.
//
// An alias of the shared one rather than a second copy: the ACP client and
// the MCP server both wire it, and the KeepProcess line inside it is exactly
// the kind of rule this tree has watched drift between two copies. See
// internal/termhost.
var Interpreter = termhost.Interpreter

// runID is what this run of the shell is called in the record.
//
// A caller that named one is left alone, which is the same courtesy driver
// extends; otherwise one is minted here, by the same generator, so that an
// audit stream from `-acp-connect` joins on the same field as one from a
// script.
func runID(sh driver.Shell) string {
	if sh.Session != "" {
		return sh.Session
	}
	return event.NewID(time.Now())
}

// sayf writes one line of diagnostic to a caller's stream.
//
// One place, so the ignored error is ignored once and on purpose: there is
// nothing useful to do about a failed write to the stream a diagnostic would
// be reported on. driver.errf and interp's own errf exist for the same reason.
// The writes that go straight to os.Stderr in this file need no such wrapper —
// this one exists because the two functions below take the stream, so that
// what a person is told about an agent that will not open a session is
// something a test can read.
// sayf writes one of this shell's own lines, named by the shell.
//
// The name is a separate argument rather than part of the format so that the
// format stays a constant the vet printf check can read. Folding it in with
// concatenation is what broke that, and a printf check that has been switched
// off by accident is worth more than the line it saved.
func sayf(w io.Writer, self, format string, args ...any) {
	_, _ = io.WriteString(w, self+": ")
	_, _ = fmt.Fprintf(w, format, args...)
}

// listAuth writes out what the agent said it would accept, marking the method
// already tried and suggesting one that has not been.
//
// The kind is named beside the id, because it decides what a person has to do:
// an agent method opens something of the agent's own and a terminal method
// hands them a login here. Naming the flag is the other half — a list of ids
// with no way to use one is a diagnostic that stops short.
//
// tried is what `-acp-auth` named, or empty where nothing was. It matters
// because the same list means two different things: with nothing tried it is a
// menu, and after a method was settled it is what is *left*. Suggesting the
// first id in both cases hands somebody back the method they just used and
// reads as a loop with no way out of it — which is what this printed against
// Gemini CLI before the release bar in #493 was measured rather than asserted.
func listAuth(self, dash string, w io.Writer, methods []acp.AuthMethod, tried string) {
	if len(methods) == 0 {
		sayf(w, self, "  it advertised no authentication methods\n")
		return
	}
	for _, m := range methods {
		mark := ""
		if m.ID == tried {
			mark = "   <- the one " + dash + "acp-auth named"
		}
		sayf(w, self, "  %s [%s] (%s): %s%s\n", m.ID, m.Kind(), m.Name, m.Description, mark)
	}
	if next, ok := otherThan(methods, tried); ok {
		sayf(w, self, "choose one with %sacp-auth %s\n", dash, next)
	}
}

// otherThan is the first advertised method that is not the one already tried,
// and whether there is one. A single method that has already been settled
// leaves nothing to suggest, and suggesting it anyway would be the loop above.
func otherThan(methods []acp.AuthMethod, tried string) (string, bool) {
	for _, m := range methods {
		if m.ID != tried {
			return m.ID, true
		}
	}
	return "", false
}

// refusedASession says why a session could not be opened, which is the whole
// of what the amended closing criterion in docs/design/acp.md asks of an agent
// this shell cannot drive: it is driven, and what stopped it is said exactly.
//
// The two cases are not one message with a variable in it, because they are
// not one situation. With no method named, authentication has not been
// attempted and the list is a menu. With one named and *accepted* — which is
// what Gemini CLI does with `gemini-api-key`, answering `{}` and then refusing
// `session/new` anyway — telling somebody they "need authenticating first" is
// false: they authenticated, and what is missing is the credential behind the
// method rather than the choice of method. That distinction is the difference
// between a person knowing to go and get an API key and a person retrying the
// same flag.
func refusedASession(self, dash string, w io.Writer, name, tried string, methods []acp.AuthMethod, err error) {
	if tried == "" {
		sayf(w, self+": %s needs authenticating first: %v\n", name, err)
		listAuth(self, dash, w, methods, "")
		return
	}
	sayf(w, self, "%s accepted %sacp-auth %s and still refuses a session: %v\n",
		name, dash, tried, err)
	sayf(w, self, "the method was settled, so what is missing is the credential behind it\n")
	sayf(w, self, "rather than the choice of method — supply it outside this shell.\n")
	listAuth(self, dash, w, methods, tried)
}

func fail1(self, format string, args ...any) int {
	fmt.Fprintf(os.Stderr, self+": acp: "+format+"\n", args...)
	return serveFailure
}

// terminalAuth reproduces the agent's own invocation for a terminal login.
//
// Nil when in and out are not both a terminal, and that is the whole of the
// capability decision: the schema says a client should claim terminal
// authentication only where it can reproduce the agent's invocation
// interactively, and a shell reading its prompts from a pipe cannot. Claiming
// it anyway would have the agent offer a person a login that draws nothing.
//
// Both streams are checked rather than one. A login TUI reads keystrokes *and*
// draws, and a `sh -acp-connect … < script` has a terminal on exactly one of
// the two.
func terminalAuth(
	self string,
	argv []string,
	in, out *os.File,
) func(context.Context, []string, map[string]string) error {
	if !repl.IsTerminal(in) || !repl.IsTerminal(out) {
		return nil
	}
	return func(ctx context.Context, args []string, env map[string]string) error {
		login := loginCommand(ctx, argv, args, env)
		// The person's own terminal, which is the point: a login TUI wants
		// keystrokes and this is the process holding them.
		login.Stdin, login.Stdout, login.Stderr = in, out, os.Stderr
		fmt.Fprintf(os.Stderr, self+": starting %s to log in\n", strings.Join(login.Args, " "))
		// A zero exit status signals success and any other termination signals
		// failure, which is exactly what a non-nil error from Run is.
		return login.Run()
	}
}

// loginCommand is the second invocation a terminal method asks for: the same
// program with the same arguments, plus the method's, and its environment over
// the top.
//
// A second process rather than something done to the running agent — the one
// on the wire keeps its stdio, which is the protocol — and the agent's own
// arguments are kept, because the method's are described as additional to the
// configured invocation rather than as a replacement for it.
func loginCommand(ctx context.Context, argv, args []string, env map[string]string) *exec.Cmd {
	line := append(append([]string{}, argv[1:]...), args...)
	login := exec.CommandContext(ctx, argv[0], line...)
	// Appended after the inherited environment, because os/exec keeps the last
	// of a repeated name — which is what "these values override same-named
	// variables in the base launch configuration" asks for.
	login.Env = os.Environ()
	for k, v := range env {
		login.Env = append(login.Env, k+"="+v)
	}
	return login
}

// askable reports whether a person can be asked a question on in and shown
// it on out: a terminal on both.
//
// A prompt read from standard input has used it up — a pipe has ended, and a
// person at a terminal has ended their input — so nobody is left there to
// answer, and it counts as no terminal. The ladder in answerer then falls to
// its last rung: -acp-allow, or a denial, because nobody to ask is a denial.
// It also withholds the form capability, so an agent is not told it can
// collect one. A prompt from a file leaves standard input alone, and a person
// at a terminal is asked exactly as before.
func askable(promptFile string, in, out *os.File) bool {
	return promptFile != "-" && repl.IsTerminal(in) && repl.IsTerminal(out)
}

// readPrompt reads the whole of one prompt: the file `-acp-prompt` named, or
// standard input when it named `-`.
//
// Whole, newlines and all, which is the point (#6937). The default reads a
// prompt per line because that is right for a person typing at a terminal,
// and it turns a heredoc of numbered instructions into a turn per line, each
// one missing the rest. Trailing newlines are dropped, as the line reader drops
// the one it ends on; everything inside is sent as written. A prompt with
// nothing in it is refused, because a turn spent on an empty prompt is never
// what a script meant.
//
// A file is read through the gate, as a script operand is: whatever is in it
// is handed to the agent, so a policy that hides a file from the agent must
// hide it from the prompt too, or `-deny f -acp-prompt f` would send the agent
// exactly what it was refused. Standard input is a descriptor this process was
// handed and is not a path anybody aimed, so it is read as it is.
func readPrompt(ctx context.Context, bound boundary.Boundary, name string, stdin io.Reader) (string, error) {
	var (
		b   []byte
		err error
	)
	if name == "-" {
		b, err = io.ReadAll(stdin)
	} else {
		b, err = bound.ReadFile(ctx, name)
	}
	if errors.Is(err, boundary.ErrRefused) {
		// The gate's refusal names no path, and an open's error does.
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if err != nil {
		return "", err
	}
	text := strings.TrimRight(string(b), "\r\n")
	if strings.TrimSpace(text) == "" {
		where := name
		if name == "-" {
			where = "standard input"
		}
		return "", fmt.Errorf("%s holds no prompt", where)
	}
	return text, nil
}

// A prompt source: the next prompt and true, or false once there are no more.
// An error is a read that failed rather than input that ended.
type prompts func() (string, bool, error)

// lines is the default source: one prompt per line, until the input ends.
func lines(in *bufio.Scanner) prompts {
	return func() (string, bool, error) {
		if in.Scan() {
			return in.Text(), true, nil
		}
		return "", false, in.Err()
	}
}

// whole is `-acp-prompt`: the one prompt, and then nothing.
func whole(text string) prompts {
	sent := false
	return func() (string, bool, error) {
		if sent {
			return "", false, nil
		}
		sent = true
		return text, true, nil
	}
}

// talk does the handshake, authenticates if asked to, and then relays prompts
// until there are none left.
func talk(self, dash string, ctx context.Context, client *acp.Client, authMethod string, next prompts) int {
	info, err := client.Initialize(ctx)
	if err != nil {
		return fail1(self, "initialize: %v", err)
	}
	name := "the agent"
	if info.AgentInfo != nil {
		name = info.AgentInfo.Name + " " + info.AgentInfo.Version
	}
	fmt.Fprintf(os.Stderr, self+": connected to %s, protocol %d\n", name, info.ProtocolVersion)

	if authMethod != "" {
		if authErr := client.Authenticate(ctx, authMethod); authErr != nil {
			fmt.Fprintf(os.Stderr, self+": %s did not authenticate: %v\n", name, authErr)
			listAuth(self, dash, os.Stderr, info.AuthMethods, authMethod)
			return serveFailure
		}
	}

	wd, err := os.Getwd()
	if err != nil {
		return fail1(self, "where are we: %v", err)
	}
	session, err := client.NewSession(ctx, wd)
	if err != nil {
		if acp.AuthRequired(err) {
			// Not a failure of ours, and the commonest first answer there
			// is: two of the three published agents refuse a session until
			// they have been authenticated. Naming the methods it offers is
			// the useful half, since which one applies decides what a person
			// has to do about it — and whether one was already accepted
			// decides what they have to do *next*.
			refusedASession(self, dash, os.Stderr, name, authMethod, info.AuthMethods, err)
			return serveFailure
		}
		return fail1(self, "session/new: %v", err)
	}

	for {
		text, ok, err := next()
		if err != nil && !errors.Is(err, io.EOF) {
			return fail1(self, "reading a prompt: %v", err)
		}
		if !ok {
			return 0
		}
		askedBefore, saidBefore := client.Commands()
		stop, err := client.Prompt(ctx, session, text)
		if err != nil {
			return fail1(self, "session/prompt: %v", err)
		}
		if stop != acp.StopEndTurn {
			fmt.Fprintf(os.Stderr, self+": turn ended: %s\n", stop)
		}
		asked, said := client.Commands()
		fmt.Fprint(os.Stderr, commandCoverage(self, asked-askedBefore, said-saidBefore))
	}
}

// commandCoverage is what to tell a person about the half of this they did not
// get, and it is empty whenever they got all of it.
//
// The claim `-acp-connect` makes is that a shell's policy reaches a coding
// agent, and it does — for everything the agent *asks this shell for*. A
// command it runs in its own process is its own fork and its own exec, and no
// gate anywhere sees the argv. Nothing here can change that: an agent outside
// our boundary is outside it in exactly the way any allowed exec is once it
// has started.
//
// What can change is whether anyone is told, and the measurement says it must
// be. Against Claude Agent 0.75.1, `-deny write /**` did not stop
// `create a file … containing …`: the agent ran `echo … > path` in its own
// process, the file appeared, and `-trace-events` printed nothing at all. The
// same agent read a file by running `cat`. So the gap is not only "the
// commands it runs" — a command an agent runs itself is also how it reads and
// writes, which means a policy can cover *nothing* in a turn and look exactly
// like one that covered everything.
//
// A person who read "under the same policy" should not have to discover that
// from an absence in a trace.
//
// Both numbers are things this client saw, and neither is inferred from the
// other — there is no id joining an agent's tool call to a terminal it asked
// us for, and #719 already declined to invent one. So the counts are reported
// and the reader draws the conclusion. Silence where the agent asked for at
// least as many as it reported: there is nothing to warn about, and a notice
// that fires on a clean run is a notice people learn to skip.
func commandCoverage(self string, asked, announced int) string {
	if announced <= asked {
		return ""
	}
	if asked == 0 {
		return fmt.Sprintf(
			self+": the agent reported %d command(s) this turn and asked this shell to run none.\n"+
				self+": a command an agent runs in its own process passes no gate — nor do the\n"+
				self+": files that command reads and writes. The policy covered what it asked for.\n",
			announced,
		)
	}
	return fmt.Sprintf(
		self+": the agent reported %d command(s) this turn and asked this shell to run %d.\n"+
			self+": a command an agent runs in its own process passes no gate — nor do the\n"+
			self+": files that command reads and writes.\n", announced, asked,
	)
}

// fixedAnswer settles every permission request the same way.
//
// A placeholder for a person, and it is deliberately a bad one: allow-once for
// everything or reject-once for everything, chosen at the command line, with
// refusal the default. What it is not is a *silent* default — the question and
// the answer both go to standard error, so a session run this way still leaves
// the record that a person would have been shown.
func fixedAnswer(
	self string,
	allow bool,
) func(context.Context, acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	kind := acp.KindRejectOnce
	if allow {
		kind = acp.KindAllowOnce
	}
	return func(_ context.Context, req acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
		// By kind, out of the options this agent offered — never a constant.
		// The id is the agent's to choose and it is not ours to guess.
		out := acp.Select(req.Options, kind)
		fmt.Fprintf(os.Stderr, self+": agent asks: %s -> %s\n", callName(req.ToolCall), answered(out, kind))
		return out, nil
	}
}

// answered says what was sent, so the record on standard error is the answer
// the agent got rather than the answer that was intended. They differ exactly
// when the agent offered nothing of the kind asked for, and a session where
// every allow came back as a cancellation should say so where a person can
// see it.
func answered(out acp.PermissionOutcome, kind string) string {
	if out.Outcome != acp.OutcomeSelected {
		return out.Outcome + " (no " + kind + " option was offered)"
	}
	return out.OptionID
}

func callName(c acp.ToolCall) string {
	if c.Title != "" {
		return c.Title
	}
	return c.ToolCallID
}

// renderUpdate puts what the agent said where a person can read it.
//
// Content goes to standard output because it is the answer; everything else
// goes to standard error because it is about the answer. A kind this shell
// does not know is *shown* rather than dropped, which is the same rule the
// audit schema states for a name a consumer has not seen: the useful default
// is to record it and carry on.
func renderUpdate(self string, n acp.SessionNotification) {
	raw, ok := n.Update.(json.RawMessage)
	if !ok {
		return
	}
	var u struct {
		SessionUpdate string           `json:"sessionUpdate"`
		Content       acp.ContentBlock `json:"content"`
		Title         string           `json:"title"`
		Status        string           `json:"status"`
		ToolCallID    string           `json:"toolCallId"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return
	}
	switch u.SessionUpdate {
	case acp.UpdateAgentMessageChunk:
		// Nothing useful to do about a failed write to the stream we would
		// report it on.
		_, _ = fmt.Fprint(os.Stdout, u.Content.Text)
	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		name := u.Title
		if name == "" {
			name = u.ToolCallID
		}
		fmt.Fprintf(os.Stderr, self+": agent %s: %s\n", u.Status, name)
	default:
		fmt.Fprintf(os.Stderr, self+": agent %s\n", u.SessionUpdate)
	}
}

// answerer decides who settles the agent's permission requests.
//
// Three arrangements, in the order they are preferred, and the last is the one
// that has to be the default: nobody to ask is a denial.
//
//  1. -acp-allow answers allow-once to everything without asking. The question
//     and the answer still go to standard error, so a run made this way leaves
//     the record a person would have been shown.
//  2. A terminal: the person is asked, and their answer is one of the options
//     the agent offered.
//  3. Neither: reject-once to everything.
//
// The reader is the prompt loop's own scanner, shared rather than duplicated,
// and that is safe by the shape of a turn rather than by luck: talk reads a
// line, hands it to session/prompt, and blocks there until the turn ends. A
// permission request only arrives *during* a turn, so the scanner is idle
// exactly when a question needs it. Two readers on one descriptor would race
// for bytes and lose lines to whichever won.
//
// It is a line read rather than repl's line editor, which is worth saying
// because this shell has one. What repl exports is Shell.Run — a whole prompt
// loop that owns the terminal, the history and the shell it drives — and there
// is no single-line entry point to borrow. Taking the terminal into raw mode
// for a one-word answer, in the middle of a turn whose output is still
// arriving on the same screen, would be the worse answer rather than the
// better one.
func answerer(
	self string,
	allow, tty bool,
	in *bufio.Scanner,
) func(context.Context, acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	if allow || !tty {
		return fixedAnswer(self, allow)
	}
	return func(_ context.Context, req acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
		fmt.Fprintf(os.Stderr, "\nsh: the agent asks to: %s\n", callName(req.ToolCall))
		for _, o := range req.Options {
			fmt.Fprintf(os.Stderr, self+":   %s  %s\n", letter(o.Kind), o.Name)
		}
		fmt.Fprint(os.Stderr, self+": your answer, or nothing to refuse: ")
		if !in.Scan() {
			// The input ended with the question outstanding, which is not an
			// answer. Everything that is not an explicit allow is a denial.
			fmt.Fprintln(os.Stderr, "\nsh: no answer — refused")
			return refusal(req.Options), nil
		}
		id, ok := chosen(strings.TrimSpace(in.Text()), req.Options)
		if !ok {
			fmt.Fprintln(os.Stderr, self+": not one of the options — refused")
			return refusal(req.Options), nil
		}
		return acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: id}, nil
	}
}

// letter is what a person types for an option, derived from its *kind* rather
// than from its id.
//
// The ids in a request are the agent's, not ours: this shell's own agent side
// spells them allow-once and reject-always, and another agent may spell them
// anything at all. The kind is the protocol's own vocabulary and is the same
// four values for everyone, so keying on it is what makes one keystroke mean
// the same thing whichever agent asked.
func letter(kind string) string {
	switch kind {
	case acp.KindAllowOnce:
		return "a"
	case acp.KindAllowAlways:
		return "A"
	case acp.KindRejectOnce:
		return "r"
	case acp.KindRejectAlway:
		return "R"
	}
	return "?"
}

// chosen turns what a person typed into one of the options that were offered.
//
// A letter, or the option id itself for anybody who prefers to type it. An
// answer that matches neither is not an answer, and the caller refuses.
//
// Nothing is typed is checked first and once, rather than beside the letter
// comparison where it would be dead — no kind maps to the empty string, so
// only the *id* comparison can be reached by an empty answer. It can be: an
// agent that offered an option with an empty id would have it chosen by
// somebody who pressed return, which is the "an option id we never offered"
// rule failing from the other end.
func chosen(typed string, options []acp.PermissionOption) (string, bool) {
	if typed == "" {
		return "", false
	}
	for _, o := range options {
		if typed == o.OptionID || typed == letter(o.Kind) {
			return o.OptionID, true
		}
	}
	return "", false
}

// refusal is what this client sends when nobody said yes.
//
// reject-once rather than reject-always: a refusal that was not chosen must not
// be remembered as though it had been.
func refusal(options []acp.PermissionOption) acp.PermissionOutcome {
	return acp.Select(options, acp.KindRejectOnce)
}

// form puts an elicitation to the person, one line per field.
//
// Nil where there is no terminal, and that nil is what withholds the
// capability: an agent is told this client can collect a form only where it
// can. The same rule the terminal login and the file methods are held to.
func form(
	self string,
	tty bool,
	in *bufio.Scanner,
) func(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	if !tty {
		return nil
	}
	return func(_ context.Context, req acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
		fmt.Fprintf(os.Stderr, "\nsh: the agent asks: %s\n", req.Message)
		content := map[string]any{}
		if req.RequestedSchema == nil {
			return acp.CreateElicitationResponse{Action: acp.ElicitAccept}, nil
		}
		for name, p := range req.RequestedSchema.Properties {
			value, ok := field(self, in, name, p)
			if !ok {
				// A field the person would not or could not fill in. Whether
				// that ends the form depends on whether the agent said it had
				// to be there.
				if required(req.RequestedSchema, name) {
					fmt.Fprintln(os.Stderr, self+": declined")
					return acp.CreateElicitationResponse{Action: acp.ElicitDecline}, nil
				}
				continue
			}
			content[name] = value
		}
		return acp.CreateElicitationResponse{Action: acp.ElicitAccept, Content: content}, nil
	}
}

// required reports whether the agent said a field has to be there.
func required(schema *acp.ElicitationSchema, name string) bool {
	return slices.Contains(schema.Required, name)
}

// field asks for one value and reads it back as the type the schema declared.
//
// A value that will not read as its type is asked for again rather than
// refused: a mistyped number is a slip and not a decision, and turning it into
// a decline would answer the agent something the person did not mean. An empty
// line, or the end of input, is the decision — and it is the only one that
// leaves the field unset.
func field(self string, in *bufio.Scanner, name string, p acp.ElicitationProperty) (any, bool) {
	label := name
	if p.Title != "" {
		label = p.Title
	}
	for {
		fmt.Fprintf(os.Stderr, self+":   %s%s: ", label, hint(p))
		if !in.Scan() {
			fmt.Fprintln(os.Stderr)
			return nil, false
		}
		typed := strings.TrimSpace(in.Text())
		if typed == "" {
			return nil, false
		}
		value, err := coerce(typed, p)
		if err == nil {
			return value, true
		}
		fmt.Fprintf(os.Stderr, self+":   %v\n", err)
	}
}

// hint says what a field will take, where that is not obvious from its name.
func hint(p acp.ElicitationProperty) string {
	if len(p.Enum) > 0 {
		return " (" + strings.Join(p.Enum, "/") + ")"
	}
	switch p.Type {
	case acp.PropertyBoolean:
		return " (yes/no)"
	case acp.PropertyInteger, acp.PropertyNumber:
		return " (a number)"
	}
	return ""
}

// coerce reads a typed line as the property's declared type.
//
// The multi-select case — an array property — is deliberately absent: a
// terminal line is a poor multi-select, and this client does not claim to
// serve one.
func coerce(typed string, p acp.ElicitationProperty) (any, error) {
	if len(p.Enum) > 0 {
		if !slices.Contains(p.Enum, typed) {
			return nil, fmt.Errorf("one of %s", strings.Join(p.Enum, ", "))
		}
		return typed, nil
	}
	switch p.Type {
	case acp.PropertyBoolean:
		switch strings.ToLower(typed) {
		case "y", "yes", "true", "1":
			return true, nil
		case "n", "no", "false", "0":
			return false, nil
		}
		return nil, errors.New("yes or no")
	case acp.PropertyInteger:
		n, err := strconv.Atoi(typed)
		if err != nil {
			return nil, errors.New("a whole number")
		}
		return n, nil
	case acp.PropertyNumber:
		f, err := strconv.ParseFloat(typed, 64)
		if err != nil {
			return nil, errors.New("a number")
		}
		return f, nil
	}
	// Anything else is taken as written, which is what a string is and what an
	// unknown type is best treated as: a client that refused a type it had not
	// seen would fail on a schema that grows.
	return typed, nil
}

// ConnectAs builds driver.Shell.ConnectACP for a binary that announces itself
// by the given name.
//
// The name is a parameter for the reason ServeAs's is, and this direction had
// the same defect twice over: the client announced a hardcoded "sh" to the
// agent it was driving, and all twenty-eight of its diagnostics said `sh:`
// whichever binary printed them. A zsh that says `sh:` when it refuses
// something is a shell misnaming itself, which every other diagnostic in this
// front end takes care not to do.
//
// dash is how this binary spells these flags — "-" for the multi-call sh and
// "--" for a dialect binary, which cannot take the short form because real
// bash reads `-acp` as the `-a -c -p` bundle. It is threaded rather than
// assumed because four of the diagnostics *name a flag back to the reader*,
// and telling somebody running zsh to type `-acp-auth` is telling them to
// type something that shell will refuse.
func ConnectAs(self, dash string) func(driver.Shell, bool, string, string, []string) int {
	return func(sh driver.Shell, allow bool, authMethod, prompt string, argv []string) int {
		return connectACP(self, dash, sh, allow, authMethod, prompt, argv)
	}
}
