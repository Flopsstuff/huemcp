// Package hue is an HTTP client for the Philips Hue Bridge API v1.
package hue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/Flopsstuff/huemcp/go/internal/jsv"
)

const DefaultTimeoutMs = 5000

// Client talks to one bridge. Bridge replies are kept as jsv values: list
// tools print them back as they came, in the bridge's key order.
type Client struct {
	bridgeIP  string
	apiKey    string
	timeoutMs float64
	http      *http.Client
}

func NewClient(bridgeIP, apiKey string, timeoutMs float64) *Client {
	// No proxy from the environment: the bridge is on the local network, and
	// Node's fetch ignores HTTP_PROXY as well.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Client{bridgeIP: bridgeIP, apiKey: apiKey, timeoutMs: timeoutMs, http: &http.Client{Transport: transport}}
}

// request makes one request to the bridge. It fails on a timeout, on an
// unreachable bridge and on a reply that is not JSON. The API key is part of
// the URL, so no error built here may quote the URL, and the errors of
// net/http do.
func (c *Client) request(method, path string, body *jsv.Object) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(c.timeoutMs*float64(time.Millisecond)))
	defer cancel()

	var reader io.Reader
	if body != nil {
		reader = strings.NewReader(jsv.Stringify(body, ""))
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+c.bridgeIP+"/api/"+c.apiKey+path, reader)
	if err != nil {
		return nil, fmt.Errorf("Cannot reach Hue Bridge at %s: ERR_INVALID_URL", c.bridgeIP)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	// The deadline covers the whole exchange, the body included: a bridge that
	// accepts the connection and then stalls must not hang the tool call.
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, c.transportError(ctx, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, c.transportError(ctx, err)
	}

	data, err := jsv.Parse(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if err != nil {
		return nil, fmt.Errorf("Hue Bridge sent a reply that is not JSON (HTTP %d)", resp.StatusCode)
	}
	return data, nil
}

func (c *Client) transportError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("Hue Bridge at %s did not answer within %s ms", c.bridgeIP, jsv.String(c.timeoutMs))
	}
	return fmt.Errorf("Cannot reach Hue Bridge at %s: %s", c.bridgeIP, reason(err))
}

var errnoCodes = []struct {
	errno syscall.Errno
	code  string
}{
	{syscall.ECONNREFUSED, "ECONNREFUSED"},
	{syscall.ECONNRESET, "ECONNRESET"},
	{syscall.ECONNABORTED, "ECONNABORTED"},
	{syscall.EHOSTUNREACH, "EHOSTUNREACH"},
	{syscall.ENETUNREACH, "ENETUNREACH"},
	{syscall.EHOSTDOWN, "EHOSTDOWN"},
	{syscall.ENETDOWN, "ENETDOWN"},
	{syscall.ETIMEDOUT, "ETIMEDOUT"},
	{syscall.EPIPE, "EPIPE"},
	{syscall.EADDRNOTAVAIL, "EADDRNOTAVAIL"},
	{syscall.EACCES, "EACCES"},
	{syscall.EPERM, "EPERM"},
}

// reason names a network failure the way Node does (its error codes), and
// never with the URL that the errors of net/http carry.
func reason(err error) string {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsNotFound {
			return "ENOTFOUND"
		}
		return "EAI_AGAIN"
	}
	for _, e := range errnoCodes {
		if errors.Is(err, e.errno) {
			return e.code
		}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "UND_ERR_SOCKET"
	}
	var addrErr *net.AddrError
	if errors.As(err, &addrErr) {
		return "ERR_INVALID_URL"
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		var opErr *net.OpError
		if errors.As(urlErr.Err, &opErr) && opErr.Err != nil {
			return opErr.Err.Error()
		}
	}
	return "fetch failed"
}

func describeError(item any) string {
	desc := jsv.AsObject(jsv.AsObject(item).Get("error")).Get("description")
	if jsv.IsNullish(desc) {
		return "unknown Hue Bridge error"
	}
	return jsv.String(desc)
}

func hasError(item any) bool {
	return jsv.Truthy(jsv.AsObject(item).Get("error"))
}

func (c *Client) get(path string) (any, error) {
	data, err := c.request(http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	// A failed GET comes back as an array of errors in place of the resource.
	if items, ok := data.([]any); ok {
		var failed []string
		for _, item := range items {
			if hasError(item) {
				failed = append(failed, describeError(item))
			}
		}
		if len(failed) > 0 {
			return nil, errors.New(strings.Join(failed, "; "))
		}
	}
	return data, nil
}

// put checks every element of the reply: the bridge answers with one element
// per parameter, so a call that changed `on` and refused `bri` is a failure,
// and the message says which part went through.
func (c *Client) put(path string, body *jsv.Object) error {
	data, err := c.request(http.MethodPut, path, body)
	if err != nil {
		return err
	}
	items, ok := data.([]any)
	if !ok {
		return errors.New("Hue Bridge sent an unexpected reply to a state change")
	}

	var failed, applied []string
	for _, item := range items {
		if hasError(item) {
			failed = append(failed, describeError(item))
		}
	}
	if len(failed) == 0 {
		return nil
	}
	for _, item := range items {
		success := jsv.AsObject(item).Get("success")
		if !jsv.Truthy(success) {
			continue
		}
		var addresses []string
		switch s := success.(type) {
		case *jsv.Object:
			addresses = s.Keys()
		case []any:
			for i := range s {
				addresses = append(addresses, fmt.Sprint(i))
			}
		}
		for _, address := range addresses {
			applied = append(applied, address[strings.LastIndex(address, "/")+1:])
		}
	}

	message := strings.Join(failed, "; ")
	if len(applied) == 0 {
		return errors.New(message)
	}
	return fmt.Errorf("Only partly applied. Changed: %s. Failed: %s", strings.Join(applied, ", "), message)
}

func (c *Client) ListLights() (any, error) { return c.get("/lights") }

// ListGroups returns every group: rooms, zones and the other group types the
// bridge keeps.
func (c *Client) ListGroups() (any, error) { return c.get("/groups") }

func (c *Client) ListScenes() (any, error) { return c.get("/scenes") }

func (c *Client) ListZones() (any, error) { return c.filterGroups("Zone") }

func (c *Client) ListRooms() (any, error) { return c.filterGroups("Room") }

func (c *Client) filterGroups(kind string) (any, error) {
	groups, err := c.ListGroups()
	if err != nil {
		return nil, err
	}
	result := jsv.NewObject()
	add := func(id string, group any) {
		if t, ok := jsv.AsObject(group).Get("type").(string); ok && t == kind {
			result.Set(id, group)
		}
	}
	switch g := groups.(type) {
	case *jsv.Object:
		for _, id := range g.Keys() {
			add(id, g.Get(id))
		}
	case []any:
		for i, group := range g {
			add(fmt.Sprint(i), group)
		}
	}
	return result, nil
}

func (c *Client) ChangeLight(lightID string, state *jsv.Object) error {
	return c.put("/lights/"+jsv.EncodeURIComponent(lightID)+"/state", state)
}

// ChangeGroup changes a group; group "0" is the bridge's group of all lights.
func (c *Client) ChangeGroup(groupID string, action *jsv.Object) error {
	return c.put("/groups/"+jsv.EncodeURIComponent(groupID)+"/action", action)
}
