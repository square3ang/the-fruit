package admin

import (
	"fmt"
	"net/http"
	"runtime"
	"runtime/debug"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"koballwiki/internal/markup"
)

var started = time.Now()

func (s *Service) sessionStats(clean bool) (valid, expired int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, ss := range s.sessions {
		if now.Before(ss.expires) {
			valid++
		} else {
			expired++
			if clean {
				delete(s.sessions, k)
			}
		}
	}
	return
}

func (s *Service) developer(w http.ResponseWriter, r *http.Request) {
	u := s.User(r)
	if !u.Admin || !u.Developer {
		s.navigationError(w, r, 403, "개발자 권한이 필요합니다.")
		return
	}
	if !s.valid(w, r) {
		return
	}
	page := map[string]any{"Title": "개발자 도구", "Go": runtime.Version(), "Platform": runtime.GOOS + "/" + runtime.GOARCH,
		"Started": started, "Uptime": time.Since(started).Round(time.Second).String(), "Goroutines": runtime.NumGoroutine(),
		"Signup": s.canSignup(), "CheckedAt": time.Now(), "Mongo": s.db != nil}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				page["Revision"] = setting.Value
			}
		}
	}
	if r.Method == http.MethodPost {
		if s.ReadOnly {
			http.Error(w, "읽기 전용입니다.", 503)
			return
		}
		switch r.PostForm.Get("action") {
		case "cleanup":
			_, n := s.sessionStats(true)
			page["Message"] = fmt.Sprintf("만료된 세션 %d개를 정리했습니다.", n)
		case "preview":
			source := r.PostForm.Get("source")
			if len(source) > 32768 || !utf8.ValidString(source) {
				http.Error(w, "원문은 UTF-8 32 KiB 이내로 입력하세요.", 400)
				return
			}
			result := markup.Render(source, markup.Options{Title: "개발자 미리보기"})
			page["Source"], page["Preview"], page["Generated"] = source, result.HTML, string(result.HTML)
			page["SourceSize"], page["ResultSize"] = len(source), len(result.HTML)
		default:
			http.Error(w, "작업을 확인하세요.", 400)
			return
		}
	}
	page["Sessions"], page["Expired"] = s.sessionStats(false)
	if s.db != nil {
		ctx := r.Context()
		page["Connected"] = s.db.Client().Ping(ctx, nil) == nil
		if r.URL.Query().Get("check") == "1" {
			checks := map[string]int64{}
			for _, check := range []struct {
				label, col string
				filter     bson.M
			}{
				{"이름 또는 UUID 누락 회원", "users", bson.M{"type": 1, "$or": bson.A{bson.M{"name": bson.M{"$in": bson.A{nil, ""}}}, bson.M{"uuid": bson.M{"$in": bson.A{nil, ""}}}}}},
				{"문서 제목 누락", "documents", bson.M{"title": bson.M{"$in": bson.A{nil, ""}}}},
				{"첫 의견 누락 토론", "koball_threads", bson.M{"comments.0": bson.M{"$exists": false}}},
				{"조치명 누락 기록", "koball_audit", bson.M{"action": bson.M{"$in": bson.A{nil, ""}}}},
			} {
				n, err := s.db.Collection(check.col).CountDocuments(ctx, check.filter)
				if err != nil {
					page["Error"] = "일관성 검사를 마치지 못했습니다."
					break
				}
				checks[check.label] = n
			}
			page["Checks"] = checks
		}
	}
	s.render(w, r, "developer", page)
}
