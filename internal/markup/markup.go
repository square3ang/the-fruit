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
	Title   string
	Lookup  func(title string) (string, bool)
	FileURL func(title string) string
}

type Result struct {
	HTML       template.HTML
	Redirect   string
	Categories []string
}

type renderer struct {
	Options
	Result
	active, categories, anchors map[string]bool
	includes, files, remaining  int
	toc                         strings.Builder
	tocRequested                bool
	afterLink                   *strings.Builder
	inNote                      int
	params                      map[string]string
	sections                    []int
	notes                       []string
	named                       map[string]int
	printed                     int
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
		body = strings.Replace(body, "\x00", `<nav class="wiki-toc" id="wiki-toc" aria-label="목차"><strong>목차</strong><ol>`+r.toc.String()+`</ol></nav>`, 1)
	}
	if len(r.Categories) > 0 {
		var links []string
		for _, title := range r.Categories {
			_, label, _ := strings.Cut(title, ":")
			links = append(links, internal(title, esc(label)))
		}
		body += `<nav class="wiki-categories" aria-label="분류">분류: ` + strings.Join(links, " · ") + `</nav>`
	}
	r.HTML = template.HTML(body)
	return r.Result
}

func internal(title, label string) string {
	page, fragment := title, ""
	pos := strings.LastIndexByte(title, '#')
	if pos >= 0 {
		page, fragment = title[:pos], title[pos+1:]
	}
	href := "/w/" + url.PathEscape(page)
	if pos >= 0 {
		if page == "" {
			href = ""
		}
		if !strings.HasPrefix(fragment, "s-") && !strings.HasPrefix(fragment, "fn-") {
			fragment = "wiki-" + fragment
		}
		href += "#" + url.PathEscape(fragment)
	}
	return `<a class="wiki-link" href="` + esc(href) + `">` + label + `</a>`
}

func (r *renderer) anchor(name string) string {
	if name == "" || r.anchors[name] {
		return ""
	}
	r.anchors[name] = true
	return `<span id="wiki-` + esc(name) + `"></span>`
}

func multilineMacro(s string) bool {
	const include = "[include("
	return strings.HasPrefix(s, "[*") || strings.HasPrefix(s, "[틀(") || len(s) >= len(include) && strings.EqualFold(s[:len(include)], include)
}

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
		case s[i] == '[' && (sep != "\n" || multilineMacro(s[i:])):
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
var heading = regexp.MustCompile(`^(={1,6})#? (.+?) #?(={1,6})$`)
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
	for i := 0; i < len(lines); {
		line := lines[i]
		i++
		switch {
		case strings.HasPrefix(line, "##"):
			continue
		case line == "":
			b.WriteString("<br>")
		case rule.MatchString(line):
			b.WriteString("<hr>")
		case heading.MatchString(line):
			h := heading.FindStringSubmatch(line)
			if h[1] != h[3] {
				b.WriteString(esc(line))
				break
			}
			level := len(h[1])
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
			title := r.inline(h[2], depth+1)
			label := strings.ReplaceAll(renderedTag.ReplaceAllString(title, ""), "\x00", "")
			r.toc.WriteString(`<li><a href="#s-` + num + `">` + num + `. ` + label + `</a></li>`)
			b.WriteString(r.anchor(html.UnescapeString(label)))
			tag := "h" + strconv.Itoa(n+1)
			b.WriteString(`<` + tag + ` class="wiki-heading" id="s-` + num + `">` + num + `. ` + title + `</` + tag + `>`)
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
			b.WriteString(r.table(rows, depth+1))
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
			if plain {
				b.WriteString("<br>")
			}
			b.WriteString(text)
			plain = true
			continue
		}
		plain = false
	}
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
	}
	return b.String() + "</" + tag + ">"
}
