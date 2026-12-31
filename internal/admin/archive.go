package admin

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"koballwiki/internal/store"
)

// Frozen legacy discussions remain closed. Never display IP identities,
// hidden replies or system events as authored comments.
func (s *Service) archive(ctx context.Context, title, id string) ([]Thread, error) {
	return s.archivedThreads(ctx, talkFilter{title: title, limit: 2}, id, nil)
}

func (s *Service) archivedThreads(ctx context.Context, f talkFilter, id string, visible func(string) bool) ([]Thread, error) {
	title, author := f.title, f.author
	filter := bson.M{"deleted": false, "status": 2}
	// Only opt in for imports where status 0 discussions were already public.
	if os.Getenv("KOBALL_ARCHIVE_STATUS_ZERO") == "1" {
		filter["status"] = bson.M{"$in": bson.A{0, 2}}
	}
	if id != "" {
		filter["url"] = id
	}
	if title != "" {
		ns, name := store.SplitTitle(title)
		var doc struct{ UUID string }
		err := s.db.Collection("documents").FindOne(ctx, bson.M{"namespace": ns, "title": name}, options.FindOne().SetProjection(bson.M{"uuid": 1})).Decode(&doc)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		filter["document"] = doc.UUID
	}
	if author != "" {
		var user struct{ UUID string }
		err := s.db.Collection("users").FindOne(ctx, bson.M{"name": author, "type": 1}, options.FindOne().SetProjection(bson.M{"uuid": 1})).Decode(&user)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if user.UUID == "" {
			return nil, nil
		}
		var ids []string
		err = s.db.Collection("threadcomments").Distinct(ctx, "thread", bson.M{"user": user.UUID, "hidden": false, "type": 0}).Decode(&ids)
		if err != nil || len(ids) == 0 {
			return nil, err
		}
		filter["uuid"] = bson.M{"$in": ids}
	}
	c, err := s.db.Collection("threads").Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "lastUpdatedAt", Value: -1}, {Key: "url", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer c.Close(ctx)
	var out []Thread
	for c.Next(ctx) {
		var old struct {
			UUID, URL, Topic, Document string
			Author                     string    `bson:"createdUser"`
			Updated                    time.Time `bson:"lastUpdatedAt"`
		}
		if err = c.Decode(&old); err != nil {
			return nil, err
		}
		if old.UUID == "" || old.Document == "" || old.URL == "" {
			continue
		}
		var doc struct{ Namespace, Title string }
		err = s.db.Collection("documents").FindOne(ctx, bson.M{"uuid": old.Document}, options.FindOne().SetProjection(bson.M{"namespace": 1, "title": 1})).Decode(&doc)
		if errors.Is(err, mongo.ErrNoDocuments) {
			continue
		}
		if err != nil {
			return nil, err
		}
		full := store.JoinTitle(doc.Namespace, doc.Title)
		ns, name := store.SplitTitle(full)
		if ns != doc.Namespace || name != doc.Title || (title != "" && title != full) {
			continue
		}
		if !strings.Contains(strings.ToLower(full+"\n"+old.Topic+"\n"+old.URL), f.query) || visible != nil && !visible(full) {
			continue
		}
		t := Thread{ID: old.URL, Topic: old.Topic, Title: full, Time: old.Updated, Updated: old.Updated, Author: s.display(ctx, old.Author), Archived: true, Closed: true}
		if id != "" {
			comments, err := s.db.Collection("threadcomments").Find(ctx, bson.M{"thread": old.UUID, "hidden": false, "type": 0}, options.Find().SetSort(bson.D{{Key: "id", Value: 1}}).SetLimit(threadLimit))
			if err != nil {
				return nil, err
			}
			var rows []struct {
				User, Content string
				Time          time.Time `bson:"createdAt"`
			}
			if err = comments.All(ctx, &rows); err != nil {
				return nil, err
			}
			for _, v := range rows {
				t.Comments = append(t.Comments, Comment{s.display(ctx, v.User), v.Content, v.Time})
			}
		}
		out = append(out, t)
		if len(out) >= f.limit {
			break
		}
	}
	return out, c.Err()
}

func (s *Service) display(ctx context.Context, uuid string) string {
	if name, ok := s.MemberName(ctx, uuid); ok {
		return name
	}
	return "익명"
}

func (s *Service) MemberName(ctx context.Context, uuid string) (string, bool) {
	var user struct{ Name string }
	if s.db != nil && field(uuid, 200) && s.db.Collection("users").FindOne(ctx, bson.M{"uuid": uuid, "type": 1}, options.FindOne().SetProjection(bson.M{"name": 1})).Decode(&user) == nil && field(user.Name, 200) {
		return user.Name, true
	}
	return "", false
}
