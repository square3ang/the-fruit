package markup

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var emphasis = []struct{ mark, tag string }{
	{"'''''", "strong><em"}, {"'''", "strong"}, {"''", "em"}, {"__", "u"}, {"~~", "del"}, {"--", "del"}, {"^^", "sup"}, {",,", "sub"},
}

func endOf(s, open, close string) int {
	level := 1
	for i := len(open); i < len(s); {
		switch {
		// A literal backslash inside a code span does not escape its closing braces.
		case open == "{{{" && strings.HasPrefix(s[i:], `\}}}`) && strings.HasSuffix(s[:i], "{{{"):
			i++
		case s[i] == '\\':
			i += 2
		case open == "[" && strings.HasPrefix(s[i:], "{{{"):
			end := endOf(s[i:], "{{{", "}}}")
			if end < 0 {
				return -1
			}
			i += end + 3
		case strings.HasPrefix(s[i:], open):
			level++
			i += len(open)
		case strings.HasPrefix(s[i:], close):
			level--
			if level == 0 {
				return i
			}
			i += len(close)
		default:
			i++
		}
	}
	return -1
}

func (r *renderer) inline(s string, depth int) string {
	if depth >= 24 {
		return esc(s)
	}
	var b strings.Builder
	for len(s) > 0 {
		n := strings.IndexAny(s, "\n\\[{'_~-^,")
		if n < 0 {
			b.WriteString(esc(s))
			break
		}
		b.WriteString(esc(s[:n]))
		s = s[n:]
		switch {
		case s[0] == '\n':
			b.WriteString("<br>")
			s = s[1:]
		case s[0] == '\\' && len(s) > 1:
			_, size := utf8.DecodeRuneInString(s[1:])
			b.WriteString(esc(s[1 : 1+size]))
			s = s[1+size:]
		case strings.HasPrefix(s, "{{{"):
			end := endOf(s, "{{{", "}}}")
			if end < 0 {
				return b.String() + esc(s)
			}
			b.WriteString(r.braces(s[3:end], depth+1))
			s = s[end+3:]
		case s[0] == '[':
			end := endOf(s, "[", "]")
			if end < 0 {
				return b.String() + esc(s)
			}
			if end >= 3 && s[1] == '[' && s[end-1] == ']' {
				b.WriteString(r.link(s[2:end-1], depth+1))
			} else {
				b.WriteString(r.macro(s[1:end], depth+1))
			}
			s = s[end+1:]
		default:
			used := 1
			for _, f := range emphasis {
				if !strings.HasPrefix(s, f.mark) {
					continue
				}
				text, _, ok := cutTop(s[len(f.mark):], f.mark)
				if !ok || text == "" {
					continue
				}
				close := "</" + f.tag + ">"
				if f.mark == "'''''" {
					close = "</em></strong>"
				}
				b.WriteString("<" + f.tag + ">" + r.inline(text, depth+1) + close)
				used = 2*len(f.mark) + len(text)
				break
			}
			if used == 1 {
				b.WriteString(esc(s[:1]))
			}
			s = s[used:]
		}
	}
	return b.String()
}

// A few legacy infobox titles use an unclosed inline span. Rebuild only
// that exact form with a validated color and escaped plain text.
var titleSpan = regexp.MustCompile(`^<span style="color:([^";]+);?">([^<>]*)(?:</span>)?$`)

