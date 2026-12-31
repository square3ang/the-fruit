package admin

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/crypto/bcrypt"
	"koballwiki/internal/store"
)

func TestACLExpiryAndCeilings(t *testing.T) {
	now := time.Now()
	rule := Event{Kind: "acl", Target: "A", Action: "deny", ACL: &ACLRule{Scope: "document", Action: "read", Condition: "any"}}
	expired := rule
	expired.Until = now
	p := buildACL([]Event{expired, rule}, now)
	if !p.permits(User{}, "A", "read") {
		t.Fatal("expired rule revived prior deny")
	}
	for op := range aclActions {
		// Recovery must stay available without exposing the document.
		if buildACL([]Event{rule}, now).permits(User{Admin: true}, "A", op) != (op == "acl") {
			t.Fatal("incorrect permission during read denial", op)
		}
		r := rule
		r.ACL = &ACLRule{Scope: "document", Action: op, Condition: "any"}
		if buildACL([]Event{r}, now).permits(User{Admin: true}, "A", op) {
			t.Fatal("action deny ignored", op)
		}
	}
	rule.ACL.Action = "edit"
	for _, op := range []string{"move", "delete", "revert"} {
		if buildACL([]Event{rule}, now).permits(User{Admin: true}, "A", op) {
			t.Fatal("edit ceiling ignored", op)
		}
	}
	rule.ACL.Condition = "invalid"
	if buildACL([]Event{rule}, now).permits(User{}, "A", "read") {
		t.Fatal("invalid rule allowed")
	}
	for _, r := range []Event{
		{Kind: "acl", Target: "A", Action: "allow", ACL: &ACLRule{Scope: "document", Action: "read", Condition: "admin"}},
		{Kind: "acl", Target: "문서", Action: "allow", ACL: &ACLRule{Scope: "namespace", Action: "read", Condition: "admin"}},
	} {
		p := buildACL([]Event{r}, now)
		u := User{ID: "1", Admin: true}
		if !p.permits(u, "A", "read") || p.permits(u, "A", "move") {
			t.Fatal("move could publish restricted text")
		}
	}
}

func TestACLConditions(t *testing.T) {
	u := User{ID: "u", Name: "reader"}
	for _, c := range []string{"aged", "author", "contributor", "guest", "member", "developer", "invalid"} {
		for _, not := range []bool{false, true} {
			r := Event{Kind: "acl", Action: "allow", Target: "A", ACL: &ACLRule{Scope: "document", Action: "read", Condition: c, Not: not}}
			p := buildACL([]Event{r}, time.Now())
			if c == "invalid" {
				if p.permits(u, "A", "read") {
					t.Fatal("unknown condition permits access")
				}
				continue
			}
			p.registered = func() (time.Time, error) { return time.Now().Add(-16 * 24 * time.Hour), nil }
			p.contributions = func() (map[string]bool, error) { return map[string]bool{"B": true}, nil }
			match := c == "aged" || c == "contributor" || c == "member"
			if p.permits(u, "A", "read") != (match != not) {
				t.Fatal(c, not)
			}
			p.registered = func() (time.Time, error) { return time.Time{}, nil }
			p.contributions = func() (map[string]bool, error) { return nil, errors.New("unavailable") }
			if (c == "aged" || c == "author" || c == "contributor") && p.permits(u, "A", "read") {
				t.Fatal("unavailable condition failed open", c, not)
			}
		}
	}
	s := New(nil, nil)
	for _, action := range []string{"pause", "resume"} {
		e, err := event("admin", action, "thread", "test", "1")
		if err != nil {
			t.Fatal(err)
		}
		s.audit = append(s.audit, e)
		if active, err := s.active(t.Context(), "close", "thread"); err != nil || active != (action == "pause") {
			t.Fatal(action, err)
		}
	}
}

