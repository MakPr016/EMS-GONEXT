package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/audit"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/outbox"
	"gonext/internal/password"
	"gonext/internal/phone"
	"gonext/internal/ratelimit"
	"gonext/internal/secure"
)

// Service implements the account flows. Construct it with Default (routes) or directly (tests).
type Service struct {
	Client         *mongo.Client
	D              *mongo.Database
	Keys           []config.SigningKey
	Sealer         *secure.Sealer
	Sender         *outbox.Sender // nil = do not attempt immediate sends
	ConsentVersion string
	Now            func() time.Time
	// PerEmailLimit caps verification/reset/claim/notice emails per address (default 3/hour).
	PerEmailLimit ratelimit.Rule
}

// Default builds the Service from configuration and the shared client.
func Default() (*Service, error) {
	a, err := config.LoadAuth()
	if err != nil {
		return nil, err
	}
	c, err := db.Client()
	if err != nil {
		return nil, err
	}
	d, err := db.DB()
	if err != nil {
		return nil, err
	}
	sealer, err := secure.NewSealer(a.DataEncKey)
	if err != nil {
		return nil, err
	}
	sender, err := outbox.DefaultSender()
	if err != nil {
		return nil, err
	}
	return &Service{Client: c, D: d, Keys: a.JWTKeys, Sealer: sealer, Sender: sender, ConsentVersion: a.ConsentVersion}, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) emailRule() ratelimit.Rule {
	if s.PerEmailLimit.Limit > 0 {
		return s.PerEmailLimit
	}
	return ratelimit.Rule{Bucket: "email", Limit: 3, Window: time.Hour}
}

// Errors surfaced to handlers (mapped to HTTP statuses there).
var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrInvalidToken       = errors.New("link is invalid or has expired")
	ErrTOTPRequired       = errors.New("totp code required")
	ErrTOTPInvalid        = errors.New("invalid code")
	ErrTOTPAlreadyEnabled = errors.New("two-factor authentication is already enabled")
	ErrTOTPMandatory      = errors.New("super-admins must keep two-factor authentication enabled")
	ErrTooManyAttempts    = errors.New("too many attempts; sign in again")
)

// ValidationError carries a field-level message.
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &ValidationError{Field: field, Message: msg} }

// NormalizeEmail validates and lower-cases an address.
func NormalizeEmail(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Address != raw || len(raw) > 254 || !strings.Contains(raw, "@") {
		return "", invalid("email", "Enter a valid email address")
	}
	return strings.ToLower(raw), nil
}

func cleanName(raw string) (string, error) {
	n := strings.Join(strings.Fields(raw), " ")
	if n == "" || utf8.RuneCountInString(n) > 200 {
		return "", invalid("name", "Enter your name (up to 200 characters)")
	}
	return n, nil
}

// ---------------------------------------------------------------------------------------------
// Email tokens
// ---------------------------------------------------------------------------------------------

var tokenPaths = map[string]string{"verify": "/verify-email", "reset": "/reset-password", "claim": "/claim"}

// issueEmailToken stores a single-use token and enqueues its email (same transaction ctx).
func (s *Service) issueEmailToken(ctx context.Context, uid bson.ObjectID, purpose, kind, to, name string, ttl time.Duration) (bson.ObjectID, error) {
	tok := secure.RandomToken(32)
	now := s.now()
	if _, err := s.D.Collection(db.CollEmailTokens).InsertOne(ctx, bson.M{
		"userId": uid, "purpose": purpose, "tokenHash": HashToken(tok), "expiresAt": now.Add(ttl), "createdAt": now,
	}); err != nil {
		return bson.ObjectID{}, err
	}
	return outbox.Enqueue(ctx, s.D, outbox.Msg{Kind: kind, To: to, Payload: bson.M{
		"Name": name, "path": tokenPaths[purpose], "tokenEnc": outbox.SealToken(s.Sealer, kind, tok),
	}})
}

// consumeEmailToken atomically marks a token used and returns its user id.
func (s *Service) consumeEmailToken(ctx context.Context, tok string, purposes ...string) (bson.ObjectID, string, error) {
	var t struct {
		UserID  bson.ObjectID `bson:"userId"`
		Purpose string        `bson:"purpose"`
	}
	err := s.D.Collection(db.CollEmailTokens).FindOneAndUpdate(ctx,
		bson.M{"tokenHash": HashToken(tok), "purpose": bson.M{"$in": purposes}, "usedAt": nil, "expiresAt": bson.M{"$gt": s.now()}},
		bson.M{"$set": bson.M{"usedAt": s.now()}}).Decode(&t)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return bson.ObjectID{}, "", ErrInvalidToken
	}
	return t.UserID, t.Purpose, err
}

