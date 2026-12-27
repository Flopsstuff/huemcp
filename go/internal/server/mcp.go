package server

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"strings"
	"sync"

	"github.com/Flopsstuff/huemcp/go/internal/jsv"
	"github.com/Flopsstuff/huemcp/go/internal/tools"
)

// The MCP layer is written by hand rather than taken from the Go SDK: the
// clients were built against the Node SDK's stateless JSON mode, and this
// reproduces its answers (status codes, error texts, batch replies) where the
// Go SDK gives different ones.

const (
	latestProtocolVersion = "2025-11-25"
	maxRequestBodySize    = 4 * 1024 * 1024
	maxBatchSize          = 100
	maxSafeInteger        = 1<<53 - 1
)

var supportedProtocolVersions = []string{latestProtocolVersion, "2025-06-18", "2025-03-26", "2024-11-05", "2024-10-07"}

func isSupportedVersion(v string) bool {
	for _, s := range supportedProtocolVersions {
		if s == v {
			return true
		}
	}
	return false
}

// handleMCP answers a POST to /mcp that passed the token check.
func (h *Handler) handleMCP(w http.ResponseWriter, r *http.Request) {
	// A substring check, as in the Node SDK: Accept is a list.
	accept := strings.Join(r.Header.Values("Accept"), ", ")
	if !strings.Contains(accept, "application/json") || !strings.Contains(accept, "text/event-stream") {
		sendRPCError(w, http.StatusNotAcceptable, -32000, "Not Acceptable: Client must accept both application/json and text/event-stream", nil)
		return
	}
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		sendRPCError(w, http.StatusUnsupportedMediaType, -32000, "Unsupported Media Type: Content-Type must be application/json", nil)
		return
	}

	tooLarge := "Payload Too Large: Request body must not exceed 4194304 bytes"
	if r.ContentLength > maxRequestBodySize {
		sendRPCError(w, http.StatusRequestEntityTooLarge, -32000, tooLarge, nil)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodySize+1))
	if err == nil && len(raw) > maxRequestBodySize {
		sendRPCError(w, http.StatusRequestEntityTooLarge, -32000, tooLarge, nil)
		return
	}
	var parsed any
	if err == nil {
		text := strings.ToValidUTF8(string(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))), "\uFFFD")
		parsed, err = jsv.Parse([]byte(text))
	}
	if err != nil {
		sendRPCError(w, http.StatusBadRequest, -32700, "Parse error: Invalid JSON", nil)
		return
	}

	var messages []any
	if batch, ok := parsed.([]any); ok {
		if len(batch) > maxBatchSize {
			sendRPCError(w, http.StatusBadRequest, -32600, "Invalid Request: Batch must not exceed 100 messages", nil)
			return
		}
		messages = batch
	} else {
		messages = []any{parsed}
	}
	for _, m := range messages {
		if !isJSONRPCMessage(m) {
			sendRPCError(w, http.StatusBadRequest, -32700, "Parse error: Invalid JSON-RPC message", nil)
			return
		}
	}

	initialization := false
	for _, m := range messages {
		if isInitializeRequest(m) {
			initialization = true
		}
	}
	if initialization && len(messages) > 1 {
		sendRPCError(w, http.StatusBadRequest, -32600, "Invalid Request: Only one initialization request is allowed", nil)
		return
	}
	if !initialization {
		if values := r.Header.Values("Mcp-Protocol-Version"); len(values) > 0 {
			version := strings.Join(values, ", ")
			if !isSupportedVersion(version) {
				sendRPCError(w, http.StatusBadRequest, -32000,
					"Bad Request: Unsupported protocol version: "+version+" (supported versions: "+strings.Join(supportedProtocolVersions, ", ")+")", nil)
				return
			}
		}
	}

	var requests []*jsv.Object
	for _, m := range messages {
		if isJSONRPCRequest(m) {
			requests = append(requests, m.(*jsv.Object))
		}
	}
	// Notifications and responses only: nothing to answer.
	if len(requests) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	responses := make([]any, len(requests))
	var wg sync.WaitGroup
	for i, req := range requests {
		wg.Add(1)
		go func(i int, req *jsv.Object) {
			defer wg.Done()
			// A panic in a goroutine is not seen by ServeHTTP's recover and
			// would end the process.
			defer func() {
				if p := recover(); p != nil {
					h.log.Error("MCP request failed", jsv.O("error", fmt.Sprint(p)))
					responses[i] = errorResponse(req.Get("id"), -32603, "Internal error")
				}
			}()
			responses[i] = h.handleRequest(req)
		}(i, req)
	}
	wg.Wait()

	var body any = responses
	if len(responses) == 1 {
		body = responses[0]
	}
	sendJSON(w, http.StatusOK, body, nil)
}

