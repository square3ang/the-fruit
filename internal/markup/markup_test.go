package markup

import (
	"net/url"
	"strings"
	"testing"
	"time"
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
	contains(t, got, `href="#fn-1"`, `<li id="fn-1">설명(예시)입니다. <a href="#fnref-1"`)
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
	for _, s := range []string{"[include(틀,\n값=[[가|{{{]}}}]])]", "||<colcolor=#fff><|2>가||", "[[가|나[*별 [[링크]]]]]", "[[]]", "{{{#!wiki\n[[링크]]\n}}}", "||<>||", "[* [각주]]", `[[a|{{{+2 b}}}]]`, "\\", "== ==\n>  * x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := Render(s, Options{})
		if strings.Contains(string(got.HTML), "<script") {
			t.Fatal(got.HTML)
		}
	})
}

func TestInfoboxColumns(t *testing.T) {
	got := Render(`||<-2><tablealign=right><tablewidth=600><colbgcolor=#666><colcolor=#fff><nopad> {{{#!wiki style="padding: 5px 10px;letter-spacing:-1.1px;"
'''{{{+1 {{{#!html <span style="color:#fff"> 제목}}}}}}'''}}} ||
||<|2>이름||값||
||둘||
||<bgcolor=red>끝||셋||`, Options{})
	contains(t, got, `class="wiki-table-wrap" style="float:right;width:600px;"`, `class="wiki-table" style="width:100%;"`, `colspan="2" style="background-color:#666;color:#fff;padding:0;text-align:center;"`, `letter-spacing:-1.1px;`, `<span style="color:#fff"> 제목</span>`, `rowspan="2" style="background-color:#666;color:#fff;">이름</td><td>값</td>`, `<tr><td>둘</td></tr>`, `background-color:#666;color:#fff;background-color:red;`)
}

func TestTemplateScopeAndDelimiters(t *testing.T) {
	docs := map[string]string{"틀:점": "@값=기본@", "틀:표": `{{{#!if 이름
@calleeTitle@ [include(틀:점,값=자식)]}}}
||<rowif=이름><colbgcolor=#ddd,#444>@이름@||@나이=미상@||
||<rowif=나이>[include(비공개)]||
{{{#!if !나이
없음}}}
{{{#!if 호출()
[include(비공개)]}}}`}
	opts := Options{Title: "문서", Lookup: func(key string) (string, bool) {
		v, ok := docs[key]
		if !ok {
			t.Fatal(key)
		}
		return v, ok
	}}
	got := Render(`||[INCLUDE(틀:점,
값=가||나)]||끝||
[include(틀:점,값=봄\,여름)] / [include(틀:점)] / [include(틀:점,값=)]!
[include(틀:표,이름=[[가|갑,을]],나이=)]`, opts)
	contains(t, got, `<td>가||나</td><td>끝</td>`, `봄,여름 / 기본 / !`, `문서 자식`, `background-color:light-dark(#ddd,#444);`, `>갑,을</a></td><td></td>`, `없음`)
}

func TestHeadingAndNoteTargets(t *testing.T) {
	got := Render(`[목차]
== [[초#중#끝|여행]] ==
[[#toc]][[#여행]]
[[https://example.org|소속[*별 처음 [[문서]]]]][*별 다음][*별]
[각주]
[* [각주]뒷말]`, Options{})
	contains(t, got, `id="wiki-toc"`, `href="#wiki-toc"`, `id="wiki-여행"`, `href="#s-1">1. 여행</a>`, `href="/w/`+url.PathEscape("초#중")+`#wiki-`+url.PathEscape("끝")+`"`, `>소속</a><sup id="fnref-1"><a href="#fn-1">[별]`, `id="fn-별">[별]</span> 처음 <a`, `<li id="fn-2">뒷말 <a href="#fnref-2"`)
	if strings.Count(string(got.HTML), `href="#fn-1"`) != 3 || strings.Contains(string(got.HTML), "다음") {
		t.Fatal(got.HTML)
	}
}