func (r *renderer) braces(s string, depth int) string {
	header, body, multi := strings.Cut(s, "\n")
	body = strings.TrimSuffix(body, "\n")
	key, arg, _ := strings.Cut(header, " ")
	switch strings.ToLower(key) {
	case "#!if":
		if !r.condition(arg) {
			return ""
		}
		return r.blocks(body, depth+1)
	case "#!wiki":
		return "<div" + styleAttr(wikiStyle(arg)) + ">" + r.blocks(body, depth+1) + "</div>"
	case "#!folding":
		if arg == "" {
			arg = "More"
		}
		return "<details><summary>" + esc(arg) + "</summary>" + r.blocks(body, depth+1) + "</details>"
	case "#!html":
		if !multi {
			if m := titleSpan.FindStringSubmatch(arg); m != nil && validColor(m[1]) {
				return `<span style="color:` + m[1] + `">` + esc(m[2]) + `</span>`
			}
			return "<code>" + esc(arg) + "</code>"
		}
		fallthrough
	case "#!syntax":
		s = body
		multi = true
	default:
		cmd, text, ok := strings.Cut(s, " ")
		if ok && strings.HasPrefix(cmd, "#") {
			color, dark, _ := strings.Cut(cmd, ",")
			if !hex.MatchString(color) {
				color = strings.TrimPrefix(color, "#")
			}
			if validColor(color) {
				if !hex.MatchString(dark) {
					dark = strings.TrimPrefix(dark, "#")
				}
				if validColor(dark) {
					color += ";color:light-dark(" + color + "," + dark + ")"
				}
				return `<span style="color:` + color + `">` + r.inline(text, depth+1) + "</span>"
			}
		}
		if ok && len(cmd) == 2 && (cmd[0] == '+' || cmd[0] == '-') && cmd[1] >= '1' && cmd[1] <= '5' {
			n, _ := strconv.Atoi(cmd)
			return `<span style="font-size:` + strconv.Itoa(100+n*10) + `%">` + r.inline(text, depth+1) + "</span>"
		}
	}
	if multi {
		return `<pre tabindex="0" role="region" aria-label="코드"><code>` + esc(s) + "</code></pre>"
	}
	return "<code>" + esc(s) + "</code>"
}

func webURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && !strings.Contains(s, `\`)
}

func (r *renderer) link(raw string, depth int) string {
	title, label, _ := cutTop(raw, "|")
	title = strings.TrimSpace(title)
	ns, _, qualified := strings.Cut(title, ":")
	if !qualified || strings.HasPrefix(raw, " ") && (ns == "분류" || strings.EqualFold(ns, "category")) {
		ns = ""
	}
	switch strings.ToLower(ns) {
	case "분류", "category":
		title, fragment := LinkTarget(title, "")
		if _, seen := r.categories[title]; !seen {
			r.Categories = append(r.Categories, title)
		}
		r.categories[title] = r.categories[title] || fragment == "blur"
		return ""
	case "파일", "file":
		title, _ = LinkTarget(title, "")
		if r.FileURL != nil && r.files < 256 {
			r.files++
			src := r.FileURL(title)
			if webURL(src) || (strings.HasPrefix(src, "/") && !strings.HasPrefix(src, "//") && !strings.ContainsAny(src, "\\\n\t\r")) {
				_, alt, _ := strings.Cut(title, ":")
				var css strings.Builder
				var theme string
				for _, opt := range strings.Split(label, "&") {
					k, v, _ := strings.Cut(strings.TrimSpace(opt), "=")
					switch k {
					case "width", "height", "border-radius":
						if strings.HasSuffix(v, "%") {
							if n, err := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64); err != nil || n < 1 {
								continue
							}
						}
						css.WriteString(dimension(k, v))
					case "bgcolor":
						css.WriteString(declaration("background-color", v))
					case "rendering":
						css.WriteString(declaration("image-rendering", v))
					case "object-fit":
						css.WriteString(declaration(k, v))
					case "theme":
						if v == "light" || v == "dark" {
							theme = ` data-theme="` + v + `"`
						}
					case "alt":
						alt = v
					case "align":
						if v == "center" || v == "middle" {
							css.WriteString("display:block;margin-inline:auto;")
						} else if v == "left" || v == "right" {
							css.WriteString("float:" + v + ";")
						}
					}
				}
				img := `<img class="wiki-file" src="` + esc(src) + `" alt="` + esc(alt) + `"` + styleAttr(css.String()) + theme + `>`
				if r.afterLink != nil {
					return img
				}
				return pageLink(title, "", img)
			}
		}
		if r.afterLink != nil {
			return esc(title)
		}
		return pageLink(title, "", esc(title))
	}
	external := webURL(title)
	page, fragment := title, ""
	if !external {
		if strings.HasPrefix(strings.TrimPrefix(title, ":"), "/") || strings.HasPrefix(strings.TrimPrefix(title, ":"), "../") {
			if len(r.Title) > r.remaining {
				return esc(title)
			}
			r.remaining -= len(r.Title)
		}
		page, fragment = LinkTarget(title, r.Title)
	}
	text := esc(page)
	if page == "" {
		text = esc(fragment)
	}
	if r.afterLink != nil {
		return text
	}
	var after strings.Builder
	if label != "" {
		r.afterLink = &after
		text = r.inline(label, depth+1)
		r.afterLink = nil
	}
	if external {
		return `<a class="wiki-external-link" rel="nofollow ugc noreferrer" href="` + esc(title) + `"` + imageTheme(text) + `>` + text + `</a>` + after.String()
	}
	return pageLink(page, fragment, text) + after.String()
}

// A link containing only a theme-specific image must disappear with it.
var themedImage = regexp.MustCompile(`^<img class="wiki-file" [^>]*( data-theme="(?:light|dark)")>$`)

func imageTheme(label string) string {
	if match := themedImage.FindStringSubmatch(label); match != nil {
		return match[1]
	}
	return ""
}

// Conditions intentionally support boolean literals, parameter names and negation.
var ident = regexp.MustCompile(`^[\pL_][\pL\pN_]*$`)

func (r *renderer) condition(expr string) bool {
	name, neg := strings.CutPrefix(strings.TrimSpace(expr), "!")
	switch name {
	case "true":
		return !neg
	case "false":
		return neg
	}
	return ident.MatchString(name) && (r.params[name] != "") != neg
}

var parameter = regexp.MustCompile(`@([^@\n=]+)(?:=([^@\n]*))?@`)

func (r *renderer) include(args string, depth int) string {
	parts := splitTop(args, ",")
	title := defaultTitle(strings.TrimSpace(parts[0]))
	if ns, _, _ := strings.Cut(strings.TrimPrefix(title, ":"), ":"); ns == "분류" || strings.EqualFold(ns, "category") {
		return ""
	}
	fallback := internal(title, esc(title))
	if depth >= 24 || r.active[title] || r.Lookup == nil || r.includes >= 64 {
		return fallback
	}
	r.includes++
	source, ok := r.Lookup(title)
	if !ok || len(source) > r.remaining {
		return fallback
	}
	params := map[string]string{}
	for _, p := range parts[1:] {
		k, v, _ := strings.Cut(p, "=")
		params[strings.TrimSpace(k)] = strings.ReplaceAll(strings.TrimSpace(v), `\,`, ",")
	}
	params["calleeTitle"] = r.Title
	outer := r.params
	r.params = params
	defer func() { r.params = outer }()
	// Bound substitutions before allocating an expanded template.
	r.remaining -= len(source)
	source = parameter.ReplaceAllStringFunc(source, func(match string) string {
		key, def, _ := strings.Cut(match[1:len(match)-1], "=")
		v, ok := params[key]
		if !ok {
			v = def
		}
		if len(v) > r.remaining {
			return ""
		}
		r.remaining -= len(v)
		return v
	})
	r.active[title] = true
	defer delete(r.active, title)
	return r.blocks(source, depth+1)
}

func (r *renderer) macro(s string, depth int) string {
	if strings.HasPrefix(s, "*") {
		name, body, _ := strings.Cut(s[1:], " ")
		idx := r.named[name]
		var target string
		if idx == 0 {
			idx = len(r.notes) + 1
			target = ` id="fnref-` + strconv.Itoa(idx) + `"`
			if name != "" {
				r.named[name] = idx
			}
			r.notes = append(r.notes, "")
			after := r.afterLink
			r.afterLink = nil
			r.inNote++
			rendered := r.inline(body, depth+1)
			r.inNote--
			r.afterLink = after
			if ident.MatchString(name) {
				rendered = `<span id="fn-` + esc(name) + `">[` + esc(name) + `]</span> ` + rendered
			}
			r.notes[idx-1] = rendered
		}
		num := strconv.Itoa(idx)
		label := num
		if name != "" {
			label = esc(name)
		}
		ref := `<sup` + target + `><a href="#fn-` + num + `">[` + label + `]</a></sup>`
		if r.afterLink != nil {
			r.afterLink.WriteString(ref)
			return ""
		}
		return ref
	}
	key, args, has := strings.Cut(s, "(")
	if has && !strings.HasSuffix(args, ")") {
		return "[" + esc(s) + "]"
	}
	args = strings.TrimSuffix(args, ")")
	key = strings.ToLower(key)
	if r.afterLink != nil && key != "br" && key != "ruby" {
		return "[" + esc(s) + "]"
	}
	switch key {
	case "br":
		return "<br>"
	case "목차", "toc", "tableofcontents":
		if r.tocRequested {
			return ""
		}
		r.tocRequested = true
		r.tocHidden = strings.EqualFold(strings.TrimSpace(args), "hide")
		return "\x00"
	case "각주", "footnote", "footnotes":
		return r.footnotes()
	case "clearfix":
		return `<div style="clear:both"></div>`
	case "include", "틀":
		return r.include(args, depth)
	case "anchor":
		return r.anchor(args)
	case "pagecount":
		ns := strings.TrimSpace(args)
		if v, ok := r.counts[ns]; ok {
			return v
		}
		if r.PageCount != nil && len(r.counts) < 16 && len(ns) <= 128 {
			v := ""
			if n, ok := r.PageCount(ns); ok && n >= 0 {
				v = strconv.Itoa(n)
			}
			r.counts[ns] = v
			return v
		}
		return ""
	case "ruby":
		var ruby, color string
		parts := splitTop(args, ",")
		for _, opt := range parts[1:] {
			k, v, _ := strings.Cut(strings.TrimSpace(opt), "=")
			switch k {
			case "ruby":
				ruby = v
			case "color":
				color = declaration("color", v)
			}
		}
		if ruby != "" {
			return "<ruby>" + r.inline(parts[0], depth+1) + "<rt" + styleAttr(color) + ">" + r.inline(ruby, depth+1) + "</rt></ruby>"
		}
	case "youtube":
		id, _, _ := strings.Cut(args, ",")
		return r.link("https://www.youtube.com/watch?v="+url.QueryEscape(id)+"|YouTube", depth)
	case "date", "datetime", "age", "dday":
		now := time.Now().In(time.FixedZone("KST", 9*3600))
		if key == "date" || key == "datetime" {
			return now.Format("2006-01-02 15:04:05")
		}
		return calendarMacro(key, args, now)
	}
	return "[" + esc(s) + "]"
}

func calendarMacro(key, args string, now time.Time) string {
	now = now.UTC()
	d, err := time.Parse("2006-01-02", args)
	if err != nil {
		return "invalid date"
	}
	if key == "age" {
		if d.Year() < 100 {
			d = d.AddDate(1900, 0, 0)
		}
		age := now.Year() - d.Year()
		if now.Before(d.AddDate(age, 0, 0)) {
			age--
		}
		return strconv.Itoa(age)
	}
	return strconv.FormatInt((now.Truncate(24*time.Hour).Unix()-d.Unix())/86400, 10)
}

func (r *renderer) footnotes() string {
	if r.inNote > 0 || r.printed == len(r.notes) {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<ol class="wiki-footnotes" start="` + strconv.Itoa(r.printed+1) + `">`)
	for ; r.printed < len(r.notes); r.printed++ {
		b.WriteString(`<li id="fn-` + strconv.Itoa(r.printed+1) + `">` + r.notes[r.printed] + ` <a href="#fnref-` + strconv.Itoa(r.printed+1) + `" aria-label="본문으로 돌아가기">↩</a></li>`)
	}
	return b.String() + "</ol>"
}
