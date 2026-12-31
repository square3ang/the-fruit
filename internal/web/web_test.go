package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"koballwiki/internal/store"
)

func site(t *testing.T, db *store.Store, readOnly bool) http.Handler {
	t.Helper()
	h, err := New(db, Config{Site: "테스트", Home: "대문", Skin: filepath.Join("..", "..", "..", "skin"), Origin: "https://wiki.example", ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestReadOnlyLogin(t *testing.T) {
	const email = "test@example.invalid"
	hash, err := bcrypt.GenerateFromPassword([]byte("demo-only"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KOBALL_ADMIN_USER", email)
	t.Setenv("KOBALL_ADMIN_HASH", string(hash))
	h := site(t, store.NewMemory(), true)
	start := call(t, h, "/member/login", nil, nil, 200)
	csrf := start.Result().Cookies()[0]
	form := url.Values{"username": {email}, "password": {"demo-only"}, "csrf": {csrf.Value}}
	login := call(t, h, "/member/login", form, csrf, 303)
	for _, cookie := range login.Result().Cookies() {
		if strings.HasSuffix(cookie.Name, "koball_session") {
			call(t, h, "/admin", nil, cookie, 200)
			call(t, h, "/admin", form, cookie, 503)
			return
		}
	}
	t.Fatal("login did not issue a session")
}

func call(t *testing.T, h http.Handler, path string, form url.Values, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
	t.Helper()
	method := "GET"
	if form != nil {
		method = "POST"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s status=%d, want %d, body=%.200s", method, path, w.Code, status, w.Body.String())
	}
	return w
}

func TestRevisionWorkflow(t *testing.T) {
	db := store.NewMemory()
	h := signedIn(t, site(t, db, false))
	name := url.PathEscape("테스트:문서/하위 문서")
	create := call(t, h, "/edit/"+name, nil, nil, 200)
	cookies := create.Result().Cookies()
	if len(cookies) == 0 || !strings.Contains(create.Body.String(), cookies[0].Value) {
		t.Fatal("missing CSRF")
	}
	csrf := cookies[0]
	form := url.Values{"text": {"첫 본문\r\n<script>alert(1)</script>"}, "base": {"0"}, "summary": {"생성"}}
	call(t, h, "/edit/"+name, form, csrf, 403)
	form.Set("csrf", csrf.Value)
	call(t, h, "/edit/"+name, form, csrf, 303)
	first := call(t, h, "/w/"+name, nil, nil, 200)
	if strings.Contains(first.Body.String(), "<script>alert(1)</script>") || !strings.Contains(first.Body.String(), "첫 본문") {
		t.Fatal("unsafe or missing markup")
	}
	form.Set("text", "다음 판")
	form.Set("base", "1")
	call(t, h, "/edit/"+name, form, csrf, 303)
	form.Set("text", "충돌 본문")
	conflict := call(t, h, "/edit/"+name, form, csrf, 409)
	if !strings.Contains(conflict.Body.String(), "충돌 본문") {
		t.Fatal("draft lost")
	}
	if got := call(t, h, "/raw/"+name, nil, nil, 200).Body.String(); got != "다음 판" {
		t.Fatalf("overwritten: %s", got)
	}
	call(t, h, "/revert/"+name+"?rev=1", nil, nil, 200)
	form.Set("base", "2")
	form.Set("rev", "1")
	call(t, h, "/revert/"+name, form, csrf, 303)
	raw := call(t, h, "/raw/"+name+"?rev=3", nil, nil, 200)
	if raw.Body.String() != "첫 본문\n<script>alert(1)</script>" || !strings.HasPrefix(raw.Header().Get("Content-Type"), "text/plain") {
		t.Fatal("revert or raw content mismatch")
	}
	for _, path := range []string{"/history/" + name, "/w/" + name + "?rev=2", "/search?q=문서", "/RecentChanges", "/healthz", "/opensearch.xml", "/member/login", "/discuss/" + name, "/RecentDiscuss"} {
		call(t, h, path, nil, nil, 200)
	}
	for _, path := range []string{"/api/document/" + name, "/api/recent", "/api/search?q=문서", "/api/suggest?q=문서"} {
		out := call(t, h, path, nil, nil, 200).Body
		if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "하위 문서") || strings.Contains(out.String(), "AuthorID") {
			t.Fatalf("%s: %s", path, out.String())
		}
	}
	call(t, h, "/random", nil, nil, 302)
	call(t, h, "/raw/"+name+"?rev=-1", nil, nil, 400)
	call(t, h, "/api/document/"+name+"?rev=4", nil, nil, 404)
	locked := site(t, db, true)
	call(t, locked, "/edit/"+name, form, csrf, 503)
	call(t, locked, "/admin", form, csrf, 503)
	call(t, locked, "/w/"+name, nil, nil, 200)
}

func TestRedirects(t *testing.T) {
	db := store.NewMemory()
	for _, edit := range []store.Edit{{Title: "대문", Text: "#넘겨주기 둘"}, {Title: "둘", Text: "#넘겨주기 대문"}} {
		if _, err := db.Save(t.Context(), edit); err != nil {
			t.Fatal(err)
		}
	}
	h := site(t, db, false)
	home := call(t, h, "/", nil, nil, 302)
	redirect := call(t, h, home.Header().Get("Location"), nil, nil, 302)
	call(t, h, redirect.Header().Get("Location"), nil, nil, 200)
	call(t, h, "/w/대문?noredirect=1", nil, nil, 200)
	call(t, h, "/w/없는문서", nil, nil, 404)
}