func TestNestedFormattingAndLists(t *testing.T) {
	got := Render(` 1.#4 '''[[문서|'''제목''']]'''
  이어서
  * [ruby([[字|한,자]],ruby={{{#red,#fff 글자}}})]
 1. {{{-2 둘
셋}}}
{{{#!folding
[[가|{{{]}}}]]}}}
{{{#!folding '''접기'''
내용}}}`, Options{})
	contains(t, got, `<ol type="1" start="4"><li><strong><a`, `<strong>제목</strong></a></strong><br>이어서<ul><li><ruby>`, `>한,자</a><rt><span style="color:red;color:light-dark(red,#fff)">글자</span>`, `둘<br>셋`, `<summary>More</summary>`, `<code>]</code></a>`, `<summary>&#39;&#39;&#39;접기&#39;&#39;&#39;</summary>`)
}

func TestUnsafeLegacyStyles(t *testing.T) {
	got := Render(`{{{#!html <span style="color:red" onclick="bad">제목}}}
{{{#!html <span style="color:#fff"><script>}}}
||<colbgcolor=red;position:fixed><colcolor=url(x)>값||
== [[제목|" onmouseover="bad]] ==`, Options{})
	for _, bad := range []string{`<script`, ` onclick="`, ` onmouseover="`, `position:fixed`, `url(x)`} {
		if strings.Contains(string(got.HTML), bad) {
			t.Fatal(got.HTML)
		}
	}
}

func TestCaptionFoldAndImageOptions(t *testing.T) {
	got := Render(`==# 숨김 #==
|[[대상|설명]]|<colkeepall>A||B||
||C||D||
=== 안쪽 ===
[[링크|[[파일:꽃|theme=dark&bgcolor=#fed&border-radius=3&rendering=pixelated&object-fit=cover&align=middle]]]]
== 공개 ==
[[파일:해|theme=light]]
[[파일:달|theme=bad&width=0.5%&bgcolor=url(bad)&object-fit=bad]]`, Options{FileURL: func(string) string { return "/image" }})
	contains(t, got, `<details class="wiki-section"><summary><h2`, `</h2></summary>`, `<caption><a`, `>설명</a></caption><tbody>`, `<td style="word-break:keep-all;">C`, `</details><span id="wiki-공개"`, `background-color:#fed;border-radius:3px;image-rendering:pixelated;object-fit:cover;display:block;margin-inline:auto;`)
	h := string(got.HTML)
	if strings.Count(h, `data-theme="dark"`) != 2 || strings.Count(h, `data-theme="light"`) != 2 || strings.Contains(h, "bad") || strings.Contains(h, "0.5%") {
		t.Fatal(h)
	}
}

func TestLinkTitleDelimiters(t *testing.T) {
	for in, want := range map[string][2]string{`a\#b`: {"a#b", ""}, `a\|b#x`: {"a|b", "x"}, `a\]`: {"a]", ""}, `../`: {"상위", ""}, `/하위`: {"상위/문서/하위", ""}, `문서:예`: {"예", ""}, `문서:틀:예`: {"문서:틀:예", ""}, ``: {"", ""}} {
		p, f := LinkTarget(in, "상위/문서")
		if p != want[0] || f != want[1] {
			t.Errorf("%s: %s#%s", in, p, f)
		}
	}
	got := Render(`[[ 분류:꽃]][[a\#b]][[a\|b|제목]][[#시작]][[다른#시작]][[../]]`, Options{Title: "루트"})
	contains(t, got, `>분류:꽃</a>`, `/w/a%23b">a#b</a>`, `/w/a%7Cb">제목</a>`, `>시작</a>`, `>다른</a>`, `>루트</a>`)
	if len(got.Categories) > 0 {
		t.Fatal(got)
	}
}

