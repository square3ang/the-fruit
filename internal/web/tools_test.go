package web

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"testing"

	"koballwiki/internal/store"
)

func TestToolsListings(t *testing.T) {
	db := store.NewMemory()
	for i := range 53 {
		if _, err := db.Save(t.Context(), store.Edit{Title: fmt.Sprintf("Item%02d", i), Text: "내용"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []store.Edit{
		{Title: "Item00", Base: 1, Text: "수정"},
		{Title: "틀:Title", Text: "Item"},
		{Title: "분류:부모", Text: "소개"},
		{Title: "분류:자식", Text: "[[분류:부모]]"},
		{Title: "Member", Text: "[[분류:부모#blur]][[분류:부모]]"},
		{Title: "Literal", Text: "{{{[[분류:부모]]}}} [[:분류:부모]]"},
		{Title: "PrivateEntry", Text: "[[분류:부모]] [[Member]]", Summary: "private-marker"},
		{Title: "대문", Text: "[[RootLink]]"},
		{Title: "RootLink", Text: "[[Member]]"},
		{Title: "Included", Text: "[include(Member)]"},
		{Title: "LoopA", Text: "[[LoopB]]"},
		{Title: "LoopB", Text: "[[LoopA]]"},
		{Title: "Moved", Action: "move", Text: "복사"},
		{Title: "Moved", Action: "revert", Base: 1, Text: "되돌림"},
		{Title: "Moved", Delete: true, Base: 2},
	} {
		if _, err := db.Save(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	h := site(t, db, false)
	admin := signedIn(t, h)
	token := call(t, h, "/member/login", nil, nil, 200).Result().Cookies()[0]
	call(t, admin, "/acl/PrivateEntry", url.Values{
		"csrf": {token.Value}, "action": {"read"}, "scope": {"document"}, "effect": {"deny"}, "condition": {"any"}, "duration": {"0"}, "reason": {"test"},
	}, token, 303)
	for _, path := range []string{"/api/document/PrivateEntry", "/backlink/PrivateEntry"} {
		call(t, h, path, nil, nil, 403)
	}
	for _, path := range []string{"/api/suggest?q=Priv", "/api/recent", "/api/search?q=Priv", "/RecentChanges", "/Search?q=Priv", "/RandomPage?list=1", "/w/분류:부모", "/backlink/Member", "/ShortestPages", "/UncategorizedPages"} {
		body := call(t, h, path, nil, nil, 200).Body.String()
		if strings.Contains(body, "PrivateEntry") || strings.Contains(body, "private-marker") {
			t.Errorf("denied entry in %s", path)
		}
	}
	for _, tc := range []struct{ path, want, absent string }{
		{"/Search/Item?scope=title", `rel="next"`, "틀:Title"},
		{"/search?q=Item&scope=text", "틀:Title", "/w/Item00"},
		{"/api/suggest?q=Item", "Item", "틀:Title"},
		{"/api/recent?kind=edit", "Item00", "Item01"},
		{"/api/search?q=Item&namespace=틀", "틀:Title", "Item00"},
		{"/RecentChanges?q=Item&kind=new&offset=50", `rel="prev"`, `rel="next"`},
		{"/w/분류:부모", `분류에 속한 문서 (1)`, `분류에 속한 문서 (2)`},
		{"/w/분류:부모", `하위 분류 (1)`, `하위 분류 (2)`},
		{"/UncategorizedPages", "/w/Literal", "/w/Member"},
		{"/OrphanedPages", "/w/LoopA", "/w/Member"},
		{"/backlink/Member?flag=4", "/w/Included", "/w/RootLink"},
		{"/backlink/Member?flag=1", "/w/RootLink", "/w/Included"},
		{"/RandomPage?namespace=틀", "틀:Title", "/w/Member"},
		{"/api/search?q=Item&target=raw", "틀:Title", "Item00"},
		{"/api/recent?logtype=move", `"action":"move"`, `"action":"revert"`},
		{"/api/recent?logtype=revert", `"action":"revert"`, `"action":"move"`},
		{"/api/recent?logtype=delete", `"action":"delete"`, `"action":"revert"`},
	} {
		body := call(t, h, tc.path, nil, nil, 200).Body.String()
		if !strings.Contains(body, tc.want) || strings.Contains(body, tc.absent) {
			t.Errorf("%s: want %q without %q", tc.path, tc.want, tc.absent)
		}
	}
	for _, path := range []string{"/api/recent?offset=-1", "/search?namespace=unknown", "/RecentChanges?kind=invalid", "/api/search?scope=invalid"} {
		call(t, h, path, nil, nil, 400)
	}
}

func TestToolsBrowser(t *testing.T) {
	if exec.Command("node", "-e", `require.resolve("playwright-core")`).Run() != nil {
		t.Skip("set NODE_PATH to a directory containing playwright-core")
	}
	db := store.NewMemory()
	if _, err := db.Save(t.Context(), store.Edit{Title: "Example", Text: "[목차]\n== 첫 문단 ==\n~~취소~~ [[분류:시험]]\n" + strings.Repeat("긴 문서\n", 100)}); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(site(t, db, false))
	defer s.Close()
	out, err := exec.Command("node", "-e", `
const {chromium}=require("playwright-core");
const assert=require("node:assert/strict");
(async()=>{
 const browser=await chromium.launch();
 try {
  const page=await browser.newPage({baseURL:process.argv[1]});
  page.setDefaultTimeout(4000);
  await page.goto('/w/Example');
  await page.keyboard.press('/');
  assert.equal(await page.evaluate(()=>document.activeElement.id),'q');
  await page.fill('#q','Exam');
  await page.waitForSelector('#wiki-suggestions option[value=Example]',{state:'attached'});
  await page.click('.quick-scroll a[href="#wiki-toc"]');
  assert(page.url().endsWith('#wiki-toc'));
  await page.click('[popovertarget=tools]');
  await page.click('#preferences summary');
  await page.check('#pin-sidebar');
  assert.equal(await page.locator('aside').evaluate(a => getComputedStyle(a).position), 'sticky');
  await page.check('#hide-sidebar');
  assert(await page.locator('#pin-sidebar').isDisabled());
  assert(!await page.locator('aside').isVisible());
  await page.check('#fixed-navbar');
  assert(await page.locator('header.fixed-navbar').count());
  await page.uncheck('#reset-search');
  await page.check('#large-text');
  await page.click('#preferences details summary');
  await page.selectOption('#strike','hide');
  assert.equal(await page.locator('.wiki-article del').count(),1);
  assert(!await page.locator('.wiki-article del').isVisible());
  await page.selectOption('#category-position','both');
  assert.equal(await page.locator('.wiki-article .wiki-categories').count(),2);
  await page.click('[popovertarget=tools]');
  await page.locator('#q').press('Enter');
  await page.waitForURL('**/search?q=Exam');
  await page.goto('/edit/Example');
  assert.equal(await page.inputValue('#q'),'Exam');
  assert(await page.locator('body.large-text').count());
  await page.fill('#text','선택');
  await page.locator('#text').selectText();
  await page.keyboard.press('Control+k');
  assert.equal(await page.inputValue('#text'),'[[선택]]');
  await page.click('.edit-formats button:first-child');
  assert.equal(await page.inputValue('#text'),"[[\x27\x27\x27선택\x27\x27\x27]]");
  await page.setViewportSize({width:320,height:600});
  for(const path of ['/RecentChanges','/Search?q=Ex','/edit/Example','/w/Example']){
    await page.goto(path);
    assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),path);
  }
 } finally {await browser.close()}
})()`, s.URL).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
