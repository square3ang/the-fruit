package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"koballwiki/internal/admin"
	"koballwiki/internal/object"
	"koballwiki/internal/store"
	"koballwiki/internal/web"
)

// Release builds pin both source links with go build -ldflags -X.
var engineRevision, skinRevision string

func env(key, fallback string) string {
	if s := os.Getenv(key); s != "" {
		return s
	}
	return fallback
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	demo := os.Getenv("KOBALL_DEMO") == "1"
	readOnly := os.Getenv("KOBALL_READ_ONLY")
	cfg := web.Config{
		EngineRevision: engineRevision,
		SkinRevision:   skinRevision,
		Site:           env("KOBALL_SITE", "thefruit"),
		Logo:           admin.Logo{Light: os.Getenv("KOBALL_LOGO"), Dark: os.Getenv("KOBALL_LOGO_DARK")},
		Home:           env("KOBALL_HOME", "대문"),
		Skin:           env("KOBALL_SKIN", "../skin"),
		FileBase:       os.Getenv("KOBALL_FILE_BASE"),
		Origin:         env("KOBALL_ORIGIN", "http://127.0.0.1:8080"),
		ReadOnly:       readOnly != "0" && !(demo && readOnly == ""),
	}
	var db *store.Store
	if demo {
		log.Print("demo: temporary memory store; data will be lost on shutdown")
		db = store.NewMemory()
		for _, page := range []store.Edit{
			{Title: cfg.Home, Text: "= " + cfg.Site + " =\n'''" + cfg.Site + "'''에 오신 것을 환영합니다!\n\n== 시작하기 ==\n * [[도움말:문서 편집]]\n * [[연습장]]\n\n== 둘러보기 ==\n검색창에서 문서를 찾거나 최근 변경에서 새 글을 확인하세요."},
			{Title: "도움말:문서 편집", Text: "== 문서 편집 ==\n편집을 누르고 내용을 수정한 뒤 요약을 남겨 주세요.\n\n[[연습장]]에서 연습할 수 있습니다."},
			{Title: "연습장", Text: "== 연습장 ==\n자유롭게 편집해 보세요."},
		} {
			page.Author = "예시"
			page.Summary = "예시 문서 생성"
			if _, err := db.Save(ctx, page); err != nil {
				return err
			}
		}
	} else {
		uri := os.Getenv("KOBALL_MONGO_URI")
		if uri == "" {
			return errors.New("set KOBALL_MONGO_URI or use KOBALL_DEMO=1 for temporary data")
		}
		startup, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var err error
		db, err = store.Open(startup, uri, env("KOBALL_DB", "koballwiki"))
		if err != nil {
			return errors.New("cannot open MongoDB; check configuration and connectivity")
		}
		defer db.Close(context.Background())
	}
	var err error
	cfg.Uploads, err = object.FromEnv()
	if err != nil {
		return err
	}
	if cfg.FileBase == "" {
		cfg.FileBase = os.Getenv("S3_PUBLIC_HOST")
	}
	handler, err := web.New(db, cfg)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr: env("KOBALL_ADDR", "127.0.0.1:8080"), Handler: handler,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	log.Printf("listen %s read-only=%t", server.Addr, cfg.ReadOnly)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
