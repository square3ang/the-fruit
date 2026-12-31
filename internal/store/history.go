package store

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// RevisionInfo contains UTF-8 byte counts, never the underlying source.
type RevisionInfo struct {
	Revision `bson:",inline"`
	Size     int
}

// GetUUID resolves old bookmarks within their original document. Reuse Get so
// the same native and overlay visibility rules apply to both URL formats.
func (s *Store) GetUUID(ctx context.Context, title, id string) (Revision, error) {
	// Appended revisions use the document-scoped key assigned by save.
	if number, name, ok := strings.Cut(id, ":"); ok && name == title {
		rev, err := strconv.Atoi(number)
		if err != nil || rev < 1 || strconv.Itoa(rev) != number {
			return Revision{}, ErrNotFound
		}
		r, err := s.Get(ctx, title, rev)
		if err != nil {
			return Revision{}, err
		}
		if r.ID != id {
			return Revision{}, ErrNotFound
		}
		return r, nil
	}
	if s.db == nil || id == "" || len(id) > 128 {
		return Revision{}, ErrNotFound
	}
	d, err := s.document(ctx, title)
	if err != nil {
		return Revision{}, err
	}
	var row struct{ Rev int }
	err = s.db.Collection("histories").FindOne(ctx, bson.M{"document": d.UUID, "uuid": id}, options.FindOne().SetProjection(bson.M{"rev": 1})).Decode(&row)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Revision{}, ErrNotFound
	}
	if err != nil {
		return Revision{}, err
	}
	if row.Rev < 1 {
		return Revision{}, ErrNotFound
	}
	r, err := s.Get(ctx, title, row.Rev)
	if err != nil {
		return Revision{}, err
	}
	if r.ID != id || r.DocumentID != d.UUID {
		return Revision{}, ErrNotFound
	}
	return r, nil
}

func (s *Store) HistoryRange(ctx context.Context, title string, low, high int) ([]RevisionInfo, error) {
	if !validTitle(title) || low < 1 || high < low || high-low > 100 {
		return nil, ErrNotFound
	}
	return s.revisionInfo(ctx, title, low, high, "", "")
}

func (s *Store) Contributions(ctx context.Context, author string) ([]RevisionInfo, error) {
	if author == "" || author == "익명" {
		return nil, ErrForbidden
	}
	if s.db != nil {
		var user struct{ UUID string }
		err := s.db.Collection("users").FindOne(ctx, bson.M{"type": 1, "name": author}, options.FindOne().SetProjection(bson.M{"uuid": 1})).Decode(&user)
		if err == nil {
			return s.ContributionsByID(ctx, user.UUID)
		}
		if !errors.Is(err, mongo.ErrNoDocuments) {
			return nil, err
		}
	}
	return s.revisionInfo(ctx, "", 0, 0, author, "")
}

// ContributionsByID never falls back to a potentially reused display name.
func (s *Store) ContributionsByID(ctx context.Context, id string) ([]RevisionInfo, error) {
	if id == "" {
		return nil, ErrForbidden
	}
	return s.revisionInfo(ctx, "", 0, 0, "", id)
}

func (s *Store) revisionInfo(ctx context.Context, title string, low, high int, author, id string) ([]RevisionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var rows []RevisionInfo
	if s.memory != nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		for key, history := range s.memory {
			if title != "" {
				if key != title || low > len(history) {
					continue
				}
				history = history[low-1 : min(high, len(history))]
			}
			for _, r := range history {
				if (author == "" || r.Author == author) && (id == "" || r.AuthorID == id) {
					size := len(r.Text)
					r.Text = ""
					rows = append(rows, RevisionInfo{r, size})
				}
			}
		}
	} else {
		var err error
		rows, err = s.mongoRevisionInfo(ctx, title, low, high, author, id)
		if err != nil {
			return nil, err
		}
		// Apply the same moderation overlay as Get and Recent before computing deltas.
		revs := make([]Revision, len(rows))
		sizes := make(map[string]int, len(rows))
		for i, row := range rows {
			revs[i], sizes[row.ID] = row.Revision, row.Size
		}
		revs, err = s.visibleRevisions(ctx, revs)
		if err != nil {
			return nil, err
		}
		rows = rows[:0]
		for _, r := range revs {
			rows = append(rows, RevisionInfo{r, sizes[r.ID]})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if title == "" && !a.Time.Equal(b.Time) {
			return a.Time.After(b.Time)
		}
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return a.Rev > b.Rev
	})
	return rows, nil
}

func (s *Store) mongoRevisionInfo(ctx context.Context, title string, low, high int, author, id string) ([]RevisionInfo, error) {
	revRange := bson.M{"$gte": low, "$lte": high}
	filter := bson.M{"author": author}
	if title != "" {
		filter = bson.M{"title": title, "rev": revRange}
	} else if id != "" {
		filter = bson.M{"authorid": id}
	}
	// Project sizes on the server: a page of full revisions can exceed 100 MiB.
	project := bson.M{"title": 1, "rev": 1, "summary": 1, "author": 1, "authorid": 1, "action": 1, "time": 1, "deleted": 1, "filekey": 1, "size": bson.M{"$strLenBytes": "$text"}}
	cur, err := s.db.Collection(edits).Aggregate(ctx, bson.A{bson.M{"$match": filter}, bson.M{"$project": project}})
	if err != nil {
		return nil, err
	}
	var rows []RevisionInfo
	if err := cur.All(ctx, &rows); err != nil {
		return nil, err
	}
	var doc document
	if title != "" {
		doc, err = s.document(ctx, title)
		if errors.Is(err, ErrNotFound) {
			return rows, nil
		}
		if err != nil {
			return nil, err
		}
		filter = bson.M{"document": doc.UUID, "rev": revRange}
	} else if id != "" {
		filter = bson.M{"user": id}
	} else {
		return rows, nil
	}
	project = bson.M{"uuid": 1, "document": 1, "rev": 1, "user": 1, "type": 1, "createdAt": 1, "log": 1, "hideLog": 1, "hidden": 1, "troll": 1, "fileKey": 1,
		"size":    bson.M{"$strLenBytes": bson.M{"$ifNull": bson.A{"$content", ""}}},
		"content": bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{bson.M{"$type": "$content"}, "string"}}, "", nil}},
	}
	pipeline := bson.A{bson.M{"$match": filter}, bson.M{"$project": project}}
	if title == "" {
		pipeline = append(pipeline, bson.M{"$lookup": bson.M{"from": "documents", "localField": "document", "foreignField": "uuid", "as": "doc"}}, bson.M{"$unwind": "$doc"})
	}
	cur, err = s.db.Collection("histories").Aggregate(ctx, pipeline)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var legacy []Revision
	var sizes []int
	for cur.Next(ctx) {
		var row struct {
			History history `bson:",inline"`
			Doc     document
			Size    int
		}
		if err := cur.Decode(&row); err != nil {
			return nil, err
		}
		if title == "" {
			doc = row.Doc
		}
		r, err := row.History.revision(doc)
		if errors.Is(err, ErrForbidden) {
			continue
		}
		if err != nil {
			return nil, err
		}
		legacy = append(legacy, r)
		sizes = append(sizes, row.Size)
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	if err := s.authors(ctx, legacy); err != nil {
		return nil, err
	}
	for i, r := range legacy {
		rows = append(rows, RevisionInfo{r, sizes[i]})
	}
	return rows, nil
}
