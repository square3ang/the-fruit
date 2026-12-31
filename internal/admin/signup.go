package admin

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/crypto/bcrypt"
)

func (s *Service) recordLogin(ctx context.Context, u User) error {
	if s.ReadOnly {
		return nil
	}
	e := Event{Kind: "login", Action: "login", Actor: u.Name, Target: u.ID, Time: time.Now().UTC()}
	if s.db != nil {
		_, err := s.db.Collection("koball_logins").InsertOne(ctx, e)
		return err
	}
	s.dataMu.Lock()
	defer s.dataMu.Unlock()
	s.logins = append(s.logins, e)
	return nil
}

func (s *Service) loginHistory(ctx context.Context, id string) ([]Event, error) {
	var out []Event
	if s.db == nil {
		s.dataMu.RLock()
		defer s.dataMu.RUnlock()
		for i := len(s.logins) - 1; i >= 0 && len(out) < 20; i-- {
			if id == "" || s.logins[i].Target == id {
				out = append(out, s.logins[i])
			}
		}
		return out, nil
	}
	filter := bson.M{}
	if id != "" {
		filter["target"] = id
	}
	cur, err := s.db.Collection("koball_logins").Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "_id", Value: -1}}).SetLimit(20))
	if err != nil {
		return nil, err
	}
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Service) canSignup() bool {
	return !s.ReadOnly && s.db != nil && os.Getenv("KOBALL_SIGNUP") == "1"
}

var signupName = regexp.MustCompile(`^[가-힣A-Za-z0-9_-]{2,32}$`)

func (s *Service) signup(w http.ResponseWriter, r *http.Request) {
	if !s.canSignup() || s.User(r).ID != "" {
		s.navigationError(w, r, 404, "페이지를 찾을 수 없습니다.")
		return
	}
	if !s.valid(w, r) {
		return
	}
	page := map[string]any{"Title": "회원 가입", "Error": ""}
	if r.Method == http.MethodPost {
		if err := s.registerAccount(r); err != nil {
			page["Error"] = err.Error()
		} else {
			http.Redirect(w, r, "/member/login", 303)
			return
		}
	}
	s.render(w, r, "signup", page)
}

func (s *Service) registerAccount(r *http.Request) error {
	name, password := r.PostForm.Get("username"), r.PostForm.Get("password")
	if !signupName.MatchString(name) || name == "익명" || !utf8.ValidString(password) ||
		utf8.RuneCountInString(password) < 12 || len(password) > 72 || password != r.PostForm.Get("confirm_password") {
		return errors.New("사용자 이름과 비밀번호를 확인해 주세요.")
	}
	ctx := r.Context()
	users := s.db.Collection("users")
	match := bson.Regex{Pattern: "^" + regexp.QuoteMeta(name) + "$", Options: "i"}
	if err := users.FindOne(ctx, bson.M{"$or": bson.A{bson.M{"name": match}, bson.M{"email": match}}}, options.FindOne().SetProjection(bson.M{"_id": 1})).Err(); !errors.Is(err, mongo.ErrNoDocuments) {
		return errors.New("사용할 수 없는 이름입니다.")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return errors.New("비밀번호를 처리할 수 없습니다.")
	}
	// The normalized _id prevents duplicate names across concurrent signups.
	_, err = users.InsertOne(ctx, bson.M{"_id": "signup:" + strings.ToLower(name), "uuid": rand.Text(), "type": 1, "name": name,
		"password": string(hash), "permissions": bson.A{}, "createdAt": time.Now().UTC()})
	if err != nil {
		return errors.New("가입할 수 없습니다. 사용자 이름과 가입 상태를 확인하세요.")
	}
	return nil
}
