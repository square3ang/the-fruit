package web

import (
	"fmt"
	"html"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"testing"

	"koballwiki/internal/store"
)

func historyFixture(t *testing.T, count int) *store.Store {
	t.Helper()
	db := store.NewMemory()
	for i := 1; i <= count; i++ {
		text := fmt.Sprintf("시작 %d\n유지\n끝 %d", i, i)
		_, err := db.Save(t.Context(), store.Edit{Title: "Test", Text: text, Author: "Kim", Summary: fmt.Sprintf("편집 <%d>", i), Base: i - 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestHistoryPageAndRecovery(t *testing.T) {
	db := historyFixture(t, 52)
	guest := site(t, db, false)
	body := call(t, guest, "/history/Test", nil, nil, 200).Body.String()
	for _, want := range []string{`id="r52"`, `id="r3"`, `?from=2`, `/contribution/Kim`, `편집 &lt;52&gt;`, `name="oldrev"`, `name="rev"`, ` B (&#43;0)`} {
		if !strings.Contains(body, want) {
			t.Error("missing", want)
		}
	}
	if strings.Contains(body, `id="r2"`) || strings.Contains(body, "/revert/Test") {
		t.Fatal("bad page or permissions")
	}
	historical := call(t, guest, "/w/Test?rev=2", nil, nil, 200).Body.String()
	for _, link := range []string{"/history/Test?from=2", "/blame/Test?rev=2", "/raw/Test?rev=2"} {
		if !strings.Contains(historical, link) {
			t.Errorf("historical view lost selected revision: %s", link)
		}
	}
	body = html.UnescapeString(call(t, guest, "/history/Test?from=2", nil, nil, 200).Body.String())
	if !strings.Contains(body, "?from=52") || !strings.Contains(body, fmt.Sprintf("%d B (+%d)", len("시작 1\n유지\n끝 1"), len("시작 1\n유지\n끝 1"))) {
		t.Error("paging or bytes")
	}
	for _, path := range []string{"/history/Test?from=-1", "/contribution/Kim?page=0", "/diff/Test?rev=0"} {
		call(t, guest, path, nil, nil, 400)
	}
	body = call(t, guest, "/diff/Test?oldrev=1&rev=52", nil, nil, 200).Body.String()
	if strings.Count(body, `class="same"`) != 1 || !strings.Contains(body, "+ 끝 52") || !strings.Contains(body, "- 시작 1") {
		t.Fatal("nonadjacent diff")
	}
	if !strings.Contains(call(t, guest, "/blame/Test?rev=3", nil, nil, 200).Body.String(), `/diff/Test?rev=1"`) {
		t.Fatal("unchanged middle line misattributed")
	}
	if _, err := db.Save(t.Context(), store.Edit{Title: "Test", Base: 52, Delete: true}); err != nil {
		t.Fatal(err)
	}
	h := signedIn(t, guest)
	page := call(t, h, "/history/Test", nil, nil, 200)
	if !strings.Contains(page.Body.String(), "복구") || !strings.Contains(page.Body.String(), "0 B (-") {
		t.Fatal("missing recovery")
	}
	csrf := page.Result().Cookies()[0]
	form := url.Values{"csrf": {csrf.Value}, "base": {"52"}, "rev": {"1"}}
	call(t, h, "/revert/Test", form, csrf, 409)
	form.Set("base", "53")
	call(t, h, "/revert/Test", form, csrf, 303)
	if got := call(t, h, "/raw/Test", nil, nil, 200).Body.String(); got != "시작 1\n유지\n끝 1" {
		t.Fatal("recovery lost source")
	}
	if row, err := db.Get(t.Context(), "Test", 0); err != nil || row.Action != "revert" {
		t.Fatal("revert action missing", err)
	}
	call(t, h, "/move/Test", url.Values{"csrf": {csrf.Value}, "base": {"54"}, "summary": {"test"}, "target": {"Moved"}}, csrf, 303)
	for _, title := range []string{"Test", "Moved"} {
		if row, err := db.Get(t.Context(), title, 0); err != nil || row.Action != "move" {
			t.Fatal("move action missing", title, err)
		}
	}
}

func TestHistoryContributionsBeyondRecent(t *testing.T) {
	h := site(t, historyFixture(t, 501), true)
	body := call(t, h, "/contribution/Kim?page=11", nil, nil, 200).Body.String()
	if !strings.Contains(body, "편집 &lt;1&gt;") || strings.Contains(body, "편집 &lt;2&gt;") {
		t.Fatal("incomplete contributions")
	}
}

func TestHistoryDiffEdges(t *testing.T) {
	for _, a := range []string{"", "a", "b\na", "a\n", "a\nb\nc\nd", "a\n\nb"} {
		for _, b := range []string{"", "a", "a\nb", "a\n", "\na", "a\nb\nc\ne"} {
			rows := lineDiff(a, b).Rows
			if a == b {
				if len(rows) > 0 {
					t.Fatal("not equal")
				}
				continue
			}
			var before, after []string
			for _, r := range rows {
				if r.Before > 0 {
					before = append(before, r.Text)
				}
				if r.After > 0 {
					after = append(after, r.Text)
				}
			}
			if strings.Join(before, "\n") != a || strings.Join(after, "\n") != b {
				t.Fatalf("%q to %q: %+v", a, b, rows)
			}
		}
	}
	if lineDiff("", strings.Repeat("\n", 10001)).After == "" {
		t.Fatal("expected bounded fallback")
	}
}

func TestHistoryBrowser(t *testing.T) {
	if exec.Command("node", "-e", `require.resolve("playwright-core")`).Run() != nil {
		t.Skip("requires playwright-core")
	}
	s := httptest.NewServer(site(t, historyFixture(t, 52), true))
	defer s.Close()
	out, err := exec.Command("node", "-e", `
const { chromium } = require('playwright-core');
const assert = require('node:assert/strict');
(async () => {
  const browser = await chromium.launch();
  try {
    for (const width of [1366,390]) {
      const page = await browser.newPage({viewport:{width,height:844},javaScriptEnabled:false,reducedMotion:'reduce'});
      page.setDefaultTimeout(4000);
      await page.goto(process.argv[1]+'/history/Test');
      assert.equal(await page.locator('.rev-list li').count(),50);
      const check = async name => {
        assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
        if (process.env.HISTORY_SHOTS) await page.screenshot({path:process.env.HISTORY_SHOTS+'/'+name+width+'.png'});
      };
      await check('history');
      await page.locator('#old-3').check();
      await check('scroll');
      await page.locator('#new-50').check();
      await page.locator('#compare button').press('Enter');
      await page.waitForSelector('.rev-scroll');
      const params = new URL(page.url()).searchParams;
      assert.equal(params.get('oldrev'),'3');
      assert.equal(params.get('rev'),'50');
      assert.equal(await page.locator('.rev-scroll tr.add').count(),2);
      await check('diff');
    }
  } finally {await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
`, s.URL).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
