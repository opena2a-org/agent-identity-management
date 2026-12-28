package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config holds all configuration for the application. Load reads every
// environment variable the server process reads itself; the variables read by
// other packages (sign-in token lifetimes, rate limits, email delivery,
// telemetry, the key vault) are read there.
type Config struct {
	Server      ServerConfig
	Database    DatabaseConfig
	Redis       RedisConfig
	JWT         JWTConfig
	OAuth       OAuthConfig
	Auth        AuthConfig
	Admin       AdminSeedConfig
	Registry    RegistryConfig
	Secrets     SecretsBackendsConfig
	FGA         FGAConfig
	Telemetry   TelemetryConfig
	Email       EmailConfig
	SIEM        SIEMConfig
	SigningKeys SigningKeysConfig
	Jobs        JobsConfig
	PAM         PAMConfig
	// WorkloadEnroll holds the workload enrolment rule settings.
	WorkloadEnroll WorkloadEnrollConfig
}

// ServerConfig holds server configuration
type ServerConfig struct {
	// Host is the address the API listener binds, read by ListenHost: HOST
	// when it is set and not empty, otherwise 0.0.0.0 in a container and
	// 127.0.0.1 outside one. See issue #757.
	Host        string
	Port        string
	Environment string
	LogLevel    string
	FrontendURL string
	// MetricsAuthToken is METRICS_AUTH_TOKEN as set. The metrics wiring in
	// cmd/server treats a value shorter than 32 characters as unset. With a
	// token, GET /metrics answers on the API listener and on the dedicated
	// metrics listener behind an `Authorization: Bearer <token>` check.
	// Without one, the API listener has no /metrics route and the dedicated
	// listener (METRICS_LISTEN_ADDR) serves it only on a loopback address.
	// See issue #348.
	MetricsAuthToken string
	// MetricsListenAddr is the address of the dedicated metrics listener
	// (METRICS_LISTEN_ADDR), DefaultMetricsListenAddr when it is unset.
	MetricsListenAddr string
	// AllowedOrigins are the CORS origins (ALLOWED_ORIGINS, comma-separated,
	// split as written). The CORS middleware validates them.
	AllowedOrigins []string
	// PublicOrigin is AIM_PUBLIC_ORIGIN as set, "" when it is unset or empty:
	// the deployment's public origin, the audience AgentRequestV2Middleware
	// requires a signed agent request (domain.AgentRequestSchemeID) to name,
	// compared byte for byte. Load keeps it as written: it does not trim it,
	// lowercase it or check its form. The middleware refuses every statement
	// when it is given "".
	PublicOrigin string
	// Revision is CONTAINER_APP_REVISION as set, "" when it is unset or empty:
	// the variable Azure Container Apps sets in each container of a revision
	// to that revision's name. GET /health/ready reports it as revision. Load
	// keeps it as written.
	Revision string
}

// DefaultMetricsListenAddr is loopback on the port the OpenTelemetry
// Prometheus exporter also defaults to; 9090 is Prometheus itself.
const DefaultMetricsListenAddr = "127.0.0.1:9464"

// defaultAllowedOrigin is the dashboard's development origin, the only CORS
// origin when ALLOWED_ORIGINS is unset.
const defaultAllowedOrigin = "http://localhost:3000"

// DatabaseConfig holds database configuration
type DatabaseConfig struct {
	Host            string
	Port            int
	User            string
	Password        string
	Database        string
	SSLMode         string
	MaxConnections  int
	ConnMaxLifetime time.Duration
	// PoolRole is the role the request pool sets on every connection it opens
	// (POSTGRES_POOL_ROLE). Empty, the default, sets none.
	PoolRole string
	// ReplicaURL is the connection string of a read replica
	// (POSTGRES_REPLICA_URL). Empty, the default, routes every read to the
	// primary. Set, the verification path reads from the replica whenever the
	// replica holds every write the primary has committed, and from the
	// primary otherwise, so a revocation takes effect at once.
	ReplicaURL string
	// ScopeCensus turns on the row security census of the request pool
	// (POSTGRES_SCOPE_CENSUS=on). Off by default.
	ScopeCensus bool
	// AppUser is the login role `aim-server migrate` provisions for the
	// server (POSTGRES_APP_USER); empty provisions none. AppPassword is its
	// password (POSTGRES_APP_PASSWORD).
	AppUser     string
	AppPassword string
}

// RedisConfig holds Redis configuration
type RedisConfig struct {
	Host     string
	Port     int
	Password string
	DB       int
	UseTLS   bool
	// Configured is true when REDIS_HOST names a Redis. The localhost default
	// is still tried when it is unset, but does not make Redis configured.
	Configured bool
	// Disabled is true when REDIS_HOST is set to the empty string: the server
	// makes no Redis connection, not even to the localhost default.
	Disabled bool
}

// JWTConfig holds JWT configuration. Token lifetimes (JWT_ACCESS_TTL,
// JWT_REFRESH_TTL, JWT_SESSION_MAX_AGE) are read by auth.NewJWTService.
type JWTConfig struct {
	Secret string
}

// OAuthConfig holds OAuth provider configurations
type OAuthConfig struct {
	Google    OAuthProvider
	Microsoft OAuthProvider
	Okta      OktaProvider
}

// OAuthProvider holds OAuth provider configuration
type OAuthProvider struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string
}

