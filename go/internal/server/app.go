// Package server is `huemcp serve`: the MCP server over Streamable HTTP, for
// clients on the network. Stateless: every POST is answered on its own, so
// there is no session to open, keep alive or lose on restart.
package server

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/Flopsstuff/huemcp/go/internal/home"
	"github.com/Flopsstuff/huemcp/go/internal/hue"
	"github.com/Flopsstuff/huemcp/go/internal/jsv"
	"github.com/Flopsstuff/huemcp/go/internal/tools"
)

const WarmUpTimeoutMs = 30000

// Logger writes `[time] LEVEL: message {data}` lines, the Node format, to one
// writer (stderr for the service supervisor to collect).
type Logger struct {
	mu  sync.Mutex
	out io.Writer
}

func NewLogger(out io.Writer) *Logger { return &Logger{out: out} }

func (l *Logger) log(level, message string, data *jsv.Object) {
	line := fmt.Sprintf("[%s] %s: %s", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), level, message)
	if data != nil {
		line += " " + jsv.Stringify(data, "")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintln(l.out, line)
}

func (l *Logger) Info(message string, data *jsv.Object)  { l.log("INFO", message, data) }
func (l *Logger) Warn(message string, data *jsv.Object)  { l.log("WARN", message, data) }
func (l *Logger) Error(message string, data *jsv.Object) { l.log("ERROR", message, data) }

// BridgeConfig is the bridge address and key; the Go build reads them from
// the environment only.
type BridgeConfig struct {
	BridgeIP string
	APIKey   string
}

func BridgeConfigFromEnv(getenv func(string) string) (BridgeConfig, error) {
	ip, key := getenv("HUE_BRIDGE_IP"), getenv("HUE_API_KEY")
	if ip == "" || key == "" {
		return BridgeConfig{}, errors.New("Hue Bridge is not configured. Set HUE_BRIDGE_IP and HUE_API_KEY, then start again.")
	}
	return BridgeConfig{BridgeIP: ip, APIKey: key}, nil
}

// TimeoutFromEnv is HUE_TIMEOUT_MS when it is a positive number, else the default.
func TimeoutFromEnv(getenv func(string) string) float64 {
	value := jsv.StringToNumber(getenv("HUE_TIMEOUT_MS"))
	if value > 0 && value < 1e12 {
		return value
	}
	return hue.DefaultTimeoutMs
}

// App runs the tools against one bridge.
type App struct {
	Name, Version string

	config BridgeConfig
	client *hue.Client
	log    *Logger

	mu sync.Mutex
	// warm is closed when the warm-up request is over; closed from the start
	// if there was none.
	warm chan struct{}
}

func NewApp(config BridgeConfig, timeoutMs float64, version string, log *Logger) *App {
	if log == nil {
		log = NewLogger(os.Stderr)
	}
	warm := make(chan struct{})
	close(warm)
	return &App{
		Name:    "huemcp",
		Version: version,
		config:  config,
		client:  hue.NewClient(config.BridgeIP, config.APIKey, timeoutMs),
		log:     log,
		warm:    warm,
	}
}

// WarmResult is the outcome of the warm-up: the number of lights, or why the
// bridge did not answer.
type WarmResult struct {
	Lights int
	Err    error
}

// StartWarmUp makes the process's first request to the bridge, with a timeout
// of its own; the number of lights doubles as a start-up check of the address
// and the key. Tool calls that arrive meanwhile wait for it instead of racing
// it: on a small board Node's first request took 6-8 s, longer than the
// timeout of a tool call. The wait is in place when this returns.
func (a *App) StartWarmUp(timeoutMs float64) <-chan WarmResult {
	done := make(chan struct{})
	a.mu.Lock()
	a.warm = done
	a.mu.Unlock()

	result := make(chan WarmResult, 1)
	go func() {
		// Whether it worked or not, the calls go on afterwards and report for
		// themselves.
		defer close(done)
		lights, err := hue.NewClient(a.config.BridgeIP, a.config.APIKey, timeoutMs).ListLights()
		r := WarmResult{Err: err}
		switch l := lights.(type) {
		case *jsv.Object:
			r.Lights = l.Len()
		case []any:
			r.Lights = len(l)
		}
		result <- r
	}()
	return result
}

