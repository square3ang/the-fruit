package admin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/crypto/bcrypt"
)

func TestManagementHistory(t *testing.T) {
	var page map[string]any
	s := New(nil, func(_ http.ResponseWriter, _ *http.Request, _ string, data map[string]any) { page = data })
	s.audit = []Event{
		{Kind: "block", Action: "block", Target: "old", Actor: "Alice", Reason: "private"},
		{Kind: "block", Action: "block", Target: "revoked", Actor: "Alice"},
		{Kind: "block", Action: "unblock", Target: "revoked", Actor: "Bob"},
		{Kind: "block", Action: "block", Target: "temporary", Actor: "Alice"},
		{Kind: "block", Action: "block", Target: "temporary", Actor: "Bob", Until: time.Now().Add(-time.Minute)},
	}
	for i := range 120 {
		s.audit = append(s.audit, Event{Kind: "protect", Action: "protect", Target: fmt.Sprint(i)})
	}
	s.sessions["admin"] = session{user: User{Admin: true, Name: "tester"}, expires: time.Now().Add(time.Hour)}
	mux := http.NewServeMux()
	s.Register(mux)
	h := s.Middleware(mux)
	get := func(path string, admin bool, want int) {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		if admin {
			r.AddCookie(&http.Cookie{Name: "koball_session", Value: "admin"})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(path, w.Code)
		}
	}
	for _, path := range []string{"/admin/users", "/admin/logins", "/admin/audit", "/admin/active", "/admin/grant", "/member/notifications"} {
		get(path, false, 403)
	}
	get("/admin/audit?kind=protect&page=2", true, 200)
	if page["PrevURL"] != "?kind=protect&page=1" || page["NextURL"] != "?kind=protect&page=3" || page["Audit"].([]Event)[0].Target != "89" {
		t.Fatal("pagination", page)
	}
	get("/admin/active?actor=alice", true, 200)
	if rows := page["Audit"].([]Event); len(rows) != 1 || rows[0].Target != "old" {
		t.Fatal("superseded decision revived", rows)
	}
	get("/BlockHistory?kind=block&q=OLD", false, 200)
	if rows := page["Audit"].([]Event); len(rows) != 1 || rows[0].Reason != "" || s.audit[0].Reason != "private" {
		t.Fatal("public history", rows)
	}
}

