// Package home holds the name-based tools: get_home, set_light and
// activate_scene.
//
// The id-based tools make the caller list lights or groups first and pass an
// id back. These take the name a person would say, so one call is enough for a
// voice assistant. A name that matches nothing, or more than one thing, is an
// error that lists the choices: the wrong lamp is worse than a second call.
package home

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"

	"github.com/Flopsstuff/huemcp/go/internal/hue"
	"github.com/Flopsstuff/huemcp/go/internal/jsv"
)

type Kind string

const (
	Room  Kind = "room"
	Zone  Kind = "zone"
	Light Kind = "light"
	All   Kind = "all"
)

const (
	allLightsGroup = "0"
	maxBri         = 254
)

type Target struct {
	Kind Kind
	// ID is the light id for a light, the group id otherwise ("0" for all lights).
	ID       string
	Name     string
	LightIDs []string
}

type Home struct {
	Lights *jsv.Object
	Groups *jsv.Object
	Scenes *jsv.Object
}

// ---------------------------------------------------------------------------
// Names
// ---------------------------------------------------------------------------

var (
	lowerRu    = cases.Lower(language.Russian)
	notLetters = regexp.MustCompile(`[^\p{L}\p{N}]+`)
)

// NormalizeName lowers the case, reads "ё" as "е" and drops punctuation and
// repeated spaces, so that "Гостиная", "гостиная " and "ГОСТИНАЯ." are one
// name.
func NormalizeName(value string) string {
	s := lowerRu.String(norm.NFKC.String(value))
	s = strings.ReplaceAll(s, "ё", "е")
	s = notLetters.ReplaceAllString(s, " ")
	return strings.Trim(s, " ")
}

var allAliases = func() map[string]bool {
	set := map[string]bool{}
	for _, alias := range []string{
		"all", "all lights", "everything", "everywhere", "home", "house", "whole home", "whole house",
		"все", "всё", "везде", "весь свет", "весь дом", "дом", "все лампы", "все светильники",
	} {
		set[NormalizeName(alias)] = true
	}
	return set
}()

var kindOrder = []Kind{Room, Zone, Light}

func kindIndex(k Kind) int {
	for i, kind := range kindOrder {
		if kind == k {
			return i
		}
	}
	return -1
}

func groupKind(group *jsv.Object) Kind {
	switch group.Get("type") {
	case "Room":
		return Room
	case "Zone":
		return Zone
	}
	return ""
}

func stringList(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, jsv.String(item))
	}
	return out
}

func listTargets(h *Home) []Target {
	var targets []Target
	for _, id := range h.Groups.Keys() {
		group := jsv.AsObject(h.Groups.Get(id))
		if kind := groupKind(group); kind != "" {
			targets = append(targets, Target{Kind: kind, ID: id, Name: jsv.String(group.Get("name")), LightIDs: stringList(group.Get("lights"))})
		}
	}
	for _, id := range h.Lights.Keys() {
		light := jsv.AsObject(h.Lights.Get(id))
		targets = append(targets, Target{Kind: Light, ID: id, Name: jsv.String(light.Get("name")), LightIDs: []string{id}})
	}
	sort.SliceStable(targets, func(i, j int) bool { return kindIndex(targets[i].Kind) < kindIndex(targets[j].Kind) })
	return targets
}

func label(t Target) string {
	if t.Kind == All {
		return "all lights"
	}
	return string(t.Kind) + " " + quote(t.Name)
}

func quote(s string) string { return `"` + s + `"` }

func sameLights(a, b Target) bool {
	if len(a.LightIDs) != len(b.LightIDs) {
		return false
	}
	ids := map[string]bool{}
	for _, id := range a.LightIDs {
		ids[id] = true
	}
	for _, id := range b.LightIDs {
		if !ids[id] {
			return false
		}
	}
	return true
}

func describeTargets(targets []Target) string {
	var parts []string
	for _, kind := range kindOrder {
		var names []string
		for _, t := range targets {
			if t.Kind == kind {
				names = append(names, t.Name)
			}
		}
		if len(names) > 0 {
			parts = append(parts, fmt.Sprintf("%ss: %s", kind, strings.Join(names, ", ")))
		}
	}
	return strings.Join(parts, "; ")
}

