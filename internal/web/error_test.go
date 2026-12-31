package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"koballwiki/internal/store"
)

func TestAdminNavigationErrors(t *testing.T) {
	h := site(t, store.NewMemory(), false)
	for _, tc := range []struct {
		method, path, accept string
		status               int
		html                 bool
	}{
		{"GET", "/developer", "text/html,application/xhtml+xml", 403, true},
		{"GET", "/member/mypage", "text/html;q=0.8", 403, true},
		{"GET", "/member/signup", "text/html", 404, true},
		{"GET", "/developer", "text/html;q=0", 403, false},
		{"GET", "/developer", "*/*", 403, false},
		{"POST", "/developer", "text/html", 403, false},
		{"GET", "/assets/missing.css", "text/html", 404, false},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set("Accept", tc.accept)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") != tc.html ||
			(tc.html && strings.Count(w.Body.String(), `role="alert"`) != 1) {
			t.Errorf("%+v: status %d, type %s", tc, w.Code, w.Header().Get("Content-Type"))
		}
	}
}
