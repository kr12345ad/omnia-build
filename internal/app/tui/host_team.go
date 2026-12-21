package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/worktree"
)

const teamUsage = "Usage:\n" +
	"  /team <n> <task>        start n workers in parallel worktrees\n" +
	"  /team list              review worktrees, diffs, and worker status\n" +
	"  /team diff <name>       print one worker's diff\n" +
	"  /team merge <name>      merge a worker's branch into this checkout\n" +
	"  /team discard <name>    delete a worker's worktree and branch\n" +
	"  /team stop <name>       stop a running worker"

// teamWorker is one background `omnia -p` process editing its own worktree.
type teamWorker struct {
	Name     string
	Cmd      *exec.Cmd
	LogPath  string
	Started  time.Time
	Finished bool
	Err      error
}

// teamState tracks the workers this Host started. Worktrees themselves live
// on disk, so the list survives a restart even when the process record does
// not.
type teamState struct {
	mu      sync.Mutex
	workers map[string]*teamWorker
}

func newTeamState() *teamState { return &teamState{workers: map[string]*teamWorker{}} }

func (h *Host) teamState() *teamState {
	if h.team == nil {
		h.team = newTeamState()
	}
	return h.team
}

func (h *Host) teamWorker(name string) *teamWorker {
	st := h.teamState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.workers[name]
}

func (h *Host) teamManager() (*worktree.Manager, error) {
	return worktree.NewManager(context.Background(), h.cwd)
}

// handleTeamCommand is the /team entry point.
func (h *Host) handleTeamCommand(args string) {
	tokens := strings.Fields(args)
	if len(tokens) == 0 {
		h.openTeamPanel()
		return
	}
	switch tokens[0] {
	case "list":
		h.openTeamPanel()
	case "new":
		h.startTeam(tokens[1:])
	case "diff":
		h.teamDiff(strings.Join(tokens[1:], " "))
	case "merge":
		h.teamMerge(strings.Join(tokens[1:], " "))
	case "discard":
		h.teamDiscard(strings.Join(tokens[1:], " "))
	case "stop":
		h.teamStop(strings.Join(tokens[1:], " "))
	default:
		h.startTeam(tokens)
	}
}

// startTeam parses "<n> <task>" and launches the workers.
func (h *Host) startTeam(tokens []string) {
	if len(tokens) < 2 {
		h.addNotice(chat.NoticeWarning, teamUsage)
		return
	}
	n, err := strconv.Atoi(tokens[0])
	if err != nil || n < 1 {
		h.addNotice(chat.NoticeWarning, "Worker count must be a positive number.\n"+teamUsage)
		return
	}
	task := strings.TrimSpace(strings.Join(tokens[1:], " "))
	if task == "" {
		h.addNotice(chat.NoticeWarning, "A task is required: /team <n> <task>")
		return
	}
	mgr, err := h.teamManager()
	if err != nil {
		h.addNotice(chat.NoticeError, "Team worktrees unavailable: "+err.Error())
		return
	}
	ctx := context.Background()
	list, err := mgr.List(ctx)
	if err != nil {
		h.addNotice(chat.NoticeError, "Team worktrees unavailable: "+err.Error())
		return
	}
	taken := make(map[string]bool, len(list))
	for _, wt := range list {
		taken[wt.Name] = true
	}
	var created []worktree.Worktree
	for i := 1; i <= n; i++ {
		name := nextTeamName(taken)
		taken[name] = true
		wt, err := mgr.Create(ctx, name)
		if err != nil {
			h.addNotice(chat.NoticeError, fmt.Sprintf("Could not create worktree %s: %v", name, err))
			break
		}
		created = append(created, wt)
	}
	for _, wt := range created {
		if err := h.spawnTeamWorker(wt, task); err != nil {
			h.addNotice(chat.NoticeError, fmt.Sprintf("Worker %s failed to start: %v", wt.Name, err))
		}
	}
	if len(created) > 0 {
		h.addNotice(chat.NoticeSuccess, fmt.Sprintf("Started %d worker(s) on %q. Review with /team list.", len(created), task))
	}
	h.openTeamPanel()
}

// nextTeamName picks the first free team-N name.
func nextTeamName(taken map[string]bool) string {
	for i := 1; ; i++ {
		name := fmt.Sprintf("team-%d", i)
		if !taken[name] {
			return name
		}
	}
}

// spawnTeamWorker runs the current omnia binary headless inside the
// worktree. Output goes to a log file so the worker can run for hours
// without the TUI holding its pipes.
func (h *Host) spawnTeamWorker(wt worktree.Worktree, task string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logPath := filepath.Join(wt.Path, ".omnia-team.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "-p", task, "--permission-mode", "bypassPermissions")
	cmd.Dir = wt.Path
	cmd.Env = append(os.Environ(), "OMNIA_TEAM_WORKER="+wt.Name)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return err
	}
	worker := &teamWorker{Name: wt.Name, Cmd: cmd, LogPath: logPath, Started: time.Now()}
	st := h.teamState()
	st.mu.Lock()
	st.workers[wt.Name] = worker
	st.mu.Unlock()

	go func() {
		waitErr := cmd.Wait()
		logFile.Close()
		update := func() {
			st.mu.Lock()
			if current := st.workers[wt.Name]; current != nil {
				current.Finished, current.Err = true, waitErr
			}
			st.mu.Unlock()
			if waitErr != nil {
				h.addNotice(chat.NoticeError, fmt.Sprintf("Team worker %s failed: %v (log: %s)", wt.Name, waitErr, logPath))
			} else {
				h.addNotice(chat.NoticeSuccess, fmt.Sprintf("Team worker %s finished. Review with /team list.", wt.Name))
			}
		}
		if h.engine != nil {
			h.engine.Update(update)
			h.engine.RequestRender()
		} else {
			update()
		}
	}()
	return nil
}