// OktaProvider holds Okta-specific configuration
type OktaProvider struct {
	ClientID     string
	ClientSecret string
	Domain       string
	RedirectURL  string
}

// AuthConfig holds the token revocation setting.
type AuthConfig struct {
	// RevocationFailOpen lets a request through when the revocation store
	// cannot be reached (AUTH_REVOCATION_FAIL_OPEN=true, in any case). Off by
	// default: a store outage refuses the request.
	RevocationFailOpen bool
}

// AdminSeedConfig holds the first administrator the server seeds at startup.
type AdminSeedConfig struct {
	// Password is ADMIN_PASSWORD; empty seeds no administrator.
	Password string
	// Email is ADMIN_EMAIL, admin@opena2a.org when it is unset.
	Email string
	// Name is ADMIN_NAME, "System Administrator" when it is unset.
	Name string
}

// WorkloadEnrollConfig holds the settings for workload enrolment: the one
// audience a workload token must carry, and the one workload enrolment rule an
// install can write from its environment. With none of them set the server
// does nothing and logs nothing. Load keeps every value as set and checks
// none: the rule is checked when it is saved.
type WorkloadEnrollConfig struct {
	// Audience is WORKLOAD_ENROLL_AUDIENCE: the one audience a workload token
	// must carry, this server's own public address. No default.
	Audience string
	// Issuer is WORKLOAD_ENROLL_RULE_ISSUER.
	Issuer string
	// TenantClaim is WORKLOAD_ENROLL_RULE_TENANT_CLAIM: the claim of the
	// issuer's tokens that names the tenant.
	TenantClaim string
	// TenantValue is WORKLOAD_ENROLL_RULE_TENANT_VALUE: the value of the tenant
	// claim that means this install's organisation.
	TenantValue string
	// JWKS is WORKLOAD_ENROLL_RULE_JWKS: a JWK Set of the issuer's public keys,
	// as JSON, as set.
	JWKS string
	// Capabilities is WORKLOAD_ENROLL_RULE_CAPABILITIES, comma separated: each
	// entry trimmed, the empty ones dropped. Never nil.
	Capabilities []string
}

// RegistryConfig holds the OpenA2A Registry settings.
type RegistryConfig struct {
	// BridgeURL is REGISTRY_BRIDGE_URL, https://api.oa2a.org when it is unset.
	BridgeURL string
	// BridgeEnabled turns on the attestation push (REGISTRY_BRIDGE_ENABLED,
	// exactly "true").
	BridgeEnabled bool
	// ATCIssuerURI is ATC_ISSUER_URI, https://aim.opena2a.org when it is unset.
	ATCIssuerURI string
	// URL is REGISTRY_URL, the base URL of the discovery document of the
	// authority whose signed revocation list the server holds, and empty when
	// it is unset: the server then reads no list.
	URL string
	// ATCCRLEndpoint is ATC_CRL_ENDPOINT, empty when it is unset. When it and
	// REGISTRY_URL are set, the list is read from it instead of the address
	// the discovery document names. The ATC verifier does not read the list:
	// an ATC the server verifies is checked against the status of its agent in
	// the server's store.
	ATCCRLEndpoint string
	// CredentialTrustAnchors is CREDENTIAL_TRUST_ANCHORS, empty when it is
	// unset: the issuers POST /api/v1/credentials/verify trusts and their
	// public keys, as a JSON array the server reads at startup. With none,
	// the route accepts no credential.
	CredentialTrustAnchors string
}

// SecretsBackendsConfig holds the external secrets backends. Each one is
// turned on by its first variable: VAULT_ADDR, AWS_SECRETS_REGION,
// AZURE_KEYVAULT_URL, GCP_SECRETS_PROJECT, OP_CONNECT_HOST and
// CYBERARK_CCP_URL.
type SecretsBackendsConfig struct {
	Vault         VaultConfig
	AWS           AWSSecretsConfig
	AzureVaultURL string
	GCPProject    string
	OnePassword   OnePasswordConfig
	CyberArkCCP   CyberArkCCPConfig
}

// VaultConfig holds the HashiCorp Vault backend settings (VAULT_*).
type VaultConfig struct {
	Addr      string
	MountPath string
	AuthPath  string
	Role      string
	Token     string
	Namespace string
}

// AWSSecretsConfig holds the AWS Secrets Manager backend settings.
type AWSSecretsConfig struct {
	Region   string
	KMSKeyID string
	Prefix   string
}

// OnePasswordConfig holds the 1Password Connect backend settings.
type OnePasswordConfig struct {
	ConnectHost  string
	ConnectToken string
	VaultUUID    string
}

// CyberArkCCPConfig holds the CyberArk Central Credential Provider backend
// settings (CYBERARK_CCP_*): the https base URL of the CCP web service, the
// application ID and safe the server asks CCP for, the PEM client certificate
// and private key the server presents, and a PEM CA bundle that verifies the
// CCP server.
type CyberArkCCPConfig struct {
	URL        string
	AppID      string
	Safe       string
	CertPath   string
	KeyPath    string
	CACertPath string
}

// FGAConfig holds the authorization engine's endpoints; empty keeps the
// engine's own.
type FGAConfig struct {
	DaemonURL      string
	RegistryASCURL string
	// StoreDeclaredPurpose is AIM_STORE_DECLARED_PURPOSE: whether the purpose
	// an agent declares for an access request is kept with the decision.
	// False unless the variable is set to true.
	StoreDeclaredPurpose bool
}

