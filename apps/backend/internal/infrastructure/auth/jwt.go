package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Token issuers. The issuer doubles as a coarse token-type marker so that a
// long-lived SDK refresh token cannot be presented as a user access token.
// SECURITY: the access-auth middleware rejects tokens minted with IssuerSDK.
const (
	// IssuerUser is the issuer for interactive user access + refresh tokens.
	IssuerUser = "agent-identity-management"
	// IssuerSDK is the issuer for the long-lived (90-day) SDK refresh token,
	// which is only valid at the /auth/refresh endpoint — never as a bearer.
	IssuerSDK = "agent-identity-management-sdk"
	// IssuerService is the issuer for tokens minted by the OAuth token endpoint
	// (RFC 7523 jwt-bearer) to an authenticated *agent*. These are machine
	// principals, not humans: they carry no user role and must never traverse a
	// human role gate. SECURITY: the access-auth middleware rejects this issuer,
	// so a service token is only usable behind ServicePrincipalMiddleware, which
	// additionally pins the token to its own agent ID.
	IssuerService = "agent-identity-management-service"
)

// Token types. The `typ` claim separates access tokens (valid as a bearer) from
// refresh tokens (valid only at /auth/refresh), so a refresh token cannot be
// replayed as a session token.
// GRACE (both paths now retired): tokens minted before this claim existed have
// an empty TokenType. The access middleware grace was retired 2026-06-19, once
// all short-lived legacy access tokens aged out. The refresh-endpoint grace was
// retired 2026-09-15, once the 90-day SDK tokens issued before 2026-06-19 aged
// out. Newly issued tokens always carry a type and are enforced immediately.
const (
	TokenTypeAccess  = "access"
	TokenTypeRefresh = "refresh"
	TokenTypeSDK     = "sdk"
)

// CredentialSDK is the `credential` claim of an access token minted by
// refreshing an SDK credential (the refresh token a downloaded SDK carries).
// The middleware holds such a token to the routes the SDKs call.
const CredentialSDK = "sdk"

// JWTClaims represents JWT token claims
type JWTClaims struct {
	UserID         string `json:"user_id"`
	OrganizationID string `json:"organization_id"`
	Email          string `json:"email"`
	Role           string `json:"role"`
	// TokenType is "access" | "refresh" | "sdk". Empty on legacy tokens.
	TokenType string `json:"typ,omitempty"`
	// SessionID (the IANA-registered "sid" claim) names the token family a
	// refresh token belongs to, carried unchanged through every rotation: for
	// a login refresh token one sign-in on one user agent or device, for an
	// SDK-download token one download. An access token minted with or from a
	// refresh token carries the same value. Absent on service tokens.
	SessionID string `json:"sid,omitempty"`
	// AuthTime (the IANA-registered auth_time claim, seconds since the epoch)
	// is the time the user last presented their own password in a login
	// family: set at sign-in and at a re-authentication (ReauthenticatedPair),
	// copied unchanged on every rotation. The access token minted with or from
	// a login refresh token carries the same value. Absent on access tokens
	// minted from an SDK-download token or standalone, and on SDK-download and
	// service tokens.
	AuthTime *jwt.NumericDate `json:"auth_time,omitempty"`
	// Credential is CredentialSDK on an access token minted by refreshing an
	// SDK credential, and absent on every other token. Only RefreshTokenPair
	// sets it. Read it through FromSDKCredential.
	Credential string `json:"credential,omitempty"`
	jwt.RegisteredClaims
}

// SignedInAt returns the time of the token's sign-in, or of its family's
// latest re-authentication: its auth_time claim, or its own iat for a token
// minted before the claim existed, or the zero time when it carries neither.
func (c *JWTClaims) SignedInAt() time.Time {
	if c == nil {
		return time.Time{}
	}
	if c.AuthTime != nil {
		return c.AuthTime.Time
	}
	if c.IssuedAt != nil {
		return c.IssuedAt.Time
	}
	return time.Time{}
}

// FromSDKCredential reports whether the token is an access token minted by
// refreshing an SDK credential.
func (c *JWTClaims) FromSDKCredential() bool {
	return c != nil && c.TokenType == TokenTypeAccess && c.Credential == CredentialSDK
}

