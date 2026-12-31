package store

import (
	"context"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Only overlay changes may be reversed. get still enforces legacy restrictions.
func (s *Store) CheckRevisionAction(ctx context.Context, title string, rev int, action string) error {
	if s.db == nil || rev < 1 || strings.HasPrefix(title, "파일:") {
		return ErrForbidden
	}
	head, err := s.Get(ctx, title, 0)
	if err != nil || rev > head.Rev {
		return ErrForbidden
	}
	row, err := s.get(ctx, title, rev)
	if err != nil || row.FileKey != "" || row.DocumentID != head.DocumentID {
		return ErrForbidden
	}
	rows, err := s.visibleRevisions(ctx, []Revision{row})
	if err != nil {
		return err
	}
	if action == "show_revision" && len(rows) == 0 && rev < head.Rev && !row.Deleted {
		return nil
	}
	if len(rows) == 0 {
		return ErrForbidden
	}
	r := rows[0]
	switch action {
	case "hide_revision":
		if rev < head.Rev && !r.Deleted {
			return nil
		}
	case "hide_summary":
		if r.Summary != "" && !r.SummaryHidden {
			return nil
		}
	case "show_summary":
		if r.SummaryHidden && !row.SummaryHidden {
			return nil
		}
	case "mark_troll", "unmark_troll":
		if r.Troll == (action == "unmark_troll") {
			return nil
		}
	}
	return ErrForbidden
}

// Replay each independent flag chronologically so that clearing one flag
// never reverses an older restriction of another kind.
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
	opts := options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).
		SetProjection(bson.M{"target": 1, "number": 1, "action": 1})
	cur, err := s.db.Collection("koball_audit").Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	type key struct {
		title string
		rev   int
	}
	type flags struct{ hidden, summary, troll bool }
	state := make(map[key]flags)
	for cur.Next(ctx) {
		var e struct {
			Target, Action string
			Number         int
		}
		if err := cur.Decode(&e); err != nil {
			return nil, err
		}
		k := key{e.Target, e.Number}
		f := state[k]
		switch e.Action {
		case "hide_summary", "show_summary":
			f.summary = e.Action == "hide_summary"
		case "mark_troll", "unmark_troll":
			f.troll = e.Action == "mark_troll"
		default:
			f.hidden = e.Action != "show_revision"
		}
		state[k] = f
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	out := rows[:0]
	for _, row := range rows {
		f := state[key{row.Title, row.Rev}]
		if f.hidden {
			continue
		}
		if f.summary {
			row.Summary = ""
		}
		row.SummaryHidden, row.Troll = row.SummaryHidden || f.summary, f.troll
		out = append(out, row)
	}
	return out, nil
}
