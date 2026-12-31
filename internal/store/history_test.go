package store

import (
	"os"
	"strconv"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestHistoryMetadataMongo(t *testing.T) {
	port := os.Getenv("KOBALL_TEST_MONGO_PORT")
	if port == "" {
		t.Skip("requires disposable Mongo")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		t.Fatal("invalid port")
	}
	ctx := t.Context()
	s, err := Open(ctx, "mongodb://127.0.0.1:"+port+"/?directConnection=true", "history_test_"+bson.NewObjectID().Hex())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	defer func() {
		if err := s.db.Drop(ctx); err != nil {
			t.Error(err)
		}
	}()
	put := func(col string, r bson.M) {
		t.Helper()
		if _, err := s.db.Collection(col).InsertOne(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	put("users", bson.M{"uuid": "u", "type": 1, "name": "Kim"})
	put("documents", bson.M{"uuid": "d", "title": "Test", "namespace": "문서", "contentExists": true})
	for i, text := range []any{"hidden", "troll", nil, "", "가"} {
		put("histories", bson.M{"document": "d", "uuid": strconv.Itoa(i + 1), "user": "u", "rev": i + 1, "content": text, "latest": i == 4, "hidden": i == 0, "troll": i == 1, "hideLog": true, "log": "secret"})
	}
	for i, text := range []string{"overlay secret", "ok"} {
		if _, err := s.Save(ctx, Edit{Title: "Test", Base: i + 5, Text: text, Summary: text, Author: "Kim", AuthorID: "u", Action: "revert"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Save(ctx, Edit{Title: "Other", Text: "unrelated", Author: "Kim", AuthorID: "former"}); err != nil {
		t.Fatal(err)
	}
	put("koball_audit", bson.M{"kind": "revision", "target": "Test", "number": 6, "action": "hide_revision"})
	check := func(rows []RevisionInfo, err error) {
		t.Helper()
		if err != nil || len(rows) != 4 {
			t.Fatalf("rows=%+v err=%v", rows, err)
		}
		sizes := map[int]int{3: 0, 4: 0, 5: 3, 7: 2}
		for _, r := range rows {
			if r.Rev == 7 && r.Action != "revert" {
				t.Fatal("metadata lost action")
			}
			size, ok := sizes[r.Rev]
			if !ok || size != r.Size || r.Text != "" || r.Deleted != (r.Rev == 3) || r.Author != "Kim" || r.AuthorID != "u" || (r.Rev < 7 && r.Summary != "") {
				t.Fatalf("invalid metadata: %+v", r)
			}
			delete(sizes, r.Rev)
		}
	}
	check(s.HistoryRange(ctx, "Test", 1, 7))
	check(s.Contributions(ctx, "Kim"))
	check(s.ContributionsByID(ctx, "u"))
	former, err := s.ContributionsByID(ctx, "former")
	if err != nil || len(former) != 1 || former[0].Title != "Other" {
		t.Fatal("reused display name mixed account histories", err)
	}
	rows, err := s.History(ctx, "Test", 10)
	if err != nil || len(rows) != 4 || rows[2].Deleted || !rows[3].Deleted {
		t.Fatalf("history=%+v err=%v", rows, err)
	}
}
