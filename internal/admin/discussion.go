package admin

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type Comment struct {
	Author, Text string
	Time         time.Time
}

type visibleComment struct {
	Comment
	Number int
	Hidden bool
}

type Thread struct {
	ID                   string `bson:"_id"`
	Title, Topic, Author string
	Time, Updated        time.Time
	Closed               bool `bson:"-"`
	Archived             bool `bson:"-"`
	Deleted              bool `bson:"-"`
	Request              bool `bson:"-"`
	Comments             []Comment
}

const threadLimit = 500

// Replay moderation without changing the original post or losing hidden text.
func (s *Service) moderate(ctx context.Context, t *Thread) ([]visibleComment, error) {
	t.Request = t.Topic == "편집 요청"
	comments := make([]visibleComment, len(t.Comments))
	for i, c := range t.Comments {
		comments[i] = visibleComment{Comment: c, Number: i + 1}
	}
	apply := func(e Event) {
		switch e.Kind {
		case "close":
			t.Closed = e.Action == "close" && (e.Until.IsZero() || time.Now().Before(e.Until))
		case "thread":
			t.Deleted = e.Action == "delete_thread"
		case "topic":
			t.Topic = e.Topic
		case "comment":
			if e.Number > 0 && e.Number <= len(comments) {
				comments[e.Number-1].Hidden = e.Action == "hide_comment"
			}
		}
	}
	if s.db == nil {
		for _, e := range s.audit {
			if e.Target == t.ID {
				apply(e)
			}
		}
	} else {
		filter := bson.M{"target": t.ID, "kind": bson.M{"$in": bson.A{"close", "thread", "topic", "comment"}}}
		cur, err := s.db.Collection("koball_audit").Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
		if err != nil {
			return nil, err
		}
		defer cur.Close(ctx)
		for cur.Next(ctx) {
			var e Event
			if err := cur.Decode(&e); err != nil {
				return nil, err
			}
			apply(e)
		}
		if err := cur.Err(); err != nil {
			return nil, err
		}
	}
	for i := range comments {
		if comments[i].Hidden {
			comments[i].Comment = Comment{Time: comments[i].Time}
			t.Comments[i] = comments[i].Comment
		}
	}
	return comments, nil
}

func (s *Service) findThread(ctx context.Context, id string) (Thread, error) {
	var t Thread
	if s.db != nil {
		err := s.db.Collection("koball_threads").FindOne(ctx, bson.M{"_id": id}).Decode(&t)
		return t, err
	}
	t, ok := s.threads[id]
	if !ok {
		return t, mongo.ErrNoDocuments
	}
	t.Comments = slices.Clone(t.Comments)
	return t, nil
}

func (s *Service) list(ctx context.Context, title string) ([]Thread, error) {
	s.dataMu.RLock()
	defer s.dataMu.RUnlock()
	var out []Thread
	if s.db == nil {
		for _, t := range s.threads {
			if title == "" || t.Title == title {
				t.Comments = nil
				out = append(out, t)
			}
		}
	} else {
		filter := bson.M{}
		if title != "" {
			filter["title"] = title
		}
		c, err := s.db.Collection("koball_threads").Find(ctx, filter, options.Find().SetProjection(bson.M{"comments": 0}).SetSort(bson.D{{Key: "updated", Value: -1}}).SetLimit(100))
		if err != nil {
			return nil, err
		}
		if err = c.All(ctx, &out); err != nil {
			return nil, err
		}
	}
	for i := range out {
		_, err := s.moderate(ctx, &out[i])
		if err != nil {
			return nil, err
		}
	}
	if s.db != nil {
		archived, err := s.archive(ctx, title, "")
		if err != nil {
			return nil, err
		}
		out = append(out, archived...)
	}
	slices.SortFunc(out, func(a, b Thread) int { return b.Updated.Compare(a.Updated) })
	return out[:min(100, len(out))], nil
}