func (s *Service) sendNow(ctx context.Context, id bson.ObjectID) {
	if s.Sender != nil && !id.IsZero() {
		_ = s.Sender.SendNow(ctx, id) // best effort; cron retries
	}
}

// emailAllowed applies the per-target-email limit. Exceeding it silently skips the email (the
// response stays generic so it reveals nothing).
func (s *Service) emailAllowed(ctx context.Context, email string) bool {
	return ratelimit.Hit(ctx, s.D, s.emailRule(), "email:"+secure.SHA256Hex(email), s.now()).Allowed
}

// ---------------------------------------------------------------------------------------------
// Register / verify / resend
// ---------------------------------------------------------------------------------------------

// RegisterInput is the registration form.
type RegisterInput struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Phone    string `json:"phone"`
	Password string `json:"password"`
	Consent  bool   `json:"consent"`
}

// Register creates an unverified account and emails a verification link. The outcome is never
// revealed: for an existing account it emails a notice (or a claim link for a stub) instead.
func (s *Service) Register(ctx context.Context, in RegisterInput) error {
	name, err := cleanName(in.Name)
	if err != nil {
		return err
	}
	email, err := NormalizeEmail(in.Email)
	if err != nil {
		return err
	}
	var ph any
	if strings.TrimSpace(in.Phone) != "" {
		p, err := phone.Normalize(in.Phone)
		if err != nil {
			return invalid("phone", err.Error())
		}
		ph = p
	}
	if err := password.Validate(in.Password); err != nil {
		return invalid("password", err.Error())
	}
	if !in.Consent {
		return invalid("consent", "Please accept the privacy notice to continue")
	}
	hash, err := password.Hash(in.Password)
	if err != nil {
		return err
	}
	if !s.emailAllowed(ctx, email) {
		return nil
	}
	now := s.now()
	var outboxID bson.ObjectID
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		res, err := s.D.Collection(db.CollUsers).InsertOne(tx, bson.M{
			"email": email, "name": name, "phone": ph, "passwordHash": hash, "emailVerifiedAt": nil,
			"tokenVersion": 0, "isSuperAdmin": false, "canCreateEvents": false, "disabled": false, "stub": false,
			"createdAt": now, "consentAt": now, "consentVersion": s.ConsentVersion,
		})
		if err != nil {
			return err
		}
		outboxID, err = s.issueEmailToken(tx, res.InsertedID.(bson.ObjectID), "verify", "verify_email", email, name, VerifyTokenTTL)
		return err
	})
	if db.IsDuplicateKey(err) {
		return s.registerExisting(ctx, email)
	}
	if err != nil {
		return err
	}
	s.sendNow(ctx, outboxID)
	return nil
}

func (s *Service) registerExisting(ctx context.Context, email string) error {
	var u User
	if err := s.D.Collection(db.CollUsers).FindOne(ctx, bson.M{"email": email}).Decode(&u); err != nil {
		return nil
	}
	if u.Disabled || u.AnonymisedAt != nil {
		return nil
	}
	var id bson.ObjectID
	err := db.WithTx(ctx, s.Client, func(tx context.Context) error {
		var err error
		if u.Stub {
			id, err = s.issueEmailToken(tx, u.ID, "claim", "account_claim", u.Email, u.Name, ClaimTokenTTL)
		} else {
			id, err = s.issueEmailToken(tx, u.ID, "reset", "register_attempt", u.Email, u.Name, ResetTokenTTL)
		}
		return err
	})
	if err != nil {
		return err
	}
	s.sendNow(ctx, id)
	return nil
}

// VerifyEmail confirms an address.
func (s *Service) VerifyEmail(ctx context.Context, tok string) error {
	uid, _, err := s.consumeEmailToken(ctx, tok, "verify")
	if err != nil {
		return err
	}
	_, err = s.D.Collection(db.CollUsers).UpdateOne(ctx, bson.M{"_id": uid, "emailVerifiedAt": nil},
		bson.M{"$set": bson.M{"emailVerifiedAt": s.now()}})
	return err
}

