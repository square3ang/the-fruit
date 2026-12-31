package admin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"koballwiki/internal/store"
)

type Event struct {
	Kind, Action, Target, Actor, Reason string
	Time, Until                         time.Time
	Logo                                *Logo  `bson:"logo,omitempty"`
	Topic                               string `bson:"topic,omitempty"`
	Number                              int    `bson:"number,omitempty"`
}

func field(v string, max int) bool {
	return v != "" && len(v) <= max && utf8.ValidString(v) && strings.IndexFunc(v, unicode.IsControl) < 0
}

func event(actor, action, target, reason, duration string) (Event, error) {
	e := Event{Actor: actor, Action: action, Target: target, Reason: reason, Time: time.Now().UTC()}
	if !field(target, 1024) || !field(reason, 1000) {
		return Event{}, errors.New("대상과 사유를 한 줄씩 입력해 주세요.")
	}
	switch action {
	case "block", "unblock":
		e.Kind = "block"
	case "protect", "unprotect":
		e.Kind = "protect"
	case "close", "reopen":
		e.Kind = "close"
	case "delete_thread", "restore_thread":
		e.Kind = "thread"
	case "hide_comment", "show_comment":
		e.Kind = "comment"
	case "rename_thread":
		e.Kind = "topic"
	case "hide_revision", "show_revision":
		e.Kind = "revision"
	default:
		return Event{}, errors.New("처리할 작업을 선택해 주세요.")
	}
	if action == e.Kind && duration != "" {
		hours, err := strconv.Atoi(duration)
		if err != nil || hours < 0 || hours > 87600 {
			return Event{}, errors.New("기간은 0~87600시간 사이의 정수로 입력해 주세요. 0은 무기한입니다.")
		}
		if hours > 0 {
			e.Until = e.Time.Add(time.Duration(hours) * time.Hour)
		}
	}
	return e, nil
}

func (s *Service) latest(ctx context.Context, kind, target string) (Event, error) {
	var e Event
	if s.db != nil {
		err := s.db.Collection("koball_audit").FindOne(ctx, bson.M{"kind": kind, "target": target}, options.FindOne().SetSort(bson.D{{Key: "_id", Value: -1}})).Decode(&e)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return Event{}, nil
		}
		if err != nil {
			return Event{}, err
		}
	} else {
		for i := len(s.audit) - 1; i >= 0; i-- {
			if a := s.audit[i]; a.Kind == kind && a.Target == target {
				e = a
				break
			}
		}
	}
	return e, nil
}

// The newest decision replaces all earlier ones, including when it expires.
func (s *Service) active(ctx context.Context, kind, target string) (bool, error) {
	e, err := s.latest(ctx, kind, target)
	return e.Action == kind && (e.Until.IsZero() || time.Now().Before(e.Until)), err
}

func (s *Service) events(ctx context.Context) ([]Event, error) {
	if s.db == nil {
		out := slices.Clone(s.audit[max(0, len(s.audit)-100):])
		slices.Reverse(out)
		return out, nil
	}
	c, err := s.db.Collection("koball_audit").Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "_id", Value: -1}}).SetLimit(100))
	if err != nil {
		return nil, err
	}
	var out []Event
	err = c.All(ctx, &out)
	return out, err
}

func (s *Service) apply(ctx context.Context, e Event) error {
	s.dataMu.Lock()
	defer s.dataMu.Unlock()
	if e.Kind == "block" && e.Target == e.Actor {
		return errors.New("자기 계정은 차단할 수 없습니다.")
	}
	if e.Kind == "block" && s.db != nil {
		if err := s.db.Collection("users").FindOne(ctx, bson.M{"name": e.Target, "type": 1}).Err(); err != nil {
			return errors.New("사용자 이름을 확인해 주세요.")
		}
	}
	switch e.Kind {
	case "revision":
		if s.db == nil || store.New(s.db).CheckRevisionChange(ctx, e.Target, e.Number, e.Action == "hide_revision") != nil {
			return errors.New("문서 이름과 판 번호를 확인하세요. 최신 판과 파일, 이전 엔진에서 숨긴 판은 변경할 수 없습니다.")
		}
	case "close", "thread", "topic", "comment":
		t, err := s.findThread(ctx, e.Target)
		if err != nil {
			return errors.New("토론 주소의 ID를 확인해 주세요.")
		}
		if e.Kind == "topic" && !field(e.Topic, 300) {
			return errors.New("주제를 300바이트 이내로 한 줄에 입력해 주세요.")
		}
		if e.Kind == "comment" && (e.Number < 1 || e.Number > len(t.Comments)) {
			return errors.New("댓글 번호를 확인해 주세요.")
		}
	}
	if s.db == nil {
		s.audit = append(s.audit, e)
		return nil
	}
	if _, err := s.db.Collection("koball_audit").InsertOne(ctx, e); err != nil {
		return errors.New("관리 기록을 저장할 수 없습니다. 처리 내역을 확인해 주세요.")
	}
	return nil
}

