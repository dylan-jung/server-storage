package domain

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Name is a validated file or folder name. The only way to get one from
// outside input is ParseName, so adapters never see an unchecked name.
type Name string

const maxNameBytes = 255

// ParseName normalizes (NFC, so names typed on macOS match everywhere) and
// validates a single path segment.
func ParseName(raw string) (Name, error) {
	if !utf8.ValidString(raw) {
		return "", fmt.Errorf("%w: name is not valid UTF-8", ErrInvalid)
	}
	s := strings.TrimSpace(norm.NFC.String(raw))
	switch {
	case s == "":
		return "", fmt.Errorf("%w: name is empty", ErrInvalid)
	case s == "." || s == "..":
		return "", fmt.Errorf("%w: name is reserved", ErrInvalid)
	case len(s) > maxNameBytes:
		return "", fmt.Errorf("%w: name is too long", ErrInvalid)
	}
	for _, r := range s {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: name contains a forbidden character", ErrInvalid)
		}
	}
	return Name(s), nil
}

func (n Name) String() string { return string(n) }

// WithSuffix returns "base (i).ext" for conflict-free copies.
func (n Name) WithSuffix(i int) Name {
	s := string(n)
	ext := ""
	if dot := strings.LastIndex(s, "."); dot > 0 {
		s, ext = s[:dot], s[dot:]
	}
	out := fmt.Sprintf("%s (%d)%s", s, i, ext)
	if len(out) > maxNameBytes {
		out = out[len(out)-maxNameBytes:]
	}
	return Name(out)
}
