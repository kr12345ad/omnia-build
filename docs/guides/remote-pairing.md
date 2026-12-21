# Remote Pairing and Remote Agents

Omnia Build includes serverless pairing between computers. There is no cloud
relay or account: one computer hosts a small local WebRTC signaling endpoint,
and the two computers connect directly peer-to-peer over a WebRTC data channel
using Google's public STUN servers:

- `stun:stun.l.google.com:19302`
- `stun:stun1.l.google.com:19302`
- `stun:stun2.l.google.com:19302`
- `stun:stun3.l.google.com:19302`
- `stun:stun4.l.google.com:19302`

## Pairing codes

Codes are eight uppercase alphanumeric characters grouped as `XXXXXX-XX`
(for example `ABCDEF-GH`). Generation uses the unambiguous alphabet
`ABCDEFGHJKLMNPQRSTUVWXYZ23456789`; input normalization ignores case,
spaces, and hyphens. Codes are single use and expire after ten minutes.

## Host: `omnia serve`

```sh
omnia serve                 # signaling host on 0.0.0.0:39577 with UDP discovery
omnia serve --port 0        # pick a free signaling port
omnia serve --no-discovery  # require the full address#code pairing string
omnia serve --name Desktop  # advertise a computer name
```

`omnia serve` is the only new CLI command. It prints a fresh single-use pairing
code `XXXXXX-XX` to the terminal (and a full pairing string such as
`192.168.1.5:39577#ABCDEF-GH` for networks where local discovery is
unavailable), and automatically issues a new code after one is claimed or
expires.

## Joining: `/pair` card in the other Omnia Build

1. Open Omnia Build on the other computer (the normal `omnia` CLI/TUI).
2. Run `/pair`. This opens the **Pair Computers** card asking for a pairing
   code, or use `/pair <code>` directly.
3. Enter the `XXXXXX-XX` code printed by `omnia serve` on the host. When local
   discovery is unavailable, enter the complete `address#XXXXXX-XX` pairing
   string instead.
4. The computers connect directly over a WebRTC data channel using Google STUN
   servers and stay paired until `/pair leave` (or `/pair unpair <computer>` on
   the host card).

The `/pair` card can also show connected computers and host a pairing session
from the TUI itself when needed. Pairing state is stored under `~/.san/`:

- `remote-agent.json` — this computer's saved host URL, computer ID, and token
- `remote-computers.json` — host-side paired computer records and tokens
- `pairings.json` — short-lived pairing offers

Because the pairing survives restart, re-running `omnia serve` on the same port
or reopening Omnia Build allows paired computers to reconnect using their saved
token.

## Remote tool calls

Once at least one paired computer is connected, Omnia Build adds an optional
`computer` parameter to the schemas of the workspace tools that can run
remotely: `Read`, `Write`, `Edit`, `Patch`, `Bash`/`PowerShell`, `LSP`,
`WebFetch`, and `WebSearch`.

```json
{"tool": "Bash", "command": "swift --version", "computer": "MacBook"}
{"tool": "Read", "file_path": "notes.txt", "computer": "MacBook"}
```

Omit `computer` to run the call on this computer. The tool card, permission
prompt, result, and transcript are the same as a local call. When no paired
computer is connected the `computer` parameter is absent from every schema, so
remote routing is completely inactive. Session-local tools (`Agent`, `Skill`,
`AskUserQuestion`, `Cron`, messaging) never expose the remote parameter.

Tool calls are chunked over the data channel so large outputs round-trip
safely. Permissions are still requested on the computer running the agent; file
relative paths resolve against the paired computer's working directory.

## Remote control: approvals, prompts, and status

Pairing is bidirectional beyond tool calls: the paired computer can act as a
remote control for the agent running in Omnia Build. All of it travels over the
same direct WebRTC data channel and is authenticated by the same paired token;
there is no relay, account, or extra endpoint.

- **Approvals.** When a tool call is waiting for approval, Omnia Build
  broadcasts `permission.request` with the tool name, a short argument preview,
  the permission ID, and an optional expiry. `omnia serve` prints each pending
  request (tool, preview, ID) and accepts:
  - `y` / `n` / `a` to allow once, deny, or allow this tool for the session;
  - `y 2`, `n <id>`, or `a <prefix>` to answer a specific request when several
    are pending (a 1-based number, full ID, or unique ID prefix all work);
  - any other line as a text prompt sent to the agent.

  A paired Omnia Build TUI shows the same request as a normal docked approval
  prompt and answers it with the usual keys. When the prompt is answered
  locally, cancelled, or expires, `permission.resolved` clears it everywhere
  else. `expires` is advisory: an answer for an expired ID is ignored.

- **Prompts.** Free text typed on the paired computer is sent as
  `prompt.submit`. Omnia Build feeds it through the normal input path: it
  starts a turn when idle and queues as a follow-up while a turn is streaming.
  It is text only and can never start a tool call directly; the agent still
  runs the prompt through the usual hooks, permissions, and model loop.

- **Status.** `turn.status` reports `running`, `done`, or `failed` (with a
  short summary) so the paired computer can show progress and completion.

Remote answers never bypass policy. A request is broadcast only after the
agent already decided to ask a human, so a remote allow is just an answer to
that prompt. Deny rules, the root/home-removal circuit breaker, and other
human-only confirmations keep their normal precedence, and a remote "always
allow" is limited to the session (and degrades to allow-once on once-only
prompts). Only connected, paired computers can send responses; IDs that are
unknown, already answered, or expired are ignored.

When stdin is not a terminal, `omnia serve` only prints status and pending
requests; it does not read approvals or prompts. Attachments and slash-command
completion are not available from the remote side, and a remote prompt is
plain text.
