package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/runtime"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/tui-go/term"
)

type notification struct{ title, body string }

// fakeNotifier records desktop notifications; calls is buffered so the
// host's fire-and-forget goroutine never blocks.
type fakeNotifier struct {
	mu    sync.Mutex
	all   []notification
	calls chan notification
}

func newFakeNotifier() *fakeNotifier {
	return &fakeNotifier{calls: make(chan notification, 16)}
}

func (f *fakeNotifier) Notify(title, body string) error {
	n := notification{title: title, body: body}
	f.mu.Lock()
	f.all = append(f.all, n)
	f.mu.Unlock()
	f.calls <- n
	return nil
}

func (f *fakeNotifier) next(t *testing.T) notification {
	t.Helper()
	select {
	case n := <-f.calls:
		return n
	case <-time.After(2 * time.Second):
		t.Fatal("expected a notification, got none")
		return notification{}
	}
}

func (f *fakeNotifier) assertNone(t *testing.T) {
	t.Helper()
	select {
	case n := <-f.calls:
		t.Fatalf("unexpected notification: %+v", n)
	case <-time.After(200 * time.Millisecond):
	}
}

// newNotifyTestHost builds a headless host with an injected notifier and
// default notification settings.
func newNotifyTestHost(t *testing.T, notifier Notifier) *Host {
	t.Helper()
	h, _ := newTestHost(t, 80, 24)
	h.notifier = notifier
	h.settings = setting.New(setting.NewData())
	h.lastNotifyAt = make(map[notifyKind]time.Time)
	return h
}

func TestNotificationsAllowed(t *testing.T) {
	t.Setenv("NO_NOTIFY", "")
	if notificationsAllowed(term.NewHeadless(80, 24)) {
		t.Fatal("headless terminal should not notify")
	}
	if !notificationsAllowed(nil) {
		t.Fatal("a real terminal (nil = TTY) should notify")
	}
	t.Setenv("NO_NOTIFY", "1")
	if notificationsAllowed(nil) {
		t.Fatal("NO_NOTIFY should suppress notifications")
	}
}

func TestHostNotifierInjection(t *testing.T) {
	headless := term.NewHeadless(80, 24)
	if got := hostNotifier(Options{Terminal: headless}); got != nil {
		t.Fatalf("headless host got notifier %T, want none", got)
	}
	fake := newFakeNotifier()
	if got := hostNotifier(Options{Terminal: headless, Notifier: fake}); got != fake {
		t.Fatalf("injected notifier was not used: %T", got)
	}
	t.Setenv("NO_NOTIFY", "")
	if got := hostNotifier(Options{}); got == nil {
		t.Fatal("interactive host should get the platform notifier")
	}
}

func TestTurnEndNotificationThreshold(t *testing.T) {
	fake := newFakeNotifier()
	h := newNotifyTestHost(t, fake)

	// A short turn while focused stays silent.
	h.turnStartedAt = time.Now().Add(-5 * time.Second)
	h.turnEndNotification(nil, core.Result{StopReason: core.StopEndTurn})
	fake.assertNone(t)

	// Past the 30s default threshold it reports success.
	h.turnStartedAt = time.Now().Add(-31 * time.Second)
	h.turnEndNotification(nil, core.Result{StopReason: core.StopEndTurn})
	got := fake.next(t)
	if !strings.Contains(got.title, "turn finished") || !strings.Contains(got.body, "The turn finished") {
		t.Fatalf("notification = %+v, want finished wording", got)
	}

	// A failed long turn says so, with the error.
	h.lastNotifyAt[notifyTurnEnd] = time.Time{}
	h.turnStartedAt = time.Now().Add(-time.Minute)
	h.turnEndNotification(errors.New("provider exploded"), core.Result{})
	got = fake.next(t)
	if !strings.Contains(got.title, "turn failed") || !strings.Contains(got.body, "provider exploded") {
		t.Fatalf("notification = %+v, want failure wording", got)
	}
}

func TestTurnEndNotificationUnfocusedAndCanceled(t *testing.T) {
	fake := newFakeNotifier()
	h := newNotifyTestHost(t, fake)

	// Short turn, but the terminal is unfocused: still worth a ping.
	h.unfocusedSince = time.Now().Add(-time.Minute)
	h.turnStartedAt = time.Now().Add(-time.Second)
	h.turnEndNotification(nil, core.Result{StopReason: core.StopEndTurn})
	fake.next(t)
	h.unfocusedSince = time.Time{}

	// Canceled turns never notify, however long they ran.
	h.lastNotifyAt[notifyTurnEnd] = time.Time{}
	h.turnStartedAt = time.Now().Add(-time.Hour)
	h.turnEndNotification(context.Canceled, core.Result{StopReason: core.StopCanceled})
	fake.assertNone(t)
}