// ResendVerification re-sends a verification link (generic outcome).
func (s *Service) ResendVerification(ctx context.Context, rawEmail string) error {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return err
	}
	var u User
	if err := s.D.Collection(db.CollUsers).FindOne(ctx, bson.M{"email": email}).Decode(&u); err != nil {
		return nil
	}
	if u.EmailVerifiedAt != nil || u.Stub || u.Disabled || !s.emailAllowed(ctx, email) {
		return nil
	}
	var id bson.ObjectID
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		var err error
		id, err = s.issueEmailToken(tx, u.ID, "verify", "verify_email", u.Email, u.Name, VerifyTokenTTL)
		return err
	})
	if err == nil {
		s.sendNow(ctx, id)
	}
	return err
}

// ---------------------------------------------------------------------------------------------
// Password reset / claim / change
// ---------------------------------------------------------------------------------------------

// ForgotPassword emails a reset link (or a claim link to a stub). Generic outcome.
func (s *Service) ForgotPassword(ctx context.Context, rawEmail string) error {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return err
	}
	var u User
	if err := s.D.Collection(db.CollUsers).FindOne(ctx, bson.M{"email": email}).Decode(&u); err != nil {
		return nil
	}
	if u.Disabled || u.AnonymisedAt != nil || !s.emailAllowed(ctx, email) {
		return nil
	}
	var id bson.ObjectID
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		var err error
		if u.Stub {
			id, err = s.issueEmailToken(tx, u.ID, "claim", "account_claim", u.Email, u.Name, ClaimTokenTTL)
		} else {
			id, err = s.issueEmailToken(tx, u.ID, "reset", "password_reset", u.Email, u.Name, ResetTokenTTL)
		}
		return err
	})
	if err == nil {
		s.sendNow(ctx, id)
	}
	return err
}

// ResetPassword sets a new password from a reset or claim link. It proves control of the
// mailbox, so it also verifies the email and claims a stub. Every session is revoked and
// tokenVersion is bumped.
func (s *Service) ResetPassword(ctx context.Context, tok, newPassword, name string, purposes ...string) error {
	if err := password.Validate(newPassword); err != nil {
		return invalid("password", err.Error())
	}
	hash, err := password.Hash(newPassword)
	if err != nil {
		return err
	}
	var cleanedName string
	if strings.TrimSpace(name) != "" {
		if cleanedName, err = cleanName(name); err != nil {
			return err
		}
	}
	now := s.now()
	var uid bson.ObjectID
	err = db.WithTx(ctx, s.Client, func(tx context.Context) error {
		var err error
		uid, _, err = s.consumeEmailToken(tx, tok, purposes...)
		if err != nil {
			return err
		}
		set := bson.M{"passwordHash": hash, "stub": false, "passwordChangedAt": now}
		if cleanedName != "" {
			set["name"] = cleanedName
		}
		res, err := s.D.Collection(db.CollUsers).UpdateOne(tx, bson.M{"_id": uid, "disabled": false, "anonymisedAt": nil},
			bson.M{"$set": set, "$inc": bson.M{"tokenVersion": 1}})
		if err != nil {
			return err
		}
		if res.MatchedCount == 0 {
			return ErrInvalidToken
		}
		_, err = s.D.Collection(db.CollUsers).UpdateOne(tx, bson.M{"_id": uid, "emailVerifiedAt": nil},
			bson.M{"$set": bson.M{"emailVerifiedAt": now}})
		return err
	})
	if err != nil {
		return err
	}
	InvalidateState(uid)
	_, err = RevokeAllForUser(ctx, s.D, uid, bson.ObjectID{}, now)
	_ = audit.Write(ctx, s.D, audit.Entry{ActorID: uid, Action: "password_reset", TargetType: "user", TargetID: uid})
	return err
}

