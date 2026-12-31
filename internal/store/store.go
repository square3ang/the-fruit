// Package store reads a frozen legacy wiki and appends edits without rewriting it.
package store

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"
)

var (
	ErrNotFound  = errors.New("revision not found")
	ErrConflict  = errors.New("revision conflict")
	ErrForbidden = errors.New("revision unavailable")
)

type Revision struct {
	ID                           string `bson:"_id"`
	Title, Text, Summary, Author string
	Action                       string `bson:"action,omitempty"`
	AuthorID, DocumentID         string `json:"-"`
	FileKey                      string `json:"-"`
	Rev                          int
	Time                         time.Time
	Deleted                      bool
	SummaryHidden, Troll         bool `bson:"-" json:"-"`
}

type Edit struct {
	Title, Text, Summary, Author, AuthorID string
	Action                                 string
	Base                                   int
	Delete                                 bool
}

type Store struct {
	db     *mongo.Database
	mu     sync.RWMutex
	memory map[string][]Revision
}

func Open(ctx context.Context, uri, dbName string) (*Store, error) {
	if uri == "" || dbName == "" {
		return nil, errors.New("missing MongoDB configuration")
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetReadPreference(readpref.Primary()).SetWriteConcern(writeconcern.Majority()))
	if err != nil {
		return nil, err
	}
	if err = client.Ping(ctx, readpref.Primary()); err != nil {
		client.Disconnect(context.Background())
		return nil, err
	}
	return New(client.Database(dbName)), nil
}

func New(db *mongo.Database) *Store  { return &Store{db: db} }
func NewMemory() *Store              { return &Store{memory: make(map[string][]Revision)} }
func (s *Store) DB() *mongo.Database { return s.db }
func (s *Store) Close(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	return s.db.Client().Disconnect(ctx)
}

const edits = "koball_revisions"

func validTitle(title string) bool {
	return title != "" && title == strings.TrimSpace(title) && utf8.ValidString(title) && !strings.ContainsAny(title, "\x00\r\n")
}

func (s *Store) Get(ctx context.Context, title string, rev int) (Revision, error) {
	row, err := s.get(ctx, title, rev)
	if err != nil {
		return Revision{}, err
	}
	rows, err := s.visibleRevisions(ctx, []Revision{row})
	if err != nil {
		return Revision{}, err
	}
	if len(rows) == 0 {
		return Revision{}, ErrForbidden
	}
	return rows[0], nil
}

func (s *Store) get(ctx context.Context, title string, rev int) (Revision, error) {
	if err := ctx.Err(); err != nil {
		return Revision{}, err
	}
	if !validTitle(title) || rev < 0 {
		return Revision{}, ErrNotFound
	}
	if s.memory != nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		rows := s.memory[title]
		if rev == 0 {
			rev = len(rows)
		}
		if rev < 1 || rev > len(rows) {
			return Revision{}, ErrNotFound
		}
		return rows[rev-1], nil
	}
	filter := bson.M{"title": title}
	if rev > 0 {
		filter["rev"] = rev
	}
	var row Revision
	err := s.db.Collection(edits).FindOne(ctx, filter, options.FindOne().SetSort(bson.D{{Key: "rev", Value: -1}})).Decode(&row)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return s.legacyGet(ctx, title, rev)
	}
	return row, err
}

func (s *Store) Save(ctx context.Context, e Edit) (Revision, error) {
	return s.save(ctx, e, nil)
}

func (s *Store) save(ctx context.Context, e Edit, key *string) (Revision, error) {
	if !validTitle(e.Title) || !utf8.ValidString(e.Text) || !utf8.ValidString(e.Summary) || e.Base < 0 {
		return Revision{}, ErrForbidden
	}
	head, err := s.Get(ctx, e.Title, 0)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Revision{}, err
	}
	if head.Rev != e.Base {
		return Revision{}, ErrConflict
	}
	if e.Delete {
		if head.Rev == 0 || head.Deleted {
			return Revision{}, ErrNotFound
		}
		e.Text = ""
	}
	r := Revision{
		Title: e.Title, Text: e.Text, Summary: e.Summary, Author: e.Author, AuthorID: e.AuthorID,
		Action:     e.Action,
		DocumentID: head.DocumentID, FileKey: head.FileKey, Rev: e.Base + 1, Time: time.Now().UTC().Truncate(time.Millisecond), Deleted: e.Delete,
	}
	if e.Delete {
		r.FileKey = ""
	} else if key != nil {
		r.FileKey = *key
	} else if head.Deleted {
		r.FileKey = ""
	}
	if r.DocumentID == "" {
		r.DocumentID = bson.NewObjectID().Hex()
	}
	// MongoDB enforces the unique _id even when two processes read the same head.
	r.ID = fmt.Sprintf("%d:%s", r.Rev, r.Title)
	if s.memory != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.memory[e.Title]) != e.Base {
			return Revision{}, ErrConflict
		}
		s.memory[e.Title] = append(s.memory[e.Title], r)
	} else {
		_, err = s.db.Collection(edits).InsertOne(ctx, r)
		if mongo.IsDuplicateKeyError(err) {
			return Revision{}, ErrConflict
		}
		if err != nil {
			return Revision{}, err
		}
	}
	return r, nil
}

func (s *Store) History(ctx context.Context, title string, limit int) ([]Revision, error) {
	if !validTitle(title) {
		return nil, ErrNotFound
	}
	return s.list(ctx, title, "", limit, false)
}
func (s *Store) Recent(ctx context.Context, limit int) ([]Revision, error) {
	return s.list(ctx, "", "", limit, false)
}
func (s *Store) Search(ctx context.Context, q string, limit int) ([]Revision, error) {
	return s.list(ctx, "", strings.ToLower(q), limit, true)
}

func (s *Store) Random(ctx context.Context) (Revision, error) {
	rows, err := s.Search(ctx, "", int(^uint(0)>>1))
	if err != nil {
		return Revision{}, err
	}
	if len(rows) == 0 {
		return Revision{}, ErrNotFound
	}
	return rows[rand.IntN(len(rows))], nil
}

func (s *Store) list(ctx context.Context, title, q string, limit int, latest bool) ([]Revision, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, nil
	}
	var rows []Revision
	if s.memory != nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		for key, history := range s.memory {
			if title != "" && key != title {
				continue
			}
			if latest {
				history = history[len(history)-1:]
			}
			rows = append(rows, history...)
		}
	} else {
		var err error
		rows, err = s.mongoList(ctx, title, limit, latest)
		if err != nil {
			return nil, err
		}
		rows, err = s.visibleRevisions(ctx, rows)
		if err != nil {
			return nil, err
		}
	}
	if latest {
		found := rows[:0]
		for _, r := range rows {
			if !r.Deleted && (strings.Contains(strings.ToLower(r.Title), q) || strings.Contains(strings.ToLower(r.Text), q)) {
				found = append(found, r)
			}
		}
		rows = found
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if title != "" {
			return a.Rev > b.Rev
		}
		if q != "" {
			at, bt := strings.ToLower(a.Title), strings.ToLower(b.Title)
			if (at == q) != (bt == q) {
				return at == q
			}
			if strings.Contains(at, q) != strings.Contains(bt, q) {
				return strings.Contains(at, q)
			}
		}
		if !a.Time.Equal(b.Time) {
			return a.Time.After(b.Time)
		}
		if a.Title == b.Title {
			return a.Rev > b.Rev
		}
		return a.Title < b.Title
	})
	return rows[:min(limit, len(rows))], nil
}
