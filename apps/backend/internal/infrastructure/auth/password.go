package auth

import (
	"errors"
	"fmt"
	"regexp"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	// MinPasswordLength is the number of characters a password needs when it
	// is set or changed (ValidatePassword). VerifyPassword does not read it:
	// a stored password set under a shorter minimum still signs in.
	MinPasswordLength = 12

	// BcryptCost is the cost factor for bcrypt hashing
	BcryptCost = 12
)

var (
	// ErrPasswordTooShort indicates password doesn't meet minimum length
	ErrPasswordTooShort = fmt.Errorf("password must be at least %d characters long", MinPasswordLength)

	// ErrPasswordTooWeak indicates password doesn't meet complexity requirements
	ErrPasswordTooWeak = errors.New("password must contain uppercase, lowercase, number, and special character")

	// ErrPasswordMismatch indicates passwords don't match
	ErrPasswordMismatch = errors.New("passwords do not match")

	// ErrInvalidPassword indicates password verification failed
	ErrInvalidPassword = errors.New("invalid password")

	// Pre-compiled regex patterns for password validation
	reUpper   = regexp.MustCompile(`[A-Z]`)
	reLower   = regexp.MustCompile(`[a-z]`)
	reDigit   = regexp.MustCompile(`[0-9]`)
	reSpecial = regexp.MustCompile(`[!@#$%^&*()_+\-=\[\]{};':"\\|,.<>\/?]`)
	reBcrypt  = regexp.MustCompile(`^\$2[aby]\$\d{2}\$.{53}$`)
)

// PasswordHasher provides password hashing and verification
type PasswordHasher struct {
	// cost is the bcrypt cost HashPassword hashes at. Zero, the cost of a
	// hasher from NewPasswordHasher, is BcryptCost.
	cost int
}

// NewPasswordHasher creates a new password hasher, which hashes at BcryptCost
func NewPasswordHasher() *PasswordHasher {
	return &PasswordHasher{}
}

// NewPasswordHasherWithCost creates a password hasher that hashes at cost.
// It refuses a cost outside bcrypt.MinCost..bcrypt.MaxCost: bcrypt hashes a
// cost below bcrypt.MinCost at bcrypt.DefaultCost. It is meant for tests,
// which hash at bcrypt.MinCost to keep a password change under -race short.
func NewPasswordHasherWithCost(cost int) (*PasswordHasher, error) {
	if cost < bcrypt.MinCost || cost > bcrypt.MaxCost {
		return nil, fmt.Errorf("bcrypt cost %d is outside %d..%d", cost, bcrypt.MinCost, bcrypt.MaxCost)
	}
	return &PasswordHasher{cost: cost}, nil
}

// HashPassword hashes a password using bcrypt
func (h *PasswordHasher) HashPassword(password string) (string, error) {
	// Validate password strength first
	if err := h.ValidatePassword(password); err != nil {
		return "", err
	}

	cost := h.cost
	if cost == 0 {
		cost = BcryptCost
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	if err != nil {
		return "", fmt.Errorf("failed to hash password: %w", err)
	}

	return string(hash), nil
}

// VerifyPassword compares a password with its hash
func (h *PasswordHasher) VerifyPassword(password, hash string) error {
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if err != nil {
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return ErrInvalidPassword
		}
		return fmt.Errorf("password verification failed: %w", err)
	}
	return nil
}

// ValidatePassword checks if password meets security requirements
func (h *PasswordHasher) ValidatePassword(password string) error {
	// Check minimum length, in characters: a character of several bytes
	// counts once.
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return ErrPasswordTooShort
	}

	// Check for uppercase letter
	hasUpper := reUpper.MatchString(password)
	// Check for lowercase letter
	hasLower := reLower.MatchString(password)
	// Check for digit
	hasDigit := reDigit.MatchString(password)
	// Check for special character
	hasSpecial := reSpecial.MatchString(password)

	if !hasUpper || !hasLower || !hasDigit || !hasSpecial {
		return ErrPasswordTooWeak
	}

	return nil
}

// ComparePasswords checks if two passwords match (used for confirmation)
func (h *PasswordHasher) ComparePasswords(password, confirmation string) error {
	if password != confirmation {
		return ErrPasswordMismatch
	}
	return nil
}

// IsPasswordHash checks if a string looks like a bcrypt hash
func (h *PasswordHasher) IsPasswordHash(hash string) bool {
	// Bcrypt hashes start with $2a$, $2b$, or $2y$
	return reBcrypt.MatchString(hash)
}
