// Package contextpack builds a canonical, prefix-cache-aware layout of model
// context. Stable slots (tools, system, repo map, recipe, history) form the
// cacheable prefix; user input, reminders, and tool results go in the dynamic
// tail. Build returns byte-identical output for identical inputs and a
// fingerprint over the stable prefix so callers can tell when a change
// invalidates the cacheable prefix.
package contextpack

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Separator joins non-empty blocks, slots, and tail entries in rendered
// context. It appears only between two non-empty pieces: never leading,
// trailing, or doubled around an empty slot or block.
const Separator = "\n\n"

// Slot identifies a stable region of the request prefix. Slots render in the
// fixed order returned by Slots, regardless of the order callers set them.
type Slot string

const (
	SlotTools   Slot = "tools"
	SlotSystem  Slot = "system"
	SlotRepoMap Slot = "repo-map"
	SlotRecipe  Slot = "recipe"
	SlotHistory Slot = "history"
)

// slotOrder is the single source of slot ordering. Renders and fingerprints
// walk this array, never a map, so output is deterministic.
var slotOrder = [...]Slot{
	SlotTools,
	SlotSystem,
	SlotRepoMap,
	SlotRecipe,
	SlotHistory,
}

const slotCount = len(slotOrder)

// Slots returns the stable slots in canonical render order.
func Slots() []Slot {
	return slices.Clone(slotOrder[:])
}

func slotIndex(slot Slot) int {
	for i, candidate := range slotOrder {
		if candidate == slot {
			return i
		}
	}
	return -1
}

var (
	// ErrUnknownSlot is returned by SetSlot for a slot outside the stable set.
	ErrUnknownSlot = errors.New("contextpack: unknown slot")
	// ErrUnknownTailKind is returned by AppendTail for an unrecognized kind.
	ErrUnknownTailKind = errors.New("contextpack: unknown tail kind")
)

// Block is one immutable chunk of content inside a stable slot. ID names the
// chunk for diagnostics and fingerprinting; Text is rendered verbatim. Blocks
// with empty Text are ignored.
type Block struct {
	ID   string
	Text string
}

// TailKind identifies the role of a dynamic tail entry.
type TailKind string

const (
	TailUserInput  TailKind = "user-input"
	TailReminder   TailKind = "reminder"
	TailToolResult TailKind = "tool-result"
)

func validTailKind(kind TailKind) bool {
	switch kind {
	case TailUserInput, TailReminder, TailToolResult:
		return true
	default:
		return false
	}
}

// TailEntry is one dynamic piece of the request tail. Kind is provenance
// metadata and is not rendered; Text is rendered verbatim. Entries with empty
// Text are ignored.
type TailEntry struct {
	Kind TailKind
	Text string
}

// Fingerprint is the hex-encoded SHA-256 digest of a layout's stable prefix.
// Equal prefixes produce equal fingerprints; any change to a non-empty stable
// slot, block ID, or block text produces a different fingerprint. The dynamic
// tail is not part of the fingerprint.
type Fingerprint string

// Short returns a display-friendly prefix of the fingerprint. It returns ""
// for an empty fingerprint.
func (f Fingerprint) Short() string {
	const n = 12
	if len(f) <= n {
		return string(f)
	}
	return string(f[:n])
}

// Builder collects stable slot content and dynamic tail entries. Set stable
// slots before appending dynamic tail entries for a turn. A Builder is not
// safe for concurrent use; snapshots returned by Build are immutable values.
type Builder struct {
	slots           [slotCount][]Block
	tail            []TailEntry
	built           bool
	lastFingerprint Fingerprint
}

// NewBuilder returns an empty Builder. The zero value is also ready to use.
func NewBuilder() *Builder {
	return &Builder{}
}

// SetSlot replaces the blocks of a stable slot. Callers normally set each
// stable slot once; replacing a slot with different content changes the
// prefix fingerprint and invalidates the cacheable prefix on the next Build.
// Calling SetSlot with the same content does not invalidate it. Blocks are
// copied, and passing no blocks clears the slot.
func (b *Builder) SetSlot(slot Slot, blocks ...Block) error {
	i := slotIndex(slot)
	if i < 0 {
		return fmt.Errorf("%w: %q", ErrUnknownSlot, slot)
	}
	if len(blocks) == 0 {
		b.slots[i] = nil
		return nil
	}
	b.slots[i] = slices.Clone(blocks)
	return nil
}

// AppendTail appends dynamic entries in caller order. Entries with empty Text
// are ignored. A batch containing an unknown Kind is rejected without
// appending anything. Appending tail entries never changes the stable prefix
// fingerprint.
func (b *Builder) AppendTail(entries ...TailEntry) error {
	for _, entry := range entries {
		if !validTailKind(entry.Kind) {
			return fmt.Errorf("%w: %q", ErrUnknownTailKind, entry.Kind)
		}
	}
	for _, entry := range entries {
		if entry.Text == "" {
			continue
		}
		b.tail = append(b.tail, entry)
	}
	return nil
}

