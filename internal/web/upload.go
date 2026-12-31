package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	_ "golang.org/x/image/webp"
	"golang.org/x/text/unicode/norm"
	"koballwiki/internal/store"
)

// Bound peak decoder memory independently of per-user write limits.
var uploadSlots = make(chan struct{}, 1)

func imageFormat(data []byte) string {
	c, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || c.Width < 1 || c.Height < 1 || c.Width > 16384 || c.Height > 16384 || c.Width*c.Height > 16_000_000 {
		return ""
	}
	switch format {
	case "png", "jpeg", "webp":
	default:
		return ""
	}
	if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
		return ""
	}
	return format
}

func fileTitle(raw, format string) string {
	name := strings.TrimPrefix(strings.TrimSpace(raw), "파일:")
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 180 || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return ""
	}
	name = norm.NFC.String(strings.Join(strings.Fields(name), " "))
	if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\:?#%|<>[]{}"`) {
		return ""
	}
	ext := path.Ext(name)
	if ext == "" {
		name += "." + format
	} else if !strings.EqualFold(ext, "."+format) && !(format == "jpg" && strings.EqualFold(ext, ".jpeg")) {
		return ""
	}
	return "파일:" + name
}

func (a *app) upload(w http.ResponseWriter, r *http.Request) {
	user := a.auth.User(r)
	enabled := a.Uploads != nil && a.FileBase != ""
	ctx := r.Context()
	allowed := func(title string) bool { return a.auth.Allowed(r, title, "read") && a.auth.Allowed(r, title, "edit") }
	if r.Method != "POST" {
		data := map[string]any{"Title": "파일 올리기", "Enabled": enabled, "Base": 0}
		if title := r.URL.Query().Get("title"); user.ID != "" && strings.HasPrefix(title, "파일:") {
			if !validTitle(title) || !allowed(title) {
				a.fail(w, r, 403, "파일을 교체할 권한이 없습니다.")
				return
			}
			doc, err := a.db.Get(ctx, title, 0)
			if err != nil {
				a.storeError(w, r, err)
				return
			}
			data["Base"], data["Filename"], data["Description"] = doc.Rev, strings.TrimPrefix(title, "파일:"), doc.Text
		}
		a.render(w, r, "upload", data)
		return
	}
	if user.ID == "" {
		a.fail(w, r, 403, "파일을 올리려면 로그인해 주세요.")
		return
	}
	if !enabled || a.ReadOnly {
		a.fail(w, r, 503, "지금은 파일을 올릴 수 없습니다.")
		return
	}
	select {
	case uploadSlots <- struct{}{}:
		defer func() { <-uploadSlots }()
	default:
		a.fail(w, r, 429, "잠시 후 다시 시도해 주세요.")
		return
	}
	if err := r.ParseMultipartForm(11 << 20); err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			a.fail(w, r, 413, "파일은 10 MiB까지 올릴 수 있습니다.")
		} else {
			a.fail(w, r, 400, "파일 전송 형식을 확인해 주세요.")
		}
		return
	}
	defer r.MultipartForm.RemoveAll()
	if !a.auth.ValidCSRF(r) {
		a.fail(w, r, 403, "새로고침 후 다시 시도해 주세요.")
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) != 1 || len(r.MultipartForm.File) != 1 {
		a.fail(w, r, 400, "이미지 한 개를 선택해 주세요.")
		return
	}
	if files[0].Size > 10<<20 {
		a.fail(w, r, 413, "파일은 10 MiB까지 올릴 수 있습니다.")
		return
	}
	f, err := files[0].Open()
	if err != nil {
		a.fail(w, r, 400, "파일을 열 수 없습니다.")
		return
	}
	defer f.Close()
	data := make([]byte, files[0].Size)
	if _, err = io.ReadFull(f, data); err != nil {
		a.fail(w, r, 400, "파일을 읽을 수 없습니다.")
		return
	}
	format := imageFormat(data)
	if format == "" {
		a.fail(w, r, 400, "1,600만 화소 이하의 PNG, JPEG, WebP 이미지를 선택해 주세요.")
		return
	}
	ext := format
	if ext == "jpeg" {
		ext = "jpg"
	}
	name := r.PostForm.Get("title")
	if name == "" {
		name = files[0].Filename
	}
	title := fileTitle(name, ext)
	text := strings.ReplaceAll(r.PostForm.Get("description"), "\r\n", "\n")
	base := 0
	if s := r.PostForm.Get("base"); s != "" {
		base, err = strconv.Atoi(s)
	}
	if title == "" || err != nil || base < 0 || len(text) > 2<<20 || !utf8.ValidString(text) {
		a.fail(w, r, 400, "파일 이름과 확장자, 설명을 확인해 주세요.")
		return
	}
	if !allowed(title) {
		a.fail(w, r, 403, "파일을 올릴 권한이 없습니다.")
		return
	}
	head, err := a.db.Get(ctx, title, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		a.storeError(w, r, err)
		return
	}
	if head.Rev != base {
		a.fail(w, r, 409, "이미 같은 이름의 문서가 있습니다. 최신 판을 확인하고 다시 시도해 주세요.")
		return
	}
	var id [32]byte
	rand.Read(id[:])
	key := "i/" + hex.EncodeToString(id[:]) + "." + ext
	file := store.Revision{Title: title, FileKey: key}
	if _, err := file.FileURL(a.FileBase); err != nil {
		a.fail(w, r, 503, "파일 저장소 설정을 확인해 주세요.")
		return
	}
	if err = a.Uploads.Put(ctx, key, "image/"+format, data); err != nil {
		log.Printf("upload PUT failed; check object %s", key)
		a.fail(w, r, 502, "이미지를 저장하지 못했습니다.")
		return
	}
	edit := store.Edit{Title: title, Base: base, AuthorID: user.ID, Author: user.Name, Text: text, Summary: "파일 올리기"}
	_, err = a.db.SaveUpload(ctx, edit, key)
	if err != nil {
		// A timed-out insert may have committed. Never delete an object on an uncertain result.
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		saved, check := a.db.Get(cleanup, title, base+1)
		switch {
		case check == nil && saved.FileKey == key:
		case check == nil || errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrForbidden):
			if a.Uploads.Delete(cleanup, key) != nil {
				log.Printf("upload cleanup failed: %s", key)
			}
			if errors.Is(err, store.ErrConflict) {
				a.fail(w, r, 409, "파일이 변경되었습니다. 최신 판을 확인해 주세요.")
			} else {
				a.storeError(w, r, err)
			}
			return
		default:
			log.Printf("upload commit uncertain; check object %s", key)
			a.storeError(w, r, err)
			return
		}
	}
	http.Redirect(w, r, "/w/"+url.PathEscape(title), http.StatusSeeOther)
}