func TestManagementMongo(t *testing.T) {
	db := disposableAdminDB(t)
	ctx := t.Context()
	t.Setenv("KOBALL_SIGNUP", "1")
	hash, err := bcrypt.GenerateFromPassword([]byte("test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	var page map[string]any
	var s *Service
	s = New(db, func(_ http.ResponseWriter, r *http.Request, _ string, data map[string]any) {
		s.ApplySettings(r, data)
		page = data
	})
	insert := func(col string, row any) {
		t.Helper()
		if _, err := db.Collection(col).InsertOne(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	for name, perms := range map[string][]string{"dev": {"developer"}, "admin": {"admin"}, "reader": {}} {
		insert("users", bson.M{"name": name, "type": 1, "permissions": perms, "uuid": name, "password": string(hash)})
		ss, ok := s.authenticate(ctx, name, "test")
		if !ok {
			t.Fatal(name)
		}
		ss.expires = time.Now().Add(time.Hour)
		s.sessions[name] = ss
	}
	for _, op := range []int{0, 4, 5} {
		insert("acls", bson.M{"namespace": "사용자", "type": op, "conditionType": 0, "conditionContent": "any", "actionType": 1})
	}
	mux := http.NewServeMux()
	s.Register(mux)
	h := s.Middleware(s.Settings(mux))
	call := func(user, path string, fields url.Values, want int) {
		t.Helper()
		method := "GET"
		token := strings.Repeat("x", 30)
		if fields != nil {
			method = "POST"
			if !fields.Has("csrf") {
				fields.Set("csrf", token)
			}
		}
		r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(fields.Encode()))
		r.AddCookie(&http.Cookie{Name: "__Host-koball_session", Value: user})
		r.AddCookie(&http.Cookie{Name: "__Host-koball_csrf", Value: token})
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d %s", user, path, w.Code, want, w.Body)
		}
	}
	for _, path := range []string{"/developer", "/admin/developer"} {
		for _, user := range []string{"", "reader", "admin"} {
			call(user, path, nil, 403)
		}
		call("dev", path+"?check=1", nil, 200)
		if page["Connected"] != true || len(page["Checks"].(map[string]int64)) != 4 {
			t.Fatal(page)
		}
	}
	call("admin", "/admin/config", nil, 403)
	call("dev", "/admin/config", nil, 200)
	form := url.Values{"version": {"0"}, "reason": {"settings test"}, "disable_upload": {"1"}, "csrf": {"wrong"}}
	for key := range settingLabels {
		form.Set(key, "")
	}
	form.Set("notice", "<test>")
	form.Set("disable_signup", "1")
	call("dev", "/admin/config", form, 403)
	form.Del("csrf")
	call("admin", "/admin/config", form, 403)
	call("dev", "/admin/config", form, 303)
	call("dev", "/admin/config", form, 409)
	call("reader", "/Upload", nil, 403)
	call("reader", "/member/signup", nil, 403)
	for _, path := range []string{"/admin", "/developer"} {
		call("dev", path, nil, 200)
		if page["Signup"] != false || page["SiteNotice"] != "<test>" {
			t.Fatal("stale settings", path)
		}
	}
	call("dev", "/upload", url.Values{}, 403)
	call("dev", "/admin/config", nil, 200)
	if cfg := page["Config"].(siteSettings); cfg.Version != 1 || cfg.Text["notice"] != "<test>" || cfg.Audit.Actor != "dev" {
		t.Fatal("config lost")
	}
	call("dev", "/admin/audit_log?type=6&target=author&query=dev", nil, 200)
	if len(page["Audit"].([]Event)) != 1 {
		t.Fatal("config audit")
	}
	call("dev", "/admin/login_history", url.Values{"username": {"reader"}, "reason": {"test"}, "hidelog": {"1"}}, 200)
	call("", "/BlockHistory?type=4", nil, 200)
	if len(page["Audit"].([]Event)) != 0 {
		t.Fatal("hidden lookup exposed")
	}
	call("dev", "/admin/aclgroup?q=Doc", nil, 303)
	call("admin", "/admin/aclgroup?q=Doc", nil, 403)
	call("admin", "/admin/acl?q=Doc", nil, 303)
	s.sessions["expired"] = session{}
	call("dev", "/developer", url.Values{"action": {"cleanup"}, "csrf": {"wrong"}}, 403)
	if len(s.sessions) != 4 {
		t.Fatal("invalid request modified sessions")
	}
	call("dev", "/developer", url.Values{"action": {"cleanup"}}, 200)
	if len(s.sessions) != 3 {
		t.Fatal("cleanup removed valid sessions")
	}
	call("dev", "/developer", url.Values{"action": {"preview"}, "source": {"<script>bad()</script>"}}, 200)
	if strings.Contains(page["Generated"].(string), "<script>") {
		t.Fatal("unescaped markup")
	}
	call("dev", "/admin/users?kind=developer&q=DE", nil, 200)
	if users := page["Users"].([]member); len(users) != 1 || !users[0].Developer {
		t.Fatal(users)
	}
	call("dev", "/admin/users?q=.*", nil, 200)
	if len(page["Users"].([]member)) != 0 {
		t.Fatal("search interpreted as pattern")
	}
	call("dev", "/admin/users?kind=admin", nil, 200)
	if len(page["Users"].([]member)) != 2 {
		t.Fatal("missing effective administrator")
	}
	id, err := s.post(ctx, Thread{Title: "사용자:reader", Topic: "Topic"}, Comment{"admin", "hello", time.Now().Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	call("reader", "/member/notifications", nil, 200)
	if len(page["Threads"].([]Thread)) != 1 {
		t.Fatal("missing notification")
	}
	call("reader", "/member/notifications", url.Values{"seen": {fmt.Sprint(page["Seen"])}}, 303)
	call("reader", "/member/notifications", nil, 200)
	if len(page["Threads"].([]Thread)) != 0 {
		t.Fatal("read notification")
	}
	insert("koball_audit", Event{Kind: "acl", Action: "deny", Target: "사용자:reader", ACL: &ACLRule{Scope: "document", Action: "create_discuss", Condition: "any"}})
	call("reader", "/discuss/사용자:reader", url.Values{"topic": {"new"}, "text": {"no"}}, 403)
	call("reader", "/thread/"+id, url.Values{"text": {"allowed"}}, 303)
	call("dev", "/admin", url.Values{"target": {id}, "action": {"pause"}, "reason": {"test"}}, 303)
	call("", "/RecentDiscuss?logtype=pause_thread", nil, 200)
	if rows := page["Threads"].([]Thread); len(rows) != 1 || !rows[0].Paused {
		t.Fatal("pause filter")
	}
	call("reader", "/thread/"+id, url.Values{"text": {"no"}}, 403)
	call("dev", "/admin", url.Values{"target": {id}, "action": {"resume"}, "reason": {"test"}}, 303)
	call("reader", "/thread/"+id, url.Values{"text": {"allowed again"}}, 303)
	call("reader", "/contribution/reader/discuss", nil, 200)
	if len(page["Threads"].([]Thread)) != 1 {
		t.Fatal("uuid contribution")
	}
	call("", "/RecentDiscuss?logtype=accepted_editrequest", nil, 303)
	insert("koball_audit", Event{Kind: "close", Action: "close", Target: id})
	call("", "/contribution/author/admin/discussion?state=closed", nil, 200)
	if len(page["Threads"].([]Thread)) != 1 {
		t.Fatal("missing contribution")
	}
	insert("koball_audit", Event{Kind: "comment", Action: "hide_comment", Target: id, Number: 1})
	call("", "/RecentDiscuss?author=admin", nil, 200)
	if len(page["Threads"].([]Thread)) != 0 {
		t.Fatal("hidden contribution")
	}
	insert("koball_audit", Event{Kind: "acl", Action: "deny", Target: "사용자:reader", ACL: &ACLRule{Scope: "document", Condition: "any", Action: "read"}})
	call("dev", "/admin/active", nil, 200)
	if len(page["Audit"].([]Event)) != 0 {
		t.Fatal("restricted thread visible")
	}
	call("dev", "/admin", url.Values{"action": {"reopen"}, "target": {id}, "reason": {"test"}}, 403)
	insert("koball_audit", Event{Kind: "block", Action: "block", Target: "dev"})
	call("dev", "/developer", nil, 403)
	call("dev", "/admin/audit", nil, 403)
}
