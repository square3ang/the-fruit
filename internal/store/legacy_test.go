package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestLegacyVisibility(t *testing.T) {
	d := document{UUID: "doc", Namespace: "코볼위키", Title: "대문", ContentExists: true}
	for _, title := range []string{"코볼위키:대문", "파일:a.png", "틀:문서:제목", "기타:이름", "기본"} {
		if JoinTitle(SplitTitle(title)) != title {
			t.Fatal(title)
		}
	}
	text := "body"
	h := history{UUID: "rev", Document: "doc", Rev: 1, Content: &text, HideLog: true, Log: "hidden", Latest: true}
	r, err := h.revision(d)
	if err != nil || r.Summary != "" || r.Text != text || r.Title != "코볼위키:대문" {
		t.Fatal(r, err)
	}
	for _, h.Hidden = range []bool{true, false} {
		h.Troll = !h.Hidden
		if _, err = h.revision(d); !errors.Is(err, ErrForbidden) {
			t.Fatal(err)
		}
	}
}

func TestLegacyMongo(t *testing.T) {
	s := mongoStore(t)
	ctx := t.Context()
	insert := func(collection string, m bson.M) {
		t.Helper()
		if _, err := s.db.Collection(collection).InsertOne(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	const title = "파일:예시.png"
	key := "i/" + strings.Repeat("a", 64) + ".png"
	insert("documents", bson.M{"uuid": "doc", "namespace": "파일", "title": "예시.png", "contentExists": true})
	insert("documents", bson.M{"uuid": "empty", "namespace": "파일", "title": "empty", "contentExists": false})
	insert("users", bson.M{"uuid": "member", "type": 1, "name": "tester"})
	insert("users", bson.M{"uuid": "ip", "type": 0, "name": "private"})
	insert("histories", bson.M{"uuid": "h1", "document": "doc", "rev": 1, "content": "secret", "hidden": true})
	insert("histories", bson.M{"uuid": "h2", "document": "doc", "rev": 2, "content": nil, "type": 2, "user": "ip", "hideLog": true, "log": "secret"})
	insert("histories", bson.M{"uuid": "h3", "document": "doc", "rev": 3, "content": "before", "latest": true, "user": "member", "createdAt": time.Unix(1, 0), "fileKey": key})
	for _, test := range []struct {
		title string
		rev   int
	}{{title, 1}, {"파일:empty", 0}} {
		if _, err := s.Get(ctx, test.title, test.rev); !errors.Is(err, ErrForbidden) {
			t.Fatal(err)
		}
	}
	if _, err := s.Save(ctx, Edit{Title: "파일:empty"}); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	r, err := s.Get(ctx, title, 0)
	if err != nil || r.Author != "tester" || r.Text != "before" || r.Time.Unix() != 1 {
		t.Fatal(r, err)
	}
	r, err = s.Get(ctx, title, 2)
	if err != nil || !r.Deleted || r.Author != "익명" || r.Summary != "" {
		t.Fatal(r, err)
	}
	before, err := s.Search(ctx, "before", 5)
	if err != nil || len(before) != 1 {
		t.Fatal(before, err)
	}
	r, err = s.Save(ctx, Edit{Title: title, Base: 3, Text: "after"})
	if err != nil || r.DocumentID != "doc" || r.Rev != 4 {
		t.Fatal(r, err)
	}
	u, err := s.FileURL(ctx, title, "/koballwikiimg")
	if err != nil || u != "/koballwikiimg/"+key {
		t.Fatal(u, err)
	}
	before, err = s.Search(ctx, "before", 5)
	if err != nil || len(before) != 0 {
		t.Fatal(before, err)
	}
	rows, err := s.History(ctx, title, 10)
	if err != nil || len(rows) != 3 || rows[0].Rev != 4 || rows[1].Rev != 3 || rows[2].Rev != 2 {
		t.Fatal(rows, err)
	}
	rows, err = s.Recent(ctx, 10)
	if err != nil || len(rows) != 3 || rows[0].Rev != 4 {
		t.Fatal(rows, err)
	}
	r, err = s.legacyGet(ctx, title, 0)
	if err != nil || r.Rev != 3 || r.Text != "before" {
		t.Fatal(r, err)
	}
}
