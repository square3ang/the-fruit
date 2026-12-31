// Package admin handles identity, access checks, moderation and discussions.
package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"golang.org/x/crypto/bcrypt"
)

type Render func(http.ResponseWriter, *http.Request, string, map[string]any)

type User struct {
	ID, Name         string
	Admin, Developer bool
}

type session struct {
	user     User
	expires  time.Time
	password [32]byte
}

type Service struct {
	ReadOnly    bool
	RenderError func(http.ResponseWriter, *http.Request, int, string)
	db          *mongo.Database
	render      Render
	prefix      string
	mu          sync.Mutex
	sessions    map[string]session
	window      time.Time
	attempts    int
	writes      map[string]int
	writeWindow time.Time
	dataMu      sync.RWMutex
	audit       []Event
	logins      []Event
	threads     map[string]Thread
	readTalk    map[string]time.Time
	stars       map[string]map[string]bool
}

func New(db *mongo.Database, render Render) *Service {
	s := &Service{db: db, render: render, sessions: make(map[string]session), threads: make(map[string]Thread)}
	if db != nil {
		s.prefix = "__Host-"
	}
	return s
}

func (s *Service) Register(mux *http.ServeMux) {
	s.registerManage(mux)
	for path, handle := range map[string]http.HandlerFunc{
		"/member/login": s.login, "/admin": s.manage,
		"/member/mypage": s.mypage, "/member/starred_documents": s.starred,
		"/member/signup":      s.signup,
		"/aclgroup":           s.aclGroup,
		"/discuss/{title...}": s.discuss, "/thread/{id}": s.thread,
	} {
		mux.HandleFunc("GET "+path, handle)
		mux.HandleFunc("POST "+path, handle)
	}
	mux.HandleFunc("POST /member/logout", s.logout)
	mux.HandleFunc("GET /RecentDiscuss", s.discuss)
	mux.HandleFunc("GET /BlockHistory", s.blockHistory)
	mux.HandleFunc("GET /acl/{title...}", s.acl)
	mux.HandleFunc("POST /acl/{title...}", s.acl)
	mux.HandleFunc("POST /member/star/{title...}", s.starred)
	mux.HandleFunc("POST /member/unstar/{title...}", s.starred)
}

type requestKey struct{}
type identity struct {
	user  User
	csrf  string
	rules func() []rule
	acl   func() *aclPolicy
}

func (s *Service) cookie(w http.ResponseWriter, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: s.prefix + "koball_" + name, Value: value, Path: "/", Secure: s.db != nil, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: age})
}

func (s *Service) sessionID(r *http.Request) string {
	if c, err := r.Cookie(s.prefix + "koball_session"); err == nil {
		return c.Value
	}
	return ""
}

func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var id identity
		id.acl = sync.OnceValue(func() *aclPolicy { return s.aclPolicy(r.Context(), id.user) })
		if s.db != nil {
			id.rules = sync.OnceValue(func() []rule { return s.rules(r.Context()) })
		}
		if c, err := r.Cookie(s.prefix + "koball_csrf"); err == nil && len(c.Value) >= 26 {
			id.csrf = c.Value
		} else if r.Method == http.MethodGet {
			id.csrf = rand.Text()
			s.cookie(w, "csrf", id.csrf, 0)
		}
		if token := s.sessionID(r); token != "" {
			s.mu.Lock()
			ss := s.sessions[token]
			s.mu.Unlock()
			if time.Now().Before(ss.expires) {
				id.user = ss.user
				if s.db != nil {
					a, ok := s.account(r.Context(), ss.user.Name)
					if !ok || a.user() != ss.user || sha256.Sum256([]byte(a.Password)) != ss.password {
						id.user = User{}
					} else {
						id.user = a.user()
						if blocked, err := s.active(r.Context(), "block", id.user.Name); blocked || err != nil {
							id.user.Admin = false
							id.user.Developer = false
						}
					}
				}
			}
		}
		if r.Method == http.MethodPost && r.URL.Path != "/member/logout" && r.URL.Path != "/member/login" {
			s.mu.Lock()
			if now := time.Now(); !now.Before(s.writeWindow) {
				s.writeWindow = now.Add(time.Minute)
				s.writes = map[string]int{}
			}
			s.writes[id.user.ID]++
			over := s.writes[id.user.ID] > 60
			s.mu.Unlock()
			if over {
				w.Header().Set("Retry-After", "60")
				http.Error(w, "요청이 많습니다. 1분 후 다시 시도해 주세요.", 429)
				return
			}
		}
		w.Header().Set("Cache-Control", "private, no-store")
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, id)))
	}))
}