func TestTurnEndNotificationDebounce(t *testing.T) {
	fake := newFakeNotifier()
	h := newNotifyTestHost(t, fake)

	h.turnStartedAt = time.Now().Add(-time.Minute)
	h.turnEndNotification(nil, core.Result{StopReason: core.StopEndTurn})
	fake.next(t)

	// A second long turn inside the cooldown stays silent.
	h.turnStartedAt = time.Now().Add(-time.Minute)
	h.turnEndNotification(nil, core.Result{StopReason: core.StopEndTurn})
	fake.assertNone(t)

	// Once the cooldown has passed it notifies again.
	h.lastNotifyAt[notifyTurnEnd] = time.Now().Add(-notifyCooldown)
	h.turnStartedAt = time.Now().Add(-time.Minute)
	h.turnEndNotification(nil, core.Result{StopReason: core.StopEndTurn})
	fake.next(t)
}

func TestTurnEndNotificationRespectsSettings(t *testing.T) {
	fake := newFakeNotifier()
	h := newNotifyTestHost(t, fake)
	off := false
	h.settings = setting.New(&setting.Data{Notifications: setting.NotificationSettings{TurnEnd: &off}})

	h.turnStartedAt = time.Now().Add(-time.Hour)
	h.turnEndNotification(nil, core.Result{StopReason: core.StopEndTurn})
	fake.assertNone(t)
}

func TestApprovalNotificationOnPermissionPrompt(t *testing.T) {
	fake := newFakeNotifier()
	h := newNotifyTestHost(t, fake)

	newApproval := func(id string) *runtime.PermGateRequest {
		return &runtime.PermGateRequest{
			Context:     context.Background(),
			RequestID:   id,
			ToolCallID:  "call-" + id,
			ToolName:    "Bash",
			Description: "Run go test",
			Input:       map[string]any{"command": "go test ./..."},
			Response:    make(chan runtime.PermGateResponse, 1),
		}
	}

	h.presentApproval(newApproval("one"))
	h.Engine().RenderNow()
	got := fake.next(t)
	if !strings.Contains(got.title, "approval needed") || !strings.Contains(got.body, "Bash") || !strings.Contains(got.body, "waiting for approval") {
		t.Fatalf("notification = %+v, want approval wording", got)
	}

	// Resolve the prompt, then a second approval inside the cooldown is quiet.
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 'y'})
	h.Engine().RenderNow()
	h.presentApproval(newApproval("two"))
	h.Engine().RenderNow()
	fake.assertNone(t)
}

func TestMissionNotifications(t *testing.T) {
	fake := newFakeNotifier()
	h := newNotifyTestHost(t, fake)
	h.autoPilot.Mission = "ship the feature"
	h.autoPilot.MissionState = setting.MissionRunning

	h.pauseMissionNotify()
	got := fake.next(t)
	if !strings.Contains(got.title, "mission paused") || !strings.Contains(got.body, "ship the feature") {
		t.Fatalf("notification = %+v, want paused wording", got)
	}

	// Already paused: no second notification.
	h.pauseMissionNotify()
	fake.assertNone(t)

	// A turn ending right behind the hand-back does not ring twice.
	h.turnStartedAt = time.Now().Add(-time.Minute)
	h.turnEndNotification(nil, core.Result{StopReason: core.StopEndTurn})
	fake.assertNone(t)

	// Completing the mission reports it.
	h.lastNotifyAt = make(map[notifyKind]time.Time)
	h.autoPilot.MissionState = setting.MissionRunning
	h.finishMission()
	got = fake.next(t)
	if !strings.Contains(got.title, "mission complete") {
		t.Fatalf("notification = %+v, want complete wording", got)
	}
}

func TestMissionNotificationRespectsSettings(t *testing.T) {
	fake := newFakeNotifier()
	h := newNotifyTestHost(t, fake)
	off := false
	h.settings = setting.New(&setting.Data{Notifications: setting.NotificationSettings{Mission: &off}})
	h.autoPilot.Mission = "quiet mission"
	h.autoPilot.MissionState = setting.MissionRunning
	h.pauseMissionNotify()
	fake.assertNone(t)
}

func TestClipNotification(t *testing.T) {
	long := strings.Repeat("word ", 100)
	got := clipNotification("line one\nline two " + long)
	if strings.Contains(got, "\n") {
		t.Fatalf("clipNotification kept a line break: %q", got)
	}
	if len([]rune(got)) > notifyBodyLimit {
		t.Fatalf("clipNotification = %d runes, want <= %d", len([]rune(got)), notifyBodyLimit)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("clipped text should end in an ellipsis: %q", got)
	}
}
