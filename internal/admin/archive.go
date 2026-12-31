package admin

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"koballwiki/internal/store"
)

// Frozen legacy discussions remain closed. Never display IP identities,
// hidden replies or system events as authored comments.
func (s *Service) archive(ctx context.Context, title, id string) ([]Thread, error) {
	filter := bson.M{"deleted": false, "status": 2}
	if id != "" {
		filter["url"] = id
	}
	c, err := s.db.Collection("threads").Find(ctx, filter, options.Find().SetLimit(100).SetSort(bson.D{{Key: "lastUpdatedAt", Value: -1}}))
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
		err = s.db.Collection("documents").FindOne(ctx, bson.M{"uuid": old.Document}).Decode(&doc)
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
	}
	return out, c.Err()
}

func (s *Service) display(ctx context.Context, uuid string) string {
	var user struct{ Name string }
	if uuid != "" && s.db.Collection("users").FindOne(ctx, bson.M{"uuid": uuid, "type": 1}, options.FindOne().SetProjection(bson.M{"name": 1})).Decode(&user) == nil && user.Name != "" {
		return user.Name
	}
	return "익명"
}
