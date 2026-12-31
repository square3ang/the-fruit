package web

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"koballwiki/internal/object"
	"koballwiki/internal/store"
)

func TestUploadNames(t *testing.T) {
	for _, raw := range []string{"../bad.png", `a\bad.png`, ".png", "bad.svg", "bad\u202e.png", "x#test.png", "[[x]].png", "x.jpg"} {
		if got := fileTitle(raw, "png"); got != "" {
			t.Errorf("accepted %q as %q", raw, got)
		}
	}
	if got := fileTitle(" 파일:가  나 ", "png"); got != "파일:가 나.png" {
		t.Fatal(got)
	}
}

func TestUpload(t *testing.T) {
	db := store.NewMemory()
	var sample bytes.Buffer
	if err := png.Encode(&sample, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	const title = "파일:사진.png"
	operations := make(chan string, 10)
	race := make(chan bool, 1)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !regexp.MustCompile(`^AWS4-HMAC-SHA256 Credential=test/[0-9]{8}/auto/s3/aws4_request,`).MatchString(r.Header.Get("Authorization")) || !regexp.MustCompile(`^/test/i/[a-f0-9]{64}\.png$`).MatchString(r.URL.Path) {
			t.Errorf("bad signature or path %s", r.URL.Path)
		}
		operations <- r.Method + " " + r.URL.Path
		if r.Method == "DELETE" {
			w.WriteHeader(204)
			return
		}
		if r.Header.Get("X-Amz-Sdk-Checksum-Algorithm") != "" || r.Header.Get("X-Amz-Trailer") != "" || r.Header.Get("Content-Encoding") != "" || r.ContentLength != int64(sample.Len()) {
			t.Error("unexpected streaming or checksum headers")
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(data, sample.Bytes()) || r.Header.Get("Content-Type") != "image/png" || r.Header.Get("If-None-Match") != "*" {
			t.Error("incorrect PUT")
		}
		select {
		case <-race:
			if _, err := db.Save(context.Background(), store.Edit{Title: title, Base: 2, Text: "concurrent"}); err != nil {
				t.Error(err)
			}
		default:
		}
	}))
	defer mock.Close()
	for key, value := range map[string]string{"S3_ENDPOINT": mock.URL, "S3_BUCKET_NAME": "test", "S3_REGION": "auto", "S3_FORCE_PATH_STYLE": "true", "S3_ACCESS_KEY_ID": "test", "S3_SECRET_ACCESS_KEY": "test"} {
		t.Setenv(key, value)
	}
	bucket, err := object.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KOBALL_ADMIN_USER", "tester")
	t.Setenv("KOBALL_ADMIN_HASH", string(hash))
	h, err := New(db, Config{Skin: "../../../skin", FileBase: "https://images.example", Uploads: bucket})
	if err != nil {
		t.Fatal(err)
	}
	request := func(r *http.Request, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %.150s", r.Method, r.URL, w.Code, status, w.Body.String())
		}
		return w
	}
	start := request(httptest.NewRequest("GET", "/Upload", nil), 200)
	request(httptest.NewRequest("POST", "/Upload", nil), 403)
	c := start.Result().Cookies()[0]
	login := httptest.NewRequest("POST", "/member/login", strings.NewReader(url.Values{"username": {"tester"}, "password": {"password"}, "csrf": {c.Value}}.Encode()))
	login.AddCookie(c)
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cookies := request(login, 303).Result().Cookies()
	csrf := ""
	for _, cookie := range cookies {
		if strings.HasSuffix(cookie.Name, "_csrf") {
			csrf = cookie.Value
		}
	}
	get := func(path string) string {
		r := httptest.NewRequest("GET", path, nil)
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		return request(r, 200).Body.String()
	}
	if !strings.Contains(get("/upload"), "multipart/form-data") {
		t.Fatal("missing form")
	}
	send := func(token, base string, data []byte, status int) {
		t.Helper()
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		for key, value := range map[string]string{"csrf": token, "base": base, "description": "출처"} {
			if err := form.WriteField(key, value); err != nil {
				t.Fatal(err)
			}
		}
		file, err := form.CreateFormFile("file", "사진.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Write(data); err != nil {
			t.Fatal(err)
		}
		if err = form.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/upload", &buf)
		r.Header.Set("Content-Type", form.FormDataContentType())
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		request(r, status)
	}
	send("bad", "", sample.Bytes(), 403)
	send(csrf, "", []byte("<svg/>"), 400)
	send(csrf, "", sample.Bytes()[:33], 400)
	send(csrf, "", make([]byte, 10<<20+1), 413)
	send(csrf, "", sample.Bytes(), 303)
	if !strings.Contains(get("/Upload?title="+url.QueryEscape(title)), "출처") {
		t.Fatal("missing description")
	}
	send(csrf, "0", sample.Bytes(), 409)
	send(csrf, "1", sample.Bytes(), 303)
	race <- true
	send(csrf, "2", sample.Bytes(), 409)
	rows, err := db.History(t.Context(), title, 10)
	if err != nil || len(rows) != 3 || rows[0].FileKey != rows[1].FileKey || rows[1].FileKey == rows[2].FileKey || rows[2].AuthorID == "" {
		t.Fatalf("bad history %+v %v", rows, err)
	}
	if !strings.Contains(get("/w/"+url.PathEscape(title)+"?rev=1"), rows[2].FileKey) {
		t.Error("missing historical image")
	}
	if len(operations) != 4 || <-operations != "PUT /test/"+rows[2].FileKey || <-operations != "PUT /test/"+rows[1].FileKey {
		t.Fatal("unexpected S3 operations")
	}
	if put, del := <-operations, <-operations; !strings.HasPrefix(put, "PUT ") || del != "DELETE "+strings.TrimPrefix(put, "PUT ") {
		t.Fatal("incorrect cleanup", put, del)
	}
	revert := func(base, rev string) {
		r := httptest.NewRequest("POST", "/revert/"+url.PathEscape(title), strings.NewReader(url.Values{"csrf": {csrf}, "base": {base}, "rev": {rev}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		request(r, 303)
	}
	revert("3", "1")
	if current, err := db.Get(t.Context(), title, 0); err != nil || current.FileKey != rows[2].FileKey || current.Text != rows[2].Text || len(operations) != 0 {
		t.Fatalf("revert did not reuse original image: %+v %v", current, err)
	}
	if _, err := db.Save(t.Context(), store.Edit{Title: title, Base: 4, Delete: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Save(t.Context(), store.Edit{Title: title, Base: 5, Text: "설명만"}); err != nil {
		t.Fatal(err)
	}
	send(csrf, "6", sample.Bytes(), 303)
	revert("7", "6")
	if current, err := db.Get(t.Context(), title, 0); err != nil || current.FileKey != "" || current.Text != "설명만" {
		t.Fatalf("image survived text-only revert: %+v %v", current, err)
	}
}
