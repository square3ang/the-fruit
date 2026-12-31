package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/crypto/bcrypt"
	"koballwiki/internal/store"
)

func TestRevisionModerationMongo(t *testing.T) {
	port := os.Getenv("KOBALL_TEST_MONGO_PORT")
	if port == "" {
		t.Skip("set KOBALL_TEST_MONGO_PORT for a local disposable MongoDB")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		t.Fatal("invalid port")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	st, err := store.Open(ctx, "mongodb://127.0.0.1:"+port+"/?directConnection=true", "visibility_test_"+bson.NewObjectID().Hex())
	if err != nil {
		t.Fatal(err)
	}
	db := st.DB()
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := db.Drop(c); err != nil {
			t.Error(err)
		}
		if err := st.Close(c); err != nil {
			t.Error(err)
		}
	}()
	insert := func(col string, row bson.M) {
		t.Helper()
		if _, err := db.Collection(col).InsertOne(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	insert("users", bson.M{"name": "tester", "uuid": "user", "type": 1, "password": string(hash), "permissions": bson.A{"admin"}})
	for _, typ := range []int{0, 1} {
		insert("acls", bson.M{"namespace": "문서", "type": typ, "conditionType": 0, "conditionContent": "any", "actionType": 1})
	}
	insert("documents", bson.M{"namespace": "문서", "title": "A", "uuid": "doc", "contentExists": true, "lastReadACL": -1})
	insert("histories", bson.M{"uuid": "h1", "rev": 1, "document": "doc", "hidden": true, "content": "native-hidden"})
	insert("histories", bson.M{"uuid": "h2", "rev": 2, "document": "doc", "latest": true, "content": "legacy-marker", "log": "private-log", "user": "user"})
	for i, text := range []string{"new-marker", "visible"} {
		if _, err := st.Save(ctx, store.Edit{Title: "A", Base: i + 2, Text: text, Summary: text}); err != nil {
			t.Fatal(err)
		}
	}
	h := site(t, st, false)
	cookies := map[string]*http.Cookie{}
	request := func(path string, fields url.Values, status int) string {
		t.Helper()
		method := "GET"
		if fields != nil {
			method = "POST"
			if !fields.Has("csrf") {
				fields.Set("csrf", cookies["__Host-koball_csrf"].Value)
			}
		}
		r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		for _, c := range w.Result().Cookies() {
			cookies[c.Name] = c
		}
		if w.Code != status {
			t.Fatalf("%s status=%d want=%d %.100s", path, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	request("/member/login", nil, 200)
	request("/member/login", url.Values{"username": {"tester"}, "password": {"test"}}, 303)
	mod := func(action, number string, status int) {
		t.Helper()
		request("/admin", url.Values{"action": {action}, "target": {"A"}, "number": {number}, "reason": {"test"}}, status)
	}
	mod("hide_revision", "2", 403)
	if _, err := db.Collection("users").UpdateOne(ctx, bson.M{"uuid": "user"}, bson.M{"$addToSet": bson.M{"permissions": "hide_revision"}}); err != nil {
		t.Fatal(err)
	}
	request("/raw/B?uuid=h2", nil, 404)
	request("/raw/A?uuid=h2&rev=2", nil, 400)
	request("/diff/A?uuid=h2&olduuid=h1", nil, 403)
	request("/diff/A?uuid=h2&oldrev=3", nil, 200)
	if !strings.Contains(request("/contribution/user/document", nil, 200), "private-log") {
		t.Fatal("UUID contribution missing")
	}
	mod("hide_summary", "2", 303)
	mod("mark_troll", "2", 303)
	for _, path := range []string{"/history/A", "/RecentChanges", "/api/recent", "/contribution/user/document", "/diff/A?uuid=h2&oldrev=3", "/api/document/A?uuid=h2", "/w/A?uuid=h2"} {
		if strings.Contains(request(path, nil, 200), "private-log") {
			t.Fatal("hidden summary in " + path)
		}
	}
	if request("/raw/A?uuid=h2", nil, 200) != "legacy-marker" {
		t.Fatal("summary moderation changed content")
	}
	mod("hide_revision", "4", 200)
	mod("show_revision", "1", 200)
	mod("hide_revision", "2", 303)
	mod("hide_revision", "3", 303)
	h = site(t, st, false)
	request("/member/login", url.Values{"username": {"tester"}, "password": {"test"}}, 303)
	for _, rev := range []string{"1", "2", "3"} {
		for _, path := range []string{"/w/A", "/raw/A", "/api/document/A", "/edit/A", "/blame/A", "/revert/A"} {
			request(path+"?rev="+rev, nil, 403)
		}
		request("/revert/A", url.Values{"rev": {rev}, "base": {"4"}}, 403)
		request("/edit/A", url.Values{"action": {"preview"}, "rev": {rev}, "text": {"preview"}, "base": {"4"}}, 403)
	}
	request("/diff/A?rev=4&oldrev=3", nil, 403)
	request("/diff/A?rev=4&olduuid=h2", nil, 403)
	request("/raw/A?uuid=h2", nil, 403)
	request("/revert/A?uuid=h2", nil, 403)
	request("/revert/A", url.Values{"uuid": {"h2"}, "base": {"4"}}, 403)
	request("/revert/A", url.Values{"uuid": {"3:A"}, "base": {"4"}}, 403)
	for _, path := range []string{"/history/A", "/RecentChanges", "/api/recent", "/api/search?q=marker", "/blame/A", "/w/A"} {
		body := request(path, nil, 200)
		if strings.Contains(body, "legacy-marker") || strings.Contains(body, "new-marker") || strings.Contains(body, "native-hidden") {
			t.Fatal("hidden revision in " + path)
		}
	}
	body := request("/edit/B", url.Values{"action": {"preview"}, "base": {"0"}, "text": {"[include(A)]"}}, 200)
	if !strings.Contains(body, "visible") || strings.Contains(body, "new-marker") {
		t.Fatal("preview inclusion")
	}
	mod("show_revision", "2", 303)
	mod("show_revision", "3", 303)
	row, err := st.Get(ctx, "A", 2)
	if err != nil || !row.Troll || !row.SummaryHidden || row.Summary != "" {
		t.Fatal("restoring revision lost moderation state", err)
	}
	mod("unmark_troll", "2", 303)
	mod("show_summary", "2", 303)
	if !strings.Contains(request("/history/A", nil, 200), "private-log") {
		t.Fatal("summary not restored")
	}
	if request("/raw/A?rev=2", nil, 200) != "legacy-marker" || request("/raw/A?rev=3", nil, 200) != "new-marker" {
		t.Fatal("failed restore")
	}
	request("/raw/A?rev=1", nil, 403)
	body = request("/history/A", nil, 200)
	if !strings.Contains(body, `/revert/A?uuid=h2`) || strings.Contains(body, `/revert/A?uuid=h1`) {
		t.Fatal("history did not preserve visible legacy revision IDs")
	}
	request("/diff/A?olduuid=h2&uuid=4:A", nil, 200)
	request("/revert/B?uuid=h2", nil, 404)
	body = request("/revert/A?uuid=h2", nil, 200)
	for _, want := range []string{`name="uuid" value="h2"`, `name="base" value="4"`, "- visible", "+ legacy-marker"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing confirmation detail: %s", want)
		}
	}
	restore := url.Values{"uuid": {"h2"}, "base": {"4"}, "summary": {"오타 수정"}, "text": {"ignored"}}
	request("/revert/A", restore, 303)
	body = request("/revert/A", restore, 409)
	if !strings.Contains(body, `name="base" value="5"`) || !strings.Contains(body, `value="오타 수정"`) || !strings.Contains(body, "다시 확인") {
		t.Fatal("stale submission did not show updated confirmation")
	}
	row, err = st.Get(ctx, "A", 0)
	if err != nil || row.Rev != 5 || row.Text != "legacy-marker" || row.Action != "revert" || row.AuthorID != "user" || row.Summary != "r2로 되돌림 오타 수정" {
		t.Fatal("wrong restored revision", row, err)
	}
	if request("/raw/A?uuid=4:A", nil, 200) != "visible" || request("/raw/A?uuid=h2", nil, 200) != "legacy-marker" {
		t.Fatal("restore altered earlier revisions")
	}
	denyRevert := url.Values{"scope": {"document"}, "action": {"revert"}, "condition": {"any"}, "effect": {"deny"}, "reason": {"test"}}
	request("/acl/A", denyRevert, 303)
	body = request("/history/A", nil, 200)
	if !strings.Contains(body, "되돌리기 권한") || strings.Contains(body, "/revert/A?") {
		t.Fatal("missing restore access notice")
	}
	request("/revert/A?uuid=h2", nil, 403)
	request("/revert/A", url.Values{"uuid": {"h2"}, "base": {"5"}}, 403)
	deny := url.Values{"scope": {"document"}, "action": {"read"}, "condition": {"any"}, "effect": {"deny"}, "reason": {"test"}}
	request("/acl/A", deny, 303)
	body = request("/acl/A", nil, 200)
	if !strings.Contains(body, `name="effect"`) {
		t.Fatal("admin cannot recover the read ACL")
	}
	preview := url.Values{"action": {"preview"}, "base": {"0"}, "text": {"[include(A)]"}}
	body = request("/edit/B", preview, 200)
	if strings.Contains(body, "visible") || strings.Contains(body, "new-marker") || strings.Contains(body, "legacy-marker") {
		t.Fatal("preview exposed restricted document")
	}
	for _, path := range []string{"/w/A", "/history/A", "/diff/A?oldrev=2&rev=4", "/blame/A", "/raw/A?rev=2", "/api/document/A"} {
		request(path, nil, 403)
	}
	request("/edit/A", preview, 403)
}
