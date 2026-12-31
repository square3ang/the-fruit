package admin

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func (s *Service) talkSince(r *http.Request) (time.Time, error) {
	id := s.User(r).ID
	if s.db == nil {
		s.dataMu.RLock()
		defer s.dataMu.RUnlock()
		return s.readTalk[id], nil
	}
	var row struct{ Seen time.Time }
	err := s.db.Collection("koball_talk_read").FindOne(r.Context(), bson.M{"_id": id}).Decode(&row)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = nil
	}
	return row.Seen, err
}

func (s *Service) TalkUpdates(r *http.Request) bool {
	u := s.User(r)
	title := "사용자:" + u.Name
	if u.ID == "" || !s.Allowed(r, title, "read") {
		return false
	}
	since, err := s.talkSince(r)
	if err != nil {
		return false
	}
	rows, err := s.list(r, talkFilter{title: title, notify: true, since: since, limit: 1})
	return err == nil && len(rows) > 0
}

func (s *Service) notifications(w http.ResponseWriter, r *http.Request) {
	u := s.User(r)
	title := "사용자:" + u.Name
	if u.ID == "" || !s.Allowed(r, title, "read") {
		s.navigationError(w, r, 403, "사용자 토론을 볼 수 없습니다.")
		return
	}
	if !s.valid(w, r) {
		return
	}
	now := time.Now()
	if r.Method == http.MethodPost {
		stamp, err := strconv.ParseInt(r.PostForm.Get("seen"), 10, 64)
		seen := time.Unix(0, stamp)
		if s.ReadOnly || err != nil || stamp <= 0 || seen.After(now) {
			http.Error(w, "확인 시각을 확인해 주세요.", 400)
			return
		}
		if s.db == nil {
			s.dataMu.Lock()
			if s.readTalk == nil {
				s.readTalk = map[string]time.Time{}
			}
			if seen.After(s.readTalk[u.ID]) {
				s.readTalk[u.ID] = seen
			}
			s.dataMu.Unlock()
		} else if _, err := s.db.Collection("koball_talk_read").UpdateOne(r.Context(), bson.M{"_id": u.ID}, bson.M{"$max": bson.M{"seen": seen}}, options.UpdateOne().SetUpsert(true)); err != nil {
			http.Error(w, "읽음 상태를 저장하지 못했습니다.", 503)
			return
		}
		http.Redirect(w, r, "/member/notifications", 303)
		return
	}
	since, err := s.talkSince(r)
	var rows []Thread
	skip := (pageNumber(r) - 1) * managementLimit
	if err == nil {
		rows, err = s.list(r, talkFilter{title: title, notify: true, since: since, limit: skip + managementLimit + 1})
	}
	if err != nil {
		http.Error(w, "토론 알림을 불러오지 못했습니다.", 503)
		return
	}
	page := map[string]any{"Title": title, "Notifications": true, "Seen": now.UnixNano(), "Threads": rows[min(skip, len(rows)):min(skip+managementLimit, len(rows))]}
	pageLinks(r, page, len(rows) > skip+managementLimit)
	s.render(w, r, "discuss", page)
}
