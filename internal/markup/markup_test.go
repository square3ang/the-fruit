package markup

import (
	"net/url"
	"strings"
	"testing"
)

func contains(t *testing.T, result Result, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(string(result.HTML), part) {
			t.Errorf("missing %q in %s", part, result.HTML)
		}
	}
}

func TestFrontPage(t *testing.T) {
	docs := map[string]string{
		"틀:멤버": `||<tablewidth=100%><rowbgcolor=#abc><-2> '''@제목=목록@''' ||
||<|2><width=30%>[[파일:로고.png|width=80&alt=코볼]]||[[문서/하위|이동]]||
||[[https://example.org/?a=1&b=2|외부]]||`,
		"틀:작품": `{{{#!folding 작품
 * @제목=제목 없음@
  * [[작품]]
}}}`,
	}
	got := Render(`{{{#!wiki style="background: linear-gradient(90deg, #bbbbff, #00bbff);border-radius:15px;padding:20px;text-align:center;font-size:18px;"
{{{#!wiki style="background: #ffffff80;color:black;padding:8px;border-radius:15px;" dark-style="background: #00000080;color:white;"
{{{+2 '''환영합니다'''}}}
[include(틀:멤버, 제목=멤버)]
[include(틀:작품)]
}}}
}}}
[[분류:코볼위키]][[분류:코볼위키#blur]]`, Options{
		Title:  "코볼위키:대문",
		Lookup: func(s string) (string, bool) { doc, ok := docs[s]; return doc, ok },
		FileURL: func(s string) string {
			if s != "파일:로고.png" {
				t.Fatal(s)
			}
			return "/koballwikiimg/logo.png"
		},
	})
	contains(t, got, `background:linear-gradient(90deg, #bbbbff, #00bbff);`, `border-radius:15px;`, `background:light-dark(#ffffff80,#00000080)`, `color:light-dark(black,white)`, `<strong>환영합니다</strong>`, `<table class="wiki-table" style="width:100%;">`, `<tr style="background-color:#abc;">`, `colspan="2"`, `rowspan="2"`, `<strong>멤버</strong>`, `src="/koballwikiimg/logo.png" alt="코볼" style="width:80px;"`, `href="/w/`+url.PathEscape("문서/하위")+`"`, `href="https://example.org/?a=1&amp;b=2"`, `<details><summary>작품</summary><ul><li>제목 없음<ul><li>`, `class="wiki-categories"`)
	if len(got.Categories) != 1 || got.Categories[0] != "분류:코볼위키" {
		t.Fatal(got.Categories)
	}
}

func TestArticle(t *testing.T) {
	got := Render(`## hidden
[목차]
== 개요 ==
> ''인용''[br]~~취소~~[*a [[문서]]][*a]
=== 예시 ===
----
 1. {{{#ff0000 빨강}}} {{{[[literal]]}}}
 1. [ruby(字,ruby=자)]
[각주]
[[:분류:예시]]`, Options{})
	contains(t, got, `href="#s-1.1"`, `<h3 class="wiki-heading" id="s-1.1">`, `<blockquote><em>인용</em><br><del>취소</del>`, `<hr>`, `<ol type="1">`, `style="color:#ff0000"`, `<code>[[literal]]</code>`, `<ruby>字<rt>자</rt></ruby>`, `<li id="fn-1">`, `>분류:예시</a>`)
	if len(got.Categories) > 0 || strings.Contains(string(got.HTML), "hidden") || strings.Count(string(got.HTML), `href="#fn-1"`) != 2 {
		t.Fatal(got.HTML)
	}
}

func TestFootnoteWithParentheses(t *testing.T) {
	got := Render(`본문[* 설명(예시)입니다.]`, Options{})
	contains(t, got, `href="#fn-1"`, `<li id="fn-1">설명(예시)입니다.</li>`)
}

