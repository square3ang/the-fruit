package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const requests = "koball_edit_requests"

// The original proposal and the deciding account form the request's audit trail.
type EditRequest struct {
	ID                                   string `bson:"_id"`
	Edit                                 `bson:",inline"`
	Status, Reviewer, ReviewerID, Reason string
	Created, Modified, Decided           time.Time
	Version, Delta                       int
	Unread                               bool
}

func (q EditRequest) State() string {
	switch q.Status {
	case "open":
		return "검토 대기"
	case "accepted":
		return "승인"
	case "rejected":
		return "거절"
	case "withdrawn":
		return "철회"
	default:
		return "처리 중"
	}
}

func (s *Store) CreateRequest(ctx context.Context, e Edit, delta int) (string, error) {
	if s.db == nil || e.AuthorID == "" || e.Delete {
		return "", ErrForbidden
	}
	q := EditRequest{ID: bson.NewObjectID().Hex(), Edit: e, Created: time.Now().UTC(), Status: "open", Delta: delta}
	_, err := s.db.Collection(requests).InsertOne(ctx, q)
	return q.ID, err
}

func (s *Store) ReviseRequest(ctx context.Context, q EditRequest, actorID, text, summary string, delta int) error {
	if actorID == "" || actorID != q.AuthorID || s.db == nil {
		return ErrForbidden
	}
	filter := bson.M{"_id": q.ID, "authorid": actorID, "status": "open", "version": q.Version}
	changes := bson.M{"text": text, "summary": summary, "modified": time.Now().UTC(), "delta": delta}
	result, err := s.db.Collection(requests).UpdateOne(ctx, filter, bson.M{"$set": changes, "$inc": bson.M{"version": 1}})
	if err == nil && result.MatchedCount == 0 {
		return ErrConflict
	}
	return err
}

func (s *Store) Request(ctx context.Context, id string) (EditRequest, error) {
	var q EditRequest
	if s.db == nil {
		return q, ErrNotFound
	}
	err := s.db.Collection(requests).FindOne(ctx, bson.M{"_id": id}).Decode(&q)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = ErrNotFound
	}
	return q, err
}

func (s *Store) Requests(ctx context.Context, title, author, id, status, before string, unread bool) ([]EditRequest, error) {
	if s.db == nil {
		return nil, nil
	}
	filter := bson.M{}
	for k, v := range map[string]string{"title": title, "author": author, "authorid": id} {
		if v != "" {
			filter[k] = v
		}
	}
	order, op := -1, "$lt"
	switch status {
	case "old":
		order, op = 1, "$gt"
		filter["status"] = "open"
	case "closed":
		filter["status"] = bson.M{"$in": bson.A{"accepted", "rejected", "withdrawn"}}
	case "declined":
		filter["status"] = bson.M{"$in": bson.A{"rejected", "withdrawn"}}
	case "open", "accepted", "rejected", "withdrawn":
		filter["status"] = status
	case "":
	default:
		return nil, ErrNotFound
	}
	if before != "" {
		filter["_id"] = bson.M{op: before}
	}
	if unread {
		filter["unread"] = true
	}
	opts := options.Find().SetSort(bson.D{{Key: "_id", Value: order}}).SetLimit(31).
		SetProjection(bson.M{"text": 0, "summary": 0, "reason": 0})
	cur, err := s.db.Collection(requests).Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	var rows []EditRequest
	err = cur.All(ctx, &rows)
	return rows, err
}

func (s *Store) DecideRequest(ctx context.Context, q EditRequest, action, name, id, reason string) error {
	if id == "" || s.db == nil {
		return ErrForbidden
	}
	c := s.db.Collection(requests)
	update := func(from string, fields bson.M) error {
		result, err := c.UpdateOne(ctx, bson.M{"_id": q.ID, "status": from, "version": q.Version}, bson.M{"$set": fields})
		if err == nil && result.MatchedCount == 0 {
			return ErrConflict
		}
		return err
	}
	own := q.AuthorID == id
	if action == "read" && own && q.Unread {
		return update(q.Status, bson.M{"unread": false})
	}
	state := map[string]string{"accept": "accepted", "reject": "rejected", "withdraw": "withdrawn"}[action]
	if state == "" || own != (action == "withdraw") {
		return ErrForbidden
	}
	decision := bson.M{"reviewer": name, "reviewerid": id, "decided": time.Now().UTC(), "reason": reason, "status": state, "unread": !own}
	if action != "accept" {
		return update("open", decision)
	}

	// Standalone MongoDB has no multi-document transactions. Claim before
	// saving so a simultaneous withdrawal cannot invalidate a published edit.
	// Finish this bounded sequence even if the browser disconnects.
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	decision["status"] = "processing"
	decision["unread"] = false
	if err := update("open", decision); err != nil {
		return err
	}
	e := q.Edit
	e.Summary = strings.TrimSpace("편집 요청 #" + q.ID + " 승인: " + name + " · " + e.Summary)
	_, err := s.Save(ctx, e)
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
		if reset := update("processing", bson.M{"status": "open", "reviewer": "", "reviewerid": "", "reason": "", "decided": time.Time{}}); reset != nil {
			return reset
		}
		return err
	}
	// An ambiguous insert error must not reopen a potentially applied request.
	if err != nil {
		return err
	}
	return update("processing", bson.M{"status": "accepted", "unread": true})
}
