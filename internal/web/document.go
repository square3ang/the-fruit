package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"koballwiki/internal/markup"
	"koballwiki/internal/store"
)

func validTitle(s string) bool {
	if len(s) == 0 || len(s) > 1024 || strings.TrimSpace(s) != s || !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if part == "." || part == ".." || part == "" {
			return false
		}
	}
	return true
}

func (a *app) document(w http.ResponseWriter, r *http.Request) {
	title := r.PathValue("title")
	if !validTitle(title) {
		a.fail(w, r, 400, "문서 이름을 확인해 주세요.")
		return
	}
	route, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !a.auth.Allowed(r, title, "read") {
		a.fail(w, r, 403, "읽기 권한이 없습니다.")
		return
	}
	user := a.auth.User(r)
	canEdit := !a.ReadOnly && user.ID != "" && a.auth.Allowed(r, title, "edit")
	data := map[string]any{"Title": title, "CanEdit": canEdit, "EditPath": "/edit/" + url.PathEscape(title)}
	ctx := r.Context()
	params := r.URL.Query()
	if route == "history" || route == "diff" || route == "w" && (params.Has("rev") || params.Has("uuid")) {
		canRevert := canEdit && a.auth.Allowed(r, title, "revert")
		data["CanRevert"] = canRevert
		data["ShowRevert"] = canRevert || !a.ReadOnly && user.ID == ""
	}
	switch route {
	case "backlink":
		a.special(w, r)
		return
	case "history":
		a.history(w, r, title, data)
		return
	case "revert", "move", "delete":
		if route == "revert" && !a.ReadOnly && user.ID == "" && r.Method != http.MethodPost {
			http.Redirect(w, r, "/member/login?redirect="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		if !canEdit || !a.auth.Allowed(r, title, route) {
			msg := "권한이 없습니다."
			if route == "revert" {
				msg = "이 문서를 되돌리려면 편집 및 복원 권한이 필요합니다."
			}
			a.fail(w, r, 403, msg)
			return
		}
	}
	post := r.Method == "POST"
	if post {
		if err := r.ParseForm(); err != nil {
			a.fail(w, r, 400, "입력 크기와 형식을 확인해 주세요.")
			return
		}
		if !a.auth.ValidCSRF(r) {
			a.fail(w, r, 403, "세션이 만료되었습니다. 새로고침 후 다시 시도해 주세요.")
			return
		}
	}
	if route == "edit" && post && !canEdit && r.PostForm.Get("action") != "preview" {
		a.fail(w, r, 403, "저장하려면 로그인과 편집 권한이 필요합니다.")
		return
	}
	if post {
		if route == "revert" && (params.Has("uuid") || params.Has("rev") || params.Has("base") || len(r.PostForm["base"]) != 1) {
			a.fail(w, r, 400, "되돌릴 판과 현재 판을 확인해 주세요.")
			return
		}
		params = r.PostForm
	}
	version := params.Get("rev")
	useUUID := params.Has("uuid") && (!post || route == "revert")
	if len(params["uuid"])+len(params["rev"]) > 1 || params.Has("rev") && version == "" {
		a.fail(w, r, 400, "판 번호와 UUID 중 하나만 지정해 주세요.")
		return
	}
	if (route == "move" || route == "delete") && (version != "" || useUUID) {
		a.fail(w, r, 400, "최신 판에서만 처리할 수 있습니다.")
		return
	}
	rev := 0
	if version != "" || route == "revert" && !useUUID {
		var err error
		rev, err = strconv.Atoi(version)
		if err != nil || rev < 1 {
			a.fail(w, r, 400, "판 번호를 확인해 주세요.")
			return
		}
	}
	var doc store.Revision
	var err error
	if useUUID {
		doc, err = a.db.GetUUID(ctx, title, params.Get("uuid"))
		if err != nil {
			a.storeError(w, r, err)
			return
		}
		rev = doc.Rev
	} else {
		doc, err = a.db.Get(ctx, title, rev)
	}
	missing := errors.Is(err, store.ErrNotFound)
	if err != nil && (!missing || rev > 0) {
		a.storeError(w, r, err)
		return
	}
	if missing {
		doc = store.Revision{Title: title}
	}
	if route == "diff" && !missing {
		a.diff(w, r, doc, data)
		return
	}
	if doc.Deleted || missing {
		if (route != "w" && route != "edit") || rev > 0 {
			a.storeError(w, r, store.ErrNotFound)
			return
		}
		doc.Text = ""
		data["Missing"] = true
	}
	data["Doc"], data["Historical"] = doc, rev > 0
	switch route {
	case "move", "delete":
		a.changeTitle(w, r, route, doc, data)
	case "blame":
		a.blame(w, r, doc, data)
	case "api":
		writeJSON(w, 200, publicDoc(doc, true))
	case "raw":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, doc.Text)
	case "w":
		if rev > 0 {
			head, err := a.db.Get(ctx, title, 0)
			if err != nil {
				a.storeError(w, r, err)
				return
			}
			data["Head"], data["Recover"] = head.Rev, head.Deleted
			rows, err := a.db.HistoryRange(ctx, title, max(1, rev-1), min(head.Rev, rev+1))
			if err != nil {
				a.storeError(w, r, err)
				return
			}
			for _, row := range rows {
				if !row.Deleted && row.Rev < rev {
					data["Previous"] = row.Rev
				} else if !row.Deleted && row.Rev > rev {
					data["Next"] = row.Rev
				}
			}
		}
		if rev == 0 && a.redirectDocument(w, r, doc, data) {
			return
		}
		if missing || doc.Deleted {
			a.page(w, r, 404, "read", data)
			return
		}
		rendered := a.renderDoc(r, doc)
		data["Starred"] = user.ID != "" && a.auth.Starred(r, title)
		data["HTML"] = rendered.HTML
		if file, e := doc.FileURL(a.FileBase); e == nil {
			data["FileURL"] = file
		}
		a.render(w, r, "read", data)
	case "edit", "revert":
		if route == "edit" && !a.ReadOnly && rev == 0 && !missing && !doc.Deleted {
			movable := doc.FileKey == "" && !strings.HasPrefix(title, "파일:")
			data["ShowMove"], data["ShowDelete"] = movable, true
			data["CanMove"] = canEdit && movable && a.auth.Allowed(r, title, "move")
			data["CanDelete"] = canEdit && a.auth.Allowed(r, title, "delete")
		}
		if post {
			a.save(w, r, route, doc, data)
			return
		}
		if route == "revert" {
			a.confirmRevert(w, r, doc, data, 200)
			return
		}
		base := doc.Rev
		if rev != 0 {
			head, e := a.db.Get(ctx, title, 0)
			if e != nil {
				a.storeError(w, r, e)
				return
			}
			base = head.Rev
			data["Recover"] = head.Deleted
		}
		var notice strings.Builder
		for line := range strings.SplitSeq(doc.Text, "\n") {
			if text, ok := strings.CutPrefix(line, "##@"); ok {
				notice.WriteString(text)
				notice.WriteByte('\n')
			}
		}
		if notice.Len() > 0 {
			data["EditNotice"] = a.renderDoc(r, store.Revision{Title: title, Text: notice.String()}).HTML
		}
		data["Base"] = base
		a.render(w, r, route, data)
	}
}

func (a *app) confirmRevert(w http.ResponseWriter, r *http.Request, doc store.Revision, data map[string]any, status int) {
	head, err := a.db.Get(r.Context(), doc.Title, 0)
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	if doc.Rev >= head.Rev {
		a.fail(w, r, 400, "현재 판보다 이전 판을 선택해 주세요.")
		return
	}
	data["Base"], data["Old"], data["Recover"] = head.Rev, head, head.Deleted
	data["Diff"], data["FileChanged"] = lineDiff(head.Text, doc.Text), head.FileKey != doc.FileKey
	a.page(w, r, status, "revert", data)
}

func (a *app) save(w http.ResponseWriter, r *http.Request, route string, doc store.Revision, data map[string]any) {
	form := r.PostForm
	base, err := strconv.Atoi(form.Get("base"))
	if err != nil || base < 0 || (route == "edit" && !form.Has("text")) || (route == "revert" && base < 1) {
		a.fail(w, r, 400, "입력값이 누락되었습니다.")
		return
	}
	summary := strings.TrimSpace(form.Get("summary"))
	if route == "edit" {
		doc.Text = strings.ReplaceAll(form.Get("text"), "\r\n", "\n")
	} else {
		if doc.Rev >= base {
			a.fail(w, r, 400, "현재 판보다 이전 판을 선택해 주세요.")
			return
		}
		summary = strings.TrimSpace("r" + strconv.Itoa(doc.Rev) + "로 되돌림 " + summary)
	}
	data["Doc"], data["Base"], data["Summary"] = doc, base, form.Get("summary")
	if !utf8.ValidString(doc.Text) || !utf8.ValidString(summary) || len(doc.Text) > 2<<20 || utf8.RuneCountInString(summary) > 500 {
		data["Error"] = "본문은 2 MiB 이하, 요약은 500자 이하의 UTF-8로 작성해 주세요."
		if route == "revert" {
			a.confirmRevert(w, r, doc, data, 400)
			return
		}
		a.page(w, r, 400, route, data)
		return
	}
	if route == "edit" && form.Get("action") == "preview" {
		data["Preview"] = a.renderDoc(r, doc).HTML
		a.render(w, r, "edit", data)
		return
	}
	user := a.auth.User(r)
	edit := store.Edit{Title: doc.Title, Text: doc.Text, Base: base, Summary: summary, Author: user.Name, AuthorID: user.ID}
	if route == "revert" {
		edit.Action = "revert"
	}
	if route == "revert" && strings.HasPrefix(doc.Title, "파일:") {
		_, err = a.db.RevertFile(r.Context(), edit, doc)
	} else {
		_, err = a.db.Save(r.Context(), edit)
	}
	if errors.Is(err, store.ErrConflict) {
		if route == "revert" {
			data["Error"] = "다른 변경이 저장되었습니다. 최신 판과의 차이를 다시 확인해 주세요."
			a.confirmRevert(w, r, doc, data, 409)
			return
		}
		data["Error"] = "편집 중 다른 변경이 저장되었습니다. 작성한 내용을 복사하고 최신 판과 비교해 주세요."
		a.page(w, r, 409, route, data)
		return
	}
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	http.Redirect(w, r, "/w/"+url.PathEscape(doc.Title), http.StatusSeeOther)
}

func (a *app) storeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrConflict):
		a.fail(w, r, 409, "다른 변경이 저장되었습니다. 최신 판과 대상 문서를 확인해 주세요.")
	case errors.Is(err, store.ErrNotFound):
		a.fail(w, r, 404, "문서 또는 해당 판을 찾을 수 없습니다.")
	case errors.Is(err, store.ErrForbidden):
		a.fail(w, r, 403, "접근 권한이 없습니다.")
	default:
		a.fail(w, r, 503, "저장소에 연결할 수 없습니다.")
	}
}