// defaultSessionMaxAge bounds a sign-in when JWT_SESSION_MAX_AGE is unset or unreadable.
const defaultSessionMaxAge = 8 * time.Hour

// defaultSDKTokenFamilyMaxAge bounds an SDK-download token family when
// SDK_TOKEN_FAMILY_MAX_AGE is unset or unreadable: 365 days, the lifetime one
// SDK-download token had before it was reduced to 90 days.
const defaultSDKTokenFamilyMaxAge = 365 * 24 * time.Hour

// FamilyID returns the token family a login refresh token or an SDK-download
// token belongs to: its sid claim, or its own jti for a token minted before
// sid existed (such a token is the root of its own family, and its first
// rotation carries the family on). Both kinds draw a family's id from a fresh
// jti, so a login family and an SDK family never share one. "" for every
// other kind of token.
func (c *JWTClaims) FamilyID() string {
	if c == nil {
		return ""
	}
	login := c.TokenType == TokenTypeRefresh && c.Issuer == IssuerUser
	sdk := c.TokenType == TokenTypeSDK && c.Issuer == IssuerSDK
	if !login && !sdk {
		return ""
	}
	if c.SessionID != "" {
		return c.SessionID
	}
	return c.ID
}

// AccessFamilyID returns the token family a login access token belongs to
// (the sid its login pair carries), and "" for every other kind of token and
// for an access token minted before sid existed. It is a read-side accessor
// only: FamilyID() stays "" for access tokens, so no access token can ever
// drive a family write (RevokeFamily, reuse detection, logout).
func (c *JWTClaims) AccessFamilyID() string {
	if c == nil || c.TokenType != TokenTypeAccess || c.Issuer != IssuerUser {
		return ""
	}
	return c.SessionID
}

// familyRevocationSlack is added to a family key's lifetime so a member
// minted by a refresh in flight at the moment of the write is still covered.
const familyRevocationSlack = time.Minute

// JWTService handles JWT operations
type JWTService struct {
	secret          []byte
	accessExpiry    time.Duration
	refreshExpiry   time.Duration
	sessionMaxAge   time.Duration
	sdkFamilyMaxAge time.Duration
	revoker         *TokenRevoker
	sessionState    SessionStateReader
	auditLogger     AuditLogger
}

// SessionMaxAge is the longest a login sign-in lasts, however often it is
// refreshed (JWT_SESSION_MAX_AGE, 8h by default). A re-authentication starts
// it again, since it sets the family's auth_time.
func (s *JWTService) SessionMaxAge() time.Duration {
	if s.sessionMaxAge <= 0 {
		return defaultSessionMaxAge
	}
	return s.sessionMaxAge
}

// SDKTokenFamilyMaxAge is the longest an SDK-download token family lives,
// however often it rotates (SDK_TOKEN_FAMILY_MAX_AGE, 8760h by default),
// measured from the family's birth: the created_at of the sdk_tokens row the
// download wrote. The refresh route enforces it from the row, since the birth
// is not a claim. No value switches it off.
func (s *JWTService) SDKTokenFamilyMaxAge() time.Duration {
	if s.sdkFamilyMaxAge <= 0 {
		return defaultSDKTokenFamilyMaxAge
	}
	return s.sdkFamilyMaxAge
}

// SessionExpired reports whether a login refresh token's sign-in is older
// than SessionMaxAge. Only login refresh tokens (typ refresh, the user
// issuer) have a maximum session age: access, SDK-download and service
// tokens never expire here. A login refresh token whose sign-in time cannot
// be read (neither auth_time nor iat) is expired: fail closed.
func (s *JWTService) SessionExpired(c *JWTClaims, now time.Time) bool {
	if c == nil || c.TokenType != TokenTypeRefresh || c.Issuer != IssuerUser {
		return false
	}
	at := c.SignedInAt()
	if at.IsZero() {
		return true
	}
	return now.Sub(at) > s.SessionMaxAge()
}

