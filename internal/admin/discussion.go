package admin

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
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
	Paused               bool `bson:"-"`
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
	author := t.Author
	apply := func(e Event) {
		switch e.Kind {
		case "close":
			active := e.Until.IsZero() || time.Now().Before(e.Until)
			t.Closed, t.Paused = active && e.Action == "close", active && e.Action == "pause"
		case "thread":
			t.Deleted = e.Action == "delete_thread"
		case "topic":
			t.Topic = e.Topic
		case "comment":
			if e.Number == 1 {
				if e.Action == "hide_comment" {
					t.Author = "숨김"
				} else {
					t.Author = author
				}
			}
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

type talkFilter struct {
	title, author, query, state string
	since                       time.Time
	notify                      bool
	limit                       int
}

func (s *Service) list(r *http.Request, f talkFilter) ([]Thread, error) {
	ctx := r.Context()
	var out []Thread
	u := s.User(r)
	appendThread := func(t Thread) error {
		if !s.Allowed(r, t.Title, "read") {
			return nil
		}
		if !t.Archived {
			s.dataMu.RLock()
			comments, err := s.moderate(ctx, &t)
			s.dataMu.RUnlock()
			if err != nil {
				return err
			}
			t.Comments = nil
			if f.author != "" || f.notify {
				found := false
				for i := len(comments) - 1; i >= 0; i-- {
					c := comments[i]
					if !c.Hidden && ((!f.notify && c.Author == f.author) || (f.notify && c.Author != u.Name && c.Time.After(f.since))) {
						found = true
						t.Updated = c.Time
						break
					}
				}
				if !found {
					return nil
				}
			}
		}
		state := "open"
		switch {
		case t.Deleted:
			state = "deleted"
		case t.Paused:
			state = "paused"
		case t.Closed:
			state = "closed"
		}
		if t.Deleted && (!u.Admin || f.notify) || f.state != "" && f.state != state && !(f.state == "old" && state == "open") {
			return nil
		}
		if strings.Contains(strings.ToLower(t.Title+"\n"+t.Topic+"\n"+t.ID), f.query) {
			out = append(out, t)
		}
		return nil
	}
	if s.db == nil {
		s.dataMu.RLock()
		var snapshot []Thread
		for _, t := range s.threads {
			if f.title == "" || t.Title == f.title {
				t.Comments = slices.Clone(t.Comments)
				snapshot = append(snapshot, t)
			}
		}
		s.dataMu.RUnlock()
		for _, t := range snapshot {
			if err := appendThread(t); err != nil {
				return nil, err
			}
		}
	} else {
		filter := bson.M{}
		if f.title != "" {
			filter["title"] = f.title
		}
		if f.author != "" {
			filter["comments.author"] = f.author
		}
		if f.notify {
			filter["updated"] = bson.M{"$gt": f.since}
		}
		projection := bson.M{"comments": 0}
		if f.author != "" || f.notify {
			projection = bson.M{"comments.text": 0}
		}
		order := -1
		if f.state == "old" {
			order = 1
		}
		c, err := s.db.Collection("koball_threads").Find(ctx, filter, options.Find().SetProjection(projection).SetSort(bson.D{{Key: "updated", Value: order}, {Key: "_id", Value: 1}}))
		if err != nil {
			return nil, err
		}
		defer c.Close(ctx)
		for c.Next(ctx) {
			var t Thread
			if err := c.Decode(&t); err != nil {
				return nil, err
			}
			if err := appendThread(t); err != nil {
				return nil, err
			}
			if len(out) >= f.limit && f.author == "" && (!f.notify || f.limit == 1) {
				break
			}
		}
		if err := c.Err(); err != nil {
			return nil, err
		}
		if !f.notify && (f.state == "" || f.state == "closed") {
			archived, err := s.archivedThreads(ctx, f, "", func(title string) bool { return s.Allowed(r, title, "read") })
			if err != nil {
				return nil, err
			}
			out = append(out, archived...)
		}
	}
	slices.SortFunc(out, func(a, b Thread) int {
		if f.state == "old" {
			return cmp.Or(a.Updated.Compare(b.Updated), strings.Compare(a.ID, b.ID))
		}
		return cmp.Or(b.Updated.Compare(a.Updated), strings.Compare(a.ID, b.ID))
	})
	return out[:min(f.limit, len(out))], nil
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
	recent := r.URL.Path == "/RecentDiscuss" || r.PathValue("author") != ""
	if !recent && !s.Allowed(r, title, "read") {
		s.navigationError(w, r, 404, "페이지를 찾을 수 없습니다.")
		return
	}
	can := !recent && s.Allowed(r, title, "create_discuss")
	page := map[string]any{"Title": cmp.Or(title, "최근 토론"), "RecentDiscuss": recent, "CanDiscuss": can, "Error": "", "Text": "", "Topic": ""}
	if s.submit(w, r, Thread{Title: title}, can, page) {
		return
	}
	query := r.URL.Query()
	author := strings.TrimSpace(cmp.Or(r.PathValue("author"), query.Get("author")))
	state, q := query.Get("state"), strings.TrimSpace(query.Get("q"))
	if state == "close" {
		state = "closed"
	}
	if state == "closed_edit_requests" && title != "" {
		http.Redirect(w, r, "/edit_requests?title="+url.QueryEscape(title)+"&status=closed", 303)
		return
	}
	if recent {
		switch query.Get("logtype") {
		case "normal_thread":
			state = "open"
		case "old_thread":
			state = "old"
		case "pause_thread":
			state = "paused"
		case "closed_thread":
			state = "closed"
		case "open_editrequest", "accepted_editrequest", "closed_editrequest", "old_editrequest":
			http.Redirect(w, r, "/edit_requests?"+query.Encode(), 303)
			return
		}
	}
	if len(author) > 200 || len(q) > 1024 || !slices.Contains([]string{"", "closed", "open", "deleted", "paused", "old"}, state) {
		http.Error(w, "토론 검색 조건을 확인하세요.", 400)
		return
	}
	page["Author"], page["State"], page["Query"] = author, state, q
	skip := (pageNumber(r) - 1) * managementLimit
	threads, err := s.list(r, talkFilter{title: title, author: author, state: state, query: strings.ToLower(q), limit: skip + managementLimit + 1})
	if err != nil {
		http.Error(w, "토론을 불러오지 못했습니다.", 503)
		return
	}
	pageLinks(r, page, len(threads) > skip+managementLimit)
	page["Threads"] = threads[min(skip, len(threads)):min(skip+managementLimit, len(threads))]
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
		s.navigationError(w, r, 404, "페이지를 찾을 수 없습니다.")
		return
	}
	can := !t.Deleted && !t.Closed && !t.Paused && len(t.Comments) < threadLimit && s.Allowed(r, t.Title, "discuss")
	page := map[string]any{"Title": t.Title, "Thread": t, "Comments": comments, "CanDiscuss": can, "CanEdit": s.Allowed(r, t.Title, "edit"), "Error": "", "Text": ""}
	if s.submit(w, r, t, can, page) {
		return
	}
	s.render(w, r, "thread", page)
}
