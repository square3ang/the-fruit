package admin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/crypto/bcrypt"
)

func (s *Service) mypage(w http.ResponseWriter, r *http.Request) {
	u := s.User(r)
	if u.ID == "" {
		s.navigationError(w, r, 403, "로그인이 필요합니다.")
		return
	}
	page := map[string]any{"Title": "내 정보", "CanChangePassword": s.db != nil, "Error": ""}
	if r.Method == http.MethodPost {
		if !s.valid(w, r) {
			return
		}
		if err := s.changePassword(r, u); err != nil {
			page["Error"] = err.Error()
		} else {
			s.cookie(w, "session", "", -1)
			s.cookie(w, "csrf", "", -1)
			http.Redirect(w, r, "/member/login", http.StatusSeeOther)
			return
		}
	}
	logins, err := s.loginHistory(r.Context(), u.ID)
	if err != nil {
		http.Error(w, "로그인 기록을 불러오지 못했습니다.", 503)
		return
	}
	page["Logins"] = logins
	s.render(w, r, "mypage", page)
}

func (s *Service) changePassword(r *http.Request, u User) error {
	old, next := r.PostForm.Get("current_password"), r.PostForm.Get("new_password")
	if !utf8.ValidString(next) || utf8.RuneCountInString(next) < 12 || len(next) > 72 || next == old || next != r.PostForm.Get("confirm_password") {
		return errors.New("새 비밀번호와 확인란에 같은 값을 입력하세요. 기존과 다른 12자 이상, 72바이트 이하의 비밀번호를 사용하세요.")
	}
	if s.db == nil || old == "" || len(old) > 72 {
		return errors.New("현재 비밀번호를 확인해 주세요.")
	}
	ctx := r.Context()
	a, ok := s.account(ctx, u.Name)
	if !ok || a.UUID != u.ID || bcrypt.CompareHashAndPassword([]byte(a.Password), []byte(old)) != nil {
		return errors.New("현재 비밀번호를 확인해 주세요.")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(next), 12)
	if err != nil {
		return errors.New("비밀번호를 변경할 수 없습니다.")
	}
	e := Event{Kind: "password", Action: "password", Actor: u.Name, Target: u.Name, Reason: "본인 비밀번호 변경", Time: time.Now().UTC()}
	// Preserve the audit record with the update even on standalone MongoDB.
	result, err := s.db.Collection("users").UpdateOne(ctx, bson.M{"uuid": u.ID, "type": 1, "password": a.Password},
		bson.M{"$set": bson.M{"password": string(hash)}, "$push": bson.M{"koballAccountAudit": e}})
	if err != nil || result.ModifiedCount != 1 {
		return errors.New("비밀번호 변경 결과를 확인할 수 없습니다. 다시 로그인해 주세요.")
	}
	s.revokeSessions(u.ID)
	if err := s.apply(ctx, e); err != nil {
		return errors.New("비밀번호가 변경됐지만 관리 기록 목록에 반영하지 못했습니다. 다시 로그인해 주세요.")
	}
	return nil
}

func (s *Service) revokeSessions(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, session := range s.sessions {
		if session.user.ID == id {
			delete(s.sessions, token)
		}
	}
}

func (s *Service) Starred(r *http.Request, title string) bool {
	id := s.User(r).ID
	if id == "" {
		return false
	}
	if s.db != nil {
		return s.db.Collection("koball_stars").FindOne(r.Context(), starFilter(id, title)).Err() == nil
	}
	s.dataMu.RLock()
	defer s.dataMu.RUnlock()
	return s.stars[id][title]
}

func starFilter(id, title string) bson.M {
	return bson.M{"_id": bson.D{{Key: "user", Value: id}, {Key: "title", Value: title}}}
}

func (s *Service) setStar(ctx context.Context, id, title string, add bool) error {
	if s.db != nil {
		c := s.db.Collection("koball_stars")
		if add {
			_, err := c.UpdateOne(ctx, starFilter(id, title), bson.M{"$set": bson.M{"user": id, "title": title}}, options.UpdateOne().SetUpsert(true))
			return err
		}
		_, err := c.DeleteOne(ctx, starFilter(id, title))
		return err
	}
	s.dataMu.Lock()
	defer s.dataMu.Unlock()
	if s.stars == nil {
		s.stars = make(map[string]map[string]bool)
	}
	if s.stars[id] == nil {
		s.stars[id] = make(map[string]bool)
	}
	if add {
		s.stars[id][title] = true
	} else {
		delete(s.stars[id], title)
	}
	return nil
}

func (s *Service) starTitles(ctx context.Context, id string) ([]string, error) {
	var titles []string
	if s.db != nil {
		cur, err := s.db.Collection("koball_stars").Find(ctx, bson.M{"user": id}, options.Find().SetSort(bson.D{{Key: "title", Value: 1}}).SetLimit(500))
		if err != nil {
			return nil, err
		}
		var rows []struct{ Title string }
		if err := cur.All(ctx, &rows); err != nil {
			return nil, err
		}
		for _, row := range rows {
			titles = append(titles, row.Title)
		}
	} else {
		s.dataMu.RLock()
		defer s.dataMu.RUnlock()
		for title := range s.stars[id] {
			titles = append(titles, title)
		}
		slices.Sort(titles)
	}
	return titles, nil
}

func (s *Service) starred(w http.ResponseWriter, r *http.Request) {
	id := s.User(r).ID
	if id == "" {
		s.navigationError(w, r, 403, "로그인이 필요합니다.")
		return
	}
	if r.Method == http.MethodPost {
		if !s.valid(w, r) {
			return
		}
		title, action := r.PostForm.Get("title"), r.PostForm.Get("action")
		if r.PathValue("title") != "" {
			title = r.PathValue("title")
			action = "star"
			if r.Pattern == "POST /member/unstar/{title...}" {
				action = "unstar"
			}
		}
		if (action != "star" && action != "unstar") || !s.Allowed(r, title, "read") {
			http.Error(w, "문서와 작업을 확인해 주세요.", 400)
			return
		}
		if err := s.setStar(r.Context(), id, title, action == "star"); err != nil {
			http.Error(w, "관심 문서를 저장하지 못했습니다.", 503)
			return
		}
		http.Redirect(w, r, "/member/starred_documents", 303)
		return
	}
	titles, err := s.starTitles(r.Context(), id)
	if err != nil {
		http.Error(w, "관심 문서를 불러오지 못했습니다.", 503)
		return
	}
	titles = slices.DeleteFunc(titles, func(title string) bool { return !s.Allowed(r, title, "read") })
	s.render(w, r, "starred", map[string]any{"Title": "관심 문서", "Titles": titles})
}
