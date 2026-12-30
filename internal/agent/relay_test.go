package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestRelay(t *testing.T) {
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
	lines := []string{
		`{"type":"system","subtype":"init","session_id":"s1","model":"claude-opus-5-5"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Reading the code."},{"type":"tool_use","name":"Bash","input":{"command":"fugaro verify test"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","is_error":false,"content":"lots of output"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":"exit 1\nmore"}]}}`,
		`not json`,
		`{"type":"result","subtype":"success","total_cost_usd":0.5,"is_error":false}`,
	}
	for _, l := range lines {
		_, _ = r.Write([]byte(l + "\n"))
	}
	r.Flush()
	var events []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		events = append(events, m)
	}
	want := []struct{ event, msg string }{
		{"init", "session s1, model claude-opus-5-5"},
		{"text", "Reading the code."},
		{"tool", "tool Bash: fugaro verify test"},
		{"tool_error", "tool error: exit 1"},
		{"result", "result success"},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %v", events)
	}
	for i, w := range want {
		if events[i]["event"] != w.event || events[i]["msg"] != w.msg || events[i]["stream"] != "agent" {
			t.Errorf("event %d = %v, want %+v", i, events[i], w)
		}
	}
}

// TestRelayCountsSubAgents: the relay counts the stage's sub-agent tool
// calls -- the tool-use blocks naming the sub-agent tool ("Agent", or its
// "Task" alias) -- and not its other tool uses, so the runner can record the
// stage's own figure for every auth setting (task-governance T1.3).
func TestRelayCountsSubAgents(t *testing.T) {
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
	for _, l := range []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Agent","input":{"subagent_type":"general-purpose","prompt":"x"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"a"}},{"type":"tool_use","name":"Task","input":{"subagent_type":"Explore","prompt":"y"}}]}}`,
	} {
		_, _ = r.Write([]byte(l + "\n"))
	}
	r.Flush()
	if r.SubAgents != 2 {
		t.Errorf("SubAgents = %d, want 2: the two sub-agent tool calls, not the Bash or Read", r.SubAgents)
	}
}

