// Package service exercises codeintel fixtures.
package service

import (
	"context"
	"strings"
)

// DefaultLimit is the default item limit. 默认条目上限。
const (
	DefaultLimit = 3
	maxRetries   = 2
)

// ErrNotFound reports a missing item.
var ErrNotFound = "not found"

// Store persists items.
type Store interface {
	// Get loads an item by ID.
	Get(ctx context.Context, id string) (Item, error)
	Put(ctx context.Context, item Item) error
}

// Details is a nested metadata record referenced by Item.
type Details struct {
	Owner    string
	Priority int
}

// Item is a stored item with a nested anonymous struct field.
type Item struct {
	ID      string
	Name    string
	Details Details
	Meta    struct {
		Owner string
	}
}

// Set is a generic set type.
type Set[T comparable] map[T]struct{}

// Map applies fn to every item.
func Map[T any, U any](items []T, fn func(T) U) []U {
	out := make([]U, 0, len(items)) // BODY_SECRET_map
	for _, item := range items {
		out = append(out, fn(item))
	}
	return out
}

// NewItem builds an item, referencing DefaultLimit, normalize, shortID, Item, and Details.
func NewItem(id, name string) Item {
	limit := DefaultLimit
	return Item{
		ID:      shortID(id),
		Name:    normalize(name),
		Details: Details{Priority: limit},
		Meta:    struct{ Owner string }{Owner: "limit"}, // BODY_SECRET_newitem
	}
}

func normalize(s string) string {
	return strings.TrimSpace(s) // BODY_SECRET_normalize
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