// AccessSessionExpired reports whether a login access token's sign-in is
// older than SessionMaxAge: its auth_time claim (the value its login pair
// carries) compared with now, and nothing else, so a bearer whose sign-in
// has ended is refused without a store read. An access token that carries
// no auth_time is not checked: it was minted from an SDK-download token
// (no maximum session age), standalone, or before the claim reached access
// tokens, and it lives at most JWT_ACCESS_TTL from its iat. Refresh,
// SDK-download and service tokens are never checked here.
func (s *JWTService) AccessSessionExpired(c *JWTClaims, now time.Time) bool {
	if c == nil || c.TokenType != TokenTypeAccess || c.Issuer != IssuerUser || c.AuthTime == nil {
		return false
	}
	return now.Sub(c.AuthTime.Time) > s.SessionMaxAge()
}

// SetRevoker attaches a token-revocation store. Optional: if never set,
// revocation is disabled and IsRevoked always returns false.
func (s *JWTService) SetRevoker(r *TokenRevoker) {
	s.revoker = r
}

// RevocationConfigured reports whether a token-revocation store is attached.
// Without one nothing is denylisted, and every checked revoke reports false.
func (s *JWTService) RevocationConfigured() bool {
	return s != nil && s.revoker != nil
}

// IsRevoked reports whether the token identified by jti has been revoked.
func (s *JWTService) IsRevoked(ctx context.Context, jti string) bool {
	return s.revoker.IsRevoked(ctx, jti)
}

// IsSessionRevoked reports whether an access token has been revoked, by its
// own id or through the session (token family) it belongs to: family is the
// token's AccessFamilyID, and "" checks the id only. Read through the
// revoker's negative cache, like IsRevoked; the request middleware calls it.
func (s *JWTService) IsSessionRevoked(ctx context.Context, jti, family string) bool {
	return s.revoker.IsSessionRevoked(ctx, jti, family)
}

// CheckRevoked reports whether the jti is denylisted, and whether the store
// actually answered. Unlike IsRevoked it never serves the in-process cache;
// the refresh route reads through it. With no revoker nothing is known.
func (s *JWTService) CheckRevoked(ctx context.Context, jti string) (revoked, known bool) {
	return s.revoker.CheckJTI(ctx, jti)
}

// CheckFamilyRevoked reports whether the token family is revoked, and whether
// the store actually answered. Uncached, like CheckRevoked.
func (s *JWTService) CheckFamilyRevoked(ctx context.Context, family string) (revoked, known bool) {
	return s.revoker.CheckFamily(ctx, family)
}

// RevokeFamily ends the token family the given refresh token (login or
// SDK-download) belongs to, for the longest of the configured refresh
// lifetime, the configured access lifetime and the token's own lifetime, plus
// a minute: every member minted before the write, access tokens included,
// expires within that, and one minted by a refresh in flight is covered by the
// slack. Reports true only when the key was written; a missing revoker or a
// token with no family is a no-op reported as false with no error.
func (s *JWTService) RevokeFamily(ctx context.Context, claims *JWTClaims) (bool, error) {
	if claims == nil {
		return false, nil
	}
	var lifetime time.Duration
	if claims.ExpiresAt != nil && claims.IssuedAt != nil {
		lifetime = claims.ExpiresAt.Sub(claims.IssuedAt.Time)
	}
	return s.RevokeFamilyFor(ctx, claims.FamilyID(), lifetime)
}

// RevokeFamilyFor ends the token family named by family, whose longest-lived
// member was minted for lifetime, under the same rule as RevokeFamily: the key
// lasts for the longest of the configured refresh lifetime, the configured
// access lifetime and lifetime, plus a minute. The access lifetime is in the
// rule because the request middleware refuses a family's access tokens only
// while the key exists. It is the entry point for a caller that holds a
// family's id and lifetime from a stored row rather than from a presented
// token (the dashboard's SDK token revoke). Reports true only when the key
// was written; a missing revoker or an empty family is a no-op reported as
// false with no error.
func (s *JWTService) RevokeFamilyFor(ctx context.Context, family string, lifetime time.Duration) (bool, error) {
	if s == nil || s.revoker == nil || family == "" {
		return false, nil
	}
	ttl := s.refreshExpiry
	if s.accessExpiry > ttl {
		ttl = s.accessExpiry
	}
	if lifetime > ttl {
		ttl = lifetime
	}
	if err := s.revoker.RevokeFamily(ctx, family, ttl+familyRevocationSlack); err != nil {
		return false, err
	}
	return true, nil
}

