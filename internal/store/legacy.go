package store

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type document struct {
	UUID, Namespace, Title string
	ContentExists          bool `bson:"contentExists"`
}

type history struct {
	UUID, Document, User, Log string
	Content                   *string
	CreatedAt                 time.Time `bson:"createdAt"`
	Rev                       int
	Type                      int
	Hidden, Troll, Latest     bool
	HideLog                   bool   `bson:"hideLog"`
	FileKey                   string `bson:"fileKey"`
}

func projectNamespace() string {
	if project := os.Getenv("KOBALL_PROJECT"); project != "" {
		return project
	}
	if site := os.Getenv("KOBALL_SITE"); site != "" && strings.HasPrefix(os.Getenv("KOBALL_HOME"), site+":") {
		return site
	}
	return "코볼위키"
}

func Namespaces() []string {
	return []string{"문서", projectNamespace(), "틀", "분류", "파일", "템플릿", "사용자", "휴지통", "아이피사용자"}
}

func SplitTitle(title string) (string, string) {
	ns, name, ok := strings.Cut(title, ":")
	if ok && slices.Contains(Namespaces()[1:], ns) {
		return ns, name
	}
	return "문서", title
}

func JoinTitle(namespace, name string) string {
	if namespace == "문서" {
		return name
	}
	return namespace + ":" + name
}

func (d document) title() string {
	return JoinTitle(d.Namespace, d.Title)
}

func (s *Store) document(ctx context.Context, title string) (document, error) {
	ns, name := SplitTitle(title)
	var d document
	err := s.db.Collection("documents").FindOne(ctx, bson.M{"namespace": ns, "title": name}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return document{}, ErrNotFound
	}
	if err != nil {
		return document{}, err
	}
	if d.UUID == "" || d.title() != title {
		return document{}, ErrForbidden
	}
	return d, nil
}

func (h history) revision(d document) (Revision, error) {
	if h.Hidden || h.Troll || h.Document == "" || h.Document != d.UUID || h.Rev <= 0 || h.UUID == "" {
		return Revision{}, ErrForbidden
	}
	ns, name := SplitTitle(d.title())
	if ns != d.Namespace || name != d.Title {
		return Revision{}, ErrForbidden
	}
	r := Revision{ID: h.UUID, DocumentID: d.UUID, Title: d.title(), Rev: h.Rev, Time: h.CreatedAt, AuthorID: h.User, Author: "익명", FileKey: h.FileKey}
	switch h.Type {
	case 3:
		r.Action = "move"
	case 5:
		r.Action = "revert"
	}
	r.SummaryHidden = h.HideLog
	if !h.HideLog {
		r.Summary = h.Log
	}
	if h.Content != nil {
		r.Text = *h.Content
	} else {
		r.Deleted = true
	}
	return r, nil
}

func (s *Store) legacyGet(ctx context.Context, title string, rev int) (Revision, error) {
	d, err := s.document(ctx, title)
	if err != nil {
		return Revision{}, err
	}
	filter := bson.M{"document": d.UUID}
	if rev > 0 {
		filter["rev"] = rev
	}
	var h history
	err = s.db.Collection("histories").FindOne(ctx, filter, options.FindOne().SetSort(bson.D{{Key: "rev", Value: -1}})).Decode(&h)
	if errors.Is(err, mongo.ErrNoDocuments) {
		if rev == 0 {
			return Revision{}, ErrForbidden
		}
		return Revision{}, ErrNotFound
	}
	if err != nil {
		return Revision{}, err
	}
	r, err := h.revision(d)
	if err != nil {
		return Revision{}, err
	}
	if rev == 0 && (!h.Latest || d.ContentExists == r.Deleted) {
		return Revision{}, ErrForbidden
	}
	rows := []Revision{r}
	if err = s.authors(ctx, rows); err != nil {
		return Revision{}, err
	}
	return rows[0], nil
}

func (s *Store) authors(ctx context.Context, rows []Revision) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.AuthorID)
	}
	cur, err := s.db.Collection("users").Find(ctx, bson.M{"type": 1, "uuid": bson.M{"$in": ids}}, options.Find().SetProjection(bson.M{"uuid": 1, "name": 1}))
	if err != nil {
		return err
	}
	defer cur.Close(ctx)
	names := map[string]string{}
	for cur.Next(ctx) {
		var u struct{ UUID, Name string }
		if err := cur.Decode(&u); err != nil {
			return err
		}
		if u.UUID != "" && u.Name != "" {
			names[u.UUID] = u.Name
		}
	}
	if err := cur.Err(); err != nil {
		return err
	}
	for i, r := range rows {
		if name := names[r.AuthorID]; name != "" {
			rows[i].Author = name
		}
	}
	return nil
}