// TelemetryConfig holds the settings of what the server exports. Where it
// exports to is read from the OTEL_* variables by the telemetry package.
type TelemetryConfig struct {
	// ToolCallDecisionEvents turns the tool call decision event on. Off
	// unless AIM_TOOL_CALL_DECISION_EVENTS is exactly "true".
	ToolCallDecisionEvents bool
}

// EmailConfig holds the email settings the startup line names. The email
// package reads the same two variables, with the same rule, to choose the
// provider and the sender.
type EmailConfig struct {
	// Provider is EMAIL_PROVIDER, azure when it is unset.
	Provider    string
	FromAddress string
}

// SIEMConfig holds the SIEM_* variables as set. siem.SettingsFromEnv reads
// them through Value and validates them.
type SIEMConfig struct {
	SplunkHECURL   string
	SplunkHECToken string
	SplunkIndex    string
	MinSeverity    string

	SentinelEndpoint       string
	SentinelDCRImmutableID string
	SentinelStreamName     string
	SentinelTenantID       string
	SentinelClientID       string
	SentinelClientSecret   string
	SentinelAuthorityHost  string
}

// Value returns the named SIEM_* variable as Load read it, and "" for a name
// SIEMConfig does not hold.
func (s SIEMConfig) Value(name string) string {
	switch name {
	case "SIEM_SPLUNK_HEC_URL":
		return s.SplunkHECURL
	case "SIEM_SPLUNK_HEC_TOKEN":
		return s.SplunkHECToken
	case "SIEM_SPLUNK_INDEX":
		return s.SplunkIndex
	case "SIEM_MIN_SEVERITY":
		return s.MinSeverity
	case "SIEM_SENTINEL_ENDPOINT":
		return s.SentinelEndpoint
	case "SIEM_SENTINEL_DCR_IMMUTABLE_ID":
		return s.SentinelDCRImmutableID
	case "SIEM_SENTINEL_STREAM_NAME":
		return s.SentinelStreamName
	case "SIEM_SENTINEL_TENANT_ID":
		return s.SentinelTenantID
	case "SIEM_SENTINEL_CLIENT_ID":
		return s.SentinelClientID
	case "SIEM_SENTINEL_CLIENT_SECRET":
		return s.SentinelClientSecret
	case "SIEM_SENTINEL_AUTHORITY_HOST":
		return s.SentinelAuthorityHost
	}
	return ""
}

// SigningKeysConfig holds the provisioned server signing keys, one
// AIM_SIGNING_KEY_<PURPOSE> and one AIM_SIGNING_KEY_<PURPOSE>_RETIRED per
// purpose, as set. crypto.LoadSigningKeyRing reads them through Value and
// validates them.
type SigningKeysConfig struct {
	CardAttestation        string
	CardAttestationRetired string
	ATCIssuer              string
	ATCIssuerRetired       string
}

// Value returns the named AIM_SIGNING_KEY_* variable as Load read it, and ""
// for a name SigningKeysConfig does not hold.
func (k SigningKeysConfig) Value(name string) string {
	switch name {
	case "AIM_SIGNING_KEY_CARD_ATTESTATION":
		return k.CardAttestation
	case "AIM_SIGNING_KEY_CARD_ATTESTATION_RETIRED":
		return k.CardAttestationRetired
	case "AIM_SIGNING_KEY_ATC_ISSUER":
		return k.ATCIssuer
	case "AIM_SIGNING_KEY_ATC_ISSUER_RETIRED":
		return k.ATCIssuerRetired
	}
	return ""
}

// PAMConfig holds the privileged access management setting.
type PAMConfig struct {
	// Enabled turns on the privileged access management service and its
	// /api/v1/pam routes (PAM_ENABLED, exactly "true"). Off by default: the
	// server then builds no PAM service and mounts no PAM route.
	Enabled bool
}

// JobsConfig holds the intervals of two background jobs as set:
// DRIFT_MONITOR_INTERVAL for the capability drift monitor and
// TRUST_REEVALUATION_INTERVAL for the trust re-evaluation job. cmd/server
// reads them through Value and validates them.
type JobsConfig struct {
	DriftMonitorInterval      string
	TrustReevaluationInterval string
}

// Value returns the named interval variable as Load read it, and "" for a
// name JobsConfig does not hold.
func (j JobsConfig) Value(name string) string {
	switch name {
	case "DRIFT_MONITOR_INTERVAL":
		return j.DriftMonitorInterval
	case "TRUST_REEVALUATION_INTERVAL":
		return j.TrustReevaluationInterval
	}
	return ""
}

