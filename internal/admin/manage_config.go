package admin

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type settingsKey struct{}
type siteSettings struct {
	Version  int `bson:"_id"`
	Text     map[string]string
	Disabled map[string]bool
	Audit    Event
}

var settingLabels = map[string]string{
	"notice": "전체 공지", "copyright_text": "하단 저작권 안내", "editagree_text": "편집 안내", "delete_document_text": "삭제 안내",
	"terms": "회원 가입 약관", "edit_request_bottom_text": "편집 요청 안내", "file_license_text": "파일 이용 조건", "not_found_text": "없는 문서 안내",
}
var featureLabels = map[string]string{"signup": "회원 가입", "upload": "파일 올리기", "discuss": "새 토론 시작", "new_edit_request": "새 편집 요청"}

func featureFor(path string) string {
	switch {
	case path == "/Upload" || path == "/upload":
		return "upload"
	case path == "/member/signup":
		return "signup"
	case strings.HasPrefix(path, "/discuss/"):
		return "discuss"
	case strings.HasPrefix(path, "/new_edit_request/"):
		return "new_edit_request"
	}
	return ""
}

func (s *Service) Settings(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.db == nil || r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/assets/") {
			next.ServeHTTP(w, r)
			return
		}
		var cfg siteSettings
		err := s.db.Collection("koball_settings").FindOne(r.Context(), bson.M{}, options.FindOne().SetSort(bson.D{{Key: "_id", Value: -1}})).Decode(&cfg)
		if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
			http.Error(w, "위키 설정을 확인할 수 없습니다.", 503)
			return
		}
		if key := featureFor(r.URL.Path); key != "" && cfg.Disabled[key] && (r.Method == "POST" || key != "discuss") {
			http.Error(w, featureLabels[key]+" 기능을 일시 중지했습니다.", 403)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), settingsKey{}, cfg)))
	})
}

func (s *Service) ApplySettings(r *http.Request, data map[string]any) {
	cfg, _ := r.Context().Value(settingsKey{}).(siteSettings)
	data["SiteNotice"] = cfg.Text["notice"]
	data["CopyrightText"] = cfg.Text["copyright_text"]
	if cfg.Disabled["signup"] {
		data["CanSignup"] = false
		data["Signup"] = false
	}
	if cfg.Disabled["discuss"] && strings.HasPrefix(r.URL.Path, "/discuss/") {
		data["CanDiscuss"] = false
	}
	var key string
	switch {
	case strings.HasPrefix(r.URL.Path, "/edit/"):
		key = "editagree_text"
	case strings.HasPrefix(r.URL.Path, "/delete/"):
		key = "delete_document_text"
	case strings.HasPrefix(r.URL.Path, "/new_edit_request/"):
		key = "edit_request_bottom_text"
	case r.URL.Path == "/member/signup":
		key = "terms"
	case r.URL.Path == "/Upload" || r.URL.Path == "/upload":
		key = "file_license_text"
	case strings.HasPrefix(r.URL.Path, "/w/") && data["Missing"] == true:
		key = "not_found_text"
	}
	data["PageNotice"] = cfg.Text[key]
}

func (s *Service) config(w http.ResponseWriter, r *http.Request) {
	u := s.User(r)
	if !u.Admin || !u.Developer || s.db == nil {
		http.Error(w, "개발자 권한이 필요합니다.", 403)
		return
	}
	if !s.valid(w, r) {
		return
	}
	cfg, ok := r.Context().Value(settingsKey{}).(siteSettings)
	if !ok {
		http.Error(w, "설정을 불러오지 못했습니다.", 503)
		return
	}
	if r.Method == "POST" {
		if s.ReadOnly {
			http.Error(w, "읽기 전용입니다.", 503)
			return
		}
		if r.PostForm.Get("version") != strconv.Itoa(cfg.Version) {
			http.Error(w, "다른 변경이 있습니다. 설정을 새로고침해 주세요.", 409)
			return
		}
		reason := strings.TrimSpace(r.PostForm.Get("reason"))
		if !field(reason, 1000) {
			http.Error(w, "변경 사유를 한 줄로 입력해 주세요.", 400)
			return
		}
		next := siteSettings{Version: cfg.Version + 1, Text: map[string]string{}, Disabled: map[string]bool{}, Audit: Event{
			Kind: "config", Action: "config", Target: "위키 설정", Number: cfg.Version + 1, Actor: u.Name, Time: time.Now().UTC(), Reason: reason,
		}}
		for key := range settingLabels {
			value := strings.TrimSpace(r.PostForm.Get(key))
			if !r.PostForm.Has(key) || !utf8.ValidString(value) || len(value) > 4096 || strings.ContainsRune(value, 0) {
				http.Error(w, "각 안내 문구를 4,096바이트 이내로 입력해 주세요.", 400)
				return
			}
			next.Text[key] = value
		}
		for key := range featureLabels {
			next.Disabled[key] = r.PostForm.Get("disable_"+key) == "1"
		}
		// The version key prevents two operators replacing one another's edits.
		_, err := s.db.Collection("koball_settings").InsertOne(r.Context(), next)
		if mongo.IsDuplicateKeyError(err) {
			http.Error(w, "다른 변경이 있습니다. 설정을 새로고침해 주세요.", 409)
			return
		}
		if err != nil {
			http.Error(w, "설정 저장 결과를 새로고침해 확인해 주세요.", 503)
			return
		}
		if s.apply(r.Context(), next.Audit) != nil {
			http.Error(w, "설정은 저장했지만 처리 기록 반영에 실패했습니다.", 503)
			return
		}
		http.Redirect(w, r, "/admin/config?saved=1", 303)
		return
	}
	page := map[string]any{"Title": "위키 설정", "Config": cfg, "Labels": settingLabels, "Features": featureLabels}
	if r.URL.Query().Get("saved") == "1" {
		page["Message"] = "설정을 저장했습니다."
	}
	s.render(w, r, "config", page)
}