func TestTemplateTable(t *testing.T) {
	got := Render(`||<tablealign=center><bgcolor=#ffbbbb,#995050><color=black,white><width=400>[[작품|[[파일:표지.jpg|width=100%]]]]||
||[anchor(목록)][[#목록|목록으로]]||`, Options{FileURL: func(string) string { return "/koballwikiimg/cover.jpg" }})
	contains(t, got, `margin-inline:auto;`, `background-color:#ffbbbb;background-color:light-dark(#ffbbbb,#995050);`, `color:light-dark(black,white);width:400px;`, `"><img class="wiki-file"`, `id="wiki-목록"`, `href="#wiki-`+url.PathEscape("목록")+`"`)
	if strings.Count(string(got.HTML), "<a ") != 2 {
		t.Fatal(got.HTML)
	}
}

func TestMultilineTableInWorksTemplate(t *testing.T) {
	got := Render(`[[분류:작품]]
||<tablealign=center><bgcolor=#ffbbbb,#995050><color=black,white><width=400> '''{{{+1 [[코리아볼 스튜디오]]의 작품}}}''' ||
|| {{{#!folding [ 펼치기 · 접기 ]
||<tablealign=center><tablewidth=100%> --[[또봇NM]]-- || [[가챠시리즈]]
{{{-3 ([[가챠애니]], [[가챠랜드]])}}} ||
|| [[중2 생활]] || [[뉴로 시리즈]]  ||
}}} ||
다음 문단`, Options{})
	contains(t, got, `>가챠시리즈</a><br><span style="font-size:70%">`, `>가챠랜드</a>)</span></td></tr><tr>`, `>뉴로 시리즈</a></td></tr></tbody></table></div></details>`, `</table></div>다음 문단`)
	if strings.Contains(string(got.HTML), "||") || strings.Count(string(got.HTML), "<table ") != 2 {
		t.Fatal(got.HTML)
	}
	contains(t, Render("||미완성\n일반 문단\n||새 표||", Options{}), `</table></div>일반 문단<div class="wiki-table-wrap">`)
}

func TestRedirect(t *testing.T) {
	for text, want := range map[string]string{"#넘겨주기 제목#s-1\r\n": "제목#s-1", "#REDIRECT [[틀:제목]]": "틀:제목", "#redirect //example.org": "", "text\n#redirect title": "", "#redirect https://example.org": ""} {
		if got := Render(text, Options{}).Redirect; got != want {
			t.Errorf("%q: got %q want %q", text, got, want)
		}
	}
}

func TestUnsafeMarkup(t *testing.T) {
	got := Render(`{{{#!wiki style="position:fixed;color:red;background:url(https://example.org);padding:0;left:0;"
<script>alert(1)</script>
{{{#!html
<iframe src=x>
}}}
[[javascript:alert(1)|<svg>]][[파일:x|width=5" onerror="bad]]
||<bgcolor=red;position:fixed>내용||
[include(틀:x,값=<script>)]
}}}`, Options{Lookup: func(string) (string, bool) { return "@값@", true }, FileURL: func(string) string { return "javascript:alert(1)" }})
	contains(t, got, `style="color:red;padding:0;"`, `&lt;script&gt;`, `&lt;iframe`, `&lt;svg&gt;`)
	contains(t, got, `&lt;bgcolor=red;position:fixed&gt;`)
	for _, part := range []string{`href="javascript:`, `<script`, `<iframe`, `<svg`, `<img`, `style="position:`, `url(`} {
		if strings.Contains(string(got.HTML), part) {
			t.Errorf("unsafe %s: %s", part, got.HTML)
		}
	}
}

func TestIncludeLimits(t *testing.T) {
	calls := 0
	got := Render(strings.Repeat("[include(틀:순환)]", 100), Options{Lookup: func(title string) (string, bool) {
		calls++
		return "[include(틀:순환)]", true
	}})
	if calls != 64 || strings.Count(string(got.HTML), "wiki-link") != 100 {
		t.Fatal(calls)
	}
}

func FuzzRender(f *testing.F) {
	for _, s := range []string{"[[]]", "{{{#!wiki\n[[링크]]\n}}}", "||<>||", "[* [각주]]", `[[a|{{{+2 b}}}]]`, "\\", "== ==\n>  * x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := Render(s, Options{})
		if strings.Contains(string(got.HTML), "<script") {
			t.Fatal(got.HTML)
		}
	})
}
