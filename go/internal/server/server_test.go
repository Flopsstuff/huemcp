package server

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Flopsstuff/huemcp/go/internal/fakebridge"
	"github.com/Flopsstuff/huemcp/go/internal/jsv"
)

const token = "test-token-0123456789abcdef"

type fixture struct {
	bridge  *fakebridge.Bridge
	app     *App
	baseURL string
	logs    *bytes.Buffer
}

func start(t *testing.T, timeoutMs float64) *fixture {
	t.Helper()
	bridge, err := fakebridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.Close)
	logs := &bytes.Buffer{}
	app := NewApp(BridgeConfig{BridgeIP: bridge.Address, APIKey: fakebridge.APIKey}, timeoutMs, "1.2.3", NewLogger(logs))
	listener, err := Listen(Options{Host: "127.0.0.1", Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewHTTPServer(NewHandler(app, token))
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &fixture{bridge: bridge, app: app, baseURL: "http://" + listener.Addr().String(), logs: logs}
}

type reply struct {
	status  int
	header  http.Header
	body    string
	decoded any
}

func (f *fixture) do(t *testing.T, method, path, body string, headers map[string]string) reply {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, f.baseURL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	decoded, _ := jsv.Parse(raw)
	return reply{status: resp.StatusCode, header: resp.Header, body: string(raw), decoded: decoded}
}

func mcpHeaders(extra ...string) map[string]string {
	h := map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json, text/event-stream",
		"Authorization": "Bearer " + token,
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if extra[i+1] == "" {
			delete(h, extra[i])
		} else {
			h[extra[i]] = extra[i+1]
		}
	}
	return h
}

func (f *fixture) rpc(t *testing.T, body string, extra ...string) reply {
	t.Helper()
	return f.do(t, http.MethodPost, "/mcp", body, mcpHeaders(extra...))
}

func call(name, args string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
}

func resultText(t *testing.T, r reply) string {
	t.Helper()
	result := jsv.AsObject(jsv.AsObject(r.decoded).Get("result"))
	content, _ := result.Get("content").([]any)
	if len(content) != 1 {
		t.Fatalf("no single content block in %s", r.body)
	}
	return jsv.AsObject(content[0]).Get("text").(string)
}

func isError(r reply) bool {
	return jsv.AsObject(jsv.AsObject(r.decoded).Get("result")).Get("isError") == true
}

func TestOptions(t *testing.T) {
	env := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	fails := func(argv []string, getenv func(string) string, pattern string) {
		t.Helper()
		_, err := ResolveOptions(argv, getenv)
		if err == nil || !regexp.MustCompile(pattern).MatchString(err.Error()) {
			t.Fatalf("got %v, want %s", err, pattern)
		}
	}
	gives := func(argv []string, getenv func(string) string, want Options) {
		t.Helper()
		got, err := ResolveOptions(argv, getenv)
		if err != nil || got != want {
			t.Fatalf("got %+v %v, want %+v", got, err, want)
		}
	}

	fails(nil, env(), `HUEMCP_HTTP_TOKEN is not set`)
	fails(nil, env("HUEMCP_HTTP_TOKEN", "   "), `HUEMCP_HTTP_TOKEN is not set`)
	fails(nil, env("HUEMCP_HTTP_TOKEN", "short"), `too short`)
	// JavaScript counts UTF-16 units: eight emoji are sixteen.
	gives(nil, env("HUEMCP_HTTP_TOKEN", "😀😀😀😀😀😀😀😀"), Options{"127.0.0.1", 4830, "😀😀😀😀😀😀😀😀"})

	gives(nil, env("HUEMCP_HTTP_TOKEN", token), Options{"127.0.0.1", 4830, token})
	gives(nil, env("HUEMCP_HTTP_TOKEN", token, "HUEMCP_HTTP_HOST", "0.0.0.0", "HUEMCP_HTTP_PORT", "9000"), Options{"0.0.0.0", 9000, token})
	gives([]string{"--host", "192.168.1.5", "--port=9001"}, env("HUEMCP_HTTP_TOKEN", token, "HUEMCP_HTTP_PORT", "9000"), Options{"192.168.1.5", 9001, token})
	fails([]string{"--port", "http"}, env("HUEMCP_HTTP_TOKEN", token), `Invalid port`)
	fails([]string{"--port", "70000"}, env("HUEMCP_HTTP_TOKEN", token), `Invalid port: 70000`)
	fails([]string{"--port", "-1"}, env("HUEMCP_HTTP_TOKEN", token), `Invalid port`)
	fails([]string{"--token", "x"}, env("HUEMCP_HTTP_TOKEN", token), `Unknown option for serve: --token`)
	fails([]string{"--host"}, env("HUEMCP_HTTP_TOKEN", token), `--host needs a value`)
	gives([]string{"--port", "0"}, env("HUEMCP_HTTP_TOKEN", token), Options{"127.0.0.1", 0, token})
}