func hasKind(kinds []Kind, k Kind) bool {
	for _, kind := range kinds {
		if kind == k {
			return true
		}
	}
	return false
}

// ResolveTarget finds the room, zone or light a name refers to. An exact match
// wins; without one, a name that is part of exactly one target's name is
// accepted ("торшер" for "Торшер у дивана"). Anything else is an error with
// the choices. nil kinds allows every kind, "all" included.
func ResolveTarget(h *Home, query string, kinds []Kind) (Target, error) {
	wanted := NormalizeName(query)
	if wanted == "" {
		return Target{}, errors.New("The name is empty.")
	}

	allowAll := kinds == nil || hasKind(kinds, All)
	var candidates []Target
	for _, t := range listTargets(h) {
		if kinds == nil || hasKind(kinds, t.Kind) {
			candidates = append(candidates, t)
		}
	}

	pick := func(matches []Target) (*Target, error) {
		if len(matches) == 0 {
			return nil, nil
		}
		// A room that holds one lamp and that lamp may share a name: it is the
		// same set of lights either way, so there is nothing to ask about.
		same := true
		for _, m := range matches {
			if !sameLights(m, matches[0]) {
				same = false
				break
			}
		}
		if same {
			return &matches[0], nil
		}
		labels := make([]string, len(matches))
		for i, m := range matches {
			labels[i] = label(m)
		}
		hint := `, and with "kind" if a room, zone and light share it.`
		if len(kinds) == 1 {
			hint = "."
		}
		return nil, fmt.Errorf(`"%s" fits more than one: %s. Repeat with the full name%s`, query, strings.Join(labels, ", "), hint)
	}

	var exact, partial []Target
	for _, t := range candidates {
		name := NormalizeName(t.Name)
		if name == wanted {
			exact = append(exact, t)
		}
		if strings.Contains(name, wanted) {
			partial = append(partial, t)
		}
	}

	if t, err := pick(exact); t != nil || err != nil {
		return deref(t), err
	}
	if allowAll && allAliases[wanted] {
		return Target{Kind: All, ID: allLightsGroup, Name: "all lights", LightIDs: h.Lights.Keys()}, nil
	}
	if t, err := pick(partial); t != nil || err != nil {
		return deref(t), err
	}

	what := "room, zone or light"
	if kinds != nil {
		var names []string
		for _, k := range kinds {
			if k != All {
				names = append(names, string(k))
			}
		}
		what = strings.Join(names, " or ")
	}
	available := describeTargets(candidates)
	tail := "The bridge has none."
	if available != "" {
		tail = "Available " + available + "."
	}
	return Target{}, fmt.Errorf(`No %s is called "%s". %s`, what, query, tail)
}

func deref(t *Target) Target {
	if t == nil {
		return Target{}
	}
	return *t
}

// ---------------------------------------------------------------------------
// Colors
// ---------------------------------------------------------------------------

type colorDef struct {
	// name is given in the tool schema and echoed in replies.
	name    string
	aliases []string
	xy      [2]float64
	// ct is a mired color temperature, for the whites; 0 for the colors.
	ct float64
}

// rgbToXy converts sRGB to CIE xy with the Wide RGB D65 matrix from the Hue
// developer guide.
func rgbToXy(r, g, b float64) [2]float64 {
	linear := func(channel float64) float64 {
		c := channel / 255
		if c > 0.04045 {
			return math.Pow((c+0.055)/1.055, 2.4)
		}
		return c / 12.92
	}
	lr, lg, lb := linear(r), linear(g), linear(b)
	x := lr*0.664511 + lg*0.154324 + lb*0.162028
	y := lr*0.283881 + lg*0.668433 + lb*0.047685
	z := lr*0.000088 + lg*0.07231 + lb*0.986039
	sum := x + y + z
	return [2]float64{round4(x / sum), round4(y / sum)}
}

func round4(v float64) float64 { return jsv.Round(v*10000) / 10000 }

