// Package slug validates article slugs (URL paths).
package slug

import (
	"errors"
	"strings"
)

// MaxLen is the maximum slug length in bytes.
const MaxLen = 200

// Validate reports why s is not a valid slug, or nil.
//
// Allowed: a-z 0-9 - _ and "/" as a hierarchy separator. Leading, trailing
// or repeated "/" are rejected, as are "." and "..", segments starting with
// "_" (reserved for /_admin, /_media, ...) and "feed.xml".
func Validate(s string) error {
	if s == "" {
		return errors.New("slug is required")
	}
	if len(s) > MaxLen {
		return errors.New("slug is too long")
	}
	if s == "feed.xml" {
		return errors.New(`"feed.xml" is reserved`)
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '/':
		case r == '.':
			return errors.New(`slug must not contain "."`)
		default:
			return errors.New("slug may only contain a-z, 0-9, '-', '_' and '/'")
		}
	}
	if strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") {
		return errors.New("slug must not start or end with '/'")
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" {
			return errors.New("slug must not contain consecutive '/'")
		}
		if strings.HasPrefix(seg, "_") {
			return errors.New("slug segments must not start with '_' (reserved)")
		}
	}
	return nil
}
