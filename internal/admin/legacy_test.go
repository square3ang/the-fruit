package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"golang.org/x/crypto/bcrypt"
	"koballwiki/internal/store"
)

func TestNamespaceACL(t *testing.T) {
	user := User{ID: "1", Name: "member"}
	admin := User{ID: "2", Name: "operator", Admin: true}
	rules := []rule{
		{Namespace: "사용자", Type: new(0), Condition: new(0), Subject: "any", Action: 1},
		{Namespace: "사용자", Type: new(1), Condition: new(0), Subject: "match_username_and_document_title", Action: 1},
		{Namespace: "사용자", Type: new(1), Condition: new(0), Subject: "admin", Action: 1},
	}
	if !permits(rules, User{}, "사용자:member", "read") || !permits(rules, user, "사용자:member", "edit") || !permits(rules, admin, "사용자:member", "revert") {
		t.Fatal("known grants denied")
	}
	if permits(rules, user, "사용자:operator", "edit") || permits(rules, admin, "unknown", "read") || permits(rules, user, "사용자:member", "discuss") {
		t.Fatal("missing grant allowed")
	}
	rules[1].Not = true
	if permits(rules, admin, "사용자:member", "edit") {
		t.Fatal("unknown rule ignored")
	}
}

func TestRolePolicy(t *testing.T) {
	t.Setenv("KOBALL_GRANT_ADMIN_IDS", "first,allowed")
	for _, tt := range []struct {
		id          string
		permissions []string
		canGrant    bool
	}{
		{"allowed", []string{"developer"}, false},
		{"allowed", []string{"admin"}, true},
		{"allow", []string{"admin", "developer"}, false},
		{"other", []string{"admin", "grant"}, true},
		{"other", []string{"grant"}, false},
	} {
		if (account{UUID: tt.id, Permissions: tt.permissions}).canGrant() != tt.canGrant {
			t.Fatal(tt)
		}
	}
}