// Load loads configuration from environment variables.
//
// One rule holds for every variable: an empty value is read as unset, so it
// gives the default, and a value is used as written, never trimmed, so a
// value of spaces is a value. REDIS_HOST is the one exception: set and empty,
// it turns Redis off. A number or a duration that does not parse gives the
// default. A flag is on only for its word: "true" for REDIS_USE_TLS and
// REGISTRY_BRIDGE_ENABLED and PAM_ENABLED, "true" in any case for AUTH_REVOCATION_FAIL_OPEN,
// and "on" for POSTGRES_SCOPE_CENSUS. JWT_SECRET, POSTGRES_HOST, POSTGRES_USER
// and POSTGRES_DB are required.
func Load() (*Config, error) {
	database, err := LoadDatabase()
	if err != nil {
		return nil, err
	}
	config := &Config{
		Server:   LoadServer(),
		Database: database,
		Redis: RedisConfig{
			Host:     getEnv("REDIS_HOST", "localhost"),
			Port:     getEnvAsInt("REDIS_PORT", 6379),
			Password: getEnv("REDIS_PASSWORD", ""),
			DB:       getEnvAsInt("REDIS_DB", 0),
			UseTLS:   getEnvFlag("REDIS_USE_TLS", "true"),

			Configured: getenv("REDIS_HOST") != "",
			Disabled:   isSetAndEmpty("REDIS_HOST"),
		},
		JWT: JWTConfig{
			Secret: getEnvRequired("JWT_SECRET"),
		},
		OAuth: OAuthConfig{
			Google: OAuthProvider{
				ClientID:     getEnv("GOOGLE_CLIENT_ID", ""),
				ClientSecret: getEnv("GOOGLE_CLIENT_SECRET", ""),
				RedirectURL:  getEnv("GOOGLE_REDIRECT_URL", "http://localhost:8080/api/v1/auth/callback/google"),
			},
			Microsoft: OAuthProvider{
				ClientID:     getEnv("MICROSOFT_CLIENT_ID", ""),
				ClientSecret: getEnv("MICROSOFT_CLIENT_SECRET", ""),
				RedirectURL:  getEnv("MICROSOFT_REDIRECT_URL", "http://localhost:8080/api/v1/auth/callback/microsoft"),
			},
			Okta: OktaProvider{
				ClientID:     getEnv("OKTA_CLIENT_ID", ""),
				ClientSecret: getEnv("OKTA_CLIENT_SECRET", ""),
				Domain:       getEnv("OKTA_DOMAIN", ""),
				RedirectURL:  getEnv("OKTA_REDIRECT_URL", "http://localhost:8080/api/v1/auth/callback/okta"),
			},
		},
		Auth: AuthConfig{
			RevocationFailOpen: strings.EqualFold(getenv("AUTH_REVOCATION_FAIL_OPEN"), "true"),
		},
		Admin: LoadAdminSeed(),
		WorkloadEnroll: WorkloadEnrollConfig{
			Audience:     getEnv("WORKLOAD_ENROLL_AUDIENCE", ""),
			Issuer:       getEnv("WORKLOAD_ENROLL_RULE_ISSUER", ""),
			TenantClaim:  getEnv("WORKLOAD_ENROLL_RULE_TENANT_CLAIM", ""),
			TenantValue:  getEnv("WORKLOAD_ENROLL_RULE_TENANT_VALUE", ""),
			JWKS:         getEnv("WORKLOAD_ENROLL_RULE_JWKS", ""),
			Capabilities: splitList(getenv("WORKLOAD_ENROLL_RULE_CAPABILITIES")),
		},
		Registry: RegistryConfig{
			BridgeURL:              getEnv("REGISTRY_BRIDGE_URL", "https://api.oa2a.org"),
			BridgeEnabled:          getEnvFlag("REGISTRY_BRIDGE_ENABLED", "true"),
			ATCIssuerURI:           getEnv("ATC_ISSUER_URI", "https://aim.opena2a.org"),
			URL:                    getEnv("REGISTRY_URL", ""),
			ATCCRLEndpoint:         getEnv("ATC_CRL_ENDPOINT", ""),
			CredentialTrustAnchors: getEnv("CREDENTIAL_TRUST_ANCHORS", ""),
		},
		Secrets: SecretsBackendsConfig{
			Vault: VaultConfig{
				Addr:      getEnv("VAULT_ADDR", ""),
				MountPath: getEnv("VAULT_MOUNT_PATH", "secret"),
				AuthPath:  getEnv("VAULT_AUTH_PATH", "jwt"),
				Role:      getEnv("VAULT_ROLE", ""),
				Token:     getEnv("VAULT_TOKEN", ""),
				Namespace: getEnv("VAULT_NAMESPACE", ""),
			},
			AWS: AWSSecretsConfig{
				Region:   getEnv("AWS_SECRETS_REGION", ""),
				KMSKeyID: getEnv("AWS_SECRETS_KMS_KEY_ID", ""),
				Prefix:   getEnv("AWS_SECRETS_PREFIX", "aim-secrets/"),
			},
			AzureVaultURL: getEnv("AZURE_KEYVAULT_URL", ""),
			GCPProject:    getEnv("GCP_SECRETS_PROJECT", ""),
			OnePassword: OnePasswordConfig{
				ConnectHost:  getEnv("OP_CONNECT_HOST", ""),
				ConnectToken: getEnv("OP_CONNECT_TOKEN", ""),
				VaultUUID:    getEnv("OP_VAULT_UUID", ""),
			},
			CyberArkCCP: CyberArkCCPConfig{
				URL:        getEnv("CYBERARK_CCP_URL", ""),
				AppID:      getEnv("CYBERARK_CCP_APP_ID", ""),
				Safe:       getEnv("CYBERARK_CCP_SAFE", ""),
				CertPath:   getEnv("CYBERARK_CCP_CERT_PATH", ""),
				KeyPath:    getEnv("CYBERARK_CCP_KEY_PATH", ""),
				CACertPath: getEnv("CYBERARK_CCP_CA_CERT_PATH", ""),
			},
		},
		FGA: FGAConfig{
			DaemonURL:            getEnv("FGA_DAEMON_URL", ""),
			RegistryASCURL:       getEnv("FGA_REGISTRY_ASC_URL", ""),
			StoreDeclaredPurpose: getEnvFlag("AIM_STORE_DECLARED_PURPOSE", "true"),
		},
		Telemetry: TelemetryConfig{
			ToolCallDecisionEvents: getEnvFlag("AIM_TOOL_CALL_DECISION_EVENTS", "true"),
		},
		Email: EmailConfig{
			Provider:    getEnv("EMAIL_PROVIDER", "azure"),
			FromAddress: getEnv("EMAIL_FROM_ADDRESS", ""),
		},
		SIEM: SIEMConfig{
			SplunkHECURL:   getEnv("SIEM_SPLUNK_HEC_URL", ""),
			SplunkHECToken: getEnv("SIEM_SPLUNK_HEC_TOKEN", ""),
			SplunkIndex:    getEnv("SIEM_SPLUNK_INDEX", ""),
			MinSeverity:    getEnv("SIEM_MIN_SEVERITY", ""),

			SentinelEndpoint:       getEnv("SIEM_SENTINEL_ENDPOINT", ""),
			SentinelDCRImmutableID: getEnv("SIEM_SENTINEL_DCR_IMMUTABLE_ID", ""),
			SentinelStreamName:     getEnv("SIEM_SENTINEL_STREAM_NAME", ""),
			SentinelTenantID:       getEnv("SIEM_SENTINEL_TENANT_ID", ""),
			SentinelClientID:       getEnv("SIEM_SENTINEL_CLIENT_ID", ""),
			SentinelClientSecret:   getEnv("SIEM_SENTINEL_CLIENT_SECRET", ""),
			SentinelAuthorityHost:  getEnv("SIEM_SENTINEL_AUTHORITY_HOST", ""),
		},
		SigningKeys: SigningKeysConfig{
			CardAttestation:        getEnv("AIM_SIGNING_KEY_CARD_ATTESTATION", ""),
			CardAttestationRetired: getEnv("AIM_SIGNING_KEY_CARD_ATTESTATION_RETIRED", ""),
			ATCIssuer:              getEnv("AIM_SIGNING_KEY_ATC_ISSUER", ""),
			ATCIssuerRetired:       getEnv("AIM_SIGNING_KEY_ATC_ISSUER_RETIRED", ""),
		},
		Jobs: JobsConfig{
			DriftMonitorInterval:      getEnv("DRIFT_MONITOR_INTERVAL", ""),
			TrustReevaluationInterval: getEnv("TRUST_REEVALUATION_INTERVAL", ""),
		},
		PAM: PAMConfig{
			Enabled: getEnvFlag("PAM_ENABLED", "true"),
		},
	}

	// Validate required fields
	if err := config.Validate(); err != nil {
		return nil, err
	}

	// Print security warnings (non-blocking)
	config.printSecurityWarnings()

	return config, nil
}

