package codeintel

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkeletonServiceNoBodies(t *testing.T) {
	sk, err := Skeleton(fixturePath("service.go"))
	if err != nil {
		t.Fatalf("Skeleton: %v", err)
	}

	for _, want := range []string{
		"package service",
		"import (",
		`"context"`,
		`"strings"`,
		"type Store interface {",
		"Get(ctx context.Context, id string) (Item, error)",
		"Put(ctx context.Context, item Item) error",
		"} // L19-23",
		"type Details struct {",
		"Owner string",
		"type Item struct {",
		"Meta struct {",
		"} // L32-39",
		"type Set[T comparable] map[T]struct{} // L42",
		"func Map[T any, U any](items []T, fn func(T) U) []U // L45-51",
		"func NewItem(id, name string) Item // L54-62",
		"func normalize(s string) string // L64-66",
		"func shortID(id string) string // L68-73",
	} {
		if !strings.Contains(sk, want) {
			t.Errorf("skeleton missing %q:\n%s", want, sk)
		}
	}

	// Skeleton never includes bodies, doc comments, or value declarations.
	for _, forbidden := range []string{
		"BODY_SECRET", "make([]U", "TrimSpace", "return ", "out = append",
		"Store persists items.", "Get loads an item", "Map applies fn",
		"DefaultLimit", "ErrNotFound", "maxRetries",
	} {
		if strings.Contains(sk, forbidden) {
			t.Errorf("skeleton leaked %q:\n%s", forbidden, sk)
		}
	}

	// Compact enough for a small model-facing context window.
	if tokens := EstimateTokens(sk); tokens == 0 || tokens > 200 {
		t.Errorf("service.go skeleton tokens = %d, want 1..200", tokens)
	}

	again, err := Skeleton(fixturePath("service.go"))
	if err != nil || again != sk {
		t.Errorf("Skeleton not deterministic: err=%v", err)
	}
}

func TestSkeletonExtrasGenericsMethodsAndGroupedTypes(t *testing.T) {
	sk, err := Skeleton(fixturePath("extras.go"))
	if err != nil {
		t.Fatalf("Skeleton(extras.go): %v", err)
	}
	for _, want := range []string{
		"func (s *Set[T]) Add(v T) // L6-8",
		"func (i *Item) Summary() string // L11-13",
		"func (d Details) Summary() string // L16-18",
		"func (i Item) label() string // L21-23",
		"func WithExtra() Extra // L26-28",
		"type Grouped struct {",
		"Value string",
		"} // L33-35",
		"type Alias = string // L36",
	} {
		if !strings.Contains(sk, want) {
			t.Errorf("extras skeleton missing %q:\n%s", want, sk)
		}
	}
	for _, forbidden := range []string{"BODY_SECRET", "return ", "Grouped is declared inside", "grouped types inside"} {
		if strings.Contains(sk, forbidden) {
			t.Errorf("extras skeleton leaked %q:\n%s", forbidden, sk)
		}
	}

	callers, err := Skeleton(fixturePath("callers.go"))
	if err != nil {
		t.Fatalf("Skeleton(callers.go): %v", err)
	}
	for _, want := range []string{
		"func UseItem(id string) Item // L6-10",
		"func CallViaStore(ctx context.Context, s Store) (Item, error) // L13-15",
		"func Clean(s string) string // L18-20",
		"func IDs(items []int) []string // L23-27",
	} {
		if !strings.Contains(callers, want) {
			t.Errorf("callers skeleton missing %q:\n%s", want, callers)
		}
	}
	if strings.Contains(callers, "BODY_SECRET") || strings.Contains(callers, "CALL_") || strings.Contains(callers, "normalize(s)") {
		t.Errorf("callers skeleton leaked body:\n%s", callers)
	}
}

func TestSkeletonExplicitGeneratedFileAndErrors(t *testing.T) {
	// Explicitly asking for a generated file still returns its skeleton.
	sk, err := Skeleton(fixturePath("generated.go"))
	if err != nil {
		t.Fatalf("Skeleton(generated.go): %v", err)
	}
	if !strings.Contains(sk, "func GeneratedOnly() Item // L5-7") {
		t.Errorf("generated skeleton = %q", sk)
	}
	if strings.Contains(sk, "NewItem(\"generated\"") {
		t.Errorf("generated skeleton leaked body: %q", sk)
	}

	if _, err := Skeleton(fixturePath("notes.md")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Skeleton(notes.md) error = %v, want ErrUnsupported", err)
	}
	var pathErr *os.PathError
	if _, err := Skeleton(fixturePath("missing.go")); !errors.As(err, &pathErr) {
		t.Errorf("Skeleton(missing.go) error = %v, want path error", err)
	}
	if _, err := Skeleton(fixturePath("missing.md")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Skeleton(missing.md) error = %v, want ErrUnsupported", err)
	}

	bad := filepath.Join(t.TempDir(), "bad.go")
	if err := os.WriteFile(bad, []byte("package bad\nfunc Broken( {\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Skeleton(bad); err == nil || errors.Is(err, ErrUnsupported) {
		t.Errorf("Skeleton(bad.go) error = %v, want parse error", err)
	}
}