func TestDeveloperACLMongo(t *testing.T) {
	db := disposableAdminDB(t)
	ctx := t.Context()
	hash, err := bcrypt.GenerateFromPassword([]byte("test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	var page map[string]any
	s := New(db, func(w http.ResponseWriter, r *http.Request, name string, data map[string]any) { page = data })
	t.Setenv("KOBALL_GRANT_ADMIN_IDS", "dev")
	for name, perms := range map[string][]string{"dev": {"developer"}, "admin": {"admin"}, "member": {}, "operator": {"admin", "nsacl", "aclgroup", "grant"}} {
		_, err := db.Collection("users").InsertOne(ctx, bson.M{"type": 1, "uuid": name, "name": name, "permissions": perms, "password": string(hash), "createdAt": time.Now().Add(-16 * 24 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		ss, ok := s.authenticate(ctx, name, "test")
		if !ok {
			t.Fatal(name)
		}
		ss.expires = time.Now().Add(time.Hour)
		s.sessions[name] = ss
	}
	for i := range 6 {
		if _, err := db.Collection("acls").InsertOne(ctx, bson.M{"namespace": "문서", "type": i, "conditionType": 0, "conditionContent": "any", "actionType": 1}); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	s.Register(mux)
	mux.HandleFunc("GET /check/{title}", func(w http.ResponseWriter, r *http.Request) {
		if !s.Allowed(r, r.PathValue("title"), r.URL.Query().Get("op")) {
			w.WriteHeader(403)
		}
	})
	handler := s.Middleware(mux)
	request := func(actor, path string, fields url.Values, want int) {
		t.Helper()
		method := "GET"
		csrf := strings.Repeat("a", 30)
		if fields != nil {
			method = "POST"
			if !fields.Has("csrf") {
				fields.Set("csrf", csrf)
			}
		}
		r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: "__Host-koball_session", Value: actor})
		r.AddCookie(&http.Cookie{Name: "__Host-koball_csrf", Value: csrf})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s %s: %d want %d %s %v", actor, method, path, w.Code, want, w.Body.String(), page["Error"])
		}
	}
	request("dev", "/admin", nil, 200)
	if page["CanGrant"] != false || page["CanHideRevision"] != true || page["CanBatchRevert"] != true {
		t.Fatal("developer capability mismatch")
	}
	for actor, target := range map[string]string{"dev": "member", "operator": "dev"} {
		action := "grant_admin"
		if target == "dev" {
			action = "revoke_admin"
		}
		request(actor, "/admin", url.Values{"action": {action}, "target": {target}, "reason": {"test"}, "current_password": {"test"}}, 200)
		if page["Error"] == "" {
			t.Fatal("role change accepted")
		}
	}
	request("dev", "/admin", url.Values{"action": {"protect"}, "target": {"A"}, "reason": {"test"}}, 303)
	request("member", "/check/A?op=edit", nil, 403)
	request("member", "/check/A?op=edit_request", nil, 200)
	request("dev", "/check/A?op=edit", nil, 200)
	request("member", "/check/B?op=move", nil, 403)
	request("", "/check/B?op=edit", nil, 403)
	acl := url.Values{"scope": {"document"}, "action": {"read"}, "condition": {"group"}, "subject": {"readers"}, "effect": {"allow"}, "reason": {"test"}, "duration": {"1"}}
	request("", "/acl/A", acl, 403)
	request("member", "/acl/A", acl, 403)
	acl.Set("csrf", "invalid")
	request("dev", "/acl/A", acl, 403)
	acl.Del("csrf")
	request("admin", "/acl/A", acl, 303)
	request("", "/acl/A", nil, 404)
	request("dev", "/acl/A", nil, 200)
	if page["CanRead"] != false || page["CanNamespace"] != true || page["CanGroup"] != true {
		t.Fatal("developer recovery UI")
	}
	request("dev", "/check/A?op=read", nil, 403)
	request("member", "/check/A?op=read", nil, 403)
	member := url.Values{"scope": {"membership"}, "group": {"readers"}, "subject": {"member"}, "effect": {"allow"}, "reason": {"test"}}
	request("admin", "/acl/A", member, 403)
	request("admin", "/aclgroup", member, 403)
	request("dev", "/aclgroup", acl, 400)
	request("dev", "/aclgroup", member, 303)
	request("dev", "/aclgroup", nil, 200)
	if len(page["Members"].([]Event)) != 1 {
		t.Fatal("group not listed")
	}
	request("member", "/check/A?op=read", nil, 200)
	request("member", "/check/A?op=edit", nil, 403)
	request("", "/check/B?op=read", nil, 200)
	acl.Set("scope", "namespace")
	acl.Set("condition", "user")
	acl.Set("subject", "member")
	acl.Set("effect", "deny")
	request("admin", "/acl/A", acl, 403)
	request("dev", "/acl/A", acl, 303)
	request("member", "/check/A?op=read", nil, 403)
	request("member", "/check/B?op=read", nil, 403)
	rows, err := s.events(ctx)
	if err != nil || len(rows) != 4 || rows[0].Actor != "dev" || rows[0].Target != "문서" || rows[0].ACL.UserID != "member" || rows[0].Until.IsZero() {
		t.Fatal("ACL audit", err)
	}
	acl.Set("effect", "reset")
	request("operator", "/acl/A", acl, 303)
	request("member", "/check/A?op=read", nil, 200)
	member.Set("effect", "reset")
	request("operator", "/acl/A", member, 303)
	request("member", "/check/A?op=read", nil, 403)
	s.ReadOnly = true
	request("dev", "/acl/A", acl, 403)
	s.ReadOnly = false
	request("dev", "/aclgroup", url.Values{"scope": {"group"}, "group": {"empty"}, "effect": {"allow"}, "reason": {"test"}}, 303)
	request("admin", "/aclgroup", nil, 200)
	if !page["Groups"].(map[string]bool)["empty"] || page["Members"] != nil || page["History"] != nil {
		t.Fatal("read-only group inventory")
	}
	request("dev", "/aclgroup", nil, 200)
	if len(page["History"].([]Event)) != 3 {
		t.Fatal("group history")
	}
	request("dev", "/acl/A", nil, 200)
	if len(page["History"].([]Event)) != 3 {
		t.Fatal("scope history")
	}
	acl.Set("action", "acl")
	acl.Set("effect", "deny")
	acl.Set("condition", "admin")
	acl.Del("subject")
	request("dev", "/acl/A", acl, 303)
	request("admin", "/acl/B", nil, 200)
	if page["CanManage"] != false {
		t.Fatal("ACL change deny ignored")
	}
	request("dev", "/acl/B", nil, 200)
	if page["CanManage"] != true {
		t.Fatal("developer recovery denied")
	}
	for title, id := range map[string]string{"C": "member", "Previous": "different-user"} {
		if _, err := store.New(db).Save(ctx, store.Edit{Title: title, Text: "sample", Author: "member", AuthorID: id}); err != nil {
			t.Fatal(err)
		}
	}
	check := url.Values{"scope": {"document"}, "action": {"read"}, "condition": {"author"}, "effect": {"allow"}, "reason": {"test"}}
	request("dev", "/acl/C", check, 303)
	request("member", "/check/C?op=read", nil, 200)
	request("admin", "/check/C?op=read", nil, 403)
	request("dev", "/acl/Previous", check, 303)
	request("member", "/check/Previous?op=read", nil, 403)
	check.Set("condition", "aged")
	check.Set("not", "1")
	check.Set("effect", "deny")
	request("dev", "/acl/D", check, 303)
	request("member", "/check/D?op=read", nil, 200)
	request("", "/check/D?op=read", nil, 403)
	check.Set("condition", "unknown")
	request("dev", "/acl/D", check, 200)
	if page["Error"] == nil {
		t.Fatal("unknown condition accepted")
	}
	request("admin", "/admin", url.Values{"action": {"block"}, "target": {"dev"}, "reason": {"test"}}, 303)
	request("dev", "/admin", nil, 403)
	request("dev", "/acl/B", acl, 403)
	request("dev", "/check/B?op=edit", nil, 403)
	a, ok := s.account(ctx, "dev")
	if !ok || !slices.Equal(a.Permissions, []string{"developer"}) {
		t.Fatal("permissions changed")
	}
}