// LoadServer reads the server settings, the same variables Load reads for
// Config.Server.
func LoadServer() ServerConfig {
	allowedOrigins := []string{defaultAllowedOrigin}
	if origins := getenv("ALLOWED_ORIGINS"); origins != "" {
		allowedOrigins = strings.Split(origins, ",")
	}
	return ServerConfig{
		Host:              ListenHost(RunningInContainer),
		Port:              getEnv("APP_PORT", "8080"),
		Environment:       getEnv("ENVIRONMENT", "development"),
		LogLevel:          getEnv("LOG_LEVEL", "info"),
		FrontendURL:       getEnv("FRONTEND_URL", "http://localhost:3000"),
		MetricsAuthToken:  getEnv("METRICS_AUTH_TOKEN", ""),
		MetricsListenAddr: getEnv("METRICS_LISTEN_ADDR", DefaultMetricsListenAddr),
		AllowedOrigins:    allowedOrigins,
		PublicOrigin:      getEnv("AIM_PUBLIC_ORIGIN", ""),
		Revision:          getEnv("CONTAINER_APP_REVISION", ""),
	}
}

// LoadAdminSeed reads the ADMIN_* variables, the same ones Load reads for
// Config.Admin.
func LoadAdminSeed() AdminSeedConfig {
	return AdminSeedConfig{
		Password: getEnv("ADMIN_PASSWORD", ""),
		Email:    getEnv("ADMIN_EMAIL", "admin@opena2a.org"),
		Name:     getEnv("ADMIN_NAME", "System Administrator"),
	}
}

// LoadDatabase reads the database connection settings, the same POSTGRES_*
// variables Load reads. `aim-server migrate` reads only these, so the
// migration step needs no other secret in its environment. A missing
// POSTGRES_HOST, POSTGRES_USER or POSTGRES_DB is an error that names every
// missing variable.
func LoadDatabase() (DatabaseConfig, error) {
	var missing []string
	required := func(key string) string {
		value := getenv(key)
		if value == "" {
			missing = append(missing, key)
		}
		return value
	}
	database := DatabaseConfig{
		Host:            required("POSTGRES_HOST"),
		Port:            getEnvAsInt("POSTGRES_PORT", 5432),
		User:            required("POSTGRES_USER"),
		Password:        getEnv("POSTGRES_PASSWORD", ""), // Optional for local dev with no password
		Database:        required("POSTGRES_DB"),
		SSLMode:         getEnv("POSTGRES_SSL_MODE", "disable"),
		MaxConnections:  getEnvAsInt("POSTGRES_MAX_CONNECTIONS", 25),
		ConnMaxLifetime: getEnvAsDuration("POSTGRES_CONN_MAX_LIFETIME", 5*time.Minute),
		PoolRole:        getEnv("POSTGRES_POOL_ROLE", ""),
		ReplicaURL:      strings.TrimSpace(getenv("POSTGRES_REPLICA_URL")),
		ScopeCensus:     getEnvFlag("POSTGRES_SCOPE_CENSUS", "on"),
		AppUser:         getEnv("POSTGRES_APP_USER", ""),
		AppPassword:     getEnv("POSTGRES_APP_PASSWORD", ""),
	}
	if len(missing) > 0 {
		return DatabaseConfig{}, fmt.Errorf("required environment variable(s) not set: %s", strings.Join(missing, ", "))
	}
	return database, nil
}

