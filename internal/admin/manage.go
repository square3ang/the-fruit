package admin

import (
	"cmp"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const managementLimit = 30

func (s *Service) registerManage(mux *http.ServeMux) {
	mux.HandleFunc("POST /admin/config", s.config)
	mux.HandleFunc("POST /admin/login_history", s.loginLookup)
	for _, path := range []string{"/developer", "/admin/developer"} {
		mux.HandleFunc("GET "+path, s.developer)
		mux.HandleFunc("POST "+path, s.developer)
	}
	for _, route := range []string{"users", "audit", "active", "logins", "threads", "acl", "aclgroup", "grant", "block", "unblock", "block_history", "permissions", "config", "manage_account", "login_history", "audit_log"} {
		mux.HandleFunc("GET /admin/"+route, s.management)
	}
	mux.HandleFunc("GET /member/notifications", s.notifications)
	mux.HandleFunc("POST /member/notifications", s.notifications)
	mux.HandleFunc("GET /contribution/author/{author}/discussion", s.discuss)
	mux.HandleFunc("GET /contribution/{uuid}/discuss", func(w http.ResponseWriter, r *http.Request) {
		name, ok := s.MemberName(r.Context(), r.PathValue("uuid"))
		if !ok {
			s.navigationError(w, r, 404, "페이지를 찾을 수 없습니다.")
			return
		}
		r.SetPathValue("author", name)
		s.discuss(w, r)
	})
}

func (s *Service) canModerate(r *http.Request, e Event) bool {
	if !s.User(r).Admin || s.ReadOnly {
		return false
	}
	return s.visibleEvent(r, e)
}

func (s *Service) visibleEvent(r *http.Request, e Event) bool {
	switch e.Kind {
	case "protect", "revision", "edit_request", "batch_revert":
		return s.Allowed(r, e.Target, "read")
	case "close", "thread", "topic", "comment":
		var t Thread
		var err error
		if s.db != nil {
			err = s.db.Collection("koball_threads").FindOne(r.Context(), bson.M{"_id": e.Target}, options.FindOne().SetProjection(bson.M{"title": 1})).Decode(&t)
		} else {
			s.dataMu.RLock()
			t = s.threads[e.Target]
			s.dataMu.RUnlock()
		}
		return err == nil && s.Allowed(r, t.Title, "read")
	case "acl":
		if e.ACL == nil {
			return false
		}
		switch e.ACL.Scope {
		case "document":
			return s.Allowed(r, e.Target, "read")
		case "membership", "group":
			return s.canOperate(r, "aclgroup")
		case "namespace":
			return true
		}
		return false
	}
	return true
}

func (s *Service) renderDashboard(w http.ResponseWriter, r *http.Request, page map[string]any) {
	audit, err := s.auditRows(r, "dashboard", "", "", "", 0)
	if err != nil {
		http.Error(w, "처리 기록을 불러오지 못했습니다.", 503)
		return
	}
	page["Audit"] = audit[:min(len(audit), 5)]
	logins, err := s.loginHistory(r.Context(), "")
	if err != nil {
		http.Error(w, "로그인 기록을 불러오지 못했습니다.", 503)
		return
	}
	page["Logins"] = logins[:min(len(logins), 5)]
	page["Sessions"], _ = s.sessionStats(false)
	page["Signup"] = s.canSignup()
	page["CheckedAt"] = time.Now()
	if s.db != nil {
		n, err := s.db.Collection("users").CountDocuments(r.Context(), bson.M{"type": 1})
		if err != nil {
			http.Error(w, "회원 수를 불러오지 못했습니다.", 503)
			return
		}
		page["Members"] = n
	}
	s.render(w, r, "admin", page)
}

func (s *Service) blockHistory(w http.ResponseWriter, r *http.Request) {
	s.management(w, r)
}

func pageNumber(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("page"))
	return min(max(n, 1), 1000000)
}

func pageLinks(r *http.Request, page map[string]any, more bool) {
	n := pageNumber(r)
	page["PageNumber"] = n
	query := r.URL.Query()
	if n > 1 {
		query.Set("page", strconv.Itoa(n-1))
		page["PrevURL"] = "?" + query.Encode()
	}
	if more && n < 1000000 {
		query.Set("page", strconv.Itoa(n+1))
		page["NextURL"] = "?" + query.Encode()
	}
}

