package admin

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestLegacyArchiveVisibility(t *testing.T) {
	db := disposableAdminDB(t)
	ctx := t.Context()
	insert := func(collection string, row bson.M) {
		t.Helper()
		if _, err := db.Collection(collection).InsertOne(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	insert("documents", bson.M{"uuid": "doc", "namespace": "문서", "title": "A", "lastReadACL": -1})
	for id, status := range map[string]int{"original": 0, "removed": 0, "unknown": 1, "closed": 2} {
		insert("threads", bson.M{"uuid": id, "url": id, "document": "doc", "status": status, "deleted": id == "removed"})
	}
	s := New(db, func(_ http.ResponseWriter, _ *http.Request, _ string, page map[string]any) {
		thread := page["Thread"].(Thread)
		if !thread.Closed || !thread.Archived || page["CanDiscuss"] != false {
			t.Fatal("expected read-only archive")
		}
	})
	check := func(method string, wantStatus, wantCount int) {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, "/thread/original", nil)
		r.SetPathValue("id", "original")
		w := httptest.NewRecorder()
		s.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rows, err := s.list(r, talkFilter{limit: 10})
			if err != nil || len(rows) != wantCount {
				t.Fatalf("archive list: got %v, want %d: %v", rows, wantCount, err)
			}
			s.thread(w, r)
		})).ServeHTTP(w, r)
		if w.Code != wantStatus {
			t.Fatalf("%s: got %d, want %d", method, w.Code, wantStatus)
		}
	}
	t.Setenv("KOBALL_ARCHIVE_STATUS_ZERO", "1")
	check("GET", 404, 0) // No read ACL.
	insert("acls", bson.M{"namespace": "문서", "type": 0, "conditionType": 0, "conditionContent": "any", "actionType": 1})
	t.Setenv("KOBALL_ARCHIVE_STATUS_ZERO", "")
	check("GET", 404, 1)
	t.Setenv("KOBALL_ARCHIVE_STATUS_ZERO", "1")
	check("GET", 200, 2)
	check("POST", 403, 2)
}