// URL returns the settings as a postgres:// connection URL. The user and the
// password are percent-encoded in it, and lib/pq decodes them, so a single
// quote, a backslash or any other character in either reaches PostgreSQL as
// it is configured.
//
// A host that begins with a slash is the directory of a Unix socket, as it is
// in the server's connection string. A URL's host cannot hold a slash, so that
// directory and the port go in the host and port query parameters, which
// lib/pq reads as the same two settings.
func (d DatabaseConfig) URL() string {
	u := url.URL{
		Scheme: "postgres",
		Path:   "/" + d.Database,
	}
	query := url.Values{"sslmode": {d.SSLMode}}
	if strings.HasPrefix(d.Host, "/") {
		query.Set("host", d.Host)
		query.Set("port", strconv.Itoa(d.Port))
	} else {
		u.Host = net.JoinHostPort(d.Host, strconv.Itoa(d.Port))
	}
	u.RawQuery = query.Encode()
	if d.Password != "" {
		u.User = url.UserPassword(d.User, d.Password)
	} else {
		u.User = url.User(d.User)
	}
	return u.String()
}

// printSecurityWarnings logs warnings for potentially insecure configurations
// These don't block startup but alert operators to review their settings
func (c *Config) printSecurityWarnings() {
	if c.Server.Environment != "production" {
		return
	}

	// Warn about SSL mode for remote databases
	isLocalDB := strings.Contains(c.Database.Host, "localhost") ||
		strings.Contains(c.Database.Host, "127.0.0.1") ||
		c.Database.Host == "postgres" // Docker service name

	if !isLocalDB && c.Database.SSLMode == "disable" {
		fmt.Print(`
⚠️  SECURITY WARNING: Database SSL is disabled for remote connection
    POSTGRES_SSL_MODE=disable with remote host may expose data in transit.
    Consider setting POSTGRES_SSL_MODE=require for production.
    (This is a warning, not an error - some setups use VPC/network encryption)

`)
	}
}

// Validate validates the configuration.
//
// SECURITY: known dev-secret values are rejected in every environment, not only
// production. A laptop running ENVIRONMENT=development with a leaked dev secret
// is still a vulnerability the moment that laptop gets pointed at shared
// infrastructure; failing fast everywhere prevents the misconfiguration from
// ever taking effect.
func (c *Config) Validate() error {
	if c.JWT.Secret == "" {
		return fmt.Errorf("JWT_SECRET is required")
	}

	if len(c.JWT.Secret) < 32 {
		return fmt.Errorf("JWT_SECRET must be at least 32 characters")
	}

	if isKnownDevSecret(c.JWT.Secret) {
		return insecureSecretError("JWT_SECRET", "openssl rand -hex 32")
	}

	if isKnownDevSecret(getenv("KEYVAULT_MASTER_KEY")) {
		return insecureSecretError("KEYVAULT_MASTER_KEY", "openssl rand -base64 32")
	}

	// Production-only: weak POSTGRES_PASSWORD against a remote host.
	if c.Server.Environment == "production" {
		if c.Database.Password == "postgres" || c.Database.Password == "" {
			if !strings.Contains(c.Database.Host, "localhost") && !strings.Contains(c.Database.Host, "127.0.0.1") {
				return fmt.Errorf("POSTGRES_PASSWORD is weak or empty for a remote host; generate one with `openssl rand -base64 24`")
			}
		}
	}

	// OAuth providers are now optional since we support email/password authentication
	// Validation removed - OAuth configuration is checked at runtime when needed

	return nil
}

// insecureSecretError returns the single error format used when a known
// development secret leaks into a real config. The format is plain text so it
// reads cleanly in container logs and CI output. The "every environment"
// clause is intentional — operators conditioned by other tools may try
// toggling ENVIRONMENT=development to bypass; this check now runs in every
// environment, so that workaround no longer exists.
func insecureSecretError(name, generator string) error {
	return fmt.Errorf(
		"SECURITY ERROR: %s is set to a known development default; "+
			"this is rejected in every environment (development, staging, production). "+
			"Replace it with a freshly generated value: %s. "+
			"See scripts/gen-dev-secrets.sh for the local-dev helper.",
		name, generator,
	)
}

// containerMarkerFiles are files a container runtime writes into the root of
// a container's file system: /.dockerenv (Docker) and /run/.containerenv
// (Podman).
var containerMarkerFiles = []string{"/.dockerenv", "/run/.containerenv"}