// ChangePassword requires the current password (and TOTP when enabled). Other sessions are
// revoked; the caller re-issues the current session's access token with the new tokenVersion.
func (s *Service) ChangePassword(ctx context.Context, uid, keepSession bson.ObjectID, current, next, totpCode string) error {
	u, err := s.user(ctx, uid)
	if err != nil {
		return err
	}
	if u.PasswordHash == nil || !password.Check(*u.PasswordHash, current) {
		return invalid("currentPassword", "Current password is incorrect")
	}
	if u.TOTPEnabled() {
		if err := s.checkTOTP(ctx, u, totpCode); err != nil {
			return err
		}
	}
	if err := password.Validate(next); err != nil {
		return invalid("newPassword", err.Error())
	}
	hash, err := password.Hash(next)
	if err != nil {
		return err
	}
	now := s.now()
	if _, err := s.D.Collection(db.CollUsers).UpdateOne(ctx, bson.M{"_id": uid},
		bson.M{"$set": bson.M{"passwordHash": hash, "passwordChangedAt": now}, "$inc": bson.M{"tokenVersion": 1}}); err != nil {
		return err
	}
	InvalidateState(uid)
	_, err = RevokeAllForUser(ctx, s.D, uid, keepSession, now)
	_ = audit.Write(ctx, s.D, audit.Entry{ActorID: uid, Action: "password_changed", TargetType: "user", TargetID: uid})
	return err
}

// ---------------------------------------------------------------------------------------------
// Login
// ---------------------------------------------------------------------------------------------

// dummyHash keeps login timing similar for unknown emails.
var dummyHash, _ = password.Hash("timing-equaliser-not-a-real-password")

// LoginResult is either a session or a pending second-factor challenge.
type LoginResult struct {
	User         *User
	SessionID    bson.ObjectID
	RefreshToken string
	AccessToken  string
	PendingToken string // non-empty when a TOTP code is required
}

// Login checks email and password. With TOTP enabled it returns a pending token instead of a
// session.
func (s *Service) Login(ctx context.Context, rawEmail, pw string, meta Meta) (*LoginResult, error) {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		password.Check(dummyHash, pw)
		return nil, ErrInvalidCredentials
	}
	var u User
	err = s.D.Collection(db.CollUsers).FindOne(ctx, bson.M{"email": email}).Decode(&u)
	if err != nil {
		password.Check(dummyHash, pw)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	if u.PasswordHash == nil || !password.Check(*u.PasswordHash, pw) || u.Disabled || u.Stub || u.AnonymisedAt != nil {
		return nil, ErrInvalidCredentials
	}
	if u.TOTPEnabled() {
		tok := secure.RandomToken(32)
		now := s.now()
		if _, err := s.D.Collection(db.CollSessions).InsertOne(ctx, bson.M{
			"userId": u.ID, "kind": KindPendingTOTP, "tokenHash": HashToken(tok), "expiresAt": now.Add(PendingTOTPTTL),
			"createdAt": now, "attempts": 0, "userAgent": meta.ua(), "ip": meta.IP,
		}); err != nil {
			return nil, err
		}
		return &LoginResult{User: &u, PendingToken: tok}, nil
	}
	return s.startSession(ctx, &u, meta)
}

// LoginTOTP completes a pending login with a TOTP or recovery code. At most PendingTOTPMax
// attempts per pending token, which expires after PendingTOTPTTL.
func (s *Service) LoginTOTP(ctx context.Context, pendingToken, code, recoveryCode string, meta Meta) (*LoginResult, error) {
	now := s.now()
	var p Session
	err := s.D.Collection(db.CollSessions).FindOneAndUpdate(ctx,
		bson.M{"tokenHash": HashToken(pendingToken), "kind": KindPendingTOTP, "expiresAt": bson.M{"$gt": now}, "attempts": bson.M{"$lt": PendingTOTPMax}},
		bson.M{"$inc": bson.M{"attempts": 1}}).Decode(&p)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrTooManyAttempts
	}
	if err != nil {
		return nil, err
	}
	u, err := s.user(ctx, p.UserID)
	if err != nil || u.Disabled {
		return nil, ErrInvalidCredentials
	}
	if recoveryCode != "" {
		if err := s.useRecoveryCode(ctx, u.ID, recoveryCode); err != nil {
			return nil, err
		}
	} else if err := s.checkTOTP(ctx, u, code); err != nil {
		return nil, err
	}
	_, _ = s.D.Collection(db.CollSessions).DeleteOne(ctx, bson.M{"_id": p.ID})
	return s.startSession(ctx, u, meta)
}

func (s *Service) startSession(ctx context.Context, u *User, meta Meta) (*LoginResult, error) {
	now := s.now()
	family := bson.NewObjectID()
	sid, rt, err := newSession(ctx, s.D, u.ID, family, meta, now)
	if err != nil {
		return nil, err
	}
	at, err := SignAccess(s.Keys, u.ID.Hex(), sid.Hex(), u.IsSuperAdmin, u.TokenVersion, now)
	if err != nil {
		return nil, err
	}
	return &LoginResult{User: u, SessionID: sid, RefreshToken: rt, AccessToken: at}, nil
}