func resultResponse(id, result any) *jsv.Object {
	return jsv.O("result", result, "jsonrpc", "2.0", "id", id)
}

func errorResponse(id any, code int, message string) *jsv.Object {
	return jsv.O("jsonrpc", "2.0", "id", id, "error", jsv.O("code", code, "message", message))
}

func (h *Handler) handleRequest(req *jsv.Object) *jsv.Object {
	id := req.Get("id")
	params := req.Get("params")

	switch req.Get("method").(string) {
	case "initialize":
		if issues := initializeIssues(params); len(issues) > 0 {
			return errorResponse(id, -32603, issuesMessage(issues))
		}
		version := jsv.AsObject(params).Get("protocolVersion").(string)
		if !isSupportedVersion(version) {
			version = latestProtocolVersion
		}
		return resultResponse(id, jsv.O(
			"protocolVersion", version,
			"capabilities", jsv.O("tools", jsv.NewObject()),
			"serverInfo", jsv.O("name", h.app.Name, "version", h.app.Version),
		))
	case "ping":
		return resultResponse(id, jsv.NewObject())
	case "tools/list":
		var issues []issue
		if cursor := jsv.AsObject(params).Get("cursor"); !jsv.IsUndefined(cursor) {
			if _, ok := cursor.(string); !ok {
				issues = append(issues, typeIssue("string", cursor, "params", "cursor"))
			}
		}
		if len(issues) > 0 {
			return errorResponse(id, -32603, issuesMessage(issues))
		}
		return resultResponse(id, jsv.O("tools", tools.Control()))
	case "tools/call":
		if issues := callIssues(params); len(issues) > 0 {
			return errorResponse(id, -32603, issuesMessage(issues))
		}
		p := jsv.AsObject(params)
		return resultResponse(id, h.app.CallTool(p.Get("name").(string), p.Get("arguments")))
	}
	return errorResponse(id, -32601, "Method not found")
}

// ---------------------------------------------------------------------------
// Message validation, after the Node SDK's schemas
// ---------------------------------------------------------------------------

// isPlainObject is what zod's object accepts: not null, not an array.
func isPlainObject(v any) bool { return jsv.AsObject(v) != nil }

func isSafeInteger(v any) bool {
	f, ok := v.(float64)
	return ok && f == math.Trunc(f) && math.Abs(f) <= maxSafeInteger
}

func isRequestID(v any) bool {
	_, isString := v.(string)
	return isString || isSafeInteger(v)
}

