package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/crypto/bcrypt"
	"koballwiki/internal/store"
)

func TestEditRequestsMongo(t *testing.T) {
	port := os.Getenv("KOBALL_TEST_MONGO_PORT")
	if port == "" {
		t.Skip("set KOBALL_TEST_MONGO_PORT for disposable local MongoDB")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		t.Fatal("invalid port")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db, err := store.Open(ctx, "mongodb://127.0.0.1:"+port+"/?directConnection=true", "request_test_"+bson.NewObjectID().Hex())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := db.DB().Drop(c); err != nil {
			t.Error(err)
		}
		if err := db.Close(c); err != nil {
			t.Error(err)
		}
	}()
	insert := func(col string, row bson.M) {
		t.Helper()
		if _, err := db.DB().Collection(col).InsertOne(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob", "reader"} {
		var perms bson.A
		if name != "reader" {
			perms = bson.A{"admin"}
		}
		insert("users", bson.M{"name": name, "uuid": "id-" + name, "type": 1, "password": string(hash), "permissions": perms})
	}
	for _, typ := range []int{0, 1, 4, 5} {
		who := "any"
		if typ == 1 {
			who = "admin"
		}
		insert("acls", bson.M{"namespace": "문서", "type": typ, "conditionType": 0, "conditionContent": who, "actionType": 1})
	}
	h := site(t, db, false)
	csrf := call(t, h, "/member/login", nil, nil, 200).Result().Cookies()[0]
	login := func(name string) http.Handler {
		response := call(t, h, "/member/login", url.Values{"username": {name}, "password": {"test"}, "csrf": {csrf.Value}}, csrf, 303)
		for _, c := range response.Result().Cookies() {
			if strings.HasSuffix(c.Name, "koball_session") {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.AddCookie(c); h.ServeHTTP(w, r) })
			}
		}
		t.Fatal("missing session")
		return nil
	}
	alice, bob, reader := login("alice"), login("bob"), login("reader")
	const path = "/new_edit_request/Example"
	form := url.Values{"base": {"0"}, "text": {"first <script>"}, "action": {"preview"}, "csrf": {csrf.Value}}
	call(t, h, path, form, csrf, 403)
	call(t, h, "/edit_requests?mine=1", nil, nil, 403)
	call(t, alice, path, form, nil, 403)
	preview := call(t, alice, path, form, csrf, 200).Body.String()
	if !strings.Contains(preview, "&lt;script&gt;") || strings.Contains(preview, "first <script>") {
		t.Fatal("unsafe preview")
	}
	if rows, err := db.Requests(ctx, "", "", "", "", "", false); err != nil || len(rows) != 0 {
		t.Fatal("preview persisted", err)
	}
	form.Set("action", "create")
	call(t, alice, path, form, csrf, 400)
	form.Set("agree", "on")
	create := func(actor http.Handler) string {
		t.Helper()
		return call(t, actor, path, form, csrf, 303).Header().Get("Location")
	}
	first, stale, withdraw := create(alice), create(reader), create(reader)
	old := call(t, h, "/edit_requests?logtype=old_editrequest", nil, nil, 200).Body.String()
	if !strings.Contains(old, first) || strings.Index(old, first) >= strings.Index(old, withdraw) {
		t.Fatal("old request order")
	}
	for _, list := range []string{"/edit_requests?mine=1", "/contribution/author/alice/edit_request", "/contribution/id-alice/edit_request", "/edit_requests?title=Example"} {
		if !strings.Contains(call(t, alice, list, nil, nil, 200).Body.String(), first) {
			t.Fatal("missing request", list)
		}
	}
	action := func(a string) url.Values { return url.Values{"action": {a}, "csrf": {csrf.Value}} }
	call(t, bob, first, nil, nil, 200)
	call(t, bob, first, action("accept"), nil, 403)
	call(t, alice, first, action("accept"), csrf, 403)
	call(t, reader, first, action("accept"), csrf, 403)
	call(t, bob, first, action("withdraw"), csrf, 403)
	call(t, bob, first+"/edit", nil, nil, 403)
	call(t, alice, first+"/edit", nil, nil, 200)
	form.Set("version", "0")
	form.Set("summary", "summary-marker")
	form.Set("text", "revised")
	call(t, alice, first+"/edit", form, csrf, 303)
	call(t, alice, first+"/edit", form, csrf, 409)
	call(t, bob, first, action("accept"), csrf, 409)
	accept := action("accept")
	accept.Set("version", "1")
	call(t, bob, first, accept, csrf, 303)
	call(t, bob, first, action("accept"), csrf, 409)
	call(t, bob, stale, action("accept"), csrf, 409)
	call(t, reader, withdraw, action("withdraw"), csrf, 303)
	call(t, bob, withdraw, action("accept"), csrf, 409)
	call(t, bob, stale, action("reject"), csrf, 400)
	reject := action("reject")
	reject.Set("reason", "outdated")
	call(t, bob, stale, reject, csrf, 303)
	for logtype, want := range map[string][]string{"open_editrequest": nil, "accepted_editrequest": {first}, "closed_editrequest": {withdraw, stale}} {
		list := call(t, h, "/edit_requests?logtype="+logtype, nil, nil, 200).Body.String()
		for _, id := range []string{first, stale, withdraw} {
			if strings.Contains(list, id) != slices.Contains(want, id) {
				t.Fatal(logtype, id)
			}
		}
	}
	if !strings.Contains(call(t, reader, stale, nil, nil, 200).Body.String(), "outdated") {
		t.Fatal("missing rejection reason")
	}
	if !strings.Contains(call(t, alice, first, nil, nil, 200).Body.String(), "처리 결과 확인") {
		t.Fatal("missing notification")
	}
	call(t, alice, first, action("read"), csrf, 303)
	if n, err := db.DB().Collection("koball_audit").CountDocuments(ctx, bson.M{"kind": "edit_request"}); err != nil || n != 7 {
		t.Fatal("audit", n, err)
	}
	q, err := db.Request(ctx, strings.TrimPrefix(first, "/edit_request/"))
	if err != nil || q.Status != "accepted" || q.ReviewerID != "id-bob" || q.Unread || q.Decided.IsZero() {
		t.Fatal(q, err)
	}
	head, err := db.Get(ctx, "Example", 0)
	if err != nil || head.Rev != 1 || head.Text != "revised" || head.AuthorID != "id-alice" {
		t.Fatal(head, err)
	}
	call(t, reader, path, form, csrf, 409)
	form.Set("base", "1")
	form.Del("summary")
	form.Set("text", "second")
	competing := create(reader)
	proposal, err := db.Request(ctx, strings.TrimPrefix(competing, "/edit_request/"))
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	go func() { results <- db.DecideRequest(ctx, proposal, "accept", "bob", "id-bob", "") }()
	go func() { results <- db.DecideRequest(ctx, proposal, "withdraw", "reader", "id-reader", "") }()
	x, y := <-results, <-results
	if !(x == nil && errors.Is(y, store.ErrConflict) || y == nil && errors.Is(x, store.ErrConflict)) {
		t.Fatal(x, y)
	}
	final, err := db.Request(ctx, proposal.ID)
	if err != nil {
		t.Fatal(err)
	}
	head, err = db.Get(ctx, "Example", 0)
	if err != nil || !(final.Status == "accepted" && head.Rev == 2 || final.Status == "withdrawn" && head.Rev == 1) {
		t.Fatal(final.Status, head, err)
	}
	if !strings.Contains(call(t, h, first, nil, nil, 200).Body.String(), "summary-marker") {
		t.Fatal("missing visible summary")
	}
	insert("koball_audit", bson.M{"kind": "revision", "action": "hide_summary", "target": "Example", "number": 1})
	if strings.Contains(call(t, h, first, nil, nil, 200).Body.String(), "summary-marker") {
		t.Fatal("hidden request summary leaked")
	}
	insert("koball_audit", bson.M{"kind": "revision", "action": "hide_revision", "target": "Example", "number": 1})
	call(t, h, first, nil, nil, 403)
	call(t, h, competing, nil, nil, 403)
	if strings.Contains(call(t, h, "/edit_requests", nil, nil, 200).Body.String(), first) {
		t.Fatal("hidden result leaked")
	}
	if _, err := db.DB().Collection("acls").DeleteMany(ctx, bson.M{"type": 0}); err != nil {
		t.Fatal(err)
	}
	call(t, h, stale, nil, nil, 403)
	if strings.Contains(call(t, h, "/edit_requests", nil, nil, 200).Body.String(), stale) {
		t.Fatal("read ACL bypass")
	}
}
