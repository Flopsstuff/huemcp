package home_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Flopsstuff/huemcp/go/internal/fakebridge"
	"github.com/Flopsstuff/huemcp/go/internal/home"
	"github.com/Flopsstuff/huemcp/go/internal/hue"
	"github.com/Flopsstuff/huemcp/go/internal/jsv"
)

var (
	bridge *fakebridge.Bridge
	client *hue.Client
)

func TestMain(m *testing.M) {
	var err error
	bridge, err = fakebridge.Start()
	if err != nil {
		panic(err)
	}
	client = hue.NewClient(bridge.Address, fakebridge.APIKey, 1000)
	code := m.Run()
	bridge.Close()
	if code != 0 {
		panic("tests failed")
	}
}

func fresh(t *testing.T) {
	t.Helper()
	bridge.Reset()
}

func args(kv ...any) *jsv.Object { return jsv.O(kv...) }

func setLight(t *testing.T, kv ...any) (string, error) {
	t.Helper()
	return home.SetLight(client, args(kv...))
}

func activateScene(t *testing.T, kv ...any) (string, error) {
	t.Helper()
	return home.ActivateScene(client, args(kv...))
}

func ok(t *testing.T) func(string, error) string {
	return func(reply string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return reply
	}
}

func fails(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error matching %q", pattern)
	}
	if !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("error %q does not match %q", err.Error(), pattern)
	}
}

func failsWith(t *testing.T, err error, message string) {
	t.Helper()
	if err == nil || err.Error() != message {
		t.Fatalf("expected error %q, got %v", message, err)
	}
}

func lastCall(t *testing.T, path, body string) {
	t.Helper()
	call := bridge.LastCall()
	if call.Path != path || jsv.Stringify(call.Body, "") != body {
		t.Fatalf("last call %s %s, want %s %s", call.Path, jsv.Stringify(call.Body, ""), path, body)
	}
}

func noCalls(t *testing.T) {
	t.Helper()
	if n := len(bridge.Calls()); n != 0 {
		t.Fatalf("%d calls reached the bridge", n)
	}
}