func (s *Service) management(w http.ResponseWriter, r *http.Request) {
	section := strings.TrimPrefix(r.URL.Path, "/admin/")
	public := r.URL.Path == "/BlockHistory"
	if !public && !s.User(r).Admin {
		s.navigationError(w, r, 403, "관리자 권한이 필요합니다.")
		return
	}
	f := r.URL.Query()
	q := strings.TrimSpace(cmp.Or(f.Get("q"), f.Get("user"), f.Get("username"), f.Get("query"), f.Get("target")))
	kind, actor := f.Get("kind"), strings.TrimSpace(f.Get("actor"))
	if public || section == "audit_log" {
		q = strings.TrimSpace(cmp.Or(f.Get("query"), f.Get("q"), f.Get("user"), f.Get("username")))
		if f.Get("target") == "author" {
			actor, q = q, ""
		}
		if f.Get("type") != "" {
			kind = f.Get("type")
		}
		if kind == "all" {
			kind = ""
		}
		if !public {
			switch kind {
			case "0":
				kind = "namespace"
			case "1":
				kind = "thread"
			case "2":
				kind = "support"
			case "3":
				kind = "create_group"
			case "4":
				kind = "delete_group"
			case "5":
				kind = "role"
			case "6":
				kind = "config"
			case "7":
				kind = "discuss_acl"
			}
		}
	}
	if len(q) > 1024 || len(actor) > 200 || len(kind) > 64 || strings.ContainsRune(q+actor+kind, 0) {
		http.Error(w, "검색 조건을 확인해 주세요.", 400)
		return
	}
	dest := ""
	switch section {
	case "manage_account":
		section = "users"
	case "login_history":
		section = "logins"
	case "audit_log":
		section = "audit"
	case "threads":
		dest = "/RecentDiscuss?" + f.Encode()
	case "config":
		s.config(w, r)
		return
	case "aclgroup":
		if !s.canOperate(r, "aclgroup") {
			s.navigationError(w, r, 403, "ACL 그룹 관리 권한이 필요합니다.")
			return
		}
		dest = "/aclgroup"
	case "acl":
		if q == "" {
			dest = "/admin#acl-search"
		} else if field(q, 1024) && q != "." && q != ".." {
			dest = "/acl/" + url.PathEscape(q)
		} else {
			http.Error(w, "문서 제목을 확인해 주세요.", 400)
			return
		}
	case "grant", "permissions":
		dest = "/admin/users"
		if q != "" {
			dest = "/admin?user=" + url.QueryEscape(q) + "#users"
		}
	case "block", "unblock":
		dest = "/admin?action=" + section + "&target=" + url.QueryEscape(q) + "#action"
	case "block_history":
		section, kind = "audit", "block"
	}
	if dest != "" {
		http.Redirect(w, r, dest, http.StatusSeeOther)
		return
	}
	titles := map[string]string{"users": "회원과 권한", "audit": "처리 기록", "active": "현재 적용 중인 조치", "logins": "로그인 기록", "/BlockHistory": "차단 내역"}
	page := map[string]any{"Title": titles[section], "Section": section, "Query": q, "Actor": actor, "Kind": kind}
	switch section {
	case "users":
		page["Filters"] = map[string]string{"admin": "관리자 (개발자 포함)", "developer": "developer", "grant": "grant", "nsacl": "nsacl", "aclgroup": "aclgroup", "hide_revision": "hide_revision", "batch_revert": "batch_revert"}
	case "audit":
		page["Filters"] = map[string]string{"block": "차단", "protect": "문서 보호", "close": "토론 중지·종료", "topic": "토론 제목", "thread": "토론 삭제", "comment": "의견 숨김", "role": "권한 변경", "revision": "판 숨김", "acl": "접근 권한", "logo": "로고", "password": "비밀번호 변경", "edit_request": "편집 요청", "batch_revert": "일괄 되돌리기"}
		filters := page["Filters"].(map[string]string)
		filters["config"], filters["namespace"], filters["discuss_acl"], filters["login_view"] = "위키 설정", "이름공간 ACL", "토론 ACL", "로그인 기록 조회"
		filters["create_group"] = "ACL 그룹 생성"
	case "active":
		page["Filters"] = map[string]string{"block": "차단", "protect": "문서 보호", "close": "토론 종료"}
	case "/BlockHistory":
		page["Filters"] = map[string]string{"block": "차단", "unblock": "해제", "0": "ACL 그룹 등록", "1": "ACL 그룹 제거", "2": "권한 설정", "3": "일괄 되돌리기", "4": "로그인 기록 조회"}
	}
	skip := (pageNumber(r) - 1) * managementLimit
	view := "manage"
	if section == "users" {
		members, err := s.memberRows(r, q, kind, skip)
		if err != nil {
			http.Error(w, "회원 목록을 불러오지 못했습니다.", 503)
			return
		}
		pageLinks(r, page, len(members) > managementLimit)
		page["Users"] = members[:min(len(members), managementLimit)]
	} else {
		rows, err := s.auditRows(r, section, q, actor, kind, skip)
		if err != nil {
			http.Error(w, "기록을 불러오지 못했습니다.", 503)
			return
		}
		pageLinks(r, page, len(rows) > managementLimit)
		page["Audit"] = rows[:min(len(rows), managementLimit)]
		if public {
			view = "blockHistory"
		}
	}
	s.render(w, r, view, page)
}

