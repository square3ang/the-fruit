package store

import (
	"context"
	"math"
	"slices"
)

// LatestMetadata skips text transfer for suggestions and random page selection.
// As with Search, callers must still enforce read ACLs.
func (s *Store) LatestMetadata(ctx context.Context) ([]Revision, error) {
	if s.memory != nil {
		rows, err := s.Search(ctx, "", math.MaxInt)
		for i := range rows {
			rows[i].Text = ""
		}
		return rows, err
	}
	rows, err := s.mongoRows(ctx, "", math.MaxInt, true, false)
	if err != nil {
		return nil, err
	}
	return s.visibleRevisions(ctx, slices.DeleteFunc(rows, func(row Revision) bool { return row.Deleted }))
}
