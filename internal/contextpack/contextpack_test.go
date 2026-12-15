package contextpack

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func testBuilder(t *testing.T) *Builder {
	t.Helper()
	b := NewBuilder()
	if err := b.SetSlot(SlotTools, Block{ID: "read", Text: "tool:read"}, Block{ID: "bash", Text: "tool:bash"}); err != nil {
		t.Fatalf("SetSlot(tools): %v", err)
	}
	if err := b.SetSlot(SlotSystem, Block{ID: "rules", Text: "system:rules"}); err != nil {
		t.Fatalf("SetSlot(system): %v", err)
	}
	if err := b.SetSlot(SlotRepoMap, Block{ID: "map", Text: "repo:map"}); err != nil {
		t.Fatalf("SetSlot(repo-map): %v", err)
	}
	if err := b.SetSlot(SlotRecipe, Block{ID: "recipe", Text: "recipe:main"}); err != nil {
		t.Fatalf("SetSlot(recipe): %v", err)
	}
	if err := b.SetSlot(SlotHistory, Block{ID: "turn-1", Text: "history:turn-1"}); err != nil {
		t.Fatalf("SetSlot(history): %v", err)
	}
	if err := b.AppendTail(
		TailEntry{Kind: TailUserInput, Text: "user:hello"},
		TailEntry{Kind: TailReminder, Text: "reminder:env"},
	); err != nil {
		t.Fatalf("AppendTail: %v", err)
	}
	return b
}

func TestNoOpBuildIsByteIdentical(t *testing.T) {
	b := testBuilder(t)

	wantLayout, wantFP := b.Build()
	if wantLayout.PrefixChanged() {
		t.Fatal("first Build reported PrefixChanged")
	}
	wantPrefix, wantTail, wantRender := wantLayout.Prefix(), wantLayout.Tail(), wantLayout.Render()

	for i := range 20 {
		layout, fp := b.Build()
		if fp != wantFP {
			t.Fatalf("build %d fingerprint = %q, want %q", i, fp, wantFP)
		}
		if layout.Fingerprint() != wantFP {
			t.Fatalf("build %d layout fingerprint = %q, want %q", i, layout.Fingerprint(), wantFP)
		}
		if layout.PrefixChanged() {
			t.Fatalf("build %d reported PrefixChanged on no-op rebuild", i)
		}
		if got := layout.Prefix(); got != wantPrefix {
			t.Fatalf("build %d prefix = %q, want %q", i, got, wantPrefix)
		}
		if got := layout.Tail(); got != wantTail {
			t.Fatalf("build %d tail = %q, want %q", i, got, wantTail)
		}
		if got := layout.Render(); got != wantRender {
			t.Fatalf("build %d render = %q, want %q", i, got, wantRender)
		}
		if got := layout.String(); got != wantRender {
			t.Fatalf("build %d String() = %q, want %q", i, got, wantRender)
		}
	}

	// A separate builder fed the same inputs produces the same bytes and
	// fingerprint: nothing in Build depends on time or iteration order.
	other, otherFP := testBuilder(t).Build()
	if otherFP != wantFP {
		t.Fatalf("independent builder fingerprint = %q, want %q", otherFP, wantFP)
	}
	if other.Render() != wantRender {
		t.Fatalf("independent builder render = %q, want %q", other.Render(), wantRender)
	}
}

