package store

import (
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestListMetadataMongo(t *testing.T) {
	s := mongoStore(t)
	ctx := t.Context()
	for _, doc := range []string{"empty", "deleted", "hidden"} {
		if _, err := s.db.Collection("documents").InsertOne(ctx, bson.M{"uuid": doc, "namespace": "문서", "title": doc, "contentExists": doc != "deleted"}); err != nil {
			t.Fatal(err)
		}
		var content any = ""
		if doc == "deleted" {
			content = nil
		}
		if _, err := s.db.Collection("histories").InsertOne(ctx, bson.M{"uuid": "rev-" + doc, "document": doc, "rev": 1, "latest": true, "content": content, "hidden": doc == "hidden", "type": 3}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Save(ctx, Edit{Title: "new", Text: "do not transfer"}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.LatestMetadata(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if row.Text != "" || row.Deleted || row.Title != "empty" && row.Title != "new" {
			t.Fatal(row)
		}
	}
	changes, err := s.Recent(ctx, 10)
	if err != nil || len(changes) != 3 {
		t.Fatal(changes, err)
	}
	for _, row := range changes {
		if row.Text != "" || row.Deleted != (row.Title == "deleted") || row.Title == "empty" && row.Action != "move" {
			t.Fatal(row)
		}
	}
	if _, err := s.Save(ctx, Edit{Title: "empty", Base: 1, Delete: true}); err != nil {
		t.Fatal(err)
	}
	rows, err = s.LatestMetadata(ctx)
	if err != nil || len(rows) != 1 || rows[0].Title != "new" {
		t.Fatal(rows, err)
	}
}
