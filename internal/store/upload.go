package store

import (
	"context"
	"strings"
)

// SaveUpload commits the file reference and description in one revision.
func (s *Store) SaveUpload(ctx context.Context, e Edit, key string) (Revision, error) {
	if e.AuthorID == "" || e.Delete || !strings.HasPrefix(e.Title, "파일:") || !imageKey.MatchString(key) || strings.HasSuffix(key, ".svg") {
		return Revision{}, ErrForbidden
	}
	return s.save(ctx, e, &key)
}

func (r Revision) FileURL(base string) (string, error) {
	if r.Deleted || !strings.HasPrefix(r.Title, "파일:") || base == "" || r.FileKey == "" {
		return "", ErrNotFound
	}
	return objectURL(base, r.FileKey)
}

// RevertFile references the original object without copying or overwriting it.
func (s *Store) RevertFile(ctx context.Context, e Edit, doc Revision) (Revision, error) {
	if e.AuthorID == "" || e.Delete || doc.Deleted || doc.Title != e.Title || doc.Text != e.Text || doc.Rev < 1 || doc.Rev > e.Base || !strings.HasPrefix(doc.Title, "파일:") || (doc.FileKey != "" && !imageKey.MatchString(doc.FileKey)) {
		return Revision{}, ErrForbidden
	}
	return s.save(ctx, e, &doc.FileKey)
}
