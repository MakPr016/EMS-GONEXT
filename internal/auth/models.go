package auth

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// User is a users document.
type User struct {
	ID                   bson.ObjectID `bson:"_id"`
	Email                string        `bson:"email"`
	Name                 string        `bson:"name"`
	Phone                *string       `bson:"phone,omitempty"`
	PasswordHash         *string       `bson:"passwordHash,omitempty"`
	EmailVerifiedAt      *time.Time    `bson:"emailVerifiedAt,omitempty"`
	TokenVersion         int           `bson:"tokenVersion"`
	IsSuperAdmin         bool          `bson:"isSuperAdmin"`
	CanCreateEvents      bool          `bson:"canCreateEvents"`
	Disabled             bool          `bson:"disabled"`
	Stub                 bool          `bson:"stub"`
	CreatedAt            time.Time     `bson:"createdAt"`
	AnonymisedAt         *time.Time    `bson:"anonymisedAt,omitempty"`
	TOTPSecretEnc        *string       `bson:"totpSecretEnc,omitempty"`
	TOTPPendingSecretEnc *string       `bson:"totpPendingSecretEnc,omitempty"`
	TOTPEnabledAt        *time.Time    `bson:"totpEnabledAt,omitempty"`
	TOTPLastStep         *int64        `bson:"totpLastStep,omitempty"`
	RecoveryCodeHashes   []string      `bson:"recoveryCodeHashes,omitempty"`
}

// TOTPEnabled reports whether a second factor is configured.
func (u *User) TOTPEnabled() bool { return u.TOTPSecretEnc != nil && *u.TOTPSecretEnc != "" }

// Session is a sessions document (refresh session or pending second-factor challenge).
type Session struct {
	ID                 bson.ObjectID  `bson:"_id"`
	UserID             bson.ObjectID  `bson:"userId"`
	Kind               string         `bson:"kind"`
	FamilyID           *bson.ObjectID `bson:"familyId,omitempty"`
	TokenHash          string         `bson:"tokenHash"`
	ExpiresAt          time.Time      `bson:"expiresAt"`
	CreatedAt          time.Time      `bson:"createdAt"`
	RevokedAt          *time.Time     `bson:"revokedAt,omitempty"`
	ReplacedAt         *time.Time     `bson:"replacedAt,omitempty"`
	ReplacedBy         *bson.ObjectID `bson:"replacedBy,omitempty"`
	SuccessorEnc       *string        `bson:"successorEnc,omitempty"`
	SuccessorExpiresAt *time.Time     `bson:"successorExpiresAt,omitempty"`
	StepUpAt           *time.Time     `bson:"stepUpAt,omitempty"`
	Attempts           int            `bson:"attempts"`
}

// Session kinds.
const (
	KindRefresh     = "refresh"
	KindPendingTOTP = "pending_totp"
)

// Lifetimes and windows.
const (
	RefreshTTL        = 30 * 24 * time.Hour
	RefreshGrace      = 30 * time.Second // concurrent refreshes with the same token
	PendingTOTPTTL    = 5 * time.Minute
	PendingTOTPMax    = 5
	StepUpWindow      = 5 * time.Minute
	VerifyTokenTTL    = 24 * time.Hour
	ResetTokenTTL     = 30 * time.Minute
	ClaimTokenTTL     = 24 * time.Hour
	RecoveryCodeCount = 10
)

// PublicUser is the JSON shape returned to the owner.
type PublicUser struct {
	ID              string `json:"id"`
	Email           string `json:"email"`
	Name            string `json:"name"`
	Phone           string `json:"phone,omitempty"`
	EmailVerified   bool   `json:"emailVerified"`
	IsSuperAdmin    bool   `json:"isSuperAdmin"`
	CanCreateEvents bool   `json:"canCreateEvents"`
	TOTPEnabled     bool   `json:"totpEnabled"`
	TOTPRequired    bool   `json:"totpRequired"`
}

// Public converts a user for API responses.
func (u *User) Public() PublicUser {
	p := PublicUser{
		ID: u.ID.Hex(), Email: u.Email, Name: u.Name, EmailVerified: u.EmailVerifiedAt != nil,
		IsSuperAdmin: u.IsSuperAdmin, CanCreateEvents: u.CanCreateEvents, TOTPEnabled: u.TOTPEnabled(),
		TOTPRequired: u.IsSuperAdmin,
	}
	if u.Phone != nil {
		p.Phone = *u.Phone
	}
	return p
}
