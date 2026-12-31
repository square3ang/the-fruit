package admin

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/crypto/bcrypt"
)

type member struct {
	User
	Blocked     bool
	Permissions []string
}

func (s *Service) CanBatchRevert(r *http.Request) bool {
	return s.canOperate(r, "batch_revert")
}

func (s *Service) CanHideRevision(r *http.Request) bool {
	return s.canOperate(r, "hide_revision")
}

func (s *Service) canOperate(r *http.Request, permission string) bool {
	u := s.User(r)
	if !u.Admin || s.db == nil || s.ReadOnly {
		return false
	}
	a, ok := s.account(r.Context(), u.Name)
	return ok && a.user() == u && (u.Developer || slices.Contains(a.Permissions, permission))
}

func (a account) canGrant() bool {
	return a.UUID != "" && slices.Contains(a.Permissions, "admin") && (slices.Contains(a.Permissions, "grant") ||
		slices.Contains(strings.Split(os.Getenv("KOBALL_GRANT_ADMIN_IDS"), ","), a.UUID))
}

func (s *Service) lookupMember(ctx context.Context, name string) (member, error) {
	var m member
	if s.db == nil {
		if name == "" || name != os.Getenv("KOBALL_ADMIN_USER") {
			return m, errors.New("unknown demo member")
		}
		m.User = User{ID: "demo", Name: name, Admin: true}
	} else {
		var a account
		err := s.db.Collection("users").FindOne(ctx, bson.M{"type": 1, "name": name},
			options.FindOne().SetProjection(bson.M{"uuid": 1, "name": 1, "permissions": 1})).Decode(&a)
		if err != nil {
			return m, err
		}
		m.User = a.user()
		m.Permissions = a.Permissions
	}
	s.dataMu.RLock()
	defer s.dataMu.RUnlock()
	blocked, err := s.active(ctx, "block", name)
	m.Blocked = blocked
	return m, err
}

func (s *Service) changeRole(r *http.Request, u User, action, target, reason string) (Event, error) {
	denied := errors.New("권한과 대상, 현재 비밀번호, 변경 사유를 확인해 주세요.")
	password := r.PostForm.Get("current_password")
	if s.db == nil || !u.Admin || !field(target, 200) || !field(reason, 1000) || password == "" || len(password) > 72 ||
		(action != "grant_admin" && action != "revoke_admin") {
		return Event{}, denied
	}
	ctx := r.Context()
	actor, ok := s.account(ctx, u.Name)
	if !ok || actor.user() != u || !actor.canGrant() || bcrypt.CompareHashAndPassword([]byte(actor.Password), []byte(password)) != nil {
		return Event{}, denied
	}
	a, ok := s.account(ctx, target)
	grant := action == "grant_admin"
	if !ok || a.Name != target || u.ID == a.UUID || a.user().Developer || a.user().Admin == grant {
		return Event{}, denied
	}
	op := "$pull"
	if grant {
		op = "$addToSet"
	}
	e := Event{Kind: "role", Action: action, Actor: u.Name, Target: target, Reason: reason, Time: time.Now().UTC()}
	filter := bson.M{"uuid": a.UUID, "name": target, "type": 1, "permissions": a.Permissions}
	result, err := s.db.Collection("users").UpdateOne(ctx, filter, bson.M{op: bson.M{"permissions": "admin"}, "$push": bson.M{"koballAccountAudit": e}})
	if err != nil || result.ModifiedCount != 1 {
		return Event{}, errors.New("권한 변경 결과를 확인할 수 없습니다. 사용자 정보를 다시 확인하세요.")
	}
	s.revokeSessions(a.UUID)
	return e, nil
}
