// Package recipe implements Workspace Recipes: named snapshots of how a
// workspace is worked, including its project, agent, model, permissions,
// skills, layout and a deterministic profile learned from session evidence.
//
// It owns the user recipe store (~/.san/recipes.json), the session binding
// store (~/.san/recipe-bindings.json), deterministic profile derivation,
// auto-capture selection, export/import and the stable system-prompt block a
// bound recipe contributes to a session. It has no TUI, command-registry or
// session-package dependencies; hosts pass sessions and evidence in.
package recipe