func (s *Service) post(ctx context.Context, t Thread, c Comment) (string, error) {
	s.dataMu.Lock()
	defer s.dataMu.Unlock()
	if c.Text == "" || len(c.Text) > 16000 || !utf8.ValidString(c.Text) {
		return "", errors.New("내용을 16,000바이트 이내로 입력해 주세요.")
	}
	if t.ID == "" {
		if !field(t.Topic, 300) {
			return "", errors.New("주제를 300바이트 이내로 한 줄에 입력해 주세요.")
		}
		t.ID = rand.Text()
		t.Time, t.Updated, t.Author = c.Time, c.Time, c.Author
		t.Comments = []Comment{c}
		if s.db == nil {
			s.threads[t.ID] = t
		} else if _, err := s.db.Collection("koball_threads").InsertOne(ctx, t); err != nil {
			return "", errors.New("토론을 저장하지 못했습니다.")
		}
	} else {
		if closed, err := s.active(ctx, "close", t.ID); err != nil || closed {
			return "", errors.New("토론 상태를 확인해 주세요.")
		}
		if e, err := s.latest(ctx, "thread", t.ID); err != nil || e.Action == "delete_thread" {
			return "", errors.New("삭제된 토론에 댓글을 달 수 없습니다.")
		}
		if s.db == nil {
			t = s.threads[t.ID]
			if len(t.Comments) >= threadLimit {
				return "", errors.New("새 토론을 시작해 주세요.")
			}
			t.Updated = c.Time
			t.Comments = append(t.Comments, c)
			s.threads[t.ID] = t
		} else {
			res, err := s.db.Collection("koball_threads").UpdateOne(ctx, bson.M{"_id": t.ID, "comments.499": bson.M{"$exists": false}}, bson.M{"$push": bson.M{"comments": c}, "$set": bson.M{"updated": c.Time}})
			if err != nil || res.MatchedCount != 1 {
				return "", errors.New("댓글을 저장하지 못했습니다. 토론 상태를 확인해 주세요.")
			}
		}
	}
	return t.ID, nil
}

func (s *Service) submit(w http.ResponseWriter, r *http.Request, t Thread, can bool, page map[string]any) bool {
	if r.Method != http.MethodPost {
		return false
	}
	if !can {
		http.Error(w, "이 토론에 참여할 수 없습니다.", 403)
		return true
	}
	if !s.valid(w, r) {
		return true
	}
	text := strings.TrimSpace(r.PostForm.Get("text"))
	if t.ID == "" {
		t.Topic = strings.TrimSpace(r.PostForm.Get("topic"))
	}
	id, err := s.post(r.Context(), t, Comment{cmp.Or(s.User(r).Name, "익명"), text, time.Now().UTC()})
	if err != nil {
		page["Error"], page["Topic"], page["Text"] = err.Error(), t.Topic, text
		return false
	}
	http.Redirect(w, r, "/thread/"+id, 303)
	return true
}

func (s *Service) discuss(w http.ResponseWriter, r *http.Request) {
	title := r.PathValue("title")
	recent := r.URL.Path == "/RecentDiscuss"
	if !recent && !s.Allowed(r, title, "read") {
		http.NotFound(w, r)
		return
	}
	can := !recent && s.Allowed(r, title, "discuss")
	page := map[string]any{"Title": cmp.Or(title, "최근 토론"), "RecentDiscuss": recent, "CanDiscuss": can, "Error": "", "Text": "", "Topic": ""}
	if s.submit(w, r, Thread{Title: title}, can, page) {
		return
	}
	threads, err := s.list(r.Context(), title)
	if err != nil {
		http.Error(w, "토론을 불러오지 못했습니다.", 503)
		return
	}
	if recent {
		threads = slices.DeleteFunc(threads, func(t Thread) bool { return !s.Allowed(r, t.Title, "read") })
	}
	if !s.User(r).Admin {
		threads = slices.DeleteFunc(threads, func(t Thread) bool { return t.Deleted })
	}
	page["Threads"] = threads
	s.render(w, r, "discuss", page)
}

func (s *Service) thread(w http.ResponseWriter, r *http.Request) {
	s.dataMu.RLock()
	t, err := s.findThread(r.Context(), r.PathValue("id"))
	var comments []visibleComment
	if err == nil {
		comments, err = s.moderate(r.Context(), &t)
	}
	s.dataMu.RUnlock()
	if s.db != nil && errors.Is(err, mongo.ErrNoDocuments) {
		rows, e := s.archive(r.Context(), "", r.PathValue("id"))
		if e == nil && len(rows) == 1 {
			t, err = rows[0], nil
			for i, c := range t.Comments {
				comments = append(comments, visibleComment{Comment: c, Number: i + 1})
			}
		}
	}
	if err != nil || (t.Deleted && !s.User(r).Admin) || !s.Allowed(r, t.Title, "read") {
		http.NotFound(w, r)
		return
	}
	can := !t.Deleted && !t.Closed && len(t.Comments) < threadLimit && s.Allowed(r, t.Title, "discuss")
	page := map[string]any{"Title": t.Title, "Thread": t, "Comments": comments, "CanDiscuss": can, "CanEdit": s.Allowed(r, t.Title, "edit"), "Error": "", "Text": ""}
	if s.submit(w, r, t, can, page) {
		return
	}
	s.render(w, r, "thread", page)
}