// RevokeSessionChecked revokes the presented refresh token and, for a token
// with a family (a login refresh token or an SDK-download token), the whole
// family it belongs to (every refresh token of that sign-in or download). Reports true only when every applicable write succeeded, so a
// logout answer never claims an ended session that is not ended.
func (s *JWTService) RevokeSessionChecked(ctx context.Context, tokenString string) (bool, error) {
	return s.RevokeSessionCheckedFrom(ctx, tokenString, Client{})
}

// RevokeSessionCheckedFrom is RevokeSessionChecked recording which client
// logged out: the refresh token's denylist value is that client's mark, so a
// later replay of the logged-out token can be classified (ClassifyReuse). A
// value already stored (the token was rotated, or logged out, before) is
// kept, so the mark always names the client that retired the token first.
func (s *JWTService) RevokeSessionCheckedFrom(ctx context.Context, tokenString string, client Client) (bool, error) {
	revoked, err := s.revokeTokenChecked(ctx, tokenString, &client)
	if !revoked {
		return false, err
	}
	claims, err := s.ValidateToken(tokenString)
	if err != nil {
		return false, nil
	}
	if claims.FamilyID() == "" {
		return true, nil
	}
	return s.RevokeFamily(ctx, claims)
}

// RevokeToken denylists the given token (by its jti) for its remaining lifetime.
// Best-effort: an invalid/expired token or a missing revoker is a no-op.
func (s *JWTService) RevokeToken(ctx context.Context, tokenString string) error {
	_, err := s.RevokeTokenChecked(ctx, tokenString)
	return err
}

// RevokeTokenChecked is RevokeToken that says what it did: revoked is true
// only when the token validated as this issuer's and its jti was written to
// the denylist. A missing revoker, an empty, invalid or expired token is a
// no-op reported as false with no error; a store failure is reported as an
// error. A caller that answers a client "revoked" must use this form, so a
// degraded path never reports the healthy value.
func (s *JWTService) RevokeTokenChecked(ctx context.Context, tokenString string) (bool, error) {
	return s.revokeTokenChecked(ctx, tokenString, nil)
}

// revokeTokenChecked writes the client's mark as the denylist value when a
// client is given, and "1" otherwise (an access token, an unknown presenter).
func (s *JWTService) revokeTokenChecked(ctx context.Context, tokenString string, client *Client) (bool, error) {
	if s.revoker == nil || tokenString == "" {
		return false, nil
	}
	claims, err := s.ValidateToken(tokenString)
	if err != nil || claims.ExpiresAt == nil {
		return false, nil
	}
	ttl := time.Until(claims.ExpiresAt.Time)
	if ttl <= 0 {
		return false, nil
	}
	if client != nil {
		// The first mark stands: a rotated-out token presented at logout keeps
		// the mark of the client that rotated it.
		if err := s.revoker.revokeKeepFirst(ctx, claims.ID, ttl, s.clientMark(claims.ID, *client)); err != nil {
			return false, err
		}
		return true, nil
	}
	if err := s.revoker.revokeWith(ctx, claims.ID, ttl, legacyRevokedValue); err != nil {
		return false, err
	}
	return true, nil
}

// RetireTokenChecked is RevokeTokenChecked for a rotation: retired says the
// jti was written to the denylist by this call, lost says another
// presentation of the same token retired it first (a set-if-absent store
// only), and a store failure is reported as an error.
func (s *JWTService) RetireTokenChecked(ctx context.Context, tokenString string) (retired, lost bool, err error) {
	return s.RetireTokenCheckedFrom(ctx, tokenString, Client{})
}

// RetireTokenCheckedFrom is RetireTokenChecked recording which client rotated
// the token: its mark is the denylist value, written in the same write that
// retires the token, so the presentation that loses a race reads the
// winner's mark back.
func (s *JWTService) RetireTokenCheckedFrom(ctx context.Context, tokenString string, client Client) (retired, lost bool, err error) {
	if s.revoker == nil || tokenString == "" {
		return false, false, nil
	}
	claims, err := s.ValidateToken(tokenString)
	if err != nil || claims.ExpiresAt == nil {
		return false, false, nil
	}
	ttl := time.Until(claims.ExpiresAt.Time)
	if ttl <= 0 {
		return false, false, nil
	}
	return s.revoker.retireWith(ctx, claims.ID, ttl, s.clientMark(claims.ID, client))
}

