package slug

import (
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	valid := []string{
		"hello",
		"hello-world",
		"snake_case",
		"notes/2026/hedgedoc",
		"a",
		"0",
		"a/b_c/d-e",
		"feed-xml",
		"feed",
		"x/feed.xml"[:5], // "x/fee"
	}
	for _, s := range valid {
		if err := Validate(s); err != nil {
			t.Errorf("Validate(%q) = %v, want nil", s, err)
		}
	}
	invalid := []string{
		"",
		"/hello",
		"hello/",
		"a//b",
		".",
		"..",
		"a/../b",
		"a/./b",
		"hello.html",
		"feed.xml",
		"_admin",
		"_media",
		"notes/_private",
		"Hello",
		"日本語",
		"a b",
		"a?b",
		"a%2fb",
		"a\\b",
		strings.Repeat("a", MaxLen+1),
	}
	for _, s := range invalid {
		if err := Validate(s); err == nil {
			t.Errorf("Validate(%q) = nil, want error", s)
		}
	}
}