// RunningInContainer reports whether KUBERNETES_SERVICE_HOST (set by
// Kubernetes in a pod's containers) is non-empty or one of
// containerMarkerFiles exists.
func RunningInContainer() bool {
	if getenv("KUBERNETES_SERVICE_HOST") != "" {
		return true
	}
	for _, path := range containerMarkerFiles {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// ListenHost returns the address the API listener binds: HOST when it is set
// and not empty. Otherwise it returns 0.0.0.0 when inContainer reports true,
// so a published container port reaches the listener, and 127.0.0.1 when it
// reports false, so a run on a workstation accepts no connection from its
// network.
func ListenHost(inContainer func() bool) string {
	if host := getenv("HOST"); host != "" {
		return host
	}
	if inContainer() {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

// lookupEnv is the one place this package reads the environment; every
// helper below reads through it.
var lookupEnv = os.LookupEnv

// getenv returns the value of key, "" when it is unset.
func getenv(key string) string {
	value, _ := lookupEnv(key)
	return value
}

// getEnv returns the value of key, or defaultValue when it is unset or empty.
func getEnv(key, defaultValue string) string {
	value := getenv(key)
	if value == "" {
		return defaultValue
	}
	return value
}

// splitList splits a comma separated list, trims each entry and drops the
// empty ones.
func splitList(list string) []string {
	out := make([]string, 0)
	for _, part := range strings.Split(list, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// getEnvFlag reports whether key is set to word, exactly.
func getEnvFlag(key, word string) bool {
	return getenv(key) == word
}

// isSetAndEmpty reports whether key is in the environment with an empty value,
// which getEnv cannot tell apart from an unset key.
func isSetAndEmpty(key string) bool {
	value, set := lookupEnv(key)
	return set && value == ""
}

func getEnvAsInt(key string, defaultValue int) int {
	valueStr := getenv(key)
	if valueStr == "" {
		return defaultValue
	}
	value, err := strconv.Atoi(valueStr)
	if err != nil {
		return defaultValue
	}
	return value
}

func getEnvAsDuration(key string, defaultValue time.Duration) time.Duration {
	valueStr := getenv(key)
	if valueStr == "" {
		return defaultValue
	}
	value, err := time.ParseDuration(valueStr)
	if err != nil {
		return defaultValue
	}
	return value
}

// getEnvRequired gets environment variable and panics if not set
func getEnvRequired(key string) string {
	value := getenv(key)
	if value == "" {
		panic(fmt.Sprintf("Required environment variable %s is not set", key))
	}
	return value
}

// The configuration sections of extensions. An extension reads settings of
// its own through a SectionReader, which reads through lookupEnv as Load
// does, so the server and every section see one environment and one rule for
// empty and unset values.

// serverVariableWords are the first words of the variables the server
// process reads: the text of a name before its first underscore, or the
// whole name where it has none. No section may take a prefix that begins
// with one of them, so no section's reader can read a variable of the
// server, a name the server builds at run time included
// (KEYVAULT_MASTER_KEY_1 to _255, OTEL_EXPORTER_OTLP_TRACES_ENDPOINT).
// TestEveryServerVariableBeginsWithAReservedWord reads the server's source
// and fails for a name whose first word is not here.
var serverVariableWords = map[string]bool{
	"A2A": true, "ADMIN": true, "AIM": true, "ALLOWED": true, "APP": true,
	"ATC": true, "AUTH": true, "AWS": true, "AZURE": true, "CONTAINER": true,
	"CORS": true, "CREDENTIAL": true, "CYBERARK": true, "DATABASE": true,
	"DEFAULT": true, "DRIFT": true, "EMAIL": true, "ENVIRONMENT": true,
	"FGA": true, "FRONTEND": true, "GCP": true, "GOOGLE": true, "HOST": true,
	"JWT": true, "KEYVAULT": true, "KUBERNETES": true, "LOG": true,
	"MCP": true, "METRICS": true, "MICROSOFT": true, "OKTA": true, "OP": true,
	"OTEL": true, "PAM": true, "POSTGRES": true, "RATE": true, "REDIS": true,
	"REGISTRY": true, "SDK": true, "SIEM": true, "SMTP": true, "SUPPORT": true,
	"TRUST": true, "TRUSTED": true, "VAULT": true, "WORKLOAD": true,

	// Words of variables that code the server is built with reads itself.
	// No test reads that code, so these are kept by hand: they are the names
	// the packages of the server's build pass to the environment, at the
	// versions go.mod pins, and a change of go.mod may add one.
	// TestNoSectionReadsAVariableOfLinkedCode names the variables.
	//
	// Go's standard library: the proxy and certificate variables (HTTP_PROXY,
	// HTTPS_PROXY, NO_PROXY, REQUEST_METHOD, SSL_CERT_FILE, SSL_CERT_DIR),
	// the resolver's (RES_OPTIONS, ASR_CONFIG), the user folders
	// (XDG_CONFIG_HOME, XDG_CACHE_HOME) and DEBUG_HTTP2_GOROUTINES.
	"ASR": true, "DEBUG": true, "HTTP": true, "HTTPS": true, "NO": true,
	"REQUEST": true, "RES": true, "SSL": true, "XDG": true,

	// The Azure sign-in of the Key Vault backend, azidentity's default
	// credential. Beside AZURE_ and DEFAULT_IDENTITY_CLIENT_ID, above, its
	// managed-identity sign-in reads IDENTITY_ENDPOINT, IDENTITY_HEADER,
	// IDENTITY_SERVER_THUMBPRINT, IMDS_ENDPOINT, MSI_ENDPOINT and MSI_SECRET;
	// the library beneath it reads MSAL_FORCE_REGION and REGION_NAME, and its
	// pipelines credential SYSTEM_OIDCREQUESTURI.
	"IDENTITY": true, "IMDS": true, "MSAL": true, "MSI": true, "REGION": true,
	"SYSTEM": true,

	// The other clients in go.mod. The secrets backends and telemetry read
	// under AWS_, GOOGLE_, VAULT_ and OTEL_, above; the Google clients read
	// GCE_, S2A_ and EXPERIMENTAL_GOOGLE_API_USE_S2A too, gRPC reads GRPC_,
	// the tracing client JAEGER_, the database driver PGCONNECT_TIMEOUT, the
	// web framework FIBER_PREFORK_CHILD and the wire format
	// GOLANG_PROTOBUF_REGISTRATION_CONFLICT.
	"EXPERIMENTAL": true, "FIBER": true, "GCE": true, "GOLANG": true,
	"GRPC": true, "JAEGER": true, "PGCONNECT": true, "S2A": true,
}

// firstWord returns the text of name before its first underscore, and name
// itself where it has none.
func firstWord(name string) string {
	word, _, _ := strings.Cut(name, "_")
	return word
}

// isVariableName reports whether name is upper-case letters, digits and
// single underscores between them, beginning with a letter.
func isVariableName(name string) bool {
	if name == "" || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '_' && i+1 < len(name) && name[i+1] != '_':
		default:
			return false
		}
	}
	return true
}

// SectionKeyError is one variable of a section that cannot be used: the
// variable's whole name and the reason.
type SectionKeyError struct {
	Key    string
	Reason string
}

func (e *SectionKeyError) Error() string {
	return e.Key + ": " + e.Reason
}

// SectionReader reads the variables under one prefix for one configuration
// section of an extension, with Load's rule: an empty value is read as
// unset and gives the fallback, and a value is used as written.
//
// It differs from Load in one thing. A number or a duration that does not
// parse gives the fallback and is kept as the reader's error, as is a name
// that is not under the prefix; the caller reads Err after the section has
// loaded and ends startup on it. After Close every read gives its fallback.
type SectionReader struct {
	prefix string

	mu     sync.Mutex
	err    *SectionKeyError
	closed bool
}

// NewSectionReader returns a reader bound to prefix. It refuses a prefix
// that is not upper-case words each followed by one underscore ("SAMPLE_",
// "SAMPLE_STORE_"), and a prefix whose first word is the first word of a
// variable the server reads (serverVariableWords).
func NewSectionReader(prefix string) (*SectionReader, error) {
	if !strings.HasSuffix(prefix, "_") || !isVariableName(strings.TrimSuffix(prefix, "_")) {
		return nil, fmt.Errorf("the prefix must be upper-case letters and digits in words that each end in one underscore, beginning with a letter")
	}
	if word := firstWord(prefix); serverVariableWords[word] {
		return nil, fmt.Errorf("the server reads variables of its own that begin with %q", word)
	}
	return &SectionReader{prefix: prefix}, nil
}

// Prefix returns the prefix the reader is bound to.
func (r *SectionReader) Prefix() string {
	return r.prefix
}

// value returns the value of name and whether it may be used: name is under
// the prefix and the reader is not closed. A name that is not under the
// prefix is never looked up and is kept as the reader's error.
func (r *SectionReader) value(name string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return "", false
	}
	if !strings.HasPrefix(name, r.prefix) || len(name) == len(r.prefix) || !isVariableName(name) {
		r.fail(name, fmt.Sprintf("the section may read only a variable named %s and a word or more", r.prefix))
		return "", false
	}
	return getenv(name), true
}

// fail keeps the reader's first error. The caller holds the lock.
func (r *SectionReader) fail(key, reason string) {
	if r.err == nil {
		r.err = &SectionKeyError{Key: key, Reason: reason}
	}
}

// String returns the value of name, or fallback when it is unset or empty.
func (r *SectionReader) String(name, fallback string) string {
	value, ok := r.value(name)
	if !ok || value == "" {
		return fallback
	}
	return value
}

// Int returns the value of name as a whole number, or fallback when it is
// unset or empty. A value that is not a whole number gives fallback and is
// kept as the reader's error.
func (r *SectionReader) Int(name string, fallback int) int {
	value, ok := r.value(name)
	if !ok || value == "" {
		return fallback
	}
	number, err := strconv.Atoi(value)
	if err != nil {
		r.mu.Lock()
		r.fail(name, "the value is not a whole number")
		r.mu.Unlock()
		return fallback
	}
	return number
}

// Duration returns the value of name as a duration such as 30s or 5m, or
// fallback when it is unset or empty. A value that is not a duration gives
// fallback and is kept as the reader's error.
func (r *SectionReader) Duration(name string, fallback time.Duration) time.Duration {
	value, ok := r.value(name)
	if !ok || value == "" {
		return fallback
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		r.mu.Lock()
		r.fail(name, "the value is not a duration such as 30s or 5m")
		r.mu.Unlock()
		return fallback
	}
	return duration
}

// Err returns the first read the reader refused, nil when it refused none.
func (r *SectionReader) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		return nil
	}
	return r.err
}

// Close ends the reader: every later read gives its fallback and looks
// nothing up.
func (r *SectionReader) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
}
