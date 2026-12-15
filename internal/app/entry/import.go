package entry

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/genai-io/san/internal/importcompat"
)

var (
	importScope  string
	importForce  bool
	importDryRun bool
	importJSON   bool
)

func init() {
	importCmd.Flags().StringVar(&importScope, "scope", "both", "Configuration scope to import: both, user, or project")
	importCmd.Flags().BoolVar(&importForce, "force", false, "Replace existing differing imported files and MCP servers")
	importCmd.Flags().BoolVar(&importDryRun, "dry-run", false, "Show what would be imported without writing files")
	importCmd.Flags().BoolVar(&importJSON, "json", false, "Emit the import plan as JSON")
	rootCmd.AddCommand(importCmd)
}

var importCmd = &cobra.Command{
	Use:   "import [opencode|codex|claude|all]",
	Short: "Import setup from OpenCode, Codex, or Claude Code",
	Long: `Import setup from OpenCode, Codex CLI, or Claude Code and convert it into
San-native files.

Sources:
  opencode    opencode.json[c], .opencode agents/commands/skills, MCP, permissions
  codex       config.toml, AGENTS.md, prompts, agents, skills, rules, hooks, MCP
  claude      CLAUDE.md, .claude agents/commands/skills/rules, settings, MCP, hooks
  all         all three, in deterministic order (default)

Imported targets:
  ~/.san/ and <project>/.san/ AGENTS.md, rules/, skills/, agents/, commands/,
  mcp.json, and settings.json. Existing instructions, skills, agents, commands,
  and settings are preserved: conflicts are skipped and reported unless --force
  is set, and settings/MCP entries merge additively.

Examples:
  omnia import
  omnia import claude --dry-run
  omnia import codex --scope project
  omnia import opencode --force`,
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
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("getwd: %w", err)
		}
		plan, err := importcompat.PlanImport(importcompat.Options{
			Source:  source,
			Scope:   scope,
			WorkDir: cwd,
			Force:   importForce,
		})
		if err != nil {
			return err
		}
		applied := false
		if !importDryRun {
			if err := plan.Apply(); err != nil {
				return err
			}
			applied = len(plan.Writes) > 0
		}
		if importJSON {
			payload := struct {
				Source   string   `json:"source"`
				Scope    string   `json:"scope"`
				DryRun   bool     `json:"dryRun"`
				Applied  bool     `json:"applied"`
				Summary  string   `json:"summary"`
				Files    []string `json:"files"`
				Warnings []string `json:"warnings,omitempty"`
			}{
				Source:   string(source),
				Scope:    string(scope),
				DryRun:   importDryRun,
				Applied:  applied,
				Summary:  plan.Summary(),
				Files:    plan.FilePaths(),
				Warnings: plan.Warnings,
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
			return nil
		}
		if len(plan.Writes) == 0 {
			return nil
		}
		fmt.Printf("Wrote %d file(s):\n", len(plan.Writes))
		for _, path := range plan.FilePaths() {
			fmt.Printf("  %s\n", path)
		}
		return nil
	},
}