var colors = []colorDef{
	{name: "red", aliases: []string{"красный"}, xy: rgbToXy(255, 0, 0)},
	{name: "orange", aliases: []string{"оранжевый"}, xy: rgbToXy(255, 120, 0)},
	{name: "yellow", aliases: []string{"желтый"}, xy: rgbToXy(255, 220, 0)},
	{name: "lime", aliases: []string{"салатовый", "лаймовый"}, xy: rgbToXy(160, 255, 0)},
	{name: "green", aliases: []string{"зеленый"}, xy: rgbToXy(0, 255, 0)},
	{name: "turquoise", aliases: []string{"teal", "бирюзовый"}, xy: rgbToXy(0, 255, 170)},
	{name: "cyan", aliases: []string{"aqua", "light blue", "голубой"}, xy: rgbToXy(0, 200, 255)},
	{name: "blue", aliases: []string{"синий"}, xy: rgbToXy(0, 0, 255)},
	{name: "purple", aliases: []string{"violet", "фиолетовый"}, xy: rgbToXy(130, 0, 255)},
	{name: "lavender", aliases: []string{"lilac", "лавандовый", "сиреневый"}, xy: rgbToXy(180, 130, 255)},
	{name: "magenta", aliases: []string{"fuchsia", "пурпурный", "малиновый"}, xy: rgbToXy(255, 0, 200)},
	{name: "pink", aliases: []string{"розовый"}, xy: rgbToXy(255, 90, 160)},
	// Whites go out as a color temperature; xy is the same white for lamps that
	// have color but no temperature control.
	{
		name:    "warm white",
		aliases: []string{"warm", "warm_white", "теплый", "теплый белый", "теплый свет"},
		xy:      [2]float64{0.4599, 0.4106},
		ct:      370, // 2700 K
	},
	{
		name:    "white",
		aliases: []string{"neutral", "neutral white", "neutral_white", "белый", "нейтральный", "нейтральный белый"},
		xy:      [2]float64{0.3804, 0.3767},
		ct:      250, // 4000 K
	},
	{
		name: "cool white",
		aliases: []string{
			"cool", "cold", "cold white", "cool_white", "daylight",
			"холодный", "холодный белый", "холодный свет", "дневной", "дневной свет",
		},
		xy: [2]float64{0.3127, 0.329},
		ct: 153, // 6500 K
	},
}

// ColorNames lists the color names the set_light schema offers.
func ColorNames() []string {
	names := make([]string, len(colors))
	for i, c := range colors {
		names[i] = c.name
	}
	return names
}

func resolveColor(value string) (colorDef, error) {
	wanted := NormalizeName(value)
	for _, def := range colors {
		if NormalizeName(def.name) == wanted {
			return def, nil
		}
		for _, alias := range def.aliases {
			if NormalizeName(alias) == wanted {
				return def, nil
			}
		}
	}
	return colorDef{}, fmt.Errorf(`Unknown color "%s". Use one of: %s.`, value, strings.Join(ColorNames(), ", "))
}

// ---------------------------------------------------------------------------
// Reading the bridge
// ---------------------------------------------------------------------------

