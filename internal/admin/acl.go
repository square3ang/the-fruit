package admin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"koballwiki/internal/store"
)

var aclActions = map[string]string{"read": "읽기", "edit": "편집", "move": "이동", "delete": "삭제", "revert": "복원", "create_discuss": "토론 생성", "discuss": "토론 댓글", "edit_request": "편집 요청", "acl": "ACL 변경"}
var aclOrder = []string{"read", "edit", "move", "delete", "create_discuss", "discuss", "edit_request", "acl", "revert"}
var aclConditions = map[string]string{"any": "모두", "guest": "비로그인 사용자", "member": "로그인 사용자", "admin": "관리자", "developer": "개발자", "aged": "가입 후 15일 이상", "author": "문서 기여자", "contributor": "위키 기여자", "owner": "본인 사용자 문서", "user": "특정 사용자", "group": "ACL 그룹"}

type ACLRule struct {
	Scope, Action, Condition, Subject, UserID string
	Not                                       bool `bson:"not,omitempty"`
}

type aclKey struct{ scope, target, action string }
type decisionKey struct {
	target string
	rule   ACLRule
}
type aclPolicy struct {
	rules         map[aclKey][]Event
	members       map[[2]string]bool
	active        []Event
	registered    func() (time.Time, error)
	contributions func() (map[string]bool, error)
}

// The append-only audit is the source of truth. Reduce by decision key before
// filtering expiration, so a reset or temporary replacement never revives a prior rule.
func (s *Service) aclPolicy(ctx context.Context, u User) *aclPolicy {
	var rows []Event
	if s.db == nil {
		s.dataMu.RLock()
		rows = slices.Clone(s.audit)
		s.dataMu.RUnlock()
		slices.Reverse(rows)
	} else {
		cur, err := s.db.Collection("koball_audit").Aggregate(ctx, mongo.Pipeline{
			{{Key: "$match", Value: bson.M{"kind": "acl"}}},
			{{Key: "$sort", Value: bson.M{"_id": -1}}},
			{{Key: "$group", Value: bson.M{"_id": bson.M{"target": "$target", "acl": "$acl"}, "event": bson.M{"$first": "$$ROOT"}}}},
			{{Key: "$replaceRoot", Value: bson.M{"newRoot": "$event"}}},
			{{Key: "$sort", Value: bson.M{"_id": -1}}},
		})
		if err != nil || cur.All(ctx, &rows) != nil {
			return nil
		}
	}
	p := buildACL(rows, time.Now())
	if p != nil && s.db != nil && u.ID != "" {
		p.registered = sync.OnceValues(func() (time.Time, error) {
			var user struct {
				Created time.Time `bson:"createdAt"`
			}
			err := s.db.Collection("users").FindOne(ctx, bson.M{"type": 1, "uuid": u.ID}, options.FindOne().SetProjection(bson.M{"createdAt": 1})).Decode(&user)
			return user.Created, err
		})
		p.contributions = sync.OnceValues(func() (map[string]bool, error) {
			rows, err := store.New(s.db).ContributionsByID(ctx, u.ID)
			if err != nil {
				return nil, err
			}
			titles := map[string]bool{}
			for _, r := range rows {
				if r.AuthorID == u.ID {
					titles[r.Title] = true
				}
			}
			return titles, nil
		})
	}
	return p
}

func buildACL(rows []Event, now time.Time) *aclPolicy {
	p := &aclPolicy{rules: map[aclKey][]Event{}, members: map[[2]string]bool{}}
	seen := map[decisionKey]bool{}
	for _, e := range rows {
		if e.Kind != "acl" {
			continue
		}
		if e.ACL == nil || !field(e.Target, 1024) {
			return nil
		}
		a := *e.ACL
		// The display name is not the identity.
		if a.Condition == "user" {
			a.Subject = ""
		}
		key := decisionKey{e.Target, a}
		if seen[key] {
			continue
		}
		seen[key] = true
		if e.Action == "reset" || (!e.Until.IsZero() && !now.Before(e.Until)) {
			continue
		}
		if e.Action != "allow" && e.Action != "deny" || !a.valid() {
			return nil
		}
		p.active = append(p.active, e)
		if a.Scope == "group" {
			continue
		}
		if a.Scope == "membership" {
			p.members[[2]string{e.Target, a.UserID}] = e.Action == "allow"
		} else {
			k := aclKey{a.Scope, e.Target, a.Action}
			p.rules[k] = append(p.rules[k], e)
		}
	}
	return p
}

