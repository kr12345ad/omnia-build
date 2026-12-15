package service

import "context"

// UseItem calls NewItem and a method through a concrete value.
func UseItem(id string) Item {
	item := NewItem(id, "  demo  ") // CALL_newitem
	_ = item.Summary()              // CALL_summary
	return item
}

// CallViaStore invokes Get through an interface; receiver type needs type checking.
func CallViaStore(ctx context.Context, s Store) (Item, error) {
	return s.Get(ctx, "x") // CALL_get
}

// Clean calls normalize directly.
func Clean(s string) string {
	return normalize(s) // CALL_normalize
}

// IDs exercises generic call syntax and a closure calling normalize.
func IDs(items []int) []string {
	return Map[int, string](items, func(v int) string {
		return normalize(string(rune('a' + v)))
	})
}
