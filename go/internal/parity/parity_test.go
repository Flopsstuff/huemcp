// Package parity runs the Node and the Go server side by side against one
// fake bridge and checks that they answer every request alike: the status,
// the headers a client reads, the body, and the changes the bridge received.
//
// It needs node and the Node build (yarn build) in the repository; without
// them it is skipped, unless HUEMCP_PARITY=1 asks for it, as CI does.
// HUEMCP_PARITY_BINARY names a ready Go binary to test instead of building
// one, such as the ARMv6 build on a machine that runs it.
package parity

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Flopsstuff/huemcp/go/internal/fakebridge"
	"github.com/Flopsstuff/huemcp/go/internal/jsv"
)

const token = "parity-token-0123456789abcdef"

var repo = filepath.Join("..", "..", "..")

type instance struct {
	name string
	url  string
	cmd  *exec.Cmd
}

var listening = regexp.MustCompile(`Hue MCP server listening \{"url":"(http://[^"]+)/mcp"\}`)

// launch starts a server and waits until it listens and its warm-up is over.
func launch(t *testing.T, name string, command []string, bridge *fakebridge.Bridge) *instance {
	t.Helper()
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = repo
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HUE_BRIDGE_IP=" + bridge.Address,
		"HUE_API_KEY=" + fakebridge.APIKey,
		"HUEMCP_HTTP_TOKEN=" + token,
		"HUE_TIMEOUT_MS=500",
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	ready := make(chan string, 1)
	go func() {
		url := ""
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			if m := listening.FindStringSubmatch(line); m != nil {
				url = m[1]
			}
			if strings.Contains(line, "Hue Bridge answered") || strings.Contains(line, "did not answer at start") {
				ready <- url
			}
		}
	}()
	select {
	case url := <-ready:
		if url == "" {
			t.Fatalf("%s: warmed up before it listened", name)
		}
		return &instance{name: name, url: url, cmd: cmd}
	case <-time.After(60 * time.Second):
		t.Fatalf("%s did not start", name)
	}
	return nil
}

type request struct {
	name    string
	method  string
	path    string
	headers map[string]string
	body    string
	setup   func(*fakebridge.Bridge)
}

type outcome struct {
	status  int
	headers map[string]string
	body    string
	calls   []fakebridge.Call
}

var comparedHeaders = []string{"Content-Type", "WWW-Authenticate", "Allow", "Mcp-Session-Id"}

func send(t *testing.T, inst *instance, bridge *fakebridge.Bridge, r request) outcome {
	t.Helper()
	bridge.Reset()
	if r.setup != nil {
		r.setup(bridge)
	}
	var body io.Reader
	if r.body != "" {
		body = strings.NewReader(r.body)
	}
	method := r.method
	if method == "" {
		method = http.MethodPost
	}
	path := r.path
	if path == "" {
		path = "/mcp"
	}
	req, err := http.NewRequest(method, inst.url+path, body)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range r.headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: %s: %v", r.name, inst.name, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := outcome{status: resp.StatusCode, headers: map[string]string{}, body: string(raw), calls: bridge.Calls()}
	for _, h := range comparedHeaders {
		out.headers[h] = resp.Header.Get(h)
	}
	return out
}

// sameValue compares JSON values with numbers as numbers and keys in order.
func sameValue(a, b any) bool {
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		return ok && (x == y || math.Abs(x-y) < 1e-12)
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !sameValue(x[i], y[i]) {
				return false
			}
		}
		return true
	case *jsv.Object:
		y := jsv.AsObject(b)
		if y == nil || strings.Join(x.Keys(), ",") != strings.Join(y.Keys(), ",") {
			return false
		}
		for _, k := range x.Keys() {
			if !sameValue(x.Get(k), y.Get(k)) {
				return false
			}
		}
		return true
	}
	return a == b
}

func describeCalls(calls []fakebridge.Call) string {
	parts := make([]string, len(calls))
	for i, c := range calls {
		parts[i] = c.Path + " " + jsv.Stringify(c.Body, "")
	}
	return strings.Join(parts, "; ")
}

func compare(t *testing.T, r request, node, golang outcome) {
	t.Helper()
	if node.status != golang.status {
		t.Errorf("%s: status node %d, go %d", r.name, node.status, golang.status)
	}
	for _, h := range comparedHeaders {
		if node.headers[h] != golang.headers[h] {
			t.Errorf("%s: header %s node %q, go %q", r.name, h, node.headers[h], golang.headers[h])
		}
	}
	if node.body != golang.body {
		t.Errorf("%s: body\nnode %s\ngo   %s", r.name, node.body, golang.body)
	}
	same := len(node.calls) == len(golang.calls)
	for i := 0; same && i < len(node.calls); i++ {
		same = node.calls[i].Path == golang.calls[i].Path && sameValue(node.calls[i].Body, golang.calls[i].Body)
	}
	if !same {
		t.Errorf("%s: bridge calls\nnode %s\ngo   %s", r.name, describeCalls(node.calls), describeCalls(golang.calls))
	}
}

