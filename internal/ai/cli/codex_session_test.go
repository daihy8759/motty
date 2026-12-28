package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
)

// TestCodexAppServerHelper is the fake app-server process the session tests
// talk to. It is a normal test binary re-executed with a flag that makes this
// function serve JSON-RPC instead of running tests.
func TestCodexAppServerHelper(t *testing.T) {
	if os.Getenv("MOTTY_TEST_APP_SERVER") != "1" {
		return
	}
	serveFakeCodex()
	os.Exit(0)
}

func TestCodexFallbackHelper(t *testing.T) {
	if os.Getenv("MOTTY_TEST_CODEX_FALLBACK") != "1" {
		return
	}
	serveCodexFallback()
	os.Exit(0)
}

func afterDashes(args []string) []string {
	for index, arg := range args {
		if arg == "--" {
			return args[index+1:]
		}
	}
	if len(args) > 0 {
		return args[1:]
	}
	return args
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func serveCodexFallback() {
	args := afterDashes(os.Args)
	switch {
	case len(args) == 1 && args[0] == "--version":
		fmt.Println("codex-cli 0.174.0")
	case len(args) >= 2 && args[0] == "exec" && args[1] == "--help":
		fmt.Println("--ephemeral --json --sandbox")
	case len(args) >= 1 && args[0] == "features":
		fmt.Println("shell_tool stable false\njs_repl removed false\nhooks stable false")
	case len(args) >= 1 && args[0] == "mcp":
		fmt.Println("[]")
	case containsArg(args, "app-server"):
		server := &fakeCodex{out: bufio.NewWriter(os.Stdout)}
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			var frame struct {
				ID     *int   `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(scanner.Bytes(), &frame) != nil || frame.ID == nil {
				continue
			}
			switch frame.Method {
			case "initialize":
				server.reply(*frame.ID, map[string]any{})
			default:
				server.fail(*frame.ID, -32601, "method not found")
			}
		}
	default:
		if path := os.Getenv("MOTTY_TEST_CODEX_ARGV"); path != "" {
			if raw, err := json.Marshal(os.Args); err == nil {
				_ = os.WriteFile(path, raw, 0o600)
			}
		}
		fmt.Println(`{"item":{"type":"agent_message","text":"fallback"},"type":"item.completed"}`)
		fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":3,"output_tokens":2}}`)
	}
}

type fakeCodex struct {
	mu          sync.Mutex
	out         *bufio.Writer
	turn        int
	failedStart bool
}

func (f *fakeCodex) send(value any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, err := json.Marshal(value)
	if err != nil {
		return
	}
	_, _ = f.out.Write(append(raw, '\n'))
	_ = f.out.Flush()
}

func (f *fakeCodex) notify(method string, params any) {
	f.send(map[string]any{"method": method, "params": params})
}

func (f *fakeCodex) reply(id int, result any) {
	f.send(map[string]any{"id": id, "result": result})
}

func (f *fakeCodex) fail(id int, code int, message string) {
	f.send(map[string]any{"id": id, "error": map[string]any{"code": code, "message": message}})
}

func recordLine(path, line string) {
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = file.WriteString(line + "\n")
	_ = file.Close()
}

func writeFile(path, value string) {
	if path != "" {
		_ = os.WriteFile(path, []byte(value), 0o600)
	}
}

func serveFakeCodex() {
	args := os.Args
	for index, arg := range args {
		if arg == "--" {
			args = args[index+1:]
			break
		}
	}
	if len(args) >= 2 && args[0] == "mcp" && args[1] == "list" {
		foreign := os.Getenv("MOTTY_TEST_FOREIGN")
		if foreign == "" {
			foreign = "[]"
		}
		fmt.Println(foreign)
		return
	}

	dir := os.Getenv("MOTTY_TEST_DIR")
	recordLine(filepath.Join(dir, "starts.log"), "x")
	if raw, err := json.Marshal(args); err == nil {
		writeFile(filepath.Join(dir, "argv.json"), string(raw))
	}
	writeFile(filepath.Join(dir, "token"), os.Getenv("MOTTY_CLI_TOKEN"))

	mode := os.Getenv("MOTTY_TEST_MODE")
	server := &fakeCodex{out: bufio.NewWriter(os.Stdout)}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	for scanner.Scan() {
		var frame struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &frame) != nil || frame.Method == "" {
			continue
		}
		recordLine(filepath.Join(dir, "frames.log"), frame.Method)
		if frame.ID == nil {
			continue
		}
		switch frame.Method {
		case "initialize":
			server.reply(*frame.ID, map[string]any{})
		case "thread/start":
			recordLine(filepath.Join(dir, "thread-starts.jsonl"), string(frame.Params))
			switch mode {
			case "unsupported":
				server.fail(*frame.ID, -32601, "method not found")
			case "crash":
				os.Exit(3)
			default:
				server.reply(*frame.ID, map[string]any{"thread": map[string]any{"id": "thread-1"}})
				status := "ready"
				if mode == "mcp-fail" {
					status = "failed"
				}
				server.notify("mcpServer/startupStatus/updated", map[string]any{"name": "motty", "status": status})
			}
		case "turn/start":
			recordLine(filepath.Join(dir, "turn-starts.jsonl"), string(frame.Params))
			if mode == "turn-start-fail-once" && !server.failedStart {
				server.failedStart = true
				server.fail(*frame.ID, -32603, "temporary failure")
				continue
			}
			server.turn++
			turnID := fmt.Sprintf("turn-%d", server.turn)
			server.reply(*frame.ID, map[string]any{"turn": map[string]any{"id": turnID}})
			switch mode {
			case "errored":
				server.notify("turn/completed", map[string]any{"turn": map[string]any{
					"id": turnID, "status": "errored", "error": map[string]any{"message": "boom"},
				}})
			case "completed-only":
				server.notify("item/completed", map[string]any{"turnId": turnID, "item": map[string]any{
					"type": "agentMessage", "text": "Whole",
				}})
				server.notify("turn/completed", map[string]any{"turn": map[string]any{"id": turnID, "status": "completed"}})
			case "crash-after-delta":
				server.notify("item/agentMessage/delta", map[string]any{"delta": "partial"})
				time.Sleep(50 * time.Millisecond)
				os.Exit(4)
			case "server-interrupt":
				server.notify("turn/completed", map[string]any{"turn": map[string]any{"id": turnID, "status": "interrupted"}})
			case "interrupt":
				server.notify("item/agentMessage/delta", map[string]any{"delta": "partial"})
			case "null-window":
				// Codex knows no window for the model it ran.
				server.notify("thread/tokenUsage/updated", map[string]any{"tokenUsage": map[string]any{
					"last":               map[string]any{"inputTokens": 10, "cachedInputTokens": 6, "outputTokens": 5},
					"modelContextWindow": nil,
				}})
				server.notify("turn/completed", map[string]any{"turn": map[string]any{"id": turnID, "status": "completed"}})
			default:
				server.notify("item/reasoning/textDelta", map[string]any{"delta": "think"})
				server.notify("item/agentMessage/delta", map[string]any{"delta": "Hel"})
				server.notify("item/agentMessage/delta", map[string]any{"delta": "lo"})
				server.notify("thread/tokenUsage/updated", map[string]any{"tokenUsage": map[string]any{
					"last":               map[string]any{"inputTokens": 10, "cachedInputTokens": 6, "outputTokens": 5},
					"modelContextWindow": 272000,
				}})
				server.notify("item/completed", map[string]any{"turnId": turnID, "item": map[string]any{
					"type": "agentMessage", "text": "Hello",
				}})
				server.notify("turn/completed", map[string]any{"turn": map[string]any{"id": turnID, "status": "completed"}})
			}
		case "turn/interrupt":
			recordLine(filepath.Join(dir, "interrupts.log"), string(frame.Params))
			server.reply(*frame.ID, map[string]any{})
			server.notify("turn/completed", map[string]any{"turn": map[string]any{"id": "turn-1", "status": "interrupted"}})
		default:
			server.fail(*frame.ID, -32601, "method not found")
		}
	}
}