func (s *Service) manage(w http.ResponseWriter, r *http.Request) {
	u := s.User(r)
	if !u.Admin {
		http.Error(w, "관리자 권한이 필요합니다.", 403)
		return
	}
	if !s.valid(w, r) {
		return
	}
	fields := r.URL.Query()
	if r.Method == http.MethodPost {
		fields = r.PostForm
	}
	action, target, reason, duration := fields.Get("action"), strings.TrimSpace(fields.Get("target")), strings.TrimSpace(fields.Get("reason")), fields.Get("duration")
	page := map[string]any{"Title": "관리", "Action": action, "Target": target, "Reason": reason, "Duration": duration, "Error": "", "Message": ""}
	canHide := false
	if s.db != nil {
		actor, ok := s.account(r.Context(), u.Name)
		canHide = ok && actor.user() == u && !s.ReadOnly && slices.Contains(actor.Permissions, "hide_revision")
		page["CanHideRevision"] = canHide
		page["CanGrant"] = ok && actor.user() == u && actor.canGrant()
		page["CanBatchRevert"] = ok && actor.user() == u && !s.ReadOnly && slices.Contains(actor.Permissions, "batch_revert")
	}
	if name := strings.TrimSpace(fields.Get("user")); name != "" {
		member, err := s.lookupMember(r.Context(), name)
		if err != nil {
			page["Error"] = "사용자 이름을 확인해 주세요."
		} else {
			page["Member"] = member
		}
	}
	if r.Method == http.MethodPost {
		var e Event
		var err error
		if action == "logo" {
			e, err = logoEvent(u.Name, fields)
		} else if action == "grant_admin" || action == "revoke_admin" {
			e, err = s.changeRole(r, u, action, target, reason)
		} else {
			e, err = event(u.Name, action, target, reason, duration)
			if e.Kind == "topic" {
				e.Topic = strings.TrimSpace(fields.Get("topic"))
			}
			if e.Kind == "revision" && (!canHide || !s.Allowed(r, target, "edit")) {
				http.Error(w, "판 숨김 권한이 필요합니다.", 403)
				return
			}
			if e.Kind == "comment" || e.Kind == "revision" {
				e.Number, _ = strconv.Atoi(fields.Get("number"))
			}
		}
		if err == nil {
			err = s.apply(r.Context(), e)
			if err != nil && e.Kind == "role" {
				err = errors.New("권한은 변경됐지만 관리 기록 목록에 반영하지 못했습니다. 사용자 정보를 확인하세요.")
			}
		}
		if err == nil {
			http.Redirect(w, r, "/admin?saved=1", 303)
			return
		}
		page["Error"] = err.Error()
	} else if fields.Get("saved") == "1" {
		page["Message"] = "처리 내역을 저장했습니다."
	}
	s.dataMu.RLock()
	events, err := s.events(r.Context())
	s.dataMu.RUnlock()
	if err != nil {
		http.Error(w, "관리 기록을 불러오지 못했습니다.", 503)
		return
	}
	page["Audit"] = events
	page["Logins"], err = s.loginHistory(r.Context(), "")
	if err != nil {
		http.Error(w, "로그인 기록을 불러오지 못했습니다.", 503)
		return
	}
	s.render(w, r, "admin", page)
}

func (s *Service) Allowed(r *http.Request, title, action string) bool {
	if !field(title, 1024) || title != strings.TrimSpace(title) {
		return false
	}
	switch action {
	case "move", "delete":
		if !s.User(r).Admin {
			return false
		}
	case "read", "edit", "revert", "discuss":
	default:
		return false
	}
	u := s.User(r)
	if s.db != nil {
		id, _ := r.Context().Value(requestKey{}).(identity)
		if id.rules == nil || !permits(id.rules(), u, title, action) {
			return false
		}
	}
	if action == "read" {
		return true
	}
	s.dataMu.RLock()
	defer s.dataMu.RUnlock()
	if u.Name != "" {
		if blocked, err := s.active(r.Context(), "block", u.Name); err != nil || blocked {
			return false
		}
	}
	protected, err := s.active(r.Context(), "protect", title)
	return err == nil && (!protected || u.Admin)
}

func (s *Service) acl(w http.ResponseWriter, r *http.Request) {
	title := r.PathValue("title")
	if !s.Allowed(r, title, "read") {
		http.NotFound(w, r)
		return
	}
	s.dataMu.RLock()
	protected, err := s.active(r.Context(), "protect", title)
	s.dataMu.RUnlock()
	if err != nil {
		http.Error(w, "보호 상태를 불러올 수 없습니다.", 503)
		return
	}
	s.render(w, r, "acl", map[string]any{"Title": title, "Protected": protected,
		"CanEdit": s.Allowed(r, title, "edit"), "CanDiscuss": s.Allowed(r, title, "discuss")})
}

func (s *Service) blockHistory(w http.ResponseWriter, r *http.Request) {
	s.dataMu.RLock()
	rows, err := s.events(r.Context())
	s.dataMu.RUnlock()
	if err != nil {
		http.Error(w, "차단 내역을 불러올 수 없습니다.", 503)
		return
	}
	rows = slices.DeleteFunc(rows, func(e Event) bool { return e.Kind != "block" })
	for i := range rows {
		rows[i].Reason = ""
	}
	s.render(w, r, "blockHistory", map[string]any{"Title": "차단 내역", "Audit": rows})
}
