# Autopilot

A copilot model keeps routine work moving and hands control back only when
something needs you. Configure it with `/autopilot`, engage it with `shift+tab`
(the amber `⏵⏵ autopilot`), or start a run in one line with [`/goal`](#goal).

## The panel

```
ALWAYS
▸ [✓] Suggest   your next input · Tab to accept

WHILE IT DRIVES · shift+tab to drive
      Mission                 the goal it works toward           not set · Enter to write
      System                  how it thinks and decides (system prompt)         built-in
      Model                   which model makes the calls                same as session
  [✓] Review tool calls       within permission rules
  [ ] Shell prompts           reply to running commands
  [ ] Answer agent questions  choose on your behalf
  [ ] Advance mission         needs a mission

      Save preset…            reuse this setup in other sessions
      Load preset…            3 saved
```

`Enter` or `Space` edits or toggles a row. `←`/`→` adjusts the limit on
**Advance mission**. `Esc` saves and closes without starting a run.

**Suggest** is editable in every mode. It offers ghost-text next input after a
turn outside Autopilot. When Autopilot is active, no suggestion request is sent
and the panel says `while you drive`. Mission start and resume offers are
unaffected.

[Recap](../concepts/aside.md#recap) works in every mode. Configure it in
`/reflect`; by default it requires 5 minutes away and 3 completed user turns
since the last recap (or since session start before the first).

While it drives — these act only in Autopilot mode, and are drawn dim outside it:

- **Mission** — the goal, active only while running.
- **System** — the editable part of the copilot's system prompt. The safety
  rules are fixed and always apply.
- **Model** — optional; pick provider, model, then thinking rung. Stored as
  `vendor/model`, so it keeps its provider when the session model changes.
- **Review tool calls** — on by default. Routine local work can proceed; the judge
  can suggest a safer alternative. [Permission rules](../concepts/permission-model.md)
  still apply. Automatic push approval requires a running mission explicitly
  targeting the expected remote and task branch. It covers one call only.
- **Shell prompts** — handles explicit yes/no choices for running commands.
  Credentials stay human-only; ambiguous prompts are skipped.
- **Answer agent questions** — tries once on routine main-agent questions.
  Preferences, costly choices, worker questions and timeouts go to you.
- **Advance mission** — chooses the next step on start, resume, turn end or
  recoverable failure. The default limit is 20 turns.

## How decisions work

```text
              Shared system prompt · no tools
         Role, trust boundaries, fixed safety rules
                           │
        ┌────────────┬─────┴──────┬────────────┐
      Review       Shell       Question     Advance
        │            │            │            │
     tool call     prompt       options     mission event
        │            │            │            │
     verdict       choice       selections  next step
        └────────────┴─────┬──────┴────────────┘
                   Runtime validation
```

Each path gets its own task, context and output schema, not the full conversation.
San separates the current turn's direct input (before reminders or recalled
context) from the running goal. Saved, paused and completed goals provide state
only. A user-role message can come from a hook; history never grants permission.

| Path | Evidence | Decision and checks |
|---|---|---|
| Review | Exact arguments, review reason, workspace and verified push target when available | `allow`, `revise` or `escalate`. A revision goes through permission checks again. |
| Shell | Command, current prompt, its index and signals such as `install_dependencies`, not preceding logs | `yes`, `no` or `skip`. San maps the choice to stdin. Destructive warnings and a bare “Continue?” without supporting evidence block automatic replies. |
| Question | Numbered questions and options, recent observations | Answer every question using offered IDs or defer the entire batch. |
| Advance | Running goal, event and stop details; recent observations except at startup | `continue`, `done` or `pause`. Completion requires a normally ended turn with fresh tool evidence. A repeated instruction without progress is rejected. |

Observations preserve source, tool errors and the beginning and end of long
messages. A log line saying `agent: done` stays tool output. The judge assesses
what the results prove; San checks the reply locally, whether the model supports
native schemas or returns prompted JSON.

## Running a mission

Only a **running** mission is driven, so your own messages are never continued
toward it.

| State | Meaning | Composer |
|---|---|---|
| ready | written, not started | `Start the mission? enter` |
| running | the copilot drives it | — |
| paused | you stepped in, or it handed back | `Resume the mission? enter` |
| done | accomplished; never driven again | — |

Sending your own message pauses a running mission. Editing the mission or
loading a preset makes it ready again. A resumed session brings it back paused.

## /goal

```
/goal add table-driven tests for internal/setting until go test ./... passes
```

Sets the mission running, enables both reply switches and **Advance mission**,
and starts with no turn limit. `/goal clear` drops the mission. The switches
rewind to what `/goal` found when the mission ends or is cleared.

## /auto — NO HUMAN NEEDED

```
/auto migrate the parser to the new AST package and make every test pass
```

Autopilot's fully autonomous option. `/auto <goal>` starts a mission where
**nothing ever asks you anything**: every steer is driven by the judge, the
continuation cap is lifted, and the run only stops when the judge verifies
the goal is done (or documents a hard external blocker and finishes).

- Permission escalations that would normally prompt you are denied with the
  judge's reason instead; the agent takes a smaller, safer step and carries on.
- Agent questions are answered by the judge (forced — deferring to you is not
  an option), falling back to the conventional/recommended option.
- Shell yes/no prompts the judge cannot settle are answered **no**, and
  secret prompts are refused immediately — secrets still never reach a model.
- A judge decision to pause, a failed assessment, a failed turn, or an
  exhausted recovery budget all become *continue with a different approach*
  instead of a handback. Deny rules and the root/home-removal circuit
  breaker still apply; the sandbox profile still bounds shell commands.

`/auto on` engages the mode for the current mission, `/auto off` disengages
it and pauses the mission (resumable with `/goal`-style autopilot), and bare
`/auto` reports status. The same switch lives in the `/autopilot` panel as
**No human needed**; turning any driving steer off there drops the mode.
Your own interrupt (Esc/Ctrl-C, `/auto off`) always stops the run — autonomy
means you are never *required*, not that you cannot intervene.

## Configuration

```jsonc
{
  "autoPilot": {
    "model": "anthropic/claude-haiku-4-5", // empty = session model
    "thinkingEffort": "low",               // empty = model default
    "systemPromptFile": "~/prompts/pilot.md",
    "autonomous": true,                    // NO HUMAN NEEDED mode (see /auto)
    "maxContinuations": 20,                // -1 = no limit
    "steers": {
      "suggest": true,     // Suggest
      "permission": true,  // Review tool calls
      "question": true,    // Answer agent questions
      "bashPrompt": true,  // Shell prompts
      "turnEnd": true      // Advance mission
    }
  }
}
```

The mission, its state and an inline system prompt are per session and never
written here; presets (`~/.san/autopilot/<name>.json`) carry them across
sessions, without the state.
