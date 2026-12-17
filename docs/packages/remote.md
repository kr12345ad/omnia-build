---
package: github.com/genai-io/san/internal/remote
layer: feature
---

# remote

Serverless computer pairing and remote agent infrastructure ported from the
Omnia desktop app and adapted for direct peer-to-peer use.

## Purpose

Pair two Omnia Build computers without a cloud relay. Pairing codes are eight
uppercase alphanumeric characters formatted `XXXXXX-XX`, single use, and expire
after ten minutes. The host runs a small LAN HTTP signaling endpoint and a UDP
local-network discovery responder. Both peers establish a WebRTC data channel
using Google's public STUN servers for NAT traversal; no TURN or cloud
account is required.

## Contract

- `PairingManager` creates, normalizes, persists, lists, cancels, and claims
  pairing offers. `ParsePairingCode`/`FormatPairingCode` handle
  `address#XXXXXX-XX` values. `StartPairingDiscovery`/`DiscoverPairingHost`
  implement the hash-and-HMAC UDP discovery protocol.
- `Host` owns the signaling HTTP endpoint (`POST /offer`, `GET /health`),
  WebRTC peer connections, persisted paired-computer records, and the connected
  peer list. `CreatePairingCode` returns the offer and formatted pairing value.
- `Agent` claims a code (or discovers a host), persists
  `~/.san/remote-agent.json`, and serves the data channel. `Agent.Run`
  reconnects using the saved token.
- Once connected, communication is symmetric: both `Host` and `Agent` expose
  `Computers`, `CallTool`, `RemoteComputers`, and `RemoteCall`. Tool requests
  and results are chunked JSON over a data channel labeled `omnia`. Results
  round-trip the core `toolresult.ToolResult` fields.
- `DefaultToolExecutor` runs allowlisted local workspace tools (`Read`, `LSP`,
  `WebFetch`, `WebSearch`, `Edit`, `Write`, `Patch`, `Bash`/`PowerShell`) in the
  peer's working directory. Session-only tools (`Agent`, `AgentStop`,
  `SendMessage`, `Skill`, `AskUserQuestion`, `Cron`) remain local.
- `internal/tool` consults the registered router when building schemas: the
  optional `computer` parameter appears only while at least one paired computer
  is connected and is removed when none are connected.

## Entry points

- TUI: `/pair` (alias `/remote`) opens the pairing card asking for a code;
  `create`, `join`, `status`, `cancel`, `leave`, and `unpair` subcommands are
  also available. The joining computer runs its remote Agent from the TUI card.
- CLI: `omnia serve` is the only new command. It runs the headless pairing host
  and prints a single-use `XXXXXX-XX` pairing code (plus `address#code`) to the
  terminal.

## Tests

```
internal/remote/pairing_test.go      — code format/normalization, manager lifecycle, persistence.
internal/remote/discovery_test.go    — probe hash and HMAC discovery helpers.
internal/remote/host_agent_test.go   — WebRTC loopback pairing, symmetric tool RPC,
                                       chunking, token reconnect, unpair.
internal/tool/remote_test.go         — schema activation and tool adapter routing.
```