func (h *Host) teamDiff(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		h.addNotice(chat.NoticeWarning, "Usage: /team diff <name>")
		return
	}
	mgr, err := h.teamManager()
	if err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	diff, err := mgr.Diff(context.Background(), name)
	if err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	if strings.TrimSpace(diff) == "" {
		h.addNotice(chat.NoticeInfo, "No changes in "+name+" yet.")
		return
	}
	h.addNotice(chat.NoticeInfo, diff)
}

func (h *Host) teamMerge(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		h.addNotice(chat.NoticeWarning, "Usage: /team merge <name>")
		return
	}
	mgr, err := h.teamManager()
	if err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	out, err := mgr.Merge(context.Background(), name)
	if err != nil {
		h.addNotice(chat.NoticeError, "Merge failed: "+err.Error()+"\n"+strings.TrimSpace(out))
		return
	}
	h.addNotice(chat.NoticeSuccess, "Merged "+name+" into the current branch.")
}

func (h *Host) teamDiscard(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		h.addNotice(chat.NoticeWarning, "Usage: /team discard <name>")
		return
	}
	if worker := h.teamWorker(name); worker != nil && !worker.Finished {
		h.addNotice(chat.NoticeWarning, "Worker "+name+" is still running. Stop it first with /team stop "+name+".")
		return
	}
	mgr, err := h.teamManager()
	if err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	if err := mgr.Remove(context.Background(), name, true); err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	h.addNotice(chat.NoticeSuccess, "Discarded "+name+".")
}

func (h *Host) teamStop(name string) {
	name = strings.TrimSpace(name)
	worker := h.teamWorker(name)
	if worker == nil || worker.Finished || worker.Cmd == nil || worker.Cmd.Process == nil {
		h.addNotice(chat.NoticeInfo, "No running worker named "+name+".")
		return
	}
	if err := worker.Cmd.Process.Kill(); err != nil {
		h.addNotice(chat.NoticeError, "Stop failed: "+err.Error())
		return
	}
	h.addNotice(chat.NoticeSuccess, "Stopped "+name+".")
}

// openTeamPanel shows the worktrees with worker status, diff stat, and the
// full diff on Enter.
func (h *Host) openTeamPanel() {
	mgr, err := h.teamManager()
	if err != nil {
		h.addNotice(chat.NoticeError, "Team worktrees unavailable: "+err.Error())
		return
	}
	ctx := context.Background()
	build := func() []overlay.ListRow {
		list, err := mgr.List(ctx)
		if err != nil {
			return nil
		}
		rows := make([]overlay.ListRow, 0, len(list))
		for _, wt := range list {
			worker := h.teamWorker(wt.Name)
			status := "idle"
			switch {
			case worker != nil && !worker.Finished:
				status = "running"
			case worker != nil && worker.Err != nil:
				status = "failed"
			case worker != nil:
				status = "done"
			}
			stat, _ := mgr.DiffStat(ctx, wt.Name)
			diff, _ := mgr.Diff(ctx, wt.Name)
			state := "clean"
			if wt.Dirty {
				state = "modified"
			}
			rows = append(rows, overlay.ListRow{
				ID:          wt.Name,
				Name:        wt.Name,
				Meta:        status + " · " + wt.Branch,
				StateLabel:  state,
				Description: firstRowLine(stat),
				DetailBody:  diff,
				SearchText:  wt.Name + " " + wt.Branch + " " + stat,
				Enabled:     true,
			})
		}
		return rows
	}
	var panel *overlay.ListPanel
	panel = overlay.NewListPanel(build(), overlay.ListPanelOptions{
		Glyph:             "⑂",
		Title:             "Team Worktrees",
		Tagline:           "each worker edits its own checkout; merge the winner or discard the rest",
		Searchable:        true,
		ShowStatusDot:     true,
		ShowInlineDesc:    true,
		OpenDetailOnEnter: true,
		SearchHint:        "Filter by name, branch, or diff stat...",
		EmptyMessage:      "No team worktrees yet · start one with /team <n> <task>",
		Hints:             "↑/↓ navigate · Enter diff · Ctrl+M merge · Ctrl+D discard · Ctrl+S stop · Esc close",
		Shortcuts:         map[rune]string{'m': "merge", 'd': "discard", 's': "stop"},
		ConfirmActions:    map[string]string{"merge": "merge", "discard": "discard"},
		OnAction: func(row overlay.ListRow, key string) {
			switch key {
			case "merge":
				h.teamMerge(row.ID)
			case "discard":
				h.teamDiscard(row.ID)
			case "stop":
				h.teamStop(row.ID)
			default:
				return
			}
			panel.Reload(build())
		},
		OnCancel: h.dismissOverlay,
	})
	h.showWideCard(panel)
}

// firstRowLine keeps a multi-line diff stat to one row-sized line.
func firstRowLine(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		return text[:i]
	}
	return text
}