// TestRelayCountsRepeatedCommand (task-governance T1.4, D332): the relay
// counts the most times one identical shell command ran in the stage's
// stream, which is the digest's loop tripwire. A count is all that leaves
// it: a command can carry a token or a path, so the text is held only as the
// key it is counted under, and a stage has no field to write it into
// (schemas/result.schema.json).
func TestRelayCountsRepeatedCommand(t *testing.T) {
	// stage reads a stream of Bash tool calls and returns the relay that saw
	// it.
	stage := func(t *testing.T, commands ...string) *Relay {
		t.Helper()
		var buf bytes.Buffer
		r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
		for _, c := range commands {
			input, err := json.Marshal(map[string]string{"command": c})
			if err != nil {
				t.Fatal(err)
			}
			_, _ = r.Write([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":` + string(input) + `}]}}` + "\n"))
		}
		r.Flush()
		return r
	}

	if got := stage(t, "go test ./...", "ls", "go test ./...", "ls", "go test ./...").Repeats; got != 3 {
		t.Errorf("Repeats = %d, want 3: `go test ./...` ran three times and `ls` twice", got)
	}
	if got := stage(t, "go test ./...", "go build ./...").Repeats; got != 1 {
		t.Errorf("Repeats = %d, want 1: no command ran twice", got)
	}
	if got := stage(t).Repeats; got != 0 {
		t.Errorf("Repeats = %d, want 0: the stage ran no shell command", got)
	}

	// A command's tool input can carry other fields, and Claude Code sends
	// exactly those with the long commands an agent loops on: a timeout (a
	// number) and run_in_background (a bool). Counting reads the command
	// field alone, so none of them hides the command.
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
	for range 5 {
		_, _ = r.Write([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./...","timeout":600000,"run_in_background":true}}]}}` + "\n"))
	}
	r.Flush()
	if r.Repeats != 5 {
		t.Errorf("Repeats = %d, want 5: a timeout and run_in_background do not hide the command", r.Repeats)
	}

	// A repeated file read is not a repeated shell command, and neither is a
	// sub-agent tool call: only a command counts.
	buf.Reset()
	r = NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
	for range 6 {
		_, _ = r.Write([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"a.go"}},{"type":"tool_use","name":"Agent","input":{"subagent_type":"Explore","prompt":"x"}}]}}` + "\n"))
	}
	r.Flush()
	if r.Repeats != 0 {
		t.Errorf("Repeats = %d, want 0: six Read and six Agent calls are not a repeated shell command", r.Repeats)
	}
}

// TestRelaySkills: the relay reads a stage's skills off its stream
// (craft-skills T2). init's own list says whether the session has skills at
// all and which; the Skill calls the main session makes say which it
// loaded, in order and once each. Claude Code 2.1.283 -- the version
// images/base/Dockerfile pins -- emits that list in init: testdata/
// stream-skills.jsonl is that event (its volatile identity fields, the
// session id, cwd, model and home paths, replaced, and its slash_commands
// trimmed), followed by two hand-written Skill calls: a repository skill by
// name and a plugin's by "plugin:name". An init that
// carries no list leaves SkillsKnown false, and then a skill it never
// mentions is unknown, not missing (spec R5, U1).
func TestRelaySkills(t *testing.T) {
	// stage runs stream lines through a fresh relay.
	stage := func(t *testing.T, lines ...string) *Relay {
		t.Helper()
		var buf bytes.Buffer
		r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
		for _, l := range lines {
			if _, err := r.Write([]byte(l + "\n")); err != nil {
				t.Fatal(err)
			}
		}
		r.Flush()
		return r
	}
	skill := func(pre string, name string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Skill","input":{"skill":"` + name + `"}}]},"parent_tool_use_id":` + pre + `}`
	}
	noList := `{"type":"system","subtype":"init","session_id":"s1","model":"claude-opus-5-5"}`

	t.Run("the fixture's init and two loads", func(t *testing.T) {
		raw, err := os.ReadFile("testdata/stream-skills.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		r := stage(t, strings.TrimRight(string(raw), "\n"))
		want := []string{
			"deep-research", "design", "design-sync", "dataviz",
			"update-config", "verify", "debug", "code-review", "simplify",
			"batch", "fewer-permission-prompts", "doctor", "loop",
			"claude-api", "workflow-authoring", "run", "run-skill-generator",
		}
		if !r.SkillsKnown {
			t.Error("SkillsKnown = false, want true: init listed the session's skills")
		}
		if !slices.Equal(r.Skills, want) {
			t.Errorf("Skills = %v, want %v", r.Skills, want)
		}
		if got, want := r.SkillsLoaded, []string{"edge-review", "fugaro:code-review"}; !slices.Equal(got, want) {
			t.Errorf("SkillsLoaded = %v, want %v: the two Skill calls, in order", got, want)
		}
	})

	t.Run("a repeated call loads once", func(t *testing.T) {
		r := stage(t,
			`{"type":"system","subtype":"init","session_id":"s1","model":"m","skills":["edge-review"]}`,
			skill("null", "edge-review"),
			skill("null", "edge-review"),
			skill("null", "fugaro:code-review"),
		)
		if !r.SkillsKnown || !slices.Equal(r.Skills, []string{"edge-review"}) {
			t.Errorf("init list = %v (known %v), want [edge-review]", r.Skills, r.SkillsKnown)
		}
		if got, want := r.SkillsLoaded, []string{"edge-review", "fugaro:code-review"}; !slices.Equal(got, want) {
			t.Errorf("SkillsLoaded = %v, want %v: the repeat adds no second entry", got, want)
		}
	})

	t.Run("a sub-agent's call is not the main session's", func(t *testing.T) {
		r := stage(t,
			`{"type":"system","subtype":"init","session_id":"s1","model":"m","skills":["edge-review"]}`,
			skill("null", "edge-review"),
			skill(`"toolu_parent"`, "code-review"),
		)
		if got, want := r.SkillsLoaded, []string{"edge-review"}; !slices.Equal(got, want) {
			t.Errorf("SkillsLoaded = %v, want %v: the sub-agent's code-review call is ignored", got, want)
		}
	})

	t.Run("an init with no list leaves SkillsKnown false", func(t *testing.T) {
		r := stage(t, noList, skill("null", "edge-review"))
		if r.SkillsKnown {
			t.Error("SkillsKnown = true, want false: init carried no skills list, so nothing is missing")
		}
		if r.Skills != nil {
			t.Errorf("Skills = %v, want nil", r.Skills)
		}
		if got, want := r.SkillsLoaded, []string{"edge-review"}; !slices.Equal(got, want) {
			t.Errorf("SkillsLoaded = %v, want %v: a load is still recorded without a list", got, want)
		}
	})

	t.Run("a skills field of another shape loses no event", func(t *testing.T) {
		shape := `"skills":[{"name":"edge-review"}]`
		var buf bytes.Buffer
		r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
		for _, l := range []string{
			`{"type":"system","subtype":"init","session_id":"s1","model":"m",` + shape + `}`,
			`{` + shape + `,` + skill("null", "edge-review")[1:],
		} {
			_, _ = r.Write([]byte(l + "\n"))
		}
		if r.SkillsKnown || r.Skills != nil {
			t.Errorf("Skills = %v (known %v), want unknown", r.Skills, r.SkillsKnown)
		}
		if !strings.Contains(buf.String(), "session s1") {
			t.Errorf("the init event was dropped:\n%s", buf.String())
		}
		if got, want := r.SkillsLoaded, []string{"edge-review"}; !slices.Equal(got, want) {
			t.Errorf("SkillsLoaded = %v, want %v", got, want)
		}
	})
}

func TestRelayRedactsAfterDecoding(t *testing.T) {
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), []string{"hunter2-token"})
	// "\u0068unter2-token" is "hunter2-token" once decoded: no byte-level redactor sees it.
	_, _ = r.Write([]byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"key \u0068unter2-token"}]}}` + "\n"))
	if strings.Contains(buf.String(), "hunter2-token") || !strings.Contains(buf.String(), "[REDACTED]") {
		t.Fatalf("logs = %s", buf.String())
	}
}

func TestRelayClipsLongText(t *testing.T) {
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
	line, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.Repeat("x", 10000)}}}})
	_, _ = r.Write(append(line, '\n'))
	if buf.Len() > 3000 {
		t.Fatalf("relay logged %d bytes for one event", buf.Len())
	}
}

// unicodeEscape spells every byte of an ASCII s as a \u00XX JSON escape, so
// no form of s appears in the encoded line: only a decoder sees it.
func unicodeEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		fmt.Fprintf(&b, `\u%04x`, c)
	}
	return b.String()
}

// assertNoSecret fails if any logged byte, or any decoded string value of
// any logged entry, carries secret or one of its escaped spellings. Decoding
// matters: slog's JSON handler escapes <, > and &, so a raw byte search
// alone would miss a secret containing them.
func assertNoSecret(t *testing.T, out string, secret string) {
	t.Helper()
	// The collapsed form catches a summary that squeezed a secret's
	// whitespace before redacting it.
	forms := []string{secret, jsonEscape(secret), unicodeEscape(secret), strings.Join(strings.Fields(secret), " ")}
	for _, form := range forms {
		if strings.Contains(out, form) {
			t.Fatalf("log carries secret form %q:\n%s", form, out)
		}
	}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", l)
		}
		for k, v := range m {
			s := fmt.Sprint(v)
			for _, form := range forms {
				if strings.Contains(s, form) || strings.Contains(k, form) {
					t.Fatalf("log field %q carries secret form %q: %q", k, form, s)
				}
			}
		}
	}
}

// TestRelayNeverLogsSecretsInToolEvents plants known secrets in every place a
// tool_use or tool_result can carry them, spelled raw, JSON-escaped and fully
// \u-escaped, and checks that none reaches the log.
func TestRelayNeverLogsSecretsInToolEvents(t *testing.T) {
	// Contains HTML-sensitive characters and a quote, so the re-encoded
	// fallback summary and slog's own escaping are both exercised.
	secret := `sk-live-<A&b>"9f3QzX`
	spaced := "pass  phrase   word42" // collapsing whitespace must not unmask it
	pem := "-----BEGIN KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEF\nAASCBKcwggSjAgEAAoIBAQC7\n-----END KEY-----"
	// Single spaces: spelled with tabs, newlines or runs of spaces, no
	// form of it is in the input, but toolSummary's whitespace collapse
	// rebuilds it exactly. Only msg's final redaction catches that.
	single := "correct horse battery"
	secrets := []string{secret, spaced, pem, single}

	enc := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	uesc := func(s string) string { return `"` + unicodeEscape(s) + `"` }
	tool := func(input string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":` + input + `}]}}`
	}
	result := func(isError bool, content string) string {
		return fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","is_error":%v,"content":%s}]}}`, isError, content)
	}
	var lines []string
	for _, s := range secrets {
		for _, v := range []string{enc(s), uesc(s)} {
			lines = append(lines,
				tool(`{"command":"curl -H 'Authorization: `+strings.Trim(v, `"`)+`'"}`),
				tool(`{"command":`+v+`}`),
				tool(`{"file_path":`+v+`}`),
				tool(`{"pattern":`+v+`}`),
				tool(`{"description":`+v+`}`),
				// No summary key: the fallback prints the input JSON.
				tool(`{"content":`+v+`,"nested":{"env":[`+v+`]}}`),
				tool(`{`+v+`:"as a key"}`),
				result(true, v),
				result(true, `[{"type":"text","text":`+v+`}]`),
				result(false, v), // successful results are never logged
				`{"type":"system","subtype":"init","session_id":`+v+`,"model":`+v+`}`,
				`{"type":"result","subtype":`+v+`,"total_cost_usd":1,"is_error":true}`,
			)
		}
	}
	for _, spelled := range []string{`correct\thorse\nbattery`, `correct  horse   battery`, ` correct\r\nhorse\t\tbattery `} {
		lines = append(lines,
			tool(`{"command":"login `+spelled+`"}`),
			tool(`{"description":"`+spelled+`"}`),
		)
	}
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), secrets)
	for _, l := range lines {
		_, _ = r.Write([]byte(l + "\n"))
	}
	r.Flush()
	out := buf.String()
	for _, s := range append(secrets, strings.Split(pem, "\n")[1:3]...) {
		assertNoSecret(t, out, s)
	}
	if !strings.Contains(out, "[REDACTED]") || !strings.Contains(out, `"event":"tool_error"`) {
		t.Fatalf("expected redacted tool events, got:\n%s", out)
	}
	// Successful tool results never reach the log, redacted or not.
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.Contains(l, `"event":"tool_result"`) {
			t.Fatalf("successful tool result logged: %s", l)
		}
	}
}

