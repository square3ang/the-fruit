package web

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"koballwiki/internal/admin"
	"koballwiki/internal/store"
)

func (a *app) registerRequests(mux *http.ServeMux) {
	for _, method := range []string{"GET ", "POST "} {
		mux.HandleFunc(method+"/new_edit_request/{title...}", a.newRequest)
		mux.HandleFunc(method+"/edit_request/{id}/edit", a.newRequest)
		mux.HandleFunc(method+"/edit_request/{id}", a.editRequest)
	}
	mux.HandleFunc("GET /edit_requests", a.editRequests)
	mux.HandleFunc("GET /contribution/{uuid}/edit_request", a.editRequests)
	mux.HandleFunc("GET /contribution/author/{author}/edit_request", a.editRequests)
}

func (a *app) newRequest(w http.ResponseWriter, r *http.Request) {
	title := r.PathValue("title")
	user := a.auth.User(r)
	var q store.EditRequest
	if id := r.PathValue("id"); id != "" {
		var err error
		q, err = a.db.Request(r.Context(), id)
		if err != nil {
			a.storeError(w, r, err)
			return
		}
		if user.ID == "" || user.ID != q.AuthorID || q.Status != "open" {
			a.storeError(w, r, store.ErrForbidden)
			return
		}
		title = q.Title
	}
	if !validTitle(title) {
		a.fail(w, r, 400, "문서 이름을 확인해 주세요.")
		return
	}
	if !a.auth.Allowed(r, title, "read") {
		a.storeError(w, r, store.ErrForbidden)
		return
	}
	data := map[string]any{"Title": title}
	if user.ID == "" || a.ReadOnly || !a.auth.Allowed(r, title, "edit_request") {
		if r.Method == "POST" {
			a.storeError(w, r, store.ErrForbidden)
			return
		}
		a.render(w, r, "newRequest", data)
		return
	}
	if r.Method == "POST" && !a.auth.ValidCSRF(r) {
		a.storeError(w, r, store.ErrForbidden)
		return
	}
	doc, err := a.db.Get(r.Context(), title, 0)
	if errors.Is(err, store.ErrNotFound) {
		doc = store.Revision{Title: title}
	} else if err != nil {
		a.storeError(w, r, err)
		return
	}
	if doc.Deleted {
		doc.Text = ""
	}
	data["CanRequest"], data["Text"], data["Base"] = true, doc.Text, doc.Rev
	if q.ID != "" {
		if doc.Rev != q.Base {
			a.storeError(w, r, store.ErrConflict)
			return
		}
		data["Editing"], data["Text"], data["Summary"] = q.ID, q.Text, q.Summary
		data["Version"] = q.Version
	}
	if r.Method != "POST" {
		a.render(w, r, "newRequest", data)
		return
	}
	f := r.PostForm
	text := strings.ReplaceAll(f.Get("text"), "\r\n", "\n")
	summary := strings.TrimSpace(f.Get("summary"))
	if !f.Has("summary") {
		summary = strings.TrimSpace(f.Get("log"))
	}
	data["Agreed"] = f.Get("agree") == "on"
	data["Version"] = f.Get("version")
	base, err := strconv.Atoi(f.Get("base"))
	data["Text"], data["Summary"], data["Base"] = text, summary, base
	switch {
	case err != nil || base < 0 || !utf8.ValidString(text) || !utf8.ValidString(summary) || len(text) > 2<<20 || utf8.RuneCountInString(summary) > 500 || !f.Has("text"):
		data["Error"] = "기준 판을 확인하고 본문은 2 MiB, 요약은 500자 이내로 작성해 주세요."
	case doc.Rev != base || q.ID != "" && f.Get("version") != strconv.Itoa(q.Version):
		data["Error"] = "최신 판이 변경되었습니다. 초안을 복사한 뒤 최신 판에서 다시 작성해 주세요."
		a.page(w, r, 409, "newRequest", data)
		return
	case f.Get("action") == "preview":
		data["Diff"] = lineDiff(doc.Text, text)
		doc.Text = text
		data["Preview"] = a.renderDoc(r, doc).HTML
		a.render(w, r, "newRequest", data)
		return
	case f.Get("action") != "create" && f.Get("action") != "" || text == doc.Text:
		data["Error"] = "변경할 내용을 입력해 주세요."
	case f.Get("agree") != "on":
		data["Error"] = "요청을 등록하려면 기여 조건에 동의해 주세요."
	default:
		id, action := q.ID, "edit"
		delta := len(text) - len(doc.Text)
		if id != "" {
			err = a.db.ReviseRequest(r.Context(), q, user.ID, text, summary, delta)
		} else {
			action = "create"
			id, err = a.db.CreateRequest(r.Context(), store.Edit{Title: title, Text: text, Summary: summary, Base: base, Author: user.Name, AuthorID: user.ID}, delta)
		}
		if err != nil {
			a.storeError(w, r, err)
			return
		}
		a.auditRequest(r, title, id, action)
		http.Redirect(w, r, "/edit_request/"+id, http.StatusSeeOther)
		return
	}
	a.page(w, r, 400, "newRequest", data)
}

// The proposal and decision remain authoritative if the dashboard mirror fails.
func (a *app) auditRequest(r *http.Request, title, id, action string) {
	e := admin.Event{Kind: "edit_request", Action: action, Target: title, Actor: a.auth.User(r).Name, Reason: id, Time: time.Now().UTC()}
	if _, err := a.db.DB().Collection("koball_audit").InsertOne(r.Context(), e); err != nil {
		log.Printf("edit request %s: audit mirror failed: %v", id, err)
	}
}