func (s *Service) User(r *http.Request) User {
	id, _ := r.Context().Value(requestKey{}).(identity)
	return id.user
}

func (s *Service) CSRF(r *http.Request) string {
	id, _ := r.Context().Value(requestKey{}).(identity)
	return id.csrf
}

func (s *Service) ValidCSRF(r *http.Request) bool {
	want := s.CSRF(r)
	return r.Method == http.MethodPost && want != "" && r.ParseForm() == nil && subtle.ConstantTimeCompare([]byte(want), []byte(r.PostForm.Get("csrf"))) == 1
}

func (s *Service) valid(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if s.ValidCSRF(r) {
		return true
	}
	http.Error(w, "요청을 확인할 수 없습니다. 새로고침 후 다시 시도해 주세요.", http.StatusForbidden)
	return false
}

func redirectPath(raw string) string {
	u, err := url.ParseRequestURI(raw)
	if err != nil || !field(raw, 4096) || !strings.HasPrefix(raw, "/") ||
		strings.HasPrefix(u.Path, "//") || strings.Contains(u.Path, `\`) || !field(u.Path, 4096) {
		return "/"
	}
	return raw
}

func (s *Service) login(w http.ResponseWriter, r *http.Request) {
	if !s.valid(w, r) {
		return
	}
	dest := redirectPath(r.FormValue("redirect"))
	page := map[string]any{"Title": "로그인", "Error": "", "Redirect": dest, "CanSignup": s.canSignup()}
	if r.Method == http.MethodPost {
		now := time.Now()
		s.mu.Lock()
		if !now.Before(s.window) {
			s.window = now.Add(time.Minute)
			s.attempts = 0
			maps.DeleteFunc(s.sessions, func(_ string, v session) bool { return !now.Before(v.expires) })
		}
		s.attempts++
		over := s.attempts > 30
		s.mu.Unlock()
		if over {
			w.Header().Set("Retry-After", "60")
			http.Error(w, "로그인 요청이 많습니다. 1분 후 다시 시도해 주세요.", 429)
			return
		}
		name, password := r.PostForm.Get("username"), r.PostForm.Get("password")
		if name == "" {
			name = r.PostForm.Get("email")
		}
		if ss, ok := s.authenticate(r.Context(), name, password); ok {
			if err := s.recordLogin(r.Context(), ss.user); err != nil {
				http.Error(w, "로그인 기록을 저장하지 못했습니다.", 503)
				return
			}
			token := rand.Text()
			s.mu.Lock()
			delete(s.sessions, s.sessionID(r))
			ss.expires = now.Add(12 * time.Hour)
			s.sessions[token] = ss
			s.mu.Unlock()
			s.cookie(w, "session", token, 12*3600)
			s.cookie(w, "csrf", rand.Text(), 0)
			http.Redirect(w, r, dest, http.StatusSeeOther)
			return
		}
		page["Error"] = "계정 정보를 확인해 주세요."
	}
	s.render(w, r, "login", page)
}

func (s *Service) authenticate(ctx context.Context, name, password string) (session, bool) {
	if name == "" || len(name) > 200 || password == "" || len(password) > 72 {
		return session{}, false
	}
	if s.db == nil && name == os.Getenv("KOBALL_ADMIN_USER") && bcrypt.CompareHashAndPassword([]byte(os.Getenv("KOBALL_ADMIN_HASH")), []byte(password)) == nil {
		return session{user: User{ID: "demo", Name: name, Admin: true}}, true
	}
	if s.db != nil {
		a, ok := s.account(ctx, name)
		if ok && bcrypt.CompareHashAndPassword([]byte(a.Password), []byte(password)) == nil {
			return session{user: a.user(), password: sha256.Sum256([]byte(a.Password))}, true
		}
	}
	return session{}, false
}

func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	if !s.valid(w, r) {
		return
	}
	s.mu.Lock()
	delete(s.sessions, s.sessionID(r))
	s.mu.Unlock()
	s.cookie(w, "session", "", -1)
	s.cookie(w, "csrf", "", -1)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
