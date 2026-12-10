package events

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
)

// Team errors.
var (
	ErrUserNotFound  = errors.New("no active account uses that email; ask them to sign up first")
	ErrAlreadyMember = errors.New("that person is already on this event's team")
	ErrNotMember     = errors.New("that person is not on this event's team")
	ErrLastAdmin     = errors.New("an event must keep at least one admin")
)

// MemberView is a team member as shown to the team.
type MemberView struct {
	UserID  string    `json:"userId"`
	Name    string    `json:"name"`
	Email   string    `json:"email"`
	Role    string    `json:"role"`
	AddedAt time.Time `json:"addedAt"`
}

func validRole(r string) bool { return r == RoleAdmin || r == RoleCoordinator }

// Members lists an event's team (any team member may view it).
func (s *Service) Members(ctx context.Context, a Actor, id bson.ObjectID) ([]MemberView, string, error) {
	_, role, err := s.authorize(ctx, a, id, needView)
	if err != nil {
		return nil, "", err
	}
	cur, err := s.D.Collection(db.CollEventMembers).Find(ctx, bson.M{"eventId": id},
		options.Find().SetSort(bson.D{{Key: "addedAt", Value: 1}}))
	if err != nil {
		return nil, "", err
	}
	var ms []Member
	if err := cur.All(ctx, &ms); err != nil {
		return nil, "", err
	}
	ids := make([]bson.ObjectID, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.UserID)
	}
	users, err := s.userBasics(ctx, ids)
	if err != nil {
		return nil, "", err
	}
	out := make([]MemberView, 0, len(ms))
	for _, m := range ms {
		u := users[m.UserID]
		out = append(out, MemberView{UserID: m.UserID.Hex(), Name: u.Name, Email: u.Email, Role: m.Role, AddedAt: m.AddedAt})
	}
	return out, role, nil
}

type userBasic struct {
	ID    bson.ObjectID `bson:"_id"`
	Name  string        `bson:"name"`
	Email string        `bson:"email"`
}

func (s *Service) userBasics(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]userBasic, error) {
	out := map[bson.ObjectID]userBasic{}
	if len(ids) == 0 {
		return out, nil
	}
	cur, err := s.D.Collection(db.CollUsers).Find(ctx, bson.M{"_id": bson.M{"$in": ids}},
		options.Find().SetProjection(bson.M{"name": 1, "email": 1}))
	if err != nil {
		return nil, err
	}
	var us []userBasic
	if err := cur.All(ctx, &us); err != nil {
		return nil, err
	}
	for _, u := range us {
		out[u.ID] = u
	}
	return out, nil
}

// guardAdmins serialises concurrent changes to an event's admins: every transaction that could
// remove an admin writes this document first, so two such transactions conflict and the loser
// re-counts after the winner commits (snapshot isolation alone permits write skew).
func (s *Service) guardAdmins(tx context.Context, eventID bson.ObjectID) error {
	_, err := s.D.Collection(db.CollCounters).UpdateOne(tx, bson.M{"_id": "guard:event-admins:" + eventID.Hex()},
		bson.M{"$inc": bson.M{"seq": 1}}, options.UpdateOne().SetUpsert(true))
	return err
}

func (s *Service) countAdmins(tx context.Context, eventID bson.ObjectID) (int64, error) {
	return s.D.Collection(db.CollEventMembers).CountDocuments(tx, bson.M{"eventId": eventID, "role": RoleAdmin})
}

// teamChange bumps the event's version and logs a team revision in tx.
func (s *Service) teamChange(tx context.Context, a Actor, id bson.ObjectID, action string, change Change) error {
	cur, err := s.load(tx, id)
	if err != nil {
		return err
	}
	if cur.Deleted() {
		return ErrEventDeleted
	}
	next := *cur
	return s.commit(tx, a, cur, &next, action, nil, []Change{change})
}

// AddMember adds an existing account to the team (admins only).
func (s *Service) AddMember(ctx context.Context, a Actor, id bson.ObjectID, rawEmail, role string) (*MemberView, error) {
	if _, _, err := s.authorize(ctx, a, id, needAdmin); err != nil {
		return nil, err
	}
	if !validRole(role) {
		return nil, invalid("role", "Choose admin or coordinator")
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(rawEmail))
	if err != nil {
		return nil, invalid("email", "Enter a valid email address")
	}
	var u struct {
		ID       bson.ObjectID `bson:"_id"`
		Name     string        `bson:"name"`
		Email    string        `bson:"email"`
		Stub     bool          `bson:"stub"`
		Disabled bool          `bson:"disabled"`
		Anon     any           `bson:"anonymisedAt"`
	}
	err = s.D.Collection(db.CollUsers).FindOne(ctx, bson.M{"email": strings.ToLower(addr.Address)}).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) || (err == nil && (u.Stub || u.Disabled || u.Anon != nil)) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		if _, err := s.D.Collection(db.CollEventMembers).InsertOne(tx, Member{
			ID: bson.NewObjectID(), EventID: id, UserID: u.ID, Role: role, AddedBy: a.UserID, AddedAt: now,
		}); err != nil {
			if db.IsDuplicateKey(err) {
				return ErrAlreadyMember
			}
			return err
		}
		return s.teamChange(tx, a, id, ActMemberAdded, Change{Field: "member", To: bson.M{"userId": u.ID.Hex(), "role": role}})
	})
	if err != nil {
		return nil, err
	}
	return &MemberView{UserID: u.ID.Hex(), Name: u.Name, Email: u.Email, Role: role, AddedAt: now}, nil
}

