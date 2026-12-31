package web

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"koballwiki/internal/admin"
	"koballwiki/internal/store"
)

type Config struct {
	Site, Home, Skin, FileBase, Origin string
	ReadOnly                           bool
}

type app struct {
	Config
	db   *store.Store
	auth *admin.Service
	t    *template.Template
}

func New(db *store.Store, cfg Config) (http.Handler, error) {
	kst := time.FixedZone("KST", 9*3600)
	t, err := template.New("wiki").Funcs(template.FuncMap{
		"path": url.PathEscape,
		"date": func(t time.Time) string { return t.In(kst).Format("2006-01-02 15:04:05") },
	}).ParseGlob(filepath.Join(cfg.Skin, "templates", "*.html"))
	if err != nil {
		return nil, err
	}
	a := &app{Config: cfg, db: db, t: t}
	a.auth = admin.New(db.DB(), a.render)
	mux := http.NewServeMux()
	a.auth.Register(mux)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/w/"+url.PathEscape(cfg.Home), http.StatusFound)
	})
	for _, route := range []string{"w", "raw", "history", "edit", "revert", "api/document"} {
		mux.HandleFunc("GET /"+route+"/{title...}", a.document)
	}
	mux.HandleFunc("POST /edit/{title...}", a.document)
	mux.HandleFunc("POST /revert/{title...}", a.document)
	for _, route := range []string{"RecentChanges", "search", "search/{query...}", "go", "api/search", "api/recent", "api/suggest", "random", "opensearch.xml"} {
		mux.HandleFunc("GET /"+route, a.list)
	}
	mux.HandleFunc("GET /healthz", a.health)
	assets := http.StripPrefix("/assets/", http.FileServer(http.Dir(filepath.Join(cfg.Skin, "assets"))))
	mux.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") || strings.Contains(r.URL.Path, "/.") {
			http.NotFound(w, r)
			return
		}
		assets.ServeHTTP(w, r)
	})
	handler := a.auth.Middleware(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'; img-src 'self' https: data:; style-src-attr 'unsafe-inline'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Cache-Control", "private, no-store")
		if r.Method != "GET" && r.Method != "HEAD" {
			if cfg.ReadOnly && r.URL.Path != "/member/login" && r.URL.Path != "/member/logout" {
				http.Error(w, "읽기 전용입니다.", http.StatusServiceUnavailable)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
		defer cancel()
		handler.ServeHTTP(w, r.WithContext(ctx))
	}), nil
}

func (a *app) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if db := a.db.DB(); db != nil && db.Client().Ping(ctx, nil) != nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	io.WriteString(w, "ok\n")
}

func (a *app) render(w http.ResponseWriter, r *http.Request, page string, data map[string]any) {
	a.page(w, r, 200, page, data)
}

func (a *app) page(w http.ResponseWriter, r *http.Request, status int, page string, data map[string]any) {
	if data == nil {
		data = make(map[string]any)
	}
	data["Page"], data["Site"], data["Home"], data["Path"] = page, a.Site, a.Home, r.URL.Path
	data["User"], data["CSRF"], data["ReadOnly"] = a.auth.User(r), a.auth.CSRF(r), a.ReadOnly
	if _, ok := data["Recent"]; !ok && status < 500 {
		if rows, err := a.db.Recent(r.Context(), 10); err == nil {
			data["Recent"] = a.visible(r, rows)
		}
	}
	var out bytes.Buffer
	if err := a.t.ExecuteTemplate(&out, page, data); err != nil {
		log.Printf("skin: %v", err)
		http.Error(w, "화면을 표시할 수 없습니다.", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	out.WriteTo(w)
}

func (a *app) fail(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	a.page(w, r, status, "error", map[string]any{"Title": fmt.Sprintf("오류 %d", status), "Error": msg})
}
