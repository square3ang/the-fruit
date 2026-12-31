package web

import (
	"cmp"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"koballwiki/internal/markup"
)

var specialNames = map[string]string{"NeededPages": "작성이 필요한 문서", "OrphanedPages": "고립된 문서", "OrphanedCategories": "고립된 분류", "UncategorizedPages": "분류가 없는 문서", "OldPages": "오래된 문서", "ShortestPages": "짧은 문서", "LongestPages": "긴 문서"}

var wikiRef = regexp.MustCompile(`(?i)\[\[([^\[\]\n|]+)(?:\|[^\]\n]*)?\]\]|\[include\(([^,\)\n]+)[,\)]`)

func (a *app) special(w http.ResponseWriter, r *http.Request) {
	route := strings.TrimPrefix(r.URL.Path, "/")
	target := r.PathValue("title")
	name := specialNames[route]
	if target != "" {
		route = "backlink"
		name = "역링크"
	}
	offset := 0
	if q := r.URL.Query(); q.Has("offset") {
		n, e := strconv.Atoi(q.Get("offset"))
		if e != nil || n < 0 {
			a.fail(w, r, 400, "목록 위치를 확인해 주세요.")
			return
		}
		offset = n
	}
	rows, err := a.db.Search(r.Context(), "", int(^uint(0)>>1))
	if err != nil {
		a.storeError(w, r, err)
		return
	}
	rows = a.visible(r, rows)
	type entry struct {
		Title, Detail string
		size          int
	}
	var entries []entry
	existing, linked, categorized := map[string]bool{}, map[string]int{}, map[string]bool{}
	for _, d := range rows {
		existing[d.Title] = true
		switch route {
		case "OldPages":
			entries = append(entries, entry{Title: d.Title, Detail: d.Time.In(kst).Format("2006-01-02 15:04:05")})
			continue
		case "ShortestPages", "LongestPages":
			n := utf8.RuneCountInString(d.Text)
			entries = append(entries, entry{d.Title, strconv.Itoa(n) + "자", n})
			continue
		}
		seen := map[string]bool{}
		add := func(ref string) {
			ref, _, _ = strings.Cut(strings.TrimSpace(ref), "#")
			if strings.HasPrefix(ref, "분류:") {
				categorized[d.Title] = true
			}
			ref = strings.TrimPrefix(ref, ":")
			if ref == d.Title || seen[ref] || strings.Contains(ref, "://") || !validTitle(ref) || !a.auth.Allowed(r, ref, "read") {
				return
			}
			seen[ref] = true
			linked[ref]++
			if ref == target {
				entries = append(entries, entry{Title: d.Title})
			}
		}
		if dest := markup.Redirect(d.Text); dest != "" {
			add(dest)
			continue
		}
		for _, m := range wikiRef.FindAllStringSubmatch(d.Text, -1) {
			add(m[1] + m[2])
		}
	}
	switch route {
	case "NeededPages":
		for ref, n := range linked {
			if !existing[ref] {
				entries = append(entries, entry{ref, strconv.Itoa(n) + "개 문서에서 연결", n})
			}
		}
	case "OrphanedPages", "OrphanedCategories", "UncategorizedPages":
		for title := range existing {
			category := strings.HasPrefix(title, "분류:")
			if route == "UncategorizedPages" {
				if category || categorized[title] {
					continue
				}
			} else if (route == "OrphanedCategories") != category || linked[title] > 0 {
				continue
			}
			entries = append(entries, entry{Title: title})
		}
	}
	if route != "OldPages" {
		slices.SortFunc(entries, func(x, y entry) int {
			if x.size != y.size {
				if route == "ShortestPages" {
					return cmp.Compare(x.size, y.size)
				}
				return cmp.Compare(y.size, x.size)
			}
			return strings.Compare(x.Title, y.Title)
		})
	} else {
		slices.Reverse(entries)
	}
	entries = entries[min(offset, len(entries)):]
	data := map[string]any{"Title": name, "Target": target, "Entries": entries[:min(len(entries), 100)]}
	if len(entries) > 100 {
		data["Next"] = offset + 100
	}
	a.render(w, r, "special", data)
}
