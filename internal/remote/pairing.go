package remote

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// PairingCodeAlphabet is the unambiguous alphabet used to generate
	// pairing codes (no 0/O or 1/I).
	PairingCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	// PairingCodeLength is the number of generated code characters before
	// grouping (six characters, a hyphen, then two characters).
	PairingCodeLength = 8
	// PairingTTL is how long a newly created pairing code remains valid.
	PairingTTL = 10 * time.Minute
)

// expiredOfferRetention keeps recently expired pairing offers around so
// Status can still report "expired" after a restart, matching the desktop
// app's pairing UX. Offers older than this are pruned.
const expiredOfferRetention = 24 * time.Hour

// NormalizePairingCode strips non-alphanumeric characters, uppercases the
// rest, and returns a canonical "XXXXXX-XX" code. It returns "" when the
// cleaned value does not contain exactly eight characters.
func NormalizePairingCode(code string) string {
	var b strings.Builder
	b.Grow(PairingCodeLength)
	for _, r := range strings.ToUpper(code) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	clean := b.String()
	if len(clean) != PairingCodeLength {
		return ""
	}
	return clean[:6] + "-" + clean[6:]
}

// FormatPairingCode joins a signaling address and pairing code into the
// shareable "address#XXXXXX-XX" form. LAN http:// addresses are rendered
// without the scheme (and parsed back as http), matching the Omnia desktop
// pairing code format; https:// addresses keep their scheme.
func FormatPairingCode(address, code string) string {
	addr := strings.TrimRight(strings.TrimSpace(address), "/")
	if !strings.HasPrefix(strings.ToLower(addr), "https://") {
		if rest, ok := strings.CutPrefix(strings.ToLower(addr), "http://"); ok {
			addr = addr[len(addr)-len(rest):]
		}
	}
	normalized := NormalizePairingCode(code)
	if normalized == "" {
		normalized = strings.ToUpper(strings.TrimSpace(code))
	}
	return addr + "#" + normalized
}

// ParsePairingCode parses an "address#code" pairing value. It requires a
// non-empty address and a valid pairing code, and returns an http(s) server
// URL with any trailing slash removed.
func ParsePairingCode(value string) (serverURL, code string, ok bool) {
	value = strings.TrimSpace(value)
	idx := strings.LastIndex(value, "#")
	if idx <= 0 {
		return "", "", false
	}
	addr := strings.TrimRight(strings.TrimSpace(value[:idx]), "/")
	if addr == "" {
		return "", "", false
	}
	normalized := NormalizePairingCode(value[idx+1:])
	if normalized == "" {
		return "", "", false
	}
	lower := strings.ToLower(addr)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		addr = "http://" + addr
	}
	parsed, err := url.Parse(addr)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", "", false
	}
	return strings.TrimRight(addr, "/"), normalized, true
}

// canonicalPairingCode returns the normalized code when valid, otherwise a
// trimmed uppercase fallback so hashing/MAC helpers remain deterministic for
// arbitrary inputs.
func canonicalPairingCode(code string) string {
	if normalized := NormalizePairingCode(code); normalized != "" {
		return normalized
	}
	return strings.ToUpper(strings.TrimSpace(code))
}

// PairingCodeHash returns the lowercase hex SHA-256 of the normalized pairing
// code, used for discovery lookups without broadcasting the code itself.
func PairingCodeHash(code string) string {
	sum := sha256.Sum256([]byte(canonicalPairingCode(code)))
	return hex.EncodeToString(sum[:])
}

// PairingDiscoveryMAC returns the lowercase hex HMAC-SHA256 authenticating a
// discovery response for the given pairing code, probe nonce, and host URL.
func PairingDiscoveryMAC(code, nonce, url string) string {
	key := sha256.Sum256([]byte(canonicalPairingCode(code)))
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(nonce))
	mac.Write([]byte{0})
	mac.Write([]byte(url))
	return hex.EncodeToString(mac.Sum(nil))
}

// PairingOffer is a pending pairing code advertised by a host.
type PairingOffer struct {
	Code      string `json:"code"`
	Name      string `json:"name,omitempty"`
	CreatedAt int64  `json:"createdAt"` // unix milliseconds
	ExpiresAt int64  `json:"expiresAt"`
}

// PairingManagerOptions configures a PairingManager.
type PairingManagerOptions struct {
	File string
	Now  func() time.Time
	TTL  time.Duration
	Rand io.Reader
}

// PairingManager tracks pending single-use pairing codes, optionally
// persisting them as a JSON array.
type PairingManager struct {
	mu     sync.Mutex
	file   string
	now    func() time.Time
	ttl    time.Duration
	rand   io.Reader
	offers map[string]PairingOffer
}

// NewPairingManager constructs a manager. When opts.File is non-empty, any
// existing offers are loaded; unreadable or corrupt files are treated as empty
// so a bad file never prevents a host from starting.
func NewPairingManager(opts PairingManagerOptions) *PairingManager {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = PairingTTL
	}
	rng := opts.Rand
	if rng == nil {
		rng = rand.Reader
	}
	m := &PairingManager{
		file:   opts.File,
		now:    now,
		ttl:    ttl,
		rand:   rng,
		offers: make(map[string]PairingOffer),
	}
	m.load()
	return m
}

func (m *PairingManager) load() {
	if m.file == "" {
		return
	}
	data, err := os.ReadFile(m.file)
	if err != nil {
		return
	}
	var stored []PairingOffer
	if err := json.Unmarshal(data, &stored); err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, offer := range stored {
		key := NormalizePairingCode(offer.Code)
		if key == "" {
			continue
		}
		offer.Code = key
		m.offers[key] = offer
	}
}

