package web

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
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
	if includeText {
		row["text"] = d.Text
	}
	return row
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
	if path == "/random" || path == "/RandomPage" {
		for range 5 {
			row, err := a.db.Random(ctx)
			if err != nil {
				a.storeError(w, r, err)
				return
			}
			if !row.Deleted && validTitle(row.Title) && a.auth.Allowed(r, row.Title, "read") {
				http.Redirect(w, r, "/w/"+url.PathEscape(row.Title), http.StatusFound)
				return
			}
		}
		a.fail(w, r, 404, "문서를 찾을 수 없습니다.")
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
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
	var rows []store.Revision
	var err error
	page, title := "search", "검색"
	if path == "/RecentChanges" || path == "/api/recent" {
		page, title = "recent", "최근 변경"
		rows, err = a.db.Recent(ctx, 50)
	} else if query != "" {
		limit := 50
		if path == "/api/suggest" {
			limit = 10
		}
		rows, err = a.db.Search(ctx, query, limit)
	}
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	rows = a.visible(r, rows)
	switch path {
	case "/api/suggest":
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
		data := map[string]any{"Title": title, "Query": query, "Rows": rows}
		if page == "recent" {
			data["Recent"] = rows[:min(len(rows), 10)]
		}
		a.render(w, r, page, data)
	}
}
