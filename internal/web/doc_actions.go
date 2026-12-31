package web

import (
	"errors"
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
	reason := strings.TrimSpace(r.PostForm.Get("summary"))
	if reason == "" || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 300 {
		a.fail(w, r, 400, "사유를 300자 이내로 작성해 주세요.")
		return
	}
	u := a.auth.User(r)
	edit := store.Edit{Title: doc.Title, Base: base, Delete: !move, Summary: "삭제: " + reason, Author: u.Name, AuthorID: u.ID}
	dest := "/history/" + url.PathEscape(doc.Title)
	if move {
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
		_, err = a.db.Save(r.Context(), store.Edit{Title: target, Text: doc.Text, Author: u.Name, AuthorID: u.ID, Summary: fmt.Sprintf("%s r%d에서 이동: %s", doc.Title, base, reason)})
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
	var rows []store.Revision
	var err error
	if q := r.URL.Query(); q.Has("from") {
		from, e := strconv.Atoi(q.Get("from"))
		if e != nil || from < 1 {
			a.fail(w, r, 400, "시작 판 번호를 확인해 주세요.")
			return
		}
		// Bound the number of individual reads even when some revisions are hidden.
		for i := from; i > 0 && from-i < 100; i-- {
			d, e := a.db.Get(r.Context(), title, i)
			if errors.Is(e, store.ErrForbidden) || errors.Is(e, store.ErrNotFound) {
				continue
			}
			if e != nil {
				a.storeError(w, r, e)
				return
			}
			d.Text = ""
			rows = append(rows, d)
		}
		if from > 100 && len(rows) > 0 {
			data["Older"] = from - 100
		}
	} else {
		rows, err = a.db.History(r.Context(), title, 101)
		if err != nil {
			a.storeError(w, r, err)
			return
		}
		if len(rows) > 100 {
			data["Older"] = rows[100].Rev
			rows = rows[:100]
		}
	}
	data["Rows"] = rows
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
	if old > 0 {
		var err error
		prev, err = a.db.Get(r.Context(), d.Title, old)
		if err != nil {
			a.storeError(w, r, err)
			return
		}
	}
	data["Doc"], data["Old"], data["Diff"] = d, old, lineDiff(prev.Text, d.Text)
	a.render(w, r, "diff", data)
}

// A single changed range avoids quadratic work for large, unrelated revisions.
func lineDiff(before, after string) string {
	if before == after {
		return "본문 변경 없음"
	}
	start := 1
	for len(before) > 0 && len(after) > 0 {
		x, xs, xok := strings.Cut(before, "\n")
		y, ys, yok := strings.Cut(after, "\n")
		if x != y || !xok || !yok {
			break
		}
		start++
		before, after = xs, ys
	}
	for {
		i, j := strings.LastIndexByte(before, '\n'), strings.LastIndexByte(after, '\n')
		if i < 0 || j < 0 || before[i:] != after[j:] {
			break
		}
		before, after = before[:i], after[:j]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d번째 줄부터\n", start)
	for _, part := range []struct{ prefix, text string }{{"- ", before}, {"+ ", after}} {
		if part.text != "" {
			for line := range strings.SplitSeq(part.text, "\n") {
				b.WriteString(part.prefix)
				b.WriteString(line)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}
