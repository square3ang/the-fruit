package web

import (
	"net/url"
	"strings"
	"testing"

	"koballwiki/internal/store"
)

func TestRenderedDocumentMacros(t *testing.T) {
	db := store.NewMemory()
	for _, edit := range []store.Edit{
		{Title: "Root", Text: "##@||[include(틀:Notice)]||<script>oops</script>||\n##@||second||row||\n## hidden\nCounts: [pagecount] / [pagecount(문서)] / [pagecount(틀)] / [pagecount(파일)] / [pagecount(unknown)]"},
		{Title: "틀:Notice", Text: "notice-[pagecount]"},
		{Title: "Gone", Text: "old"}, {Title: "Gone", Base: 1, Delete: true},
		{Title: "Bad//Title", Text: "not readable"},
	} {
		if _, err := db.Save(t.Context(), edit); err != nil {
			t.Fatal(err)
		}
	}
	h := site(t, db, false)
	body := call(t, h, "/w/Root", nil, nil, 200).Body.String()
	if strings.Contains(body, "notice-") || !strings.Contains(body, "Counts: 2 / 1 / 1 / 0 / 2") {
		t.Fatal("incorrect visible namespace counts or exposed notice")
	}
	editor := call(t, h, "/edit/Root", nil, nil, 200)
	notice, _, _ := strings.Cut(editor.Body.String(), `<textarea`)
	if !strings.Contains(notice, "notice-2") || !strings.Contains(notice, "second") || strings.Contains(notice, "## hidden") || strings.Contains(notice, "<script>oops") {
		t.Fatal("missing or unsafe edit notice")
	}
	csrf := editor.Result().Cookies()[0]
	preview := call(t, h, "/edit/Root", url.Values{"action": {"preview"}, "text": {"Preview: [pagecount]"}, "base": {"1"}, "csrf": {csrf.Value}}, csrf, 200)
	if !strings.Contains(preview.Body.String(), "Preview: 2") {
		t.Fatal("count not available in preview")
	}
}

func TestMarkupDestinations(t *testing.T) {
	db := store.NewMemory()
	for title, text := range map[string]string{"Root/Child": `[[../]] [[/Leaf]] [[A#B#C]] [[문서:Sample]] [[D\#E]] [[F\|G]] [[ 분류:TextLink]]`, "Alias": "#redirect A#B#C"} {
		if _, err := db.Save(t.Context(), store.Edit{Title: title, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	h := site(t, db, false)
	for _, title := range []string{"Root", "Root/Child/Leaf", "A#B", "Sample", "D#E", "F|G", "분류:TextLink"} {
		body := call(t, h, "/backlink/"+url.PathEscape(title), nil, nil, 200).Body.String()
		if !strings.Contains(body, `class="row"><a href="/w/Root%2FChild"`) {
			t.Errorf("missing backlink for %q", title)
		}
	}
	if got := call(t, h, "/w/Alias", nil, nil, 302).Header().Get("Location"); got != "/w/A%23B?from=Alias#wiki-C" {
		t.Fatal(got)
	}
	call(t, h, "/w/"+url.PathEscape("문서:///Ambiguous"), nil, nil, 400)
}
