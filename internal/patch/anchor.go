package patch

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// hashBase is 36 (0-9a-z); two base36 digits hold 1296 distinct hashes.
	hashBase = 36
	hashMod  = hashBase * hashBase
)

// HashLine returns a deterministic two-character base36 hash space value for
// the exact line content, excluding its line ending. It uses FNV-1a (32-bit)
// reduced modulo 36^2.
func HashLine(line string) uint16 {
	const (
		offset32 = uint32(2166136261)
		prime32  = uint32(16777619)
	)
	h := offset32
	for i := 0; i < len(line); i++ {
		h ^= uint32(line[i])
		h *= prime32
	}
	return uint16(h % hashMod)
}

// FormatHash encodes h as exactly two lowercase base36 characters.
func FormatHash(h uint16) string {
	v := int(h % hashMod)
	return string([]byte{
		base36Digit(v / hashBase),
		base36Digit(v % hashBase),
	})
}

func base36Digit(v int) byte {
	if v < 10 {
		return byte('0' + v)
	}
	return byte('a' + (v - 10))
}

// FormatAnchor renders an anchor as "<line>:<2-char base36 hash>".
func FormatAnchor(a Anchor) string {
	return strconv.Itoa(a.Line) + ":" + FormatHash(a.Hash)
}

// String implements fmt.Stringer.
func (a Anchor) String() string { return FormatAnchor(a) }

// ParseAnchor parses "<line>:<2-char base36 hash>". The line must be a
// positive decimal integer and the hash exactly two base36 characters.
func ParseAnchor(s string) (Anchor, error) {
	linePart, hashPart, ok := strings.Cut(s, ":")
	if !ok || linePart == "" || hashPart == "" {
		return Anchor{}, fmt.Errorf("invalid anchor %q: expected <line>:<2-char base36 hash>", s)
	}
	if strings.Contains(hashPart, ":") {
		return Anchor{}, fmt.Errorf("invalid anchor %q: expected <line>:<2-char base36 hash>", s)
	}
	for i := 0; i < len(linePart); i++ {
		if linePart[i] < '0' || linePart[i] > '9' {
			return Anchor{}, fmt.Errorf("invalid anchor %q: line must be a positive decimal integer", s)
		}
	}
	line, err := strconv.Atoi(linePart)
	if err != nil || line < 1 {
		return Anchor{}, fmt.Errorf("invalid anchor %q: line must be a positive decimal integer", s)
	}
	if len(hashPart) != 2 {
		return Anchor{}, fmt.Errorf("invalid anchor %q: hash must be exactly two base36 characters", s)
	}
	for i := 0; i < len(hashPart); i++ {
		c := hashPart[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')) {
			return Anchor{}, fmt.Errorf("invalid anchor %q: hash must be lowercase base36", s)
		}
	}
	hash, err := strconv.ParseUint(hashPart, hashBase, 16)
	if err != nil || hash >= hashMod {
		return Anchor{}, fmt.Errorf("invalid anchor %q: hash must be exactly two base36 characters", s)
	}
	return Anchor{Line: line, Hash: uint16(hash)}, nil
}