func TestTailAppendOnly(t *testing.T) {
	b := testBuilder(t)
	initial, initialFP := b.Build()
	initialPrefix, initialTail := initial.Prefix(), initial.Tail()

	if err := b.AppendTail(
		TailEntry{Kind: TailToolResult, Text: "tool:result-1"},
		TailEntry{Kind: TailReminder, Text: ""}, // empty entries are ignored
		TailEntry{Kind: TailUserInput, Text: "user:next"},
	); err != nil {
		t.Fatalf("AppendTail: %v", err)
	}
	next, nextFP := b.Build()

	if nextFP != initialFP || next.Fingerprint() != initialFP {
		t.Fatalf("tail append changed fingerprint: before %q after %q", initialFP, nextFP)
	}
	if next.PrefixChanged() {
		t.Fatal("tail-only append reported PrefixChanged")
	}
	if next.Prefix() != initialPrefix {
		t.Fatalf("tail append changed prefix: before %q after %q", initialPrefix, next.Prefix())
	}
	wantTail := initialTail + Separator + "tool:result-1" + Separator + "user:next"
	if next.Tail() != wantTail {
		t.Fatalf("tail = %q, want %q", next.Tail(), wantTail)
	}
	wantRender := initialPrefix + Separator + wantTail
	if next.Render() != wantRender {
		t.Fatalf("render = %q, want %q", next.Render(), wantRender)
	}

	// Earlier snapshots stay unchanged after new appends.
	if initial.Render() != initialPrefix+Separator+initialTail {
		t.Fatalf("initial snapshot mutated: render = %q", initial.Render())
	}
	if got := len(initial.TailEntries()); got != 2 {
		t.Fatalf("initial snapshot tail entries = %d, want 2", got)
	}

	entries := next.TailEntries()
	if len(entries) != 4 {
		t.Fatalf("tail entries = %d, want 4", len(entries))
	}
	wantKinds := []TailKind{TailUserInput, TailReminder, TailToolResult, TailUserInput}
	for i, want := range wantKinds {
		if entries[i].Kind != want {
			t.Fatalf("tail entry %d kind = %q, want %q", i, entries[i].Kind, want)
		}
	}
}

func TestPrefixMutationInvalidates(t *testing.T) {
	b := testBuilder(t)
	first, firstFP := b.Build()

	if err := b.SetSlot(SlotSystem, Block{ID: "rules", Text: "system:rules-v2"}); err != nil {
		t.Fatalf("SetSlot(system): %v", err)
	}
	mutated, mutatedFP := b.Build()
	if mutatedFP == firstFP {
		t.Fatal("changed slot kept the same fingerprint")
	}
	if !mutated.PrefixChanged() {
		t.Fatal("changed slot did not report PrefixChanged")
	}
	if mutated.Prefix() == first.Prefix() {
		t.Fatal("changed slot did not change rendered prefix")
	}
	if !strings.Contains(mutated.Prefix(), "system:rules-v2") {
		t.Fatalf("mutated prefix = %q, want new system text", mutated.Prefix())
	}

	// A no-op rebuild after invalidation is stable again.
	stable, stableFP := b.Build()
	if stableFP != mutatedFP {
		t.Fatalf("no-op rebuild fingerprint = %q, want %q", stableFP, mutatedFP)
	}
	if stable.PrefixChanged() {
		t.Fatal("no-op rebuild after mutation reported PrefixChanged")
	}

	// Re-setting identical content is not a change.
	if err := b.SetSlot(SlotSystem, Block{ID: "rules", Text: "system:rules-v2"}); err != nil {
		t.Fatalf("SetSlot(system): %v", err)
	}
	same, sameFP := b.Build()
	if sameFP != mutatedFP || same.PrefixChanged() {
		t.Fatalf("identical SetSlot invalidated prefix: fp %q vs %q, changed %v", sameFP, mutatedFP, same.PrefixChanged())
	}

	// Clearing a slot invalidates the prefix too.
	if err := b.SetSlot(SlotSystem); err != nil {
		t.Fatalf("clear system: %v", err)
	}
	cleared, clearedFP := b.Build()
	if clearedFP == stableFP || !cleared.PrefixChanged() {
		t.Fatalf("clearing a slot did not invalidate prefix: fp %q vs %q, changed %v", clearedFP, stableFP, cleared.PrefixChanged())
	}
	if strings.Contains(cleared.Prefix(), "system:rules-v2") {
		t.Fatalf("cleared prefix still contains system content: %q", cleared.Prefix())
	}

	// Changing only a block ID still invalidates the fingerprint, even though
	// rendered text is unchanged.
	beforeID, beforeIDFP := b.Build()
	if err := b.SetSlot(SlotRecipe, Block{ID: "recipe-renamed", Text: "recipe:main"}); err != nil {
		t.Fatalf("SetSlot(recipe): %v", err)
	}
	afterID, afterIDFP := b.Build()
	if afterIDFP == beforeIDFP {
		t.Fatal("block ID change kept the same fingerprint")
	}
	if !afterID.PrefixChanged() {
		t.Fatal("block ID change did not report PrefixChanged")
	}
	if afterID.Prefix() != beforeID.Prefix() {
		t.Fatalf("ID-only change altered rendered prefix: %q vs %q", afterID.Prefix(), beforeID.Prefix())
	}

	// The original snapshot is untouched by later builder mutations.
	if first.Fingerprint() != firstFP || first.PrefixChanged() {
		t.Fatalf("first snapshot mutated: fp %q changed %v", first.Fingerprint(), first.PrefixChanged())
	}
	if !strings.Contains(first.Prefix(), "system:rules") {
		t.Fatalf("first snapshot prefix mutated: %q", first.Prefix())
	}
}