// Build returns an immutable canonical layout and its stable-prefix
// fingerprint. Rebuilding without changes returns byte-identical output and
// the same fingerprint. Layout.PrefixChanged reports whether the stable prefix
// differs from the previous Build on this Builder.
func (b *Builder) Build() (Layout, Fingerprint) {
	fingerprint := b.prefixFingerprint()
	changed := b.built && fingerprint != b.lastFingerprint
	b.built = true
	b.lastFingerprint = fingerprint

	layout := Layout{
		fingerprint:   fingerprint,
		prefixChanged: changed,
	}
	for i := range b.slots {
		layout.slots[i] = slices.Clone(b.slots[i])
	}
	layout.tail = slices.Clone(b.tail)
	return layout, fingerprint
}

const fingerprintDomain = "san.contextpack.prefix.v1"

func (b *Builder) prefixFingerprint() Fingerprint {
	buf := make([]byte, 0, 256)
	buf = append(buf, fingerprintDomain...)
	for i, slot := range slotOrder {
		blocks := visibleBlocks(b.slots[i])
		if len(blocks) == 0 {
			continue
		}
		buf = appendField(buf, string(slot))
		buf = binary.BigEndian.AppendUint64(buf, uint64(len(blocks)))
		for _, block := range blocks {
			buf = appendField(buf, block.ID)
			buf = appendField(buf, block.Text)
		}
	}
	sum := sha256.Sum256(buf)
	return Fingerprint(hex.EncodeToString(sum[:]))
}

// appendField length-prefixes s so adjacent fields cannot collide.
func appendField(buf []byte, s string) []byte {
	buf = binary.BigEndian.AppendUint64(buf, uint64(len(s)))
	return append(buf, s...)
}

// Layout is an immutable canonical snapshot of one request: stable slots in
// fixed slot order plus dynamic tail entries in append order. Accessors
// return copies, so callers cannot mutate a snapshot after Build.
type Layout struct {
	fingerprint   Fingerprint
	prefixChanged bool
	slots         [slotCount][]Block
	tail          []TailEntry
}

// Fingerprint returns the stable-prefix fingerprint.
func (l Layout) Fingerprint() Fingerprint {
	return l.fingerprint
}

// PrefixChanged reports whether the stable prefix differs from the previous
// Build on the Builder that produced this layout. It is false on the first
// Build and on any rebuild whose stable prefix is unchanged, including
// tail-only appends.
func (l Layout) PrefixChanged() bool {
	return l.prefixChanged
}

// Slot returns a copy of the blocks set for slot, in insertion order. It
// returns nil for an unknown or unset slot.
func (l Layout) Slot(slot Slot) []Block {
	i := slotIndex(slot)
	if i < 0 {
		return nil
	}
	return slices.Clone(l.slots[i])
}

// TailEntries returns a copy of the dynamic tail entries in append order.
func (l Layout) TailEntries() []TailEntry {
	return slices.Clone(l.tail)
}

// Prefix renders the stable prefix: non-empty slots in canonical order, with
// each slot's non-empty blocks joined by Separator and non-empty slots joined
// by Separator. It returns "" when the prefix is empty.
func (l Layout) Prefix() string {
	parts := make([]string, 0, slotCount)
	for i := range slotOrder {
		if text := renderBlocks(l.slots[i]); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, Separator)
}

// Tail renders non-empty dynamic tail entries in append order, joined by
// Separator. It returns "" when the tail is empty.
func (l Layout) Tail() string {
	parts := make([]string, 0, len(l.tail))
	for _, entry := range l.tail {
		if entry.Text == "" {
			continue
		}
		parts = append(parts, entry.Text)
	}
	return strings.Join(parts, Separator)
}

// Render returns the full canonical context: non-empty prefix and tail joined
// by Separator. Empty pieces contribute nothing, so the result never has
// leading, trailing, or repeated separators.
func (l Layout) Render() string {
	prefix, tail := l.Prefix(), l.Tail()
	switch {
	case prefix == "":
		return tail
	case tail == "":
		return prefix
	default:
		return prefix + Separator + tail
	}
}

// String implements fmt.Stringer by returning Render.
func (l Layout) String() string {
	return l.Render()
}

func visibleBlocks(blocks []Block) []Block {
	out := make([]Block, 0, len(blocks))
	for _, block := range blocks {
		if block.Text == "" {
			continue
		}
		out = append(out, block)
	}
	return out
}

func renderBlocks(blocks []Block) string {
	visible := visibleBlocks(blocks)
	if len(visible) == 0 {
		return ""
	}
	parts := make([]string, len(visible))
	for i, block := range visible {
		parts[i] = block.Text
	}
	return strings.Join(parts, Separator)
}