func (a ACLRule) valid() bool {
	if a.Scope == "group" {
		return a == (ACLRule{Scope: "group", Action: "group", Condition: "group"})
	}
	if a.Scope == "membership" {
		return !a.Not && a.Action == "membership" && a.Condition == "user" && field(a.UserID, 200)
	}
	if (a.Scope != "document" && a.Scope != "namespace") || aclActions[a.Action] == "" || aclConditions[a.Condition] == "" {
		return false
	}
	switch a.Condition {
	case "user":
		return field(a.UserID, 200)
	case "group":
		return field(a.Subject, 200) && a.UserID == ""
	default:
		return a.Subject == "" && a.UserID == ""
	}
}

// Each scope narrows the legacy grants. Denies take priority; any allow
// entries make that action an allowlist, even for an empty group.
func (p *aclPolicy) permits(u User, title, action string) bool {
	if p == nil {
		return false
	}
	ns, name := store.SplitTitle(title)
	// Moving copies the text to another title without copying its read policy.
	if action == "move" && (len(p.rules[aclKey{"document", title, "read"}]) > 0 || len(p.rules[aclKey{"namespace", ns, "read"}]) > 0) {
		return false
	}
	check := func(op string) bool {
		for _, k := range []aclKey{{"namespace", ns, op}, {"document", title, op}} {
			restricted, allowed := false, false
			for _, e := range p.rules[k] {
				a := e.ACL
				match := false
				switch a.Condition {
				case "any":
					match = true
				case "member":
					match = u.ID != ""
				case "guest":
					match = u.ID == ""
				case "developer":
					match = u.Developer
				case "aged":
					if u.ID != "" {
						if p.registered == nil {
							return false
						}
						created, err := p.registered()
						if err != nil || created.IsZero() {
							return false
						}
						match = !time.Now().Before(created.Add(15 * 24 * time.Hour))
					}
				case "author", "contributor":
					if u.ID != "" {
						if p.contributions == nil {
							return false
						}
						titles, err := p.contributions()
						if err != nil {
							return false
						}
						match = titles[title] || a.Condition == "contributor" && len(titles) > 0
					}
				case "admin":
					match = u.Admin
				case "owner":
					match = u.ID != "" && ns == "사용자" && name == u.Name
				case "user":
					match = u.ID == a.UserID
				case "group":
					match = p.members[[2]string{a.Subject, u.ID}]
				default:
					return false
				}
				if a.Not {
					match = !match
				}
				if e.Action == "allow" {
					restricted = true
					allowed = allowed || match
				} else if match {
					return false
				}
			}
			if restricted && !allowed {
				return false
			}
		}
		return true
	}
	if action == "acl" {
		return u.Admin && (u.Developer || check("acl"))
	}
	if !check("read") {
		return false
	}
	switch action {
	case "read":
		return true
	case "move", "delete", "revert":
		return check("edit") && check(action)
	case "edit_request":
		return check("discuss") && check(action)
	default:
		return check(action)
	}
}

func (s *Service) aclHistory(ctx context.Context, title, ns string) ([]Event, error) {
	filter := bson.M{"kind": "acl", "$or": bson.A{
		bson.M{"acl.scope": "document", "target": title},
		bson.M{"acl.scope": "namespace", "target": ns},
	}}
	if title == "" {
		filter = bson.M{"kind": "acl", "acl.scope": bson.M{"$in": bson.A{"membership", "group"}}}
	}
	var rows []Event
	if s.db != nil {
		cur, err := s.db.Collection("koball_audit").Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "_id", Value: -1}}).SetLimit(50))
		if err != nil {
			return nil, err
		}
		err = cur.All(ctx, &rows)
		return rows, err
	}
	s.dataMu.RLock()
	defer s.dataMu.RUnlock()
	for i := len(s.audit) - 1; i >= 0 && len(rows) < 50; i-- {
		e := s.audit[i]
		if e.ACL == nil {
			continue
		}
		if title == "" && e.ACL.Scope == "membership" || title != "" && (e.ACL.Scope == "document" && e.Target == title || e.ACL.Scope == "namespace" && e.Target == ns) {
			rows = append(rows, e)
		}
	}
	return rows, nil
}