func packageVersion(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repo, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsv.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return jsv.AsObject(parsed).Get("version").(string)
}

func mcp(body string, extra ...string) request {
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
	return request{headers: h, body: body}
}

func named(name string, r request) request {
	r.name = name
	return r
}

func toolCall(name, args string) request {
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `"`
	if args != "" {
		body += `,"arguments":` + args
	}
	return mcp(body + `}}`)
}

func partialError(b *fakebridge.Bridge) {
	b.Respond(func(path string, _ *jsv.Object) []any {
		return []any{
			jsv.O("success", jsv.O(path+"/on", true)),
			jsv.O("error", jsv.O("type", 201, "address", path+"/bri", "description", "parameter, bri, is not modifiable. Device is set to off.")),
		}
	})
}

func errorsOnly(b *fakebridge.Bridge) {
	b.Respond(func(path string, _ *jsv.Object) []any {
		return []any{jsv.O("error", jsv.O("type", 6, "address", path+"/xy", "description", "parameter, xy, not available"))}
	})
}

func noLights(b *fakebridge.Bridge) {
	home := fakebridge.MakeHome()
	home.Set("lights", nil)
	b.SetHome(home)
}

func requests() []request {
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	auth := map[string]string{"Authorization": "Bearer " + token}

	rs := []request{
		// HTTP
		{name: "health", method: "GET", path: "/health"},
		{name: "health HEAD", method: "HEAD", path: "/health"},
		{name: "no token", method: "POST", path: "/mcp", body: list, headers: map[string]string{"Content-Type": "application/json"}},
		{name: "wrong token", method: "POST", path: "/mcp", body: list, headers: map[string]string{"Authorization": "Bearer wrong-token-0123456789"}},
		{name: "token without Bearer", method: "POST", path: "/mcp", body: list, headers: map[string]string{"Authorization": token}},
		{name: "no token, other path", method: "GET", path: "/anything"},
		{name: "no token, health POST", method: "POST", path: "/health"},
		{name: "other path", method: "GET", path: "/other", headers: auth},
		{name: "GET /mcp", method: "GET", path: "/mcp", headers: auth},
		{name: "DELETE /mcp", method: "DELETE", path: "/mcp", headers: auth},
		{name: "lower-case bearer", method: "GET", path: "/mcp", headers: map[string]string{"Authorization": "bearer   " + token}},
		{name: "query string", method: "GET", path: "/mcp?x=1", headers: auth},
		named("no Accept", mcp(list, "Accept", "")),
		named("Accept json only", mcp(list, "Accept", "application/json")),
		named("no Content-Type", mcp(list, "Content-Type", "")),
		named("Content-Type with charset", mcp(list, "Content-Type", "application/json; charset=utf-8")),
		named("Content-Type text", mcp(list, "Content-Type", "text/plain")),
		named("bad JSON", mcp("{x")),
		named("empty body", mcp("")),
		named("not JSON-RPC", mcp(`{"foo":1}`)),
		named("extra key", mcp(`{"jsonrpc":"2.0","id":1,"method":"ping","x":1}`)),
		named("float id", mcp(`{"jsonrpc":"2.0","id":1.5,"method":"ping"}`)),
		named("notification", mcp(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)),
		named("empty batch", mcp(`[]`)),
		named("batch", mcp(`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"tools/list"}]`)),
		named("batch of one", mcp(`[{"jsonrpc":"2.0","id":"x","method":"ping"}]`)),
		named("initialize", mcp(initialize)),
		named("initialize, old version", mcp(strings.Replace(initialize, "2025-06-18", "2024-11-05", 1))),
		named("initialize, unknown version", mcp(strings.Replace(initialize, "2025-06-18", "1999-01-01", 1))),
		named("initialize in a batch", mcp(`[`+initialize+`,{"jsonrpc":"2.0","id":2,"method":"ping"}]`)),
		named("initialize, bad params", mcp(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)),
		named("ping", mcp(`{"jsonrpc":"2.0","id":"a","method":"ping"}`)),
		named("unknown method", mcp(`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`)),
		named("bad protocol header", mcp(list, "Mcp-Protocol-Version", "1999-01-01")),
		named("good protocol header", mcp(list, "Mcp-Protocol-Version", "2025-06-18")),
		named("tools/list without initialize", mcp(list)),
		named("tools/list, bad cursor", mcp(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"cursor":5}}`)),
		named("tools/call without params", mcp(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`)),
		named("tools/call, bad name and arguments", mcp(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":null,"arguments":"x"}}`)),
		named("tools/call, arguments array", toolCall("get_home", `[1]`)),

		// Tools that succeed
		named("list_lights", toolCall("list_lights", `{}`)),
		named("list_zones", toolCall("list_zones", `{}`)),
		named("list_rooms", toolCall("list_rooms", ``)),
		named("set_light_state", toolCall("set_light_state", `{"light_id":"1","on":true,"brightness":100,"hue":1000,"saturation":200}`)),
		named("set_light_state, odd arguments", toolCall("set_light_state", `{"light_id":{"a":1},"on":null,"brightness":"x"}`)),
		named("set_light_state, numeric id", toolCall("set_light_state", `{"light_id":3,"on":false}`)),
		named("set_light_state, id stepping out", toolCall("set_light_state", `{"light_id":"../groups/0","on":false}`)),
		named("update_zone", toolCall("update_zone", `{"zone_id":"4","on":false}`)),
		named("update_room", toolCall("update_room", `{"room_id":"1","brightness":50}`)),
		named("get_home", toolCall("get_home", `{}`)),
		named("set_light room brightness", toolCall("set_light", `{"target":"гостиная","brightness":40}`)),
		named("set_light color", toolCall("set_light", `{"target":"ТОРШЕР","color":"Красный"}`)),
		named("set_light warm white", toolCall("set_light", `{"target":"Потолок","color":"warm white"}`)),
		named("set_light cool white as xy", toolCall("set_light", `{"target":"Лента","color":"холодный белый"}`)),
		named("set_light kind", toolCall("set_light", `{"target":"спальня","kind":"light","on":true}`)),
		named("set_light same lights", toolCall("set_light", `{"target":"кабинет","on":false}`)),
		named("set_light part of a name", toolCall("set_light", `{"target":"торш","on":false}`)),
		named("set_light all", toolCall("set_light", `{"target":"Весь свет","on":false}`)),
		named("set_light delta", toolCall("set_light", `{"target":"Гостиная","brightness_delta":-15}`)),
		named("set_light tiny delta", toolCall("set_light", `{"target":"Торшер","brightness_delta":-0.3}`)),
		named("set_light on and delta", toolCall("set_light", `{"target":"Потолок","on":true,"brightness_delta":20}`)),
		named("set_light brightness 0", toolCall("set_light", `{"target":"Торшер","brightness":0}`)),
		named("set_light fractional brightness", toolCall("set_light", `{"target":"Торшер","brightness":33.5}`)),
		named("set_light unreachable lamp", toolCall("set_light", `{"target":"Ночник","on":true}`)),
		named("set_light room with unreachable lamp", toolCall("set_light", `{"target":"Спальня","kind":"room","on":true}`)),
		named("activate_scene in room", toolCall("activate_scene", `{"scene":"отдых","room":"гостиная"}`)),
		named("activate_scene zone", toolCall("activate_scene", `{"scene":"вечер"}`)),
		named("activate_scene newer", toolCall("activate_scene", `{"scene":"Яркий"}`)),
		named("activate_scene without room", toolCall("activate_scene", `{"scene":"кино"}`)),

		// Errors
		named("unknown tool", toolCall("nope", `{}`)),
		named("setup tool", toolCall("discover_bridge", `{}`)),
		named("setup tool 2", toolCall("complete_bridge_setup", `{"bridge_ip":"1.2.3.4"}`)),
		named("no arguments for an id tool", toolCall("set_light_state", ``)),
		named("missing id", toolCall("update_zone", `{"on":true}`)),
		named("unknown name", toolCall("set_light", `{"target":"Балкон","on":true}`)),
		named("ambiguous name", toolCall("set_light", `{"target":"спальня","on":true}`)),
		named("ambiguous part", toolCall("set_light", `{"target":"т","on":false}`)),
		named("unknown color", toolCall("set_light", `{"target":"Торшер","color":"серобуромалиновый"}`)),
		named("color the lamp cannot show", toolCall("set_light", `{"target":"Потолок","color":"red"}`)),
		named("white the lamp cannot show", toolCall("set_light", `{"target":"Гирлянда","color":"white"}`)),
		named("off with brightness", toolCall("set_light", `{"target":"Торшер","on":false,"brightness":50}`)),
		named("brightness and delta", toolCall("set_light", `{"target":"Торшер","brightness":50,"brightness_delta":5}`)),
		named("nothing to change", toolCall("set_light", `{"target":"Торшер"}`)),
		named("brightness out of range", toolCall("set_light", `{"target":"Торшер","brightness":150}`)),
		named("brightness as text", toolCall("set_light", `{"target":"Торшер","brightness":"40"}`)),
		named("no target", toolCall("set_light", `{"on":true}`)),
		named("blank target", toolCall("set_light", `{"target":"  ","on":true}`)),
		named("bad kind", toolCall("set_light", `{"target":"Торшер","on":true,"kind":"lamp"}`)),
		named("on as text", toolCall("set_light", `{"target":"Торшер","on":"yes"}`)),
		named("delta 0", toolCall("set_light", `{"target":"Торшер","brightness_delta":0}`)),
		named("delta on a light that is off", toolCall("set_light", `{"target":"Потолок","brightness_delta":20}`)),
		named("empty name", toolCall("set_light", `{"target":"...","on":true}`)),
		named("set_light without arguments", toolCall("set_light", ``)),
		named("scene in several rooms", toolCall("activate_scene", `{"scene":"Отдых"}`)),
		named("scene ambiguous part", toolCall("activate_scene", `{"scene":"о"}`)),
		named("unknown scene", toolCall("activate_scene", `{"scene":"Дискотека"}`)),
		named("unknown scene in room", toolCall("activate_scene", `{"scene":"Вечер","room":"Спальня"}`)),
		named("scene, room that is a light", toolCall("activate_scene", `{"scene":"Отдых","room":"Торшер"}`)),
		named("scratch scene", toolCall("activate_scene", `{"scene":"Old scene"}`)),
		named("no scene", toolCall("activate_scene", `{"room":"Гостиная"}`)),
	}

	withSetup := func(name string, r request, setup func(*fakebridge.Bridge)) request {
		r.name = name
		r.setup = setup
		return r
	}
	rs = append(rs,
		withSetup("partial bridge error, set_light", toolCall("set_light", `{"target":"Гирлянда","brightness":50}`), partialError),
		withSetup("partial bridge error, set_light_state", toolCall("set_light_state", `{"light_id":"1","on":true,"brightness":100}`), partialError),
		withSetup("bridge errors only", toolCall("set_light", `{"target":"Лента","color":"red"}`), errorsOnly),
		withSetup("bridge GET error, get_home", toolCall("get_home", `{}`), noLights),
		withSetup("bridge GET error, list_lights", toolCall("list_lights", `{}`), noLights),
		withSetup("bridge timeout, get_home", toolCall("get_home", `{}`), func(b *fakebridge.Bridge) { b.SetHang(true) }),
		withSetup("bridge timeout, set_light_state", toolCall("set_light_state", `{"light_id":"1","on":true}`), func(b *fakebridge.Bridge) { b.SetHang(true) }),
	)
	return rs
}