func TestDeterministicOrdering(t *testing.T) {
	canonical := Slots()
	wantSlots := []Slot{SlotTools, SlotSystem, SlotRepoMap, SlotRecipe, SlotHistory}
	if len(canonical) != len(wantSlots) {
		t.Fatalf("Slots() = %v, want %v", canonical, wantSlots)
	}
	for i, want := range wantSlots {
		if canonical[i] != want {
			t.Fatalf("Slots()[%d] = %q, want %q", i, canonical[i], want)
		}
	}
	canonical[0] = "mutated"
	if Slots()[0] != SlotTools {
		t.Fatal("mutating Slots() result changed canonical order")
	}

	texts := map[Slot]string{
		SlotTools:   "TOOLS",
		SlotSystem:  "SYSTEM",
		SlotRepoMap: "REPOMAP",
		SlotRecipe:  "RECIPE",
		SlotHistory: "HISTORY",
	}

	orders := [][]Slot{
		{SlotTools, SlotSystem, SlotRepoMap, SlotRecipe, SlotHistory},
		{SlotHistory, SlotRecipe, SlotRepoMap, SlotSystem, SlotTools},
		{SlotRecipe, SlotTools, SlotHistory, SlotSystem, SlotRepoMap},
	}
	var wantRender string
	var wantFP Fingerprint
	for i, order := range orders {
		b := NewBuilder()
		for _, slot := range order {
			if err := b.SetSlot(slot, Block{ID: "part-b", Text: texts[slot] + ":b"}, Block{ID: "part-a", Text: texts[slot] + ":a"}); err != nil {
				t.Fatalf("order %d SetSlot(%s): %v", i, slot, err)
			}
		}
		if err := b.AppendTail(TailEntry{Kind: TailUserInput, Text: "tail:1"}); err != nil {
			t.Fatalf("order %d AppendTail: %v", i, err)
		}
		if err := b.AppendTail(TailEntry{Kind: TailToolResult, Text: "tail:2"}); err != nil {
			t.Fatalf("order %d AppendTail: %v", i, err)
		}
		layout, fp := b.Build()
		render := layout.Render()
		if i == 0 {
			wantRender, wantFP = render, fp
			continue
		}
		if render != wantRender {
			t.Fatalf("order %d render = %q, want %q", i, render, wantRender)
		}
		if fp != wantFP {
			t.Fatalf("order %d fingerprint = %q, want %q", i, fp, wantFP)
		}
	}

	wantOrder := []string{"TOOLS:b", "TOOLS:a", "SYSTEM:b", "SYSTEM:a", "REPOMAP:b", "REPOMAP:a", "RECIPE:b", "RECIPE:a", "HISTORY:b", "HISTORY:a", "tail:1", "tail:2"}
	last := -1
	for _, marker := range wantOrder {
		idx := strings.Index(wantRender, marker)
		if idx < 0 {
			t.Fatalf("render missing %q: %q", marker, wantRender)
		}
		if idx <= last {
			t.Fatalf("render order wrong at %q: %q", marker, wantRender)
		}
		last = idx
	}
}