type aclSection struct {
	Label, ID string
	Rules     []Event
	Base      []string
}

func (p *aclPolicy) sections(scope, target string, legacy []rule) []aclSection {
	var out []aclSection
	for i, op := range aclOrder {
		hash := op
		if op == "create_discuss" {
			hash = "create_thread"
		}
		if op == "discuss" {
			hash = "write_thread_comment"
		}
		row := aclSection{Label: aclActions[op], ID: scope + "." + hash, Rules: p.rules[aclKey{scope, target, op}]}
		for _, r := range legacy {
			if r.Namespace != target || r.Type == nil || *r.Type != i || i >= 8 || r.Action != 1 || r.Not || r.Document != nil || r.Condition == nil || *r.Condition != 0 {
				continue
			}
			cond := r.Subject
			if cond == "match_username_and_document_title" {
				cond = "owner"
			}
			if label := aclConditions[cond]; label != "" {
				row.Base = append(row.Base, label)
			}
		}
		out = append(out, row)
	}
	return out
}

func (s *Service) aclEvent(r *http.Request, title string) (Event, error) {
	f := r.PostForm
	a := ACLRule{Scope: f.Get("scope"), Action: f.Get("action"), Condition: f.Get("condition"), Subject: strings.TrimSpace(f.Get("subject"))}
	a.Not = f.Get("not") == "1"
	target := title
	if a.Scope == "namespace" {
		target, _ = store.SplitTitle(title)
	}
	if a.Scope == "membership" || a.Scope == "group" {
		target = strings.TrimSpace(f.Get("group"))
		if !field(target, 200) || f.Get("effect") == "deny" {
			return Event{}, errors.New("그룹 이름과 작업을 확인해 주세요.")
		}
		a.Action, a.Condition = "membership", "user"
		if a.Scope == "group" {
			if title != "" || f.Get("effect") != "allow" {
				return Event{}, errors.New("그룹 만들기를 확인해 주세요.")
			}
			a.Action, a.Condition = "group", "group"
		}
	}
	if a.Condition == "user" {
		if !field(a.Subject, 200) {
			return Event{}, errors.New("사용자 이름을 입력해 주세요.")
		}
		m, err := s.lookupMember(r.Context(), a.Subject)
		if err != nil || m.Name != a.Subject || m.ID == "" {
			return Event{}, errors.New("등록된 사용자 이름을 입력해 주세요.")
		}
		a.UserID = m.ID
	}
	effect := f.Get("effect")
	if !a.valid() || (effect != "allow" && effect != "deny" && effect != "reset") {
		return Event{}, errors.New("범위와 작업, 조건을 확인해 주세요. 특정 사용자와 ACL 그룹에만 이름을 입력하세요.")
	}
	reason := strings.TrimSpace(f.Get("reason"))
	if !field(reason, 1000) {
		return Event{}, errors.New("변경 사유를 1000바이트 이내로 한 줄에 입력하세요.")
	}
	e, err := timedEvent(Event{Kind: "acl", Actor: s.User(r).Name, Target: target, Reason: reason, Time: time.Now().UTC(), Action: effect, ACL: &a}, f.Get("duration"))
	if err != nil {
		return Event{}, err
	}
	if effect == "reset" {
		e.Until = time.Time{}
	}
	e.HideLog = a.Scope == "membership" && f.Get("hidelog") == "1"
	return e, nil
}

