package web

import (
	"net/url"
	"strings"
	"testing"

	"koballwiki/internal/store"
)

func TestWikiIdentity(t *testing.T) {
	t.Setenv("KOBALL_SITE", "예시위키")
	t.Setenv("KOBALL_HOME", "예시위키:대문")
	t.Setenv("KOBALL_PROJECT", "")
	cfg := Config{
		Site: "예시위키", Home: "예시위키:대문", Skin: "../../../skin",
		EngineRevision: strings.Repeat("a", 40), SkinRevision: strings.Repeat("b", 40),
	}
	h, err := New(store.NewMemory(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := call(t, h, "/", nil, nil, 302).Header().Get("Location"); got != "/w/"+url.PathEscape(cfg.Home) {
		t.Fatal(got)
	}
	if ns, title := store.SplitTitle(cfg.Home); ns != cfg.Site || title != "대문" {
		t.Fatal(ns, title)
	}
	for _, path := range []string{"/RecentChanges", "/NeededPages"} {
		body := call(t, h, path+"?namespace="+url.QueryEscape(cfg.Site), nil, nil, 200).Body.String()
		for _, want := range []string{"예시위키", "the-fruit/tree/" + cfg.EngineRevision, "thefruit-skin-riverty/tree/" + cfg.SkinRevision} {
			if !strings.Contains(body, want) || strings.Contains(body, "코볼위키") {
				t.Fatalf("%s: incorrect branding or source link: %s", path, want)
			}
		}
	}
	t.Setenv("KOBALL_PROJECT", "사업")
	if ns, _ := store.SplitTitle("사업:안내"); ns != "사업" {
		t.Fatal(ns)
	}
	cfg.SkinRevision = "main"
	if _, err := New(store.NewMemory(), cfg); err == nil {
		t.Fatal("accepted unpinned skin revision")
	}
}
