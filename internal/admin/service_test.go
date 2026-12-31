package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestLoginModerateDiscussLogout(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("test only"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KOBALL_ADMIN_USER", "tester")
	t.Setenv("KOBALL_ADMIN_HASH", string(hash))
	var page map[string]any
	s := New(nil, func(w http.ResponseWriter, r *http.Request, name string, data map[string]any) { page = data })
	mux := http.NewServeMux()
	s.Register(mux)
	handler := s.Middleware(mux)
	cookies := map[string]*http.Cookie{}
	request := func(path string, fields url.Values, want int) string {
		t.Helper()
		method := "GET"
		if fields != nil {
			method = "POST"
			if c := cookies["koball_csrf"]; c != nil && !fields.Has("csrf") {
				fields.Set("csrf", c.Value)
			}
		}
		r := httptest.NewRequest(method, path, strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d %s", method, path, w.Code, want, w.Body.String())
		}
		for _, c := range w.Result().Cookies() {
			if !c.HttpOnly {
				t.Fatal("cookie readable by script")
			}
			cookies[c.Name] = c
		}
		return w.Header().Get("Location")
	}
	request("/admin", nil, 403)
	request("/member/mypage", nil, 403)
	request("/member/signup", nil, 404)
	request("/member/starred_documents", nil, 403)
	request("/admin", url.Values{"action": {"logo"}, "logo": {"/a"}, "logo_dark": {""}}, 403)
	request("/member/login", url.Values{"csrf": {"bad"}}, 403)
	request("/member/login", url.Values{"username": {"tester"}, "password": {"wrong"}}, 200)
	request("/admin", nil, 403)
	old := cookies["koball_csrf"].Value
	if got := request("/member/login", url.Values{"username": {"tester"}, "password": {"test only"}, "redirect": {"/edit/A?rev=3"}}, 303); got != "/edit/A?rev=3" {
		t.Fatal(got)
	}
	if old == cookies["koball_csrf"].Value {
		t.Fatal("csrf was not rotated")
	}
	request("/admin", url.Values{"target": {"A"}, "action": {"protect"}, "reason": {""}}, 200)
	if len(s.audit) != 0 {
		t.Fatal("missing reason accepted")
	}
	request("/admin", url.Values{"target": {"A"}, "action": {"protect"}, "reason": {"pause edits"}}, 303)
	request("/admin", nil, 200)
	if page["Audit"].([]Event)[0].Actor != "tester" {
		t.Fatal("audit actor")
	}
	fallback := Logo{Light: "/default.png"}
	checkLogo := func(want Logo) {
		t.Helper()
		if got, err := s.SiteLogo(t.Context(), fallback); err != nil || got != want {
			t.Fatalf("logo = %+v, %v", got, err)
		}
	}
	request("/admin", url.Values{"action": {"logo"}, "logo": {"/a"}, "logo_dark": {""}, "csrf": {"bad"}}, 403)
	request("/admin", url.Values{"action": {"logo"}, "logo": {"/a"}, "logo_dark": {"javascript:x"}}, 200)
	checkLogo(fallback)
	request("/admin", url.Values{"action": {"logo"}, "logo": {"https://example.org/l.png"}, "logo_dark": {"/dark.png"}}, 303)
	checkLogo(Logo{"https://example.org/l.png", "/dark.png"})
	request("/admin", url.Values{"action": {"logo"}, "logo": {""}, "logo_dark": {""}}, 303)
	checkLogo(Logo{})
	if len(s.audit) != 3 || s.audit[1].Actor != "tester" || s.audit[1].Kind != "logo" {
		t.Fatal("unexpected logo audit")
	}
	request("/acl/A", nil, 200)
	if page["Protected"] != true || page["CanEdit"] != true {
		t.Fatal("unexpected admin ACL")
	}
	request("/member/mypage", nil, 200)
	if rows := page["Logins"].([]Event); len(rows) != 1 || rows[0].Actor != "tester" {
		t.Fatal("missing personal login")
	}
	request("/member/mypage", url.Values{"csrf": {"bad"}}, 403)
	request("/member/starred_documents", url.Values{"title": {"A"}, "action": {"star"}, "csrf": {"bad"}}, 403)
	request("/member/star/A", url.Values{}, 303)
	request("/member/unstar/A", url.Values{}, 303)
	for _, action := range []string{"star", "star", "unstar"} {
		request("/member/starred_documents", url.Values{"title": {"A"}, "action": {action}}, 303)
		request("/member/starred_documents", nil, 200)
		if (len(page["Titles"].([]string)) == 1) != (action == "star") {
			t.Fatal("unexpected stars")
		}
	}
	request("/admin?user=tester", nil, 200)
	if !page["Member"].(member).Admin {
		t.Fatal("admin not found")
	}
	request("/admin", url.Values{"action": {"grant_admin"}, "target": {"member"}, "reason": {"test"}}, 200)
	if page["Error"] == "" {
		t.Fatal("demo role change accepted")
	}
	request("/admin", url.Values{"action": {"block"}, "target": {"member"}, "reason": {"private"}}, 303)
	request("/BlockHistory", nil, 200)
	if rows := page["Audit"].([]Event); len(rows) != 1 || rows[0].Reason != "" || s.audit[3].Reason != "private" {
		t.Fatal("bad public block history")
	}
	thread := request("/discuss/A", url.Values{"topic": {"Hello"}, "text": {"first"}}, 303)
	request(thread, url.Values{"text": {"reply"}}, 303)
	request(thread, nil, 200)
	if len(page["Comments"].([]visibleComment)) != 2 {
		t.Fatal("reply lost")
	}
	moderate := func(action, number string, want int) {
		t.Helper()
		request("/admin", url.Values{"action": {action}, "target": {strings.TrimPrefix(thread, "/thread/")}, "reason": {"test"}, "number": {number}, "topic": {"updated"}}, want)
	}
	moderate("hide_comment", "0", 200)
	moderate("hide_comment", "2", 303)
	moderate("rename_thread", "", 303)
	request(thread, nil, 200)
	if c := page["Comments"].([]visibleComment)[1]; !c.Hidden || c.Text != "" || page["Thread"].(Thread).Topic != "updated" {
		t.Fatal("thread moderation failed")
	}
	moderate("show_comment", "2", 303)
	moderate("delete_thread", "", 303)
	request(thread, url.Values{"text": {"deleted"}}, 403)
	sessionCookie := cookies["koball_session"]
	delete(cookies, "koball_session")
	request(thread, nil, 404)
	request("/RecentDiscuss", nil, 200)
	if len(page["Threads"].([]Thread)) != 0 {
		t.Fatal("deleted thread visible")
	}
	cookies["koball_session"] = sessionCookie
	moderate("restore_thread", "", 303)
	request(thread, nil, 200)
	if page["Comments"].([]visibleComment)[1].Text != "reply" {
		t.Fatal("reply lost on restore")
	}
	request("/admin", url.Values{"target": {strings.TrimPrefix(thread, "/thread/")}, "action": {"close"}, "reason": {"resolved"}}, 303)
	request(thread, url.Values{"text": {"third"}}, 403)
	request("/RecentDiscuss", nil, 200)
	if !page["Threads"].([]Thread)[0].Closed {
		t.Fatal("closed thread still open")
	}
	session := cookies["koball_session"]
	request("/member/logout", url.Values{}, 303)
	cookies["koball_session"] = session
	request("/admin", nil, 403)
	request("/discuss/A", url.Values{"topic": {"Topic"}, "text": {"first"}}, 403)
}

func TestLogoAndRedirect(t *testing.T) {
	for _, v := range []string{"//host", `/\host`, "https://user@host/img", "http://example.org", "data:x", "x", "/foo\nbar", "/logo,other", "/" + strings.Repeat("a", 2048)} {
		if (Logo{Light: v}).Validate() == nil {
			t.Errorf("accepted logo %q", v)
		}
	}
	for _, v := range []string{"//host", `/\host`, "/%2fhost", "/%5chost", "https://host", "javascript:x", "/\nhost"} {
		if redirectPath(v) != "/" {
			t.Errorf("accepted login redirect %q", v)
		}
	}
}

func TestPolicy(t *testing.T) {
	s := New(nil, nil)
	ctx := context.WithValue(t.Context(), requestKey{}, identity{user: User{Name: "member"}})
	r := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
	if s.Allowed(r, "A", "unknown") || s.Allowed(r, " A", "read") {
		t.Fatal("invalid input allowed")
	}
	for _, duration := range []string{"-1", "87601", "no"} {
		if _, err := event("admin", "block", "member", "reason", duration); err == nil {
			t.Fatal(duration)
		}
	}
	for _, action := range []string{"block", "unblock", "block"} {
		e, err := event("admin", action, "member", "reason", "0")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.apply(ctx, e); err != nil {
			t.Fatal(err)
		}
		if s.Allowed(r, "A", "edit") != (action == "unblock") || !s.Allowed(r, "A", "read") {
			t.Fatal(action)
		}
	}
	s.audit[len(s.audit)-1].Until = time.Now().Add(-time.Hour)
	if !s.Allowed(r, "A", "revert") {
		t.Fatal("expired block")
	}
}