func (a *app) renderDoc(r *http.Request, doc store.Revision) markup.Result {
	ctx, title := r.Context(), doc.Title
	// A document and its included templates share one ACL-filtered snapshot per render.
	counts := sync.OnceValue(func() map[string]int {
		rows, err := a.db.Search(ctx, "", int(^uint(0)>>1))
		if err != nil {
			return nil
		}
		result := map[string]int{}
		for _, row := range a.visible(r, rows) {
			ns, _ := store.SplitTitle(row.Title)
			result[ns]++
			result[""]++
		}
		return result
	})
	return markup.Render(doc.Text, markup.Options{
		PageCount: func(namespace string) (int, bool) {
			totals := counts()
			if ns, _ := store.SplitTitle(namespace + ":"); ns != namespace {
				namespace = ""
			}
			return totals[namespace], totals != nil
		},
		Title: title,
		Lookup: func(name string) (string, bool) {
			if !validTitle(name) || !a.auth.Allowed(r, name, "read") {
				return "", false
			}
			d, e := a.db.Get(ctx, name, 0)
			if e != nil || d.Deleted {
				return "", false
			}
			return d.Text, true
		},
		FileURL: func(name string) string {
			if !validTitle(name) || !a.auth.Allowed(r, name, "read") {
				return ""
			}
			u, e := a.db.FileURL(ctx, name, a.FileBase)
			if e != nil {
				return ""
			}
			return u
		},
	})
}
