package store

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestMemory(t *testing.T) { exercise(t, NewMemory()) }

func exercise(t *testing.T, s *Store) {
	ctx := t.Context()
	const title = "틀:테스트"
	first, err := s.Save(ctx, Edit{Title: title, Text: "old", Author: "user"})
	if err != nil || first.Rev != 1 {
		t.Fatal(first, err)
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			r, err := s.Save(ctx, Edit{Title: title, Text: "NeW", Base: 1})
			if err == nil && r.DocumentID == first.DocumentID {
				won.Add(1)
			} else if !errors.Is(err, ErrConflict) {
				t.Error(r, err)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatal(won.Load())
	}
	old, err := s.Get(ctx, title, 1)
	if err != nil || old != first {
		t.Fatal(old, err)
	}
	for q, n := range map[string]int{"old": 0, "new": 1, "틀": 1, "": 1, ".*": 0} {
		hits, err := s.Search(ctx, q, 10)
		if err != nil || len(hits) != n {
			t.Fatal(q, hits, err)
		}
	}
	r, err := s.Random(ctx)
	if err != nil || r.Rev != 2 {
		t.Fatal(r, err)
	}
	_, err = s.Save(ctx, Edit{Title: title, Delete: true, Base: 2})
	if err != nil {
		t.Fatal(err)
	}
	history, err := s.History(ctx, title, 2)
	if err != nil || len(history) != 2 || !history[0].Deleted || history[1].Rev != 2 {
		t.Fatal(history, err)
	}
	if _, err = s.Random(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err = s.Save(ctx, Edit{Title: title}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

// Test only a fresh database on an explicitly selected loopback mongod.
func mongoStore(t *testing.T) *Store {
	t.Helper()
	port := os.Getenv("KOBALL_TEST_MONGO_PORT")
	if port == "" {
		t.Skip("set KOBALL_TEST_MONGO_PORT for disposable local MongoDB")
	}
	for _, r := range port {
		if r < '0' || r > '9' {
			t.Fatal("invalid port")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, err := Open(ctx, "mongodb://127.0.0.1:"+port+"/?directConnection=true", "store_test_"+bson.NewObjectID().Hex())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.db.Drop(ctx); err != nil {
			t.Error(err)
		}
		if err := s.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestMongo(t *testing.T) { exercise(t, mongoStore(t)) }
