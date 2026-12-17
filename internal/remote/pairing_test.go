package remote

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{t: t} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestPairingConstantsAndAlphabet(t *testing.T) {
	if len(PairingCodeAlphabet) != 32 {
		t.Fatalf("alphabet length = %d, want 32", len(PairingCodeAlphabet))
	}
	seen := map[rune]bool{}
	for _, r := range PairingCodeAlphabet {
		if seen[r] {
			t.Fatalf("duplicate rune %q in alphabet", r)
		}
		seen[r] = true
		if !((r >= 'A' && r <= 'Z') || (r >= '2' && r <= '9')) {
			t.Fatalf("unexpected alphabet rune %q", r)
		}
	}
	for _, forbidden := range []rune{'0', '1', 'I', 'O'} {
		if seen[forbidden] {
			t.Fatalf("ambiguous rune %q present in alphabet", forbidden)
		}
	}
	if PairingCodeLength != 8 {
		t.Fatalf("PairingCodeLength = %d, want 8", PairingCodeLength)
	}
	if PairingTTL != 10*time.Minute {
		t.Fatalf("PairingTTL = %v, want 10m", PairingTTL)
	}
	if DiscoveryPort != 39576 {
		t.Fatalf("DiscoveryPort = %d, want 39576", DiscoveryPort)
	}
	if DiscoveryTimeout != 1800*time.Millisecond {
		t.Fatalf("DiscoveryTimeout = %v, want 1800ms", DiscoveryTimeout)
	}
	wantStun := []string{
		"stun:stun.l.google.com:19302",
		"stun:stun1.l.google.com:19302",
		"stun:stun2.l.google.com:19302",
		"stun:stun3.l.google.com:19302",
		"stun:stun4.l.google.com:19302",
	}
	if len(StunServers) != len(wantStun) {
		t.Fatalf("StunServers = %v, want %v", StunServers, wantStun)
	}
	for i := range wantStun {
		if StunServers[i] != wantStun[i] {
			t.Fatalf("StunServers[%d] = %q, want %q", i, StunServers[i], wantStun[i])
		}
	}
}

