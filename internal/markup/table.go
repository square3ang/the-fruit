package markup

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	hex        = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	colorName  = regexp.MustCompile(`^[A-Za-z]{3,24}$`)
	size       = regexp.MustCompile(`^(?:[0-9]{1,4}(?:\.[0-9]{1,3})?|\.[0-9]{1,3})(?:px|%|em|rem|pt)?$`)
	styleField = regexp.MustCompile(`(?:^|\s)(dark-)?style\s*=\s*"([^"]*)"`)
	gradient   = regexp.MustCompile(`^linear-gradient\([0-9]{1,3}deg(?:, *#[0-9a-fA-F]{3,8}){2,8}\)$`)
	border     = regexp.MustCompile(`^[0-9]{1,2}px (?:solid|dotted|dashed|double) (?:#[0-9a-fA-F]{3,8}|[a-z]+)$`)
)

func validColor(s string) bool { return hex.MatchString(s) || colorName.MatchString(s) }

func styleAttr(css string) string {
	if css == "" {
		return ""
	}
	return ` style="` + esc(css) + `"`
}

func dimension(prop, value string) string {
	if !size.MatchString(value) {
		return ""
	}
	if last := value[len(value)-1]; last >= '0' && last <= '9' {
		value += "px"
	}
	return prop + ":" + value + ";"
}

// Each accepted property has a closed value grammar. Never pass through CSS text.
func declaration(k, v string) string {
	switch k {
	case "width", "height", "max-width", "min-width", "font-size", "border-radius":
		return dimension(k, v)
	case "color", "background-color", "border-color", "background":
		if k == "background" && gradient.MatchString(v) {
			break
		}
		var dark string
		v, dark, _ = strings.Cut(v, ",")
		if !validColor(v) {
			return ""
		}
		if validColor(dark) {
			return k + ":" + v + ";" + k + ":light-dark(" + v + "," + dark + ");"
		}
	case "display":
		if v != "inline-block" && v != "inline" && v != "block" {
			return ""
		}
	case "object-fit":
		if v != "contain" && v != "cover" && v != "fill" && v != "scale-down" && v != "none" {
			return ""
		}
	case "image-rendering":
		if v != "pixelated" && v != "auto" && v != "crisp-edges" {
			return ""
		}
	case "word-break":
		if v != "keep-all" && v != "normal" && v != "break-all" {
			return ""
		}
	case "letter-spacing":
		if !strings.HasSuffix(v, "px") || !size.MatchString(strings.TrimPrefix(v, "-")) {
			return ""
		}
		if n, err := strconv.ParseFloat(strings.TrimSuffix(v, "px"), 64); err != nil || n < -2 || n > 20 {
			return ""
		}
	case "text-align":
		if v != "left" && v != "right" && v != "center" && v != "justify" {
			return ""
		}
	case "font-weight":
		if v != "bold" && v != "normal" && v != "700" {
			return ""
		}
	case "margin", "padding":
		values := strings.Fields(v)
		if len(values) < 1 || len(values) > 4 {
			return ""
		}
		for _, part := range values {
			if !size.MatchString(part) && part != "auto" {
				return ""
			}
		}
	case "border", "border-top", "border-bottom", "border-left", "border-right":
		if !border.MatchString(v) && v != "none" && v != "0" {
			return ""
		}
	default:
		return ""
	}
	return k + ":" + v + ";"
}