func TestSeparatorBehavior(t *testing.T) {
	tests := []struct {
		name       string
		setup      func(t *testing.T, b *Builder)
		wantPrefix string
		wantTail   string
		wantRender string
	}{
		{
			name:  "empty layout",
			setup: func(*testing.T, *Builder) {},
		},
		{
			name: "single block",
			setup: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotSystem, Block{ID: "a", Text: "alpha"})
			},
			wantPrefix: "alpha",
			wantRender: "alpha",
		},
		{
			name: "blocks within a slot skip empty text",
			setup: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotSystem,
					Block{ID: "a", Text: "alpha"},
					Block{ID: "empty", Text: ""},
					Block{ID: "b", Text: "beta"},
				)
			},
			wantPrefix: "alpha" + Separator + "beta",
			wantRender: "alpha" + Separator + "beta",
		},
		{
			name: "empty slots emit no separators",
			setup: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotTools, Block{ID: "t", Text: "tools"})
				mustSet(t, b, SlotSystem, Block{ID: "empty", Text: ""})
				mustSet(t, b, SlotRepoMap)
				mustSet(t, b, SlotRecipe, Block{ID: "c", Text: "recipe"})
			},
			wantPrefix: "tools" + Separator + "recipe",
			wantRender: "tools" + Separator + "recipe",
		},
		{
			name: "all slots and tail joined once",
			setup: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotTools, Block{ID: "t1", Text: "t1"}, Block{ID: "t2", Text: "t2"})
				mustSet(t, b, SlotSystem, Block{ID: "s1", Text: "s1"})
				mustSet(t, b, SlotRepoMap, Block{ID: "r1", Text: "r1"})
				mustSet(t, b, SlotRecipe, Block{ID: "c1", Text: "c1"})
				mustSet(t, b, SlotHistory, Block{ID: "h1", Text: "h1"})
				mustAppend(t, b,
					TailEntry{Kind: TailUserInput, Text: "u1"},
					TailEntry{Kind: TailReminder, Text: ""},
					TailEntry{Kind: TailToolResult, Text: "x1"},
				)
			},
			wantPrefix: strings.Join([]string{"t1", "t2", "s1", "r1", "c1", "h1"}, Separator),
			wantTail:   "u1" + Separator + "x1",
			wantRender: strings.Join([]string{"t1", "t2", "s1", "r1", "c1", "h1", "u1", "x1"}, Separator),
		},
		{
			name: "tail only has no leading separator",
			setup: func(t *testing.T, b *Builder) {
				mustAppend(t, b, TailEntry{Kind: TailUserInput, Text: "u1"}, TailEntry{Kind: TailReminder, Text: "rem1"})
			},
			wantTail:   "u1" + Separator + "rem1",
			wantRender: "u1" + Separator + "rem1",
		},
		{
			name: "text is preserved verbatim",
			setup: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotSystem, Block{ID: "a", Text: "  padded \n text  "})
			},
			wantPrefix: "  padded \n text  ",
			wantRender: "  padded \n text  ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := NewBuilder()
			tt.setup(t, b)
			layout, _ := b.Build()
			if got := layout.Prefix(); got != tt.wantPrefix {
				t.Fatalf("Prefix() = %q, want %q", got, tt.wantPrefix)
			}
			if got := layout.Tail(); got != tt.wantTail {
				t.Fatalf("Tail() = %q, want %q", got, tt.wantTail)
			}
			if got := layout.Render(); got != tt.wantRender {
				t.Fatalf("Render() = %q, want %q", got, tt.wantRender)
			}
			render := layout.Render()
			if render != "" {
				if strings.HasPrefix(render, Separator) || strings.HasSuffix(render, Separator) {
					t.Fatalf("Render() has leading or trailing separator: %q", render)
				}
				if strings.Contains(render, Separator+Separator) {
					t.Fatalf("Render() has repeated separator: %q", render)
				}
			}
		})
	}
}