func TestNormalizePairingCode(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"abcdefgh", "ABCDEF-GH"},
		{"ABCDEFGH", "ABCDEF-GH"},
		{"abc-def-gh", "ABCDEF-GH"},
		{"  ab cd ef gh  ", "ABCDEF-GH"},
		{"a1b2c3d4", "A1B2C3-D4"},
		{"ABCDEF-GH", "ABCDEF-GH"},
		{"ABCDEFG", ""},
		{"ABCDEFGHI", ""},
		{"", ""},
		{"---", ""},
		{"ABCDEF-!@#$GH", "ABCDEF-GH"},
		{"23456789", "234567-89"},
	}
	for _, tc := range cases {
		if got := NormalizePairingCode(tc.in); got != tc.want {
			t.Errorf("NormalizePairingCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatParsePairingCode(t *testing.T) {
	value := FormatPairingCode("http://192.168.1.5:8080/", "abcdefgh")
	if value != "192.168.1.5:8080#ABCDEF-GH" {
		t.Fatalf("FormatPairingCode = %q", value)
	}
	url, code, ok := ParsePairingCode(value)
	if !ok || url != "http://192.168.1.5:8080" || code != "ABCDEF-GH" {
		t.Fatalf("ParsePairingCode = (%q, %q, %v)", url, code, ok)
	}
	if got := FormatPairingCode("https://omnia.example.test/", "abcdefgh"); got != "https://omnia.example.test#ABCDEF-GH" {
		t.Fatalf("FormatPairingCode https = %q", got)
	}
	if url, code, ok := ParsePairingCode("http://192.168.1.5:8080#ABCDEF-GH"); !ok || url != "http://192.168.1.5:8080" || code != "ABCDEF-GH" {
		t.Fatalf("ParsePairingCode http = (%q, %q, %v)", url, code, ok)
	}
	for _, bad := range []string{
		"",
		"ABCDEF-GH",
		"#ABCDEF-GH",
		"http://host:1#",
		"http://host:1#SHORT",
		"http://host:1#ABCDEF-GH-EXTRA",
	} {
		if u, c, ok := ParsePairingCode(bad); ok {
			t.Errorf("ParsePairingCode(%q) = (%q, %q, true), want false", bad, u, c)
		}
	}
}

func TestPairingCodeHashAndMAC(t *testing.T) {
	h1 := PairingCodeHash("ABCDEF-GH")
	h2 := PairingCodeHash("abcdefgh")
	if h1 != h2 {
		t.Fatalf("hash should normalize: %q != %q", h1, h2)
	}
	if len(h1) != 64 {
		t.Fatalf("hash length = %d, want 64", len(h1))
	}
	if h1 == PairingCodeHash("ABCDEF-GJ") {
		t.Fatal("different codes produced the same hash")
	}

	mac1 := PairingDiscoveryMAC("ABCDEF-GH", "nonce1", "http://192.168.1.5:8080")
	mac2 := PairingDiscoveryMAC("abcdefgh", "nonce1", "http://192.168.1.5:8080")
	if mac1 != mac2 {
		t.Fatalf("MAC should normalize code: %q != %q", mac1, mac2)
	}
	if len(mac1) != 64 {
		t.Fatalf("MAC length = %d, want 64", len(mac1))
	}
	if mac1 == PairingDiscoveryMAC("ABCDEF-GH", "nonce2", "http://192.168.1.5:8080") {
		t.Fatal("MAC did not change with nonce")
	}
	if mac1 == PairingDiscoveryMAC("ABCDEF-GH", "nonce1", "http://192.168.1.6:8080") {
		t.Fatal("MAC did not change with URL")
	}
	if mac1 == PairingDiscoveryMAC("ABCDEF-GJ", "nonce1", "http://192.168.1.5:8080") {
		t.Fatal("MAC did not change with code")
	}
}

func TestPairingManagerCreateClaimLifecycle(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "nested", "pairings.json")
	clock := newFakeClock(time.Unix(1_700_000_000, 0).UTC())
	manager := NewPairingManager(PairingManagerOptions{File: file, Now: clock.Now})

	offer := manager.Create("  my-laptop  ")
	if !regexp.MustCompile(`^[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{6}-[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{2}$`).MatchString(offer.Code) {
		t.Fatalf("offer code %q does not match XXXXXX-XX format", offer.Code)
	}
	if offer.Name != "my-laptop" {
		t.Fatalf("offer name = %q", offer.Name)
	}
	if offer.CreatedAt != clock.Now().UnixMilli() {
		t.Fatalf("CreatedAt = %d, want %d", offer.CreatedAt, clock.Now().UnixMilli())
	}
	if offer.ExpiresAt-offer.CreatedAt != PairingTTL.Milliseconds() {
		t.Fatalf("ExpiresAt delta = %d, want %d", offer.ExpiresAt-offer.CreatedAt, PairingTTL.Milliseconds())
	}
	if got := manager.Status(offer.Code); got != "valid" {
		t.Fatalf("Status = %q, want valid", got)
	}
	if got := manager.Status(strings.ToLower(strings.ReplaceAll(offer.Code, "-", ""))); got != "valid" {
		t.Fatalf("Status normalized lookup = %q, want valid", got)
	}
	if got := manager.Status("ZZZZ-ZZZZ"); got != "unknown" {
		t.Fatalf("Status unknown = %q", got)
	}
	list := manager.List()
	if len(list) != 1 || list[0].Code != offer.Code {
		t.Fatalf("List = %+v", list)
	}
	gotOffer, ok := manager.Get(strings.ReplaceAll(strings.ToLower(offer.Code), "-", ""))
	if !ok || gotOffer.Code != offer.Code {
		t.Fatalf("Get = (%+v, %v)", gotOffer, ok)
	}

	// File format is a JSON array with 0600 perms and 0700 parent dir.
	info, err := os.Stat(file)
	if err != nil {
		t.Fatalf("stat pairings file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("pairings file perm = %o, want 600", perm)
	}
	dirInfo, err := os.Stat(filepath.Dir(file))
	if err != nil {
		t.Fatalf("stat pairings dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("pairings dir perm = %o, want 700", perm)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var stored []PairingOffer
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("pairings file is not a JSON array: %v (%s)", err, data)
	}
	if len(stored) != 1 || stored[0].Code != offer.Code {
		t.Fatalf("stored offers = %+v", stored)
	}

	claimed, ok := manager.Claim(offer.Code)
	if !ok || claimed.Code != offer.Code {
		t.Fatalf("first Claim = (%+v, %v)", claimed, ok)
	}
	if _, ok := manager.Claim(offer.Code); ok {
		t.Fatal("second Claim succeeded for single-use code")
	}
	if got := manager.Status(offer.Code); got != "unknown" {
		t.Fatalf("Status after claim = %q, want unknown", got)
	}
	if len(manager.List()) != 0 {
		t.Fatalf("List after claim = %+v", manager.List())
	}
}

func TestPairingManagerExpiryStatusAcrossRestartAndCancel(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "pairings.json")
	start := time.Unix(1_700_100_000, 0).UTC()
	clock := newFakeClock(start)
	manager := NewPairingManager(PairingManagerOptions{File: file, Now: clock.Now, TTL: time.Minute})
	offer := manager.Create("expiring")

	// Also verify custom TTL is honored.
	if offer.ExpiresAt-offer.CreatedAt != time.Minute.Milliseconds() {
		t.Fatalf("TTL not reflected: %d", offer.ExpiresAt-offer.CreatedAt)
	}

	// Cancel an active offer.
	cancelOffer := manager.Create("cancel-me")
	if !manager.Cancel(cancelOffer.Code) {
		t.Fatal("Cancel active offer returned false")
	}
	if manager.Cancel(cancelOffer.Code) {
		t.Fatal("second Cancel returned true")
	}
	if got := manager.Status(cancelOffer.Code); got != "unknown" {
		t.Fatalf("Status after cancel = %q", got)
	}

	clock.Advance(2 * time.Minute)
	if got := manager.Status(offer.Code); got != "expired" {
		t.Fatalf("Status after expiry = %q, want expired", got)
	}
	if manager.Cancel(offer.Code) {
		t.Fatal("Cancel expired offer returned true")
	}
	if _, ok := manager.Get(offer.Code); ok {
		t.Fatal("Get returned expired offer")
	}
	if len(manager.List()) != 0 {
		t.Fatalf("List included expired offer: %+v", manager.List())
	}
	if _, ok := manager.Claim(offer.Code); ok {
		t.Fatal("Claim accepted expired offer")
	}

	// Restart from persisted file shortly after expiry: status still reports
	// "expired" (parity with the desktop app).
	restarted := NewPairingManager(PairingManagerOptions{File: file, Now: clock.Now})
	if got := restarted.Status(offer.Code); got != "expired" {
		t.Fatalf("Status after restart = %q, want expired", got)
	}
	if len(restarted.List()) != 0 {
		t.Fatalf("restarted List = %+v, want empty", restarted.List())
	}

	// Long after expiry the offer is pruned and becomes unknown.
	clock.Advance(expiredOfferRetention + time.Hour)
	if got := restarted.Status(offer.Code); got != "unknown" {
		t.Fatalf("Status after retention = %q, want unknown", got)
	}
}

func TestPairingManagerDeterministicRandAndInMemory(t *testing.T) {
	clock := newFakeClock(time.Unix(1_700_200_000, 0).UTC())
	manager := NewPairingManager(PairingManagerOptions{
		Now:  clock.Now,
		Rand: bytes.NewReader([]byte{0, 1, 2, 3, 4, 5, 6, 7}),
	})
	offer := manager.Create("det")
	want := "ABCDEF-GH"
	if offer.Code != want {
		t.Fatalf("deterministic code = %q, want %q", offer.Code, want)
	}
	// Two in-memory managers do not share state.
	other := NewPairingManager(PairingManagerOptions{Now: clock.Now})
	if len(other.List()) != 0 {
		t.Fatalf("fresh in-memory manager has offers: %+v", other.List())
	}
}
