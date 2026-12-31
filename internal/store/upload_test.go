package store

import (
	"strings"
	"testing"
)

func TestUploadDeletion(t *testing.T) {
	db := NewMemory()
	ctx := t.Context()
	key := "i/" + strings.Repeat("a", 64) + ".png"
	e := Edit{Title: "파일:테스트.png", AuthorID: "alice", Text: "설명"}
	original, err := db.SaveUpload(ctx, e, key)
	if err != nil {
		t.Fatal(err)
	}
	e.Base, e.Delete = 1, true
	deleted, err := db.Save(ctx, e)
	if err != nil || deleted.FileKey != "" {
		t.Fatalf("deleted file retained: %+v %v", deleted, err)
	}
	e.Base, e.Delete = 2, false
	renewed, err := db.Save(ctx, e)
	if err != nil || renewed.FileKey != "" {
		t.Fatalf("text edit restored file: %+v %v", renewed, err)
	}
	if _, err := db.FileURL(ctx, e.Title, "/media"); err != ErrNotFound {
		t.Fatal("unexpected file URL", err)
	}
	first, err := db.Get(ctx, e.Title, 1)
	if err != nil || first.FileKey != key {
		t.Fatal("original file lost", err)
	}
	e.Base = 3
	reverted, err := db.RevertFile(ctx, e, original)
	if err != nil || reverted.FileKey != key {
		t.Fatal("explicit revert failed", err)
	}
	e.Base = 4
	textOnly, err := db.RevertFile(ctx, e, renewed)
	if err != nil || textOnly.FileKey != "" {
		t.Fatal("revert to text-only revision retained image", err)
	}
}
