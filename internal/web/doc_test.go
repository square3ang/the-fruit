package web

import (
	"golang.org/x/crypto/bcrypt"
	"html/template"
	"koballwiki/internal/admin"
	"koballwiki/internal/store"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func signedIn(t *testing.T, h http.Handler) http.Handler {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("test-secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KOBALL_ADMIN_USER", "editor")
	t.Setenv("KOBALL_ADMIN_HASH", string(hash))
	csrf := call(t, h, "/member/login", nil, nil, 200).Result().Cookies()[0]
	form := url.Values{"username": {"editor"}, "password": {"test-secret"}, "csrf": {csrf.Value}, "redirect": {"/edit/Test"}}
	result := call(t, h, "/member/login", form, csrf, 303).Result()
	if result.Header.Get("Location") != "/edit/Test" {
		t.Fatal("missing editor redirect")
	}
	for _, cookie := range result.Cookies() {
		if strings.HasSuffix(cookie.Name, "koball_session") {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.AddCookie(cookie); h.ServeHTTP(w, r) })
		}
	}
	t.Fatal("no session")
	return nil
}

func TestDocumentActions(t *testing.T) {
	db := store.NewMemory()
	for _, e := range []store.Edit{{Title: "Test", Text: "<script>"}, {Title: "Test", Base: 1, Text: "[[Missing|target]]"}, {Title: "Other", Text: "[[Test#section]]"}} {
		if _, err := db.Save(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	guest := site(t, db, false)
	response := call(t, guest, "/edit/Test", nil, nil, 200)
	tools := response.Body.String()
	read := call(t, guest, "/w/Test", nil, nil, 200).Body.String()
	for _, action := range []string{"move", "delete"} {
		if strings.Contains(read, `redirect=%2f`+action+`%2fTest`) {
			t.Errorf("unexpected %s on read page", action)
		}
		if !strings.Contains(tools, `href="/member/login?redirect=%2f`+action+`%2fTest"`) {
			t.Errorf("missing guest login link for %s", action)
		}
		call(t, guest, "/"+action+"/Test", nil, nil, 403)
	}
	if !strings.Contains(response.Body.String(), "로그인 후 저장") {
		t.Fatal("login missing")
	}
	token := response.Result().Cookies()[0]
	form := url.Values{"csrf": {token.Value}, "base": {"2"}, "text": {"draft"}, "summary": {"reason"}}
	for _, action := range []string{"edit", "move", "delete", "revert"} {
		call(t, guest, "/"+action+"/Test", form, token, 403)
	}
	for _, path := range []string{"/edit/New", "/Search?q=Test", "/License", "/new_edit_request/Test", "/history/Test?from=1"} {
		call(t, guest, path, nil, nil, 200)
	}
	call(t, guest, "/RandomPage", nil, nil, 200)
	for route := range specialNames {
		call(t, guest, "/"+route, nil, nil, 200)
	}
	for path, want := range map[string]string{"/NeededPages": "/w/Missing", "/backlink/Test": "/w/Other", "/diff/Test?rev=2": "- &lt;script&gt;"} {
		if !strings.Contains(call(t, guest, path, nil, nil, 200).Body.String(), want) {
			t.Fatal(path, want)
		}
	}
	call(t, guest, "/diff/Test?oldrev=-1", nil, nil, 400)
	h := signedIn(t, guest)
	tools = call(t, h, "/edit/Test", nil, nil, 200).Body.String()
	if !strings.Contains(tools, `href="/move/Test"`) || !strings.Contains(tools, `href="/delete/Test"`) {
		t.Fatal("missing authorized document actions")
	}
	form.Set("action", "preview")
	preview := call(t, h, "/edit/Test", form, token, 200).Body.String()
	if !strings.Contains(preview, "미리보기</h2>") || !strings.Contains(preview, `href="/move/Test"`) {
		t.Fatal("preview missing")
	}
	if got := call(t, h, "/raw/Test", nil, nil, 200).Body.String(); got != "[[Missing|target]]" {
		t.Fatal("preview saved")
	}
	form.Del("action")
	call(t, h, "/move/Test", nil, nil, 200)
	form.Set("target", "Other")
	call(t, h, "/move/Test", form, token, 409)
	form.Set("target", "New")
	call(t, h, "/move/Test", form, token, 303)
	if dest := call(t, guest, "/w/Test", nil, nil, 302).Header().Get("Location"); dest != "/w/New?from=Test" {
		t.Fatalf("unexpected move redirect: %s", dest)
	}
	call(t, guest, "/w/New?from=Test", nil, nil, 200)
	if got := call(t, h, "/raw/New", nil, nil, 200).Body.String(); got != "[[Missing|target]]" {
		t.Fatal("copy lost")
	}
	call(t, h, "/delete/New", nil, nil, 200)
	call(t, h, "/delete/New", form, token, 409)
	form.Set("base", "1")
	call(t, h, "/delete/New", form, token, 400)
	form.Set("confirm", "1")
	call(t, h, "/delete/New", form, token, 303)
	call(t, h, "/w/New", nil, nil, 404)
	call(t, h, "/w/New?rev=1", nil, nil, 200)
}

func TestAuthorsAndBatch(t *testing.T) {
	db := store.NewMemory()
	for _, name := range []string{"A", "B"} {
		for i, author := range []string{"Kim", "Park"} {
			if _, err := db.Save(t.Context(), store.Edit{Title: name, Base: i, Author: author, Text: "start\n" + author + "\nend"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	h := signedIn(t, site(t, db, false))
	call(t, h, "/admin/batch_revert", nil, nil, 403)
	for _, path := range []string{"/contribution/Kim", "/contribution/author/Kim/document"} {
		call(t, h, path, nil, nil, 200)
	}
	b := call(t, h, "/blame/A", nil, nil, 200).Body.String()
	if !strings.Contains(b, "Kim") || !strings.Contains(b, "Park") {
		t.Fatal("incorrect authors")
	}
	// Exercise the review and conflict checks separately; demo has no batch grants.
	a := &app{db: db, t: template.Must(template.New("batchRevert").Parse(`{{.Plan}}{{.Results}}{{define "login"}}login{{end}}{{define "error"}}{{.Error}}{{end}}`))}
	a.auth = admin.New(nil, a.render)
	mux := http.NewServeMux()
	a.auth.Register(mux)
	mux.HandleFunc("/review", a.reviewBatch)
	h = signedIn(t, a.auth.Middleware(mux))
	token := call(t, h, "/review", nil, nil, 200).Result().Cookies()[0]
	form := url.Values{"csrf": {token.Value}, "titles": {"A\r\nB"}, "reason": {"reason"}, "action": {"review"}}
	call(t, h, "/review", form, token, 200)
	form.Set("action", "confirm")
	form["base"] = []string{"2", "1"}
	call(t, h, "/review", form, token, 409)
	form["base"] = []string{"2", "2"}
	call(t, h, "/review", form, token, 200)
	for _, name := range []string{"A", "B"} {
		d, err := db.Get(t.Context(), name, 0)
		if err != nil || d.Rev != 3 || d.Text != "start\nKim\nend" || d.Author != "editor" {
			t.Fatalf("%+v %v", d, err)
		}
	}
}
