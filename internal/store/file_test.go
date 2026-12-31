package store

import (
	"strings"
	"testing"
)

func TestObjectURL(t *testing.T) {
	key := "i/" + strings.Repeat("a", 64) + ".jpg"
	for _, base := range []string{"/koballwikiimg", "https://cdn.example.org"} {
		u, err := objectURL(base+"/", key)
		if err != nil || u != base+"/"+key {
			t.Fatal(u, err)
		}
		for _, key := range []string{"", "../secret", "a/../b", "a//b", "/evil", "%2e%2e/secret", "a\\b", "a\n"} {
			if u, err := objectURL(base, key); err == nil {
				t.Fatal(u)
			}
		}
	}
	for _, base := range []string{"", "javascript:alert(1)", "//evil", "/%2fevil", "http://example.org", "https://user@example.org", "https://example.org/?x"} {
		if u, err := objectURL(base, key); err == nil {
			t.Fatal(u)
		}
	}
}