// The expected values are what the Node version's normalizeName returns.
func TestNormalizeName(t *testing.T) {
	for in, want := range map[string]string{
		"  ГОСТИНАЯ. ":          "гостиная",
		"Тёплый   белый":        "теплый белый",
		"«Первый этаж»":         "первый этаж",
		"Living-Room":           "living room",
		"ЁЛКА":                  "елка",
		"е\u0308лка":            "елка", // decomposed ё composes under NFKC
		"Ｋｉｔｃｈｅｎ":               "kitchen",
		"ﬁre":                   "fire",
		"ΟΔΟΣ":                  "οδος",
		"İstanbul":              "i stanbul",
		"ǅemal":                 "džemal",
		"ß":                     "ß",
		"Ⅻ":                     "xii",
		"①②":                    "12",
		"Кухня №2":              "кухня no2",
		"\u00a0Bad\u2003room\t": "bad room",
	} {
		if got := home.NormalizeName(in); got != want {
			t.Errorf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGetHome(t *testing.T) {
	fresh(t)
	got := ok(t)(home.GetHome(client))
	want := strings.Join([]string{
		"Rooms:",
		"- Гостиная [partly on]: Торшер 60%, Потолок off, Лента 100%. Scenes: Отдых, Яркий",
		"- Спальня [off]: Ночник unreachable, Спальня. Scenes: Отдых",
		"- Кабинет [on]: Кабинет 50%",
		"Zones:",
		"- Первый этаж [partly on]: Торшер, Потолок, Лента, Кабинет. Scenes: Вечер",
		"Lights without a room: Гирлянда off",
		"Scenes without a room: Кино",
	}, "\n")
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestEmptyHome(t *testing.T) {
	fresh(t)
	bridge.SetHome(jsv.O("lights", jsv.NewObject(), "groups", jsv.NewObject(), "scenes", jsv.NewObject()))
	got, err := home.GetHome(client)
	if err != nil || got != "The bridge has no lights, rooms or zones." {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestRoomByNameBrightnessTurnsItOn(t *testing.T) {
	fresh(t)
	reply := ok(t)(setLight(t, "target", "гостиная", "brightness", 40.0))
	lastCall(t, "/groups/1/action", `{"on":true,"bri":102}`)
	if reply != `OK: room "Гостиная" — on, brightness 40%.` {
		t.Fatalf("reply %q", reply)
	}
}

func TestLightByNameColorByRussianName(t *testing.T) {
	fresh(t)
	ok(t)(setLight(t, "target", "ТОРШЕР", "color", "Красный"))
	lastCall(t, "/lights/1/state", `{"on":true,"xy":[0.7006,0.2993]}`)
}

func TestColorTableMatchesNode(t *testing.T) {
	// Computed with the Node version's rgbToXy.
	want := map[string]string{
		"red": "[0.7006,0.2993]", "orange": "[0.6211,0.3667]", "yellow": "[0.4877,0.4797]",
		"lime": "[0.3158,0.6253]", "green": "[0.1724,0.7468]", "turquoise": "[0.1595,0.4998]",
		"cyan": "[0.1466,0.2533]", "blue": "[0.1355,0.0399]", "purple": "[0.2205,0.0789]",
		"lavender": "[0.2733,0.1785]", "magenta": "[0.4625,0.19]", "pink": "[0.5048,0.2527]",
	}
	for name, xy := range want {
		fresh(t)
		ok(t)(setLight(t, "target", "Лента", "color", name))
		lastCall(t, "/lights/3/state", `{"on":true,"xy":`+xy+`}`)
	}
}

func TestWhites(t *testing.T) {
	fresh(t)
	ok(t)(setLight(t, "target", "Потолок", "color", "warm white"))
	lastCall(t, "/lights/2/state", `{"on":true,"ct":370}`)

	ok(t)(setLight(t, "target", "Лента", "color", "холодный белый"))
	lastCall(t, "/lights/3/state", `{"on":true,"xy":[0.3127,0.329]}`)
}

func TestColorForLampWithoutOneIsRefused(t *testing.T) {
	fresh(t)
	_, err := setLight(t, "target", "Потолок", "color", "red")
	fails(t, err, `cannot show red: no lamp there has color`)
	_, err = setLight(t, "target", "Гирлянда", "color", "white")
	fails(t, err, `no lamp there has adjustable white or color`)
	noCalls(t)
}

func TestUnknownColorListsKnownOnes(t *testing.T) {
	fresh(t)
	_, err := setLight(t, "target", "Торшер", "color", "серобуромалиновый")
	failsWith(t, err, `Unknown color "серобуромалиновый". Use one of: red, orange, yellow, lime, green, turquoise, cyan, blue, purple, lavender, magenta, pink, warm white, white, cool white.`)
}

func TestSharedNameAndKind(t *testing.T) {
	fresh(t)
	_, err := setLight(t, "target", "спальня", "on", true)
	failsWith(t, err, `"спальня" fits more than one: room "Спальня", light "Спальня". Repeat with the full name, and with "kind" if a room, zone and light share it.`)
	noCalls(t)

	ok(t)(setLight(t, "target", "спальня", "kind", "light", "on", true))
	lastCall(t, "/lights/5/state", `{"on":true}`)
	ok(t)(setLight(t, "target", "спальня", "kind", "ROOM", "on", true))
	lastCall(t, "/groups/2/action", `{"on":true}`)
}

func TestRoomAndItsOnlyLampAreOneTarget(t *testing.T) {
	fresh(t)
	ok(t)(setLight(t, "target", "кабинет", "on", false))
	lastCall(t, "/groups/3/action", `{"on":false}`)
}

func TestPartOfExactlyOneName(t *testing.T) {
	fresh(t)
	ok(t)(setLight(t, "target", "торш", "on", false))
	lastCall(t, "/lights/1/state", `{"on":false}`)

	_, err := setLight(t, "target", "т", "on", false)
	fails(t, err, `fits more than one`)
}

func TestUnknownNameListsWhatThereIs(t *testing.T) {
	fresh(t)
	_, err := setLight(t, "target", "Балкон", "on", true)
	failsWith(t, err, `No room, zone or light is called "Балкон". Available rooms: Гостиная, Спальня, Кабинет; `+
		"zones: Первый этаж; lights: Торшер, Потолок, Лента, Ночник, Спальня, Кабинет, Гирлянда.")
}

func TestAllLights(t *testing.T) {
	fresh(t)
	ok(t)(setLight(t, "target", "all", "on", false))
	lastCall(t, "/groups/0/action", `{"on":false}`)
	reply := ok(t)(setLight(t, "target", "Весь свет", "on", false))
	lastCall(t, "/groups/0/action", `{"on":false}`)
	if !strings.HasPrefix(reply, "OK: all lights — off.") {
		t.Fatalf("reply %q", reply)
	}
}

func TestRelativeChange(t *testing.T) {
	fresh(t)
	ok(t)(setLight(t, "target", "Гостиная", "brightness_delta", -15.0))
	lastCall(t, "/groups/1/action", `{"bri_inc":-38}`)

	_, err := setLight(t, "target", "Потолок", "brightness_delta", 20.0)
	fails(t, err, `Light "Потолок" is off`)

	ok(t)(setLight(t, "target", "Потолок", "on", true, "brightness_delta", 20.0))
	lastCall(t, "/lights/2/state", `{"on":true,"bri_inc":51}`)

	reply := ok(t)(setLight(t, "target", "Торшер", "brightness_delta", -0.3))
	lastCall(t, "/lights/1/state", `{"bri_inc":-1}`)
	if reply != `OK: light "Торшер" — brightness 0%.` {
		t.Fatalf("reply %q", reply)
	}
}

func TestOffAndInvalidCombinations(t *testing.T) {
	fresh(t)
	ok(t)(setLight(t, "target", "Торшер", "brightness", 0.0))
	lastCall(t, "/lights/1/state", `{"on":false}`)

	_, err := setLight(t, "target", "Торшер", "on", false, "brightness", 50.0)
	fails(t, err, `cannot be combined`)
	_, err = setLight(t, "target", "Торшер", "brightness", 50.0, "brightness_delta", 5.0)
	fails(t, err, `not both`)
	_, err = setLight(t, "target", "Торшер")
	fails(t, err, `Nothing to change`)
	_, err = setLight(t, "target", "Торшер", "brightness", 150.0)
	failsWith(t, err, `brightness must be a number from 0 to 100.`)
	_, err = setLight(t, "target", "Торшер", "brightness", "40")
	failsWith(t, err, `brightness must be a number from 0 to 100.`)
	_, err = setLight(t, "on", true)
	failsWith(t, err, `target is required.`)
	_, err = setLight(t, "target", "  ", "on", true)
	failsWith(t, err, `target must be a non-empty string.`)
	_, err = setLight(t, "target", "Торшер", "on", "yes")
	failsWith(t, err, `on must be true or false.`)
	_, err = setLight(t, "target", "Торшер", "on", true, "kind", "lamp")
	failsWith(t, err, `kind must be "room", "zone" or "light".`)
	_, err = setLight(t, "target", "Торшер", "brightness_delta", 0.0)
	failsWith(t, err, `brightness_delta is 0, which changes nothing.`)
	_, err = setLight(t, "target", "...", "on", true)
	failsWith(t, err, `The name is empty.`)
	ok(t)(setLight(t, "target", "Торшер", "on", nil, "brightness", 33.3))
	lastCall(t, "/lights/1/state", `{"on":true,"bri":85}`)
}

func TestUnreachableLampIsMentioned(t *testing.T) {
	fresh(t)
	single := ok(t)(setLight(t, "target", "Ночник", "on", true))
	if !strings.Contains(single, "But it does not answer the bridge") {
		t.Fatalf("reply %q", single)
	}
	room := ok(t)(setLight(t, "target", "Спальня", "kind", "room", "on", true))
	if !strings.HasSuffix(room, " Not answering the bridge: Ночник.") {
		t.Fatalf("reply %q", room)
	}
}

func TestBridgeErrorReachesCaller(t *testing.T) {
	fresh(t)
	bridge.Respond(func(path string, _ *jsv.Object) []any {
		return []any{
			jsv.O("success", jsv.O(path+"/on", true)),
			jsv.O("error", jsv.O("type", 6, "address", path+"/bri", "description", "parameter, bri, not available")),
		}
	})
	_, err := setLight(t, "target", "Гирлянда", "brightness", 50.0)
	failsWith(t, err, `Only partly applied. Changed: on. Failed: parameter, bri, not available`)
}

func TestSceneByNameWithinRoom(t *testing.T) {
	fresh(t)
	reply := ok(t)(activateScene(t, "scene", "отдых", "room", "гостиная"))
	lastCall(t, "/groups/1/action", `{"scene":"a1"}`)
	if reply != `OK: scene "Отдых" in "Гостиная" is on.` {
		t.Fatalf("reply %q", reply)
	}
}

func TestSceneNameOfSeveralRoomsAsksForRoom(t *testing.T) {
	fresh(t)
	_, err := activateScene(t, "scene", "Отдых")
	failsWith(t, err, `"Отдых" fits more than one scene: "Отдых" in "Гостиная", "Отдых" in "Спальня". Repeat with "room".`)
	noCalls(t)
}

func TestUniqueSceneAndZoneScene(t *testing.T) {
	fresh(t)
	ok(t)(activateScene(t, "scene", "вечер"))
	lastCall(t, "/groups/4/action", `{"scene":"z1"}`)
}

func TestNewerOfTwoScenesWithOneName(t *testing.T) {
	fresh(t)
	ok(t)(activateScene(t, "scene", "Яркий"))
	lastCall(t, "/groups/1/action", `{"scene":"a3"}`)
}

func TestSceneWithoutRoomAndScratchScene(t *testing.T) {
	fresh(t)
	reply := ok(t)(activateScene(t, "scene", "кино"))
	lastCall(t, "/groups/0/action", `{"scene":"l2"}`)
	if reply != `OK: scene "Кино" is on.` {
		t.Fatalf("reply %q", reply)
	}
	_, err := activateScene(t, "scene", "Old scene")
	fails(t, err, `No scene is called "Old scene"`)
}

func TestUnknownSceneListsScenes(t *testing.T) {
	fresh(t)
	_, err := activateScene(t, "scene", "Дискотека")
	failsWith(t, err, `No scene is called "Дискотека". Available: Гостиная: Отдых, Яркий; Спальня: Отдых; Первый этаж: Вечер; no room: Кино.`)
	_, err = activateScene(t, "scene", "Вечер", "room", "Спальня")
	failsWith(t, err, `No scene is called "Вечер" in room "Спальня". Available: Отдых.`)
	_, err = activateScene(t, "scene", "Отдых", "room", "Торшер")
	fails(t, err, `No room or zone is called "Торшер"`)
	_, err = activateScene(t, "room", "Гостиная")
	failsWith(t, err, `scene is required.`)
}

func TestSeveralScenesWithDifferentNames(t *testing.T) {
	fresh(t)
	_, err := activateScene(t, "scene", "о")
	failsWith(t, err, `"о" fits more than one scene: "Отдых" in "Гостиная", "Отдых" in "Спальня", "Кино". Repeat with the full scene name.`)
}
