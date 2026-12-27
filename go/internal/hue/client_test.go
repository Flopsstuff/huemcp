package hue_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Flopsstuff/huemcp/go/internal/fakebridge"
	"github.com/Flopsstuff/huemcp/go/internal/hue"
	"github.com/Flopsstuff/huemcp/go/internal/jsv"
)

func setup(t *testing.T) (*fakebridge.Bridge, *hue.Client) {
	t.Helper()
	bridge, err := fakebridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.Close)
	return bridge, hue.NewClient(bridge.Address, fakebridge.APIKey, 300)
}

func mustMatch(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error matching %q, got none", pattern)
	}
	if !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("error %q does not match %q", err.Error(), pattern)
	}
}

func keys(t *testing.T, v any) string {
	t.Helper()
	return strings.Join(jsv.AsObject(v).Keys(), ",")
}

func TestListsLightsRoomsZonesAndScenes(t *testing.T) {
	_, client := setup(t)
	lights, err := client.ListLights()
	if err != nil {
		t.Fatal(err)
	}
	if name := jsv.AsObject(jsv.AsObject(lights).Get("1")).Get("name"); name != "Торшер" {
		t.Fatalf("light 1 is %v", name)
	}
	rooms, _ := client.ListRooms()
	if got := keys(t, rooms); got != "1,2,3" {
		t.Fatalf("rooms %s", got)
	}
	zones, _ := client.ListZones()
	if got := keys(t, zones); got != "4" {
		t.Fatalf("zones %s", got)
	}
	scenes, _ := client.ListScenes()
	if name := jsv.AsObject(jsv.AsObject(scenes).Get("a1")).Get("name"); name != "Отдых" {
		t.Fatalf("scene a1 is %v", name)
	}
}

func TestStateChangeThatSucceeds(t *testing.T) {
	bridge, client := setup(t)
	if err := client.ChangeLight("1", jsv.O("on", true, "bri", 100.0)); err != nil {
		t.Fatal(err)
	}
	calls := bridge.Calls()
	if len(calls) != 1 || calls[0].Path != "/lights/1/state" || jsv.Stringify(calls[0].Body, "") != `{"on":true,"bri":100}` {
		t.Fatalf("calls %+v", calls)
	}
}

func TestStallingBridgeTimesOut(t *testing.T) {
	bridge, client := setup(t)
	bridge.SetHang(true)
	started := time.Now()
	_, err := client.ListLights()
	mustMatch(t, err, `^Hue Bridge at 127\.0\.0\.1:\d+ did not answer within 300 ms$`)
	if time.Since(started) > 2*time.Second {
		t.Fatal("took too long")
	}
}

func TestErrorInAnyElementFailsAndNamesWhatWentThrough(t *testing.T) {
	bridge, client := setup(t)
	bridge.Respond(func(path string, _ *jsv.Object) []any {
		return []any{
			jsv.O("success", jsv.O(path+"/on", true)),
			jsv.O("error", jsv.O("type", 201, "address", path+"/bri", "description", "parameter, bri, is not modifiable. Device is set to off.")),
		}
	})
	err := client.ChangeLight("1", jsv.O("on", true, "bri", 100.0))
	mustMatch(t, err, `^Only partly applied\. Changed: on\. Failed: parameter, bri, is not modifiable\. Device is set to off\.$`)
}

func TestReplyOfErrorsOnlyReportsEach(t *testing.T) {
	bridge, client := setup(t)
	bridge.Respond(func(string, *jsv.Object) []any {
		return []any{
			jsv.O("error", jsv.O("type", 6, "address", "/lights/1/state/xy", "description", "parameter, xy, not available")),
			jsv.O("error", jsv.O("type", 6, "address", "/lights/1/state/ct", "description", "parameter, ct, not available")),
		}
	})
	err := client.ChangeLight("1", jsv.O("xy", []any{0.1, 0.1}, "ct", 200.0))
	if err == nil || err.Error() != "parameter, xy, not available; parameter, ct, not available" {
		t.Fatalf("got %v", err)
	}
}

func TestErrorFromGET(t *testing.T) {
	bridge, _ := setup(t)
	stranger := hue.NewClient(bridge.Address, "wrong-key", 300)
	_, err := stranger.ListLights()
	mustMatch(t, err, `unauthorized user`)
}

func TestUnreachableBridgeIsReportedWithoutTheKey(t *testing.T) {
	bridge, _ := setup(t)
	closed, err := fakebridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	dead := closed.Address
	closed.Close()
	if dead == bridge.Address {
		t.Fatal("same address")
	}
	_, err = hue.NewClient(dead, fakebridge.APIKey, 300).ListLights()
	mustMatch(t, err, `^Cannot reach Hue Bridge at 127\.0\.0\.1:\d+: E[A-Z]+$`)
	if strings.Contains(err.Error(), fakebridge.APIKey) {
		t.Fatal("the key leaked")
	}
}

func TestNotJSON(t *testing.T) {
	_, err := hue.NewClient("127.0.0.1:1", "k", 300).ListLights()
	if err == nil || strings.Contains(err.Error(), "/api/") {
		t.Fatalf("got %v", err)
	}
}

func TestIDCannotStepOutOfItsResource(t *testing.T) {
	bridge, client := setup(t)
	if err := client.ChangeLight("../groups/0", jsv.O("on", false)); err != nil {
		t.Fatal(err)
	}
	if got := bridge.Calls()[0].Path; got != "/lights/..%2Fgroups%2F0/state" {
		t.Fatalf("path %s", got)
	}
}