func (s *Service) aclGroup(w http.ResponseWriter, r *http.Request) {
	canGroup := s.canOperate(r, "aclgroup")
	if !s.User(r).Admin || r.Method == "POST" && !canGroup {
		s.navigationError(w, r, 403, "ACL 그룹 관리 권한이 필요합니다.")
		return
	}
	if !s.valid(w, r) {
		return
	}
	p := r.Context().Value(requestKey{}).(identity).acl()
	if p == nil {
		http.Error(w, "그룹 정보를 불러올 수 없습니다.", 503)
		return
	}
	page := map[string]any{"Title": "ACL 그룹 관리", "GroupOnly": true, "CanGroup": canGroup, "Saved": r.URL.Query().Get("saved") == "1"}
	if r.Method == "POST" {
		if r.PostForm.Get("scope") != "membership" && r.PostForm.Get("scope") != "group" {
			http.Error(w, "그룹 작업을 확인하세요.", 400)
			return
		}
		e, err := s.aclEvent(r, "")
		if err == nil {
			err = s.apply(r.Context(), e)
		}
		if err == nil {
			http.Redirect(w, r, "/aclgroup?saved=1", 303)
			return
		}
		page["Error"] = err.Error()
	}
	var members []Event
	groups := map[string]bool{}
	for _, e := range p.active {
		if e.ACL.Scope == "membership" || e.ACL.Scope == "group" {
			groups[e.Target] = true
		}
		if e.ACL.Scope == "membership" {
			members = append(members, e)
		}
	}
	page["Groups"] = groups
	if !canGroup {
		s.render(w, r, "acl", page)
		return
	}
	page["Members"] = members
	history, err := s.aclHistory(r.Context(), "", "")
	if err != nil {
		http.Error(w, "그룹 기록을 불러올 수 없습니다.", 503)
		return
	}
	page["History"] = history
	s.render(w, r, "acl", page)
}

func (s *Service) acl(w http.ResponseWriter, r *http.Request) {
	title := r.PathValue("title")
	ns, name := store.SplitTitle(title)
	u := s.User(r)
	canRead := s.Allowed(r, title, "read")
	if !field(title, 1024) || strings.TrimSpace(title) != title || name == "" || !canRead && !u.Admin {
		s.navigationError(w, r, 404, "페이지를 찾을 수 없습니다.")
		return
	}
	if !s.valid(w, r) {
		return
	}
	id := r.Context().Value(requestKey{}).(identity)
	p := id.acl()
	s.dataMu.RLock()
	protected, err := s.active(r.Context(), "protect", title)
	s.dataMu.RUnlock()
	if err != nil || p == nil || s.db != nil && id.rules() == nil {
		http.Error(w, "접근 권한을 불러올 수 없습니다.", 503)
		return
	}
	canManage := !s.ReadOnly && p.permits(u, title, "acl")
	canNamespace := s.canOperate(r, "nsacl")
	canGroup := s.canOperate(r, "aclgroup")
	page := map[string]any{"Title": title, "Namespace": ns, "Protected": protected, "CanRead": canRead,
		"CanManage": canManage, "CanNamespace": canNamespace, "CanGroup": canGroup,
		"Actions": aclActions, "Conditions": aclConditions, "Saved": r.URL.Query().Get("saved") == "1"}
	if r.Method == http.MethodPost {
		scope := r.PostForm.Get("scope")
		if !canManage || scope == "namespace" && !canNamespace || scope == "membership" && !canGroup || r.PostForm.Get("action") == "acl" && !canNamespace {
			http.Error(w, "접근 권한을 변경할 수 없습니다.", 403)
			return
		}
		e, err := s.aclEvent(r, title)
		if err == nil {
			err = s.apply(r.Context(), e)
		}
		if err == nil {
			dest := "/acl/" + url.PathEscape(title) + "?saved=1"
			if scope == "membership" {
				dest += "#groups"
			}
			http.Redirect(w, r, dest, 303)
			return
		}
		page["Error"] = err.Error()
	}
	type access struct {
		Label   string
		Allowed bool
	}
	var list []access
	for _, op := range aclOrder {
		allowed := canRead
		if op != "read" {
			allowed = !s.ReadOnly && u.ID != "" && s.Allowed(r, title, op)
		}
		if op == "acl" {
			allowed = canManage
		}
		list = append(list, access{aclActions[op], allowed})
		if op == "edit" {
			page["CanEdit"] = allowed
		}
		if op == "discuss" {
			page["CanDiscuss"] = allowed
		}
	}
	page["Access"] = list
	var legacy []rule
	if id.rules != nil {
		legacy = id.rules()
	}
	page["DocumentACL"] = p.sections("document", title, nil)
	page["NamespaceACL"] = p.sections("namespace", ns, legacy)
	if u.Admin {
		history, err := s.aclHistory(r.Context(), title, ns)
		if err != nil {
			http.Error(w, "접근 권한 기록을 불러올 수 없습니다.", 503)
			return
		}
		page["History"] = history
	}
	s.render(w, r, "acl", page)
}
