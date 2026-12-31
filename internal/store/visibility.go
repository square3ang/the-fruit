package store

import (
	"context"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Only the overlay may be reversed. get still enforces native legacy restrictions.
func (s *Store) CheckRevisionChange(ctx context.Context, title string, rev int, hide bool) error {
	if s.db == nil || rev < 1 || strings.HasPrefix(title, "파일:") {
		return ErrForbidden
	}
	head, err := s.Get(ctx, title, 0)
	if err != nil || rev >= head.Rev {
		return ErrForbidden
	}
	row, err := s.get(ctx, title, rev)
	if err != nil || row.Deleted || row.FileKey != "" || row.DocumentID != head.DocumentID {
		return ErrForbidden
	}
	rows, err := s.visibleRevisions(ctx, []Revision{row})
	if err != nil || hide != (len(rows) == 1) {
		return ErrForbidden
	}
	return nil
}

// Both point reads and merged MongoDB lists pass here before returning to callers.
func (s *Store) visibleRevisions(ctx context.Context, rows []Revision) ([]Revision, error) {
	if s.db == nil || len(rows) == 0 {
		return rows, nil
	}
	filter := bson.M{"kind": "revision"}
	if len(rows) == 1 {
		filter["target"], filter["number"] = rows[0].Title, rows[0].Rev
	} else if len(rows) <= 1000 {
		titles := make([]string, len(rows))
		for i := range rows {
			titles[i] = rows[i].Title
		}
		filter["target"] = bson.M{"$in": titles}
	}
	opts := options.Find().SetSort(bson.D{{Key: "_id", Value: -1}}).
		SetProjection(bson.M{"target": 1, "number": 1, "action": 1})
	if len(rows) == 1 {
		opts.SetLimit(1)
	}
	cur, err := s.db.Collection("koball_audit").Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	type key struct {
		title string
		rev   int
	}
	hidden := make(map[key]bool)
	for cur.Next(ctx) {
		var e struct {
			Target, Action string
			Number         int
		}
		if err := cur.Decode(&e); err != nil {
			return nil, err
		}
		k := key{e.Target, e.Number}
		if _, seen := hidden[k]; !seen {
			hidden[k] = e.Action != "show_revision"
		}
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(row Revision) bool {
		return hidden[key{row.Title, row.Rev}]
	}), nil
}