func (s *Service) memberRows(r *http.Request, q, role string, skip int) ([]member, error) {
	if s.db == nil {
		u := s.User(r)
		if skip == 0 && (role == "" || role == "admin") && strings.Contains(strings.ToLower(u.Name), strings.ToLower(q)) {
			return []member{{User: u, Permissions: []string{"admin"}}}, nil
		}
		return nil, nil
	}
	filter := bson.M{"type": 1, "name": bson.Regex{Pattern: regexp.QuoteMeta(q), Options: "i"}}
	if role == "admin" {
		filter["permissions"] = bson.M{"$in": bson.A{"admin", "developer"}}
	} else if role != "" {
		filter["permissions"] = role
	}
	ctx := r.Context()
	cur, err := s.db.Collection("users").Find(ctx, filter, options.Find().SetProjection(bson.M{"name": 1, "permissions": 1}).SetSort(bson.D{{Key: "name", Value: 1}, {Key: "_id", Value: 1}}).SetSkip(int64(skip)).SetLimit(managementLimit+1))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []member
	for cur.Next(ctx) {
		var a account
		if err := cur.Decode(&a); err != nil {
			return nil, err
		}
		blocked, err := s.active(ctx, "block", a.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, member{User: a.user(), Permissions: a.Permissions, Blocked: blocked})
	}
	return out, cur.Err()
}