// WarmUp runs the warm-up and waits for it.
func (a *App) WarmUp(timeoutMs float64) (int, error) {
	r := <-a.StartWarmUp(timeoutMs)
	return r.Lights, r.Err
}

func (a *App) waitWarm() {
	a.mu.Lock()
	warm := a.warm
	a.mu.Unlock()
	<-warm
}

func textResult(text string, isError bool) *jsv.Object {
	result := jsv.O("content", []any{jsv.O("type", "text", "text", text)})
	if isError {
		result.Set("isError", true)
	}
	return result
}

// dataResult prints a bridge resource as the Node version does:
// JSON.stringify(data, null, 2), or the string itself.
func dataResult(data any) *jsv.Object {
	if s, ok := data.(string); ok {
		return textResult(s, false)
	}
	return textResult(jsv.Stringify(data, "  "), false)
}

// CallTool runs one tool. args is Undefined when the call had no arguments.
// A failing tool is a result with isError, not a protocol error.
func (a *App) CallTool(name string, args any) *jsv.Object {
	a.waitWarm()
	started := time.Now()
	defer func() {
		a.log.Info("Tool call", jsv.O("tool", name, "ms", int(time.Since(started).Milliseconds())))
	}()

	result, err := a.callTool(name, args)
	if err != nil {
		a.log.Error("Tool execution error", jsv.O("tool", name, "error", err.Error()))
		return textResult("Error: "+err.Error(), true)
	}
	return result
}

func (a *App) callTool(name string, args any) (*jsv.Object, error) {
	for _, setup := range tools.Setup {
		if name == setup {
			return nil, fmt.Errorf("Unknown tool: %s", name)
		}
	}

	switch name {
	case "list_lights":
		return listResult(a.client.ListLights())
	case "list_zones":
		return listResult(a.client.ListZones())
	case "list_rooms":
		return listResult(a.client.ListRooms())
	case "set_light_state":
		return a.changeState(args, "light_id", "Light", a.client.ChangeLight)
	case "update_zone":
		return a.changeState(args, "zone_id", "Zone", a.client.ChangeGroup)
	case "update_room":
		return a.changeState(args, "room_id", "Room", a.client.ChangeGroup)
	case "get_home":
		text, err := home.GetHome(a.client)
		return textOrError(text, err)
	case "set_light":
		text, err := home.SetLight(a.client, argsObject(args))
		return textOrError(text, err)
	case "activate_scene":
		text, err := home.ActivateScene(a.client, argsObject(args))
		return textOrError(text, err)
	}
	return nil, fmt.Errorf("Unknown tool: %s", name)
}

func argsObject(args any) *jsv.Object {
	if o := jsv.AsObject(args); o != nil {
		return o
	}
	return jsv.NewObject()
}

func listResult(data any, err error) (*jsv.Object, error) {
	if err != nil {
		return nil, err
	}
	return dataResult(data), nil
}

func textOrError(text string, err error) (*jsv.Object, error) {
	if err != nil {
		return nil, err
	}
	return textResult(text, false), nil
}

// changeState is set_light_state, update_zone and update_room: the arguments
// go to the bridge as they came, renamed to the bridge's parameters.
func (a *App) changeState(args any, idName, what string, change func(string, *jsv.Object) error) (*jsv.Object, error) {
	o := jsv.AsObject(args)
	if o == nil {
		return nil, fmt.Errorf("Cannot destructure property '%s' of 'args' as it is undefined.", idName)
	}
	id := o.Get(idName)
	if !jsv.Truthy(id) {
		return nil, fmt.Errorf("%s is required", idName)
	}

	state := jsv.NewObject()
	for _, p := range [][2]string{{"on", "on"}, {"brightness", "bri"}, {"hue", "hue"}, {"saturation", "sat"}} {
		if v := o.Get(p[0]); !jsv.IsUndefined(v) {
			state.Set(p[1], v)
		}
	}
	if err := change(jsv.String(id), state); err != nil {
		return nil, err
	}
	return textResult(fmt.Sprintf("✅ %s %s updated successfully", what, jsv.String(id)), false), nil
}
