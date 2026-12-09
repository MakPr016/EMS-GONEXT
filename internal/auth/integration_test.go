package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/mail"
	"gonext/internal/migrate"
	"gonext/internal/outbox"
	"gonext/internal/secure"
)

type fixture struct {
	svc  *Service
	mail *mail.Memory
	now  time.Time
	mu   sync.Mutex
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	uri := os.Getenv("GONEXT_IT_MONGO_URI")
	if uri == "" {
		t.Skip("GONEXT_IT_MONGO_URI not set")
	}
	c, err := db.Connect(uri, 20)
	if err != nil {
		t.Fatal(err)
	}
	d := c.Database("it_auth_" + strings.ToLower(secure.RandomCrockford(6)))
	ctx := context.Background()
	t.Cleanup(func() {
		_ = d.RunCommand(context.Background(), bson.D{{Key: "dropAllRolesFromDatabase", Value: 1}}).Err()
		_ = d.Drop(context.Background())
		_ = c.Disconnect(context.Background())
	})
	if err := (&migrate.Runner{DB: d}).Up(ctx, 0); err != nil {
		t.Fatal(err)
	}
	sealer, _ := secure.NewSealer(base64.StdEncoding.EncodeToString(secure.RandomBytes(32)))
	mem := &mail.Memory{}
	f := &fixture{mail: mem, now: time.Now().UTC()}
	f.svc = &Service{
		Client: c, D: d, Sealer: sealer, ConsentVersion: "test",
		Keys:   []config.SigningKey{{ID: "k1", Secret: []byte(strings.Repeat("k", 32))}},
		Sender: &outbox.Sender{D: d, Provider: mem, From: "noreply@example.com", AppURL: "https://app.example", Sealer: sealer, MaxPerMinute: 1000},
		Now:    f.clock,
	}
	return f
}

var tokenRe = regexp.MustCompile(`token=([A-Za-z0-9_%\-]+)`)

// lastToken returns the token in the most recent email to `to` with the given subject prefix.
func (f *fixture) lastToken(t *testing.T, to, subject string) string {
	t.Helper()
	msgs := f.mail.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].To == to && strings.HasPrefix(msgs[i].Subject, subject) {
			m := tokenRe.FindStringSubmatch(msgs[i].Text)
			if m == nil {
				t.Fatalf("no token in %q", msgs[i].Text)
			}
			tok, _ := url.QueryUnescape(m[1])
			return tok
		}
	}
	t.Fatalf("no %q email to %s (have %d)", subject, to, len(msgs))
	return ""
}

func (f *fixture) count(t *testing.T, to, subject string) int {
	n := 0
	for _, m := range f.mail.Messages() {
		if m.To == to && strings.HasPrefix(m.Subject, subject) {
			n++
		}
	}
	return n
}

const pw = "a-long-unique-passphrase-26"

func (f *fixture) register(t *testing.T, email string) {
	t.Helper()
	if err := f.svc.Register(context.Background(), RegisterInput{Name: "Test User", Email: email, Password: pw, Consent: true, Phone: "98765 43210"}); err != nil {
		t.Fatal(err)
	}
}

