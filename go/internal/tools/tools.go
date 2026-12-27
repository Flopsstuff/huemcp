// Package tools describes the tools served over HTTP. Names, descriptions and
// schemas are written out here rather than derived from Go types: they must
// stay word for word what the Node version lists.
package tools

import (
	"github.com/Flopsstuff/huemcp/go/internal/home"
	"github.com/Flopsstuff/huemcp/go/internal/jsv"
)

var o = jsv.O

func noArgs() *jsv.Object {
	return o("type", "object", "properties", jsv.NewObject())
}

func str(description string) *jsv.Object {
	return o("type", "string", "description", description)
}

func boolean(description string) *jsv.Object {
	return o("type", "boolean", "description", description)
}

func number(description string, min, max float64) *jsv.Object {
	return o("type", "number", "description", description, "minimum", min, "maximum", max)
}

func tool(name, description string, schema *jsv.Object) *jsv.Object {
	return o("name", name, "description", description, "inputSchema", schema)
}

func stateSchema(idName, idDescription, onDescription, suffix string) *jsv.Object {
	return o(
		"type", "object",
		"properties", o(
			idName, str(idDescription),
			"on", boolean(onDescription),
			"brightness", number("Brightness level (0-254)"+suffix, 0, 254),
			"hue", number("Hue value (0-65535)"+suffix, 0, 65535),
			"saturation", number("Saturation (0-254)"+suffix, 0, 254),
		),
		"required", []any{idName},
	)
}

func strings(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

// Control returns the tools that control lights, in the order tools/list
// gives them. Bridge setup is left out: it needs a person at the bridge.
func Control() []any {
	return []any{
		tool("list_lights", "List all available Philips Hue lights", noArgs()),
		tool("set_light_state", "Turn a Hue light on/off or set its brightness and color",
			stateSchema("light_id", "ID of the light to control", "Turn light on (true) or off (false)", "")),
		tool("list_zones", "List all available Philips Hue zones", noArgs()),
		tool("update_zone", "Control all lights in a zone at once. Can set on/off state, brightness, and color for the entire zone.",
			stateSchema("zone_id", "ID of the zone to control", "Turn all lights in zone on (true) or off (false)", " for all lights in zone")),
		tool("list_rooms", "List all available Philips Hue rooms", noArgs()),
		tool("update_room", "Control all lights in a room at once. Can set on/off state, brightness, and color for the entire room.",
			stateSchema("room_id", "ID of the room to control", "Turn all lights in room on (true) or off (false)", " for all lights in room")),
		tool("get_home",
			"Short overview of the home as text: rooms and zones with their lights, what is on and how bright, and the scenes of each room. Start here to learn the names that set_light and activate_scene take.",
			noArgs()),
		tool("set_light",
			"Control a room, a zone or a single light by its name: turn it on or off, set brightness in percent, make it brighter or dimmer, set a color or a white tone. Names ignore case and may be in any language the home uses. If the name fits nothing or more than one thing, the error lists the choices.",
			o(
				"type", "object",
				"properties", o(
					"target", str(`Name of a room, zone or light as get_home shows it, for example "Kitchen". Use "all" for every light in the home.`),
					"kind", o("type", "string", "enum", []any{"room", "zone", "light"}, "description", "Only needed when a room, a zone and a light share one name."),
					"on", boolean("true turns on, false turns off."),
					"brightness", number("Brightness in percent, 1-100. Turns the light on. 0 turns it off.", 0, 100),
					"brightness_delta", number(`Change of brightness in percentage points: -15 for "a bit dimmer", 30 for "much brighter". Does not turn on a light that is off.`, -100, 100),
					"color", o("type", "string", "enum", strings(home.ColorNames()), "description", "Color or white tone. Turns the light on."),
				),
				"required", []any{"target"},
			)),
		tool("activate_scene",
			"Turn on a scene by its name. Scenes of different rooms often share a name: give the room then. If the name fits nothing or more than one scene, the error lists the choices.",
			o(
				"type", "object",
				"properties", o(
					"scene", str("Name of the scene as get_home shows it."),
					"room", str("Name of the room or zone the scene belongs to."),
				),
				"required", []any{"scene"},
			)),
	}
}

// Setup names the setup tools, which HTTP answers as unknown.
var Setup = []string{"discover_bridge", "complete_bridge_setup"}
