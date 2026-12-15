package service

import "strings"

// Add inserts v into the set.
func (s *Set[T]) Add(v T) {
	*s[v] = struct{}{} // BODY_SECRET_add
}

// Summary renders a short summary using shortID.
func (i *Item) Summary() string {
	return shortID(i.ID) + ":" + strings.ToUpper(i.Name) // BODY_SECRET_summary
}

// Summary renders details.
func (d Details) Summary() string {
	return d.Owner // BODY_SECRET_details
}

// label is unexported.
func (i Item) label() string {
	return i.Name // BODY_SECRET_label
}

// WithExtra references declarations from extra.go in the same package.
func WithExtra() Extra {
	return Extra{Limit: extraHelper()} // BODY_SECRET_extra
}

// grouped types inside a type block.
type (
	// Grouped is declared inside a type group.
	Grouped struct {
		Value string
	}
	Alias = string
)
