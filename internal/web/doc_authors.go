package web

import (
	"errors"
	"net/http"
	"strings"

	"koballwiki/internal/store"
)

func (a *app) contributions(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("author")
	if !validTitle(name) || name == "익명" {
		a.fail(w, r, 400, "사용자 이름을 확인해 주세요.")
		return
	}
	rows, err := a.db.Recent(r.Context(), 500)
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	matches := rows[:0]
	for _, row := range rows {
		if row.Author == name {
			matches = append(matches, row)
		}
	}
	a.render(w, r, "contributions", map[string]any{"Title": name, "Rows": a.visible(r, matches)})
}

type sourceLine struct {
	Text, Author string
	Number, Rev  int
}

// Trace unchanged prefixes and suffixes only. Never infer across hidden or missing revisions.
func (a *app) blame(w http.ResponseWriter, r *http.Request, doc store.Revision, data map[string]any) {
	if strings.Count(doc.Text, "\n") >= 10000 || len(doc.Text) > 2<<20 {
		a.fail(w, r, 413, "줄별 기여자는 1만 줄, 2 MiB 이하 문서에서만 확인할 수 있습니다.")
		return
	}
	lines := strings.Split(doc.Text, "\n")
	out := make([]sourceLine, len(lines))
	positions := make([]int, len(lines))
	for i, text := range lines {
		out[i] = sourceLine{Text: text, Number: i + 1}
		positions[i] = i
	}
	for range 30 {
		var prev store.Revision
		var earlier []string
		if doc.Rev > 1 {
			var err error
			prev, err = a.db.Get(r.Context(), doc.Title, doc.Rev-1)
			if errors.Is(err, store.ErrForbidden) || errors.Is(err, store.ErrNotFound) {
				break
			}
			if err != nil {
				a.storeError(w, r, err)
				return
			}
			if strings.Count(prev.Text, "\n") >= 10000 || len(prev.Text) > 2<<20 {
				break
			}
			if !prev.Deleted {
				earlier = strings.Split(prev.Text, "\n")
			}
		}
		n := min(len(lines), len(earlier))
		start, end := 0, 0
		for start < n && lines[start] == earlier[start] {
			start++
		}
		for start+end < n && lines[len(lines)-end-1] == earlier[len(earlier)-end-1] {
			end++
		}
		pending := false
		for i, pos := range positions {
			if out[i].Rev != 0 {
				continue
			}
			if pos >= start && pos < len(lines)-end {
				out[i].Rev, out[i].Author = doc.Rev, doc.Author
				continue
			}
			pending = true
			if pos >= start {
				positions[i] += len(earlier) - len(lines)
			}
		}
		if !pending {
			break
		}
		lines, doc = earlier, prev
	}
	data["Lines"] = out
	a.render(w, r, "authors", data)
}
