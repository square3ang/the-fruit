package web

import (
	"net/url"
	"strings"
	"testing"

	"koballwiki/internal/store"
)

func TestRedirectNotice(t *testing.T) {
	db := store.NewMemory()
	const source = "옛 제목/질문?#<a>"
	for title, text := range map[string]string{
		source: "#넘겨주기 Mid", "Mid": "#REDIRECT [[문서:End#소개]]", "End": "내용",
		"Private": "#redirect End", "Via": "#redirect Private", "Other": "#redirect Missing",
		"Self": "#redirect Self", "Deleted": "#redirect End",
	} {
		if _, err := db.Save(t.Context(), store.Edit{Title: title, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Save(t.Context(), store.Edit{Title: "Deleted", Base: 1, Delete: true}); err != nil {
		t.Fatal(err)
	}
	h := site(t, db, false)
	admin := signedIn(t, h)
	token := call(t, h, "/member/login", nil, nil, 200).Result().Cookies()[0]
	call(t, admin, "/acl/Private", url.Values{
		"csrf": {token.Value}, "action": {"read"}, "scope": {"document"}, "effect": {"deny"}, "condition": {"any"}, "duration": {"0"}, "reason": {"test"},
	}, token, 303)

	path := url.PathEscape(source)
	dest := "/w/End?from=" + url.QueryEscape(source)
	if got := call(t, h, "/w/"+path, nil, nil, 302).Header().Get("Location"); got != dest+"#"+url.PathEscape("wiki-소개") {
		t.Fatalf("redirect: %s", got)
	}
	body := call(t, h, dest, nil, nil, 200).Body.String()
	for _, want := range []string{`href="/w/` + path + `?noredirect=1"`, `href="/edit/` + path + `"`, `옛 제목/질문?#&lt;a&gt;</a> 문서에서 넘어옴`} {
		if !strings.Contains(body, want) {
			t.Errorf("notice missing %q", want)
		}
	}
	for path, status := range map[string]int{"/w/End?redirectfrom=Mid": 200, "/w/Missing?from=Other": 404} {
		if !strings.Contains(call(t, h, path, nil, nil, status).Body.String(), "문서에서 넘어옴") {
			t.Errorf("missing notice on %s", path)
		}
	}
	for _, p := range []string{
		"/w/" + path + "?noredirect=1", "/w/Mid?redirect=no", "/w/Self", "/w/Via",
		"/w/End", "/w/End?from=Other", "/w/End?from=Private", "/w/End?from=Via",
		"/w/End?from=Deleted", "/w/End?from=Mid&rev=1", "/w/End?from=Mid&from=Other",
	} {
		if strings.Contains(call(t, h, p, nil, nil, 200).Body.String(), "문서에서 넘어옴") {
			t.Errorf("invalid attribution on %s", p)
		}
	}
}