func TestEmptySlots(t *testing.T) {
	empty, emptyFP := NewBuilder().Build()
	if empty.Prefix() != "" || empty.Tail() != "" || empty.Render() != "" {
		t.Fatalf("empty layout rendered content: prefix %q tail %q render %q", empty.Prefix(), empty.Tail(), empty.Render())
	}
	if empty.PrefixChanged() {
		t.Fatal("empty first build reported PrefixChanged")
	}
	if len(emptyFP) != 64 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(string(emptyFP)) {
		t.Fatalf("empty fingerprint = %q, want 64 lowercase hex characters", emptyFP)
	}
	if emptyFP.Short() != string(emptyFP[:12]) {
		t.Fatalf("Short() = %q, want %q", emptyFP.Short(), emptyFP[:12])
	}
	if empty.Fingerprint() != emptyFP {
		t.Fatalf("Layout.Fingerprint() = %q, want %q", empty.Fingerprint(), emptyFP)
	}
	for _, slot := range Slots() {
		if got := empty.Slot(slot); len(got) != 0 {
			t.Fatalf("empty layout Slot(%s) = %v, want empty", slot, got)
		}
	}
	if got := empty.Slot(Slot("unknown")); got != nil {
		t.Fatalf("unknown slot = %v, want nil", got)
	}
	if got := empty.TailEntries(); len(got) != 0 {
		t.Fatalf("empty layout tail entries = %v, want empty", got)
	}

	// The zero-value Builder is usable and matches NewBuilder.
	var zero Builder
	zeroLayout, zeroFP := zero.Build()
	if zeroFP != emptyFP || zeroLayout.Render() != "" {
		t.Fatalf("zero-value Builder = %q / %q, want empty layout %q", zeroFP, zeroLayout.Render(), emptyFP)
	}
	if _, again := zero.Build(); again != emptyFP {
		t.Fatalf("zero-value Builder rebuild = %q, want %q", again, emptyFP)
	}

	// A slot containing only empty blocks is indistinguishable from unset.
	b := NewBuilder()
	mustSet(t, b, SlotSystem, Block{ID: "ghost", Text: ""})
	layout, fp := b.Build()
	if layout.Render() != "" {
		t.Fatalf("empty-block layout render = %q, want empty", layout.Render())
	}
	if fp != emptyFP {
		t.Fatalf("empty-block fingerprint = %q, want %q", fp, emptyFP)
	}
	if layout.PrefixChanged() {
		t.Fatal("adding empty blocks invalidated the prefix")
	}

	// Clearing a previously non-empty slot returns to the empty layout.
	mustSet(t, b, SlotSystem, Block{ID: "real", Text: "content"})
	nonEmpty, nonEmptyFP := b.Build()
	if nonEmptyFP == emptyFP || nonEmpty.Render() != "content" {
		t.Fatalf("non-empty build = %q / %q", nonEmptyFP, nonEmpty.Render())
	}
	mustSet(t, b, SlotSystem)
	cleared, clearedFP := b.Build()
	if clearedFP != emptyFP {
		t.Fatalf("cleared fingerprint = %q, want empty %q", clearedFP, emptyFP)
	}
	if !cleared.PrefixChanged() {
		t.Fatal("clearing the only slot did not report PrefixChanged")
	}
	if cleared.Render() != "" {
		t.Fatalf("cleared render = %q, want empty", cleared.Render())
	}
}

func TestValidationAndAtomicity(t *testing.T) {
	b := NewBuilder()
	if err := b.SetSlot(Slot("nope"), Block{ID: "x", Text: "y"}); !errors.Is(err, ErrUnknownSlot) {
		t.Fatalf("SetSlot unknown error = %v, want ErrUnknownSlot", err)
	}
	emptyLayout, emptyFP := NewBuilder().Build()
	layout, fp := b.Build()
	if layout.Render() != "" || fp != emptyFP || emptyLayout.Render() != "" {
		t.Fatalf("rejected SetSlot changed builder: render %q fp %q", layout.Render(), fp)
	}

	if err := b.AppendTail(TailEntry{Kind: TailUserInput, Text: "ok"}); err != nil {
		t.Fatalf("AppendTail valid: %v", err)
	}
	err := b.AppendTail(
		TailEntry{Kind: TailReminder, Text: "must-not-append"},
		TailEntry{Kind: TailKind("bogus"), Text: "invalid"},
	)
	if !errors.Is(err, ErrUnknownTailKind) {
		t.Fatalf("AppendTail unknown kind error = %v, want ErrUnknownTailKind", err)
	}
	layout, _ = b.Build()
	if got := layout.Tail(); got != "ok" {
		t.Fatalf("partial tail append leaked invalid batch: %q", got)
	}
}

