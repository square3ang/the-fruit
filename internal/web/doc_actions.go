package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"koballwiki/internal/markup"
	"koballwiki/internal/store"
)

func (a *app) changeTitle(w http.ResponseWriter, r *http.Request, route string, doc store.Revision, data map[string]any) {
	move := route == "move"
	if move && (doc.FileKey != "" || strings.HasPrefix(doc.Title, "파일:")) {
		a.fail(w, r, 403, "파일은 이동할 수 없습니다.")
		return
	}
	if r.Method != "POST" {
		data["Move"] = move
		a.render(w, r, "changeTitle", data)
		return
	}
	base, err := strconv.Atoi(r.PostForm.Get("base"))
	if err != nil || base != doc.Rev {
		a.storeError(w, r, store.ErrConflict)
		return
	}
	if !move && r.PostForm.Get("confirm") != "1" {
		a.fail(w, r, 400, "문서 전체 삭제에 동의해 주세요.")
		return
	}
	reason := strings.TrimSpace(r.PostForm.Get("summary"))
	if reason == "" || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 300 {
		a.fail(w, r, 400, "사유를 300자 이내로 작성해 주세요.")
		return
	}
	u := a.auth.User(r)
	edit := store.Edit{Title: doc.Title, Base: base, Delete: !move, Summary: "삭제: " + reason, Author: u.Name, AuthorID: u.ID}
	dest := "/history/" + url.PathEscape(doc.Title)
	if move {
		edit.Action = "move"
		target := r.PostForm.Get("target")
		edit.Text = "#넘겨주기 " + target
		if page, _ := markup.LinkTarget(target, doc.Title); page != target || !validTitle(target) || target == doc.Title || strings.Contains(target, "#") || strings.HasPrefix(target, "파일:") || markup.Redirect(edit.Text) != target {
			a.fail(w, r, 400, "넘겨줄 수 있는 새 문서 이름을 입력해 주세요.")
			return
		}
		if !a.auth.Allowed(r, target, "read") || !a.auth.Allowed(r, target, "edit") || !a.auth.Allowed(r, target, "move") {
			a.fail(w, r, 403, "대상 문서로 이동할 권한이 없습니다.")
			return
		}
		// Standalone MongoDB: never redirect until the copy is durable. Both writes use revision checks.
		_, err = a.db.Save(r.Context(), store.Edit{Title: target, Action: "move", Text: doc.Text, Author: u.Name, AuthorID: u.ID, Summary: fmt.Sprintf("%s r%d에서 이동: %s", doc.Title, base, reason)})
		if err != nil {
			a.storeError(w, r, err)
			return
		}
		edit.Summary = target + "(으)로 이동: " + reason
		dest = "/w/" + url.PathEscape(target)
	}
	if _, err = a.db.Save(r.Context(), edit); err != nil {
		if move {
			a.fail(w, r, 409, "대상 문서에 복사했지만 원래 문서의 넘겨주기를 확인하지 못했습니다. 두 문서의 역사를 확인해 주세요.")
			return
		}
		a.storeError(w, r, err)
		return
	}
	http.Redirect(w, r, dest, 303)
}

func (a *app) history(w http.ResponseWriter, r *http.Request, title string, data map[string]any) {
	head, err := a.db.Get(r.Context(), title, 0)
	if err == store.ErrNotFound {
		a.render(w, r, "history", data)
		return
	}
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	const count = 50
	from := head.Rev
	if q := r.URL.Query(); q.Has("from") {
		n, e := strconv.Atoi(q.Get("from"))
		if e != nil || n < 1 {
			a.fail(w, r, 400, "시작 판 번호를 확인해 주세요.")
			return
		}
		from = min(n, head.Rev)
	}
	if from > count {
		data["Older"] = from - count
	}
	if from < head.Rev {
		data["Newer"] = from + min(count, head.Rev-from)
	}
	rows, err := a.db.HistoryRange(r.Context(), title, max(1, from-count), from)
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	type entry struct {
		store.RevisionInfo
		Delta string
	}
	var entries []entry
	for i, row := range rows {
		if row.Rev <= from-count {
			break
		}
		delta := ""
		if row.Rev == 1 {
			delta = fmt.Sprintf("%+d", row.Size)
		} else if i+1 < len(rows) && rows[i+1].Rev == row.Rev-1 {
			delta = fmt.Sprintf("%+d", row.Size-rows[i+1].Size)
		}
		entries = append(entries, entry{row, delta})
	}
	canEdit := data["CanEdit"].(bool)
	data["CanRevert"] = canEdit && a.auth.Allowed(r, title, "revert")
	data["CanHide"] = canEdit && !strings.HasPrefix(title, "파일:") && a.auth.CanHideRevision(r)
	data["Rows"], data["Head"], data["Recover"] = entries, head.Rev, head.Deleted
	if len(entries) > 0 {
		data["Selected"] = entries[0].Rev
		data["Previous"] = 0
		if len(entries) > 1 {
			data["Previous"] = entries[1].Rev
		}
	}
	a.render(w, r, "history", data)
}

func (a *app) diff(w http.ResponseWriter, r *http.Request, d store.Revision, data map[string]any) {
	old := d.Rev - 1
	if q := r.URL.Query(); q.Has("oldrev") {
		n, err := strconv.Atoi(q.Get("oldrev"))
		if err != nil || n < 0 {
			a.fail(w, r, 400, "비교할 판 번호를 확인해 주세요.")
			return
		}
		old = n
	}
	var prev store.Revision
	if q := r.URL.Query(); q.Has("olduuid") {
		if q.Has("oldrev") {
			a.fail(w, r, 400, "비교할 판 번호와 UUID 중 하나만 지정해 주세요.")
			return
		}
		var err error
		prev, err = a.db.GetUUID(r.Context(), d.Title, q.Get("olduuid"))
		if err != nil {
			a.storeError(w, r, err)
			return
		}
	} else if old > 0 {
		var err error
		prev, err = a.db.Get(r.Context(), d.Title, old)
		if err != nil {
			a.storeError(w, r, err)
			return
		}
	}
	head, err := a.db.Get(r.Context(), d.Title, 0)
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	data["Doc"], data["Old"], data["Diff"] = d, prev, lineDiff(prev.Text, d.Text)
	data["FileChanged"] = prev.FileKey != d.FileKey
	data["Head"] = head.Rev
	data["CanRevert"] = data["CanEdit"].(bool) && a.auth.Allowed(r, d.Title, "revert")
	if d.Rev < head.Rev {
		data["Next"] = d.Rev + 1
	}
	a.render(w, r, "diff", data)
}
