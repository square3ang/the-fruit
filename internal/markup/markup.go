// Package markup renders a safe subset of NamuMark into HTML body fragments.
package markup

import (
	"html"
	"html/template"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Callbacks receive full document titles and must enforce the viewer's read ACL.
// Return false or an empty URL for missing or restricted documents.
type Options struct {
	Title     string
	Lookup    func(title string) (string, bool)
	FileURL   func(title string) string
	PageCount func(namespace string) (int, bool)
}

type Result struct {
	HTML       template.HTML
	Redirect   string
	Categories []string
}

type renderer struct {
	tocHidden bool
	counts    map[string]string
	Options
	Result
	active, anchors            map[string]bool
	categories                 map[string]bool // true when the category is marked #blur
	includes, files, remaining int
	toc                        strings.Builder
	tocRequested               bool
	afterLink                  *strings.Builder
	inNote                     int
	params                     map[string]string
	sections                   []int
	notes                      []string
	named                      map[string]int
	printed                    int
}

func esc(s string) string { return html.EscapeString(strings.ReplaceAll(s, "\x00", "�")) }

// Redirect returns a wiki title, never a URL for direct use in a Location header.
func Redirect(source string) string {
	line, _, _ := strings.Cut(strings.TrimPrefix(source, "\ufeff"), "\n")
	key, target, _ := strings.Cut(line, " ")
	if key != "#넘겨주기" && !strings.EqualFold(key, "#redirect") {
		return ""
	}
	target = strings.TrimSpace(target)
	if strings.HasPrefix(target, "[[") && strings.HasSuffix(target, "]]") {
		target = strings.TrimSpace(target[2 : len(target)-2])
	}
	if strings.ContainsAny(target, "\r\x00\\") || strings.HasPrefix(target, "/") || strings.Contains(target, "://") {
		return ""
	}
	return target
}

func Render(source string, opts Options) Result {
	r := renderer{Options: opts, active: map[string]bool{opts.Title: true}, categories: map[string]bool{}, named: map[string]int{}, remaining: 2 << 20}
	r.counts = map[string]string{}
	r.anchors = map[string]bool{"toc": true}
	r.Redirect = Redirect(source)
	if r.Redirect != "" {
		r.HTML = template.HTML(`→ ` + internal(r.Redirect, esc(r.Redirect)))
		return r.Result
	}
	body := r.blocks(strings.TrimPrefix(source, "\ufeff"), 0)
	body += r.footnotes()
	// NUL cannot occur in escaped input. Emit the completed contents only once.
	if r.tocRequested {
		contents := "<ol>" + r.toc.String() + "</ol>"
		if r.tocHidden {
			contents = "<details><summary>목차</summary>" + contents + "</details>"
		} else {
			contents = "<strong>목차</strong>" + contents
		}
		body = strings.Replace(body, "\x00", `<nav class="wiki-toc" id="wiki-toc" aria-label="목차">`+contents+`</nav>`, 1)
	}
	if len(r.Categories) > 0 {
		var links []string
		for _, title := range r.Categories {
			_, label, _ := strings.Cut(title, ":")
			link := pageLink(title, "", esc(label))
			if r.categories[title] {
				link = "<details><summary>숨긴 분류 보기</summary>" + link + "</details>"
			}
			links = append(links, link)
		}
		body += `<nav class="wiki-categories" aria-label="분류">분류: ` + strings.Join(links, " · ") + `</nav>`
	}
	r.HTML = template.HTML(body)
	return r.Result
}

// LinkTarget resolves a raw internal link title without its display label.
// Only the last unescaped # starts a fragment.
func LinkTarget(rawTitle, currentTitle string) (page, fragment string) {
	page = strings.TrimSpace(rawTitle)
	pos := -1
	for i := 0; i < len(page); i++ {
		switch page[i] {
		case '\\':
			i++
		case '#':
			pos = i
		}
	}
	if pos >= 0 {
		page, fragment = page[:pos], unescapeTitle.Replace(page[pos+1:])
	}
	page = unescapeTitle.Replace(strings.TrimPrefix(page, ":"))
	switch {
	case strings.HasPrefix(page, "문서:"):
		page = defaultTitle(page)
	case strings.HasPrefix(page, "/"):
		page = currentTitle + page
	case strings.HasPrefix(page, "../"):
		parent := currentTitle
		if i := strings.LastIndexByte(parent, '/'); i >= 0 {
			parent = parent[:i]
		}
		page = strings.TrimSuffix(parent+"/"+page[3:], "/")
	}
	return page, fragment
}

// Do not reinterpret an explicit main-namespace title as a protected namespace.
func defaultTitle(title string) string {
	if v, ok := strings.CutPrefix(title, "문서:"); ok && !strings.Contains(v, ":") {
		return v
	}
	return title
}

var unescapeTitle = strings.NewReplacer(`\#`, "#", `\|`, "|", `\[`, "[", `\]`, "]", `\\`, `\`)

func internal(title, label string) string {
	page, fragment := LinkTarget(title, "")
	return pageLink(page, fragment, label)
}

func pageLink(page, fragment, label string) string {
	href := "/w/" + url.PathEscape(page)
	if fragment != "" {
		if page == "" {
			href = ""
		}
		if !strings.HasPrefix(fragment, "s-") && !strings.HasPrefix(fragment, "fn-") {
			fragment = "wiki-" + fragment
		}
		href += "#" + url.PathEscape(fragment)
	}
	return `<a class="wiki-link" href="` + esc(href) + `"` + imageTheme(label) + `>` + label + `</a>`
}

func (r *renderer) anchor(name string) string {
	if name == "" || r.anchors[name] {
		return ""
	}
	r.anchors[name] = true
	return `<span id="wiki-` + esc(name) + `"></span>`
}

var multilineMacro = regexp.MustCompile(`(?i)^\[(?:\*|(?:age|anchor|dday|include|틀|pagecount|ruby|youtube)\()`)

// cutTop protects complete nested markup, including multiline arguments.
// On a malformed opener stop scanning its suffix for another closer.
func cutTop(s, sep string) (string, string, bool) {
	if sep == "\n" && strings.HasPrefix(s, "##") {
		return strings.Cut(s, sep)
	}
	for i := 0; i < len(s); {
		switch {
		case s[i] == '\\':
			i += 2
		case strings.HasPrefix(s[i:], sep):
			return s[:i], s[i+len(sep):], true
		case strings.HasPrefix(s[i:], "{{{"):
			n := endOf(s[i:], "{{{", "}}}")
			if n < 0 {
				return s, "", false
			}
			i += n + 3
		case s[i] == '[' && (sep != "\n" || multilineMacro.MatchString(s[i:])):
			n := endOf(s[i:], "[", "]")
			if n < 0 {
				return s, "", false
			}
			i += n + 1
		default:
			i++
		}
	}
	return s, "", false
}

func splitTop(s, sep string) []string {
	var parts []string
	for {
		part, rest, found := cutTop(s, sep)
		parts = append(parts, part)
		if !found {
			return parts
		}
		s = rest
	}
}

var renderedTag = regexp.MustCompile(`<[^>]*>`)
var heading = regexp.MustCompile(`^(={1,6})(#?) (.+?) (#?)(={1,6})$`)
var listItem = regexp.MustCompile(`(?s)^( +)(\*|[1aAiI]\.)(?:#([0-9]{1,9}))? *(.*)$`)
var rule = regexp.MustCompile(`^-{4,9}$`)

func (r *renderer) blocks(source string, depth int) string {
	if source == "" {
		return ""
	}
	if depth >= 24 {
		return esc(source)
	}
	lines := splitTop(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	var b strings.Builder
	plain := false
	var folded []int
	closeSections := func(level int) {
		for len(folded) > 0 && folded[len(folded)-1] >= level {
			b.WriteString("</details>")
			folded = folded[:len(folded)-1]
		}
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		caption := ""
		if strings.HasPrefix(line, "|") && !strings.HasPrefix(line, "||") && strings.HasSuffix(strings.TrimSpace(line), "||") {
			if name, rest, ok := cutTop(line[1:], "|"); ok && strings.HasSuffix(strings.TrimSpace(rest), "||") {
				caption = "<caption>" + r.inline(name, depth+1) + "</caption>"
				line = "||" + rest
				lines[i] = line
			}
		}
		i++
		switch {
		case strings.HasPrefix(line, "##"):
			continue
		case strings.TrimSpace(line) == "":
			// A single separator beside a heading or list is already represented
			// by its block spacing. Keep extra blank lines and explicit [br].
			start := i - 1
			for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
				i++
			}
			count := i - start
			if b.Len() == 0 || i == len(lines) || heading.MatchString(lines[i]) ||
				listItem.MatchString(lines[i]) || (start > 0 && heading.MatchString(lines[start-1])) {
				count--
			}
			b.WriteString(strings.Repeat("<br>", count))
			continue
		case rule.MatchString(line):
			b.WriteString("<hr>")
		case heading.MatchString(line):
			h := heading.FindStringSubmatch(line)
			if h[1] != h[5] || h[2] != h[4] {
				b.WriteString(esc(line))
				break
			}
			level := len(h[1])
			closeSections(level)
			n := level - 1
			if n < 1 {
				n = 1
			}
			if n > len(r.sections)+1 {
				n = len(r.sections) + 1
			}
			if n > len(r.sections) {
				r.sections = append(r.sections, 0)
			}
			r.sections = r.sections[:n]
			r.sections[n-1]++
			var nums []string
			for _, v := range r.sections {
				nums = append(nums, strconv.Itoa(v))
			}
			num := strings.Join(nums, ".")
			title := r.inline(h[3], depth+1)
			label := strings.ReplaceAll(renderedTag.ReplaceAllString(title, ""), "\x00", "")
			r.toc.WriteString(`<li><a href="#s-` + num + `">` + num + `. ` + label + `</a></li>`)
			b.WriteString(r.anchor(html.UnescapeString(label)))
			if h[2] != "" {
				b.WriteString(`<details class="wiki-section"><summary>`)
				folded = append(folded, level)
			}
			tag := "h" + strconv.Itoa(n+1)
			b.WriteString(`<` + tag + ` class="wiki-heading" id="s-` + num + `">` + num + `. ` + title + `</` + tag + `>`)
			if h[2] != "" {
				b.WriteString("</summary>")
			}
		case strings.HasPrefix(line, "||"):
			start := i - 1
			var rows []string
			for start < len(lines) && strings.HasPrefix(lines[start], "||") {
				i = start + 1
				// Only consume continuation lines when a row terminator is present.
				if !strings.HasSuffix(strings.TrimRight(lines[start][2:], " \t"), "||") {
					for j := i; j < len(lines); j++ {
						if strings.HasPrefix(lines[j], "||") && strings.TrimSpace(lines[j]) != "||" {
							break
						}
						if strings.HasSuffix(strings.TrimRight(lines[j], " \t"), "||") {
							i = j + 1
							break
						}
					}
				}
				rows = append(rows, strings.Join(lines[start:i], "\n"))
				start = i
			}
			b.WriteString(r.table(rows, caption, depth+1))
		case strings.HasPrefix(line, ">"):
			var quote []string
			for i--; i < len(lines) && strings.HasPrefix(lines[i], ">"); i++ {
				quote = append(quote, strings.TrimPrefix(lines[i][1:], " "))
			}
			b.WriteString("<blockquote>" + r.blocks(strings.Join(quote, "\n"), depth+1) + "</blockquote>")
		case listItem.MatchString(line):
			i--
			b.WriteString(r.list(lines, &i, depth+1))
		default:
			text := r.inline(line, depth+1)
			if text == "" {
				continue
			}
			// Includes and macros can render complete blocks even on inline lines.
			if plain && text != "\x00" && !strings.HasPrefix(text, "<div") && !strings.HasPrefix(text, "<details") {
				b.WriteString("<br>")
			}
			b.WriteString(text)
			plain = text != "\x00" && !strings.HasSuffix(text, "</div>") && !strings.HasSuffix(text, "</details>")
			continue
		}
		plain = false
	}
	closeSections(0)
	return b.String()
}

func (r *renderer) list(lines []string, i *int, depth int) string {
	first := listItem.FindStringSubmatch(lines[*i])
	tag, attr := "ul", ""
	if first[2] != "*" {
		tag, attr = "ol", ` type="`+first[2][:1]+`"`
		if first[3] != "" {
			attr += ` start="` + first[3] + `"`
		}
	}
	var b strings.Builder
	b.WriteString("<" + tag + attr + ">")
	for *i < len(lines) {
		item := listItem.FindStringSubmatch(lines[*i])
		if item == nil || item[1] != first[1] || item[2] != first[2] {
			break
		}
		b.WriteString("<li>" + r.inline(item[4], depth+1))
		*i++
		for depth < 24 && *i < len(lines) {
			child := listItem.FindStringSubmatch(lines[*i])
			if strings.TrimSpace(lines[*i]) == "" {
				break
			}
			if child == nil && strings.HasPrefix(lines[*i], first[1]+" ") {
				b.WriteString("<br>" + r.inline(strings.TrimLeft(lines[*i], " "), depth+1))
				*i++
				continue
			}
			if child == nil || len(child[1]) <= len(first[1]) {
				break
			}
			b.WriteString(r.list(lines, i, depth+1))
		}
		b.WriteString("</li>")
		// Keep spaced bullets in one list, but let numbered lists restart.
		if tag == "ul" && *i+1 < len(lines) && strings.TrimSpace(lines[*i]) == "" && strings.HasPrefix(lines[*i+1], first[1]+"*") {
			*i++
		}
	}
	return b.String() + "</" + tag + ">"
}