// NewJWTService creates a new JWT service.
// Access tokens default to 2h (JWT_ACCESS_TTL); refresh tokens to 7d
// (JWT_REFRESH_TTL) with rotation; a sign-in lasts at most 8h however often
// it is refreshed (JWT_SESSION_MAX_AGE). The client enforces a shorter idle
// timeout on top of the absolute access-token expiry.
func NewJWTService() *JWTService {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		panic("JWT_SECRET environment variable is required")
	}

	// SECURITY: Validate JWT secret minimum length (256 bits = 32 bytes recommended)
	if len(secret) < 32 {
		panic("JWT_SECRET must be at least 32 characters for security")
	}

	// Get expiry durations from env or use secure defaults
	// Access tokens last 2 hours for better UX during active sessions
	// Refresh tokens last 7 days and support rotation
	defaultAccessExpiry := 2 * time.Hour
	defaultRefreshExpiry := 168 * time.Hour

	accessExpiry, err := time.ParseDuration(getEnv("JWT_ACCESS_TTL", "2h"))
	if err != nil {
		log.Printf("WARNING: invalid JWT_ACCESS_TTL, using default 2h: %v", err)
		accessExpiry = defaultAccessExpiry
	}
	refreshExpiry, err := time.ParseDuration(getEnv("JWT_REFRESH_TTL", "168h"))
	if err != nil {
		log.Printf("WARNING: invalid JWT_REFRESH_TTL, using default 168h: %v", err)
		refreshExpiry = defaultRefreshExpiry
	}
	sessionMaxAge, err := time.ParseDuration(getEnv("JWT_SESSION_MAX_AGE", "8h"))
	if err != nil || sessionMaxAge <= 0 {
		log.Printf("WARNING: JWT_SESSION_MAX_AGE must be a positive duration, using default 8h")
		sessionMaxAge = defaultSessionMaxAge
	}
	sdkFamilyMaxAge, err := time.ParseDuration(getEnv("SDK_TOKEN_FAMILY_MAX_AGE", "8760h"))
	if err != nil || sdkFamilyMaxAge <= 0 {
		log.Printf("WARNING: SDK_TOKEN_FAMILY_MAX_AGE must be a positive duration, using default 8760h")
		sdkFamilyMaxAge = defaultSDKTokenFamilyMaxAge
	}
	log.Printf("SDK-download token families live at most %s (SDK_TOKEN_FAMILY_MAX_AGE)", sdkFamilyMaxAge)

	return &JWTService{
		secret:          []byte(secret),
		accessExpiry:    accessExpiry,
		refreshExpiry:   refreshExpiry,
		sessionMaxAge:   sessionMaxAge,
		sdkFamilyMaxAge: sdkFamilyMaxAge,
	}
}

// AccessTTLSeconds returns the configured access-token lifetime in seconds.
// Used so the refresh endpoint reports the real expiry to clients instead of
// a hard-coded value.
func (s *JWTService) AccessTTLSeconds() int {
	return int(s.accessExpiry.Seconds())
}

// getEnv is a helper function to get env var with fallback
func getEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// GenerateSDKRefreshToken generates a refresh token for SDK usage (90 days)
// This token is embedded in downloaded SDKs for auto-authentication
// Security: Reduced from 1 year to 90 days to minimize exposure window
// A download starts a new token family: the token's sid is its own jti.
func (s *JWTService) GenerateSDKRefreshToken(userID, orgID, email, role string) (string, error) {
	return s.generateSDKRefreshToken(userID, orgID, email, role, "")
}

// generateSDKRefreshToken mints an SDK-download token in the given family; an
// empty family starts a new one named by the new token's jti.
func (s *JWTService) generateSDKRefreshToken(userID, orgID, email, role, family string) (string, error) {
	now := time.Now()
	sdkExpiry := 90 * 24 * time.Hour // 90 days (reduced from 365 for security)
	id := uuid.New().String()
	if family == "" {
		family = id
	}

	claims := JWTClaims{
		UserID:         userID,
		OrganizationID: orgID,
		Email:          email,
		Role:           role,
		TokenType:      TokenTypeSDK,
		SessionID:      family,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(sdkExpiry)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    IssuerSDK,
			Subject:   userID,
			ID:        id,
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secret)
}

