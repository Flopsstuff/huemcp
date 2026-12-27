# HUEMCP Documentation

Complete documentation for Philips Hue MCP Server Bundle.

## Overview

This MCP server provides integration with Philips Hue smart lighting system, allowing you to control lights, zones, and rooms through the Model Context Protocol.

> **Note:** Currently uses Philips Hue API v1. Migration to API v2 via [node-hue-api](https://github.com/peter-murray/node-hue-api) library is planned for future releases.

### Key Features

- Automatic mDNS discovery of Hue Bridge
- Control individual lights and grouped lights
- Manage zones and rooms
- Brightness and color control
- Control by name, including scenes
- stdio for a local client, HTTP for clients on the network

## Configuration

HUEMCP supports two configuration methods:

### 1. Auto-configuration via Tools (Recommended)

The server provides tools for automatic setup:

- **discover_bridge** - Automatically finds your Hue Bridge on the network
- **complete_bridge_setup** - Creates and saves API key (requires pressing the physical button on the bridge)

This method doesn't require any manual configuration.

### 2. Environment Variables

If you already have Bridge IP and API key, set these environment variables:

```bash
export HUE_BRIDGE_IP="192.168.1.100"
export HUE_API_KEY="your-api-key"
```

**Priority:** Environment variables take precedence over saved configuration file.

### 3. Manual Setup

For manual Bridge discovery and API key generation using command-line tools, see the [Manual Setup Guide](./manual-setup.md).

## Available Tools

### Setup Tools
- **discover_bridge** - Find Hue Bridge IP address on the network
- **complete_bridge_setup** - Create and save API key (requires pressing bridge button)

### Light Control
- **list_lights** - List all available lights
- **set_light_state** - Control individual light (on/off, brightness, hue, saturation)

### Zone Control
- **list_zones** - List all available zones
- **update_zone** - Control all lights in a zone at once

### Room Control
- **list_rooms** - List all available rooms
- **update_room** - Control all lights in a room at once

### Control by Name

These take the name a person would say, so one call is enough. Names ignore case and "ё"; a name that fits nothing, or more than one thing, is an error that lists the choices.

- **get_home** - Short text overview: rooms and zones with their lights, what is on and how bright, and the scenes of each room
- **set_light** - Control a room, zone or light by name
  - `target` - name, or `all` for every light
  - `kind` - `room`, `zone` or `light`; only needed when they share a name
  - `on` - `true` or `false`
  - `brightness` - percent, 1-100; turns the light on; 0 turns it off
  - `brightness_delta` - change in percentage points, for example `-15`; does not turn on a light that is off
  - `color` - `red`, `orange`, `yellow`, `lime`, `green`, `turquoise`, `cyan`, `blue`, `purple`, `lavender`, `magenta`, `pink`, `warm white`, `white`, `cool white`; Russian names are accepted too
- **activate_scene** - Turn on a scene by name
  - `scene` - name of the scene
  - `room` - room or zone, needed when several rooms have a scene of that name

Example of a `get_home` answer:

```
Rooms:
- Living room [partly on]: Floor lamp 60%, Ceiling off, Strip 100%. Scenes: Relax, Bright
- Bedroom [off]: Night light, Chandelier. Scenes: Relax
Zones:
- Downstairs [partly on]: Floor lamp, Ceiling, Strip. Scenes: Evening
Lights without a room: Garland off
```

## HTTP Mode

`huemcp serve` offers the control tools over MCP Streamable HTTP, protected by a token. The setup tools are not available there. See the [HTTP Mode guide](./http-mode.md).

The same HTTP mode is available as one static Go binary for small boards such as a Raspberry Pi Zero. See the [Go Service guide](./go-service.md).

## Usage in MCP Clients

After configuration, you can control your lights through any MCP-compatible client (e.g., Claude Desktop, Cursor).

## Additional Documentation

- [Philips Hue API Documentation](./hue-api.md) - Philips Hue API Documentation V1 + V2 single doc
- [HTTP Mode guide](./http-mode.md) - Running the server for clients on the network
- [Go Service guide](./go-service.md) - The HTTP mode as one static binary, for small boards
- [Manual Setup Guide](./manual-setup.md) - Step-by-step instructions for manual Bridge discovery and API key generation
