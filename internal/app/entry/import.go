package entry

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/genai-io/san/internal/importcompat"
)

var (
	importScope     string
	importForce     bool
	importDryRun    bool
	importJSON      bool
	importSessions  bool
	importSessionID string
	importCurrent   bool
	importLimit     int
)

func init() {
	importCmd.Flags().StringVar(&importScope, "scope", "both", "Configuration scope to import: both, user, or project")
	importCmd.Flags().BoolVar(&importForce, "force", false, "Replace existing differing imported files and MCP servers")
	importCmd.Flags().BoolVar(&importDryRun, "dry-run", false, "Show what would be imported without writing files or sessions")
	importCmd.Flags().BoolVar(&importJSON, "json", false, "Emit the import plan as JSON")
	importCmd.Flags().BoolVar(&importSessions, "sessions", false, "Also import recent conversation sessions for the current project")
	importCmd.Flags().StringVar(&importSessionID, "session", "", "Import one specific source session by ID (implies --sessions)")
	importCmd.Flags().BoolVar(&importCurrent, "current", false, "Import the currently active agent session from its environment ID (implies --sessions)")
	importCmd.Flags().IntVar(&importLimit, "limit", 20, "Maximum recent project sessions to import per run")
	rootCmd.AddCommand(importCmd)
}

var importCmd = &cobra.Command{
	Use:   "import [opencode|codex|claude|all]",
	Short: "Import setup and sessions from OpenCode, Codex, or Claude Code",
	Long: `Import setup and conversation sessions from OpenCode, Codex CLI, or Claude
Code and convert them into San-native files and San project sessions.

Sources:
  opencode    opencode.json[c], .opencode agents/commands/skills, MCP, permissions, sessions
  codex       config.toml, AGENTS.md, prompts, agents, skills, rules, hooks, MCP, sessions
  claude      CLAUDE.md, .claude agents/commands/skills/rules, settings, MCP, hooks, sessions
  all         all three, in deterministic order (default)

Imported setup targets:
  ~/.san/ and <project>/.san/ AGENTS.md, rules/, skills/, agents/, commands/,
  mcp.json, and settings.json. Existing instructions, skills, agents, commands,
  and settings are preserved: conflicts are skipped and reported unless --force
  is set, and settings/MCP entries merge additively.

Session import:
  --sessions        import recent sessions whose project directory matches the current project
  --current         import the active agent session (OPENCODE_SESSION_ID, CODEX_THREAD_ID, CLAUDE_SESSION_ID)
  --session <id>    import one specific source session by ID
  --limit <N>       cap recent project sessions (default 20)
  Sessions are converted to native San sessions with user/assistant text and
  completed compaction summaries, then appear in /resume. Re-importing the same
  source session is skipped.

Examples:
  omnia import
  omnia import claude --dry-run
  omnia import codex --scope project
  omnia import opencode --force
  omnia import opencode --sessions --current`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		source := importcompat.SourceAll
		if len(args) == 1 {
			parsed, err := importcompat.SourceFromString(args[0])
			if err != nil {
				return err
			}
			source = parsed
		}
		scope, err := importcompat.ScopeFromString(importScope)
		if err != nil {
			return err
		}
		sessions := importSessions || importSessionID != "" || importCurrent || cmd.Flags().Changed("limit")
		if importCurrent && importSessionID != "" {
			return fmt.Errorf("--session and --current are mutually exclusive")
		}
		if sessions && importLimit <= 0 {
			return fmt.Errorf("--limit requires a positive number")
		}
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("getwd: %w", err)
		}
		plan, err := importcompat.PlanImport(importcompat.Options{
			Source:       source,
			Scope:        scope,
			WorkDir:      cwd,
			Force:        importForce,
			Sessions:     sessions,
			SessionID:    importSessionID,
			Current:      importCurrent,
			SessionLimit: importLimit,
		})
		if err != nil {
			return err
		}
		var sessionResult importcompat.SessionImportResult
		applied := false
		if !importDryRun {
			if err := plan.Apply(); err != nil {
				return err
			}
			if len(plan.Sessions) > 0 {
				sessionResult, err = plan.ApplySessions(cmd.Context(), cwd)
				if err != nil {
					return err
				}
			}
			applied = len(plan.Writes) > 0 || sessionResult.Imported > 0
		}
		if importJSON {
			payload := struct {
				Source           string   `json:"source"`
				Scope            string   `json:"scope"`
				DryRun           bool     `json:"dryRun"`
				Applied          bool     `json:"applied"`
				Summary          string   `json:"summary"`
				Files            []string `json:"files"`
				Sessions         []string `json:"sessions,omitempty"`
				SessionsImported int      `json:"sessionsImported"`
				SessionsSkipped  int      `json:"sessionsSkipped"`
				Warnings         []string `json:"warnings,omitempty"`
			}{
				Source:           string(source),
				Scope:            string(scope),
				DryRun:           importDryRun,
				Applied:          applied,
				Summary:          plan.Summary(),
				Files:            plan.FilePaths(),
				Sessions:         plan.SessionLines(0),
				SessionsImported: sessionResult.Imported,
				SessionsSkipped:  sessionResult.Skipped,
				Warnings:         plan.Warnings,
			}
			if payload.Files == nil {
				payload.Files = []string{}
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(payload)
		}
		fmt.Println(plan.Summary())
		if importDryRun {
			if len(plan.Writes) > 0 {
				fmt.Printf("Would write %d file(s):\n", len(plan.Writes))
				for _, path := range plan.FilePaths() {
					fmt.Printf("  %s\n", path)
				}
			}
			if len(plan.Sessions) > 0 {
				fmt.Printf("Would import %d session(s):\n", len(plan.Sessions))
				for _, line := range plan.SessionLines(12) {
					fmt.Println(line)
				}
			}
			return nil
		}
		if len(plan.Writes) > 0 {
			fmt.Printf("Wrote %d file(s):\n", len(plan.Writes))
			for _, path := range plan.FilePaths() {
				fmt.Printf("  %s\n", path)
			}
		}
		if len(plan.Sessions) > 0 {
			fmt.Printf("Sessions: %d imported, %d skipped.", sessionResult.Imported, sessionResult.Skipped)
			if sessionResult.Imported > 0 {
				fmt.Print(" Use /resume in the TUI to open them.")
			}
			fmt.Println()
		}
		return nil
	},
}