// GenerateTokenPair generates a login pair. The refresh token starts a new
// family (its sid is its own jti) and records the sign-in's time (auth_time,
// its own iat); the access token carries that same family and sign-in time,
// so a credential-minting route can refuse an access token whose session
// was revoked, and AuthMiddleware one whose sign-in is past SessionMaxAge.
func (s *JWTService) GenerateTokenPair(userID, orgID, email, role string) (accessToken, refreshToken string, err error) {
	refreshToken, err = s.GenerateRefreshToken(userID, orgID)
	if err != nil {
		return "", "", err
	}
	claims, err := s.ValidateToken(refreshToken)
	if err != nil {
		return "", "", err
	}
	accessToken, err = s.generateAccessToken(userID, orgID, email, role, claims.FamilyID(), claims.SignedInAt())
	if err != nil {
		return "", "", err
	}
	return accessToken, refreshToken, nil
}

// ReauthenticatedPair mints the successor of a login refresh token whose user
// has just presented their password again: a refresh token in the presented
// token's family whose auth_time is now (equal to its own iat), and an access
// token in the same family carrying that auth_time. Only a login refresh
// token (typ refresh, the user issuer) has a successor here. As with
// RefreshTokenPair, the email and role are the caller's, read from the user
// record, and nothing is retired here: the caller retires the presented token.
func (s *JWTService) ReauthenticatedPair(presented *JWTClaims, email, role string) (accessToken, refreshToken string, err error) {
	if presented == nil || presented.TokenType != TokenTypeRefresh || presented.Issuer != IssuerUser || presented.FamilyID() == "" {
		return "", "", fmt.Errorf("only a login refresh token has a re-authenticated successor")
	}
	refreshToken, err = s.generateRefreshToken(presented.UserID, presented.OrganizationID, presented.FamilyID(), time.Time{})
	if err != nil {
		return "", "", err
	}
	claims, err := s.ValidateToken(refreshToken)
	if err != nil {
		return "", "", err
	}
	accessToken, err = s.generateAccessToken(presented.UserID, presented.OrganizationID, email, role, claims.FamilyID(), claims.SignedInAt())
	if err != nil {
		return "", "", err
	}
	return accessToken, refreshToken, nil
}

// GenerateAccessToken generates a standalone access token that belongs to no
// family (sid absent) and carries no sign-in time (auth_time absent). Access
// tokens minted with a login pair carry the pair's family and sign-in time
// through generateAccessToken.
func (s *JWTService) GenerateAccessToken(userID, orgID, email, role string) (string, error) {
	return s.generateAccessToken(userID, orgID, email, role, "", time.Time{})
}

// generateAccessToken mints an access token in the given family; an empty
// family mints one that belongs to no family. signedIn is the time of the
// sign-in the token belongs to, carried as auth_time; the zero time leaves
// the claim out (an SDK-download family or a standalone token).
func (s *JWTService) generateAccessToken(userID, orgID, email, role, family string, signedIn time.Time) (string, error) {
	return s.mintAccessToken(userID, orgID, email, role, family, signedIn, "")
}

// mintAccessToken is generateAccessToken with the token's credential claim:
// CredentialSDK for a token minted from an SDK credential, "" for any other.
func (s *JWTService) mintAccessToken(userID, orgID, email, role, family string, signedIn time.Time, credential string) (string, error) {
	now := time.Now()
	var authTime *jwt.NumericDate
	if !signedIn.IsZero() {
		authTime = jwt.NewNumericDate(signedIn)
	}
	claims := JWTClaims{
		UserID:         userID,
		OrganizationID: orgID,
		Email:          email,
		Role:           role,
		TokenType:      TokenTypeAccess,
		SessionID:      family,
		AuthTime:       authTime,
		Credential:     credential,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(s.accessExpiry)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    IssuerUser,
			Subject:   userID,
			ID:        uuid.New().String(),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secret)
}

