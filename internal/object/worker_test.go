package object

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUploadWorker(t *testing.T) {
	for _, k := range []string{"S3_BUCKET_NAME", "S3_ENDPOINT", "S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY"} {
		t.Setenv(k, "")
	}
	token := strings.Repeat("a", 64)
	key := "i/" + strings.Repeat("c", 64) + ".png"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if r.Method != "PUT" || r.URL.Path != "/"+key || r.Header.Get("Authorization") != "Bearer "+token ||
			r.Header.Get("Content-Type") != "image/png" || r.Header.Get("If-None-Match") != "*" {
			t.Error("bad worker request")
		}
		switch string(data) {
		case "image":
			w.WriteHeader(201)
		case "redirect":
			http.Redirect(w, r, "/other", 307)
		default:
			w.WriteHeader(412)
		}
	}))
	defer server.Close()
	t.Setenv("R2_UPLOAD_TOKEN", token)
	for _, origin := range []string{"", "http://example.com", "https://user@example.com", server.URL + "/extra"} {
		t.Setenv("R2_UPLOAD_URL", origin)
		if _, err := FromEnv(); err == nil {
			t.Fatal("invalid origin accepted")
		}
	}
	t.Setenv("R2_UPLOAD_URL", server.URL)
	b, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	b.worker.client.Transport = server.Client().Transport
	if err := b.Put(t.Context(), key, "image/png", []byte("image")); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"redirect", "duplicate"} {
		if b.Put(t.Context(), key, "image/png", []byte(body)) == nil {
			t.Fatal("failed upload accepted")
		}
	}
	if !errors.Is(b.Delete(t.Context(), key), errors.ErrUnsupported) {
		t.Fatal("worker must be upload only")
	}
	t.Setenv("S3_BUCKET_NAME", "other")
	if _, err := FromEnv(); err == nil {
		t.Fatal("mixed configuration accepted")
	}
}