// TestRelayBoundsEveryEntry checks that no entry grows with its input, even
// for tool inputs and errors far past the clip limits.
func TestRelayBoundsEveryEntry(t *testing.T) {
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
	huge := strings.Repeat("y", 50000)
	for _, l := range []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"` + huge + `"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"` + huge + `","input":{"other":"` + huge + `"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":"` + huge + `"}]}}`,
		`{"type":"system","subtype":"init","session_id":"` + huge + `","model":"m"}`,
		`{"type":"result","subtype":"` + huge + `","total_cost_usd":1,"is_error":false}`,
	} {
		_, _ = r.Write([]byte(l + "\n"))
	}
	entries := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(entries) != 5 {
		t.Fatalf("got %d entries:\n%s", len(entries), buf.String())
	}
	for _, e := range entries {
		if len(e) > 1000 {
			t.Fatalf("entry is %d bytes: %.200s…", len(e), e)
		}
	}
}

// TestRelayDropsOversizedLines checks that the relay's own buffer stays
// bounded for a line past relayMaxLine, and that it resynchronizes on the
// next newline.
func TestRelayDropsOversizedLines(t *testing.T) {
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
	head := `{"type":"assistant","message":{"content":[{"type":"text","text":"`
	_, _ = r.Write([]byte(head))
	chunk := bytes.Repeat([]byte("z"), 64<<10)
	for n := 0; n < relayMaxLine+len(chunk); n += len(chunk) {
		_, _ = r.Write(chunk)
		if len(r.buf) > relayMaxLine {
			t.Fatalf("relay buffers %d bytes, cap %d", len(r.buf), relayMaxLine)
		}
	}
	_, _ = r.Write([]byte(`"}]}}` + "\n" + head + `after"}]}}` + "\n"))
	r.Flush()
	if strings.Count(buf.String(), "\n") != 1 || !strings.Contains(buf.String(), `"msg":"after"`) {
		t.Fatalf("logs = %.500s", buf.String())
	}
}