// GenerateServiceToken mints an access token for a machine principal — an agent
// that authenticated at the OAuth token endpoint via RFC 7523 jwt-bearer.
//
// SECURITY: deliberately different from GenerateAccessToken in two ways.
//   - Issuer is IssuerService, which AuthMiddleware rejects. A service token
//     therefore cannot be presented on any human-authenticated route, even one
//     that forgets to add a gate.
//   - Role is left EMPTY. Previously this path minted role="service", a string
//     absent from the domain.UserRole enum. MemberMiddleware rejected only
//     "viewer", so "service" traversed it and reached 35 routes including
//     GET /agents/:id/credentials — letting one compromised agent read every
//     sibling agent's private key in the same organization. An empty role now
//     fails every role gate's type assertion as well as its allow-list.
//
// Subject is the agent's own ID; ServicePrincipalMiddleware pins route access to
// it so a service principal can only ever act on itself.
func (s *JWTService) GenerateServiceToken(agentID, orgID string) (string, error) {
	now := time.Now()
	claims := JWTClaims{
		UserID:         agentID,
		OrganizationID: orgID,
		TokenType:      TokenTypeAccess,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(s.accessExpiry)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    IssuerService,
			Subject:   agentID,
			ID:        uuid.New().String(),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secret)
}

// GenerateRefreshToken generates a login refresh token that starts a new
// token family (its sid is its own jti).
func (s *JWTService) GenerateRefreshToken(userID, orgID string) (string, error) {
	return s.generateRefreshToken(userID, orgID, "", time.Time{})
}

// generateRefreshToken mints a login refresh token in the given family; an
// empty family starts a new one named by the new token's jti. signedIn is the
// sign-in's time carried as auth_time; the zero time means this token is the
// sign-in and auth_time equals its iat.
func (s *JWTService) generateRefreshToken(userID, orgID, family string, signedIn time.Time) (string, error) {
	now := time.Now()
	id := uuid.New().String()
	if family == "" {
		family = id
	}
	if signedIn.IsZero() {
		signedIn = now
	}
	claims := JWTClaims{
		UserID:         userID,
		OrganizationID: orgID,
		TokenType:      TokenTypeRefresh,
		SessionID:      family,
		AuthTime:       jwt.NewNumericDate(signedIn),
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(s.refreshExpiry)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    IssuerUser,
			Subject:   userID,
			ID:        id,
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secret)
}

// ErrTokenTextNotCanonical is returned for a token whose signature verifies
// but whose text is not the one spelling of it. See canonicalTokenText.
var ErrTokenTextNotCanonical = errors.New("token text is not in its one spelling")

// tokenParser is the parser of every token this service reads. It decodes
// each part strictly, so stray bits in the last character of a part are
// refused.
var tokenParser = jwt.NewParser(jwt.WithStrictDecoding())

const base64URLAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// canonicalTokenText reports whether raw is the one spelling of a compact
// signed token whose signature bytes are signature: three parts, the first
// two made only of base64url characters, and the third the base64url text of
// signature without padding. The signature covers the text of the first two
// parts, and an HMAC has one value, so a token has exactly one text that
// passes this. The parser alone does not give that: without strict decoding
// it takes stray bits in the last character, and with it the decoder still
// skips a line break inside a part.
//
// The sdk_tokens row of a refresh token is found by the SHA-256 of the
// token's text (token_hash), and that row is where its use, its revocation
// and its family are read. With one accepted text per token, the hash of the
// text is fixed by the signed token, and no second text of a token can miss
// its row.
func canonicalTokenText(raw string, signature []byte) bool {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts[:2] {
		if part == "" || strings.Trim(part, base64URLAlphabet) != "" {
			return false
		}
	}
	return len(signature) > 0 && parts[2] == base64.RawURLEncoding.EncodeToString(signature)
}

// ValidateToken validates and parses a JWT token. The token is decoded
// strictly and must be in its one spelling (canonicalTokenText): any other
// text of the same token is refused with ErrTokenTextNotCanonical.
func (s *JWTService) ValidateToken(tokenString string) (*JWTClaims, error) {
	token, err := tokenParser.ParseWithClaims(tokenString, &JWTClaims{}, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return s.secret, nil
	})

	if err != nil {
		return nil, err
	}
	if !canonicalTokenText(tokenString, token.Signature) {
		return nil, ErrTokenTextNotCanonical
	}

	if claims, ok := token.Claims.(*JWTClaims); ok && token.Valid {
		return claims, nil
	}

	return nil, fmt.Errorf("invalid token")
}

