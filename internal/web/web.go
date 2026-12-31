package web

import (
	"bytes"
	"context"
	"encoding/hex"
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
	"koballwiki/internal/object"
	"koballwiki/internal/store"
)

var kst = time.FixedZone("KST", 9*3600)

type Config struct {
	EngineRevision, SkinRevision       string
	Uploads                            *object.Bucket
	Site, Home, Skin, FileBase, Origin string
	Logo                               admin.Logo
	ReadOnly                           bool
}

type app struct {
	Config
	db   *store.Store
	auth *admin.Service
	t    *template.Template
}

func New(db *store.Store, cfg Config) (http.Handler, error) {
	if cfg.EngineRevision != "" || cfg.SkinRevision != "" {
		for _, rev := range []string{cfg.EngineRevision, cfg.SkinRevision} {
			if _, err := hex.DecodeString(rev); len(rev) != 40 || err != nil {
				return nil, fmt.Errorf("engine and skin revisions must both be full Git commit IDs")
			}
		}
	}
	if err := cfg.Logo.Validate(); err != nil {
		return nil, err
	}

	t, err := template.New("wiki").Funcs(template.FuncMap{
		"path": url.PathEscape,
		"date": func(t time.Time) string { return t.In(kst).Format("2006-01-02 15:04:05") },
	}).ParseGlob(filepath.Join(cfg.Skin, "templates", "*.html"))
	if err != nil {
		return nil, err
	}
	a := &app{Config: cfg, db: db, t: t}
	a.auth = admin.New(db.DB(), a.render)
	a.auth.ReadOnly = cfg.ReadOnly
	a.auth.RenderError = a.fail
	mux := http.NewServeMux()
	a.auth.Register(mux)
	a.registerRequests(mux)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/w/"+url.PathEscape(cfg.Home), http.StatusFound)
	})
	for _, route := range []string{"w", "raw", "history", "edit", "revert", "diff", "blame", "move", "delete", "backlink", "api/document"} {
		mux.HandleFunc("GET /"+route+"/{title...}", a.document)
	}
	for _, route := range []string{"edit", "move", "delete"} {
		mux.HandleFunc("POST /"+route+"/{title...}", a.document)
	}
	for _, path := range []string{"/Upload", "/upload"} {
		mux.HandleFunc("GET "+path, a.upload)
		mux.HandleFunc("POST "+path, a.upload)
	}
	for route := range specialNames {
		mux.HandleFunc("GET /"+route, a.special)
	}
	mux.HandleFunc("GET /License", func(w http.ResponseWriter, r *http.Request) {
		a.render(w, r, "license", map[string]any{"Title": "라이선스"})
	})
	mux.HandleFunc("POST /revert/{title...}", a.document)
	for _, route := range []string{"RecentChanges", "Search", "Search/{query...}", "RandomPage", "search", "search/{query...}", "go", "api/search", "api/recent", "api/suggest", "random", "opensearch.xml"} {
		mux.HandleFunc("GET /"+route, a.list)
	}
	mux.HandleFunc("GET /admin/batch_revert", a.batchRevert)
	mux.HandleFunc("POST /admin/batch_revert", a.batchRevert)
	mux.HandleFunc("GET /contribution/{author...}", a.contributions)
	mux.HandleFunc("GET /contribution/author/{author}/document", a.contributions)
	mux.HandleFunc("GET /contribution/{uuid}/document", a.contributions)
	mux.HandleFunc("GET /healthz", a.health)
	assets := http.StripPrefix("/assets/", http.FileServer(http.Dir(filepath.Join(cfg.Skin, "assets"))))
	mux.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") || strings.Contains(r.URL.Path, "/.") {
			http.NotFound(w, r)
			return
		}
		assets.ServeHTTP(w, r)
	})
	handler := a.auth.Middleware(a.auth.Settings(mux))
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
			limit := int64(8 << 20)
			if r.URL.Path == "/Upload" || r.URL.Path == "/upload" {
				limit = 11 << 20
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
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
	data["EngineRevision"], data["SkinRevision"] = a.EngineRevision, a.SkinRevision
	user := a.auth.User(r)
	data["User"], data["CSRF"], data["ReadOnly"] = user, a.auth.CSRF(r), a.ReadOnly
	a.auth.ApplySettings(r, data)
	if user.ID != "" {
		data["RequestUpdates"] = a.requestUpdates(r)
		data["TalkUpdates"] = a.auth.TalkUpdates(r)
	}
	logo, err := a.auth.SiteLogo(r.Context(), a.Logo)
	if err != nil && page == "admin" {
		http.Error(w, "로고 설정을 불러오지 못했습니다.", 503)
		return
	}
	data["Logo"], data["LogoDark"] = logo.Light, logo.Dark
	if page == "read" {
		if title, _ := data["Title"].(string); strings.HasPrefix(title, "분류:") && data["Historical"] != true {
			if err := a.categoryMembers(r, title, data); err != nil {
				a.storeError(w, r, err)
				return
			}
		}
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