// secretOnlyRuns returns every 8-character run of the base64 encoding of
// in whose characters encode only bytes of in[lo:hi]: the part of an
// encoded secret that reveals it, wherever it sits in the input.
func secretOnlyRuns(enc *base64.Encoding, in []byte, lo, hi int) []string {
	out := enc.EncodeToString(in)
	var runs []string
	for g := 0; 3*g+6 <= len(in); g++ {
		if 3*g >= lo && 3*g+6 <= hi && 4*g+8 <= len(out) {
			runs = append(runs, out[4*g:4*g+8])
		}
	}
	return runs
}

// TestRelayRedactsEncodedSecrets checks the encoded forms the shared
// redactor registers: a tool result carrying the output of
// `echo $TOKEN | base64` (a trailing newline shifts the final group),
// base64 of the secret inside a longer string at each byte offset, the
// URL-safe alphabet, and percent-encoding.
func TestRelayRedactsEncodedSecrets(t *testing.T) {
	secret := "ghs_T0ken+With/Sl=sh?&x~!"
	b64 := base64.StdEncoding
	type planted struct {
		enc    *base64.Encoding
		in     []byte
		lo, hi int
	}
	var cases []planted
	for _, prefix := range []string{"", "A", "AB", "Authorization: Bearer "} {
		in := []byte(prefix + secret + "\n")
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
			cases = append(cases, planted{enc, in, len(prefix), len(prefix) + len(secret)})
		}
	}
	errResult := func(content string) string {
		c, _ := json.Marshal(content)
		return `{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":` + string(c) + `}]}}`
	}
	lines := []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"echo $TOKEN | base64"}}]}}`,
	}
	for _, c := range cases {
		lines = append(lines, errResult(c.enc.EncodeToString(c.in)+"\nexit 1"))
	}
	for _, e := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		lines = append(lines, errResult("decoded: "+e.EncodeToString([]byte(secret))))
	}
	lines = append(lines,
		errResult("curl: (22) 401 for https://api.invalid/?token="+url.QueryEscape(secret)),
		errResult("curl: (22) 401 for https://api.invalid/t/"+url.PathEscape(secret)+"/x"),
	)
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), []string{secret})
	for _, l := range lines {
		_, _ = r.Write([]byte(l + "\n"))
	}
	out := buf.String()
	if n := strings.Count(out, `"event":"tool_error"`); n != len(lines)-1 {
		t.Fatalf("got %d tool errors, want %d:\n%s", n, len(lines)-1, out)
	}
	if n := strings.Count(out, "[REDACTED]"); n < len(lines)-1 {
		t.Fatalf("only %d redactions:\n%s", n, out)
	}
	for _, c := range cases {
		for _, run := range secretOnlyRuns(c.enc, c.in, c.lo, c.hi) {
			if strings.Contains(out, run) {
				t.Fatalf("log carries base64 run %q of the secret:\n%s", run, out)
			}
		}
	}
	for _, form := range []string{b64.EncodeToString([]byte(secret)), url.QueryEscape(secret), url.PathEscape(secret), secret} {
		assertNoSecret(t, out, form)
	}
}

// longSecrets are model-token-sized secrets, one per length mod 3, so the
// wrapped last line ends on each kind of base64 group. The prefix is the
// length of a real key's but deliberately not its format, so secret
// scanning never takes this fixture for a leaked key.
func longSecrets() []string {
	base := "fake-sk-ant-x" + "Zq8+Rv/2mXkP0wLs9TbN4yHc7GdJ1eUa6FoIr3VhQ5nWt-Bx_KzYpMg8jSl2CuEo0iAd4fR7HbT9vNq1XwLkPz6mYs3"
	return []string{base[:100], base[:101], base[:102], base}
}

// wrapLines wraps s at width w, as `base64` (76) and `openssl base64` (64)
// print it.
func wrapLines(s string, w int) string {
	var lines []string
	for len(s) > w {
		lines, s = append(lines, s[:w]), s[w:]
	}
	return strings.Join(append(lines, s), "\n")
}

// assertNoSecretRun fails if any line of out, between redactions, decodes
// at any character offset to 6 or more consecutive bytes of secret.
func assertNoSecretRun(t *testing.T, out, secret string) {
	t.Helper()
	windows := map[string]bool{}
	for i := 0; i+6 <= len(secret); i++ {
		windows[secret[i:i+6]] = true
	}
	for _, line := range strings.Split(out, "\n") {
		for _, seg := range strings.Split(line, "[REDACTED]") {
			seg = strings.TrimRight(strings.TrimSpace(seg), "=")
			for off := 0; off < 4 && off < len(seg); off++ {
				part := seg[off:]
				if len(part)%4 == 1 {
					part = part[:len(part)-1]
				}
				dec, err := base64.RawStdEncoding.DecodeString(part)
				if err != nil {
					continue // not base64 at this offset
				}
				for i := 0; i+6 <= len(dec); i++ {
					if windows[string(dec[i:i+6])] {
						t.Fatalf("line %q decodes to secret bytes %q", line, dec[i:i+6])
					}
				}
			}
		}
	}
}

// TestRelayRedactsWrappedBase64 checks a long secret printed by
// `echo $TOKEN | base64` (wrapped at 76) and `openssl base64` (at 64): the
// relay logs an assistant text quoting the whole output and an error
// tool_result carrying it, and no logged line decodes to secret bytes.
func TestRelayRedactsWrappedBase64(t *testing.T) {
	for _, secret := range longSecrets() {
		for _, w := range wrapWidths {
			for _, in := range []string{secret, secret + "\n", secret + ":user@host\n"} {
				wrapped := wrapLines(base64.StdEncoding.EncodeToString([]byte(in)), w)
				text, _ := json.Marshal("The token encodes as:\n" + wrapped + "\ndone")
				res, _ := json.Marshal(wrapped)
				var buf bytes.Buffer
				r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), []string{secret})
				_, _ = r.Write([]byte(`{"type":"assistant","message":{"content":[{"type":"text","text":` + string(text) + `},{"type":"tool_use","name":"Bash","input":{"command":"echo $TOKEN | base64 -w ` + fmt.Sprint(w) + `"}}]}}` + "\n"))
				_, _ = r.Write([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":` + string(res) + `}]}}` + "\n"))
				var msgs []string
				for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
					var m map[string]any
					if err := json.Unmarshal([]byte(l), &m); err != nil {
						t.Fatal(err)
					}
					msgs = append(msgs, fmt.Sprint(m["msg"]))
				}
				out := strings.Join(msgs, "\n")
				if len(msgs) != 3 || !strings.Contains(out, "[REDACTED]") {
					t.Fatalf("len %d width %d: logs = %s", len(secret), w, out)
				}
				assertNoSecretRun(t, out, secret)
			}
		}
	}
}