// A proposal may contain the entire source of a subsequently hidden revision.
func (a *app) requestBase(r *http.Request, q *store.EditRequest) (string, error) {
	if !a.auth.Allowed(r, q.Title, "read") || q.Status == "processing" {
		return "", store.ErrForbidden
	}
	if q.Status == "accepted" {
		result, err := a.db.Get(r.Context(), q.Title, q.Base+1)
		if err != nil {
			return "", err
		}
		if result.SummaryHidden {
			q.Summary = ""
		}
	}
	if q.Base == 0 {
		return "", nil
	}
	doc, err := a.db.Get(r.Context(), q.Title, q.Base)
	return doc.Text, err
}

func (a *app) editRequest(w http.ResponseWriter, r *http.Request) {
	q, err := a.db.Request(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	before, err := a.requestBase(r, &q)
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	u := a.auth.User(r)
	own := u.ID != "" && u.ID == q.AuthorID
	review := !a.ReadOnly && !own && u.ID != "" && a.auth.Allowed(r, q.Title, "edit")
	withdraw := !a.ReadOnly && own && a.auth.Allowed(r, q.Title, "edit_request")
	if r.Method == "POST" {
		if !a.auth.ValidCSRF(r) {
			a.storeError(w, r, store.ErrForbidden)
			return
		}
		action := r.PostForm.Get("action")
		if !(review && (action == "accept" || action == "reject") || withdraw && action == "withdraw" || own && action == "read" && q.Unread) {
			a.storeError(w, r, store.ErrForbidden)
			return
		}
		if review && q.Version != 0 && r.PostForm.Get("version") != strconv.Itoa(q.Version) {
			a.fail(w, r, 409, "요청 내용이 변경되었습니다. 다시 검토해 주세요.")
			return
		}
		reason := strings.TrimSpace(r.PostForm.Get("reason"))
		if !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 500 || action == "reject" && reason == "" {
			a.fail(w, r, 400, "처리 사유를 500자 이내로 입력해 주세요.")
			return
		}
		if err := a.db.DecideRequest(r.Context(), q, action, u.Name, u.ID, reason); err != nil {
			a.storeError(w, r, err)
			return
		}
		if action != "read" {
			a.auditRequest(r, q.Title, q.ID, action)
		}
		http.Redirect(w, r, "/edit_request/"+q.ID, http.StatusSeeOther)
		return
	}
	head, err := a.db.Get(r.Context(), q.Title, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		a.storeError(w, r, err)
		return
	}
	a.render(w, r, "editRequest", map[string]any{
		"Title": q.Title, "Request": q, "CanReview": review, "CanWithdraw": withdraw,
		"Unread": own && q.Unread && !a.ReadOnly, "Stale": head.Rev != q.Base, "Result": q.Base + 1,
		"Diff": lineDiff(before, q.Text), "Preview": a.renderDoc(r, store.Revision{Title: q.Title, Text: q.Text}).HTML,
	})
}

func (a *app) requestUpdates(r *http.Request) bool {
	id := a.auth.User(r).ID
	if id == "" {
		return false
	}
	rows, err := a.db.Requests(r.Context(), "", "", id, "", "", true)
	if err == nil {
		for _, q := range rows {
			if _, err := a.requestBase(r, &q); err == nil {
				return true
			}
		}
	}
	return false
}

func (a *app) editRequests(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query()
	id := r.PathValue("uuid")
	if id == "" && p.Get("mine") == "1" {
		id = a.auth.User(r).ID
		if id == "" {
			a.storeError(w, r, store.ErrForbidden)
			return
		}
	}
	title, author := p.Get("title"), r.PathValue("author")
	if title != "" && (!validTitle(title) || !a.auth.Allowed(r, title, "read")) {
		a.storeError(w, r, store.ErrForbidden)
		return
	}
	status := p.Get("status")
	if logtype := p.Get("logtype"); logtype != "" {
		status = map[string]string{"open_editrequest": "open", "old_editrequest": "old", "accepted_editrequest": "accepted", "closed_editrequest": "declined"}[logtype]
		if status == "" {
			a.fail(w, r, 400, "편집 요청 유형을 확인해 주세요.")
			return
		}
	}
	rows, err := a.db.Requests(r.Context(), title, author, id, status, p.Get("before"), false)
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	data := map[string]any{"Title": "편집 요청", "Document": title, "Author": author, "Mine": id != "" && id == a.auth.User(r).ID, "Status": status,
		"Filters": []struct{ Key, Label string }{
			{"", "전체"}, {"open", "검토 대기"}, {"old", "검토 대기 (오래된 순)"}, {"accepted", "승인"},
			{"closed", "처리 완료"}, {"declined", "거절 또는 철회"}, {"rejected", "거절"}, {"withdrawn", "철회"},
		},
	}
	if len(rows) > 30 {
		rows = rows[:30]
		p.Set("before", rows[29].ID)
		data["Next"] = "?" + p.Encode()
	}
	visible := rows[:0]
	for _, q := range rows {
		if _, err := a.requestBase(r, &q); err == nil {
			visible = append(visible, q)
		} else if !errors.Is(err, store.ErrForbidden) && !errors.Is(err, store.ErrNotFound) {
			a.storeError(w, r, err)
			return
		}
	}
	data["Requests"] = visible
	a.render(w, r, "editRequests", data)
}