// ChangeRole switches a member between admin and coordinator (admins only). The last admin
// cannot be demoted.
func (s *Service) ChangeRole(ctx context.Context, a Actor, id, userID bson.ObjectID, role string) error {
	if _, _, err := s.authorize(ctx, a, id, needAdmin); err != nil {
		return err
	}
	if !validRole(role) {
		return invalid("role", "Choose admin or coordinator")
	}
	return db.WithTx(ctx, s.Client, func(tx context.Context) error {
		if err := s.guardAdmins(tx, id); err != nil {
			return err
		}
		var m Member
		err := s.D.Collection(db.CollEventMembers).FindOne(tx, bson.M{"eventId": id, "userId": userID}).Decode(&m)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return ErrNotMember
		}
		if err != nil {
			return err
		}
		if m.Role == role {
			return nil
		}
		if _, err := s.D.Collection(db.CollEventMembers).UpdateOne(tx, bson.M{"_id": m.ID}, bson.M{"$set": bson.M{"role": role}}); err != nil {
			return err
		}
		if n, err := s.countAdmins(tx, id); err != nil {
			return err
		} else if n == 0 {
			return ErrLastAdmin
		}
		return s.teamChange(tx, a, id, ActMemberChanged, Change{Field: "member",
			From: bson.M{"userId": userID.Hex(), "role": m.Role}, To: bson.M{"userId": userID.Hex(), "role": role}})
	})
}

// RemoveMember removes someone from the team. Admins may remove anyone; any member may remove
// themselves. The last admin cannot be removed.
func (s *Service) RemoveMember(ctx context.Context, a Actor, id, userID bson.ObjectID) error {
	n := needAdmin
	if userID == a.UserID {
		n = needView
	}
	if _, _, err := s.authorize(ctx, a, id, n); err != nil {
		return err
	}
	return db.WithTx(ctx, s.Client, func(tx context.Context) error {
		if err := s.guardAdmins(tx, id); err != nil {
			return err
		}
		var m Member
		err := s.D.Collection(db.CollEventMembers).FindOneAndDelete(tx, bson.M{"eventId": id, "userId": userID}).Decode(&m)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return ErrNotMember
		}
		if err != nil {
			return err
		}
		if n, err := s.countAdmins(tx, id); err != nil {
			return err
		} else if n == 0 {
			return ErrLastAdmin
		}
		return s.teamChange(tx, a, id, ActMemberRemoved, Change{Field: "member", From: bson.M{"userId": userID.Hex(), "role": m.Role}})
	})
}

// TeamRef names an event in an account-deletion conflict.
type TeamRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// SoleAdminOf lists the live (not deleted) events on which uid is the only admin. Such an
// account can't be deleted until another admin is added (plan R3: DELETE /api/me → 409).
func (s *Service) SoleAdminOf(ctx context.Context, uid bson.ObjectID) ([]TeamRef, error) {
	cur, err := s.D.Collection(db.CollEventMembers).Find(ctx, bson.M{"userId": uid, "role": RoleAdmin})
	if err != nil {
		return nil, err
	}
	var ms []Member
	if err := cur.All(ctx, &ms); err != nil {
		return nil, err
	}
	out := []TeamRef{}
	for _, m := range ms {
		e, err := s.load(ctx, m.EventID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, err
		}
		if e.Deleted() {
			continue
		}
		n, err := s.countAdmins(ctx, m.EventID)
		if err != nil {
			return nil, err
		}
		if n <= 1 {
			out = append(out, TeamRef{ID: e.ID.Hex(), Title: e.Title})
		}
	}
	return out, nil
}

// LeaveAllTeams removes uid from the team of every live event, inside the caller's transaction,
// logging a member_removed revision on each (actor: the leaving user). It fails with
// ErrLastAdmin if that would leave an event without an admin. Memberships of deleted events are
// kept (IDs only), so a restored event still has its admins.
func (s *Service) LeaveAllTeams(tx context.Context, a Actor) (int, error) {
	cur, err := s.D.Collection(db.CollEventMembers).Find(tx, bson.M{"userId": a.UserID})
	if err != nil {
		return 0, err
	}
	var ms []Member
	if err := cur.All(tx, &ms); err != nil {
		return 0, err
	}
	left := 0
	for _, m := range ms {
		e, err := s.load(tx, m.EventID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return left, err
		}
		if e.Deleted() {
			continue
		}
		if m.Role == RoleAdmin {
			if err := s.guardAdmins(tx, m.EventID); err != nil {
				return left, err
			}
		}
		if _, err := s.D.Collection(db.CollEventMembers).DeleteOne(tx, bson.M{"_id": m.ID}); err != nil {
			return left, err
		}
		if m.Role == RoleAdmin {
			if n, err := s.countAdmins(tx, m.EventID); err != nil {
				return left, err
			} else if n == 0 {
				return left, ErrLastAdmin
			}
		}
		if err := s.teamChange(tx, a, m.EventID, ActMemberRemoved, Change{Field: "member", From: bson.M{"userId": a.UserID.Hex(), "role": m.Role}}); err != nil {
			return left, err
		}
		left++
	}
	return left, nil
}
