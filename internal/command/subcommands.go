package command

import "strings"

// builtinSubcommands keeps the discoverable command paths together. Names are
// complete paths so a suggestion can be inserted directly into the input.
// Commands with state-dependent arguments (group and flow names) add those
// suggestions in the app, after this static catalog has chosen the subcommand.
var builtinSubcommands = map[string][]Info{
	"flow": {
		{Name: "flow list", Description: "List saved flows"},
		{Name: "flow show", Description: "Preview a saved flow graph"},
		{Name: "flow run", Description: "Run a saved flow with optional key=value inputs"},
		{Name: "flow stop", Description: "Stop a running flow"},
		{Name: "flow new", Description: "Create a reviewable flow draft"},
		{Name: "flow from-skill", Description: "Create a draft from an enabled Skill"},
		{Name: "flow edit", Description: "Review and edit a saved flow"},
		{Name: "flow inspect", Description: "Inspect or resume a previous run"},
	},
	"auto": {
		{Name: "auto on", Description: "Engage NO HUMAN NEEDED mode for the current mission"},
		{Name: "auto off", Description: "Turn NO HUMAN NEEDED mode off and pause the mission"},
	},
	"loop": {
		{Name: "loop once", Description: "Schedule a prompt to run once"},
		{Name: "loop list", Description: "List scheduled jobs"},
		{Name: "loop delete", Description: "Cancel a scheduled job"},
	},
	"reflect": {
		{Name: "reflect memory", Description: "Review the latest completed turn and update repository memory"},
	},
	"memory": {
		{Name: "memory list", Description: "List memory files"},
		{Name: "memory show", Description: "Show memory files"},
		{Name: "memory edit", Description: "Edit a memory file"},
		{Name: "memory on", Description: "Enable Auto Memory"},
		{Name: "memory off", Description: "Disable Auto Memory"},
	},
	"memory edit": {
		{Name: "memory edit global", Description: "Edit user memory"},
		{Name: "memory edit project", Description: "Edit project memory"},
		{Name: "memory edit local", Description: "Edit local memory"},
	},
	"mcp": {
		{Name: "mcp list", Description: "List MCP servers"},
		{Name: "mcp add", Description: "Add an MCP server"},
		{Name: "mcp get", Description: "Show MCP server details"},
		{Name: "mcp edit", Description: "Edit an MCP server"},
		{Name: "mcp remove", Description: "Remove an MCP server"},
		{Name: "mcp connect", Description: "Connect an MCP server"},
		{Name: "mcp disconnect", Description: "Disconnect an MCP server"},
		{Name: "mcp reconnect", Description: "Reconnect an MCP server"},
	},
	"marketplace": {
		{Name: "marketplace list", Description: "Browse the MCP Marketplace"},
		{Name: "marketplace search", Description: "Search MCP servers by name, id, command, category, or runtime"},
		{Name: "marketplace installed", Description: "Show installed MCP servers"},
		{Name: "marketplace install", Description: "Install an MCP server from the catalog (optionally with KEY=value env values)"},
		{Name: "marketplace info", Description: "Show MCP server details and environment variables"},
		{Name: "marketplace test", Description: "Probe an installed MCP server and report its health"},
		{Name: "marketplace remove", Description: "Remove an installed MCP server"},
	},
	"pair": {
		{Name: "pair create", Description: "Host a pairing session and create a XXXXXX-XX code"},
		{Name: "pair join", Description: "Join a paired host with XXXXXX-XX or address#XXXXXX-XX"},
		{Name: "pair status", Description: "Show the pairing card and connected computers"},
		{Name: "pair cancel", Description: "Cancel an active pairing code"},
		{Name: "pair leave", Description: "Leave this computer's remote pairing"},
		{Name: "pair unpair", Description: "Remove a paired computer from this host"},
	},
	"plugin": {
		{Name: "plugin list", Description: "List installed plugins"},
		{Name: "plugin install", Description: "Install a plugin"},
		{Name: "plugin marketplace", Description: "Manage plugin marketplaces"},
		{Name: "plugin enable", Description: "Enable a plugin"},
		{Name: "plugin disable", Description: "Disable a plugin"},
		{Name: "plugin info", Description: "Show plugin details"},
		{Name: "plugin errors", Description: "Show plugin errors"},
	},
	"plugin marketplace": {
		{Name: "plugin marketplace list", Description: "List marketplaces"},
		{Name: "plugin marketplace add", Description: "Add a marketplace"},
		{Name: "plugin marketplace remove", Description: "Remove a marketplace"},
		{Name: "plugin marketplace sync", Description: "Sync a marketplace"},
	},
	"context": {
		{Name: "context cache", Description: "Show provider-reported prefix-cache telemetry"},
		{Name: "context limit", Description: "Override the context and output limits"},
	},
	"providers": {
		{Name: "providers import", Description: "Register providers from OpenCode config and auth"},
		{Name: "providers refresh", Description: "Reload provider connections and credential status"},
	},
	"sandbox": {
		{Name: "sandbox off", Description: "Run local shell commands without an OS sandbox"},
		{Name: "sandbox read-only", Description: "Deny file writes outside device and temp paths"},
		{Name: "sandbox workspace-write", Description: "Allow writes under the workspace and temp paths"},
		{Name: "sandbox network on", Description: "Allow network access inside the sandbox"},
		{Name: "sandbox network off", Description: "Deny network access inside the sandbox"},
	},
	"sandbox network": {
		{Name: "sandbox network on", Description: "Allow network access inside the sandbox"},
		{Name: "sandbox network off", Description: "Deny network access inside the sandbox"},
	},
	"subagents": {
		{Name: "subagents prompt", Description: "Send a prompt to a subagent by task ID"},
		{Name: "subagents stop", Description: "Stop a running or idle subagent by task ID"},
	},
	"recipe": {
		{Name: "recipe auto", Description: "Configure automatic recipe capture (on|off|<prompts>)"},
		{Name: "recipe new", Description: "Save the current workspace as a recipe"},
		{Name: "recipe use", Description: "Apply a recipe to this session"},
		{Name: "recipe clear", Description: "Remove recipes from this session"},
		{Name: "recipe show", Description: "Show a recipe's prompt"},
		{Name: "recipe delete", Description: "Delete a saved recipe"},
		{Name: "recipe rename", Description: "Rename a saved recipe"},
		{Name: "recipe export", Description: "Export a recipe as JSON"},
	},
	"context limit": {
		{Name: "context limit reset", Description: "Clear the context limit override"},
	},
	"init": {
		{Name: "init local", Description: "Create local instructions"},
		{Name: "init rules", Description: "Create the rules directory"},
	},
	"import": {
		{Name: "import opencode", Description: "Import OpenCode config, agents, commands, skills, permissions, MCP, and sessions"},
		{Name: "import codex", Description: "Import Codex config, instructions, prompts, agents, skills, rules, hooks, MCP, and sessions"},
		{Name: "import claude", Description: "Import Claude Code instructions, agents, commands, skills, settings, hooks, MCP, and sessions"},
		{Name: "import all", Description: "Import setup from OpenCode, Codex, and Claude Code"},
	},
}

// matchingSubcommands completes one path segment at a time. A trailing space
// enters the next level; a completed leaf has no further static suggestions.
func matchingSubcommands(query string) []Info {
	at := strings.LastIndex(query, " ")
	if at < 0 {
		return nil
	}
	parent, fragment := query[:at], query[at+1:]
	var matches []Info
	for _, candidate := range builtinSubcommands[parent] {
		leaf := strings.TrimPrefix(candidate.Name, parent+" ")
		if strings.HasPrefix(leaf, fragment) {
			matches = append(matches, candidate)
		}
	}
	return matches
}