// pruneLocked removes offers that expired longer than expiredOfferRetention
// ago, returning true when anything was removed.
func (m *PairingManager) pruneLocked(now time.Time) bool {
	changed := false
	for key, offer := range m.offers {
		expires := time.UnixMilli(offer.ExpiresAt)
		if now.After(expires.Add(expiredOfferRetention)) {
			delete(m.offers, key)
			changed = true
		}
	}
	return changed
}

func (m *PairingManager) persistLocked() {
	if m.file == "" {
		return
	}
	offers := make([]PairingOffer, 0, len(m.offers))
	for _, offer := range m.offers {
		offers = append(offers, offer)
	}
	sort.Slice(offers, func(i, j int) bool {
		if offers[i].CreatedAt != offers[j].CreatedAt {
			return offers[i].CreatedAt < offers[j].CreatedAt
		}
		return offers[i].Code < offers[j].Code
	})
	data, err := json.MarshalIndent(offers, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	_ = writeFileAtomic(m.file, data, 0o600)
}

func (m *PairingManager) generateCodeLocked() string {
	const alphabetLen = len(PairingCodeAlphabet)
	buf := make([]byte, PairingCodeLength)
	for attempt := 0; attempt < 100; attempt++ {
		if _, err := io.ReadFull(m.rand, buf); err != nil {
			// crypto/rand failures are practically impossible; fall back to
			// time-derived bytes rather than failing Create (no error return).
			now := m.now().UnixNano()
			for i := range buf {
				buf[i] = byte(now >> (uint(i%8) * 8))
			}
		}
		var b strings.Builder
		b.Grow(PairingCodeLength)
		for _, v := range buf {
			b.WriteByte(PairingCodeAlphabet[int(v)%alphabetLen])
		}
		code := NormalizePairingCode(b.String())
		if _, exists := m.offers[code]; !exists {
			return code
		}
	}
	// Last resort: return the last generated value (will overwrite on insert).
	var b strings.Builder
	b.Grow(PairingCodeLength)
	for _, v := range buf {
		b.WriteByte(PairingCodeAlphabet[int(v)%alphabetLen])
	}
	return NormalizePairingCode(b.String())
}

// Create generates and records a new pairing offer.
func (m *PairingManager) Create(name string) PairingOffer {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.pruneLocked(now)
	code := m.generateCodeLocked()
	created := now.UnixMilli()
	offer := PairingOffer{
		Code:      code,
		Name:      strings.TrimSpace(name),
		CreatedAt: created,
		ExpiresAt: created + m.ttl.Milliseconds(),
	}
	m.offers[code] = offer
	m.persistLocked()
	return offer
}

// Status reports whether code is "valid", "expired", or "unknown".
func (m *PairingManager) Status(code string) string {
	normalized := NormalizePairingCode(code)
	if normalized == "" {
		return "unknown"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if m.pruneLocked(now) {
		m.persistLocked()
	}
	offer, ok := m.offers[normalized]
	if !ok {
		return "unknown"
	}
	if now.Before(time.UnixMilli(offer.ExpiresAt)) {
		return "valid"
	}
	return "expired"
}

// List returns currently valid pairing offers ordered by creation time.
func (m *PairingManager) List() []PairingOffer {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if m.pruneLocked(now) {
		m.persistLocked()
	}
	offers := make([]PairingOffer, 0, len(m.offers))
	for _, offer := range m.offers {
		if now.Before(time.UnixMilli(offer.ExpiresAt)) {
			offers = append(offers, offer)
		}
	}
	sort.Slice(offers, func(i, j int) bool {
		if offers[i].CreatedAt != offers[j].CreatedAt {
			return offers[i].CreatedAt < offers[j].CreatedAt
		}
		return offers[i].Code < offers[j].Code
	})
	return offers
}

// Get returns a currently valid offer by code (raw or normalized).
func (m *PairingManager) Get(code string) (PairingOffer, bool) {
	normalized := NormalizePairingCode(code)
	if normalized == "" {
		return PairingOffer{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if m.pruneLocked(now) {
		m.persistLocked()
	}
	offer, ok := m.offers[normalized]
	if !ok || !now.Before(time.UnixMilli(offer.ExpiresAt)) {
		return PairingOffer{}, false
	}
	return offer, true
}

// Cancel removes a pending valid offer. It reports whether an active offer was
// removed.
func (m *PairingManager) Cancel(code string) bool {
	normalized := NormalizePairingCode(code)
	if normalized == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if m.pruneLocked(now) {
		m.persistLocked()
	}
	offer, ok := m.offers[normalized]
	if !ok || !now.Before(time.UnixMilli(offer.ExpiresAt)) {
		return false
	}
	delete(m.offers, normalized)
	m.persistLocked()
	return true
}

// Claim consumes a valid single-use offer. It returns false for unknown or
// expired codes.
func (m *PairingManager) Claim(code string) (PairingOffer, bool) {
	normalized := NormalizePairingCode(code)
	if normalized == "" {
		return PairingOffer{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if m.pruneLocked(now) {
		m.persistLocked()
	}
	offer, ok := m.offers[normalized]
	if !ok || !now.Before(time.UnixMilli(offer.ExpiresAt)) {
		return PairingOffer{}, false
	}
	delete(m.offers, normalized)
	m.persistLocked()
	return offer, true
}

// writeFileAtomic writes data to path with perm using a temp file and rename,
// creating parent directories with 0700 permissions.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("empty path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".remote-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