func TestEveryPathAnswers401WithoutTheToken(t *testing.T) {
	f := start(t, 1000)
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for _, auth := range []string{"", "Bearer wrong-token-0123456789", token} {
		r := f.rpc(t, list, "Authorization", auth)
		if r.status != 401 || r.header.Get("WWW-Authenticate") != "Bearer" ||
			r.body != `{"jsonrpc":"2.0","error":{"code":-32000,"message":"Unauthorized"},"id":null}` {
			t.Fatalf("auth %q: %d %s", auth, r.status, r.body)
		}
	}
	if r := f.do(t, http.MethodGet, "/anything", "", nil); r.status != 401 {
		t.Fatalf("status %d", r.status)
	}
	if !strings.Contains(f.logs.String(), `WARN: HTTP request refused: bad or missing token {"from":"127.0.0.1","method":"GET","path":"/anything"}`) {
		t.Fatalf("log %s", f.logs.String())
	}
	if strings.Contains(f.logs.String(), token) {
		t.Fatal("the token is in the log")
	}
}

func TestHealthAndRefusedPathsAndMethods(t *testing.T) {
	f := start(t, 1000)
	health := f.do(t, http.MethodGet, "/health", "", nil)
	if health.status != 200 || health.body != `{"status":"ok"}` || health.header.Get("Content-Type") != "application/json" {
		t.Fatalf("health %d %s", health.status, health.body)
	}
	if head := f.do(t, http.MethodHead, "/health?x=1", "", nil); head.status != 200 {
		t.Fatalf("head %d", head.status)
	}
	auth := map[string]string{"Authorization": "Bearer " + token}
	if r := f.do(t, http.MethodGet, "/other", "", auth); r.status != 404 {
		t.Fatalf("other %d", r.status)
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		r := f.do(t, method, "/mcp", "", auth)
		if r.status != 405 || r.header.Get("Allow") != "POST" {
			t.Fatalf("%s %d", method, r.status)
		}
	}
	// Dot segments resolve as in Node's URL parser.
	if r := f.do(t, http.MethodGet, "/x/../health", "", nil); r.status != 200 {
		t.Fatalf("dot segments %d", r.status)
	}
}

