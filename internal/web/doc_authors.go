package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"koballwiki/internal/store"
)

func (a *app) contributions(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("author")
	id := r.PathValue("uuid")
	if id != "" {
		var ok bool
		name, ok = a.auth.MemberName(r.Context(), id)
		if !ok {
			a.storeError(w, r, store.ErrNotFound)
			return
		}
	}
	if !validTitle(name) || name == "익명" {
		a.fail(w, r, 400, "사용자 이름을 확인해 주세요.")
		return
	}
	page := 1
	if q := r.URL.Query(); q.Has("page") {
		n, err := strconv.Atoi(q.Get("page"))
		if err != nil || n < 1 || n > 1000000 {
			a.fail(w, r, 400, "페이지 번호를 확인해 주세요.")
			return
		}
		page = n
	}
	var rows []store.RevisionInfo
	var err error
	if id != "" {
		rows, err = a.db.ContributionsByID(r.Context(), id)
	} else {
		rows, err = a.db.Contributions(r.Context(), name)
	}
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	const count = 50
	data := map[string]any{"Title": name}
	if page > 1 {
		data["Newer"] = page - 1
	}
	matches := rows[:0]
	skip := (page - 1) * count
	allowed := map[string]bool{}
	for _, row := range rows {
		if _, ok := allowed[row.Title]; !ok {
			allowed[row.Title] = validTitle(row.Title) && a.auth.Allowed(r, row.Title, "read")
		}
		if !allowed[row.Title] {
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		if len(matches) == count {
			data["Older"] = page + 1
			break
		}
		matches = append(matches, row)
	}
	data["Rows"] = matches
	a.render(w, r, "contributions", data)
}

type sourceLine struct {
	Text, Author string
	Number, Rev  int
}

// Never infer across hidden or missing revisions.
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
	budget := 4 << 20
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
		// Share the diff budget across all 30 revisions. Track unchanged
		// interior lines when an edit changed multiple separate paragraphs.
		interior := make(map[int]int)
		cells := (len(lines) - start - end + 1) * (len(earlier) - start - end + 1)
		if start+end < n && cells <= budget {
			budget -= cells
			for _, change := range lineDiff(prev.Text, doc.Text).Rows {
				if change.Kind == "same" {
					interior[change.After-1] = change.Before - 1
				}
			}
		}
		pending := false
		for i, pos := range positions {
			if out[i].Rev != 0 {
				continue
			}
			if pos >= start && pos < len(lines)-end {
				if old, ok := interior[pos]; ok {
					positions[i], pending = old, true
					continue
				}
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
