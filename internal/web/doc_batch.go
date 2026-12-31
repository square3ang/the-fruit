package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"koballwiki/internal/admin"
	"koballwiki/internal/store"
)

type rollback struct {
	Title, Author, Status string
	Base, Previous        int
	text                  string
}

func (a *app) batchRevert(w http.ResponseWriter, r *http.Request) {
	if a.ReadOnly || !a.auth.CanBatchRevert(r) {
		a.fail(w, r, 403, "일괄 되돌리기 권한이 필요합니다.")
		return
	}
	a.reviewBatch(w, r)
}

func (a *app) reviewBatch(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"Title": "일괄 되돌리기"}
	if r.Method != "POST" {
		a.render(w, r, "batchRevert", data)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if !a.auth.ValidCSRF(r) {
		a.fail(w, r, 403, "다시 로그인해 주세요.")
		return
	}
	form := r.PostForm
	reason := strings.TrimSpace(form.Get("reason"))
	raw := strings.ReplaceAll(strings.TrimSpace(form.Get("titles")), "\r\n", "\n")
	action := form.Get("action")
	titles := strings.Split(raw, "\n")
	if len(titles) > 10 || !utf8.ValidString(reason) || reason == "" || utf8.RuneCountInString(reason) > 300 || (action != "review" && action != "confirm") || (action == "confirm" && len(form["base"]) != len(titles)) {
		a.fail(w, r, 400, "문서 1~10개와 300자 이내의 사유를 확인해 주세요.")
		return
	}
	data["Reason"], data["Titles"] = reason, raw
	seen := map[string]bool{}
	var plan []rollback
	for i, title := range titles {
		if seen[title] || !validTitle(title) || strings.HasPrefix(title, "파일:") {
			a.fail(w, r, 400, "파일, 빈 줄, 중복 문서는 제외해 주세요.")
			return
		}
		seen[title] = true
		if !a.auth.Allowed(r, title, "read") || !a.auth.Allowed(r, title, "edit") || !a.auth.Allowed(r, title, "revert") {
			a.fail(w, r, 403, "되돌릴 권한이 없는 문서가 있습니다.")
			return
		}
		head, err := a.db.Get(r.Context(), title, 0)
		if err != nil {
			a.storeError(w, r, err)
			return
		}
		if action == "confirm" && strconv.Itoa(head.Rev) != form["base"][i] {
			a.storeError(w, r, store.ErrConflict)
			return
		}
		if head.Deleted || head.FileKey != "" || head.Rev < 2 {
			a.fail(w, r, 400, "최근 두 판이 모두 존재하는 일반 문서만 선택해 주세요.")
			return
		}
		prev, err := a.db.Get(r.Context(), title, head.Rev-1)
		if err != nil {
			a.storeError(w, r, err)
			return
		}
		if prev.Deleted || prev.FileKey != "" || len(prev.Text) > 2<<20 {
			a.fail(w, r, 400, "이전 판을 개별 확인해 주세요.")
			return
		}
		plan = append(plan, rollback{Title: title, Author: head.Author, Base: head.Rev, Previous: prev.Rev, text: prev.Text})
	}
	if action == "review" {
		data["Plan"] = plan
		a.render(w, r, "batchRevert", data)
		return
	}
	u := a.auth.User(r)
	for i, p := range plan {
		_, err := a.db.Save(r.Context(), store.Edit{Title: p.Title, Base: p.Base, Text: p.text, Summary: fmt.Sprintf("일괄 되돌리기 r%d: %s", p.Previous, reason), Author: u.Name, AuthorID: u.ID, Action: "revert"})
		if err != nil {
			plan[i].Status = "저장 여부를 역사에서 확인하세요."
		} else {
			plan[i].Status = "되돌림"
			if db := a.db.DB(); db != nil {
				e := admin.Event{Kind: "batch_revert", Action: "batch_revert", Target: p.Title, Actor: u.Name, Reason: reason, Number: p.Previous, Time: time.Now().UTC()}
				if _, err := db.Collection("koball_audit").InsertOne(r.Context(), e); err != nil {
					plan[i].Status = "되돌림 · 관리 기록 반영 여부를 확인하세요."
				}
			}
		}
	}
	data["Results"] = plan
	a.render(w, r, "batchRevert", data)
}