func TestOnePOSTIsEnoughAndTheAnswerIsPlainJSON(t *testing.T) {
	f := start(t, 1000)
	r := f.rpc(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"get_home","arguments":{}}}`)
	if r.status != 200 || !strings.HasPrefix(r.header.Get("Content-Type"), "application/json") || r.header.Get("Mcp-Session-Id") != "" {
		t.Fatalf("%d %v", r.status, r.header)
	}
	if id := jsv.AsObject(r.decoded).Get("id"); id != 7.0 {
		t.Fatalf("id %v", id)
	}
	if text := resultText(t, r); !strings.HasPrefix(text, "Rooms:\n- Гостиная [partly on]") {
		t.Fatalf("text %q", text)
	}
	if !strings.HasPrefix(r.body, `{"result":{"content":[{"type":"text","text":"Rooms:`) || !strings.HasSuffix(r.body, `"jsonrpc":"2.0","id":7}`) {
		t.Fatalf("body %s", r.body)
	}
}

func TestToolsAndCalls(t *testing.T) {
	f := start(t, 1000)
	r := f.rpc(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools, _ := jsv.AsObject(jsv.AsObject(r.decoded).Get("result")).Get("tools").([]any)
	var names []string
	for _, tool := range tools {
		names = append(names, jsv.AsObject(tool).Get("name").(string))
	}
	if got := strings.Join(names, ","); got != "list_lights,set_light_state,list_zones,update_zone,list_rooms,update_room,get_home,set_light,activate_scene" {
		t.Fatalf("tools %s", got)
	}

	done := f.rpc(t, call("set_light", `{"target":"гостиная","brightness":40}`))
	if text := resultText(t, done); text != `OK: room "Гостиная" — on, brightness 40%.` {
		t.Fatalf("text %q", text)
	}
	if c := f.bridge.LastCall(); c.Path != "/groups/1/action" || jsv.Stringify(c.Body, "") != `{"on":true,"bri":102}` {
		t.Fatalf("call %+v", c)
	}

	scene := f.rpc(t, call("activate_scene", `{"scene":"Отдых"}`))
	if !isError(scene) || !strings.HasPrefix(resultText(t, scene), `Error: "Отдых" fits more than one scene`) {
		t.Fatalf("scene %s", scene.body)
	}

	for _, name := range []string{"discover_bridge", "complete_bridge_setup", "nope"} {
		setup := f.rpc(t, call(name, `{}`))
		if !isError(setup) || resultText(t, setup) != "Error: Unknown tool: "+name {
			t.Fatalf("%s: %s", name, setup.body)
		}
	}

	rooms := f.rpc(t, call("list_rooms", `{}`))
	want := "{\n  \"1\": {\n    \"name\": \"Гостиная\",\n    \"type\": \"Room\",\n    \"class\": \"Living room\",\n    \"lights\": [\n      \"1\",\n      \"2\",\n      \"3\"\n    ]\n  },"
	if text := resultText(t, rooms); !strings.HasPrefix(text, want) || !strings.HasSuffix(text, "\n  }\n}") {
		t.Fatalf("rooms %q", text)
	}

	update := f.rpc(t, call("update_room", `{"room_id":"1","on":false}`))
	if resultText(t, update) != "✅ Room 1 updated successfully" {
		t.Fatalf("update %s", update.body)
	}
	if c := f.bridge.LastCall(); c.Path != "/groups/1/action" || jsv.Stringify(c.Body, "") != `{"on":false}` {
		t.Fatalf("call %+v", c)
	}

	// Arguments go to the bridge as they came, as in the Node version.
	odd := f.rpc(t, call("set_light_state", `{"light_id":{"a":1},"on":null,"brightness":"x"}`))
	if resultText(t, odd) != "✅ Light [object Object] updated successfully" {
		t.Fatalf("odd %s", odd.body)
	}
	if c := f.bridge.LastCall(); c.Path != "/lights/%5Bobject%20Object%5D/state" || jsv.Stringify(c.Body, "") != `{"on":null,"bri":"x"}` {
		t.Fatalf("call %+v", c)
	}

	missing := f.rpc(t, call("update_zone", `{"on":true}`))
	if resultText(t, missing) != "Error: zone_id is required" {
		t.Fatalf("missing %s", missing.body)
	}
	noArgs := f.rpc(t, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"set_light_state"}}`)
	if resultText(t, noArgs) != "Error: Cannot destructure property 'light_id' of 'args' as it is undefined." {
		t.Fatalf("no args %s", noArgs.body)
	}
	if !strings.Contains(f.logs.String(), `INFO: Tool call {"tool":"set_light","ms":`) ||
		!strings.Contains(f.logs.String(), `ERROR: Tool execution error {"tool":"activate_scene","error":"\"Отдых\" fits more than one scene`) {
		t.Fatalf("log %s", f.logs.String())
	}
}

// The answers below are the Node SDK's, recorded from the Node version.
func TestProtocolEdges(t *testing.T) {
	f := start(t, 1000)
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	cases := []struct {
		name   string
		body   string
		extra  []string
		status int
		want   string
	}{
		{"no accept", list, []string{"Accept", ""}, 406, `{"jsonrpc":"2.0","error":{"code":-32000,"message":"Not Acceptable: Client must accept both application/json and text/event-stream"},"id":null}`},
		{"json only", list, []string{"Accept", "application/json"}, 406, ""},
		{"any", list, []string{"Accept", "*/*"}, 406, ""},
		{"no content type", list, []string{"Content-Type", ""}, 415, `{"jsonrpc":"2.0","error":{"code":-32000,"message":"Unsupported Media Type: Content-Type must be application/json"},"id":null}`},
		{"text", list, []string{"Content-Type", "text/plain"}, 415, ""},
		{"charset", `{"jsonrpc":"2.0","id":"a","method":"ping"}`, []string{"Content-Type", "Application/JSON; charset=utf-8"}, 200, `{"result":{},"jsonrpc":"2.0","id":"a"}`},
		{"bad json", "{x", nil, 400, `{"jsonrpc":"2.0","error":{"code":-32700,"message":"Parse error: Invalid JSON"},"id":null}`},
		{"empty", "", nil, 400, `{"jsonrpc":"2.0","error":{"code":-32700,"message":"Parse error: Invalid JSON"},"id":null}`},
		{"not json-rpc", `{"foo":1}`, nil, 400, `{"jsonrpc":"2.0","error":{"code":-32700,"message":"Parse error: Invalid JSON-RPC message"},"id":null}`},
		{"float id", `{"jsonrpc":"2.0","id":1.5,"method":"ping"}`, nil, 400, ""},
		{"extra key", `{"jsonrpc":"2.0","id":1,"method":"ping","x":1}`, nil, 400, ""},
		{"params array", `{"jsonrpc":"2.0","id":1,"method":"ping","params":[]}`, nil, 400, ""},
		{"notification", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil, 202, ""},
		{"response", `{"jsonrpc":"2.0","id":1,"result":{}}`, nil, 202, ""},
		{"empty batch", `[]`, nil, 202, ""},
		{"batch", `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"ping"}]`, nil, 200, `[{"result":{},"jsonrpc":"2.0","id":1},{"result":{},"jsonrpc":"2.0","id":2}]`},
		{"batch of one", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, nil, 200, `{"result":{},"jsonrpc":"2.0","id":1}`},
		{"notification and request", `[{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":"z","method":"ping"}]`, nil, 200, `{"result":{},"jsonrpc":"2.0","id":"z"}`},
		{"init", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`, nil, 200,
			`{"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"huemcp","version":"1.2.3"}},"jsonrpc":"2.0","id":1}`},
		{"init unknown version", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`, nil, 200,
			`{"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"huemcp","version":"1.2.3"}},"jsonrpc":"2.0","id":1}`},
		{"init in batch", `[{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}},{"jsonrpc":"2.0","id":2,"method":"ping"}]`, nil, 400,
			`{"jsonrpc":"2.0","error":{"code":-32600,"message":"Invalid Request: Only one initialization request is allowed"},"id":null}`},
		{"init bad", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, nil, 200,
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"[\n  {\n    \"expected\": \"object\",\n    \"code\": \"invalid_type\",\n    \"path\": [\n      \"params\",\n      \"capabilities\"\n    ],\n    \"message\": \"Invalid input: expected object, received undefined\"\n  },\n  {\n    \"expected\": \"object\",\n    \"code\": \"invalid_type\",\n    \"path\": [\n      \"params\",\n      \"clientInfo\"\n    ],\n    \"message\": \"Invalid input: expected object, received undefined\"\n  }\n]"}}`},
		{"bad protocol header", list, []string{"Mcp-Protocol-Version", "1999-01-01"}, 400,
			`{"jsonrpc":"2.0","error":{"code":-32000,"message":"Bad Request: Unsupported protocol version: 1999-01-01 (supported versions: 2025-11-25, 2025-06-18, 2025-03-26, 2024-11-05, 2024-10-07)"},"id":null}`},
		{"good protocol header", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, []string{"Mcp-Protocol-Version", "2025-06-18"}, 200, `{"result":{},"jsonrpc":"2.0","id":1}`},
		{"unknown method", `{"jsonrpc":"2.0","id":3,"method":"resources/list"}`, nil, 200, `{"jsonrpc":"2.0","id":3,"error":{"code":-32601,"message":"Method not found"}}`},
		{"call without params", `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, nil, 200,
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"[\n  {\n    \"expected\": \"object\",\n    \"code\": \"invalid_type\",\n    \"path\": [\n      \"params\"\n    ],\n    \"message\": \"Invalid input: expected object, received undefined\"\n  }\n]"}}`},
		{"call with bad name and arguments", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":null,"arguments":"x"}}`, nil, 200,
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"[\n  {\n    \"expected\": \"string\",\n    \"code\": \"invalid_type\",\n    \"path\": [\n      \"params\",\n      \"name\"\n    ],\n    \"message\": \"Invalid input: expected string, received null\"\n  },\n  {\n    \"expected\": \"record\",\n    \"code\": \"invalid_type\",\n    \"path\": [\n      \"params\",\n      \"arguments\"\n    ],\n    \"message\": \"Invalid input: expected record, received string\"\n  }\n]"}}`},
		{"list with bad cursor", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"cursor":5}}`, nil, 200,
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"[\n  {\n    \"expected\": \"string\",\n    \"code\": \"invalid_type\",\n    \"path\": [\n      \"params\",\n      \"cursor\"\n    ],\n    \"message\": \"Invalid input: expected string, received number\"\n  }\n]"}}`},
	}
	for _, c := range cases {
		r := f.rpc(t, c.body, c.extra...)
		if r.status != c.status || (c.want != "" && r.body != c.want) {
			t.Errorf("%s: %d %s\nwant %d %s", c.name, r.status, r.body, c.status, c.want)
		}
	}
}

func TestForeignHostOnLoopbackIsRefused(t *testing.T) {
	f := start(t, 1000)
	req, _ := http.NewRequest(http.MethodPost, f.baseURL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	for k, v := range mcpHeaders() {
		req.Header.Set(k, v)
	}
	req.Host = "attacker.example"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

// A reverse proxy on the same machine that rewrites Host to the upstream
// address (Caddy: header_up Host {upstream_hostport}) gets through.
func TestProxyThatRewritesHostIsServed(t *testing.T) {
	f := start(t, 1000)
	for _, host := range []string{strings.TrimPrefix(f.baseURL, "http://"), "localhost:4830", "[::1]:4830"} {
		req, _ := http.NewRequest(http.MethodPost, f.baseURL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		for k, v := range mcpHeaders() {
			req.Header.Set(k, v)
		}
		req.Host = host
		req.Header.Set("X-Forwarded-Host", "lights.example.lan")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("Host %s: status %d", host, resp.StatusCode)
		}
	}
}

func TestTooLargeBody(t *testing.T) {
	f := start(t, 1000)
	r := f.rpc(t, `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"_meta":{"x":"`+strings.Repeat("a", maxRequestBodySize)+`"}}}`)
	if r.status != 413 || r.body != `{"jsonrpc":"2.0","error":{"code":-32000,"message":"Payload Too Large: Request body must not exceed 4194304 bytes"},"id":null}` {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

func TestSlowFirstRequestIsTakenByWarmUp(t *testing.T) {
	f := start(t, 300)
	get := call("get_home", `{}`)

	// Without a warm-up the slow request is the tool call's own and times out.
	f.bridge.SlowNext(800 * time.Millisecond)
	if text := resultText(t, f.rpc(t, get)); !regexp.MustCompile(`did not answer within 300 ms`).MatchString(text) {
		t.Fatalf("text %q", text)
	}

	// With one, the tool call waits for it and then gets a fast bridge.
	time.Sleep(900 * time.Millisecond)
	f.bridge.SlowNext(800 * time.Millisecond)
	started := time.Now()
	warm := f.app.StartWarmUp(WarmUpTimeoutMs)
	answer := f.rpc(t, get)
	if isError(answer) || !strings.HasPrefix(resultText(t, answer), "Rooms:") {
		t.Fatalf("answer %s", answer.body)
	}
	if time.Since(started) < 700*time.Millisecond {
		t.Fatal("the call should have waited for the warm-up")
	}
	if r := <-warm; r.Err != nil || r.Lights != 7 {
		t.Fatalf("warm-up %+v", r)
	}

	// A warm-up that fails does not take the calls down with it.
	f.bridge.SetHang(true)
	_, err := f.app.WarmUp(200)
	if err == nil || !regexp.MustCompile(`did not answer within 200 ms`).MatchString(err.Error()) {
		t.Fatalf("warm-up error %v", err)
	}
	f.bridge.SetHang(false)
	if text := resultText(t, f.rpc(t, get)); !strings.HasPrefix(text, "Rooms:") {
		t.Fatalf("text %q", text)
	}
}

func TestTimeoutFromEnv(t *testing.T) {
	for in, want := range map[string]float64{"": 5000, "300": 300, " 300 ": 300, "0": 5000, "-5": 5000, "abc": 5000, "1e3": 1000, "300.5": 300.5, "Infinity": 5000} {
		if got := TimeoutFromEnv(func(string) string { return in }); got != want {
			t.Errorf("HUE_TIMEOUT_MS=%q gives %v, want %v", in, got, want)
		}
	}
}

func TestListenErrorReadsLikeNode(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	_, err = Listen(Options{Host: "127.0.0.1", Port: port})
	if err == nil || !regexp.MustCompile(`^listen EADDRINUSE: address already in use 127\.0\.0\.1:\d+$`).MatchString(err.Error()) {
		t.Fatalf("got %v", err)
	}
}