func TestNodeAndGoAnswerAlike(t *testing.T) {
	required := os.Getenv("HUEMCP_PARITY") == "1"
	skip := func(reason string) {
		if required {
			t.Fatal(reason)
		}
		t.Skip(reason)
	}
	if _, err := exec.LookPath("node"); err != nil {
		skip("node is not installed")
	}
	if _, err := os.Stat(filepath.Join(repo, "dist", "index.js")); err != nil {
		skip("the Node build is missing: run yarn build")
	}

	binary := os.Getenv("HUEMCP_PARITY_BINARY")
	if binary == "" {
		binary = filepath.Join(t.TempDir(), "huemcp")
		build := exec.Command("go", "build", "-ldflags", "-X main.version="+packageVersion(t), "-o", binary, "./cmd/huemcp")
		build.Dir = filepath.Join(repo, "go")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
	}
	binary, _ = filepath.Abs(binary)

	bridge, err := fakebridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	node := launch(t, "node", []string{"node", "dist/index.js", "serve", "--port", "0"}, bridge)
	golang := launch(t, "go", []string{binary, "serve", "--port", "0"}, bridge)

	for _, r := range requests() {
		compare(t, r, send(t, node, bridge, r), send(t, golang, bridge, r))
	}

	// Last, as it takes the bridge away.
	bridge.Close()
	r := named("bridge unreachable", toolCall("get_home", `{}`))
	nodeOut, goOut := send(t, node, bridge, r), send(t, golang, bridge, r)
	compare(t, r, nodeOut, goOut)
	if !strings.Contains(goOut.body, "Cannot reach Hue Bridge at 127.0.0.1:") {
		t.Errorf("unexpected reply: %s", goOut.body)
	}
	fmt.Fprintf(os.Stderr, "parity: %d requests compared\n", len(requests())+1)
}