// Refresh rotates a refresh token and issues a new access token from fresh user state.
func (s *Service) Refresh(ctx context.Context, refreshToken string, meta Meta) (*LoginResult, error) {
	now := s.now()
	r, err := Rotate(ctx, s.Client, s.D, s.Sealer, refreshToken, meta, now)
	if err != nil {
		return nil, err
	}
	st, err := FreshState(ctx, s.D, r.UserID, now)
	if err != nil {
		return nil, err
	}
	if !st.Exists || st.Disabled {
		_, _ = RevokeAllForUser(ctx, s.D, r.UserID, bson.ObjectID{}, now)
		return nil, ErrSessionInvalid
	}
	at, err := SignAccess(s.Keys, r.UserID.Hex(), r.SessionID.Hex(), st.SuperAdmin, st.TokenVersion, now)
	if err != nil {
		return nil, err
	}
	return &LoginResult{SessionID: r.SessionID, RefreshToken: r.RefreshToken, AccessToken: at}, nil
}

// ReissueAccess signs a new access token for an existing session (after a tokenVersion bump).
func (s *Service) ReissueAccess(ctx context.Context, uid, sid bson.ObjectID) (string, error) {
	now := s.now()
	st, err := FreshState(ctx, s.D, uid, now)
	if err != nil {
		return "", err
	}
	return SignAccess(s.Keys, uid.Hex(), sid.Hex(), st.SuperAdmin, st.TokenVersion, now)
}

// ---------------------------------------------------------------------------------------------
// TOTP, recovery codes, step-up
// ---------------------------------------------------------------------------------------------

func (s *Service) user(ctx context.Context, uid bson.ObjectID) (*User, error) {
	var u User
	if err := s.D.Collection(db.CollUsers).FindOne(ctx, bson.M{"_id": uid}).Decode(&u); err != nil {
		return nil, err
	}
	return &u, nil
}

// Me returns the current user.
func (s *Service) Me(ctx context.Context, uid bson.ObjectID) (*User, error) { return s.user(ctx, uid) }

func (s *Service) totpAAD(uid bson.ObjectID) []byte { return []byte("totp:" + uid.Hex()) }