func wikiStyle(header string) string {
	var light []string
	dark := map[string]string{}
	for _, m := range styleField.FindAllStringSubmatch(header, -1) {
		if m[1] == "" {
			light = strings.Split(m[2], ";")
			continue
		}
		for _, field := range strings.Split(m[2], ";") {
			k, v, _ := strings.Cut(field, ":")
			dark[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	var css strings.Builder
	for _, field := range light {
		key, value, _ := strings.Cut(field, ":")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if v := dark[key]; validColor(value) && validColor(v) {
			value += "," + v
		}
		css.WriteString(declaration(key, value))
	}
	return css.String()
}

func tableStyle(opt string) string {
	switch opt {
	case ":":
		return "text-align:center;"
	case "(":
		return "text-align:left;"
	case ")":
		return "text-align:right;"
	case "^":
		return "vertical-align:top;"
	case "v":
		return "vertical-align:bottom;"
	case "nopad":
		return "padding:0;"
	case "keepall":
		return "word-break:keep-all;"
	}
	if strings.HasPrefix(opt, "#") {
		return declaration("background-color", opt)
	}
	k, v, _ := strings.Cut(opt, "=")
	switch k {
	case "bgcolor":
		k = "background-color"
	case "bordercolor":
		k = "border-color"
	case "align":
		if v == "center" {
			return "margin-inline:auto;"
		}
		if v == "right" || v == "left" {
			return "float:" + v + ";"
		}
		return ""
	}
	return declaration(k, v)
}

func (r *renderer) table(lines []string, caption string, depth int) string {
	var table, rows strings.Builder
	var float, width string
	columns := map[int][3]string{}
	occupied := map[int]int{}
	y := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "||<rowif=") {
			cond, rest, ok := strings.Cut(line[len("||<rowif="):], ">")
			if ok {
				if !r.condition(cond) {
					continue
				}
				line = "||" + rest
			}
		}
		y++
		x := 0
		var row, cells strings.Builder
		parts := splitTop(strings.TrimSuffix(strings.TrimRight(line[2:], " \t"), "||"), "||")
		skip := 0
		for i, text := range parts {
			if text == "" && i < len(parts)-1 {
				skip++
				continue
			}
			colspan, rowspan := skip+1, 1
			skip = 0
			for occupied[x] > y {
				x++
			}
			var cell strings.Builder
		options:
			for strings.HasPrefix(text, "<") {
				opt, rest, ok := strings.Cut(text[1:], ">")
				if !ok {
					break
				}
				opt = strings.ToLower(strings.TrimSpace(opt))
				switch {
				case opt == "colkeepall", strings.HasPrefix(opt, "colbgcolor="), strings.HasPrefix(opt, "colcolor="):
					// Bound repeated styles to one declaration per property per column.
					c := columns[x]
					if css := tableStyle(opt[3:]); css != "" {
						if opt == "colkeepall" {
							c[2] = css
						} else if strings.HasPrefix(opt, "colbg") {
							c[0] = css
						} else {
							c[1] = css
						}
						columns[x] = c
					}
				case strings.HasPrefix(opt, "table"):
					css := tableStyle(strings.TrimSpace(opt[5:]))
					switch {
					case strings.HasPrefix(css, "float:"):
						float = css
					case strings.HasPrefix(css, "width:"):
						width = css
					default:
						table.WriteString(css)
					}
				case strings.HasPrefix(opt, "row"):
					row.WriteString(tableStyle(strings.TrimSpace(opt[3:])))
				case strings.HasPrefix(opt, "-"):
					colspan, _ = strconv.Atoi(opt[1:])
				case strings.HasPrefix(opt, "|"), strings.HasPrefix(opt, "^|"), strings.HasPrefix(opt, "v|"):
					align, n, _ := strings.Cut(opt, "|")
					rowspan, _ = strconv.Atoi(n)
					cell.WriteString(tableStyle(align))
				default:
					css := tableStyle(opt)
					if css == "" {
						break options
					}
					cell.WriteString(css)
				}
				text = rest
			}
			cells.WriteString("<td")
			if colspan < 1 || colspan > 1000 {
				colspan = 1
			}
			if colspan > 1 {
				cells.WriteString(` colspan="` + strconv.Itoa(colspan) + `"`)
			}
			if rowspan > 1 && rowspan <= 1000 {
				for j := x; j < x+colspan && j < 1000; j++ {
					occupied[j] = y + rowspan
				}
				cells.WriteString(` rowspan="` + strconv.Itoa(rowspan) + `"`)
			}
			if strings.HasPrefix(text, " ") && !strings.Contains(cell.String(), "text-align:") {
				if strings.HasSuffix(text, " ") {
					cell.WriteString("text-align:center;")
				} else {
					cell.WriteString("text-align:right;")
				}
			}
			render := r.inline
			if strings.Contains(text, "\n") {
				render = r.blocks
			}
			cells.WriteString(styleAttr(columns[x][0]+columns[x][1]+columns[x][2]+cell.String()) + ">" + render(strings.TrimSpace(text), depth+1) + "</td>")
			x += colspan
		}
		rows.WriteString("<tr" + styleAttr(row.String()) + ">" + cells.String() + "</tr>")
	}
	if float != "" && width != "" {
		float += width
		width = "width:100%;"
	}
	return `<div class="wiki-table-wrap"` + styleAttr(float) + `><table class="wiki-table"` + styleAttr(table.String()+width) + ">" + caption + "<tbody>" + rows.String() + "</tbody></table></div>"
}
