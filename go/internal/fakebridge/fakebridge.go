// Package fakebridge is a stand-in for the Hue Bridge v1 API, enough for the
// tests: it serves a fixed home, records every PUT and answers the way the
// bridge does, with one success element per parameter. It serves the same
// home as server/fake-hue-bridge.ts.
package fakebridge

import (
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Flopsstuff/huemcp/go/internal/jsv"
)

const APIKey = "test-api-key-0123456789"

// homeJSON lists keys in the order the Node fake bridge builds them.
const homeJSON = `{
  "lights": {
    "1": {"name": "Торшер", "type": "Extended color light", "modelid": "TEST", "state": {"reachable": true, "on": true, "bri": 152, "xy": [0.4, 0.4], "ct": 300}},
    "2": {"name": "Потолок", "type": "Extended color light", "modelid": "TEST", "state": {"reachable": true, "on": false, "bri": 254, "ct": 366}},
    "3": {"name": "Лента", "type": "Extended color light", "modelid": "TEST", "state": {"reachable": true, "on": true, "bri": 254, "xy": [0.3, 0.3]}},
    "4": {"name": "Ночник", "type": "Extended color light", "modelid": "TEST", "state": {"reachable": false, "on": false, "bri": 1}},
    "5": {"name": "Спальня", "type": "Extended color light", "modelid": "TEST", "state": {"reachable": true, "on": false, "bri": 200, "xy": [0.4, 0.4], "ct": 300}},
    "6": {"name": "Кабинет", "type": "Extended color light", "modelid": "TEST", "state": {"reachable": true, "on": true, "bri": 127, "xy": [0.4, 0.4], "ct": 300}},
    "7": {"name": "Гирлянда", "type": "Extended color light", "modelid": "TEST", "state": {"reachable": true, "on": false}}
  },
  "groups": {
    "1": {"name": "Гостиная", "type": "Room", "class": "Living room", "lights": ["1", "2", "3"]},
    "2": {"name": "Спальня", "type": "Room", "class": "Bedroom", "lights": ["4", "5"]},
    "3": {"name": "Кабинет", "type": "Room", "class": "Office", "lights": ["6"]},
    "4": {"name": "Первый этаж", "type": "Zone", "class": "Downstairs", "lights": ["1", "2", "3", "6"]},
    "5": {"name": "TV area", "type": "Entertainment", "class": "TV", "lights": ["1"]}
  },
  "scenes": {
    "a1": {"name": "Отдых", "type": "GroupScene", "group": "1", "lights": ["1", "2", "3"], "recycle": false, "lastupdated": "2026-01-01T10:00:00"},
    "a2": {"name": "Яркий", "type": "GroupScene", "group": "1", "lights": ["1", "2", "3"], "recycle": false, "lastupdated": "2026-01-01T10:00:00"},
    "a3": {"name": "Яркий", "type": "GroupScene", "group": "1", "lights": ["1", "2", "3"], "recycle": false, "lastupdated": "2026-06-01T10:00:00"},
    "b1": {"name": "Отдых", "type": "GroupScene", "group": "2", "lights": ["4", "5"], "recycle": false, "lastupdated": "2026-01-01T10:00:00"},
    "z1": {"name": "Вечер", "type": "GroupScene", "group": "4", "lights": ["1", "2", "3", "6"], "recycle": false, "lastupdated": "2026-01-01T10:00:00"},
    "l1": {"name": "Old scene", "type": "LightScene", "lights": ["1"], "recycle": true, "lastupdated": "2020-01-01T10:00:00"},
    "l2": {"name": "Кино", "type": "LightScene", "lights": ["1", "3"], "recycle": false, "lastupdated": "2026-01-01T10:00:00"}
  }
}`

// MakeHome returns a fresh copy of the test home.
func MakeHome() *jsv.Object {
	home, err := jsv.Parse([]byte(homeJSON))
	if err != nil {
		panic(err)
	}
	return home.(*jsv.Object)
}