func onlyKeys(o *jsv.Object, allowed ...string) bool {
	for _, k := range o.Keys() {
		found := false
		for _, a := range allowed {
			if k == a {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func validParams(v any) bool {
	if jsv.IsUndefined(v) {
		return true
	}
	o := jsv.AsObject(v)
	if o == nil {
		return false
	}
	meta := o.Get("_meta")
	if jsv.IsUndefined(meta) {
		return true
	}
	m := jsv.AsObject(meta)
	if m == nil {
		return false
	}
	token := m.Get("progressToken")
	return jsv.IsUndefined(token) || isRequestID(token)
}

func isJSONRPCRequest(v any) bool {
	o := jsv.AsObject(v)
	if o == nil || !onlyKeys(o, "jsonrpc", "id", "method", "params") || o.Get("jsonrpc") != "2.0" {
		return false
	}
	_, isString := o.Get("method").(string)
	return isString && isRequestID(o.Get("id")) && validParams(o.Get("params"))
}

func isJSONRPCNotification(o *jsv.Object) bool {
	if !onlyKeys(o, "jsonrpc", "method", "params") {
		return false
	}
	_, isString := o.Get("method").(string)
	return isString && validParams(o.Get("params"))
}

func isJSONRPCResult(o *jsv.Object) bool {
	if !onlyKeys(o, "jsonrpc", "id", "result") || !isRequestID(o.Get("id")) {
		return false
	}
	result := jsv.AsObject(o.Get("result"))
	if result == nil {
		return false
	}
	meta := result.Get("_meta")
	return jsv.IsUndefined(meta) || isPlainObject(meta)
}

func isJSONRPCError(o *jsv.Object) bool {
	if !onlyKeys(o, "jsonrpc", "id", "error") {
		return false
	}
	if id := o.Get("id"); !jsv.IsUndefined(id) && !isRequestID(id) {
		return false
	}
	e := jsv.AsObject(o.Get("error"))
	if e == nil {
		return false
	}
	_, isString := e.Get("message").(string)
	return isString && isSafeInteger(e.Get("code"))
}

func isJSONRPCMessage(v any) bool {
	o := jsv.AsObject(v)
	if o == nil || o.Get("jsonrpc") != "2.0" {
		return false
	}
	return isJSONRPCRequest(o) || isJSONRPCNotification(o) || isJSONRPCResult(o) || isJSONRPCError(o)
}

func isInitializeRequest(v any) bool {
	o := jsv.AsObject(v)
	return o != nil && o.Get("method") == "initialize" && len(initializeIssues(o.Get("params"))) == 0
}

// issue is one entry of a zod error, which the Node SDK sends as the message
// of a request whose params do not fit.
type issue struct {
	expected string
	received string
	path     []any
}

func typeIssue(expected string, value any, path ...any) issue {
	return issue{expected: expected, received: jsv.TypeName(value), path: path}
}

func issuesMessage(issues []issue) string {
	list := make([]any, len(issues))
	for i, is := range issues {
		list[i] = jsv.O(
			"expected", is.expected,
			"code", "invalid_type",
			"path", is.path,
			"message", "Invalid input: expected "+is.expected+", received "+is.received,
		)
	}
	return jsv.Stringify(list, "  ")
}

func initializeIssues(params any) []issue {
	p := jsv.AsObject(params)
	if p == nil {
		return []issue{typeIssue("object", params, "params")}
	}
	var issues []issue
	if v := p.Get("protocolVersion"); !isString(v) {
		issues = append(issues, typeIssue("string", v, "params", "protocolVersion"))
	}
	if v := p.Get("capabilities"); !isPlainObject(v) {
		issues = append(issues, typeIssue("object", v, "params", "capabilities"))
	}
	info := p.Get("clientInfo")
	if o := jsv.AsObject(info); o == nil {
		issues = append(issues, typeIssue("object", info, "params", "clientInfo"))
	} else {
		for _, field := range []string{"name", "version"} {
			if v := o.Get(field); !isString(v) {
				issues = append(issues, typeIssue("string", v, "params", "clientInfo", field))
			}
		}
	}
	return issues
}

func callIssues(params any) []issue {
	p := jsv.AsObject(params)
	if p == nil {
		return []issue{typeIssue("object", params, "params")}
	}
	var issues []issue
	if v := p.Get("name"); !isString(v) {
		issues = append(issues, typeIssue("string", v, "params", "name"))
	}
	if v := p.Get("arguments"); !jsv.IsUndefined(v) && !isPlainObject(v) {
		issues = append(issues, typeIssue("record", v, "params", "arguments"))
	}
	return issues
}

func isString(v any) bool {
	_, ok := v.(string)
	return ok
}

// isJSONContentType parses the media type, as the Node SDK does, rather than
// matching a substring.
func isJSONContentType(header string) bool {
	if header == "application/json" {
		return true
	}
	essence := strings.ToLower(strings.TrimSpace(strings.SplitN(header, ";", 2)[0]))
	if essence != "application/json" {
		return false
	}
	if _, _, err := mime.ParseMediaType(header); err == nil {
		return true
	}
	return !strings.Contains(header[strings.Index(header, ";")+1:], ",")
}