// onToolLine builds a tool_use stream-json line and runs it through r,
// returning what OnTool saw (or "" if it was never called).
func onToolLine(t *testing.T, r *Relay, name, inputJSON string) string {
	t.Helper()
	var got string
	called := false
	r.OnTool = func(s string) { got, called = s, true }
	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"` + name + `","input":` + inputJSON + `}]}}` + "\n"
	if _, err := r.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("OnTool was never called")
	}
	return got
}

// TestRelayOnToolNeverRepeatsTheRawCommand (design generic-tool §10.2, the
// owner's 2026-10 tightening of G24): action is a safe summary, never the
// raw redacted command, because the run's redactor only knows the run's own
// secrets and /agents is readable by every launcher. A dispatcher's
// subcommand is kept (go test, npm run, git commit, bash -c); anything a
// plain command's next word could be, which is anything at all, is not.
func TestRelayOnToolNeverRepeatsTheRawCommand(t *testing.T) {
	const secret = "fake-secret-0123456789"
	for _, tc := range []struct {
		name, command, want string
	}{
		{"dispatcher subcommand kept, args dropped", "go test ./internal/...", "tool Bash: go test"},
		{"npm run", "npm run build", "tool Bash: npm run"},
		{"the fugaro runs subcommand is kept (G17 renamed ls)", "fugaro runs ls --all", "tool Bash: fugaro runs"},
		// The converge's two doors (W1.2): the summary kept `init`, the word
		// the CLI retired, and hid the two commands that replaced it.
		{"the fugaro setup door is kept", "fugaro setup --repo --plan-only", "tool Bash: fugaro setup"},
		{"the fugaro update door is kept", "fugaro update --repo --forget", "tool Bash: fugaro update"},
		{"the retired init word is not a subcommand any more", "fugaro init --repo", "tool Bash: fugaro"},
		{"git commit", "git commit -m 'msg'", "tool Bash: git commit"},
		{"bash -c keeps the flag, drops the script", `bash -c "echo ` + secret + `"`, "tool Bash: bash -c"},
		{"a URL looks nothing like a subcommand", "curl https://user:pass@host/" + secret, "tool Bash: curl"},
		{"an env assignment is not a subcommand", "export TOKEN=" + secret, "tool Bash: export"},
		{"a home-relative path is not a subcommand", "cat ~/.config/gh/hosts.yml", "tool Bash: cat"},
		{"a leading env prefix is skipped to find the real argv0", "FOO=" + secret + " go test", "tool Bash: go test"},
		{"a bare command with no subcommand at all", "sudo", "tool Bash: sudo"},
		{"env alone", "env", "tool Bash: env"},
		{"echo's argument is not a subcommand, even a plain word", "echo " + secret, "tool Bash: echo"},
		{"a very long single-token argv0 reports the tool name alone", "go" + strings.Repeat("x", 10000), "tool Bash"},
		{"a very long path's basename is still shown and bounded", "/" + strings.Repeat("dir/", 2000) + "deploy --flag", "tool Bash: deploy"},
		// review item 1: a quoted value containing a space breaks naive
		// whitespace splitting, and the broken-off tail used to become
		// argv0 (a real published secret: PGPASSWORD='hunter2 s3cr3tw0rd'
		// psql used to report "s3cr3tw0rd'").
		{"a quoted assignment value with a space inside it", "PGPASSWORD='hunter2 " + secret + "' psql --host db", "tool Bash"},
		{"a double-quoted value with a space publishes nothing of it", `AUTH="Bearer ` + secret + `" curl https://api.example/`, "tool Bash"},
		{"an escaped quote inside a quoted value", `AUTH="abc\"` + secret + `\"xyz" curl https://api.example/`, "tool Bash"},
		{"an unterminated quote swallows the rest of the line, not just the value", `TOKEN="unterminated ` + secret + ` curl --fail`, "tool Bash"},
		{"an absolute argv0 reduces to its basename, not the full path", "/home/alice/" + secret + "/bin/deploy --flag", "tool Bash: deploy"},
		// review item 2: only an allowlisted subcommand word is kept after
		// a dispatcher; a short, plain-looking secret is not one.
		{"a dispatcher's argument that merely looks like a subcommand", "git " + secret, "tool Bash: git"},
		// review round 2 (HIGH): the splitter does not group $(...), ${...},
		// $'...' or array parens, so their inner words used to land where
		// argv0 is read ("hunter2" is NOT a registered secret here: only the
		// summary's own refusal keeps it off the dashboard).
		{"command substitution in an assignment", "TOKEN=$(echo hunter2 | base64) curl https://u/", "tool Bash"},
		{"parameter expansion with a default in an assignment", "PW=${PW:-default hunter2 x} psql", "tool Bash"},
		{"an array assignment", "PASSWORDS=( hunter2 s3cr3tw0rd ) ls", "tool Bash"},
		{"ANSI-C quoting with an escaped quote", "PW=$'x\\' hunter2 more' ls", "tool Bash"},
		{"a backtick substitution", "PW=`echo hunter2 x` psql", "tool Bash"},
		{"a substitution after argv0 is never reported (arguments never are)", "go test $(go list ./...)", "tool Bash: go test"},
		// review round 3 (adversarial, 113 commands): a whitelist over a plain
		// whitespace split replaced the blacklist. Each of these used to
		// publish "hunter2" (not a registered secret: only the summary's own
		// refusal keeps it off the dashboard).
		{"redirection glued to a path tail", ">/k/hunter2 cmd", "tool Bash"},
		{"stderr redirection with a path", "2>/k/hunter2 cmd", "tool Bash"},
		{"append redirection with a path", "2>>/k/hunter2 cmd", "tool Bash"},
		{"both-streams redirection with a path", "&>/k/hunter2 cmd", "tool Bash"},
		{"clobber redirection with a path", ">|/k/hunter2 cmd", "tool Bash"},
		{"input redirection with a path", "</run/secrets/hunter2 cat", "tool Bash"},
		{"here-string with a path", "<<</k/hunter2 cat", "tool Bash"},
		{"a quoted heredoc delimiter path", "<<'/x/hunter2' cat", "tool Bash"},
		{"redirection after a command name", "echo>/k/hunter2 hi", "tool Bash"},
		{"redirection with no space", "cat</k/hunter2", "tool Bash"},
		{"colon builtin with redirection", ":>/k/hunter2", "tool Bash"},
		{"a += assignment the shell accepts", "A+=/k/hunter2 cmd", "tool Bash"},
		{"an array element assignment", "a[1]=/k/hunter2 cmd", "tool Bash"},
		{"a quoted name is not an assignment", `"A"=x hunter2`, "tool Bash"},
		{"a single-quoted assignment is a command", `'A=x' hunter2`, "tool Bash"},
		{"an escaped equals sign", `A\=x hunter2`, "tool Bash"},
		{"an escaped first letter", `\A=x hunter2`, "tool Bash"},
		{"an extglob in an assignment", "A=@(x hunter2 ) cmd", "tool Bash"},
		{"a negated extglob", "A=!(x hunter2 ) cmd", "tool Bash"},
		{"an unterminated quote after an assignment", "A=x 'hunter2", "tool Bash"},
		{"an unterminated quote alone", "'hunter2", "tool Bash"},
		// review round 4: a trailing slash returns the directory's own name,
		// and a leading hyphen is a flag, not a command word.
		{"a directory path with a trailing slash", "/x/hunter2/ run", "tool Bash"},
		{"a relative directory with a trailing slash", "hunter2/ run", "tool Bash"},
		{"a flag in the command position", "-hunter2 run", "tool Bash"},
		{"a long flag in the command position", "--hunter2 run", "tool Bash"},
		{"process substitution in an assignment", "VAR=<(echo hunter2 ) cmd", "tool Bash"},
		{"output process substitution in an assignment", "A=>(cat hunter2 ) ls", "tool Bash"},
		{"legacy arithmetic expansion", "A=$[ hunter2 ] ls", "tool Bash"},
		{"a backslash-newline splitting a command substitution", "A=$\\\n(echo hunter2 ) ls", "tool Bash"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), []string{secret})
			input, err := json.Marshal(map[string]string{"command": tc.command})
			if err != nil {
				t.Fatal(err)
			}
			got := onToolLine(t, r, "Bash", string(input))
			if strings.Contains(got, secret) {
				t.Fatalf("OnTool got %q, which still carries the secret", got)
			}
			want := tc.want
			if len(want) > actionBytes {
				want = want[:actionBytes] + " …" // logtail.Clip's cut mark
			}
			if got != want {
				t.Fatalf("OnTool got %q, want %q", got, want)
			}
		})
	}
}