// LoadHome reads lights, groups and, if asked, scenes in parallel. The first
// failure to arrive is the one reported.
func LoadHome(client *hue.Client, withScenes bool) (*Home, error) {
	calls := []func() (any, error){client.ListLights, client.ListGroups}
	if withScenes {
		calls = append(calls, client.ListScenes)
	}
	results := make([]*jsv.Object, 3)
	var (
		wg       sync.WaitGroup
		once     sync.Once
		firstErr error
	)
	for i, call := range calls {
		wg.Add(1)
		go func(i int, call func() (any, error)) {
			defer wg.Done()
			defer func() {
				if p := recover(); p != nil {
					once.Do(func() { firstErr = fmt.Errorf("%v", p) })
				}
			}()
			data, err := call()
			if err != nil {
				once.Do(func() { firstErr = err })
				return
			}
			results[i] = asResource(data)
		}(i, call)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if results[2] == nil {
		results[2] = jsv.NewObject()
	}
	return &Home{Lights: results[0], Groups: results[1], Scenes: results[2]}, nil
}

// asResource takes a bridge resource as an object; the bridge sends nothing
// else for lights, groups and scenes.
func asResource(data any) *jsv.Object {
	if o := jsv.AsObject(data); o != nil {
		return o
	}
	return jsv.NewObject()
}

func lightState(light *jsv.Object) *jsv.Object { return jsv.AsObject(light.Get("state")) }

func percent(bri any) float64 {
	return jsv.Min(100, jsv.Max(1, jsv.Round(jsv.ToNumber(bri)/maxBri*100)))
}

func describeLightState(light *jsv.Object) string {
	state := lightState(light)
	if !jsv.Truthy(state.Get("reachable")) {
		return "unreachable"
	}
	if !jsv.Truthy(state.Get("on")) {
		return "off"
	}
	if jsv.IsUndefined(state.Get("bri")) {
		return "on"
	}
	return jsv.String(percent(state.Get("bri"))) + "%"
}

// groupState is "on", "partly on", "off", or "unreachable" when no lamp answers.
func groupState(lights []*jsv.Object) string {
	if len(lights) == 0 {
		return "empty"
	}
	reachable, on := 0, 0
	for _, light := range lights {
		state := lightState(light)
		if jsv.Truthy(state.Get("reachable")) {
			reachable++
			if jsv.Truthy(state.Get("on")) {
				on++
			}
		}
	}
	switch {
	case reachable == 0:
		return "unreachable"
	case on == 0:
		return "off"
	case on == reachable:
		return "on"
	}
	return "partly on"
}

// isOwnScene is false for a scene without a group that the bridge may
// recycle: that is an app's scratch copy, not one the person made, and it is
// neither listed nor matched by name.
func isOwnScene(scene *jsv.Object) bool {
	return !jsv.IsUndefined(scene.Get("group")) || scene.Get("recycle") == false
}

func uniqueNames(names []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, name := range names {
		key := NormalizeName(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out
}

func members(h *Home, ids []string) []*jsv.Object {
	var out []*jsv.Object
	for _, id := range ids {
		if light := jsv.AsObject(h.Lights.Get(id)); light != nil {
			out = append(out, light)
		}
	}
	return out
}

// FormatHome is the home as short text for a model's prompt: one line per
// room and zone. Rooms carry each lamp's state; zones repeat lamps that rooms
// already show, so they list names only.
func FormatHome(h *Home) string {
	scenesByGroup := map[string][]string{}
	var looseScenes []string
	for _, id := range h.Scenes.Keys() {
		scene := jsv.AsObject(h.Scenes.Get(id))
		if !isOwnScene(scene) {
			continue
		}
		name := jsv.String(scene.Get("name"))
		if group := scene.Get("group"); !jsv.IsUndefined(group) {
			key := jsv.String(group)
			scenesByGroup[key] = append(scenesByGroup[key], name)
		} else {
			looseScenes = append(looseScenes, name)
		}
	}

	var rooms, zones []string
	inRoom := map[string]bool{}

	for _, id := range h.Groups.Keys() {
		group := jsv.AsObject(h.Groups.Get(id))
		kind := groupKind(group)
		if kind == "" {
			continue
		}
		lightIDs := stringList(group.Get("lights"))
		lights := members(h, lightIDs)
		state := groupState(lights)
		showStates := kind == Room && (state == "on" || state == "partly on")
		hasUnreachable := false
		for _, light := range lights {
			if !jsv.Truthy(lightState(light).Get("reachable")) {
				hasUnreachable = true
			}
		}

		lamps := make([]string, len(lights))
		for i, light := range lights {
			name := jsv.String(light.Get("name"))
			switch {
			case showStates:
				lamps[i] = name + " " + describeLightState(light)
			// In a room that is off, only a lamp that does not answer is worth a word.
			case kind == Room && hasUnreachable && !jsv.Truthy(lightState(light).Get("reachable")):
				lamps[i] = name + " unreachable"
			default:
				lamps[i] = name
			}
		}

		scenes := uniqueNames(scenesByGroup[id])
		line := fmt.Sprintf("- %s [%s]", jsv.String(group.Get("name")), state)
		if len(lamps) > 0 {
			line += ": " + strings.Join(lamps, ", ")
		}
		if len(scenes) > 0 {
			line += ". Scenes: " + strings.Join(scenes, ", ")
		}

		if kind == Room {
			rooms = append(rooms, line)
			for _, lightID := range lightIDs {
				inRoom[lightID] = true
			}
		} else {
			zones = append(zones, line)
		}
	}

	var loose []string
	for _, id := range h.Lights.Keys() {
		if !inRoom[id] {
			light := jsv.AsObject(h.Lights.Get(id))
			loose = append(loose, jsv.String(light.Get("name"))+" "+describeLightState(light))
		}
	}

	var sections []string
	if len(rooms) > 0 {
		sections = append(sections, "Rooms:\n"+strings.Join(rooms, "\n"))
	}
	if len(zones) > 0 {
		sections = append(sections, "Zones:\n"+strings.Join(zones, "\n"))
	}
	if len(loose) > 0 {
		sections = append(sections, "Lights without a room: "+strings.Join(loose, ", "))
	}
	if len(looseScenes) > 0 {
		sections = append(sections, "Scenes without a room: "+strings.Join(uniqueNames(looseScenes), ", "))
	}
	if len(sections) == 0 {
		return "The bridge has no lights, rooms or zones."
	}
	return strings.Join(sections, "\n")
}

func GetHome(client *hue.Client) (string, error) {
	h, err := LoadHome(client, true)
	if err != nil {
		return "", err
	}
	return FormatHome(h), nil
}

// ---------------------------------------------------------------------------
// set_light
// ---------------------------------------------------------------------------

func optionalBoolean(value any, name string) (*bool, error) {
	if jsv.IsNullish(value) {
		return nil, nil
	}
	b, ok := value.(bool)
	if !ok {
		return nil, fmt.Errorf("%s must be true or false.", name)
	}
	return &b, nil
}

func optionalNumber(value any, name string, min, max float64) (*float64, error) {
	if jsv.IsNullish(value) {
		return nil, nil
	}
	f, ok := value.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < min || f > max {
		return nil, fmt.Errorf("%s must be a number from %s to %s.", name, jsv.String(min), jsv.String(max))
	}
	return &f, nil
}

func optionalString(value any, name string) (*string, error) {
	if jsv.IsNullish(value) {
		return nil, nil
	}
	s, ok := value.(string)
	if !ok || jsv.Trim(s) == "" {
		return nil, fmt.Errorf("%s must be a non-empty string.", name)
	}
	return &s, nil
}

var lowerRoot = cases.Lower(language.Und)

func parseKind(value any) ([]Kind, error) {
	kind, err := optionalString(value, "kind")
	if err != nil || kind == nil {
		return nil, err
	}
	switch k := Kind(lowerRoot.String(*kind)); k {
	case Room, Zone, Light:
		return []Kind{k}, nil
	}
	return nil, errors.New(`kind must be "room", "zone" or "light".`)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func sign(x float64) float64 {
	switch {
	case x > 0:
		return 1
	case x < 0:
		return -1
	}
	return x
}

// SetLight changes a room, zone or light found by name. args are the tool
// call's arguments.
func SetLight(client *hue.Client, args *jsv.Object) (string, error) {
	targetName, err := optionalString(args.Get("target"), "target")
	if err != nil {
		return "", err
	}
	if targetName == nil {
		return "", errors.New("target is required.")
	}
	on, err := optionalBoolean(args.Get("on"), "on")
	if err != nil {
		return "", err
	}
	brightness, err := optionalNumber(args.Get("brightness"), "brightness", 0, 100)
	if err != nil {
		return "", err
	}
	delta, err := optionalNumber(args.Get("brightness_delta"), "brightness_delta", -100, 100)
	if err != nil {
		return "", err
	}
	colorName, err := optionalString(args.Get("color"), "color")
	if err != nil {
		return "", err
	}
	kinds, err := parseKind(args.Get("kind"))
	if err != nil {
		return "", err
	}

	if on == nil && brightness == nil && delta == nil && colorName == nil {
		return "", errors.New("Nothing to change: give on, brightness, brightness_delta or color.")
	}
	if brightness != nil && delta != nil {
		return "", errors.New("Give brightness or brightness_delta, not both.")
	}
	if delta != nil && *delta == 0 {
		return "", errors.New("brightness_delta is 0, which changes nothing.")
	}
	// Brightness 0 means off: the bridge's lowest level still glows.
	turnOff := (on != nil && !*on) || (brightness != nil && *brightness == 0)
	if turnOff && ((on != nil && *on) || (brightness != nil && *brightness > 0) || delta != nil || colorName != nil) {
		return "", errors.New("Turning off cannot be combined with brightness or color in one call.")
	}
	var color *colorDef
	if colorName != nil {
		c, err := resolveColor(*colorName)
		if err != nil {
			return "", err
		}
		color = &c
	}

	h, err := LoadHome(client, false)
	if err != nil {
		return "", err
	}
	target, err := ResolveTarget(h, *targetName, kinds)
	if err != nil {
		return "", err
	}
	lights := members(h, target.LightIDs)

	state := jsv.NewObject()
	var done []string

	if turnOff {
		state.Set("on", false)
		done = append(done, "off")
	} else {
		anyOn := false
		for _, light := range lights {
			if jsv.Truthy(lightState(light).Get("on")) {
				anyOn = true
			}
		}

		if delta != nil && (on == nil || !*on) && !anyOn {
			return "", fmt.Errorf("%s is off, so there is no brightness to change. Turn it on first.", capitalize(label(target)))
		}
		// An absolute brightness or a color is a request to see it, so it turns
		// the lamp on; a relative change is not.
		if (on != nil && *on) || brightness != nil || color != nil {
			state.Set("on", true)
			done = append(done, "on")
		}
		if brightness != nil {
			state.Set("bri", jsv.Max(1, jsv.Round(*brightness/100*maxBri)))
			done = append(done, "brightness "+jsv.String(jsv.Round(*brightness))+"%")
		}
		if delta != nil {
			inc := jsv.Round(*delta / 100 * maxBri)
			if inc == 0 {
				inc = sign(*delta)
			}
			state.Set("bri_inc", inc)
			plus := ""
			if *delta > 0 {
				plus = "+"
			}
			done = append(done, "brightness "+plus+jsv.String(jsv.Round(*delta))+"%")
		}
		if color != nil {
			hasCt, hasXy := false, false
			for _, light := range lights {
				s := lightState(light)
				hasCt = hasCt || !jsv.IsUndefined(s.Get("ct"))
				hasXy = hasXy || !jsv.IsUndefined(s.Get("xy"))
			}
			switch {
			case color.ct != 0 && hasCt:
				state.Set("ct", color.ct)
			case hasXy:
				state.Set("xy", []any{color.xy[0], color.xy[1]})
			default:
				why := "no lamp there has color."
				if color.ct != 0 {
					why = "no lamp there has adjustable white or color."
				}
				return "", fmt.Errorf("%s cannot show %s: %s", capitalize(label(target)), color.name, why)
			}
			done = append(done, color.name)
		}
	}

	if target.Kind == Light {
		err = client.ChangeLight(target.ID, state)
	} else {
		err = client.ChangeGroup(target.ID, state)
	}
	if err != nil {
		return "", err
	}

	reply := fmt.Sprintf("OK: %s — %s.", label(target), strings.Join(done, ", "))

	// The bridge reports success for a lamp that has no power, so say it.
	var unreachable []string
	for _, light := range lights {
		if !jsv.Truthy(lightState(light).Get("reachable")) {
			unreachable = append(unreachable, jsv.String(light.Get("name")))
		}
	}
	switch {
	case len(unreachable) > 0 && len(unreachable) == len(lights):
		who := "none of its lamps"
		if len(lights) == 1 {
			who = "it does"
		}
		reply += fmt.Sprintf(" But %s not answer the bridge (no power?).", who)
	case len(unreachable) > 3:
		reply += fmt.Sprintf(" %d lamps there do not answer the bridge.", len(unreachable))
	case len(unreachable) > 0:
		reply += fmt.Sprintf(" Not answering the bridge: %s.", strings.Join(unreachable, ", "))
	}
	return reply, nil
}

// ---------------------------------------------------------------------------
// activate_scene
// ---------------------------------------------------------------------------

type sceneEntry struct {
	id          string
	name        string
	group       any // a string, or Undefined for a scene without a room
	lastupdated string
}

// ActivateScene recalls a scene found by name, within a room if one is given.
func ActivateScene(client *hue.Client, args *jsv.Object) (string, error) {
	sceneName, err := optionalString(args.Get("scene"), "scene")
	if err != nil {
		return "", err
	}
	if sceneName == nil {
		return "", errors.New("scene is required.")
	}
	roomName, err := optionalString(args.Get("room"), "room")
	if err != nil {
		return "", err
	}

	h, err := LoadHome(client, true)
	if err != nil {
		return "", err
	}
	var room *Target
	if roomName != nil {
		t, err := ResolveTarget(h, *roomName, []Kind{Room, Zone})
		if err != nil {
			return "", err
		}
		room = &t
	}

	groupName := func(groupID any) any {
		if jsv.IsUndefined(groupID) {
			return jsv.Undefined
		}
		return jsv.AsObject(h.Groups.Get(jsv.String(groupID))).Get("name")
	}

	var scenes []sceneEntry
	for _, id := range h.Scenes.Keys() {
		scene := jsv.AsObject(h.Scenes.Get(id))
		if !isOwnScene(scene) {
			continue
		}
		last := ""
		if v := scene.Get("lastupdated"); !jsv.IsNullish(v) {
			last = jsv.String(v)
		}
		entry := sceneEntry{id: id, name: jsv.String(scene.Get("name")), group: scene.Get("group"), lastupdated: last}
		if room != nil && entry.group != any(room.ID) {
			continue
		}
		scenes = append(scenes, entry)
	}

	wanted := NormalizeName(*sceneName)
	var matches []sceneEntry
	for _, s := range scenes {
		if NormalizeName(s.name) == wanted {
			matches = append(matches, s)
		}
	}
	if len(matches) == 0 {
		for _, s := range scenes {
			if strings.Contains(NormalizeName(s.name), wanted) {
				matches = append(matches, s)
			}
		}
	}

	where := ""
	if room != nil {
		where = " in " + label(*room)
	}

	if len(matches) == 0 {
		var available string
		if room != nil {
			names := make([]string, len(scenes))
			for i, s := range scenes {
				names[i] = s.name
			}
			available = strings.Join(uniqueNames(names), ", ")
		} else {
			available = describeScenes(scenes, groupName)
		}
		tail := "There are none."
		if available != "" {
			tail = "Available: " + available + "."
		}
		return "", fmt.Errorf(`No scene is called "%s"%s. %s`, *sceneName, where, tail)
	}

	// Scenes that differ in name or in room are a real choice. Two with one
	// name in one room cannot be told apart by the caller, so the newer is used.
	var order []string
	distinct := map[string]sceneEntry{}
	for _, s := range matches {
		group := ""
		if !jsv.IsNullish(s.group) {
			group = jsv.String(s.group)
		}
		key := group + "\x00" + NormalizeName(s.name)
		known, ok := distinct[key]
		if !ok {
			order = append(order, key)
		}
		if !ok || s.lastupdated > known.lastupdated {
			distinct[key] = s
		}
	}

	if len(order) > 1 {
		options := make([]string, len(order))
		names := map[string]bool{}
		for i, key := range order {
			s := distinct[key]
			if group := groupName(s.group); jsv.Truthy(group) {
				options[i] = fmt.Sprintf(`"%s" in "%s"`, s.name, jsv.String(group))
			} else {
				options[i] = quote(s.name)
			}
			names[NormalizeName(s.name)] = true
		}
		hint := "Repeat with the full scene name."
		if len(names) == 1 && room == nil {
			hint = `Repeat with "room".`
		}
		return "", fmt.Errorf(`"%s" fits more than one scene%s: %s. %s`, *sceneName, where, strings.Join(options, ", "), hint)
	}

	scene := distinct[order[0]]
	groupID := allLightsGroup
	if !jsv.IsNullish(scene.group) {
		groupID = jsv.String(scene.group)
	}
	if err := client.ChangeGroup(groupID, jsv.O("scene", scene.id)); err != nil {
		return "", err
	}

	in := ""
	if group := groupName(scene.group); jsv.Truthy(group) {
		in = fmt.Sprintf(` in "%s"`, jsv.String(group))
	}
	return fmt.Sprintf(`OK: scene "%s"%s is on.`, scene.name, in), nil
}

func describeScenes(scenes []sceneEntry, groupName func(any) any) string {
	var order []string
	byGroup := map[string][]string{}
	for _, s := range scenes {
		group := "no room"
		if g := groupName(s.group); !jsv.IsNullish(g) {
			group = jsv.String(g)
		}
		if _, ok := byGroup[group]; !ok {
			order = append(order, group)
		}
		byGroup[group] = append(byGroup[group], s.name)
	}
	parts := make([]string, len(order))
	for i, group := range order {
		parts[i] = group + ": " + strings.Join(uniqueNames(byGroup[group]), ", ")
	}
	return strings.Join(parts, "; ")
}
