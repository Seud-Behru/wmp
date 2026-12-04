package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

const BcryptCost = 12

// commonPasswords blocks frequently breached passwords that satisfy length alone.
var commonPasswords = map[string]struct{}{
	"password123":  {},
	"password1234": {},
	"1234567890":   {},
	"12345678901":  {},
	"123456789012": {},
	"qwerty12345":  {},
	"qwertyuiop":   {},
	"admin12345":   {},
	"welcome123":   {},
	"letmein123":   {},
	"iloveyou123":  {},
	"simbatech1":   {},
	"simbatech123": {},
	"changeme123":  {},
	"abc1234567":   {},
}

// dummyBcryptHash ensures missing-user login checks execute full bcrypt cost so timing does not leak existence.
var dummyBcryptHash = func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("DummyTimingProtectionPassword!1"), BcryptCost)
	return h
}()

// NormalizeEmail trims spaces and lowercases emails so uniqueness checks are case-insensitive.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ValidateEmail checks basic RFC 5322 syntax and domain presence before hitting the database.
func ValidateEmail(email string) bool {
	if len(email) == 0 || len(email) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return false
	}
	_, domain, ok := strings.Cut(email, "@")
	return ok && strings.Contains(domain, ".")
}

// ValidatePassword enforces 10-72 bytes (bcrypt truncation limit) and rejects common or trivial passwords.
func ValidatePassword(password string) string {
	if len(password) < 10 {
		return "Password must be at least 10 characters long."
	}
	if len([]byte(password)) > 72 {
		return "Password must not exceed 72 bytes."
	}
	if _, blocked := commonPasswords[strings.ToLower(password)]; blocked {
		return "Password is too common; choose a less predictable password."
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		if unicode.IsLetter(r) {
			hasLetter = true
		} else if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return "Password must contain at least one letter and one number."
	}
	return ""
}

// HashPassword hashes passwords with bcrypt cost 12 per FR-AUTH-02 so hashes remain resistant to offline cracking.
func HashPassword(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), BcryptCost)
	if err != nil {
		return "", fmt.Errorf("bcrypt hash: %w", err)
	}
	return string(b), nil
}

// VerifyPassword compares a plaintext password against a stored bcrypt hash in constant time.
func VerifyPassword(password, hash string) bool {
	if hash == "" {
		VerifyDummyPassword(password)
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// VerifyDummyPassword performs a constant-cost bcrypt comparison when no user record is eligible.
func VerifyDummyPassword(password string) {
	_ = bcrypt.CompareHashAndPassword(dummyBcryptHash, []byte(password))
}

// GenerateOTPCode uses crypto/rand (never math/rand) to produce an unpredictable 6-digit code.
func GenerateOTPCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", fmt.Errorf("crypto/rand otp: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// GenerateOpaqueToken creates a 256-bit random URL-safe refresh token using crypto/rand.
func GenerateOpaqueToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("crypto/rand token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// HashSecret produces a SHA-256 hex digest so raw OTP codes and refresh tokens are never stored in Postgres.
func HashSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// ConstantTimeHashEqual prevents timing side-channels when comparing hashed OTP codes.
func ConstantTimeHashEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// AccessClaims carries verified user and organization identity inside short-lived JWT access tokens.
type AccessClaims struct {
	OrgID string `json:"org_id"`
	jwt.RegisteredClaims
}

// SignAccessToken mints an HS256 JWT expiring in ttl (15 minutes per FR-AUTH-06).
func SignAccessToken(secret, userID, orgID string, now time.Time, ttl time.Duration) (string, error) {
	jti, err := GenerateOpaqueToken(12)
	if err != nil {
		return "", err
	}
	claims := AccessClaims{
		OrgID: orgID,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("sign jwt: %w", err)
	}
	return signed, nil
}

// VerifyAccessToken validates HS256 signature and expiration against the injectable clock.
func VerifyAccessToken(secret, rawToken string, nowFn func() time.Time) (*AccessClaims, error) {
	parsed, err := jwt.ParseWithClaims(
		rawToken,
		&AccessClaims{},
		func(_ *jwt.Token) (any, error) {
			return []byte(secret), nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithTimeFunc(nowFn),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, ErrTokenExpired
		}
		return nil, ErrInvalidToken
	}
	claims, ok := parsed.Claims.(*AccessClaims)
	if !ok || !parsed.Valid || claims.Subject == "" || claims.OrgID == "" {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

func newUUIDv4() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