// TestRelayOnToolFileToolsReportAPathNeverARawInput (design generic-tool
// §10.2, the owner's tightening): Read, Edit, Write, Grep and Glob report a
// repository-relative path, or just a basename outside the repository
// (never the full external path, which can itself be the secret: a
// directory named after a project, a username in a home directory).
func TestRelayOnToolFileToolsReportAPathNeverARawInput(t *testing.T) {
	const secretDir = "very-secret-codename"
	for _, tc := range []struct {
		name, tool, field, path, dir, want string
	}{
		{"Read inside the repo, relative to it", "Read", "file_path", "/repo/internal/foo.go", "/repo", "internal/foo.go"},
		{"Edit inside the repo, already relative", "Edit", "file_path", "internal/bar.go", "/repo", "internal/bar.go"},
		{"Write outside the repo: basename only", "Write", "file_path", "/home/alice/" + secretDir + "/notes.md", "/repo", "notes.md"},
		{"Grep's directory, outside the repo: basename only", "Grep", "path", "/var/" + secretDir + "/logs", "/repo", "logs"},
		{"Glob with no repository root configured: basename only", "Glob", "path", "/home/" + secretDir + "/x.go", "", "x.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
			r.Dir = tc.dir
			input, err := json.Marshal(map[string]string{tc.field: tc.path})
			if err != nil {
				t.Fatal(err)
			}
			got := onToolLine(t, r, tc.tool, string(input))
			if strings.Contains(got, secretDir) {
				t.Fatalf("OnTool got %q, which still names the secret-looking directory", got)
			}
			want := "tool " + tc.tool + ": " + tc.want
			if got != want {
				t.Fatalf("OnTool got %q, want %q", got, want)
			}
		})
	}
}

// TestRelayOnToolUnknownToolIsNameOnly: a tool that is neither Bash nor a
// recognised file tool (WebFetch, say, or a future one) reports only its
// name, never its input.
func TestRelayOnToolUnknownToolIsNameOnly(t *testing.T) {
	const secret = "fake-secret-0123456789"
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), []string{secret})
	input, err := json.Marshal(map[string]string{"url": "https://" + secret + ".example/"})
	if err != nil {
		t.Fatal(err)
	}
	got := onToolLine(t, r, "WebFetch", string(input))
	if got != "tool WebFetch" {
		t.Fatalf("OnTool got %q, want \"tool WebFetch\"", got)
	}
}

// TestRelayNoOnToolDoesNothing: a nil hook is the default and never panics,
// and the log line (Cloud Logging's audience) is unaffected by any of this:
// it still carries the raw, merely-redacted command, as today.
func TestRelayNoOnToolDoesNothing(t *testing.T) {
	var buf bytes.Buffer
	r := NewRelay(slog.New(slog.NewJSONHandler(&buf, nil)), nil)
	if _, err := r.Write([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"tool Bash: ls"`) {
		t.Fatalf("logs = %s", buf.String())
	}
}