func TestSnapshotImmutability(t *testing.T) {
	inputs := []Block{
		{ID: "a", Text: "alpha"},
		{ID: "b", Text: "beta"},
	}
	b := NewBuilder()
	if err := b.SetSlot(SlotSystem, inputs...); err != nil {
		t.Fatalf("SetSlot: %v", err)
	}
	inputs[0].Text = "changed-by-caller"
	if err := b.AppendTail(TailEntry{Kind: TailUserInput, Text: "hello"}); err != nil {
		t.Fatalf("AppendTail: %v", err)
	}

	layout, fp := b.Build()
	wantPrefix := "alpha" + Separator + "beta"

	blocks := layout.Slot(SlotSystem)
	blocks[0].Text = "mutated-slot-copy"
	if got := layout.Slot(SlotSystem)[0].Text; got != "alpha" {
		t.Fatalf("Slot accessor is not a copy: got %q", got)
	}
	entries := layout.TailEntries()
	entries[0].Text = "mutated-tail-copy"
	if got := layout.TailEntries()[0].Text; got != "hello" {
		t.Fatalf("TailEntries accessor is not a copy: got %q", got)
	}

	// Builder mutations after Build do not touch the snapshot.
	if err := b.SetSlot(SlotSystem, Block{ID: "a", Text: "replacement"}); err != nil {
		t.Fatalf("SetSlot replacement: %v", err)
	}
	if err := b.AppendTail(TailEntry{Kind: TailToolResult, Text: "later"}); err != nil {
		t.Fatalf("AppendTail later: %v", err)
	}
	next, nextFP := b.Build()
	if nextFP == fp {
		t.Fatal("replacement slot kept the same fingerprint")
	}
	if layout.Prefix() != wantPrefix {
		t.Fatalf("snapshot prefix changed to %q, want %q", layout.Prefix(), wantPrefix)
	}
	if layout.Render() != wantPrefix+Separator+"hello" {
		t.Fatalf("snapshot render changed to %q", layout.Render())
	}
	if got := next.Render(); got != "replacement"+Separator+"hello"+Separator+"later" {
		t.Fatalf("next render = %q", got)
	}

	emptyFP := ""
	if Fingerprint(emptyFP).Short() != "" {
		t.Fatalf("Short() on empty fingerprint = %q, want empty", Fingerprint(emptyFP).Short())
	}
	short := string(fp)
	if len(short) == len(fp.Short()) {
		t.Fatalf("Short() did not shorten fingerprint %q", fp)
	}
}

func TestFingerprintFraming(t *testing.T) {
	type variant struct {
		name  string
		apply func(t *testing.T, b *Builder)
	}
	variants := []variant{
		{
			name: "single block",
			apply: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotSystem, Block{ID: "x", Text: "abc"})
			},
		},
		{
			name: "split across blocks differently",
			apply: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotSystem,
					Block{ID: "x", Text: "ab"},
					Block{ID: "y", Text: "c"},
				)
			},
		},
		{
			name: "same concatenation other split",
			apply: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotSystem,
					Block{ID: "x", Text: "a"},
					Block{ID: "y", Text: "bc"},
				)
			},
		},
		{
			name: "different slot same text",
			apply: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotRecipe, Block{ID: "x", Text: "abc"})
			},
		},
		{
			name: "different block id same text",
			apply: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotSystem, Block{ID: "z", Text: "abc"})
			},
		},
		{
			name: "whitespace differs",
			apply: func(t *testing.T, b *Builder) {
				mustSet(t, b, SlotSystem, Block{ID: "x", Text: "a  bc"})
			},
		},
	}

	seen := make(map[Fingerprint]string, len(variants))
	for _, v := range variants {
		b := NewBuilder()
		v.apply(t, b)
		// Tail content must not affect the prefix fingerprint.
		mustAppend(t, b, TailEntry{Kind: TailUserInput, Text: "tail-" + v.name})
		_, fp := b.Build()
		if prev, ok := seen[fp]; ok {
			t.Fatalf("fingerprint collision between %q and %q: %q", prev, v.name, fp)
		}
		seen[fp] = v.name
	}

	// Same structured prefix with different tails has the same fingerprint.
	a, b := NewBuilder(), NewBuilder()
	mustSet(t, a, SlotTools, Block{ID: "t", Text: "tools"})
	mustSet(t, b, SlotTools, Block{ID: "t", Text: "tools"})
	mustAppend(t, a, TailEntry{Kind: TailUserInput, Text: "one"})
	mustAppend(t, b, TailEntry{Kind: TailUserInput, Text: "two"})
	_, fpA := a.Build()
	_, fpB := b.Build()
	if fpA != fpB {
		t.Fatalf("tail affected prefix fingerprint: %q vs %q", fpA, fpB)
	}
}

func mustSet(t *testing.T, b *Builder, slot Slot, blocks ...Block) {
	t.Helper()
	if err := b.SetSlot(slot, blocks...); err != nil {
		t.Fatalf("SetSlot(%s): %v", slot, err)
	}
}

func mustAppend(t *testing.T, b *Builder, entries ...TailEntry) {
	t.Helper()
	if err := b.AppendTail(entries...); err != nil {
		t.Fatalf("AppendTail: %v", err)
	}
}