func (s *Service) auditRows(r *http.Request, section, q, actor, kind string, skip int) ([]Event, error) {
	ctx := r.Context()
	active, public := section == "active", section == "/BlockHistory"
	var rows []Event
	seen := map[[2]string]bool{}
	now := time.Now()
	accept := func(e Event) bool {
		if public {
			if e.HideLog {
				return false
			}
			code := e.Action
			switch e.Kind {
			case "block":
			case "acl":
				if e.ACL == nil || e.ACL.Scope != "membership" {
					return false
				}
				code = "1"
				if e.Action == "allow" {
					code = "0"
				}
				e.Target = ""
			case "role":
				code = "2"
				e.Target = ""
			case "batch_revert":
				if !s.Allowed(r, e.Target, "read") {
					return false
				}
				code = "3"
			case "login_view":
				code = "4"
				e.Target = ""
			default:
				return false
			}
			if kind != "" && code != kind {
				return false
			}
			e = Event{Actor: e.Actor, Target: e.Target, Kind: e.Kind, Action: code, Time: e.Time, Until: e.Until}
		} else if kind == "create_group" {
			if e.Kind != "acl" || e.ACL == nil || e.ACL.Scope != "group" {
				return false
			}
		} else if kind == "namespace" {
			if e.Kind != "acl" || e.ACL == nil || e.ACL.Scope != "namespace" {
				return false
			}
		} else if kind == "discuss_acl" {
			if e.Kind != "acl" || e.ACL == nil || e.ACL.Action != "discuss" && e.ACL.Action != "create_discuss" {
				return false
			}
		} else if kind != "" && kind != e.Kind {
			return false
		}
		if active {
			key := [2]string{e.Kind, e.Target}
			if !slices.Contains([]string{"block", "protect", "close"}, e.Kind) || seen[key] {
				return false
			}
			// Resolve the latest decision before filtering by operator or expiry.
			seen[key] = true
			if (e.Kind != e.Action && e.Action != "pause") || !e.Until.IsZero() && !now.Before(e.Until) {
				return false
			}
		}
		if section == "logins" {
			e.Target = ""
		}
		text := e.Target
		if section == "logins" {
			text = e.Actor
		}
		if !strings.Contains(strings.ToLower(text), strings.ToLower(q)) || !strings.Contains(strings.ToLower(e.Actor), strings.ToLower(actor)) || !public && !s.visibleEvent(r, e) {
			return false
		}
		if skip > 0 {
			skip--
			return false
		}
		rows = append(rows, e)
		return len(rows) > managementLimit || section == "dashboard" && len(rows) >= 5
	}
	if s.db == nil {
		s.dataMu.RLock()
		src := s.audit
		if section == "logins" {
			src = s.logins
		}
		src = slices.Clone(src)
		s.dataMu.RUnlock()
		for i := len(src) - 1; i >= 0; i-- {
			if accept(src[i]) {
				break
			}
		}
		return rows, nil
	}
	filter := bson.M{}
	col := "koball_audit"
	switch {
	case public:
		filter["kind"] = bson.M{"$in": bson.A{"block", "acl", "role", "batch_revert", "login_view"}}
	case active:
		filter["kind"] = bson.M{"$in": bson.A{"block", "protect", "close"}}
	case section == "logins":
		col = "koball_logins"
	case kind == "namespace" || kind == "discuss_acl" || kind == "create_group":
		filter["kind"] = "acl"
	case kind != "":
		filter["kind"] = kind
	}
	if q != "" {
		key := "target"
		if section == "logins" {
			key = "actor"
		}
		filter[key] = bson.Regex{Pattern: regexp.QuoteMeta(q), Options: "i"}
	}
	cur, err := s.db.Collection(col).Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "_id", Value: -1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	for cur.Next(ctx) {
		var e Event
		if err := cur.Decode(&e); err != nil {
			return nil, err
		}
		if accept(e) {
			break
		}
	}
	return rows, cur.Err()
}

func (s *Service) loginLookup(w http.ResponseWriter, r *http.Request) {
	u := s.User(r)
	if !u.Admin || !u.Developer || s.ReadOnly || s.db == nil {
		http.Error(w, "개발자 권한이 필요합니다.", 403)
		return
	}
	if !s.valid(w, r) {
		return
	}
	name, reason := strings.TrimSpace(r.PostForm.Get("username")), strings.TrimSpace(r.PostForm.Get("reason"))
	if !field(name, 200) || !field(reason, 1000) {
		http.Error(w, "대상과 조회 사유를 확인하세요.", 400)
		return
	}
	target, err := s.lookupMember(r.Context(), name)
	if err != nil || target.ID == "" {
		http.Error(w, "회원을 찾을 수 없습니다.", 404)
		return
	}
	e := Event{Kind: "login_view", Action: "login_view", Target: target.Name, Actor: u.Name, Time: time.Now().UTC(), Reason: reason, HideLog: r.PostForm.Get("hidelog") == "1"}
	if s.apply(r.Context(), e) != nil {
		http.Error(w, "조회 기록을 저장하지 못했습니다.", 503)
		return
	}
	rows, err := s.loginHistory(r.Context(), target.ID)
	if err != nil {
		http.Error(w, "로그인 기록을 불러오지 못했습니다.", 503)
		return
	}
	s.render(w, r, "manage", map[string]any{"Title": target.Name + "의 최근 로그인 20건", "Section": "logins", "Logins": rows, "Query": target.Name})
}
