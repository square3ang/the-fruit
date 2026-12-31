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
	title = strings.ReplaceAll(strings.TrimSpace(title), `\|`, "|")
	ns, _, qualified := strings.Cut(title, ":")
	if !qualified {
		ns = ""
	}
	switch strings.ToLower(ns) {
	case "분류", "category":
		title, _, _ = strings.Cut(title, "#")
		if !r.categories[title] {
			r.categories[title] = true
			r.Categories = append(r.Categories, title)
		}
		return ""
	case "파일", "file":
		if r.FileURL != nil && r.files < 256 {
			r.files++
			src := r.FileURL(title)
			if webURL(src) || (strings.HasPrefix(src, "/") && !strings.HasPrefix(src, "//") && !strings.ContainsAny(src, "\\\n\t\r")) {
				_, alt, _ := strings.Cut(title, ":")
				var css strings.Builder
				for _, opt := range strings.Split(label, "&") {
					k, v, _ := strings.Cut(opt, "=")
					switch k {
					case "width", "height":
						css.WriteString(dimension(k, v))
					case "alt":
						alt = v
					case "align":
						if v == "left" || v == "right" {
							css.WriteString("float:" + v + ";")
						}
					}
				}
				img := `<img class="wiki-file" src="` + esc(src) + `" alt="` + esc(alt) + `"` + styleAttr(css.String()) + `>`
				if r.afterLink != nil {
					return img
				}
				return internal(title, img)
			}
		}
		if r.afterLink != nil {
			return esc(title)
		}
		return internal(title, esc(title))
	}
	title = strings.TrimPrefix(title, ":")
	text := esc(title)
	if r.afterLink != nil {
		return text
	}
	var after strings.Builder
	if label != "" {
		r.afterLink = &after
		text = r.inline(label, depth+1)
		r.afterLink = nil
	}
	if webURL(title) {
		return `<a class="wiki-external-link" rel="nofollow ugc noreferrer" href="` + esc(title) + `">` + text + `</a>` + after.String()
	}
	if strings.HasPrefix(title, "/") || strings.HasPrefix(title, "../") {
		if len(r.Title) > r.remaining {
			return text + after.String()
		}
		r.remaining -= len(r.Title)
		if strings.HasPrefix(title, "/") {
			title = r.Title + title
		} else if pos := strings.LastIndexByte(r.Title, '/'); pos >= 0 {
			title = strings.TrimSuffix(r.Title[:pos]+"/"+title[3:], "/")
		}
	}
	return internal(title, text) + after.String()
}

// Conditions intentionally support only a parameter name or its negation.
var ident = regexp.MustCompile(`^[\pL_][\pL\pN_]*$`)

func (r *renderer) condition(expr string) bool {
	name, neg := strings.CutPrefix(strings.TrimSpace(expr), "!")
	return ident.MatchString(name) && (r.params[name] != "") != neg
}

var parameter = regexp.MustCompile(`@([^@\n=]+)(?:=([^@\n]*))?@`)

func (r *renderer) include(args string, depth int) string {
	parts := splitTop(args, ",")
	title := strings.TrimSpace(parts[0])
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
		if idx == 0 {
			idx = len(r.notes) + 1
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
		ref := `<sup><a href="#fn-` + num + `">[` + label + `]</a></sup>`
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
		return "\x00"
	case "각주", "footnote", "footnotes":
		return r.footnotes()
	case "clearfix":
		return `<div style="clear:both"></div>`
	case "include", "틀":
		return r.include(args, depth)
	case "anchor":
		return r.anchor(args)
	case "ruby":
		parts := splitTop(args, ",")
		for _, opt := range parts[1:] {
			if v, ok := strings.CutPrefix(strings.TrimSpace(opt), "ruby="); ok {
				return "<ruby>" + r.inline(parts[0], depth+1) + "<rt>" + r.inline(v, depth+1) + "</rt></ruby>"
			}
		}
	case "youtube":
		id, _, _ := strings.Cut(args, ",")
		return r.link("https://www.youtube.com/watch?v="+url.QueryEscape(id)+"|YouTube", depth)
	case "date", "datetime", "age", "dday":
		now := time.Now().In(time.FixedZone("KST", 9*3600))
		if key == "date" || key == "datetime" {
			return now.Format("2006-01-02 15:04:05")
		}
		d, err := time.ParseInLocation("2006-01-02", args, now.Location())
		if err == nil {
			if key == "age" {
				age := now.Year() - d.Year()
				if now.Before(d.AddDate(age, 0, 0)) {
					age--
				}
				return strconv.Itoa(age)
			}
			today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
			return strconv.FormatInt((today.Unix()-d.Unix())/86400, 10)
		}
	}
	return "[" + esc(s) + "]"
}

func (r *renderer) footnotes() string {
	if r.inNote > 0 || r.printed == len(r.notes) {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<ol class="wiki-footnotes" start="` + strconv.Itoa(r.printed+1) + `">`)
	for ; r.printed < len(r.notes); r.printed++ {
		b.WriteString(`<li id="fn-` + strconv.Itoa(r.printed+1) + `">` + r.notes[r.printed] + `</li>`)
	}
	return b.String() + "</ol>"
}