func TestScopedMacros(t *testing.T) {
	calls := 0
	got := Render(`[include(분류:숨김)][pagecount]/[pagecount(문서)]/[pagecount]/[pagecount(제한)]
[ruby(빛,
ruby=광,color=red)]`, Options{Lookup: func(s string) (string, bool) { t.Fatal(s); return "", false }, PageCount: func(ns string) (int, bool) {
		calls++
		switch ns {
		case "":
			return 9, true
		case "문서":
			return 6, true
		}
		return 123, false
	}})
	contains(t, got, `9/6/9/<br><ruby>빛<rt style="color:red;">광</rt></ruby>`)
	if calls != 3 {
		t.Fatal(calls)
	}
	now := time.Date(2025, 1, 1, 8, 59, 0, 0, time.FixedZone("KST", 9*3600))
	if calendarMacro("age", "2000-01-01", now) != "24" || calendarMacro("dday", "2025-01-01", now) != "-1" || calendarMacro("dday", "2025-01-01", now.Add(time.Minute)) != "0" || calendarMacro("age", "2024-02-31", now) != "invalid date" {
		t.Fatal("UTC date boundary")
	}
}

func TestEscapedCodeAndDisclosures(t *testing.T) {
	got := Render(`[목차(hide)]
{{{#!wiki
||{{{\}}}||}}}
== 계속 ==
[[분류:숨김#blur]][[분류:일반]]
{{{#!if true
참}}}{{{#!if false
거짓}}}`, Options{})
	contains(t, got, `<details><summary>목차</summary><ol>`, `<code>\</code>`, `id="s-1">1. 계속`, `<details><summary>숨긴 분류 보기</summary><a`, `>숨김</a></details> · <a`, `>일반</a>`, `참`)
	if strings.Contains(string(got.HTML), "거짓") {
		t.Fatal(got.HTML)
	}
}

// Compare openNAMU 1db9398, namumark_ast.go:Namu_blocks_source. Keep
// indented continuations inside their parent item in our semantic HTML.
func TestBlockSeparators(t *testing.T) {
	got := Render("== 역사 ==\n\n=== 멤버 기준 ===\n  \n * 1차\n  이름\n\n * 2차\n  * 자식\n\n  * 다음\n\n * 3차", Options{})
	contains(t, got, `</h2><span id="wiki-멤버 기준"></span><h3`, `</h3><ul><li>1차<br>이름</li><li>2차<ul><li>자식</li><li>다음</li></ul></li><li>3차</li></ul>`)
	for source, want := range map[string]string{
		"가\n\n나":                "가<br><br>나",
		"가\n\n\n나":              "가<br><br><br>나",
		"== 역사 ==\n\n\n * 항목":   "</h2><br><ul>",
		"== 역사 ==\n[br]\n * 항목": "</h2><br><ul>",
		" * 가\n\n\n * 나":        "</ul><br><ul>",
		" 1. 가\n\n 1. 나":        `</ol><ol type="1">`,
		" * 가\n  1. 중첩\n * 나":   `<li>가<ol type="1"><li>중첩</li></ol></li><li>나`,
		" * 가\n  이어서\n  \n * 나": `<li>가<br>이어서</li><li>나`,
	} {
		t.Run(source, func(t *testing.T) { contains(t, Render(source, Options{}), want) })
	}
}

func TestTemplateBlockSeparators(t *testing.T) {
	got := Render("[[분류:예시]]\n\n[clearfix]\n[include(틀:하나)]\n[include(틀:둘)]\n[목차]", Options{Lookup: func(title string) (string, bool) { return "||내용||", true }})
	contains(t, got, `<div style="clear:both"></div><div class="wiki-table-wrap"`, `</table></div><div class="wiki-table-wrap"`, `</table></div><nav class="wiki-toc"`)
	if strings.Contains(string(got.HTML), "<br>") {
		t.Fatal(got.HTML)
	}
}
