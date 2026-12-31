package web

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"koballwiki/internal/store"
)

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func publicDoc(d store.Revision, includeText bool) map[string]any {
	row := map[string]any{"title": d.Title, "rev": d.Rev, "time": d.Time, "author": d.Author, "summary": d.Summary}
	if d.Action != "" {
		row["action"] = d.Action
	}
	if includeText {
		row["text"] = d.Text
	}
	return row
}

var namespaces = []string{"문서", "코볼위키", "틀", "분류", "파일", "템플릿", "사용자", "휴지통", "아이피사용자"}

func changeType(d store.Revision) string {
	switch {
	case d.Deleted:
		return "delete"
	case d.Action == "move" || d.Action == "revert":
		return d.Action
	case d.Rev == 1:
		return "create"
	default:
		return "edit"
	}
}

func (a *app) visible(r *http.Request, rows []store.Revision) []store.Revision {
	out := make([]store.Revision, 0, len(rows))
	for _, row := range rows {
		if !row.Deleted && validTitle(row.Title) && a.auth.Allowed(r, row.Title, "read") {
			out = append(out, row)
		}
	}
	return out
}

func pager(r *http.Request, data map[string]any, offset, size int, more bool) {
	q := r.URL.Query()
	if offset > 0 {
		q.Set("offset", strconv.Itoa(max(0, offset-size)))
		data["PrevURL"] = "?" + q.Encode()
	}
	if more {
		q.Set("offset", strconv.Itoa(offset+size))
		data["NextURL"] = "?" + q.Encode()
	}
}

func (a *app) list(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	path := r.URL.Path
	if path == "/opensearch.xml" {
		w.Header().Set("Content-Type", "application/opensearchdescription+xml; charset=utf-8")
		origin := strings.TrimRight(a.Origin, "/")
		fmt.Fprintf(w, `<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/">
<ShortName>%s</ShortName><Description>%s 검색</Description>
<Url type="text/html" template="%s/search?q={searchTerms}"/>
<Url type="application/x-suggestions+json" template="%s/api/suggest?q={searchTerms}"/>
</OpenSearchDescription>`, html.EscapeString(a.Site), html.EscapeString(a.Site), html.EscapeString(origin), html.EscapeString(origin))
		return
	}
	if path == "/RandomPage" {
		a.special(w, r)
		return
	}
	if path == "/random" {
		rows, err := a.db.LatestMetadata(ctx)
		if err != nil {
			a.storeError(w, r, err)
			return
		}
		rows = a.visible(r, rows)
		if len(rows) == 0 {
			a.fail(w, r, 404, "문서를 찾을 수 없습니다.")
			return
		}
		http.Redirect(w, r, "/w/"+url.PathEscape(rows[rand.IntN(len(rows))].Title), http.StatusFound)
		return
	}
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if query == "" {
		query = strings.TrimSpace(r.PathValue("query"))
	}
	if !utf8.ValidString(query) || len(query) > 1024 {
		a.fail(w, r, 400, "검색어를 확인해 주세요.")
		return
	}
	if path == "/go" && validTitle(query) && a.auth.Allowed(r, query, "read") {
		if doc, e := a.db.Get(ctx, query, 0); e == nil && !doc.Deleted {
			http.Redirect(w, r, "/w/"+url.PathEscape(query), http.StatusFound)
			return
		}
	}
	offset := 0
	if q.Has("offset") {
		n, err := strconv.Atoi(q.Get("offset"))
		if err != nil || n < 0 {
			a.fail(w, r, 400, "목록 위치를 확인해 주세요.")
			return
		}
		offset = n
	}
	var rows []store.Revision
	var err error
	page, title := "search", "검색"
	ns, kind, scope := q.Get("namespace"), q.Get("logtype"), q.Get("scope")
	if scope == "" {
		scope = q.Get("target")
	}
	switch scope {
	case "title_content":
		scope = ""
	case "content":
		scope = "text"
	}
	if kind == "" {
		kind = q.Get("kind")
	}
	switch kind {
	case "all":
		kind = ""
	case "new":
		kind = "create"
	}
	if path == "/api/suggest" {
		scope = "title"
	}
	if ns != "" && !slices.Contains(namespaces, ns) || !slices.Contains([]string{"", "create", "edit", "delete", "move", "revert"}, kind) || !slices.Contains([]string{"", "title", "text", "raw"}, scope) {
		a.fail(w, r, 400, "목록 조건을 확인해 주세요.")
		return
	}
	if path == "/RecentChanges" || path == "/api/recent" {
		page, title = "recent", "최근 변경"
		rows, err = a.db.Recent(ctx, 1000)
	} else if query != "" && scope == "title" {
		rows, err = a.db.LatestMetadata(ctx)
	} else if query != "" {
		rows, err = a.db.Search(ctx, query, math.MaxInt)
	}
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	matches := rows[:0]
	needle := strings.ToLower(query)
	for _, d := range rows {
		if !validTitle(d.Title) || !a.auth.Allowed(r, d.Title, "read") || d.Deleted && page != "recent" {
			continue
		}
		if namespace, _ := store.SplitTitle(d.Title); ns != "" && ns != namespace {
			continue
		}
		inTitle := strings.Contains(strings.ToLower(d.Title), needle)
		if page == "recent" {
			d.Action = changeType(d)
			if !inTitle || kind != "" && kind != d.Action {
				continue
			}
		} else if scope == "title" && !inTitle || (scope == "text" || scope == "raw") && !strings.Contains(strings.ToLower(d.Text), needle) {
			continue
		}
		matches = append(matches, d)
	}
	if scope == "title" && page == "search" {
		slices.SortFunc(matches, func(a, b store.Revision) int {
			x, y := strings.ToLower(a.Title), strings.ToLower(b.Title)
			if strings.HasPrefix(x, needle) != strings.HasPrefix(y, needle) {
				if strings.HasPrefix(x, needle) {
					return -1
				}
				return 1
			}
			if x == y {
				return strings.Compare(a.Title, b.Title)
			}
			return strings.Compare(x, y)
		})
	}
	matches = matches[min(offset, len(matches)):]
	rows = matches[:min(50, len(matches))]
	switch path {
	case "/api/suggest":
		rows = rows[:min(10, len(rows))]
		names := make([]string, len(rows))
		for i, row := range rows {
			names[i] = row.Title
		}
		writeJSON(w, 200, []any{query, names})
	case "/api/recent", "/api/search":
		list := make([]map[string]any, len(rows))
		for i, row := range rows {
			list[i] = publicDoc(row, false)
		}
		writeJSON(w, 200, list)
	default:
		data := map[string]any{"Title": title, "Query": query, "Rows": rows, "Namespace": ns, "Namespaces": namespaces, "Kind": kind, "Scope": scope, "CanGo": validTitle(query) && a.auth.Allowed(r, query, "read")}
		pager(r, data, offset, 50, len(matches) > 50)
		a.render(w, r, page, data)
	}
}
