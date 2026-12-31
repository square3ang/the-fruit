package web

import (
	"cmp"
	"math"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"koballwiki/internal/markup"
	"koballwiki/internal/store"
)

var specialNames = map[string]string{"NeededPages": "작성이 필요한 문서", "OrphanedPages": "고립된 문서", "OrphanedCategories": "고립된 분류", "UncategorizedPages": "분류가 없는 문서", "OldPages": "오래된 문서", "ShortestPages": "짧은 문서", "LongestPages": "긴 문서"}

var wikiRef = regexp.MustCompile(`(?i)\[\[((?:\\.|[^\\\[\]\n|])+)(?:\|[^\]\n]*)?\]\]|\[include\(([^,\)\n]+)[,\)]`)

func categories(d store.Revision) []string {
	if !strings.Contains(d.Text, "분류:") && !strings.Contains(strings.ToLower(d.Text), "category:") {
		return nil
	}
	return markup.Render(d.Text, markup.Options{Title: d.Title}).Categories
}

func (a *app) categoryMembers(r *http.Request, title string, data map[string]any) error {
	rows, err := a.db.Search(r.Context(), "", math.MaxInt)
	if err != nil {
		return err
	}
	var children, pages []string
	for _, d := range a.visible(r, rows) {
		if d.Title == title || !slices.Contains(categories(d), title) {
			continue
		}
		if strings.HasPrefix(d.Title, "분류:") {
			children = append(children, d.Title)
		} else {
			pages = append(pages, d.Title)
		}
	}
	slices.Sort(children)
	slices.Sort(pages)
	data["Category"], data["Children"], data["Members"] = true, children, pages
	return nil
}

func (a *app) special(w http.ResponseWriter, r *http.Request) {
	route := strings.TrimPrefix(r.URL.Path, "/")
	target := r.PathValue("title")
	name := specialNames[route]
	if target != "" {
		route = "backlink"
		name = "역링크"
	}
	q := r.URL.Query()
	namespaces := store.Namespaces()
	ns, flag := q.Get("namespace"), q.Get("flag")
	filterNS := route == "RandomPage" || route == "NeededPages" || route == "OrphanedPages" || route == "UncategorizedPages" || target != ""
	if filterNS && target == "" && !q.Has("namespace") {
		ns = "문서"
	}
	if ns != "" && !slices.Contains(namespaces, ns) || !slices.Contains([]string{"", "0", "1", "2", "4", "8"}, flag) {
		a.fail(w, r, 400, "목록 조건을 확인해 주세요.")
		return
	}
	matchNamespace := func(title string) bool {
		namespace, _ := store.SplitTitle(title)
		return ns == "" || namespace == ns
	}
	data := map[string]any{"Title": name, "Target": target, "Namespace": ns, "Flag": flag}
	if filterNS {
		data["Namespaces"] = namespaces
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
	var rows []store.Revision
	var err error
	if route == "RandomPage" {
		rows, err = a.db.LatestMetadata(r.Context())
	} else {
		rows, err = a.db.Search(r.Context(), "", math.MaxInt)
	}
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
	if route == "RandomPage" {
		rows = slices.DeleteFunc(rows, func(d store.Revision) bool { return !matchNamespace(d.Title) })
		rand.Shuffle(len(rows), func(i, j int) { rows[i], rows[j] = rows[j], rows[i] })
		for _, d := range rows[:min(50, len(rows))] {
			entries = append(entries, entry{Title: d.Title})
		}
		data["Title"], data["Entries"], data["RandomList"] = "무작위 문서 목록", entries, true
		a.render(w, r, "special", data)
		return
	}
	existing, linked, categorized := map[string]bool{}, map[string]int{}, map[string]bool{}
	edges := map[string][]string{}
	for _, d := range rows {
		existing[d.Title] = true
		switch route {
		case "UncategorizedPages", "OrphanedCategories":
			for _, ref := range categories(d) {
				if ref != d.Title && validTitle(ref) && a.auth.Allowed(r, ref, "read") {
					categorized[d.Title] = true
					linked[ref]++
					if route == "OrphanedCategories" && strings.HasPrefix(d.Title, "분류:") {
						edges[ref] = append(edges[ref], d.Title)
					}
				}
			}
			continue
		case "OldPages":
			if markup.Redirect(d.Text) != "" {
				continue
			}
			entries = append(entries, entry{Title: d.Title, Detail: d.Time.In(kst).Format("2006-01-02 15:04:05")})
			continue
		case "ShortestPages", "LongestPages":
			if namespace, _ := store.SplitTitle(d.Title); namespace != "문서" || markup.Redirect(d.Text) != "" {
				continue
			}
			n := utf8.RuneCountInString(d.Text)
			entries = append(entries, entry{d.Title, strconv.Itoa(n) + "자", n})
			continue
		}
		seen := map[string]bool{}
		add := func(ref, kind string) {
			if target != "" && (flag != "" && flag != "0" && flag != kind || !matchNamespace(d.Title)) {
				return
			}
			ref, _ = markup.LinkTarget(ref, d.Title)
			if ref == d.Title || seen[ref] || strings.Contains(ref, "://") || !validTitle(ref) || !a.auth.Allowed(r, ref, "read") {
				return
			}
			seen[ref] = true
			linked[ref]++
			if route == "OrphanedPages" {
				edges[d.Title] = append(edges[d.Title], ref)
			}
			if ref == target {
				entries = append(entries, entry{Title: d.Title})
			}
		}
		if dest := markup.Redirect(d.Text); dest != "" {
			add(dest, "8")
			continue
		}
		for _, m := range wikiRef.FindAllStringSubmatch(d.Text, -1) {
			kind := "1"
			if m[2] != "" {
				kind = "4"
			} else if strings.HasPrefix(m[1], "파일:") || strings.HasPrefix(strings.ToLower(m[1]), "file:") {
				kind = "2"
			}
			add(m[1]+m[2], kind)
		}
	}
	switch route {
	case "NeededPages":
		for ref, n := range linked {
			if !existing[ref] && matchNamespace(ref) {
				entries = append(entries, entry{ref, strconv.Itoa(n) + "개 문서에서 연결", n})
			}
		}
	case "OrphanedPages", "OrphanedCategories", "UncategorizedPages":
		root := a.Home
		if route == "OrphanedCategories" {
			root = "분류:분류"
		}
		reached := map[string]bool{root: true}
		queue := []string{root}
		for len(queue) > 0 {
			current := queue[0]
			queue = queue[1:]
			for _, next := range edges[current] {
				if !reached[next] {
					reached[next] = true
					queue = append(queue, next)
				}
			}
		}
		for title := range existing {
			category := strings.HasPrefix(title, "분류:")
			if filterNS && !matchNamespace(title) {
				continue
			}
			if route == "UncategorizedPages" {
				if categorized[title] {
					continue
				}
			} else if route == "OrphanedCategories" && !category || reached[title] {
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
		slices.SortFunc(entries, func(x, y entry) int {
			if x.Detail != y.Detail {
				return strings.Compare(x.Detail, y.Detail)
			}
			return strings.Compare(x.Title, y.Title)
		})
	}
	entries = entries[min(offset, len(entries)):]
	data["Entries"] = entries[:min(len(entries), 100)]
	pager(r, data, offset, 100, len(entries) > 100)
	a.render(w, r, "special", data)
}
