// Package password validates and hashes user passwords.
//
// Rules (plan §2.1): 8–72 bytes (bcrypt silently ignores bytes past 72, so longer passwords are
// rejected rather than truncated), and not in an embedded list of common passwords.
package password

import (
	"bufio"
	_ "embed"
	"errors"
	"strings"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

// Cost is the bcrypt work factor.
const Cost = 12

// Errors returned by Validate.
var (
	ErrTooShort = errors.New("password must be at least 8 characters")
	ErrTooLong  = errors.New("password must be at most 72 bytes")
	ErrCommon   = errors.New("password is too common; choose another")
)

//go:embed common.txt
var commonRaw string

var (
	commonOnce sync.Once
	common     map[string]bool
)

func commonSet() map[string]bool {
	commonOnce.Do(func() {
		common = map[string]bool{}
		sc := bufio.NewScanner(strings.NewReader(commonRaw))
		for sc.Scan() {
			if w := strings.TrimSpace(sc.Text()); w != "" && !strings.HasPrefix(w, "#") {
				common[strings.ToLower(w)] = true
			}
		}
	})
	return common
}

// Validate checks a candidate password.
func Validate(pw string) error {
	switch {
	case len([]rune(pw)) < 8:
		return ErrTooShort
	case len(pw) > 72:
		return ErrTooLong
	case commonSet()[strings.ToLower(pw)]:
		return ErrCommon
	}
	return nil
}

// Hash validates and hashes a password.
func Hash(pw string) (string, error) {
	if err := Validate(pw); err != nil {
		return "", err
	}
	b, err := bcrypt.GenerateFromPassword([]byte(pw), Cost)
	return string(b), err
}

// Check compares a password with a stored hash (constant time inside bcrypt).
func Check(hash, pw string) bool {
	if hash == "" || len(pw) > 72 {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}
