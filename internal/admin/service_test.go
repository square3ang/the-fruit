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
	request("/member/login", url.Values{"csrf": {"bad"}}, 403)
	request("/member/login", url.Values{"username": {"tester"}, "password": {"wrong"}}, 200)
	request("/admin", nil, 403)
	old := cookies["koball_csrf"].Value
	request("/member/login", url.Values{"username": {"tester"}, "password": {"test only"}}, 303)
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
	thread := request("/discuss/A", url.Values{"topic": {"Hello"}, "text": {"first"}}, 303)
	request(thread, url.Values{"text": {"reply"}}, 303)
	request(thread, nil, 200)
	if len(page["Comments"].([]Comment)) != 2 {
		t.Fatal("reply lost")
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
