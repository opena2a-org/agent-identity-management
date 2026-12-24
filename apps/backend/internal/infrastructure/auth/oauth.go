package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// OAuthProvider represents an OAuth2 provider
type OAuthProvider string

const (
	ProviderGoogle    OAuthProvider = "google"
	ProviderMicrosoft OAuthProvider = "microsoft"
	ProviderOkta      OAuthProvider = "okta"
)

// OAuthConfig holds OAuth2 configuration
type OAuthConfig struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string
	AuthURL      string
	TokenURL     string
	UserInfoURL  string
}

// OAuthUser represents user information from OAuth provider
type OAuthUser struct {
	ID        string
	Email     string
	Name      string
	AvatarURL string
	Provider  string
	// EmailVerified is the provider's claim that Email is verified: Google's
	// verified_email, Okta's email_verified. It is false when the provider
	// sends no such claim or sends one that is not a JSON boolean, so a caller
	// that links or registers an account by Email must refuse when it is false.
	EmailVerified bool
}

// OAuthService handles OAuth2 authentication
type OAuthService struct {
	configs map[OAuthProvider]*OAuthConfig
}

// NewOAuthService creates a new OAuth service
func NewOAuthService() *OAuthService {
	return &OAuthService{
		configs: map[OAuthProvider]*OAuthConfig{
			ProviderGoogle: {
				ClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
				ClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
				RedirectURL:  os.Getenv("GOOGLE_REDIRECT_URI"),
				AuthURL:      "https://accounts.google.com/o/oauth2/v2/auth",
				TokenURL:     "https://oauth2.googleapis.com/token",
				UserInfoURL:  "https://www.googleapis.com/oauth2/v2/userinfo",
			},
			ProviderMicrosoft: {
				ClientID:     os.Getenv("MICROSOFT_CLIENT_ID"),
				ClientSecret: os.Getenv("MICROSOFT_CLIENT_SECRET"),
				RedirectURL:  os.Getenv("MICROSOFT_REDIRECT_URI"),
				AuthURL:      "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
				TokenURL:     "https://login.microsoftonline.com/common/oauth2/v2.0/token",
				UserInfoURL:  "https://graph.microsoft.com/v1.0/me",
			},
			ProviderOkta: {
				ClientID:     os.Getenv("OKTA_CLIENT_ID"),
				ClientSecret: os.Getenv("OKTA_CLIENT_SECRET"),
				RedirectURL:  os.Getenv("OKTA_REDIRECT_URI"),
				AuthURL:      fmt.Sprintf("https://%s/oauth2/v1/authorize", os.Getenv("OKTA_DOMAIN")),
				TokenURL:     fmt.Sprintf("https://%s/oauth2/v1/token", os.Getenv("OKTA_DOMAIN")),
				UserInfoURL:  fmt.Sprintf("https://%s/oauth2/v1/userinfo", os.Getenv("OKTA_DOMAIN")),
			},
		},
	}
}

// GetAuthURL generates the OAuth2 authorization URL
func (s *OAuthService) GetAuthURL(provider OAuthProvider, state string) (string, error) {
	config, ok := s.configs[provider]
	if !ok {
		return "", fmt.Errorf("unsupported provider: %s", provider)
	}

	var scope string
	switch provider {
	case ProviderGoogle:
		scope = "openid email profile"
	case ProviderMicrosoft:
		scope = "openid email profile User.Read"
	case ProviderOkta:
		scope = "openid email profile"
	}

	// SECURITY: URL-encode all parameters to prevent parameter injection
	authURL := fmt.Sprintf("%s?client_id=%s&redirect_uri=%s&response_type=code&scope=%s&state=%s",
		config.AuthURL,
		url.QueryEscape(config.ClientID),
		url.QueryEscape(config.RedirectURL),
		url.QueryEscape(scope),
		url.QueryEscape(state),
	)

	return authURL, nil
}

// ExchangeCode exchanges authorization code for access token
func (s *OAuthService) ExchangeCode(ctx context.Context, provider OAuthProvider, code string) (string, error) {
	config, ok := s.configs[provider]
	if !ok {
		return "", fmt.Errorf("unsupported provider: %s", provider)
	}

	// SECURITY: URL-encode all parameters to prevent injection
	data := fmt.Sprintf("client_id=%s&client_secret=%s&code=%s&redirect_uri=%s&grant_type=authorization_code",
		url.QueryEscape(config.ClientID),
		url.QueryEscape(config.ClientSecret),
		url.QueryEscape(code),
		url.QueryEscape(config.RedirectURL),
	)

	req, err := http.NewRequestWithContext(ctx, "POST", config.TokenURL, strings.NewReader(data))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token exchange failed with status: %d", resp.StatusCode)
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}

	accessToken, ok := result["access_token"].(string)
	if !ok {
		return "", fmt.Errorf("no access token in response")
	}

	return accessToken, nil
}

// GetUserInfo fetches user information using access token
func (s *OAuthService) GetUserInfo(ctx context.Context, provider OAuthProvider, accessToken string) (*OAuthUser, error) {
	config, ok := s.configs[provider]
	if !ok {
		return nil, fmt.Errorf("unsupported provider: %s", provider)
	}

	req, err := http.NewRequestWithContext(ctx, "GET", config.UserInfoURL, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("get user info failed: %d - %s", resp.StatusCode, string(body))
	}

	var userInfo map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&userInfo); err != nil {
		return nil, err
	}

	return s.parseUserInfo(provider, userInfo)
}

// parseUserInfo parses provider-specific user info
func (s *OAuthService) parseUserInfo(provider OAuthProvider, info map[string]interface{}) (*OAuthUser, error) {
	user := &OAuthUser{
		Provider: string(provider),
	}

	switch provider {
	case ProviderGoogle:
		user.ID = getStringField(info, "id")
		user.Email = getStringField(info, "email")
		user.Name = getStringField(info, "name")
		user.AvatarURL = getStringField(info, "picture")
		user.EmailVerified = getBoolField(info, "verified_email")

	case ProviderMicrosoft:
		user.ID = getStringField(info, "id")
		user.Email = getStringField(info, "userPrincipalName")
		if user.Email == "" {
			user.Email = getStringField(info, "mail")
		}
		user.Name = getStringField(info, "displayName")
		// No email-verified claim is read for Microsoft, so EmailVerified stays false.

	case ProviderOkta:
		user.ID = getStringField(info, "sub")
		user.Email = getStringField(info, "email")
		user.Name = getStringField(info, "name")
		user.EmailVerified = getBoolField(info, "email_verified")
	}

	if user.ID == "" || user.Email == "" {
		return nil, fmt.Errorf("missing required user fields")
	}

	return user, nil
}

// getStringField safely extracts a string field from map
func getStringField(m map[string]interface{}, key string) string {
	if val, ok := m[key].(string); ok {
		return val
	}
	return ""
}

// getBoolField reports whether a field of the map is the JSON boolean true; a
// missing field or a value of another type reads as false.
func getBoolField(m map[string]interface{}, key string) bool {
	val, ok := m[key].(bool)
	return ok && val
}

// GenerateState generates a random state for CSRF protection
func GenerateState() string {
	return uuid.New().String()
}

// HashAPIKey hashes an API key using bcrypt
func HashAPIKey(key string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(key), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// CompareAPIKey compares a plain API key with a hash
func CompareAPIKey(hash, key string) error {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(key))
}