func TestIT_RegisterVerifyLoginGeneric(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.register(t, "Alice@Example.com")
	tok := f.lastToken(t, "alice@example.com", "Confirm your email")
	if err := f.svc.VerifyEmail(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.VerifyEmail(ctx, tok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("token must be single use, got %v", err)
	}
	res, err := f.svc.Login(ctx, "alice@example.com", pw, Meta{})
	if err != nil || res.AccessToken == "" || res.User.EmailVerifiedAt == nil || *res.User.Phone != "+919876543210" {
		t.Fatalf("login: %+v %v", res, err)
	}
	// Registering again with the same email reveals nothing and creates no account: the owner
	// gets a notice instead.
	f.register(t, "alice@example.com")
	if n, _ := f.svc.D.Collection("users").CountDocuments(ctx, bson.M{"email": "alice@example.com"}); n != 1 {
		t.Fatal("duplicate user created")
	}
	if f.count(t, "alice@example.com", "Someone tried to sign up") != 1 {
		t.Fatal("register-attempt notice missing")
	}
	// Wrong password and unknown email produce the same error.
	_, e1 := f.svc.Login(ctx, "alice@example.com", "wrong-password-123", Meta{})
	_, e2 := f.svc.Login(ctx, "nobody@example.com", pw, Meta{})
	if !errors.Is(e1, ErrInvalidCredentials) || !errors.Is(e2, ErrInvalidCredentials) {
		t.Fatalf("errors must be identical: %v / %v", e1, e2)
	}
	// Consent is required; common passwords rejected.
	err = f.svc.Register(ctx, RegisterInput{Name: "B", Email: "b@example.com", Password: pw})
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Field != "consent" {
		t.Fatalf("consent: %v", err)
	}
}

func TestIT_StubClaimOnlyViaEmail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.svc.D.Collection("users").InsertOne(ctx, bson.M{
		"email": "stub@example.com", "name": "Stubby", "passwordHash": nil, "tokenVersion": 0, "isSuperAdmin": false,
		"canCreateEvents": false, "disabled": false, "stub": true, "createdAt": time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Plain registration must NOT take over the stub.
	f.register(t, "stub@example.com")
	if _, err := f.svc.Login(ctx, "stub@example.com", pw, Meta{}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("registration must not grant access to a stub: %v", err)
	}
	tok := f.lastToken(t, "stub@example.com", "Set up your account")
	// A claim token cannot be used on the reset endpoint and vice versa.
	if err := f.svc.ResetPassword(ctx, tok, pw, "", "reset"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("claim token on reset endpoint: %v", err)
	}
	if err := f.svc.ResetPassword(ctx, tok, pw, "Real Name", "claim"); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Login(ctx, "stub@example.com", pw, Meta{})
	if err != nil || res.User.Stub || res.User.EmailVerifiedAt == nil || res.User.Name != "Real Name" {
		t.Fatalf("claimed login: %+v %v", res, err)
	}
}

func TestIT_PerEmailLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.register(t, "c@example.com") // 1 (verify)
	for i := 0; i < 5; i++ {
		_ = f.svc.ForgotPassword(ctx, "c@example.com")
	}
	if got := len(f.mail.Messages()); got != 3 {
		t.Fatalf("per-email limit: want 3 emails in the window, got %d", got)
	}
}

func TestIT_RefreshGraceAndReuse(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.register(t, "r@example.com")
	res, err := f.svc.Login(ctx, "r@example.com", pw, Meta{})
	if err != nil {
		t.Fatal(err)
	}
	// Two concurrent refreshes with the same token → the same successor, family intact.
	var wg sync.WaitGroup
	out := make([]*LoginResult, 2)
	errs := make([]error, 2)
	for i := range out {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out[i], errs[i] = f.svc.Refresh(ctx, res.RefreshToken, Meta{})
		}(i)
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("concurrent refresh errors: %v %v", errs[0], errs[1])
	}
	if out[0].RefreshToken != out[1].RefreshToken || out[0].SessionID != out[1].SessionID {
		t.Fatal("concurrent refreshes must receive the same successor")
	}
	succ := out[0].RefreshToken
	if _, err := f.svc.Refresh(ctx, succ, Meta{}); err != nil {
		t.Fatalf("successor must work: %v", err)
	}
	// Reuse of the original token after the grace window → whole family revoked.
	f.advance(RefreshGrace + time.Second)
	if _, err := f.svc.Refresh(ctx, res.RefreshToken, Meta{}); !errors.Is(err, ErrRefreshReuse) && !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected reuse detection, got %v", err)
	}
	if n, _ := f.svc.D.Collection("sessions").CountDocuments(ctx, bson.M{"userId": res.User.ID, "revokedAt": nil}); n != 0 {
		t.Fatalf("family must be revoked, %d live sessions", n)
	}
}

func TestIT_PasswordResetRevokesSessions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.register(t, "p@example.com")
	s1, _ := f.svc.Login(ctx, "p@example.com", pw, Meta{})
	s2, _ := f.svc.Login(ctx, "p@example.com", pw, Meta{})
	if err := f.svc.ForgotPassword(ctx, "p@example.com"); err != nil {
		t.Fatal(err)
	}
	tok := f.lastToken(t, "p@example.com", "Reset your password")
	if err := f.svc.ResetPassword(ctx, tok, "another-unique-passphrase-9", "", "reset"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*LoginResult{s1, s2} {
		if _, err := f.svc.Refresh(ctx, s.RefreshToken, Meta{}); err == nil {
			t.Fatal("refresh after reset must fail")
		}
	}
	st, _ := FreshState(ctx, f.svc.D, s1.User.ID, time.Now())
	if st.TokenVersion != 1 {
		t.Fatalf("tokenVersion must be bumped, got %d", st.TokenVersion)
	}
	if _, err := f.svc.Login(ctx, "p@example.com", "another-unique-passphrase-9", Meta{}); err != nil {
		t.Fatal(err)
	}
}

func TestIT_ChangePasswordKeepsCurrentSession(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.register(t, "cp@example.com")
	cur, _ := f.svc.Login(ctx, "cp@example.com", pw, Meta{})
	other, _ := f.svc.Login(ctx, "cp@example.com", pw, Meta{})
	if err := f.svc.ChangePassword(ctx, cur.User.ID, cur.SessionID, "wrong", "x-new-unique-passphrase-1", ""); err == nil {
		t.Fatal("wrong current password must fail")
	}
	if err := f.svc.ChangePassword(ctx, cur.User.ID, cur.SessionID, pw, "x-new-unique-passphrase-1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Refresh(ctx, other.RefreshToken, Meta{}); err == nil {
		t.Fatal("other sessions must be revoked")
	}
	if _, err := f.svc.Refresh(ctx, cur.RefreshToken, Meta{}); err != nil {
		t.Fatalf("current session must survive: %v", err)
	}
}