func disposableAdminDB(t *testing.T) *mongo.Database {
	t.Helper()
	port := os.Getenv("KOBALL_TEST_MONGO_PORT")
	if port == "" {
		t.Skip("set KOBALL_TEST_MONGO_PORT for a local disposable MongoDB")
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil || p == 0 {
		t.Fatal("invalid port")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	st, err := store.Open(ctx, "mongodb://127.0.0.1:"+port+"/?directConnection=true", "admin_test_"+bson.NewObjectID().Hex())
	if err != nil {
		t.Fatal(err)
	}
	db := st.DB()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := db.Drop(ctx); err != nil {
			t.Error(err)
		}
		if err := st.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestLegacyMongo(t *testing.T) {
	db := disposableAdminDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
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
	insert("users", bson.M{"name": "admin", "uuid": "a", "email": "admin@example.invalid", "type": 1, "permissions": bson.A{"admin"}, "password": string(hash), "emailPin": "metadata"})
	insert("users", bson.M{"name": "member", "uuid": "m", "type": 1, "password": string(hash)})
	insert("users", bson.M{"name": "anonymous", "uuid": "i", "type": 0, "password": string(hash)})
	insert("users", bson.M{"name": "passwordless", "uuid": "p", "type": 1, "usePasswordlessLogin": true, "password": string(hash)})
	insert("documents", bson.M{"namespace": "문서", "title": "A", "uuid": "doc", "lastReadACL": -1})
	for _, n := range []int{0, 1, 4, 5} {
		insert("acls", bson.M{"namespace": "문서", "type": n, "conditionType": 0, "conditionContent": "any", "actionType": 1})
	}
	s := New(db, nil)
	t.Setenv("KOBALL_SIGNUP", "1")
	s.ReadOnly = true
	if s.canSignup() || s.recordLogin(ctx, User{ID: "m", Name: "member"}) != nil {
		t.Fatal("read-only account policy")
	}
	s.ReadOnly = false
	if !s.canSignup() {
		t.Fatal("signup unavailable")
	}
	signup := httptest.NewRequestWithContext(ctx, "POST", "/member/signup", nil)
	signup.PostForm = url.Values{"username": {"NewMember"}, "password": {"demo signup password"}, "confirm_password": {"demo signup password"}, "permissions": {"admin"}}
	if err := s.registerAccount(signup); err != nil {
		t.Fatal(err)
	}
	signup.PostForm.Set("username", "newmember")
	if err := s.registerAccount(signup); err == nil {
		t.Fatal("duplicate username accepted")
	}
	newSession, ok := s.authenticate(ctx, "NewMember", "demo signup password")
	if !ok || newSession.user.Admin {
		t.Fatal("signup did not create ordinary account")
	}
	if err := s.recordLogin(ctx, newSession.user); err != nil {
		t.Fatal(err)
	}
	if got, err := s.loginHistory(ctx, "m"); err != nil || len(got) != 0 {
		t.Fatal("login history isolation failed")
	}
	if got, err := s.loginHistory(ctx, ""); err != nil || len(got) != 1 || got[0].Actor != "NewMember" {
		t.Fatal("admin history failed")
	}
	for _, v := range []string{"anonymous", "passwordless"} {
		if _, ok := s.authenticate(ctx, v, "test"); ok {
			t.Fatal("invalid legacy login")
		}
	}
	ss, ok := s.authenticate(ctx, "admin@example.invalid", "test")
	if !ok || !ss.user.Admin || ss.user.ID != "a" {
		t.Fatal("legacy admin login")
	}
	ss.expires = time.Now().Add(time.Minute)
	s.sessions["test"] = ss
	check := func(logged bool, wantEdit bool) {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
		if logged {
			r.AddCookie(&http.Cookie{Name: "__Host-koball_session", Value: "test"})
		}
		s.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !s.Allowed(r, "A", "read") || s.Allowed(r, "A", "edit") != wantEdit {
				t.Fatal("unexpected ACL")
			}
		})).ServeHTTP(httptest.NewRecorder(), r)
	}
	check(false, false)
	check(true, true)
	e, _ := event("admin", "block", "member", "test", "0")
	if err = s.apply(ctx, e); err != nil {
		t.Fatal(err)
	}
	if active, err := s.active(ctx, "block", "member"); err != nil || !active {
		t.Fatal("inactive block", err)
	}
	rows, err := s.events(ctx)
	if err != nil || len(rows) != 1 || rows[0].Target != "member" {
		t.Fatal("audit failed", err)
	}
	e, err = logoEvent("admin", url.Values{"logo": {"/image.png"}, "logo_dark": {""}})
	if err != nil || s.apply(ctx, e) != nil {
		t.Fatal("logo write failed")
	}
	if got, err := New(db, nil).SiteLogo(ctx, Logo{}); err != nil || got.Light != "/image.png" {
		t.Fatal("logo did not persist")
	}
	if err := s.setStar(ctx, "a", "A", true); err != nil {
		t.Fatal(err)
	}
	if titles, err := s.starTitles(ctx, "a"); err != nil || len(titles) != 1 || titles[0] != "A" {
		t.Fatal("star did not persist", err)
	}
	t.Setenv("KOBALL_GRANT_ADMIN_IDS", "a")
	req := httptest.NewRequestWithContext(ctx, "POST", "/admin", nil)
	req.PostForm = url.Values{"current_password": {"invalid"}}
	if _, err := s.changeRole(req, ss.user, "grant_admin", "member", "test"); err == nil {
		t.Fatal("role change with wrong password")
	}
	req.PostForm.Set("current_password", "test")
	for _, action := range []string{"grant_admin", "revoke_admin"} {
		if _, err := s.changeRole(req, ss.user, action, "member", "test"); err != nil {
			t.Fatal(action, err)
		}
		if a, ok := s.account(ctx, "member"); !ok || a.user().Admin != (action == "grant_admin") {
			t.Fatal("wrong role")
		}
	}
	req.PostForm.Set("new_password", "a new test password")
	req.PostForm.Set("confirm_password", "a new test password")
	s.sessions["m"] = session{user: User{ID: "m"}}
	if err := s.changePassword(req, User{ID: "m", Name: "member"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.sessions["m"]; ok {
		t.Fatal("stale member session")
	}
	if _, ok := s.authenticate(ctx, "member", "a new test password"); !ok {
		t.Fatal("new password failed")
	}
	id, err := s.post(ctx, Thread{Title: "A", Topic: "topic"}, Comment{"admin", "body", time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.findThread(ctx, id)
	if err != nil || len(thread.Comments) != 1 {
		t.Fatal(err)
	}
	if _, err = s.post(ctx, thread, Comment{"admin", "reply", time.Now()}); err != nil {
		t.Fatal(err)
	}
	insert("threads", bson.M{"uuid": "t", "url": "old", "document": "doc", "deleted": false, "status": 2, "createdUser": "a"})
	for _, hidden := range []bool{false, true} {
		insert("threadcomments", bson.M{"thread": "t", "type": 0, "hidden": hidden, "content": "comment", "user": "i"})
	}
	archive, err := s.archive(ctx, "", "old")
	if err != nil || len(archive) != 1 || !archive[0].Closed || len(archive[0].Comments) != 1 || archive[0].Comments[0].Author != "익명" {
		t.Fatal("archive privacy", err)
	}
	if _, err = db.Collection("users").UpdateOne(ctx, bson.M{"uuid": "a"}, bson.M{"$set": bson.M{"permissions": bson.A{}}}); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	insert("aclgroupitems", bson.M{"unknown": true})
	if permits(s.rules(ctx), ss.user, "A", "read") {
		t.Fatal("unsupported restriction ignored")
	}
}