func fakeCodexCommand(t *testing.T, extraEnv ...string) command {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	env := []string{
		"MOTTY_TEST_APP_SERVER=1",
		"MOTTY_TEST_DIR=" + dir,
	}
	env = append(env, extraEnv...)
	return command{
		program: exe,
		args:    []string{"-test.run=^TestCodexAppServerHelper$", "--"},
		env:     env,
		dir:     dir,
	}
}

func codexTestRequest(session string) llm.Request {
	return llm.Request{
		Model:     "default",
		SessionID: session,
		System:    "You are a test assistant.",
		Messages:  []llm.Message{{Role: llm.RoleUser, Text: "hi"}},
		Tools:     []llm.ToolSpec{{Name: "list_sessions", Schema: []byte(`{"type":"object"}`)}},
	}
}

func runTestCodex(t *testing.T, ctx context.Context, spec command, req llm.Request, emit func(llm.Event)) error {
	t.Helper()
	return runCodexSession(ctx, store.KindCodexCLI, spec, req, func(context.Context, llm.ToolCall) gate.Result {
		return gate.Result{Text: `{"sessions":[]}`}
	}, emit)
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestCodexSessionStreamsDeltasAndCompletesBeforeExit(t *testing.T) {
	spec := fakeCodexCommand(t)
	defer Release("unit-stream")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var mu sync.Mutex
	var events []llm.Event
	start := time.Now()
	err := runTestCodex(t, ctx, spec, codexTestRequest("unit-stream"), func(event llm.Event) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("turn waited for process exit: %s", elapsed)
	}
	mu.Lock()
	defer mu.Unlock()
	var text, reasoning strings.Builder
	var done *llm.Event
	for index := range events {
		event := events[index]
		switch event.Kind {
		case llm.EventText:
			text.WriteString(event.Text)
		case llm.EventReasoning:
			reasoning.WriteString(event.Text)
		case llm.EventDone:
			done = &event
		case llm.EventError:
			t.Fatalf("unexpected error event: %v", event.Err)
		}
	}
	if text.String() != "Hello" {
		t.Fatalf("streamed text = %q", text.String())
	}
	if reasoning.String() != "think" {
		t.Fatalf("streamed reasoning = %q", reasoning.String())
	}
	if done == nil {
		t.Fatal("no EventDone")
	}
	if done.Usage.InputTokens != 10 || done.Usage.OutputTokens != 5 || done.Usage.CacheReadTokens != 6 {
		t.Fatalf("usage = %+v", done.Usage)
	}
	if done.Usage.ContextWindow != 272_000 {
		t.Fatalf("context window = %d, want the one Codex reported", done.Usage.ContextWindow)
	}
}

func TestCodexSessionReportsNoWindowWhenCodexKnowsNone(t *testing.T) {
	spec := fakeCodexCommand(t, "MOTTY_TEST_MODE=null-window")
	defer Release("unit-null-window")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var done *llm.Event
	if err := runTestCodex(t, ctx, spec, codexTestRequest("unit-null-window"), func(event llm.Event) {
		if event.Kind == llm.EventDone {
			captured := event
			done = &captured
		}
	}); err != nil {
		t.Fatal(err)
	}
	if done == nil {
		t.Fatal("no EventDone")
	}
	if done.Usage.InputTokens != 10 || done.Usage.ContextWindow != 0 {
		t.Fatalf("usage = %+v", done.Usage)
	}
}

func TestCodexSessionReusesThreadAndSendsOnlyNewTurn(t *testing.T) {
	spec := fakeCodexCommand(t)
	session := "unit-reuse"
	defer Release(session)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := codexTestRequest(session)
	req.Messages = []llm.Message{{Role: llm.RoleUser, Text: "first question"}}
	if err := runTestCodex(t, ctx, spec, req, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	req.Messages = []llm.Message{
		{Role: llm.RoleUser, Text: "first question"},
		{Role: llm.RoleAssistant, Text: "first answer"},
		{Role: llm.RoleUser, Text: "second question"},
	}
	if err := runTestCodex(t, ctx, spec, req, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	if starts := readLines(t, filepath.Join(spec.dir, "starts.log")); len(starts) != 1 {
		t.Fatalf("app-server starts = %d, want 1", len(starts))
	}
	turns := readLines(t, filepath.Join(spec.dir, "turn-starts.jsonl"))
	if len(turns) != 2 {
		t.Fatalf("turn starts = %d, want 2", len(turns))
	}
	if strings.Contains(turns[1], "first answer") || strings.Contains(turns[1], "first question") {
		t.Fatalf("reused thread replayed history: %s", turns[1])
	}
	if !strings.Contains(turns[1], "second question") {
		t.Fatalf("new turn input missing prompt: %s", turns[1])
	}
}

func TestCodexSessionRestartsWithWarmHistoryAndKeepsModelPerTurn(t *testing.T) {
	spec := fakeCodexCommand(t)
	session := "unit-restart"
	defer Release(session)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := codexTestRequest(session)
	req.Messages = []llm.Message{
		{Role: llm.RoleUser, Text: "first question"},
		{Role: llm.RoleAssistant, Text: "first answer"},
	}
	if err := runTestCodex(t, ctx, spec, req, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	req.System = "A different system prompt."
	req.Messages = append(req.Messages, llm.Message{Role: llm.RoleUser, Text: "second question"})
	if err := runTestCodex(t, ctx, spec, req, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	if starts := readLines(t, filepath.Join(spec.dir, "starts.log")); len(starts) != 2 {
		t.Fatalf("app-server starts = %d, want 2 after system change", len(starts))
	}
	threads := readLines(t, filepath.Join(spec.dir, "thread-starts.jsonl"))
	if len(threads) != 2 || !strings.Contains(threads[1], "A different system prompt.") {
		t.Fatalf("restarted thread did not receive the new system instructions: %v", threads)
	}
	turns := readLines(t, filepath.Join(spec.dir, "turn-starts.jsonl"))
	if !strings.Contains(turns[1], "following JSON is the conversation") ||
		!strings.Contains(turns[1], "first answer") ||
		!strings.Contains(turns[1], "second question") {
		t.Fatalf("restarted thread lost conversation history: %s", turns[1])
	}
	if strings.Contains(turns[1], "A different system prompt.") {
		t.Fatalf("restarted thread duplicated system instructions in the turn: %s", turns[1])
	}

	req.Model = "gpt-test"
	req.Messages = append(req.Messages,
		llm.Message{Role: llm.RoleAssistant, Text: "second answer"},
		llm.Message{Role: llm.RoleUser, Text: "third question"},
	)
	if err := runTestCodex(t, ctx, spec, req, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	if starts := readLines(t, filepath.Join(spec.dir, "starts.log")); len(starts) != 2 {
		t.Fatalf("model change restarted the thread: %d starts", len(starts))
	}
	turns = readLines(t, filepath.Join(spec.dir, "turn-starts.jsonl"))
	if !strings.Contains(turns[2], `"model":"gpt-test"`) {
		t.Fatalf("model not passed on turn/start: %s", turns[2])
	}
	if strings.Contains(turns[2], "second answer") || strings.Contains(turns[2], "second question") {
		t.Fatalf("reused thread replayed history after model change: %s", turns[2])
	}
	if !strings.Contains(turns[2], "third question") {
		t.Fatalf("new turn input missing prompt after model change: %s", turns[2])
	}
}

func TestCodexFreshRequestSendsSystemOnceAndEnforcesCombinedLimit(t *testing.T) {
	spec := fakeCodexCommand(t)
	session := "unit-system-once"
	defer Release(session)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := codexTestRequest(session)
	req.System = "SYSTEM-MARKER-ONLY-IN-DEVELOPER-INSTRUCTIONS"
	req.Messages = []llm.Message{{Role: llm.RoleUser, Text: "first question"}}
	if err := runTestCodex(t, ctx, spec, req, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}

	threads := readLines(t, filepath.Join(spec.dir, "thread-starts.jsonl"))
	turns := readLines(t, filepath.Join(spec.dir, "turn-starts.jsonl"))
	if len(threads) != 1 || len(turns) != 1 {
		t.Fatalf("thread starts = %d, turn starts = %d", len(threads), len(turns))
	}
	if occurrences := strings.Count(threads[0], req.System) + strings.Count(turns[0], req.System); occurrences != 1 {
		t.Fatalf("system instructions occur %d times across the fresh request: %s %s", occurrences, threads[0], turns[0])
	}
	if !strings.Contains(threads[0], req.System) {
		t.Fatalf("thread start lost system instructions: %s", threads[0])
	}

	// Each part stays below its own limit; together they exceed the size a
	// fresh request may send.
	limited := fakeCodexCommand(t)
	limitedSession := "unit-system-combined-limit"
	defer Release(limitedSession)
	limitedReq := codexTestRequest(limitedSession)
	limitedReq.System = strings.Repeat("s", 5<<19)
	limitedReq.Messages = []llm.Message{{Role: llm.RoleUser, Text: strings.Repeat("x", 1<<20)}}
	if err := runTestCodex(t, ctx, limited, limitedReq, func(llm.Event) {}); err == nil || err.Error() != "cli: input_limit" {
		t.Fatalf("combined fresh request error = %v", err)
	}
}

func TestCodexSessionIsolatesDifferentSessions(t *testing.T) {
	spec := fakeCodexCommand(t)
	defer Release("unit-isolation-a")
	defer Release("unit-isolation-b")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := runTestCodex(t, ctx, spec, codexTestRequest("unit-isolation-a"), func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	if err := runTestCodex(t, ctx, spec, codexTestRequest("unit-isolation-b"), func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	if starts := readLines(t, filepath.Join(spec.dir, "starts.log")); len(starts) != 2 {
		t.Fatalf("app-server starts = %d, want one per session", len(starts))
	}
}

func TestCodexSessionPassesEffortAndSecurityBoundaries(t *testing.T) {
	spec := fakeCodexCommand(t, `MOTTY_TEST_FOREIGN=[{"name":"foreign.server","transport":{"type":"stdio","command":"/bin/true"}}]`)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := codexTestRequest("unit-security")
	defer Release(req.SessionID)
	req.ReasoningEffort = "high"
	if err := runTestCodex(t, ctx, spec, req, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}

	threads := readLines(t, filepath.Join(spec.dir, "thread-starts.jsonl"))
	if len(threads) != 1 {
		t.Fatalf("thread starts = %d", len(threads))
	}
	var start struct {
		Cwd                   string         `json:"cwd"`
		Sandbox               string         `json:"sandbox"`
		ApprovalPolicy        string         `json:"approvalPolicy"`
		Ephemeral             bool           `json:"ephemeral"`
		DeveloperInstructions string         `json:"developerInstructions"`
		Config                map[string]any `json:"config"`
	}
	if err := json.Unmarshal([]byte(threads[0]), &start); err != nil {
		t.Fatal(err)
	}
	if start.Cwd == "" || start.Sandbox != "read-only" || start.ApprovalPolicy != "never" || !start.Ephemeral {
		t.Fatalf("unsafe thread start: %+v", start)
	}
	if start.DeveloperInstructions != req.System {
		t.Fatalf("system instructions not forwarded: %q", start.DeveloperInstructions)
	}
	if start.Config["model_reasoning_effort"] != "high" {
		t.Fatalf("thread effort = %v", start.Config["model_reasoning_effort"])
	}

	turns := readLines(t, filepath.Join(spec.dir, "turn-starts.jsonl"))
	if !strings.Contains(turns[0], `"effort":"high"`) {
		t.Fatalf("turn effort missing: %s", turns[0])
	}
	rawArgv, err := os.ReadFile(filepath.Join(spec.dir, "argv.json"))
	if err != nil {
		t.Fatal(err)
	}
	var argv []string
	if err := json.Unmarshal(rawArgv, &argv); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{
		`"foreign.server"={command="/bin/true",enabled=false}`,
		`"motty"={url=`,
		`enabled_tools=["list_sessions"]`,
		`bearer_token_env_var="MOTTY_CLI_TOKEN"`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("argv missing %q: %s", want, joined)
		}
	}
	token, err := os.ReadFile(filepath.Join(spec.dir, "token"))
	if err != nil || strings.TrimSpace(string(token)) == "" {
		t.Fatalf("token env missing: %v", err)
	}
	if strings.Contains(joined, strings.TrimSpace(string(token))) {
		t.Fatal("token leaked into argv")
	}
}

func TestCodexSessionInterruptsOnCancel(t *testing.T) {
	spec := fakeCodexCommand(t, "MOTTY_TEST_MODE=interrupt")
	defer Release("unit-cancel")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan struct{})
	var once sync.Once
	done := make(chan error, 1)
	go func() {
		done <- runTestCodex(t, ctx, spec, codexTestRequest("unit-cancel"), func(event llm.Event) {
			if event.Kind == llm.EventText && event.Text != "" {
				once.Do(func() { close(first) })
			}
		})
	}()
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("no delta before cancel")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not return")
	}
	if lines := readLines(t, filepath.Join(spec.dir, "interrupts.log")); len(lines) == 0 {
		t.Fatalf("turn/interrupt not sent; frames = %v", readLines(t, filepath.Join(spec.dir, "frames.log")))
	}
}

func TestCodexSessionUnsupportedAndCrashFallBack(t *testing.T) {
	for _, mode := range []string{"unsupported", "crash"} {
		t.Run(mode, func(t *testing.T) {
			spec := fakeCodexCommand(t, "MOTTY_TEST_MODE="+mode)
			defer Release("unit-" + mode)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := runTestCodex(t, ctx, spec, codexTestRequest("unit-"+mode), func(llm.Event) {})
			if !errors.Is(err, errCodexUnsupported) {
				t.Fatalf("err = %v, want errCodexUnsupported", err)
			}
		})
	}
}

func TestCodexSessionErroredTurnIsNotDone(t *testing.T) {
	spec := fakeCodexCommand(t, "MOTTY_TEST_MODE=errored")
	defer Release("unit-errored")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var mu sync.Mutex
	var sawDone bool
	err := runTestCodex(t, ctx, spec, codexTestRequest("unit-errored"), func(event llm.Event) {
		if event.Kind == llm.EventDone {
			mu.Lock()
			sawDone = true
			mu.Unlock()
		}
	})
	if err == nil || !strings.Contains(err.Error(), "provider_failed") {
		t.Fatalf("err = %v, want provider_failed", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if sawDone {
		t.Fatal("errored turn emitted EventDone")
	}
}

func TestCodexSessionServerInterruptReturnsError(t *testing.T) {
	spec := fakeCodexCommand(t, "MOTTY_TEST_MODE=server-interrupt")
	defer Release("unit-server-interrupt")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := runTestCodex(t, ctx, spec, codexTestRequest("unit-server-interrupt"), func(llm.Event) {})
	if err == nil || !strings.Contains(err.Error(), "provider_interrupted") {
		t.Fatalf("err = %v, want provider_interrupted", err)
	}
}

func TestCodexSessionFallsBackToCompletedItemText(t *testing.T) {
	spec := fakeCodexCommand(t, "MOTTY_TEST_MODE=completed-only")
	defer Release("unit-completed-only")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var text strings.Builder
	if err := runTestCodex(t, ctx, spec, codexTestRequest("unit-completed-only"), func(event llm.Event) {
		if event.Kind == llm.EventText {
			text.WriteString(event.Text)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if text.String() != "Whole" {
		t.Fatalf("text = %q, want Whole", text.String())
	}
}

func TestCodexSessionRetainsWarmHistoryAfterStartFailure(t *testing.T) {
	spec := fakeCodexCommand(t, "MOTTY_TEST_MODE=turn-start-fail-once")
	session := "unit-warm-retry"
	defer Release(session)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := codexTestRequest(session)
	req.Messages = []llm.Message{
		{Role: llm.RoleUser, Text: "first question"},
		{Role: llm.RoleAssistant, Text: "first answer"},
		{Role: llm.RoleUser, Text: "second question"},
	}
	if err := runTestCodex(t, ctx, spec, req, func(llm.Event) {}); err == nil {
		t.Fatal("first turn unexpectedly succeeded")
	}
	if err := runTestCodex(t, ctx, spec, req, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	turns := readLines(t, filepath.Join(spec.dir, "turn-starts.jsonl"))
	if len(turns) != 2 {
		t.Fatalf("turn starts = %d", len(turns))
	}
	if !strings.Contains(turns[1], "following JSON is the conversation") ||
		!strings.Contains(turns[1], "first answer") ||
		!strings.Contains(turns[1], "second question") {
		t.Fatalf("retry lost conversation history: %s", turns[1])
	}
}

func TestCodexSessionMcpFailureIsReported(t *testing.T) {
	spec := fakeCodexCommand(t, "MOTTY_TEST_MODE=mcp-fail")
	defer Release("unit-mcp-fail")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := runTestCodex(t, ctx, spec, codexTestRequest("unit-mcp-fail"), func(llm.Event) {})
	if err == nil || !strings.Contains(err.Error(), "mcp_start_failed") {
		t.Fatalf("err = %v, want mcp_start_failed", err)
	}
}

func TestCodexSessionDoesNotReplayAfterPartialStream(t *testing.T) {
	spec := fakeCodexCommand(t, "MOTTY_TEST_MODE=crash-after-delta")
	defer Release("unit-partial-crash")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var text strings.Builder
	err := runTestCodex(t, ctx, spec, codexTestRequest("unit-partial-crash"), func(event llm.Event) {
		if event.Kind == llm.EventText {
			text.WriteString(event.Text)
		}
	})
	if !errors.Is(err, errCodexTransport) {
		t.Fatalf("err = %v, want errCodexTransport (no exec replay)", err)
	}
	if text.String() != "partial" {
		t.Fatalf("streamed text = %q", text.String())
	}
}

func TestCodexProviderFallsBackToExec(t *testing.T) {
	capabilityCache.reset()
	defer capabilityCache.reset()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("shell launcher fixture is POSIX-only")
	}
	script := filepath.Join(t.TempDir(), "codex-fixture")
	if err := os.WriteFile(script, []byte(fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestCodexFallbackHelper$ -- \"$@\"\n", exe)), 0o700); err != nil {
		t.Fatal(err)
	}
	argvPath := filepath.Join(t.TempDir(), "argv.json")
	t.Setenv("MOTTY_TEST_CODEX_FALLBACK", "1")
	t.Setenv("MOTTY_TEST_CODEX_ARGV", argvPath)
	req := codexTestRequest("unit-provider-fallback")
	defer Release(req.SessionID)
	req.ReasoningEffort = "high"
	var text strings.Builder
	provider := &provider{kind: store.KindCodexCLI, path: script}
	err = provider.RunSession(context.Background(), req, func(context.Context, llm.ToolCall) gate.Result {
		return gate.Result{Text: `{"sessions":[]}`}
	}, func(event llm.Event) {
		if event.Kind == llm.EventText {
			text.WriteString(event.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if text.String() != "fallback" {
		t.Fatalf("fallback text = %q", text.String())
	}
	raw, err := os.ReadFile(argvPath)
	if err != nil {
		t.Fatal(err)
	}
	var argv []string
	if err := json.Unmarshal(raw, &argv); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, " exec ") || !strings.Contains(joined, `model_reasoning_effort="high"`) {
		t.Fatalf("exec fallback argv = %s", joined)
	}
}

func TestCodexConversationDispatchFollowsLiveTurn(t *testing.T) {
	conversation, err := codexConversationFor("unit-dispatch", nil, mcp.GenerateToken())
	if err != nil {
		t.Fatal(err)
	}
	defer Release("unit-dispatch")
	if result := conversation.handleTool(context.Background(), "list_sessions", []byte(`{}`)); !result.IsError {
		t.Fatalf("tool ran without a live turn: %+v", result)
	}
	conversation.setDispatch(func(_ context.Context, call llm.ToolCall) gate.Result {
		return gate.Result{Text: call.Name}
	})
	if result := conversation.handleTool(context.Background(), "list_sessions", []byte(`{}`)); result.Text != "list_sessions" || result.IsError {
		t.Fatalf("dispatch result = %+v", result)
	}
}

func TestCodexEffortDecision(t *testing.T) {
	for input, want := range map[string]string{"": "", "default": "", "low": "low", "high": "high"} {
		if got := codexEffortDecision(input); got != want {
			t.Fatalf("codexEffortDecision(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCodexExecFallbackCarriesEffortBeforePrompt(t *testing.T) {
	dir := t.TempDir()
	req := llm.Request{
		Model:           "default",
		ReasoningEffort: "high",
		Messages:        []llm.Message{{Role: llm.RoleUser, Text: "hi"}},
		Tools:           []llm.ToolSpec{{Name: "list_sessions"}},
	}
	cmd, err := buildCommand(store.KindCodexCLI, command{program: "agent"}, req, dir, "http://127.0.0.1:1/mcp", mcp.GenerateToken(), nil, "motty_session")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.args, " ")
	if !strings.Contains(joined, `-c model_reasoning_effort="high"`) {
		t.Fatalf("effort missing from exec fallback: %s", joined)
	}
	if cmd.args[len(cmd.args)-1] != "-" {
		t.Fatalf("prompt placeholder is not last: %v", cmd.args)
	}
	req.ReasoningEffort = "default"
	cmd, err = buildCommand(store.KindCodexCLI, command{program: "agent"}, req, dir, "http://127.0.0.1:1/mcp", mcp.GenerateToken(), nil, "motty_session")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(cmd.args, " "), "model_reasoning_effort") {
		t.Fatal("default effort was forwarded")
	}
}

func TestCodexFallbackRequestKeepsOnlyNewestImages(t *testing.T) {
	req := llm.Request{Messages: []llm.Message{
		{Role: llm.RoleUser, Text: "one", Images: []llm.Image{{MediaType: llm.ImagePNG, Data: []byte("old")}}},
		{Role: llm.RoleAssistant, Text: "answer"},
		{Role: llm.RoleUser, Text: "two", Images: []llm.Image{{MediaType: llm.ImagePNG, Data: []byte("new")}}},
	}}
	trimmed := codexFallbackRequest(req)
	if len(trimmed.Messages[0].Images) != 0 {
		t.Fatal("old image replayed")
	}
	if len(trimmed.Messages[2].Images) != 1 {
		t.Fatal("newest image dropped")
	}
	if len(req.Messages[0].Images) != 1 {
		t.Fatal("original request mutated")
	}
}

func TestCodexTurnImagesDoNotOverwriteEarlierTurns(t *testing.T) {
	dir := t.TempDir()
	first, err := codexInput("one", dir, []llm.Image{{MediaType: llm.ImagePNG, Data: testPNG}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := codexInput("two", dir, []llm.Image{{MediaType: llm.ImagePNG, Data: testPNG}})
	if err != nil {
		t.Fatal(err)
	}
	path := func(input []any) string {
		for _, item := range input {
			if entry, ok := item.(map[string]any); ok && entry["type"] == "localImage" {
				return entry["path"].(string)
			}
		}
		return ""
	}
	firstPath, secondPath := path(first), path(second)
	if firstPath == "" || secondPath == "" || firstPath == secondPath {
		t.Fatalf("turn image paths = %q, %q", firstPath, secondPath)
	}
	if raw, err := os.ReadFile(firstPath); err != nil || string(raw) != string(testPNG) {
		t.Fatalf("first turn image changed: %v", err)
	}
}

func TestCodexFreshPromptHistoryAndLimits(t *testing.T) {
	req := llm.Request{
		System: "sys",
		Messages: []llm.Message{
			{Role: llm.RoleUser, Text: "earlier", Images: []llm.Image{{MediaType: llm.ImagePNG, Data: []byte("stale")}}},
			{Role: llm.RoleAssistant, Text: "reply"},
			{Role: llm.RoleUser, Text: "latest"},
		},
	}
	prompt, err := codexFreshPrompt(req.System, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"following JSON is the conversation", "earlier", "reply", "latest"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("fresh prompt missing %q: %q", want, prompt)
		}
	}
	if strings.Contains(prompt, req.System) {
		t.Fatalf("fresh prompt duplicated system instructions: %q", prompt)
	}
	if strings.Contains(prompt, "stale") {
		t.Fatalf("fresh prompt carried image data: %q", prompt)
	}
	oversizedHistory := llm.Request{Messages: []llm.Message{
		{Role: llm.RoleUser, Text: strings.Repeat("x", (2<<20)+1)},
	}}
	if _, err := codexFreshPrompt("", oversizedHistory); err == nil || err.Error() != "cli: input_limit" {
		t.Fatalf("oversized history err = %v", err)
	}
	oversizedSystem := llm.Request{
		System:   strings.Repeat("s", (3<<20)+1),
		Messages: []llm.Message{{Role: llm.RoleUser, Text: "hi"}},
	}
	if _, err := codexFreshPrompt(oversizedSystem.System, oversizedSystem); err == nil || err.Error() != "cli: input_limit" {
		t.Fatalf("oversized system err = %v", err)
	}
}

func TestForeignServerCodexDisabledOverride(t *testing.T) {
	stdio := foreignServer{Name: "foreign.server", Command: "/bin/true"}
	if got := stdio.codexDisabledOverride(); got != `"foreign.server"={command="/bin/true",enabled=false}` {
		t.Fatalf("stdio override = %s", got)
	}
	http := foreignServer{Name: "remote", URL: "http://127.0.0.1:9/mcp"}
	if got := http.codexDisabledOverride(); got != `"remote"={url="http://127.0.0.1:1/",enabled=false}` {
		t.Fatalf("url override = %s", got)
	}
	empty := foreignServer{Name: "plugin"}
	if got := empty.codexDisabledOverride(); got != `"plugin"={command="motty-disabled",enabled=false}` {
		t.Fatalf("empty override = %s", got)
	}
}

// TestCodexUpstreamAppServerHelper is a fake `codex app-server` speaking the
// JSON-RPC subset the session client uses. It also answers `mcp list --json`
// for the foreign-server probe.
func TestCodexUpstreamAppServerHelper(t *testing.T) {
	if os.Getenv("MOTTY_TEST_CODEX_APPSERVER") != "1" {
		return
	}
	i := slices.Index(os.Args, "--")
	rest := os.Args[i+1:]
	mode := rest[0]
	if slices.Contains(rest, "mcp") && slices.Contains(rest, "list") {
		fmt.Println("[]")
		os.Exit(0)
	}
	logLine := func(line string) {
		if path := os.Getenv("MOTTY_CODEX_LOG"); path != "" {
			if file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				_, _ = file.WriteString(line + "\n")
				_ = file.Close()
			}
		}
	}
	logLine("args:" + strings.Join(os.Args, "\x00"))
	logLine("start:" + mode)
	mcpServer := "motty"
	if strings.Contains(strings.Join(os.Args, " "), `mcp_servers={"functions"=`) {
		mcpServer = codexDefaultNamespaceServer
	}
	out := json.NewEncoder(os.Stdout)
	send := func(v any) { _ = out.Encode(v) }
	notify := func(method string, params any) {
		send(map[string]any{"method": method, "params": params})
	}
	const threadID = "thread-1"
	turns := 0
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &msg) != nil || len(msg.ID) == 0 || msg.Method == "" {
			continue
		}
		reply := func(result any) {
			send(map[string]any{"id": msg.ID, "result": result})
		}
		switch msg.Method {
		case "initialize":
			reply(map[string]any{"userAgent": "fake"})
		case "thread/start":
			logLine("thread")
			reply(map[string]any{"thread": map[string]any{"id": threadID}})
			notify("mcpServer/startupStatus/updated", map[string]any{"name": mcpServer, "status": "ready"})
		case "turn/start":
			var params struct {
				Input []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(msg.Params, &params)
			var texts []string
			for _, in := range params.Input {
				if in.Type == "text" {
					texts = append(texts, in.Text)
				}
			}
			text := strings.Join(texts, "\n")
			logLine("turn:" + strconv.Quote(text))
			turns++
			turnID := fmt.Sprintf("turn-%d", turns)
			reply(map[string]any{"turn": map[string]any{"id": turnID}})
			if mode == "hang" {
				time.Sleep(time.Minute)
				continue
			}
			if mode == "fail" {
				notify("turn/completed", map[string]any{
					"threadId": threadID,
					"turn": map[string]any{
						"id": turnID, "status": "failed",
						"error": map[string]any{"message": "Not logged in PRIVATE_TOKEN"},
					},
				})
				continue
			}
			if turns == 1 {
				notify("item/agentMessage/delta", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "item-1", "delta": "hel"})
				notify("item/agentMessage/delta", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "item-1", "delta": "lo"})
				notify("item/completed", map[string]any{"threadId": threadID, "turnId": turnID, "item": map[string]any{"type": "agent_message", "id": "item-1", "text": "hello"}})
				notify("item/reasoning/summaryTextDelta", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "item-2", "delta": "think "})
				notify("item/completed", map[string]any{"threadId": threadID, "turnId": turnID, "item": map[string]any{"type": "reasoning", "id": "item-2", "summary": []string{"think done"}}})
				notify("thread/tokenUsage/updated", map[string]any{"threadId": threadID, "turnId": turnID, "tokenUsage": map[string]any{"total": map[string]any{"inputTokens": 10, "outputTokens": 3, "cachedInputTokens": 2}}})
			} else {
				notify("item/agentMessage/delta", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "item-3", "delta": "sec"})
				notify("item/agentMessage/delta", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "item-3", "delta": "ond"})
				notify("thread/tokenUsage/updated", map[string]any{"threadId": threadID, "turnId": turnID, "tokenUsage": map[string]any{"total": map[string]any{"inputTokens": 25, "outputTokens": 8, "cachedInputTokens": 5}}})
			}
			notify("turn/completed", map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID, "status": "completed"}})
		default:
			send(map[string]any{"id": msg.ID, "error": map[string]any{"code": -32601, "message": "unknown method"}})
		}
	}
	os.Exit(0)
}

func upstreamCodexHelperCommand(t *testing.T, mode, logPath string) command {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return command{
		program: exe,
		args:    []string{"-test.run=^TestCodexUpstreamAppServerHelper$", "--", mode},
		env:     []string{"MOTTY_TEST_CODEX_APPSERVER=1", "MOTTY_CODEX_LOG=" + logPath, "GORACE=atexit_sleep_ms=0"},
	}
}

func countCodexLog(lines []string, want string) int {
	n := 0
	for _, line := range lines {
		if line == want {
			n++
		}
	}
	return n
}

func readCodexLog(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func TestCodexSessionStreamsReusesAndResetsOnHistoryChange(t *testing.T) {
	logPath := t.TempDir() + "/codex.log"
	base := upstreamCodexHelperCommand(t, "stream", logPath)
	sid := "conv-" + t.Name()
	defer Release(sid)
	tools := []llm.ToolSpec{{Name: "list_sessions", Description: "list", Schema: json.RawMessage(`{"type":"object"}`)}}
	call := func(context.Context, llm.ToolCall) gate.Result { return gate.Result{} }
	run := func(req llm.Request) []llm.Event {
		t.Helper()
		var events []llm.Event
		err := runCodexSession(t.Context(), store.KindCodexCLI, base, req, call, func(e llm.Event) { events = append(events, e) })
		if err != nil {
			t.Fatal(err)
		}
		return events
	}
	join := func(events []llm.Event, kind llm.EventKind) string {
		var b strings.Builder
		for _, e := range events {
			if e.Kind == kind {
				b.WriteString(e.Text)
			}
		}
		return b.String()
	}
	doneUsage := func(events []llm.Event) llm.Usage {
		for _, e := range events {
			if e.Kind == llm.EventDone {
				return e.Usage
			}
		}
		t.Fatal("no EventDone")
		return llm.Usage{}
	}
	first := llm.Request{
		Model: "default", System: "sys", SessionID: sid, Tools: tools,
		Messages: []llm.Message{{Role: llm.RoleUser, Text: "first"}},
	}
	events := run(first)
	if got := join(events, llm.EventText); got != "hello" {
		t.Fatalf("first text = %q", got)
	}
	if got := join(events, llm.EventReasoning); got != "think done" {
		t.Fatalf("first reasoning = %q", got)
	}
	if u := doneUsage(events); u.InputTokens != 10 || u.OutputTokens != 3 || u.CacheReadTokens != 2 {
		t.Fatalf("first usage = %+v", u)
	}
	lines := readCodexLog(t, logPath)
	if countCodexLog(lines, "thread") != 1 {
		t.Fatalf("log after first = %v", lines)
	}
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "turn:") || !strings.Contains(last, "first") || strings.Contains(last, "sys") {
		t.Fatalf("first prompt = %q", last)
	}

	second := first
	second.Messages = []llm.Message{
		{Role: llm.RoleUser, Text: "first"},
		{Role: llm.RoleAssistant, Text: "hello"},
		{Role: llm.RoleUser, Text: "second"},
	}
	events = run(second)
	if got := join(events, llm.EventText); got != "second" {
		t.Fatalf("second text = %q", got)
	}
	if u := doneUsage(events); u.InputTokens != 15 || u.OutputTokens != 5 || u.CacheReadTokens != 3 {
		t.Fatalf("second usage = %+v", u)
	}
	lines = readCodexLog(t, logPath)
	if countCodexLog(lines, "thread") != 1 {
		t.Fatalf("continuation opened a new thread: %v", lines)
	}
	if last := lines[len(lines)-1]; last != `turn:"second"` {
		t.Fatalf("continuation prompt = %q, want just the new question", last)
	}

	// An edited conversation is not the thread's history: it starts a fresh
	// thread and sends the whole conversation again.
	edited := first
	edited.Messages = []llm.Message{{Role: llm.RoleUser, Text: "edited"}}
	events = run(edited)
	if got := join(events, llm.EventText); got != "hello" {
		t.Fatalf("edited text = %q", got)
	}
	lines = readCodexLog(t, logPath)
	if countCodexLog(lines, "thread") != 2 {
		t.Fatalf("edited history reused the thread: %v", lines)
	}
	if last := lines[len(lines)-1]; !strings.Contains(last, "edited") || strings.Contains(last, "sys") {
		t.Fatalf("fresh prompt after edit = %q", last)
	}
}

func codexConversationThread(id string) (*codexSession, string) {
	codexConversations.Lock()
	conversation := codexConversations.byID[id]
	codexConversations.Unlock()
	if conversation == nil {
		return nil, ""
	}
	conversation.mu.Lock()
	defer conversation.mu.Unlock()
	return conversation.thread, conversation.key
}

func TestCodexSessionFailureIsClassifiedAndDiscarded(t *testing.T) {
	logPath := t.TempDir() + "/codex.log"
	base := upstreamCodexHelperCommand(t, "fail", logPath)
	sid := "fail-" + t.Name()
	defer Release(sid)
	req := llm.Request{SessionID: sid, Messages: []llm.Message{{Role: llm.RoleUser, Text: "hi"}}}
	err := runCodexSession(t.Context(), store.KindCodexCLI, base, req,
		func(context.Context, llm.ToolCall) gate.Result { return gate.Result{} }, func(llm.Event) {})
	if err == nil || err.Error() != "cli: login_required" {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "PRIVATE_TOKEN") {
		t.Fatal("raw provider output leaked")
	}
	if thread, key := codexConversationThread(sid); thread != nil || key != "" {
		t.Fatal("failed session stayed cached")
	}
}

func TestCodexSessionCancellationEndsPromptly(t *testing.T) {
	logPath := t.TempDir() + "/codex.log"
	base := upstreamCodexHelperCommand(t, "hang", logPath)
	sid := "hang-" + t.Name()
	defer Release(sid)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	req := llm.Request{SessionID: sid, Messages: []llm.Message{{Role: llm.RoleUser, Text: "hi"}}}
	start := time.Now()
	err := runCodexSession(ctx, store.KindCodexCLI, base, req,
		func(context.Context, llm.ToolCall) gate.Result { return gate.Result{} }, func(llm.Event) {})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancellation took %v", elapsed)
	}
	if thread, key := codexConversationThread(sid); thread != nil || key != "" {
		t.Fatal("canceled session stayed cached")
	}
}

// TestCodexAppServerE2E exercises the installed Codex CLI end to end. It is
// opt-in because it needs a logged-in codex binary and network access.
func TestCodexAppServerE2E(t *testing.T) {
	if os.Getenv("MOTTY_E2E") != "1" {
		t.Skip("set MOTTY_E2E=1 to run against the installed Codex CLI")
	}
	c, err := resolve(store.KindCodexCLI, "")
	if err != nil {
		t.Fatal(err)
	}
	capabilityCache.reset()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := probe(ctx, store.KindCodexCLI, &c); err != nil {
		t.Fatal(err)
	}
	req := codexTestRequest("e2e-session")
	req.Messages = []llm.Message{{Role: llm.RoleUser, Text: "Call list_sessions then reply DONE-1"}}
	req.System = "You are a test assistant. Always call list_sessions first."
	req.ReasoningEffort = os.Getenv("MOTTY_E2E_EFFORT")
	var sawTool bool
	if err := runCodexSession(ctx, store.KindCodexCLI, c, req, func(context.Context, llm.ToolCall) gate.Result {
		sawTool = true
		return gate.Result{Text: `{"sessions":[]}`}
	}, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	if !sawTool {
		t.Error("tool not called")
	}
	req.Messages = append(req.Messages,
		llm.Message{Role: llm.RoleAssistant, Text: "DONE-1"},
		llm.Message{Role: llm.RoleUser, Text: "Reply DONE-2. Do not call tools."},
	)
	start := time.Now()
	if err := runCodexSession(ctx, store.KindCodexCLI, c, req, func(context.Context, llm.ToolCall) gate.Result {
		return gate.Result{Text: "unexpected"}
	}, func(llm.Event) {}); err != nil {
		t.Fatal(err)
	}
	t.Logf("second turn took %s", time.Since(start))
	Shutdown()
}

func TestCodexFeatureObservation(t *testing.T) {
	c := command{}
	observeCodexFeatures(&c, []byte("Feature Stage Enabled\nnon_prefixed_mcp_tool_names under development false\ngoals stable true\n"))
	if _, ok := c.features[codexNonPrefixedFeature]; !ok || !c.features["goals"] {
		t.Fatalf("features = %v", c.features)
	}
}

func TestCodexSessionPublishesToolsInDefaultNamespaceWhenSupported(t *testing.T) {
	features := map[string]bool{codexNonPrefixedFeature: false}
	if codexDefaultNamespace(command{}, nil) {
		t.Fatal("unknown feature build must keep the isolated server")
	}
	if codexDefaultNamespace(command{features: features}, []string{codexDefaultNamespaceServer}) {
		t.Fatal("user functions server collision must keep the isolated server")
	}
	for _, tc := range []struct {
		name       string
		features   map[string]bool
		defaultFns bool
	}{
		{"supported", features, true},
		{"legacy Codex", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logPath := t.TempDir() + "/codex.log"
			base := upstreamCodexHelperCommand(t, "stream", logPath)
			base.features = tc.features
			req := codexTestRequest("namespace-" + tc.name)
			req.Tools = []llm.ToolSpec{{Name: "terminal_exec", Description: "run", Schema: json.RawMessage(`{"type":"object"}`)}}
			defer Release(req.SessionID)
			if err := runCodexSession(t.Context(), store.KindCodexCLI, base, req, func(context.Context, llm.ToolCall) gate.Result {
				return gate.Result{}
			}, func(llm.Event) {}); err != nil {
				t.Fatal(err)
			}
			thread, _ := codexConversationThread(req.SessionID)
			if thread == nil {
				t.Fatal("conversation thread missing")
			}
			var args string
			for _, line := range readCodexLog(t, logPath) {
				if line, ok := strings.CutPrefix(line, "args:"); ok {
					args = line
				}
			}
			featureArg := `features.non_prefixed_mcp_tool_names={enabled=true,server_names=["functions"]}`
			if tc.defaultFns {
				if thread.serverName != codexDefaultNamespaceServer {
					t.Fatalf("serverName = %q", thread.serverName)
				}
				if !strings.Contains(args, featureArg) || !strings.Contains(args, `mcp_servers={"functions"={url=`) {
					t.Fatalf("supported build args lack the default namespace config: %q", args)
				}
			} else {
				if thread.serverName != "motty" {
					t.Fatalf("serverName = %q", thread.serverName)
				}
				if strings.Contains(args, "non_prefixed_mcp_tool_names") || !strings.Contains(args, `mcp_servers={"motty"={url=`) {
					t.Fatalf("legacy build args changed: %q", args)
				}
			}
		})
	}
}
