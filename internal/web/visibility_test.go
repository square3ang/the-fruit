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
	insert("histories", bson.M{"uuid": "h2", "rev": 2, "document": "doc", "latest": true, "content": "legacy-marker", "log": "legacy-marker"})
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
	if request("/raw/A?rev=2", nil, 200) != "legacy-marker" || request("/raw/A?rev=3", nil, 200) != "new-marker" {
		t.Fatal("failed restore")
	}
	request("/raw/A?rev=1", nil, 403)
}
