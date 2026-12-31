package store

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func (s *Store) mongoList(ctx context.Context, title string, limit int, latest bool) ([]Revision, error) {
	collection := s.db.Collection(edits)
	var rows []Revision
	if latest {
		// Pick the current revision before filtering: old text must never match.
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$sort": bson.D{{Key: "title", Value: 1}, {Key: "rev", Value: -1}}},
			bson.M{"$group": bson.M{"_id": "$title", "doc": bson.M{"$first": "$$ROOT"}}},
			bson.M{"$replaceRoot": bson.M{"newRoot": "$doc"}},
		}, options.Aggregate().SetAllowDiskUse(true))
		if err != nil {
			return nil, err
		}
		if err := cursor.All(ctx, &rows); err != nil {
			return nil, err
		}
	} else {
		filter := bson.M{}
		order := bson.D{{Key: "time", Value: -1}, {Key: "title", Value: 1}, {Key: "rev", Value: -1}}
		if title != "" {
			filter["title"] = title
			order = bson.D{{Key: "rev", Value: -1}}
		}
		cursor, err := collection.Find(ctx, filter, options.Find().SetSort(order).SetLimit(int64(limit)).SetProjection(bson.M{"text": 0}))
		if err != nil {
			return nil, err
		}
		if err := cursor.All(ctx, &rows); err != nil {
			return nil, err
		}
	}
	return s.mergeLegacy(ctx, rows, title, limit, latest)
}

func (s *Store) mergeLegacy(ctx context.Context, rows []Revision, title string, limit int, latest bool) ([]Revision, error) {
	docs := map[string]document{}
	filter := bson.M{}
	if title != "" {
		d, err := s.document(ctx, title)
		if errors.Is(err, ErrNotFound) {
			return rows, nil
		}
		if err != nil {
			return nil, err
		}
		docs[d.UUID] = d
		filter["document"] = d.UUID
	} else {
		cur, err := s.db.Collection("documents").Find(ctx, bson.M{}, options.Find().SetProjection(bson.M{"uuid": 1, "title": 1, "namespace": 1, "contentExists": 1}))
		if err != nil {
			return nil, err
		}
		defer cur.Close(ctx)
		for cur.Next(ctx) {
			var d document
			if err := cur.Decode(&d); err != nil {
				return nil, err
			}
			docs[d.UUID] = d
		}
		if err := cur.Err(); err != nil {
			return nil, err
		}
	}
	if len(docs) == 0 {
		return rows, nil
	}
	shadowed := map[string]bool{}
	opts := options.Find().SetProjection(bson.M{"blame": 0, "sessionId": 0})
	if latest {
		filter["latest"] = true
		for _, r := range rows {
			shadowed[r.Title] = true
		}
	} else {
		order := bson.D{{Key: "createdAt", Value: -1}, {Key: "rev", Value: -1}}
		if title != "" {
			order = bson.D{{Key: "rev", Value: -1}}
		}
		opts.SetSort(order).SetLimit(int64(limit)).SetAllowDiskUse(true)
	}
	cur, err := s.db.Collection("histories").Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	start := len(rows)
	for cur.Next(ctx) {
		var h history
		if err := cur.Decode(&h); err != nil {
			return nil, err
		}
		d, ok := docs[h.Document]
		if !ok || shadowed[d.title()] {
			continue
		}
		r, err := h.revision(d)
		if errors.Is(err, ErrForbidden) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if latest && !d.ContentExists {
			continue
		}
		if !latest {
			r.Text = ""
		}
		rows = append(rows, r)
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	if err := s.authors(ctx, rows[start:]); err != nil {
		return nil, err
	}
	return rows, nil
}
