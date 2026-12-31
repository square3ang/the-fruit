package admin

import (
	"context"
	"errors"
	"slices"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"koballwiki/internal/store"
)

type account struct {
	UUID, Name, Password string
	Permissions          []string
}

func (s *Service) account(ctx context.Context, name string) (account, bool) {
	var a account
	filter := bson.M{"$or": bson.A{bson.M{"name": name}, bson.M{"email": name}}, "type": 1, "usePasswordlessLogin": bson.M{"$in": bson.A{nil, false}}}
	for _, flag := range []string{"totp", "totpSecret", "mfa", "twoFactor", "twoFactorEnabled", "disabled", "blocked"} {
		filter[flag] = bson.M{"$in": bson.A{nil, false}}
	}
	cur, err := s.db.Collection("users").Find(ctx, filter, options.Find().SetLimit(2).SetProjection(bson.M{"name": 1, "uuid": 1, "password": 1, "permissions": 1}))
	if err != nil {
		return a, false
	}
	defer cur.Close(ctx)
	if !cur.Next(ctx) || cur.Decode(&a) != nil || cur.Next(ctx) || cur.Err() != nil {
		return account{}, false
	}
	return a, a.UUID != "" && field(a.Name, 200) && a.Password != ""
}

func (a account) user() User {
	dev := slices.Contains(a.Permissions, "developer")
	return User{ID: a.UUID, Name: a.Name, Admin: dev || slices.Contains(a.Permissions, "admin"), Developer: dev}
}

type rule struct {
	Namespace string
	Document  any
	Type      *int
	Condition *int   `bson:"conditionType"`
	Subject   string `bson:"conditionContent"`
	Action    int    `bson:"actionType"`
	Not       bool
}

// Only the observed namespace allow rules are understood. A document override
// or group membership requires a fresh review before serving the new policy.
func (s *Service) rules(ctx context.Context) []rule {
	if err := s.db.Collection("aclgroupitems").FindOne(ctx, bson.M{}).Err(); !errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err := s.db.Collection("documents").FindOne(ctx, bson.M{"lastReadACL": bson.M{"$ne": -1}}).Err(); !errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	cur, err := s.db.Collection("acls").Find(ctx, bson.M{})
	if err != nil {
		return nil
	}
	var rules []rule
	if err = cur.All(ctx, &rules); err != nil {
		return nil
	}
	return rules
}

func permits(rules []rule, u User, title, action string) bool {
	ns, name := store.SplitTitle(title)
	if name == "" || (action != "read" && u.ID == "") {
		return false
	}
	var granted [8]bool
	var configured [8]bool
	for _, r := range rules {
		if r.Namespace == "" || r.Document != nil || r.Type == nil {
			return false
		}
		if r.Namespace != ns {
			continue
		}
		if *r.Type < 0 || *r.Type >= len(granted) || r.Condition == nil || *r.Condition != 0 || r.Not || r.Action != 1 {
			return false
		}
		configured[*r.Type] = true
		match := false
		switch r.Subject {
		case "any":
			match = true
		case "admin":
			match = u.Admin
		case "match_username_and_document_title":
			match = ns == "사용자" && u.Name == name
		default:
			return false
		}
		granted[*r.Type] = granted[*r.Type] || match
	}
	if !granted[0] {
		return false
	}
	switch action {
	case "read":
		return true
	case "edit", "revert":
		return granted[1]
	case "move", "delete":
		return u.Admin && granted[1] && granted[2] && granted[3] && (action != "move" || permits(rules, User{}, title, "read"))
	case "edit_request":
		return granted[4] && granted[5] && (!configured[6] || granted[6])
	case "discuss", "create_discuss":
		return granted[4] && granted[5]
	}
	return false
}