// RefreshTokenPair mints a new access token and a new refresh token of the
// presented token's kind (a login refresh token carries JWT_REFRESH_TTL, 168h
// by default; an SDK token 90 days). The new refresh token and the new access
// token carry the presented token's family (sid); a new login refresh token
// also carries the sign-in time (auth_time), so the sign-in stays one family,
// with one start, across rotations, and an SDK download stays one family
// across its rotations. It retires nothing itself: the refresh handler denylists a login
// token's jti (and returns the presented token unchanged when it cannot) and
// revokes an SDK token's sdk_tokens row by hash.
// Returns: newAccessToken, newRefreshToken, error
//
// A refresh token is an identity handle, not an authorization grant: the
// caller supplies the principal's CURRENT email and role (read from the user
// record), and nothing here reads the refresh token's own Email or Role
// claims. Login-issued refresh tokens carry none; an embedded role would
// outlive a demotion for the refresh lifetime.
func (s *JWTService) RefreshTokenPair(refreshToken, email, role string) (string, string, error) {
	claims, err := s.ValidateToken(refreshToken)
	if err != nil {
		return "", "", err
	}

	// Only refresh and SDK tokens are accepted at the refresh endpoint.
	// - Access tokens must not be replayed here.
	// - The legacy empty-typ grace (tokens minted before 2026-06-19) is retired
	//   as of 2026-09-15: 90-day SDK tokens issued before the rollout have aged out.
	if claims.TokenType == TokenTypeAccess {
		return "", "", fmt.Errorf("access token cannot be used to refresh")
	}
	if claims.TokenType != TokenTypeRefresh && claims.TokenType != TokenTypeSDK {
		return "", "", fmt.Errorf("token type %q is not valid for refresh", claims.TokenType)
	}

	// Check if this is an SDK token (different issuer)
	isSDKToken := claims.Issuer == IssuerSDK

	var newAccessToken, newRefreshToken string

	// Generate new access token from the supplied principal, in the presented
	// token's family; a login family's sign-in time comes with it, an
	// SDK-download family has none. The access token of an SDK-download
	// family carries the credential claim that marks it.
	signedIn, credential := claims.SignedInAt(), ""
	if isSDKToken {
		signedIn, credential = time.Time{}, CredentialSDK
	}
	newAccessToken, err = s.mintAccessToken(claims.UserID, claims.OrganizationID, email, role, claims.FamilyID(), signedIn, credential)
	if err != nil {
		return "", "", err
	}

	// Generate new refresh token (with same type as original)
	if isSDKToken {
		newRefreshToken, err = s.generateSDKRefreshToken(claims.UserID, claims.OrganizationID, email, role, claims.FamilyID())
	} else {
		newRefreshToken, err = s.generateRefreshToken(claims.UserID, claims.OrganizationID, claims.FamilyID(), claims.SignedInAt())
	}
	if err != nil {
		return "", "", err
	}

	return newAccessToken, newRefreshToken, nil
}

// GetTokenID returns the JTI (token ID) of a token whose signature verifies
// and whose text is in its one spelling. It is ValidateToken's parse; the
// caller gets the id alone.
func (s *JWTService) GetTokenID(tokenString string) (string, error) {
	token, err := tokenParser.ParseWithClaims(tokenString, &JWTClaims{}, func(token *jwt.Token) (interface{}, error) {
		// SECURITY: Enforce HMAC signing method to prevent algorithm confusion attacks
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return s.secret, nil
	})

	if err != nil {
		return "", err
	}
	// The id is used to find and to mark the token, so it is read only from
	// the one spelling of the token, as ValidateToken reads it.
	if !canonicalTokenText(tokenString, token.Signature) {
		return "", ErrTokenTextNotCanonical
	}

	if claims, ok := token.Claims.(*JWTClaims); ok {
		return claims.ID, nil
	}

	return "", fmt.Errorf("failed to extract token ID")
}