// checkTOTP verifies a code and atomically advances totpLastStep (replay protection across
// concurrent requests).
func (s *Service) checkTOTP(ctx context.Context, u *User, code string) error {
	if !u.TOTPEnabled() {
		return nil
	}
	if strings.TrimSpace(code) == "" {
		return ErrTOTPRequired
	}
	secret, err := s.Sealer.Open(*u.TOTPSecretEnc, s.totpAAD(u.ID))
	if err != nil {
		return fmt.Errorf("decrypt totp secret: %w", err)
	}
	var last int64
	if u.TOTPLastStep != nil {
		last = *u.TOTPLastStep
	}
	step, ok := VerifyTOTP(string(secret), code, s.now(), last)
	if !ok {
		return ErrTOTPInvalid
	}
	res, err := s.D.Collection(db.CollUsers).UpdateOne(ctx,
		bson.M{"_id": u.ID, "$or": bson.A{bson.M{"totpLastStep": nil}, bson.M{"totpLastStep": bson.M{"$lt": step}}}},
		bson.M{"$set": bson.M{"totpLastStep": step}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrTOTPInvalid // the step was consumed concurrently
	}
	return nil
}

func (s *Service) useRecoveryCode(ctx context.Context, uid bson.ObjectID, code string) error {
	h := HashRecoveryCode(code)
	res, err := s.D.Collection(db.CollUsers).UpdateOne(ctx, bson.M{"_id": uid, "recoveryCodeHashes": h},
		bson.M{"$pull": bson.M{"recoveryCodeHashes": h}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrTOTPInvalid
	}
	_ = audit.Write(ctx, s.D, audit.Entry{ActorID: uid, Action: "recovery_code_used", TargetType: "user", TargetID: uid})
	return nil
}

// TOTPSetup is returned when starting enrolment.
type TOTPSetup struct {
	Secret     string `json:"secret"`
	OTPAuthURL string `json:"otpauthUrl"`
}

// BeginTOTP stores a pending secret and returns it for the authenticator app.
func (s *Service) BeginTOTP(ctx context.Context, uid bson.ObjectID) (*TOTPSetup, error) {
	u, err := s.user(ctx, uid)
	if err != nil {
		return nil, err
	}
	if u.TOTPEnabled() {
		return nil, ErrTOTPAlreadyEnabled
	}
	secret := NewTOTPSecret()
	if _, err := s.D.Collection(db.CollUsers).UpdateOne(ctx, bson.M{"_id": uid},
		bson.M{"$set": bson.M{"totpPendingSecretEnc": s.Sealer.Seal([]byte(secret), s.totpAAD(uid))}}); err != nil {
		return nil, err
	}
	return &TOTPSetup{Secret: secret, OTPAuthURL: OTPAuthURL("gonext", u.Email, secret)}, nil
}

// EnableTOTP confirms enrolment with a code and returns fresh recovery codes (shown once).
func (s *Service) EnableTOTP(ctx context.Context, uid bson.ObjectID, code string) ([]string, error) {
	u, err := s.user(ctx, uid)
	if err != nil {
		return nil, err
	}
	if u.TOTPEnabled() {
		return nil, ErrTOTPAlreadyEnabled
	}
	if u.TOTPPendingSecretEnc == nil {
		return nil, invalid("code", "Start setup first")
	}
	secret, err := s.Sealer.Open(*u.TOTPPendingSecretEnc, s.totpAAD(uid))
	if err != nil {
		return nil, err
	}
	step, ok := VerifyTOTP(string(secret), code, s.now(), 0)
	if !ok {
		return nil, ErrTOTPInvalid
	}
	plain, hashes := NewRecoveryCodes(RecoveryCodeCount)
	res, err := s.D.Collection(db.CollUsers).UpdateOne(ctx, bson.M{"_id": uid, "totpPendingSecretEnc": *u.TOTPPendingSecretEnc},
		bson.M{
			"$set":   bson.M{"totpSecretEnc": *u.TOTPPendingSecretEnc, "totpEnabledAt": s.now(), "totpLastStep": step, "recoveryCodeHashes": hashes},
			"$unset": bson.M{"totpPendingSecretEnc": ""},
		})
	if err != nil {
		return nil, err
	}
	if res.MatchedCount == 0 {
		return nil, ErrTOTPInvalid
	}
	InvalidateState(uid)
	_ = audit.Write(ctx, s.D, audit.Entry{ActorID: uid, Action: "totp_enabled", TargetType: "user", TargetID: uid})
	return plain, nil
}

// DisableTOTP removes the second factor (step-up checked by the caller). Super-admins cannot.
func (s *Service) DisableTOTP(ctx context.Context, uid bson.ObjectID) error {
	u, err := s.user(ctx, uid)
	if err != nil {
		return err
	}
	if u.IsSuperAdmin {
		return ErrTOTPMandatory
	}
	if _, err := s.D.Collection(db.CollUsers).UpdateOne(ctx, bson.M{"_id": uid},
		bson.M{"$unset": bson.M{"totpSecretEnc": "", "totpPendingSecretEnc": "", "totpEnabledAt": "", "totpLastStep": "", "recoveryCodeHashes": ""}}); err != nil {
		return err
	}
	InvalidateState(uid)
	_ = audit.Write(ctx, s.D, audit.Entry{ActorID: uid, Action: "totp_disabled", TargetType: "user", TargetID: uid})
	return nil
}

// RegenerateRecoveryCodes replaces the recovery codes (step-up checked by the caller).
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, uid bson.ObjectID) ([]string, error) {
	plain, hashes := NewRecoveryCodes(RecoveryCodeCount)
	res, err := s.D.Collection(db.CollUsers).UpdateOne(ctx, bson.M{"_id": uid, "totpSecretEnc": bson.M{"$type": "string"}},
		bson.M{"$set": bson.M{"recoveryCodeHashes": hashes}})
	if err != nil {
		return nil, err
	}
	if res.MatchedCount == 0 {
		return nil, invalid("totp", "Enable two-factor authentication first")
	}
	_ = audit.Write(ctx, s.D, audit.Entry{ActorID: uid, Action: "recovery_codes_regenerated", TargetType: "user", TargetID: uid})
	return plain, nil
}

// StepUp re-authenticates within a session (password, plus TOTP when enabled).
func (s *Service) StepUp(ctx context.Context, uid, sid bson.ObjectID, pw, code string) error {
	u, err := s.user(ctx, uid)
	if err != nil {
		return err
	}
	if u.PasswordHash == nil || !password.Check(*u.PasswordHash, pw) {
		return invalid("password", "Password is incorrect")
	}
	if err := s.checkTOTP(ctx, u, code); err != nil {
		return err
	}
	_, err = s.D.Collection(db.CollSessions).UpdateOne(ctx, bson.M{"_id": sid, "userId": uid, "revokedAt": nil},
		bson.M{"$set": bson.M{"stepUpAt": s.now()}})
	return err
}

// HasRecentStepUp reports whether the session re-authenticated within StepUpWindow.
func (s *Service) HasRecentStepUp(ctx context.Context, sid bson.ObjectID) (bool, error) {
	var sess Session
	err := s.D.Collection(db.CollSessions).FindOne(ctx, bson.M{"_id": sid},
		options.FindOne().SetProjection(bson.M{"stepUpAt": 1})).Decode(&sess)
	if err != nil {
		return false, nil
	}
	return sess.StepUpAt != nil && s.now().Sub(*sess.StepUpAt) <= StepUpWindow, nil
}

// Logout revokes the current session.
func (s *Service) Logout(ctx context.Context, sid bson.ObjectID) error {
	return RevokeSession(ctx, s.D, sid, s.now())
}

// LogoutByRefresh revokes the session identified by a refresh token (and, if that token was
// already rotated, its successor).
func (s *Service) LogoutByRefresh(ctx context.Context, refreshToken string) error {
	var sess Session
	err := s.D.Collection(db.CollSessions).FindOne(ctx, bson.M{"tokenHash": HashToken(refreshToken), "kind": KindRefresh}).Decode(&sess)
	if err != nil {
		return nil
	}
	if sess.ReplacedBy != nil {
		_ = RevokeSession(ctx, s.D, *sess.ReplacedBy, s.now())
	}
	return RevokeSession(ctx, s.D, sess.ID, s.now())
}

// ---------------------------------------------------------------------------------------------
// Super-admin guards (used by the admin users endpoints in Phase 6)
// ---------------------------------------------------------------------------------------------

// ErrLastSuperAdmin protects the platform from losing its last super-admin.
var ErrLastSuperAdmin = errors.New("cannot remove, demote or disable the last super-admin")

// ErrSelfDisable prevents a super-admin from disabling themselves.
var ErrSelfDisable = errors.New("you cannot disable your own account")

// SetSuperAdminFlags changes isSuperAdmin/disabled on target in a transaction that keeps at least
// one active super-admin. tokenVersion is bumped so the change applies within StateTTL.
func (s *Service) SetSuperAdminFlags(ctx context.Context, actor, target bson.ObjectID, isSuperAdmin, disabled *bool) error {
	if disabled != nil && *disabled && actor == target {
		return ErrSelfDisable
	}
	err := db.WithTx(ctx, s.Client, func(tx context.Context) error {
		set := bson.M{}
		if isSuperAdmin != nil {
			set["isSuperAdmin"] = *isSuperAdmin
		}
		if disabled != nil {
			set["disabled"] = *disabled
		}
		if len(set) == 0 {
			return nil
		}
		// Serialise concurrent guard checks: snapshot isolation alone allows write skew (two
		// demotions each seeing one remaining super-admin). Writing a shared guard document makes
		// concurrent transactions conflict, and WithTransaction retries the loser, which then
		// re-counts against the committed state.
		if _, err := s.D.Collection(db.CollCounters).UpdateOne(tx, bson.M{"_id": "guard:superadmins"},
			bson.M{"$inc": bson.M{"seq": 1}}, options.UpdateOne().SetUpsert(true)); err != nil {
			return err
		}
		if _, err := s.D.Collection(db.CollUsers).UpdateOne(tx, bson.M{"_id": target},
			bson.M{"$set": set, "$inc": bson.M{"tokenVersion": 1}}); err != nil {
			return err
		}
		n, err := s.D.Collection(db.CollUsers).CountDocuments(tx, bson.M{"isSuperAdmin": true, "disabled": false, "anonymisedAt": nil})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrLastSuperAdmin
		}
		return nil
	})
	if err == nil {
		InvalidateState(target)
	}
	return err
}