type Call struct {
	Path string
	Body *jsv.Object
}

type Bridge struct {
	// Address is "host:port", usable as the bridge IP.
	Address string

	mu       sync.Mutex
	home     *jsv.Object
	calls    []Call
	hang     bool
	slowNext time.Duration
	respond  func(path string, body *jsv.Object) []any

	server    *http.Server
	listener  net.Listener
	closed    chan struct{}
	closeOnce sync.Once
}

func Start() (*Bridge, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := &Bridge{Address: listener.Addr().String(), home: MakeHome(), listener: listener, closed: make(chan struct{})}
	b.server = &http.Server{Handler: http.HandlerFunc(b.serve)}
	go func() { _ = b.server.Serve(listener) }()
	return b, nil
}

// Close stops the bridge; closing it twice is harmless.
func (b *Bridge) Close() {
	b.closeOnce.Do(func() {
		close(b.closed)
		_ = b.server.Close()
	})
}

// Reset puts back the test home and forgets calls and special behaviour.
func (b *Bridge) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.home = MakeHome()
	b.calls = nil
	b.hang = false
	b.slowNext = 0
	b.respond = nil
}

// SetHome replaces the home the bridge serves.
func (b *Bridge) SetHome(home *jsv.Object) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.home = home
}

// Calls returns every PUT received.
func (b *Bridge) Calls() []Call {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Call(nil), b.calls...)
}

func (b *Bridge) LastCall() Call {
	calls := b.Calls()
	if len(calls) == 0 {
		return Call{}
	}
	return calls[len(calls)-1]
}

func (b *Bridge) ClearCalls() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = nil
}

// SetHang makes the bridge accept requests and never answer them.
func (b *Bridge) SetHang(hang bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hang = hang
}

// SlowNext delays the next request only: a board whose first request is slow.
func (b *Bridge) SlowNext(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.slowNext = d
}

// Respond sets the reply to PUTs, to answer them with errors; nil goes back
// to plain success.
func (b *Bridge) Respond(f func(path string, body *jsv.Object) []any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.respond = f
}

func (b *Bridge) serve(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	hang := b.hang
	delay := b.slowNext
	b.slowNext = 0
	b.mu.Unlock()

	if hang {
		select {
		case <-r.Context().Done():
		case <-b.closed:
		}
		return
	}

	raw, _ := io.ReadAll(r.Body)
	send := func(body any) {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, jsv.Stringify(body, ""))
	}

	prefix := "/api/" + APIKey
	uri := r.RequestURI
	if !strings.HasPrefix(uri, prefix+"/") {
		send([]any{jsv.O("error", jsv.O("type", 1, "address", "/", "description", "unauthorized user"))})
		return
	}
	path := uri[len(prefix):]

	send(b.reply(r.Method, path, raw))
}

// reply builds the answer under the lock; it is sent outside it, so that a
// slow request does not hold back the others.
func (b *Bridge) reply(method, path string, raw []byte) any {
	b.mu.Lock()
	defer b.mu.Unlock()

	if method == http.MethodGet {
		resource := b.home.Get(path[1:])
		if jsv.Truthy(resource) {
			return resource
		}
		return []any{jsv.O("error", jsv.O("type", 3, "address", path, "description", "resource, "+path+", not available"))}
	}

	text := string(raw)
	if text == "" {
		text = "{}"
	}
	parsed, err := jsv.Parse([]byte(text))
	body := jsv.AsObject(parsed)
	if err != nil || body == nil {
		body = jsv.NewObject()
	}
	b.calls = append(b.calls, Call{Path: path, Body: body})
	if b.respond != nil {
		if custom := b.respond(path, body); custom != nil {
			return custom
		}
	}
	items := []any{}
	for _, key := range body.Keys() {
		items = append(items, jsv.O("success", jsv.O(path+"/"+key, body.Get(key))))
	}
	return items
}