func TestIT_TOTPFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.register(t, "t@example.com")
	first, _ := f.svc.Login(ctx, "t@example.com", pw, Meta{})
	uid := first.User.ID

	setup, err := f.svc.BeginTOTP(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	code := func() string {
		c, _ := TOTPCode(setup.Secret, TOTPStep(f.clock()), 6)
		return c
	}
	if _, err := f.svc.EnableTOTP(ctx, uid, "000000"); !errors.Is(err, ErrTOTPInvalid) {
		t.Fatalf("wrong enrolment code: %v", err)
	}
	recovery, err := f.svc.EnableTOTP(ctx, uid, code())
	if err != nil || len(recovery) != RecoveryCodeCount {
		t.Fatalf("enable: %v %d", err, len(recovery))
	}

	// Password login now needs a second factor.
	f.advance(30 * time.Second) // new step (the enrolment step is consumed)
	res, err := f.svc.Login(ctx, "t@example.com", pw, Meta{})
	if err != nil || res.PendingToken == "" || res.AccessToken != "" {
		t.Fatalf("expected pending token: %+v %v", res, err)
	}
	c := code()
	if _, err := f.svc.LoginTOTP(ctx, res.PendingToken, c, "", Meta{}); err != nil {
		t.Fatalf("totp login: %v", err)
	}
	// Replaying the same code (same step) on a fresh pending login is rejected.
	res2, _ := f.svc.Login(ctx, "t@example.com", pw, Meta{})
	if _, err := f.svc.LoginTOTP(ctx, res2.PendingToken, c, "", Meta{}); !errors.Is(err, ErrTOTPInvalid) {
		t.Fatalf("replayed code must fail: %v", err)
	}
	// Attempts are capped at 5 per pending token (one used above).
	for i := 0; i < 4; i++ {
		_, _ = f.svc.LoginTOTP(ctx, res2.PendingToken, "000000", "", Meta{})
	}
	if _, err := f.svc.LoginTOTP(ctx, res2.PendingToken, code(), "", Meta{}); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("6th attempt must be refused: %v", err)
	}
	// Pending tokens expire after 5 minutes.
	res3, _ := f.svc.Login(ctx, "t@example.com", pw, Meta{})
	f.advance(PendingTOTPTTL + time.Second)
	if _, err := f.svc.LoginTOTP(ctx, res3.PendingToken, code(), "", Meta{}); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("expired pending token must be refused: %v", err)
	}
	// Recovery codes work exactly once.
	res4, _ := f.svc.Login(ctx, "t@example.com", pw, Meta{})
	if _, err := f.svc.LoginTOTP(ctx, res4.PendingToken, "", recovery[0], Meta{}); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	res5, _ := f.svc.Login(ctx, "t@example.com", pw, Meta{})
	if _, err := f.svc.LoginTOTP(ctx, res5.PendingToken, "", recovery[0], Meta{}); !errors.Is(err, ErrTOTPInvalid) {
		t.Fatalf("recovery code reuse must fail: %v", err)
	}
	// Step-up needs password + TOTP.
	f.advance(30 * time.Second)
	if err := f.svc.StepUp(ctx, uid, first.SessionID, pw, ""); !errors.Is(err, ErrTOTPRequired) {
		t.Fatalf("step-up without code: %v", err)
	}
	if err := f.svc.StepUp(ctx, uid, first.SessionID, pw, code()); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.svc.HasRecentStepUp(ctx, first.SessionID); !ok {
		t.Fatal("step-up must be recorded")
	}
	f.advance(StepUpWindow + time.Second)
	if ok, _ := f.svc.HasRecentStepUp(ctx, first.SessionID); ok {
		t.Fatal("step-up must expire")
	}
}

func TestIT_LastSuperAdminGuardConcurrent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var ids []bson.ObjectID
	for _, e := range []string{"sa1@example.com", "sa2@example.com"} {
		res, err := f.svc.D.Collection("users").InsertOne(ctx, bson.M{
			"email": e, "name": "SA", "tokenVersion": 0, "isSuperAdmin": true, "canCreateEvents": true,
			"disabled": false, "stub": false, "createdAt": time.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.InsertedID.(bson.ObjectID))
	}
	no := false
	for round := 0; round < 5; round++ {
		// reset both to super-admin
		_, _ = f.svc.D.Collection("users").UpdateMany(ctx, bson.M{}, bson.M{"$set": bson.M{"isSuperAdmin": true}})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = f.svc.SetSuperAdminFlags(ctx, ids[1-i], ids[i], &no, nil) // each demotes the other
			}(i)
		}
		wg.Wait()
		n, _ := f.svc.D.Collection("users").CountDocuments(ctx, bson.M{"isSuperAdmin": true})
		if n != 1 {
			t.Fatalf("round %d: %d super-admins left (errs %v, %v)", round, n, errs[0], errs[1])
		}
		if !(errors.Is(errs[0], ErrLastSuperAdmin) || errors.Is(errs[1], ErrLastSuperAdmin)) {
			t.Fatalf("round %d: one demotion must be refused: %v %v", round, errs[0], errs[1])
		}
	}
	yes := true
	if err := f.svc.SetSuperAdminFlags(ctx, ids[0], ids[0], nil, &yes); !errors.Is(err, ErrSelfDisable) {
		t.Fatalf("self-disable: %v", err)
	}
}
