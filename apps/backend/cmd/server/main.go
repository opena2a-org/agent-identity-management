package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/joho/godotenv"

	// "github.com/lib/pq"
	"github.com/redis/go-redis/v9"

	"github.com/jmoiron/sqlx"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/config"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	domainsecrets "github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain/secrets"
	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atx"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/auth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/cache"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/database"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/email"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/metrics"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/oauth"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/registry"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	infrasecrets "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/secrets"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/utils"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/handlers"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/interfaces/http/middleware"
	recordstore "github.com/opena2a-org/agent-identity-management/apps/backend/internal/record/store"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record/trace"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

// @title Agent Identity Management API
// @version 1.0
// @description production-ready identity verification and security platform for AI agents and MCP servers
// @contact.name OpenA2A Team
// @contact.url https://opena2a.org
// @contact.email info@opena2a.org
// @license.name Apache-2.0
// @license.url https://www.apache.org/licenses/LICENSE-2.0
// @host localhost:8080
// @BasePath /api/v1
func main() {
	// Track start time for uptime calculation
	startTime := time.Now()

	// Load environment variables from project root
	// Backend runs from apps/backend, so go up 2 directories to find root .env
	if err := godotenv.Load("../../.env"); err != nil {
		log.Println("No .env file found in project root, using environment variables")
	}

	// `aim-server migrate` applies the migrations and exits; see migrate_command.go.
	if len(os.Args) > 1 && os.Args[1] == migrateCommandName {
		os.Exit(runMigrateCommand())
	}

	// `aim-server check-agent-keys` lists the agents whose stored private key does
	// not open and exits; see check_agent_keys_command.go.
	if len(os.Args) > 1 && os.Args[1] == checkAgentKeysCommandName {
		os.Exit(runCheckAgentKeysCommand())
	}

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		log.Fatal("Failed to load config:", err)
	}

	// The extensions of this build; the list is empty in this repository. A
	// list that breaks a rule ends startup, and so does a configuration
	// section of an extension that takes a prefix it may not have or holds a
	// value it refuses: one line names the extension, the section and the
	// variable, and nothing has started. With no extension nothing is read.
	if err := checkExtensions(extensions); err != nil {
		log.Fatal("Extensions: ", err)
	}
	if err := loadExtensionSections(extensions); err != nil {
		log.Fatal("Extensions: ", err)
	}

	// Initialize OpenTelemetry (traces + metrics + logs to OTLP collector).
	// Defaults to localhost:4317 in plaintext (the demo stack at
	// apps/backend/deployments/otel-demo). Override with
	// OTEL_EXPORTER_OTLP_ENDPOINT: https:// is TLS, http:// is plaintext, and
	// host:port follows OTEL_EXPORTER_OTLP_INSECURE and without it is TLS
	// unless the host is loopback; set it to the empty string to turn
	// telemetry off. Failure is non-fatal: the server boots without
	// telemetry if the collector is unreachable or a certificate file named
	// in the environment cannot be read.
	otelShutdown, otelErr := telemetry.Init(context.Background(), telemetryConfig())
	switch {
	case errors.Is(otelErr, telemetry.ErrDisabled):
		log.Println("OpenTelemetry disabled (OTEL_EXPORTER_OTLP_ENDPOINT is set and empty)")
	case otelErr != nil:
		log.Printf("OpenTelemetry init failed: %v (continuing without telemetry)", otelErr)
	default:
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := otelShutdown(shutdownCtx); err != nil {
				log.Printf("OpenTelemetry shutdown error: %v", err)
			}
		}()
		log.Println("OpenTelemetry initialized (OTLP gRPC)")
		if cfg.Telemetry.ToolCallDecisionEvents {
			telemetry.SetToolCallDecisionEvents(true)
			log.Println("OpenTelemetry: tool call decision events on (AIM_TOOL_CALL_DECISION_EVENTS)")
		}
	}

	// Initialize database: the request pool serves requests and the
	// background jobs. With POSTGRES_POOL_ROLE set, every connection it opens
	// runs as that role; with POSTGRES_SCOPE_CENSUS=on, it counts the
	// statements that run outside a declared row security scope.
	var census *database.Census
	if cfg.Database.ScopeCensus {
		census = database.NewCensus()
	}
	db, err := initRequestPool(cfg, census)
	if err != nil {
		log.Fatal("Failed to connect to database:", err)
	}
	defer db.Close()
	stopCensus := func() {}
	if census != nil {
		stopCensus = census.Start(database.CensusInterval, log.Printf)
	}

	// The schema migrations and the one-time startup data migrations run on
	// the migration handle, as the login itself and never as
	// POSTGRES_POOL_ROLE. It is closed before the server listens.
	migrationDB, err := initMigrationHandle(cfg)
	if err != nil {
		log.Fatal("Failed to connect to database:", err)
	}

	// ⚡ Run database migrations automatically on startup
	// This ensures production deployments have correct schema without manual intervention
	if err := runMigrations(migrationDB); err != nil {
		log.Fatal("Database migrations failed:", err)
	}
	log.Println("Database migrations completed successfully")

	// The audit record path's start state: pre-chain while no chain has
	// started and a foreign key removes audit rows by cascade. Migration 154
	// leaves no such foreign key, so on the shipped schema the state is
	// chained. It is read once, written as one console line and served as
	// gauges on /metrics.
	reportRecordPathStart(db)

	// Report how AIM_PLATFORM_ADMINS was read; a mistyped entry is visible, not silent.
	application.ReportPlatformAdminAllowlist()

	// Once per database: mark the accounts that were platform administrators
	// before users.operator_created existed (see markListedSeedOrganizationAdmins).
	if err := markListedSeedOrganizationAdmins(migrationDB, application.PlatformAdminAddresses()); err != nil {
		log.Printf("Platform administrator accounts not marked: %v", err)
	}

	// Seed the first administrator from ADMIN_PASSWORD; an existing account is never changed.
	if err := seedAdmin(migrationDB, cfg.Admin); err != nil {
		log.Printf("Failed to seed administrator from ADMIN_PASSWORD: %v", err)
	}

	// Write the workload enrolment rule the WORKLOAD_ENROLL_RULE_* variables describe.
	seedWorkloadEnrollmentRule(migrationDB, cfg.WorkloadEnroll)

	// Initialize Redis (optional). It backs the cache, and token revocation
	// and refresh token rotation need it too: without it logout revokes
	// nothing, refresh tokens are not rotated, and tokens end at their own
	// expiry.
	redisClient, err := initRedis(cfg)
	switch {
	case err != nil:
		log.Printf("Redis connection failed: %v", err)
		log.Println("AIM will continue without caching (Redis is optional)")
		redisClient = nil // Continue without Redis
	case redisClient == nil:
		log.Println("Redis disabled (REDIS_HOST is set and empty): AIM will continue without caching")
	default:
		defer redisClient.Close()
	}

	// Initialize repositories
	repos, oauthRepo := initRepositories(db)

	// Wire up alert repository to MCPCapability repository for drift alerts
	repos.MCPCapability.SetAlertRepository(repos.Alert)

	// Forward every audit log entry to the SIEM the SIEM_* variables configure.
	siemForwarder, err := startSIEMForwarding(repos.AuditLog, cfg.SIEM.Value)
	if err != nil {
		log.Fatal("SIEM forwarding: ", err)
	}

	// Initialize cache (optional - skipped when there is no Redis connection)
	cacheService := initCache(cfg, redisClient)

	// Initialize infrastructure services
	jwtService := auth.NewJWTService()
	log.Printf("Session maximum age: %s (JWT_SESSION_MAX_AGE)", jwtService.SessionMaxAge())

	// Wire server-side token revocation (logout / denylist) to Redis when
	// available. Fails CLOSED on a store outage by default; set
	// AUTH_REVOCATION_FAIL_OPEN=true to prefer availability over strict
	// revocation. Without Redis, revocation is disabled (tokens still expire).
	failOpen := cfg.Auth.RevocationFailOpen
	if cacheService != nil {
		jwtService.SetRevoker(auth.NewTokenRevoker(cacheService, failOpen))
	}
	log.Println(tokenRevocationStartupLine(cfg, redisClient, cacheService, failOpen))

	// The auth middleware reads the user's row behind each access token it
	// accepts: a password change ends every session signed in before it, and
	// while an account must change its password the middleware admits its
	// session only to GET /api/v1/auth/me and POST /api/v1/auth/change-password.
	// The record is the database row, so this holds with or without Redis.
	jwtService.SetSessionStateReader(repos.User)

	// Initialize email service
	emailService, err := initEmailService(cfg.Email)
	if err != nil {
		log.Printf("Email service initialization failed: %v", err)
		log.Println("AIM will continue without email notifications")
		emailService = nil // Continue without email
	}

	// Initialize application services
	services, keyVault := initServices(cfg, db, repos, cacheService, oauthRepo, jwtService, emailService)

	// Read the verification path from POSTGRES_REPLICA_URL's replica, when set.
	if replica := wireReadReplica(cfg.Database, db, census, services.Agent, repos); replica != nil {
		defer replica.Close()
	}

	// Convert stored v1 agent private keys to the storage-bound format once,
	// before the server accepts requests: the request path refuses v1.
	if _, err := application.MigrateAgentPrivateKeysToV2(context.Background(), migrationDB, keyVault); err != nil {
		log.Printf("Agent private key migration did not finish: %v", err)
	}

	// Move stored agent private keys under an older storage key id in the key
	// ring to the current one. With one key in the ring it reads nothing.
	if _, err := application.RewrapAgentPrivateKeys(context.Background(), migrationDB, keyVault); err != nil {
		log.Printf("Agent private key sweep did not finish: %v", err)
	}

	// Every startup migration has run: close the migration handle before the
	// server listens.
	if err := migrationDB.Close(); err != nil {
		log.Printf("Closing the migration handle: %v", err)
	}

	// Initialize handlers
	h := initHandlers(services, repos, jwtService, keyVault, cfg, db)

	// Forward failed sign-ins and FGA denials, which write no audit log
	// entry, to the same SIEM.
	if siemForwarder != nil {
		observeSecurityDecisions(siemForwarder, services, h)
	}

	// Create Fiber app
	app := fiber.New(fiber.Config{
		AppName:           "Agent Identity Management",
		ServerHeader:      "AIM/1.0",
		ErrorHandler:      customErrorHandler,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		ReadBufferSize:    16384, // 16KB header buffer (default is 4096) for OAuth callback URLs
		DisableKeepalive:  false,
		StreamRequestBody: false,
	})

	// Prometheus metrics: a dedicated listener (METRICS_LISTEN_ADDR, loopback by
	// default) serves /metrics; this listener serves it only behind
	// METRICS_AUTH_TOKEN. See metrics_wiring.go.
	// CRITICAL: Must be wired BEFORE Prometheus middleware to avoid circular recording
	apiAddr := apiListenAddr(cfg.Server)
	metricsSrv, err := wireMetrics(app, apiAddr, cfg.Server.MetricsListenAddr, cfg.Server.MetricsAuthToken)
	if err != nil {
		log.Fatal(err)
	}

	// Global middleware
	app.Use(middleware.RecoveryMiddleware())
	app.Use(trace.Middleware())                     // Mints each request's audit record trace; reads only traceparent's trace-id
	app.Use(middleware.HTTPServerSpans())           // An OpenTelemetry SERVER span per request; extracts no traceparent
	app.Use(middleware.SecurityHeadersMiddleware()) // SECURITY: Add HTTP security headers (HSTS, CSP, etc.)
	app.Use(middleware.LoggerMiddleware())
	app.Use(metrics.PrometheusMiddleware())   // Prometheus metrics collection
	app.Use(middleware.AnalyticsTracking(db)) // Real-time API call tracking
	// app.Use(middleware.RequestLoggerMiddleware())

	// CORS with allowed origins from ALLOWED_ORIGINS (comma-separated);
	// http://localhost:3000, the dashboard in development, when it is unset.
	// SECURITY: CORS origins are validated by CORSMiddleware to reject wildcards
	app.Use(middleware.CORSMiddleware(cfg.Server.AllowedOrigins))

	// Health check (no auth required)
	app.Get("/health", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"status":  "healthy",
			"service": "agent-identity-management",
			"time":    time.Now().UTC(),
		})
	})

	// Hold the signed revocation list of the authority whose discovery
	// document is served at REGISTRY_URL, refreshed in the background.
	// Nothing is read when REGISTRY_URL is unset, and no request fetches the
	// list or decides on it; the readiness probe reports its state.
	revocationList, err := startRevocationList(cfg.Registry, nil)
	if err != nil {
		log.Fatal("Revocation list: ", err)
	}
	defer revocationList.Stop()

	// POST /api/v1/credentials/verify checks a credential another party
	// issued, under the issuers CREDENTIAL_TRUST_ANCHORS names. It reads
	// revocation from the list held above and from nowhere else: with no
	// list held, a credential is answered REVOCATION_UNKNOWN.
	credentialAnchors, credentialAnchorsLine, err := credentialTrustAnchors(cfg.Registry)
	if err != nil {
		log.Fatal("Credential check: ", err)
	}
	log.Print(credentialAnchorsLine)
	h.CredentialVerify = handlers.NewCredentialVerifyHandler(credentialAnchors, heldRevocationList(revocationList), services.Audit)

	// Readiness probe (no auth required). Body contract:
	// apps/backend/contracts/health-ready.schema.json. Its revision is the
	// Container Apps revision the server runs in.
	servingRevision = cfg.Server.Revision

	// The readiness checks of the extensions; the list was checked after the
	// configuration loaded. A readiness check that breaks a rule ends
	// startup, and the line names the extension. With no extension the route
	// is the one before.
	extensionChecks, err := readinessChecks(extensions)
	if err != nil {
		log.Fatal("Extensions: ", err)
	}
	app.Get("/health/ready", healthReadyExtensionChecks(extensionChecks).newHealthReadyHandler(db.PingContext, redisReadyCheck(cfg.Redis.Configured, redisClient),
		revocationReadyCheck(revocationList), issuerRevocationListReadyCheck(services.IssuerRevocationList)))

	// The facades of the extensions, one for each, built once: every point
	// that hands an extension its facade is handed this slice. With no
	// extension none is built and no statement runs.
	extensionFacades := extensionCores(extensions, db, repos.Agent, nil)

	// The events point: a function of an extension subscribed to a webhook
	// kind is called after the write that raised the event. A subscription
	// that breaks a rule ends startup, and the line names the extension.
	// With no extension the webhook service has no listener.
	stopExtensionEvents, err := startExtensionEvents(extensions, extensionFacades, services.Webhook)
	if err != nil {
		log.Fatal("Extensions: ", err)
	}

	// System status endpoint (no auth required). Its version is the stamped
	// build version, reported as GET /health/ready reports it.
	var statusRedisPing func(context.Context) error
	if redisClient != nil {
		statusRedisPing = func(ctx context.Context) error { return redisClient.Ping(ctx).Err() }
	}
	app.Get("/api/v1/status", newStatusHandler(db.Ping, statusRedisPing, emailService != nil, cfg.Server.Environment, startTime))

	// A2A Discovery endpoint at root (no auth required)
	// Standard A2A protocol requires /.well-known/agent.json at the root
	app.Get("/.well-known/agent.json", h.A2A.GetPublicAgentCard)

	// Signing keys endpoint (no auth required)
	// JWK Set of the card-attestation and ATC-issuer public keys, served from memory
	app.Get("/.well-known/jwks.json", h.JWKS.GetJWKS)

	// Issuer discovery document and signed revocation list (no auth required)
	// The document names the list's address and the ATC-issuer public keys. The
	// list is answered from the one held, which startIssuerRevocationList keeps.
	// Both carry the general rate limit by address, as GET /api/v1/revocations does.
	app.Get("/.well-known/atp", middleware.RateLimitMiddleware(), h.Issuer.GetDiscovery)
	app.Get("/.well-known/atp/revocations", middleware.RateLimitMiddleware(), h.Issuer.GetRevocationList)

	// AIP Discovery endpoint (no auth required)
	// Returns provider capabilities, supported agent types, and endpoint directory
	app.Get("/.well-known/aip", h.AIP.WellKnownAIP)

	// DID Resolution endpoint (no auth required)
	// Resolves did:aip:aim_<uuid> to a W3C DID Document
	// NOTE: DID resolution (/api/v1/did/*) is registered inside mountAPIRoutes() on the
	// v1 group with the shared rate limiter; see the v1.Get("/did/*", ...) line there.

	// NOTE: Revocation list route moved into setupRoutes() to avoid Fiber v3 beta
	// route shadowing when the /api/v1 group is registered with middleware.

	// Every /api/v1 route: the SDK API table on the bare app, then the v1 group.
	mountAPIRoutes(app, h, services, jwtService, repos.SDKToken, db)

	// Start server
	for _, line := range startupSummary(cfg, redisClient) {
		log.Print(line)
	}
	// AIM_PUBLIC_ORIGIN, the audience a signed agent request must name.
	log.Print(agentRequestAudienceStartupLine(cfg.Server))

	// Start background job for automatic JIT access expiration
	// This ensures expired verifications are marked as such even if not queried
	stopExpirationJob := startExpirationCleanupJob(db)
	defer close(stopExpirationJob)

	// Start the capability drift monitor. Each run reads the capability drift
	// of every organization with a registered MCP server, which records an
	// alert for each drift that has no unacknowledged one, and sends
	// security.capability_drift for each drift it has not sent before.
	// DRIFT_MONITOR_INTERVAL sets how often it runs (drift_monitor_interval.go).
	driftInterval, driftIntervalWarning := driftMonitorInterval(cfg.Jobs.Value)
	logIntervalWarning(driftIntervalWarning)
	stopDriftMonitor := startCapabilityDriftMonitor(&capabilityDriftMonitor{
		listOrganizations: driftMonitorOrganizations(db),
		drift:             repos.MCPCapability,
		webhooks:          services.Webhook,
		dispatched:        map[string]bool{},
	}, driftInterval)
	defer stopDriftMonitor()

	// Start the job that re-evaluates agent trust scores, so a score moves
	// without waiting for a recalculation someone asks for.
	// TRUST_REEVALUATION_INTERVAL sets how often it runs (trust_reevaluation.go).
	trustInterval, trustIntervalWarning := trustReevaluationInterval(cfg.Jobs.Value)
	logIntervalWarning(trustIntervalWarning)
	stopTrustReevaluation := startTrustReevaluationJob(&trustReevaluation{
		listAgentIDs: reevaluableAgentIDs(db),
		agents:       repos.Agent,
		scores:       repos.TrustScore,
		calculator:   services.Trust,
		webhooks:     services.Agent,
	}, trustInterval)
	defer stopTrustReevaluation()

	// Replace the MCP trust scores migration 104 only rescaled with calculated
	// ones, once per database. Runs in the background so startup does not wait
	// on it.
	startMCPTrustRescore(repository.NewSystemConfigRepository(db), repos.MCPServer, services.MCPTrust)

	// Start background job that deletes A2A request nonces once they can no
	// longer be replayed, so they do not wait for the admin maintenance route
	stopNonceCleanup := startNonceCleanupJob(services.A2A, application.NonceCleanupInterval)
	defer stopNonceCleanup()

	// Start the job that deletes the nonces of signed action-request
	// statements. Its first run completes before the server listens: until a
	// purge has completed, every statement is refused with no write.
	stopActionRequestNoncePurge := startActionRequestNoncePurgeJob(services.ActionRequestNonces, domain.ActionRequestNoncePurgeInterval)
	defer stopActionRequestNoncePurge()

	// Start the job that deletes the accounts whose users asked for their
	// deletion, once domain.AccountDeletionDelay has passed since the request.
	// Its first run starts with the server, in the background.
	stopAccountDeletionPurge := startAccountDeletionPurgeJob(services.AccountDeletion, domain.AccountDeletionPurgeInterval)
	defer stopAccountDeletionPurge()

	// Withdraw the verification of MCP servers that multi-agent consensus
	// verified and whose attestations no longer agree. Runs in the background
	// so startup does not wait on it.
	startConsensusVerificationRecheck(services.MCPAttestation)

	// Send the stored requests asking the Registry to revoke a revoked agent's
	// credentials, those a stopped server left waiting included, and each new
	// one as it is stored. Stopping ends the requests in flight; they stay
	// stored for the next server.
	if services.RegistryATCRevocations != nil {
		stopRegistryATCRevocations := services.RegistryATCRevocations.Start()
		defer stopRegistryATCRevocations()
	}

	// Build and sign the issuer's revocation list, and keep it current in the
	// background. No request builds or signs it.
	stopIssuerRevocationList := startIssuerRevocationList(services.IssuerRevocationList)
	defer stopIssuerRevocationList()

	// Start Registry Bridge background job (opt-in via REGISTRY_BRIDGE_ENABLED=true;
	// without it services.RegistryBridge is nil and no job starts)
	stopRegistryBridge := startRegistryBridgeJob(services.RegistryBridge)
	defer stopRegistryBridge()

	// Start the jobs of the extensions, after the server's own. A job that
	// breaks a rule ends startup, and the line names the extension and the
	// job. The stop ends the tick in hand and waits for it up to a bound, so
	// no tick holds the shutdown. With no extension no goroutine is started.
	stopExtensionJobs, err := startExtensionJobs(extensions, extensionFacades)
	if err != nil {
		log.Fatal("Extensions: ", err)
	}
	defer stopExtensionJobs()

	// Graceful shutdown
	go func() {
		if err := app.Listen(apiAddr, apiListenConfig(cfg.Server.Host)); err != nil {
			log.Fatal(err)
		}
	}()

	// Wait for interrupt signal
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	<-quit

	log.Println("Shutting down server...")

	// Stop the listener and drain the FGA worker pool, each within its own
	// bound. Errors are logged, never fatal, so the deferred cleanup runs.
	var fga asyncDrainer
	if services.FGA != nil {
		fga = services.FGA
	}
	shutdownGracefully(app, apiShutdownTimeout, fga, fgaDrainTimeout)
	// The API listener has stopped. End the handlers of the extensions'
	// events: the one in hand is waited for up to a bound, and an event raised
	// after this reaches no extension.
	stopExtensionEvents()
	// The API listener has stopped. End the webhook deliveries waiting for a
	// retry, so their records say abandoned and not retrying; an event raised
	// after this is recorded as abandoned and not sent.
	if !services.Webhook.Stop(webhookDrainTimeout) {
		log.Printf("Webhook deliveries still in flight after %s", webhookDrainTimeout)
	}
	// End the alert channel deliveries: a wait before a retry ends, an attempt
	// in flight ends within its 10-second timeout, and queued alerts are not sent.
	services.AlertChannel.Stop()
	// Write the verification audit entries still queued, before the SIEM
	// flush below, which delivers what they write.
	if !services.Audit.CloseBatcher(auditBatcherDrainTimeout) {
		log.Printf("Audit entries still queued after %s", auditBatcherDrainTimeout)
	}
	// Deliver the audit log entries still queued for the SIEM.
	if siemForwarder != nil {
		flushSIEMForwarding(siemForwarder)
	}
	// Write the failed-insert counts of the unfinished period before the process exits.
	middleware.FlushAPICallInsertFailures()

	// No request is in flight any more. Write the refused-request line for the
	// period that was still open, which would otherwise end with the process.
	metrics.FlushS1RefusalLine()

	// Print the row security census a last time, now that no request is in
	// flight. Without POSTGRES_SCOPE_CENSUS=on this does nothing.
	stopCensus()

	if err := metricsSrv.Stop(); err != nil {
		log.Printf("Metrics listener did not drain within %s: %v", metricsShutdownTimeout, err)
	}

	log.Println("Server exited")
}

// connStringEscaper escapes what ends or alters a quoted connection string
// value. Inside the quotes the driver, like libpq, reads a backslash as an
// escape for the character after it and ends the value at the first single
// quote with no backslash in front. A doubled single quote, the SQL form, is
// not an escape here: the first of the two ends the value.
var connStringEscaper = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

// connStringValue writes one setting as a quoted connection string value.
func connStringValue(v string) string {
	return "'" + connStringEscaper.Replace(v) + "'"
}

// databaseConnString builds the key=value connection string, which needs no
// URL encoding. Every string setting is quoted, so a space, a single quote or
// a backslash in one reaches PostgreSQL as it is configured.
//
// An empty password is left out of the string, as config.DatabaseConfig.URL
// leaves it out of the URL aim-bootstrap opens. The driver then takes the
// password from PGPASSWORD, else from the password file PGPASSFILE names or,
// when PGPASSFILE is unset or empty, from .pgpass in the home directory, and
// sends an empty one when none of these gives it. The driver skips a password
// file the group or others can read or write, or its owner or others can
// execute, so it reads a file that only its owner may read or write and nobody
// may execute (chmod 0600, for example). A password setting with an empty value
// turns all of those off.
func databaseConnString(database config.DatabaseConfig) string {
	password := ""
	if database.Password != "" {
		password = fmt.Sprintf(" password=%s", connStringValue(database.Password))
	}
	return fmt.Sprintf("host=%s port=%d user=%s%s dbname=%s sslmode=%s",
		connStringValue(database.Host),
		database.Port,
		connStringValue(database.User),
		password,
		connStringValue(database.Database),
		connStringValue(database.SSLMode),
	)
}

// initDatabase opens and pings the request pool without a census.
func initDatabase(cfg *config.Config) (*sql.DB, error) {
	return initRequestPool(cfg, nil)
}

// initRequestPool opens the request pool, with the pool settings cfg names,
// and pings it. With POSTGRES_POOL_ROLE set, every connection runs SET ROLE
// to it first, and a refused SET ROLE fails the ping. With census non-nil,
// the pool counts its statements into census.
func initRequestPool(cfg *config.Config, census *database.Census) (*sql.DB, error) {
	dsn := databaseConnString(cfg.Database)
	var (
		db  *sql.DB
		err error
	)
	if census != nil {
		db, err = database.OpenCensusPool(dsn, cfg.Database.PoolRole, census)
	} else {
		db, err = database.OpenPool(dsn, cfg.Database.PoolRole)
	}
	if err != nil {
		return nil, err
	}
	setPoolLimits(db, cfg.Database)

	// Test connection
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}

	log.Println("Database connected")
	return db, nil
}

// initMigrationHandle opens and pings the handle the schema migrations and
// the one-time startup data migrations run on. It logs in as the request
// pool does and never sets POSTGRES_POOL_ROLE, so it acts as the login.
func initMigrationHandle(cfg *config.Config) (*sql.DB, error) {
	db, err := database.OpenMigrationHandle(databaseConnString(cfg.Database))
	if err != nil {
		return nil, err
	}
	setPoolLimits(db, cfg.Database)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func setPoolLimits(db *sql.DB, settings config.DatabaseConfig) {
	db.SetMaxOpenConns(settings.MaxConnections)
	db.SetMaxIdleConns(settings.MaxConnections / 2)
	db.SetConnMaxLifetime(settings.ConnMaxLifetime)
}

// initRedis connects to the Redis that cfg names and pings it. It returns a
// nil client and a nil error, without dialing, when REDIS_HOST is set and
// empty.
func initRedis(cfg *config.Config) (*redis.Client, error) {
	if cfg.Redis.Disabled {
		return nil, nil
	}

	opts := &redis.Options{
		Addr:     fmt.Sprintf("%s:%d", cfg.Redis.Host, cfg.Redis.Port),
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
	}

	if cfg.Redis.UseTLS {
		opts.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
		}
	}

	client := redis.NewClient(opts)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		return nil, err
	}

	log.Println("Redis connected")
	return client, nil
}

// startupSummary is the summary the server logs before it listens: the port,
// the database and the Redis lines, then the address the API listener binds.
func startupSummary(cfg *config.Config, redisClient *redis.Client) []string {
	return []string{
		fmt.Sprintf("Agent Identity Management API starting on port %s", cfg.Server.Port),
		fmt.Sprintf("Database: %s@%s:%d", cfg.Database.User, cfg.Database.Host, cfg.Database.Port),
		redisStartupSummary(cfg, redisClient),
		apiListenerStartupLine(apiListenAddr(cfg.Server)),
	}
}

// redisStartupSummary is the Redis line of the startup summary. With no
// connection it gives the same reason as the cache line: Redis turned off by
// an empty REDIS_HOST, or the address that was tried and could not be reached.
func redisStartupSummary(cfg *config.Config, redisClient *redis.Client) string {
	switch {
	case redisClient != nil:
		return fmt.Sprintf("Redis: %s:%d (connected)", cfg.Redis.Host, cfg.Redis.Port)
	case cfg.Redis.Disabled:
		return "Redis: disabled (running without caching)"
	default:
		return fmt.Sprintf("Redis: %s:%d (unavailable, running without caching)", cfg.Redis.Host, cfg.Redis.Port)
	}
}

// tokenRevocationStartupLine says at startup whether refresh tokens are
// rotated and logout can revoke. Without a cache service it gives the reason
// the cache line gives: Redis turned off by an empty REDIS_HOST, Redis that
// could not be reached, or a cache that could not be built on the connection.
func tokenRevocationStartupLine(cfg *config.Config, redisClient *redis.Client, cacheService *cache.RedisCache, failOpen bool) string {
	switch {
	case cacheService != nil:
		return fmt.Sprintf("Token revocation enabled (fail-open=%v)", failOpen)
	case cfg.Redis.Disabled:
		return "Token revocation disabled (no Redis configured): refresh tokens are not rotated and logout cannot revoke"
	case redisClient == nil:
		return "Token revocation disabled (Redis unavailable): refresh tokens are not rotated and logout cannot revoke"
	default:
		return "Token revocation disabled (cache initialization failed): refresh tokens are not rotated and logout cannot revoke"
	}
}

// initCache builds the cache service when startup has a Redis connection.
// With no connection it returns nil and logs why the cache was skipped: Redis
// turned off by an empty REDIS_HOST, or Redis that could not be reached.
func initCache(cfg *config.Config, redisClient *redis.Client) *cache.RedisCache {
	if redisClient == nil {
		if cfg.Redis.Disabled {
			log.Println("Cache service skipped (Redis disabled)")
		} else {
			log.Println("Cache service skipped (Redis unavailable)")
		}
		return nil
	}

	cacheService, err := cache.NewRedisCache(&cache.CacheConfig{
		Host:     cfg.Redis.Host,
		Port:     cfg.Redis.Port,
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
		UseTLS:   cfg.Redis.UseTLS,
	})
	if err != nil {
		log.Printf("Cache initialization failed: %v", err)
		log.Println("AIM will continue without caching")
		return nil
	}
	log.Println("Cache service initialized")
	return cacheService
}

type Repositories struct {
	User               *repository.UserRepository
	Organization       *repository.OrganizationRepository
	Agent              *repository.AgentRepository
	APIKey             *repository.APIKeyRepository
	TrustScore         *repository.TrustScoreRepository
	AuditLog           *repository.AuditLogRepository
	Alert              *repository.AlertRepository
	MCPServer          *repository.MCPServerRepository
	MCPCapability      *repository.MCPServerCapabilityRepository // ✅ For MCP server capabilities
	MCPManifest        *repository.MCPManifestRepository         // ✅ For MCP manifest baseline + drift detection
	MCPAttestation     *repository.MCPAttestationRepository      // ✅ For agent attestation of MCPs
	MCPTrustScore      *repository.MCPTrustScoreRepository       // ✅ Source of truth for 8-factor MCP trust scores
	AgentMCPConnection *repository.AgentMCPConnectionRepository  // ✅ For agent-MCP connections
	Security           *repository.SecurityRepository
	SecurityPolicy     *repository.SecurityPolicyRepository   // ✅ For configurable security policies
	BehaviorBaseline   *repository.BehaviorBaselineRepository // ✅ For intelligent behavioral anomaly detection
	Webhook            *repository.WebhookRepository
	AlertChannel       *repository.AlertChannelRepository // Slack and PagerDuty destinations of an organization's alerts
	VerificationEvent  *repository.VerificationEventRepositorySimple
	Tag                *repository.TagRepository
	SDKToken           domain.SDKTokenRepository
	Capability         domain.CapabilityRepository
	CapabilityRequest  domain.CapabilityRequestRepository // ✅ For capability expansion approval workflow
	AuthFailure        *repository.AuthFailureRepository  // ✅ For failed authentication monitoring
	DataTransfer       *repository.DataTransferRepository // ✅ For data exfiltration detection
	// A2A (Agent-to-Agent) protocol repositories
	A2AAgentCard         *repository.A2AAgentCardRepository
	A2ASkill             *repository.A2ASkillRepository
	A2ATask              *repository.A2ATaskRepository
	A2APeerTrust         *repository.A2APeerTrustRepository
	A2AConsent           *repository.A2AConsentRepository
	A2ATrustScore        *repository.A2ATrustScoreRepository
	A2ARequestNonce      *repository.A2ARequestNonceRepository
	A2APolicy            *repository.A2APolicyRepository
	A2AAttestation       *repository.A2AAgentAttestationRepository
	A2ASecuritySettings  *repository.A2ASecuritySettingsRepository
	A2ASecurityViolation *repository.A2ASecurityViolationRepository
	A2ADelegation        *repository.A2ADelegationRepository
	DeviceCode           *repository.DeviceCodeRepository
	Remediation          *repository.RemediationRepository // For remediation tracking (agentpwn + HMA)
	// Secrets management repositories
	SecretNamespace     *repository.SecretNamespaceRepository
	SecretCredential    *repository.SecretCredentialRepository
	SecretAudit         *repository.SecretAuditRepository
	SecretBackendConfig *repository.SecretBackendConfigRepository
	// Trust score integrity repositories (factors 5, 8, 9 + TME enrichment)
	ComplianceSnapshot   *repository.ComplianceSnapshotRepository   // Factor 5: compliance reader
	ComplianceEvidence   *repository.ComplianceEvidenceRepository   // Compliance evidence (full compliance service)
	IsolationAttestation *repository.IsolationAttestationRepository // Factor 9: execution isolation
	UserFeedback         *repository.UserFeedbackRepository         // Factor 8: user feedback
	NanoMindTME          *repository.NanoMindTMERepository          // TME enrichment of security alerts
	BootstrapToken       *repository.BootstrapTokenRepository       // Onboarding bootstrap tokens (one agent registration each)
	OnboardingEvent      *repository.OnboardingEventRepository      // Onboarding telemetry (organization, event, time; no user data)
	OIDCSignInConfig     *repository.OIDCSignInConfigRepository     // Each organization's OIDC sign-in provider (client secret sealed)
	RegChallenge         *repository.RegistrationChallengeRepository
	IdentityChallenge    *repository.AgentIdentityChallengeRepository
	WorkloadEnrollment   *repository.WorkloadEnrollmentRuleRepository // Workload enrolment rules (issuer, tenant claim, key set)
}

func initRepositories(db *sql.DB) (*Repositories, *repository.OAuthRepositoryPostgres) {
	// Wrap database with sqlx for repositories that need it (registration and capability repositories)
	dbx := sqlx.NewDb(db, "postgres")

	// Initialize registration repository for user registration workflow
	oauthRepo := repository.NewOAuthRepositoryPostgres(dbx)

	return &Repositories{
		User:               repository.NewUserRepository(db),
		Organization:       repository.NewOrganizationRepository(db),
		Agent:              repository.NewAgentRepository(db),
		APIKey:             repository.NewAPIKeyRepository(db),
		TrustScore:         repository.NewTrustScoreRepository(db),
		AuditLog:           repository.NewAuditLogRepository(db),
		Alert:              repository.NewAlertRepository(db),
		MCPServer:          repository.NewMCPServerRepository(db),
		MCPCapability:      repository.NewMCPServerCapabilityRepository(db), // ✅ For MCP server capabilities
		MCPManifest:        repository.NewMCPManifestRepository(db),         // ✅ For MCP manifest baseline + drift detection
		MCPAttestation:     repository.NewMCPAttestationRepository(db),      // ✅ For agent attestation of MCPs
		MCPTrustScore:      repository.NewMCPTrustScoreRepository(db),       // ✅ Source of truth for 8-factor MCP trust scores
		AgentMCPConnection: repository.NewAgentMCPConnectionRepository(dbx), // ✅ For agent-MCP connections
		Security:           repository.NewSecurityRepository(db),
		SecurityPolicy:     repository.NewSecurityPolicyRepository(db),   // ✅ For configurable security policies
		BehaviorBaseline:   repository.NewBehaviorBaselineRepository(db), // ✅ For intelligent behavioral anomaly detection
		Webhook:            repository.NewWebhookRepository(db),
		AlertChannel:       repository.NewAlertChannelRepository(db),
		VerificationEvent:  repository.NewVerificationEventRepository(db),
		Tag:                repository.NewTagRepository(db),
		SDKToken:           repository.NewSDKTokenRepository(db),
		Capability:         repository.NewCapabilityRepository(dbx),
		CapabilityRequest:  repository.NewCapabilityRequestRepository(dbx), // ✅ For capability expansion approval workflow
		AuthFailure:        repository.NewAuthFailureRepository(db),        // ✅ For failed authentication monitoring
		DataTransfer:       repository.NewDataTransferRepository(db),       // ✅ For data exfiltration detection
		// A2A (Agent-to-Agent) protocol repositories
		A2AAgentCard:         repository.NewA2AAgentCardRepository(db),
		A2ASkill:             repository.NewA2ASkillRepository(db),
		A2ATask:              repository.NewA2ATaskRepository(db),
		A2APeerTrust:         repository.NewA2APeerTrustRepository(db),
		A2AConsent:           repository.NewA2AConsentRepository(db),
		A2ATrustScore:        repository.NewA2ATrustScoreRepository(db),
		A2ARequestNonce:      repository.NewA2ARequestNonceRepository(db),
		A2APolicy:            repository.NewA2APolicyRepository(db),
		A2AAttestation:       repository.NewA2AAgentAttestationRepository(db),
		A2ASecuritySettings:  repository.NewA2ASecuritySettingsRepository(db),
		A2ASecurityViolation: repository.NewA2ASecurityViolationRepository(db),
		A2ADelegation:        repository.NewA2ADelegationRepository(db),
		DeviceCode:           repository.NewDeviceCodeRepository(db),
		Remediation:          repository.NewRemediationRepository(db),
		// Secrets management
		SecretNamespace:     repository.NewSecretNamespaceRepository(db),
		SecretCredential:    repository.NewSecretCredentialRepository(db),
		SecretAudit:         repository.NewSecretAuditRepository(db),
		SecretBackendConfig: repository.NewSecretBackendConfigRepository(db),
		// Trust score integrity
		ComplianceSnapshot:   repository.NewComplianceSnapshotRepository(db),
		ComplianceEvidence:   repository.NewComplianceEvidenceRepository(db),
		IsolationAttestation: repository.NewIsolationAttestationRepository(db),
		UserFeedback:         repository.NewUserFeedbackRepository(db),
		NanoMindTME:          repository.NewNanoMindTMERepository(db),
		BootstrapToken:       repository.NewBootstrapTokenRepository(db),
		OnboardingEvent:      repository.NewOnboardingEventRepository(db),
		OIDCSignInConfig:     repository.NewOIDCSignInConfigRepository(db),
		RegChallenge:         repository.NewRegistrationChallengeRepository(db),
		IdentityChallenge:    repository.NewAgentIdentityChallengeRepository(db),
		WorkloadEnrollment:   repository.NewWorkloadEnrollmentRuleRepository(db),
	}, oauthRepo
}

type Services struct {
	Auth              *application.AuthService
	Admin             *application.AdminService
	Agent             *application.AgentService
	APIKey            *application.APIKeyService
	Trust             *application.TrustCalculator
	Audit             *application.AuditService
	Alert             *application.AlertService
	Compliance        *application.ComplianceService
	MCP               *application.MCPService
	MCPTrust          *application.MCPTrustCalculator    // For the one-time MCP rescoring pass at startup
	MCPCapability     *application.MCPCapabilityService  // ✅ For MCP server capability management
	MCPAttestation    *application.MCPAttestationService // ✅ For agent attestation of MCPs
	Security          *application.SecurityService
	SecurityPolicy    *application.SecurityPolicyService   // ✅ For policy-based enforcement
	BehaviorAnalysis  *application.BehaviorAnalysisService // ✅ For intelligent behavioral anomaly detection
	Webhook           *application.WebhookService
	AlertChannel      *application.AlertChannelService // Sends each inserted alert to the organization's Slack and PagerDuty channels
	VerificationEvent *application.VerificationEventService
	Registration      *application.RegistrationService // ✅ Email/password registration workflow (replaced OAuth)
	Tag               *application.TagService
	SDKToken          *application.SDKTokenService
	BootstrapToken    *application.BootstrapTokenService
	Onboarding        *application.OnboardingTelemetryService
	Capability        *application.CapabilityService
	CapabilityRequest *application.CapabilityRequestService // ✅ For capability expansion approval workflow
	Detection         *application.DetectionService         // ✅ For MCP auto-detection (SDK + Direct API)
	A2A               *application.A2AService               // ✅ For A2A (Agent-to-Agent) protocol
	A2ADelegation     *application.A2ADelegationService     // For A2A delegations and delegation chain verification
	DeviceAuth        *application.DeviceAuthService        // For OAuth Device Authorization Grant (RFC 8628)
	OIDCSignIn        *application.OIDCSignInService        // Sign-in through each organization's OIDC provider
	RegistryBridge    *application.RegistryBridgeService    // For OpenA2A Registry attestation contribution
	Remediation       *application.RemediationService       // For remediation tracking (agentpwn + HMA)
	Secrets           *application.SecretsService           // For identity-native secrets management
	FGA               *application.FGAEngine                // Fine-Grained Authorization engine (5-step decision flow)
	PAM               *application.PAMService               // Privileged access management: tiers, approvals, break-glass declarations, certification campaigns
	ATCIssuance       *application.ATCIssuanceService       // Issues Registry-signed ATCs carrying AIM's behavioral score
	SigningKeys       *crypto.SigningKeyRing                // One server signing key per purpose; public keys served at /.well-known/jwks.json
	// Builds, signs and holds the revocation list of this server's own issuer, served at /.well-known/atp/revocations
	IssuerRevocationList *application.IssuerRevocationList
	// Sends the stored requests asking the Registry to revoke a revoked agent's credentials; nil without REGISTRY_ATC_TOKEN
	RegistryATCRevocations *application.RegistryATCRevocations
	// Admits and purges the nonces of signed action-request statements
	ActionRequestNonces *application.ActionRequestNonceService
	// Records a user's request for the deletion of their own account, and deletes the account when it is due
	AccountDeletion *application.AccountDeletionService
	// Issues the challenges an agent signs to show it holds its key at registration
	RegChallenges *application.RegistrationChallengeService
	// Verifies a workload from its platform's signed token by a stored rule
	WorkloadEnrollment *application.WorkloadEnrollmentService
	// Stores the rules that enrolment reads, and lets an administrator manage them
	WorkloadEnrollmentRules *application.WorkloadEnrollmentRuleService
}

func initServices(cfg *config.Config, db *sql.DB, repos *Repositories, cacheService *cache.RedisCache, oauthRepo *repository.OAuthRepositoryPostgres, jwtService *auth.JWTService, emailService domain.EmailService) (*Services, *crypto.KeyVault) {
	// ✅ Initialize KeyVault for secure private key storage
	keyVault, err := crypto.NewKeyVaultFromEnv()
	if err != nil {
		log.Fatal("Failed to initialize KeyVault:", err)
	}
	log.Println("KeyVault initialized for automatic key generation")
	// One line per start: where the current master key came from, the storage-key
	// id new ciphertexts are written under, and the key's identity, never the key.
	log.Printf("KeyVault: master key source=%s storageKeyId=%d masterKeyIdentity=%s", keyVault.MasterKeySource(), keyVault.StorageKeyID(), keyVault.MasterKeyIdentity())

	// Server signing keys: one per purpose (card attestation, ATC issuer), so
	// a signature made for one purpose never verifies for another. Each key is either
	// provisioned in AIM_SIGNING_KEY_<PURPOSE> or derived from KEYVAULT_MASTER_KEY.
	signingKeys, err := loadServerSigningKeys(keyVault, cfg.SigningKeys.Value)
	if err != nil {
		log.Fatalf("Failed to load server signing keys: %v", err)
	}
	for _, line := range signingKeyStartupLines(signingKeys, cfg.Server.Environment) {
		log.Print(line)
	}

	// ✅ Initialize Security Policy Service for policy-based enforcement
	securityPolicyService := application.NewSecurityPolicyService(
		repos.SecurityPolicy,
		repos.Alert,
		repos.AuditLog,
	)
	securityPolicyService.SetVerificationEventRepo(repos.VerificationEvent) // the not-evaluable branch reads the calculator's window
	securityPolicyService.SetCapabilityRepository(repos.Capability)         // the config drift capability checks read the active grants

	// Create services
	authService := application.NewAuthService(
		repos.User,
		repos.Organization,
		repos.APIKey,
		repos.AuthFailure,     // ✅ For failed authentication monitoring
		securityPolicyService, // ✅ For auto-creating default policies
		emailService,          // ✅ For sending welcome/approval emails
	)
	// A password change marks the user's sdk_tokens rows revoked, so the
	// user's list of SDK tokens agrees with the change, which refuses them.
	// An administrator's deactivation of an account revokes them as well, so
	// an activation brings back no SDK token from before it.
	authService.SetSDKTokenRepository(repos.SDKToken)

	adminService := application.NewAdminService(
		repos.User,
		repos.Organization,
	)

	auditService := application.NewAuditService(repos.AuditLog)
	// Verification decisions queue their audit entries, written in batches,
	// so a verification does not wait on the audit insert. main closes the
	// batcher at shutdown, which writes the entries still queued.
	auditService.SetBatcher(application.NewAuditBatcher(repos.AuditLog, application.AuditBatcherConfig{}))

	trustCalculator := application.NewTrustCalculatorWithVerification(
		repos.TrustScore,
		repos.APIKey,
		repos.AuditLog,
		repos.Capability,
		repos.Agent,             // For fetching agent data
		repos.Alert,             // For security alerts scoring
		repos.VerificationEvent, // For real verification statistics
	)
	// Wire the remaining trust factors so the 9-factor score computes honestly
	// instead of falling back to neutral hardcodes:
	//   Factor 5 (compliance):  read the latest AIM compliance snapshot
	//   Factor 8 (user feedback): read sentiment-bucketed feedback counts
	//   Factor 9 (execution isolation): read the latest isolation attestation
	//   TME enrichment: blend NanoMind threat-model evaluation into security alerts
	trustCalculator.SetSnapshotRepo(repos.ComplianceSnapshot)
	trustCalculator.SetUserFeedbackRepo(repos.UserFeedback)
	trustCalculator.SetIsolationRepo(repos.IsolationAttestation)
	trustCalculator.SetTMEProvider(repos.NanoMindTME)
	// Let the drift factor attribute server-keyed MCP drift alerts to connected agents (#314).
	trustCalculator.SetMCPConnectionRepo(repos.AgentMCPConnection)

	// ✅ Initialize drift detection service BEFORE verification event service
	driftDetectionService := application.NewDriftDetectionService(
		repos.Agent,
		repos.Alert,
	)

	// ✅ Initialize verification event service BEFORE agent service
	verificationEventService := application.NewVerificationEventService(
		repos.VerificationEvent,
		repos.Agent,
		driftDetectionService,
	)

	// Construct the capability-request workflow service BEFORE the agent
	// service. AgentService.UpdateAgent (re-registration) routes new
	// capability declarations through CapabilityRequestService so the
	// mode-aware policy (monitoring auto-approves, strict creates pending
	// request) is enforced in one place rather than duplicated.
	capabilityRequestService := application.NewCapabilityRequestService(
		repos.CapabilityRequest,
		repos.Capability,
		repos.Agent,
		repos.Organization,
	)

	agentService := application.NewAgentService(
		repos.Agent,
		trustCalculator,
		repos.TrustScore,
		keyVault,                 // ✅ NEW: Inject KeyVault for automatic key generation
		repos.Alert,              // ✅ NEW: Inject AlertRepository for security alerts
		securityPolicyService,    // ✅ NEW: Inject SecurityPolicyService for policy evaluation
		repos.Capability,         // ✅ NEW: Inject CapabilityRepository for capability checks
		verificationEventService, // ✅ NEW: Inject VerificationEventService for creating verification events
		repos.Tag,                // ✅ NEW: Inject TagRepository for tagging agents during registration
		repos.User,               // ✅ NEW: Inject UserRepository for audit trail (creator/updater info)
		repos.Organization,       // ✅ NEW: Inject OrganizationRepository for checking enforcement mode
		capabilityRequestService, // NEW: For mode-aware capability approval workflow on re-registration
	)
	// Wire the audit-log repo so a honeytoken verification hit records an audit
	// event alongside the high-severity alert (issue #293). Setter-injected to keep
	// the constructor signature stable.
	agentService.SetHoneytokenAuditing(repos.AuditLog)
	onboardingTelemetryService := application.NewOnboardingTelemetryService(repos.OnboardingEvent)
	agentService.SetOnboardingEvents(onboardingTelemetryService)
	// Lets AddMCPServers tell that an MCP server's ID and its name on an
	// agent's talks_to list are one server.
	agentService.SetMCPServerLookup(repos.MCPServer)
	registrationChallengeService := application.NewRegistrationChallengeService(repos.RegChallenge)
	agentService.SetRegistrationChallenges(registrationChallengeService)

	apiKeyService := application.NewAPIKeyService(
		repos.APIKey,
		repos.Agent,
	)

	alertService := application.NewAlertService(
		repos.Alert,
		repos.Agent,
		db,
	)

	// ✅ Initialize BehaviorAnalysisService for intelligent anomaly detection
	behaviorAnalysisService := application.NewBehaviorAnalysisService(
		db,
		repos.BehaviorBaseline,
		alertService,
	)

	// ✅ Wire BehaviorAnalysisService into SecurityPolicyService for smart detection
	securityPolicyService.SetBehaviorAnalysis(behaviorAnalysisService)

	// ✅ Wire AgentRepository into SecurityPolicyService for trust score enforcement (suspending agents)
	securityPolicyService.SetAgentRepository(repos.Agent)

	// ✅ Wire DataTransferRepository into SecurityPolicyService for exfiltration detection
	securityPolicyService.SetDataTransferRepository(repos.DataTransfer)

	// Full compliance service: wires the snapshot repo so RecordComplianceSnapshot
	// persists the point-in-time AIM score that trust factor 5 reads back.
	complianceService := application.NewComplianceServiceFull(
		repos.AuditLog,
		repos.Agent,
		repos.User,
		repos.Alert,
		repos.ComplianceEvidence,
		repos.ComplianceSnapshot,
		repos.MCPServer,
	)
	// The access review report reads its review date from the certification
	// decisions, whether or not the PAM routes are served.
	complianceService.SetAccessReviewRecords(application.NewCertificationRecords(db))

	// ✅ Initialize MCP capability service BEFORE MCP service
	mcpCapabilityService := application.NewMCPCapabilityService(
		repos.MCPCapability,
		repos.MCPServer,
	)

	// ✅ 8-factor MCP trust calculator — the only writer of an MCP trust score.
	// Scores are stored in `mcp_trust_scores` (source of truth, with the full
	// factor breakdown and confidence); the migration 094 trigger mirrors the
	// value into the `mcp_servers.trust_score` cache.
	mcpTrustCalculator := application.NewMCPTrustCalculatorWithRepo(
		repos.MCPServer,
		repos.MCPAttestation,
		repos.MCPCapability,
		repos.Alert,
		repos.MCPTrustScore,
	)

	mcpService := application.NewMCPService(
		repos.MCPServer,
		repos.VerificationEvent,
		repos.User,
		keyVault,                 // ✅ For automatic key generation
		mcpCapabilityService,     // ✅ For automatic capability detection
		repos.MCPCapability,      // ✅ For creating SDK capabilities
		repos.AgentMCPConnection, // ✅ For tracking agent-MCP connections
		repos.Agent,              // ✅ For connected agents tracking
		repos.Tag,                // ✅ For tagging MCP servers during registration
		mcpTrustCalculator,       // ✅ For scoring servers at registration and verification
	)

	// ✅ Initialize MCP Attestation Service for agent attestation of MCPs
	// Uses alert-enabled constructor to create security alerts for low-trust attestation attempts
	mcpAttestationService := application.NewMCPAttestationServiceWithAlerts(
		repos.MCPAttestation,
		repos.Agent,
		repos.MCPServer,
		repos.User,
		repos.AgentMCPConnection,
		repos.MCPCapability, // ✅ For syncing capabilities from attestations
		repos.Alert,         // ✅ For low-trust attestation alerts
	)
	// Revoking an agent invalidates the attestations it made of tool servers,
	// and the confidence of those servers is calculated again.
	agentService.SetAttestationRevoker(mcpAttestationService)

	// ✅ Initialize MCP manifest/drift service and wire it into both the capability and attestation
	// services. It maintains a per-server tool-manifest baseline and records drift when a trusted
	// server's surface changes: every /.well-known capability fetch updates the baseline, and
	// agent-attested tool sets move it only once multi-agent consensus is reached (baseline-poisoning
	// guard). Injected via setters so the existing service constructors stay unchanged.
	mcpManifestService := application.NewMCPManifestService(
		repos.MCPCapability,
		repos.MCPManifest,
	)
	mcpCapabilityService.SetManifestService(mcpManifestService)
	mcpAttestationService.SetManifestService(mcpManifestService)
	// Surface recorded manifest drift to operators as an alert (issue #275). Best-effort: when unset,
	// drift is still recorded and logged but no alert is raised.
	mcpManifestService.SetAlerting(repos.Alert, repos.MCPServer)

	securityService := application.NewSecurityService(
		repos.Security,
		repos.Agent,
		repos.Alert, // ✅ For converting alerts to threats (NO MOCK DATA!)
	)

	webhookService := application.NewWebhookService(
		repos.Webhook,
	)
	// Send the alert.*, agent.*, trust_score.* and api_key.* events to the
	// webhooks subscribed to them. The webhook service bounds the delivery:
	// retries and attempt timeout, pending deliveries overall and per webhook,
	// and attempts in flight (application.WebhookConfig). The trust calculator
	// and the drift detection service send trust_score.changed for the scores
	// they store; the capability service, built below, does as well.
	alertService.SetWebhookService(webhookService)
	agentService.SetWebhookService(webhookService)
	apiKeyService.SetWebhookService(webhookService)
	trustCalculator.SetWebhookService(webhookService)
	driftDetectionService.SetWebhookService(webhookService)

	// Send every alert the alert repository inserts, whichever service wrote
	// it, to the organization's Slack, PagerDuty, Teams and email channels
	// whose severity floor admits it (alert_channels.go). Email channels are
	// sent through emailService, nil when no email provider is configured.
	alertChannelService := startAlertChannels(repos, cfg.Server.FrontendURL, emailService)

	// Initialize RegistrationService for email/password user registration workflow
	registrationService := application.NewRegistrationService(
		oauthRepo, // Still uses oauth_repository for now (will be renamed in later step)
		repos.User,
		repos.Organization, // ✅ NEW: Organization repository for auto-creating orgs
		auditService,
		emailService, // ✅ NEW: Email service for password reset and admin notifications
	)
	// A password reset marks the user's sdk_tokens rows revoked, as a
	// password change does.
	registrationService.SetSDKTokenRepository(repos.SDKToken)

	tagService := application.NewTagService(
		repos.Tag,
		repos.Agent,
		repos.MCPServer,
	)

	sdkTokenService := application.NewSDKTokenService(
		repos.SDKToken,
	)

	bootstrapTokenService := application.NewBootstrapTokenService(
		repos.BootstrapToken,
		agentService,
		auditService,
	)
	bootstrapTokenService.SetOnboardingEvents(onboardingTelemetryService)
	// An exchange reads the user who minted the token: a token of a user who
	// was deactivated or taken below member since the mint registers nothing.
	bootstrapTokenService.SetMinterReader(repos.User)

	capabilityService := application.NewCapabilityService(
		repos.Capability,
		repos.Agent,
		repos.AuditLog,
		repos.Alert,
		trustCalculator,
		repos.TrustScore,
	)
	capabilityService.SetWebhookService(webhookService)

	detectionService := application.NewDetectionService(
		db,
		trustCalculator, // ✅ NEW: Inject trust calculator for proper risk assessment
		repos.Agent,     // ✅ NEW: Inject agent repository to fetch agent data
	)

	// ✅ Initialize A2A (Agent-to-Agent) protocol service
	a2aService := application.NewA2AService(
		repos.A2AAgentCard,
		repos.A2ASkill,
		repos.A2ATask,
		repos.A2APeerTrust,
		repos.A2AConsent,
		repos.A2ATrustScore,
		repos.A2ARequestNonce,
		repos.A2APolicy,
		repos.A2AAttestation,
		repos.A2ASecuritySettings,
		repos.A2ASecurityViolation,
		repos.Agent,
		repos.Capability,
		keyVault,
		signingKeys.Key(crypto.PurposeCardAttestation),
	)

	// A2A delegations between an organization's agents, and the delegation
	// chain verification that applies each delegation's trust attenuation.
	a2aDelegationService := application.NewA2ADelegationService(repos.A2ADelegation, repos.Agent)

	// Device Authorization Grant (RFC 8628) for CLI login. The verification URI
	// the CLI prints is a dashboard page (/device), so its base is the dashboard
	// origin, FRONTEND_URL, the same base registration and password-reset links
	// use. AIM_BASE_URL is the API origin and serves no page.
	deviceAuthService := application.NewDeviceAuthService(
		repos.DeviceCode,
		jwtService,
		authService,
		cfg.Server.FrontendURL,
	)

	// Sign-in through an organization's OIDC provider. The provider redirects
	// the browser to the dashboard (FRONTEND_URL), whose /auth/oidc/callback
	// page completes the sign-in. Every request to the provider goes through
	// the egress client: the issuer is a URL an organization's admin supplied.
	oidcSignInService := application.NewOIDCSignInService(
		repos.OIDCSignInConfig,
		repos.Organization,
		repos.User,
		keyVault,
		oauth.NewOIDCClient(utils.NewEgressClient(10*time.Second)),
		cfg.Server.FrontendURL,
	)
	// The password routes read from the same configuration whether an
	// organization requires its users who are not administrators to sign in
	// through its provider.
	authService.SetProviderSignInRequirement(oidcSignInService)

	// Registry Bridge: aggregate attestation data and push to OpenA2A Registry,
	// built only with REGISTRY_BRIDGE_ENABLED=true.
	registryBridgeService := newRegistryBridgeService(cfg.Registry, repos)

	// ATC issuance: compute the agent's 9-factor behavioral score and delegate
	// credential signing + transparency-log recording to the Registry (the CA).
	// Uses REGISTRY_BRIDGE_URL (shared) + REGISTRY_ATC_TOKEN (service-account bearer).
	// FRONTEND_URL is the public origin the credential's buildAttestation names.
	atcClient := registry.NewATCClientFromEnv()
	atcIssuanceService := application.NewATCIssuanceService(
		repos.Agent,
		repos.Capability,
		repos.Organization,
		trustCalculator,
		atcClient,
		cfg.Server.FrontendURL,
	)
	// Revoking an agent asks the same Registry, with the same token, to revoke
	// the credentials it issued for the agent. Issuance asks it again when the
	// agent was revoked while the Registry was issuing a credential.
	agentService.SetRegistryATCRevoker(atcClient)
	atcIssuanceService.SetRegistryATCRevoker(atcClient)
	// With REGISTRY_ATC_TOKEN set, each of those requests is stored in
	// registry_atc_revocations before it is sent, and the sender that main
	// starts with the other background jobs sends it, so a request still
	// waiting for a retry when the server stops is sent by the next server to
	// start. Without the token the client sends no request, and nothing is
	// stored.
	var registryATCRevocations *application.RegistryATCRevocations
	if atcClient.Configured() {
		registryATCRevocations = application.NewRegistryATCRevocations(repository.NewRegistryATCRevocationRepository(db), atcClient)
		agentService.SetRegistryATCRevocations(registryATCRevocations)
		atcIssuanceService.SetRegistryATCRevocations(registryATCRevocations)
	}

	// Secrets management: ATC verifier (CBOR ATCs only) + backends + service
	issuerURI := cfg.Registry.ATCIssuerURI
	// An ATC this server verifies is revoked through the status of the agent
	// it names, read from this server's store once per request.
	atcRevocation := infraatc.NewAgentStatusRevocation(repos.Agent)
	// The ATC issuer key is its own key: a card-attestation signature never
	// verifies as an ATC from this issuer.
	atcVerifier, err := infraatc.NewServerATCVerifier(issuerURI, signingKeys.Key(crypto.PurposeATCIssuer).PrivateKey(), atcRevocation, signingKeys.RetiredPublicKeys(crypto.PurposeATCIssuer)...)
	if err != nil {
		log.Fatalf("%v", err)
	}
	// The revocation list of this server's own issuer, signed by the ATC issuer
	// key, in the form the list client (infraatc.CachedCRLClient) holds.
	issuerRevocationList, err := application.NewIssuerRevocationList(repository.NewIssuerRevocationListRepository(db), signingKeys.Key(crypto.PurposeATCIssuer), nil)
	if err != nil {
		log.Fatalf("%v", err)
	}
	aimNativeBackend := infrasecrets.NewAIMNativeBackend(repos.SecretCredential)
	secretsBackends := map[domainsecrets.BackendType]domainsecrets.SecretsBackend{
		domainsecrets.BackendTypeAIMNative: aimNativeBackend,
	}

	// Register external secrets backends from environment config.
	// HashiCorp Vault: enabled when VAULT_ADDR is set.
	if vaultAddr := cfg.Secrets.Vault.Addr; vaultAddr != "" {
		vaultCfg := &infrasecrets.VaultConfig{
			Address:   vaultAddr,
			MountPath: cfg.Secrets.Vault.MountPath,
			AuthPath:  cfg.Secrets.Vault.AuthPath,
			Role:      cfg.Secrets.Vault.Role,
			Token:     cfg.Secrets.Vault.Token,
			Namespace: cfg.Secrets.Vault.Namespace,
		}
		vaultBackend, err := infrasecrets.NewHashiCorpVaultBackend(vaultCfg)
		if err != nil {
			log.Printf("WARNING: HashiCorp Vault backend configured but failed to initialize: %v", err)
		} else {
			secretsBackends[domainsecrets.BackendTypeVault] = vaultBackend
			log.Printf("HashiCorp Vault backend registered at %s", vaultAddr)
		}
	}

	// AWS Secrets Manager: enabled when AWS_SECRETS_REGION is set.
	if awsRegion := cfg.Secrets.AWS.Region; awsRegion != "" {
		awsCfg := &infrasecrets.AWSConfig{
			Region:   awsRegion,
			KMSKeyID: cfg.Secrets.AWS.KMSKeyID,
			Prefix:   cfg.Secrets.AWS.Prefix,
		}
		awsBackend, err := infrasecrets.NewAWSSecretsBackend(awsCfg)
		if err != nil {
			log.Printf("WARNING: AWS Secrets Manager backend configured but failed to initialize: %v", err)
		} else {
			secretsBackends[domainsecrets.BackendTypeAWSKMS] = awsBackend
			log.Printf("AWS Secrets Manager backend registered in %s", awsRegion)
		}
	}

	// Azure Key Vault: enabled when AZURE_KEYVAULT_URL is set.
	if azureVaultURL := cfg.Secrets.AzureVaultURL; azureVaultURL != "" {
		azureCfg := &infrasecrets.AzureKeyVaultConfig{
			VaultURL: azureVaultURL,
		}
		azureBackend, err := infrasecrets.NewAzureKeyVaultBackend(azureCfg)
		if err != nil {
			log.Printf("WARNING: Azure Key Vault backend configured but failed to initialize: %v", err)
		} else {
			secretsBackends[domainsecrets.BackendTypeAzureKV] = azureBackend
			log.Printf("Azure Key Vault backend registered at %s", azureVaultURL)
		}
	}

	// GCP Secret Manager: enabled when GCP_SECRETS_PROJECT is set.
	if gcpProject := cfg.Secrets.GCPProject; gcpProject != "" {
		gcpCfg := &infrasecrets.GCPSecretConfig{
			ProjectID: gcpProject,
		}
		gcpBackend, err := infrasecrets.NewGCPSecretBackend(gcpCfg)
		if err != nil {
			log.Printf("WARNING: GCP Secret Manager backend configured but failed to initialize: %v", err)
		} else {
			secretsBackends[domainsecrets.BackendTypeGCPSM] = gcpBackend
			log.Printf("GCP Secret Manager backend registered for project %s", gcpProject)
		}
	}

	// 1Password: enabled when OP_CONNECT_HOST is set.
	if opHost := cfg.Secrets.OnePassword.ConnectHost; opHost != "" {
		opCfg := &infrasecrets.OnePasswordConfig{
			ConnectHost:  opHost,
			ConnectToken: cfg.Secrets.OnePassword.ConnectToken,
			VaultUUID:    cfg.Secrets.OnePassword.VaultUUID,
		}
		opBackend, err := infrasecrets.NewOnePasswordBackend(opCfg)
		if err != nil {
			log.Printf("WARNING: 1Password backend configured but failed to initialize: %v", err)
		} else {
			secretsBackends[domainsecrets.BackendType1Password] = opBackend
			log.Printf("1Password backend registered at %s", opHost)
		}
	}

	// CyberArk Central Credential Provider: enabled when CYBERARK_CCP_URL is set.
	if ccpBackend := cyberArkCCPBackend(cfg.Secrets.CyberArkCCP); ccpBackend != nil {
		secretsBackends[domainsecrets.BackendTypeCyberArkCCP] = ccpBackend
	}

	// Admission store for signed requests: action-request statements and
	// secrets resolve requests each admit a nonce once through it.
	actionRequestNonces := application.NewActionRequestNonceService(repository.NewAgentRequestNonceRepository(db))

	secretsService := application.NewSecretsService(
		repos.SecretNamespace,
		repos.SecretAudit,
		repos.Agent,
		repos.Capability,
		atcVerifier,
		secretsBackends,
	).WithNonceAdmission(actionRequestNonces)

	// Fine-Grained Authorization engine. Wired with the OTel-bridged slog
	// logger so per-decision log lines auto-attach trace.id / span.id and
	// surface in Loki under {service_name="aim-backend"} alongside the
	// fga.authorize trace tree in Tempo.
	fgaEngine := application.NewFGAEngine(db, agentService, telemetry.Logger("aim-fga"))
	if v := cfg.FGA.DaemonURL; v != "" {
		fgaEngine.SetDaemonURL(v)
	}
	if v := cfg.FGA.RegistryASCURL; v != "" {
		fgaEngine.SetRegistryASCURL(v)
	}
	// Off unless AIM_STORE_DECLARED_PURPOSE=true: a request's declared purpose
	// is validated and dropped.
	fgaEngine.SetStoreDeclaredPurpose(cfg.FGA.StoreDeclaredPurpose)

	// Privileged access management: the tier registry, approval requests,
	// break-glass declarations and certification campaigns, each record kept
	// for one organization. Built only with PAM_ENABLED=true; otherwise the
	// server holds no PAM service and mounts no PAM route.
	var pamService *application.PAMService
	if cfg.PAM.Enabled {
		pamService = application.NewPAMService(db, telemetry.Logger("aim-pam"))
	}

	// Read by enrolment and managed by an administrator: one service for both.
	workloadEnrollmentRules := application.NewWorkloadEnrollmentRuleService(repos.WorkloadEnrollment, repos.WorkloadEnrollment)

	return &Services{
		Auth:              authService,
		Admin:             adminService,
		Agent:             agentService,
		APIKey:            apiKeyService,
		Trust:             trustCalculator,
		Audit:             auditService,
		Alert:             alertService,
		Compliance:        complianceService,
		MCP:               mcpService,
		MCPTrust:          mcpTrustCalculator,
		MCPCapability:     mcpCapabilityService,  // ✅ For MCP server capability management
		MCPAttestation:    mcpAttestationService, // ✅ For agent attestation of MCPs
		Security:          securityService,
		SecurityPolicy:    securityPolicyService,   // ✅ For policy-based enforcement
		BehaviorAnalysis:  behaviorAnalysisService, // ✅ For intelligent behavioral anomaly detection
		Webhook:           webhookService,
		AlertChannel:      alertChannelService,
		VerificationEvent: verificationEventService,
		Registration:      registrationService, // ✅ Email/password registration workflow (replaced OAuth)
		Tag:               tagService,
		SDKToken:          sdkTokenService,
		BootstrapToken:    bootstrapTokenService,
		Onboarding:        onboardingTelemetryService,
		Capability:        capabilityService,
		CapabilityRequest: capabilityRequestService,                             // ✅ For capability expansion approval workflow
		Detection:         detectionService,                                     // ✅ For MCP auto-detection (SDK + Direct API)
		A2A:               a2aService,                                           // ✅ For A2A (Agent-to-Agent) protocol
		A2ADelegation:     a2aDelegationService,                                 // For A2A delegations and delegation chain verification
		DeviceAuth:        deviceAuthService,                                    // For OAuth Device Authorization Grant (RFC 8628)
		OIDCSignIn:        oidcSignInService,                                    // Sign-in through each organization's OIDC provider
		RegistryBridge:    registryBridgeService,                                // For OpenA2A Registry attestation contribution
		Remediation:       application.NewRemediationService(repos.Remediation), // For remediation tracking
		Secrets:           secretsService,                                       // For identity-native secrets management
		FGA:               fgaEngine,                                            // Fine-Grained Authorization engine
		PAM:               pamService,                                           // Privileged access management records of each organization
		ATCIssuance:       atcIssuanceService,                                   // Registry-delegated ATC issuance
		SigningKeys:       signingKeys,                                          // Per-purpose server signing keys

		// Signed revocation list of this server's own issuer
		IssuerRevocationList: issuerRevocationList,

		// Sender of the stored Registry credential revocation requests
		RegistryATCRevocations: registryATCRevocations,

		// Admission store for signed action-request statements and secrets resolve requests
		ActionRequestNonces: actionRequestNonces,

		// Account deletion requests and the purge that deletes the accounts when due
		AccountDeletion: application.NewAccountDeletionService(repos.User, auditService),
		RegChallenges:   registrationChallengeService,

		// Workload enrolment: the stored rules are the only source of keys, and
		// the audience comes from the configuration only.
		WorkloadEnrollment: application.NewWorkloadEnrollmentService(
			cfg.WorkloadEnroll.Audience,
			workloadEnrollmentRules,
			repository.NewWorkloadEnrollmentTokenRepository(db),
			agentService,
			auditService,
		),
		WorkloadEnrollmentRules: workloadEnrollmentRules,
	}, keyVault
}

type Handlers struct {
	Auth               *handlers.AuthHandler
	Agent              *handlers.AgentHandler
	APIKey             *handlers.APIKeyHandler
	TrustScore         *handlers.TrustScoreHandler
	Admin              *handlers.AdminHandler
	AuditChain         *handlers.AuditChainHandler
	Compliance         *handlers.ComplianceHandler
	MCP                *handlers.MCPHandler
	MCPAttestation     *handlers.MCPAttestationHandler // ✅ For agent attestation of MCPs
	Security           *handlers.SecurityHandler
	SecurityPolicy     *handlers.SecurityPolicyHandler // ✅ For policy management
	Analytics          *handlers.AnalyticsHandler
	Webhook            *handlers.WebhookHandler
	AlertChannel       *handlers.AlertChannelHandler // Slack and PagerDuty alert channels
	Verification       *handlers.VerificationHandler // ✅ For POST /verifications endpoint
	VerificationEvent  *handlers.VerificationEventHandler
	PublicAgent        *handlers.PublicAgentHandler
	PublicRegistration *handlers.PublicRegistrationHandler
	Tag                *handlers.TagHandler
	SDK                *handlers.SDKHandler
	SDKToken           *handlers.SDKTokenHandler
	BootstrapToken     *handlers.BootstrapTokenHandler
	Onboarding         *handlers.OnboardingTelemetryHandler
	AuthRefresh        *handlers.AuthRefreshHandler
	AuthReauth         *handlers.AuthReauthHandler
	AccountDeletion    *handlers.AccountDeletionHandler // POST /auth/delete-account -- a user asks for the deletion of their own account
	SDKTokenRecovery   *handlers.SDKTokenRecoveryHandler
	Capability         *handlers.CapabilityHandler
	Detection          *handlers.DetectionHandler          // ✅ For MCP auto-detection (SDK + Direct API)
	CapabilityRequest  *handlers.CapabilityRequestHandlers // ✅ For capability request approval
	MCPGraph           *handlers.MCPGraphHandler           // ✅ For MCP-Agent connection graph visualization
	MCPDiscovery       *handlers.MCPDiscoveryHandler       // ✅ For MCP discovery dashboard
	SupplyChain        *handlers.SupplyChainHandler        // ✅ For MCP supply chain analytics
	A2A                *handlers.A2AHandler                // For A2A (Agent-to-Agent) protocol
	A2ADelegation      *handlers.A2ADelegationHandler      // For A2A delegations and delegation chain verification
	OAuthToken         *handlers.OAuthTokenHandler         // For OAuth 2.0 token endpoint (RFC 6749)
	Lifecycle          *handlers.LifecycleHandler          // For agent lifecycle (heartbeat, revocations, bulk status)
	DeviceAuth         *handlers.DeviceAuthHandler         // For OAuth Device Authorization Grant (RFC 8628)
	OIDCSignIn         *handlers.OIDCSignInHandler         // Sign-in through each organization's OIDC provider, and its administration
	RegistryBridge     *handlers.RegistryBridgeHandler     // For OpenA2A Registry attestation contribution
	AIP                *handlers.AIPHandler                // For AIP discovery and DID resolution
	JWKS               *handlers.JWKSHandler               // Serves the published server signing keys
	Issuer             *handlers.IssuerHandler             // Serves the issuer's discovery document and signed revocation list
	Remediation        *handlers.RemediationHandler        // For remediation tracking (agentpwn + HMA)
	Secrets            *handlers.SecretsHandler            // For identity-native secrets management
	Authorize          *handlers.AuthorizeHandler          // POST /agents/:id/authorize -- FGA decision endpoint
	ATCIssuance        *handlers.ATCIssuanceHandler        // POST /agents/:id/atc -- Registry-delegated ATC issuance
	PAM                *handlers.PAMHandler                // /pam -- privileged access management of the organization
	RegChallenge       *handlers.RegistrationChallengeHandler
	IdentityChallenge  *handlers.AgentIdentityChallengeHandler // POST /agents/:id/challenge and /challenge/verify -- the AIP section 5.1 exchange
	WorkloadEnrollment *handlers.WorkloadEnrollmentHandler     // POST /workload/enroll -- a workload verified by its platform's signed token
	// /admin/workload-enrollment-rules -- an administrator lists, creates, disables and deletes the organization's rules
	WorkloadEnrollmentRules *handlers.WorkloadEnrollmentRuleHandler
	CredentialVerify        *handlers.CredentialVerifyHandler // POST /credentials/verify -- a check of a credential another party issued
}

func initHandlers(services *Services, repos *Repositories, jwtService *auth.JWTService, keyVault *crypto.KeyVault, cfg *config.Config, db *sql.DB) *Handlers {
	return &Handlers{
		Auth: handlers.NewAuthHandler(
			services.Auth,
			jwtService,
			repos.Organization,
			services.Audit,    // ✅ For audit logging login/logout events
			services.SDKToken, // retires an SDK-download token's sdk_tokens row at logout
		),
		Agent: handlers.NewAgentHandler(
			services.Agent,
			services.MCP, // ✅ Inject MCPService for auto-detect MCPs feature
			services.Audit,
			services.APIKey,
			handlers.NewTrustScoreHandler(services.Trust, services.Agent, services.Audit),
			services.Alert,             // ✅ For creating security alerts on capability violations
			services.VerificationEvent, // ✅ For recording action verification attempts in Security Dashboard
			services.Capability,
			services.Tag,            // ✅ For fetching agent tags in responses
			repos.Organization,      // ✅ For enforcement mode lookup in verify-capability
			services.MCPAttestation, // ✅ For getting MCP connections via attestations
			jwtService,              // a revoked session cannot read, rotate or replace an agent's key
		),
		APIKey: handlers.NewAPIKeyHandler(
			services.APIKey,
			services.Audit,
			repos.APIKey,
			jwtService, // a revoked session cannot create an API key
		),
		TrustScore: handlers.NewTrustScoreHandler(
			services.Trust,
			services.Agent,
			services.Audit,
		),
		Admin: handlers.NewAdminHandler(
			services.Auth,
			services.Admin,
			services.Agent,
			services.MCP,
			services.Audit,
			services.Alert,
			services.Registration, // ✅ Renamed from OAuth to Registration
			services.Security,     // ✅ For security incidents tracking
			repos.User,            // A3d-v: ApproveUser / RejectUser handler-layer LoadOwned guard
		),
		AuditChain: handlers.NewAuditChainHandler(db),
		Compliance: handlers.NewComplianceHandler(
			services.Compliance,
			services.Audit,
		),
		MCP: handlers.NewMCPHandler(
			services.MCP,
			services.MCPCapability, // ✅ For capability endpoint
			services.Audit,
			repos.Agent,             // ✅ For agent relationships ("Talks To")
			repos.VerificationEvent, // ✅ For verification events endpoint
			services.Tag,            // ✅ For fetching MCP server tags in responses
			services.MCPAttestation, // ✅ For rich audit trail with attestations
		),
		MCPAttestation: handlers.NewMCPAttestationHandler(
			services.MCPAttestation,
			services.Audit,
			repos.Agent,
			repos.MCPServer,
		),
		Security: handlers.NewSecurityHandler(
			services.Security,
			services.Audit,
			services.Alert,
			services.Agent,
			services.Capability,
		),
		SecurityPolicy: handlers.NewSecurityPolicyHandler(
			services.SecurityPolicy,
		),
		Analytics: handlers.NewAnalyticsHandler(
			services.Agent,
			services.Audit,
			services.MCP,
			services.VerificationEvent,
			services.Auth,     // ✅ For fetching user counts
			services.Alert,    // ✅ For fetching alert counts
			services.Security, // ✅ For fetching incident counts
			db,                // Database connection for real-time analytics
		),
		Webhook: handlers.NewWebhookHandler(
			services.Webhook,
			services.Audit,
			jwtService, // a revoked session cannot create or update a webhook
		),
		AlertChannel: handlers.NewAlertChannelHandler(
			services.AlertChannel,
			services.Audit,
			jwtService, // a revoked session cannot create or update an alert channel
		),
		PAM: newPAMHandler(services.PAM, services.Audit),
		Verification: handlers.NewVerificationHandler(
			services.Agent,
			services.Audit,
			services.Alert,
			services.Trust,
			services.VerificationEvent,
			repos.Organization,
			services.FGA,
		).WithActionRequestNonces(services.ActionRequestNonces),
		VerificationEvent: handlers.NewVerificationEventHandler(
			services.VerificationEvent,
			repos.Agent,     // A3d-iv: agent-keyed verification-event reads verify agent.OrganizationID via LoadOwned
			repos.MCPServer, // A3d-iv: MCP-keyed verification-event reads verify mcpServer.OrganizationID via LoadOwned
		),
		PublicAgent: handlers.NewPublicAgentHandler(
			services.Agent,
			services.Auth,
			keyVault,
		),
		PublicRegistration: handlers.NewPublicRegistrationHandler(
			services.Registration, // ✅ Renamed from OAuth to Registration
			services.Auth,
			jwtService,
			services.Audit, // records each sign-in with the token family it issued
		),
		Tag: handlers.NewTagHandler(
			services.Tag,
			repos.Agent,     // A3d-i: agent-scoped tag handlers verify agent.OrganizationID via LoadOwned
			repos.MCPServer, // A3d-ii: MCP-scoped tag handlers verify mcpServer.OrganizationID via LoadOwned
		),
		SDK: handlers.NewSDKHandler(
			jwtService,
			repos.SDKToken,
			services.Audit,
		),
		SDKToken: handlers.NewSDKTokenHandler(
			services.SDKToken,
			jwtService,
		),
		BootstrapToken: handlers.NewBootstrapTokenHandler(
			services.BootstrapToken,
			cfg.Server.FrontendURL,
			jwtService, // a mint needs a live sign-in session
			services.Audit,
		),
		Onboarding: handlers.NewOnboardingTelemetryHandler(
			services.Onboarding,
		),
		AuthRefresh: handlers.NewAuthRefreshHandler(
			jwtService,
			services.SDKToken,
			repos.User, // role/email re-read at refresh; never from the token
			services.Audit,
		),
		AuthReauth: handlers.NewAuthReauthHandler(
			jwtService,
			services.SDKToken,
			repos.User,
			services.Audit,
			services.Auth, // verifies the password with the sign-in's lockout and failure records
		),
		RegChallenge:      handlers.NewRegistrationChallengeHandler(services.RegChallenges),
		IdentityChallenge: handlers.NewAgentIdentityChallengeHandler(services.Agent, repos.IdentityChallenge),

		WorkloadEnrollment:      handlers.NewWorkloadEnrollmentHandler(services.WorkloadEnrollment),
		WorkloadEnrollmentRules: handlers.NewWorkloadEnrollmentRuleHandler(services.WorkloadEnrollmentRules, services.Audit),
		AccountDeletion: handlers.NewAccountDeletionHandler(
			repos.User,
			services.Auth, // verifies the password with the sign-in's lockout and failure records
			services.AccountDeletion,
		),
		SDKTokenRecovery: handlers.NewSDKTokenRecoveryHandler(
			services.SDKToken,
			jwtService,
			repos.User,
			services.Audit,
		),
		Capability: handlers.NewCapabilityHandler(
			services.Capability,
			services.CapabilityRequest,
			repos.Agent,
			repos.Organization,
		),
		Detection: handlers.NewDetectionHandler(
			services.Detection,
			services.Audit,
		),
		CapabilityRequest: handlers.NewCapabilityRequestHandlers(
			services.CapabilityRequest,
			repos.Agent,
		),
		MCPGraph: handlers.NewMCPGraphHandler(
			services.MCP,
			repos.Agent,
			repos.MCPAttestation,
		),
		MCPDiscovery: handlers.NewMCPDiscoveryHandler(
			services.MCP,
			repos.Agent,
		),
		SupplyChain: handlers.NewSupplyChainHandler(
			repos.AgentMCPConnection,
			repos.Agent,
			repos.MCPServer,
			repos.MCPCapability,
		),
		A2A: handlers.NewA2AHandler(
			services.A2A,
			services.Agent,
			services.Audit,
		),
		A2ADelegation: handlers.NewA2ADelegationHandler(
			services.A2ADelegation,
			services.Audit,
		),
		OAuthToken: handlers.NewOAuthTokenHandler(jwtService, repos.Agent),
		Lifecycle: handlers.NewLifecycleHandler(
			services.Agent,
			repos.Agent,
		),
		DeviceAuth: handlers.NewDeviceAuthHandler(
			services.DeviceAuth,
			jwtService,
			services.Audit,
		),
		OIDCSignIn: handlers.NewOIDCSignInHandler(
			services.OIDCSignIn,
			jwtService,
			services.Audit,
		),
		RegistryBridge: handlers.NewRegistryBridgeHandler(
			services.RegistryBridge,
		),
		AIP: handlers.NewAIPHandler(
			repos.Agent,
		),
		JWKS: handlers.NewJWKSHandler(services.SigningKeys),

		// Issuer discovery document and signed revocation list
		Issuer: handlers.NewIssuerHandler(services.SigningKeys, services.IssuerRevocationList),

		Remediation: handlers.NewRemediationHandler(
			services.Remediation,
		),
		Secrets: handlers.NewSecretsHandler(
			services.Secrets,
			repos.Agent, // A3d-iii: namespace-path-id handlers verify namespace.AgentID -> agent.OrganizationID via LoadOwnedViaAgent
			jwtService,
			services.Audit, // a revoked session cannot rotate a credential; the refusal is recorded here
		),
		Authorize: handlers.NewAuthorizeHandler(services.FGA, repos.Agent),
		ATCIssuance: handlers.NewATCIssuanceHandler(
			services.ATCIssuance,
			services.Agent,
			services.Audit,
		),
	}
}

func initEmailService(emailCfg config.EmailConfig) (domain.EmailService, error) {
	// Initialize email service from environment variables
	service, err := email.NewEmailService()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize email service: %w", err)
	}

	// Validate connection
	if err := service.ValidateConnection(); err != nil {
		return nil, fmt.Errorf("email service connection validation failed: %w", err)
	}

	// Log successful initialization
	log.Print(emailStartupLine(emailCfg))

	return service, nil
}

// emailStartupLine is the line the server logs once the email service has
// started.
func emailStartupLine(emailCfg config.EmailConfig) string {
	return fmt.Sprintf("Email service initialized (provider: %s, from: %s)", emailCfg.Provider, emailCfg.FromAddress)
}

// loadServerSigningKeys loads the server's signing keys (crypto.LoadSigningKeyRing) and
// refuses a ring that holds a key the card attestation conformance vector publishes
// (crypto.SigningKeyRing.RefuseConformanceVectorKeys).
func loadServerSigningKeys(keyVault *crypto.KeyVault, getenv func(string) string) (*crypto.SigningKeyRing, error) {
	signingKeys, err := crypto.LoadSigningKeyRing(keyVault, getenv)
	if err != nil {
		return nil, err
	}
	if err := signingKeys.RefuseConformanceVectorKeys(); err != nil {
		return nil, err
	}
	return signingKeys, nil
}

// signingKeyStartupLines are the lines the server logs for its signing keys:
// each key's source, its retired keys, and, in production, each key that is
// derived from KEYVAULT_MASTER_KEY rather than provisioned.
func signingKeyStartupLines(signingKeys *crypto.SigningKeyRing, environment string) []string {
	var lines []string
	for _, key := range signingKeys.Keys() {
		lines = append(lines, fmt.Sprintf("Signing key: purpose=%s kid=%s source=%s", key.Purpose, key.KeyID, key.Source))
		for _, retired := range signingKeys.RetiredPublicKeys(key.Purpose) {
			lines = append(lines, fmt.Sprintf("Signing key: purpose=%s kid=%s status=retired", key.Purpose, crypto.SigningKeyID(retired)))
		}
		if key.Source == crypto.SigningKeySourceDerived && environment == "production" {
			lines = append(lines, fmt.Sprintf("Signing key for %s is derived from KEYVAULT_MASTER_KEY; production deployments should provision %s", key.Purpose, crypto.SigningKeyEnvVar(key.Purpose)))
		}
	}
	return lines
}

// startIssuerRevocationList builds and signs the first revocation list of this
// server's issuer before the server listens, and then keeps the list current
// from one goroutine (application.IssuerRevocationList.Run) until the returned
// function is called. The first build makes two reads of the database, each
// under the list's own deadline, so this call returns whether or not the
// database answers. A first build that fails is logged and does not stop the
// server: GET /.well-known/atp/revocations answers 503 until a list is held.
func startIssuerRevocationList(list *application.IssuerRevocationList) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := list.Sync(ctx); err != nil {
		log.Printf("Issuer revocation list: not built at startup: %v", err)
	} else if held := list.Held(); held != nil {
		log.Printf("Issuer revocation list: signed with %d entries, served at /.well-known/atp/revocations", held.Entries)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		list.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// mountAPIRoutes registers every route under /api/v1, in the order the server
// matches them. main calls it, and so does the strict-limiter route census in
// strict_rate_limit_routes_test.go, so the census runs the table that ships.
func mountAPIRoutes(app *fiber.App, h *Handlers, services *Services, jwtService *auth.JWTService, sdkTokenRepo domain.SDKTokenRepository, db *sql.DB) {
	// The session middleware mounted below records in this audit log, as
	// credential_mint_refused, a request it refuses at a credential route
	// (middleware.CredentialRoutes) because the access token's session was
	// revoked. Attached here, not in main, so the route census in
	// credential_route_refusal_census_test.go runs the wiring that ships.
	if services.Audit != nil {
		jwtService.SetAuditLogger(services.Audit)
	}

	// ⭐ SDK API routes.
	//
	// The paths themselves live in sdk_api_routes.go: one table, mounted here
	// and by the tests through the same registerSDKAPIRoutes call. Previously
	// the registration was inline in main and the integration tests
	// re-registered each handler at a path of their own choosing, so the suite
	// could not see a backend/SDK path mismatch: POST
	// /agents/:id/isolation-attestation, the path all three shipped SDKs emit,
	// 404'd in production with a green suite.
	//
	// SECURITY: two routes are registered on the bare app, above the group, and
	// are therefore NOT reached by the group's Ed25519/JWT middleware. That is
	// exactly how the verification write routes stayed unauthenticated from
	// 2025-11-06 until they were moved onto the group. sdkAPIRoute.Bare marks
	// them, and routes_gate_test.go requires each one to be enumerated there
	// with the in-handler control that justifies it.
	registerSDKAPIRoutes(app, sdkAPIDeps{
		BareMiddleware: middleware.RateLimitMiddleware(),
		GroupMiddleware: []fiber.Handler{
			middleware.PQCAgentMiddleware(services.Agent),           // Validates agent signatures (Ed25519, ML-DSA, or hybrid), passes through JWT
			middleware.AuthMiddleware(jwtService),                   // Fallback to JWT if no agent signature authenticated the request
			middleware.AgentActivityTouchMiddleware(services.Agent), // Touches agents.last_active on agent-authed responses (#167)
			middleware.RateLimitMiddleware(),
		},
		// Every /agents/ route in the table binds its agent parameter to the
		// authenticated agent; GET /agents/:identifier also admits the agent's
		// own name, read from the agent's own row.
		AgentNameResolver: agentNameResolver(services.Agent),
		Handlers: sdkAPIHandlers{
			CreateVerification:          h.Verification.CreateVerification,
			GetVerificationSDK:          h.Verification.GetVerificationSDK,
			SubmitVerificationResult:    h.Verification.SubmitVerificationResult,
			UpdateExecutionStatus:       h.Verification.UpdateExecutionStatus,
			GetAgentByIdentifier:        h.Agent.GetAgentByIdentifier,
			GrantCapability:             h.Capability.GrantCapability,
			RegisterCapability:          h.Capability.RegisterCapability,
			ListAgentCapabilityRequests: h.CapabilityRequest.ListAgentCapabilityRequests,
			CreateCapabilityRequest:     h.CapabilityRequest.CreateCapabilityRequest,
			CreateMCPServerForAgent:     h.MCP.CreateMCPServerForAgent,
			ListMCPServers:              h.MCP.ListMCPServers,
			GetMCPServerByName:          h.MCP.GetMCPServerByName,
			RecordMCPConnection:         h.MCPAttestation.RecordMCPConnection,
			RecordMCPUsageReport:        h.MCPAttestation.RecordMCPUsageReport,
			ReportDetection:             h.Detection.ReportDetection,
			Heartbeat:                   h.Lifecycle.Heartbeat,
			SubmitIsolationAttestation:  h.TrustScore.SubmitIsolationAttestation,
		},
	})

	// API v1 routes (JWT authenticated)
	v1 := app.Group("/api/v1")

	// Public DID resolver. Unauthenticated by design (AIP discovery), so it
	// carries the shared rate limiter on its own registration line, and the
	// handler resolves only verified agents: a pending registration answers
	// exactly as an unknown DID does, so the endpoint is not an oracle for
	// "registered but unverified".
	v1.Get("/did/*", middleware.RateLimitMiddleware(), h.AIP.ResolveDID)
	setupRoutes(v1, h, services, jwtService, sdkTokenRepo, db)
}

func setupRoutes(v1 fiber.Router, h *Handlers, services *Services, jwtService *auth.JWTService, sdkTokenRepo domain.SDKTokenRepository, db *sql.DB) {
	// SDK Token Tracking Middleware - Detects SDK registrations via X-SDK-Token header and User-Agent
	sdkTokenTrackingMiddleware := middleware.NewSDKTokenTrackingMiddleware(sdkTokenRepo)
	v1.Use(sdkTokenTrackingMiddleware.Handler()) // Apply to all API routes

	// Revocation list (public, rate-limited, cacheable, no auth required)
	// Registered inside the v1 group to avoid Fiber v3 beta route shadowing
	// when the /api/v1 group is registered with middleware on the app.
	v1.Get("/revocations", middleware.RateLimitMiddleware(), h.Lifecycle.GetRevocationList)

	// Workload enrolment (no sign-in, strictly rate-limited): the evidence is
	// the platform's token, checked against a stored rule's own key set, and
	// the proof of the key. Registered here for the same reason as above.
	v1.Post("/workload/enroll", middleware.StrictRateLimitMiddleware(), h.WorkloadEnrollment.Enroll)

	// Public routes (NO authentication required) - Self-registration API
	public := v1.Group("/public")
	public.Use(middleware.StrictRateLimitMiddleware())        // SECURITY: Strict rate limiting on public endpoints
	public.Use(middleware.OptionalAuthMiddleware(jwtService)) // Try to extract user from JWT if present
	// 🚀 ONE-LINE agent registration. Member or above, as POST /agents is: the
	// response carries the new agent's private key, so a viewer's token must
	// not mint one. A caller with no user token carries no role and is
	// answered 401 by the handler, as before.
	public.Post("/agents/register", middleware.MemberUnlessAnonymousMiddleware(), h.PublicAgent.Register)
	public.Post("/register", h.PublicRegistration.RegisterUser)                             // 🚀 User registration
	public.Get("/register/:requestId/status", h.PublicRegistration.CheckRegistrationStatus) // Check registration status
	public.Post("/login", h.PublicRegistration.Login)                                       // 🚀 Public login
	public.Post("/change-password", h.PublicRegistration.ChangePassword)                    // 🚀 Forced password change (enterprise security)
	public.Post("/forgot-password", h.PublicRegistration.ForgotPassword)                    // 🚀 Password reset request
	public.Post("/reset-password", h.PublicRegistration.ResetPassword)                      // 🚀 Password reset with token
	public.Post("/request-access", h.PublicRegistration.RequestAccess)                      // 🚀 Request platform access (no password required)

	// Onboarding bootstrap tokens. Middleware is attached per route, not with
	// Use(): the exchange route shares the path prefix, and a group Use() would
	// put the dashboard session check in front of it.
	registerBootstrapTokenRoutes(v1, bootstrapTokenRouteDeps{
		Authenticate:  middleware.AuthMiddleware(jwtService),
		RequireMember: middleware.MemberMiddleware(),
		MintLimit:     middleware.StrictRateLimitMiddleware(),
		RevokeLimit:   middleware.RateLimitMiddleware(),
		ExchangeLimit: middleware.StrictRateLimitMiddleware(),
		Mint:          h.BootstrapToken.Mint,
		Revoke:        h.BootstrapToken.Revoke,
		Exchange:      h.BootstrapToken.Exchange,
	})

	// Onboarding telemetry: event reports from the dashboard, and the
	// cross-organization baseline for platform admins.
	registerOnboardingTelemetryRoutes(v1, onboardingTelemetryRouteDeps{
		Authenticate:         middleware.AuthMiddleware(jwtService),
		RequirePlatformAdmin: middleware.PlatformAdminAllowlistMiddleware(application.IsPlatformAdmin),
		EventLimit:           middleware.RateLimitMiddleware(),
		MetricsLimit:         middleware.RateLimitMiddleware(),
		RecordEvent:          h.Onboarding.RecordEvent,
		Metrics:              h.Onboarding.GetBaseline,
	})

	// OAuth 2.0 token endpoint (RFC 6749 / RFC 7523 jwt-bearer grant)
	oauth := v1.Group("/oauth")
	oauth.Use(middleware.StrictRateLimitMiddleware())
	oauth.Post("/token", h.OAuthToken.HandleTokenRequest)

	// Device Authorization Grant (RFC 8628) for CLI login
	deviceAuth := v1.Group("/oauth/device")
	deviceAuth.Use(middleware.StrictRateLimitMiddleware())
	deviceAuth.Post("/code", h.DeviceAuth.RequestDeviceCode)
	deviceAuth.Post("/token", h.DeviceAuth.PollDeviceToken)
	deviceAuth.Get("/verify", h.DeviceAuth.GetDeviceVerification)

	// Device approval requires authentication (user must be logged in)
	deviceAuthProtected := v1.Group("/oauth/device")
	deviceAuthProtected.Use(middleware.AuthMiddleware(jwtService))
	deviceAuthProtected.Post("/approve", h.DeviceAuth.ApproveDevice)

	// Auth routes (no authentication required, strict rate limiting)
	auth := v1.Group("/auth")
	auth.Use(middleware.StrictRateLimitMiddleware()) // SECURITY: Strict rate limiting on auth endpoints
	auth.Post("/login/local", h.Auth.LocalLogin)     // Local email/password login
	auth.Post("/logout", h.Auth.Logout)
	auth.Post("/refresh", h.AuthRefresh.RefreshToken) // Refresh access token (with token rotation)
	// Sign-in through the organization's OIDC provider: the login route answers
	// the provider's authorization URL and the sealed flow, the callback route
	// takes the code and state the provider redirected the dashboard with and
	// answers a login pair. Registered before authProtected's Use(), which
	// would put the session check in front of them.
	auth.Post("/oidc/:organizationId/login", h.OIDCSignIn.StartSignIn)
	auth.Post("/oidc/callback", h.OIDCSignIn.CompleteSignIn)

	// Authenticated auth routes (authentication required)
	authProtected := v1.Group("/auth")
	authProtected.Use(middleware.AuthMiddleware(jwtService)) // Apply middleware using Use() instead of inline
	authProtected.Get("/me", h.Auth.Me)
	authProtected.Post("/change-password", h.Auth.ChangePassword)
	authProtected.Post("/sdk/recover", h.SDKTokenRecovery.RecoverRevokedToken) // SECURITY: Requires auth to prevent revocation bypass
	// Password again; the session's pair is rotated with a new auth_time. It
	// adds no limiter: the strict limiter of the /auth group above reaches it
	// (strictRateLimitedRoutes).
	authProtected.Post("/reauth", h.AuthReauth.Reauthenticate)
	// Password again; the account is deactivated at once and deleted by the
	// account deletion purge when due. The strict limiter of the /auth group
	// reaches it too.
	authProtected.Post("/delete-account", h.AccountDeletion.RequestDeletion)

	// Organization routes (authentication required)
	organizations := v1.Group("/organizations")
	organizations.Use(middleware.AuthMiddleware(jwtService))
	organizations.Get("/current", h.Auth.GetCurrentOrganization)

	// SDK routes (authentication required) - Download pre-configured SDK
	sdk := v1.Group("/sdk")
	sdk.Use(middleware.AuthMiddleware(jwtService))
	sdk.Get("/download", h.SDK.DownloadSDK) // Download Python SDK with embedded credentials

	// SDK Token Management routes (authentication required)
	sdkTokens := v1.Group("/users/me/sdk-tokens")
	sdkTokens.Use(middleware.AuthMiddleware(jwtService))
	sdkTokens.Get("/", h.SDKToken.ListUserTokens)             // List all SDK tokens
	sdkTokens.Get("/count", h.SDKToken.GetActiveTokenCount)   // Get active token count
	sdkTokens.Post("/:id/revoke", h.SDKToken.RevokeToken)     // Revoke specific token
	sdkTokens.Post("/revoke-all", h.SDKToken.RevokeAllTokens) // Revoke all tokens

	// Note: SDK API routes moved to app level (main.go line 159) to avoid middleware inheritance

	// ⭐ MCP Detection endpoints - Using DIFFERENT path to avoid agents group conflict
	// Path: /api/v1/detection/agents/:id/report (instead of /api/v1/agents/:id/detection/report)
	// ✅ FIX: Use JWT authentication for web UI access, API key for SDK programmatic access
	detection := v1.Group("/detection")
	detection.Use(middleware.PQCAgentMiddleware(services.Agent))           // ✅ Try Ed25519/ML-DSA/hybrid first (for SDK agents)
	detection.Use(middleware.AuthMiddleware(jwtService))                   // ✅ Fallback to JWT (for web UI)
	detection.Use(middleware.AgentActivityTouchMiddleware(services.Agent)) // Touches agents.last_active on agent-authed responses (#167)
	detection.Use(middleware.RateLimitMiddleware())
	// Every caller here that is not a user JWT is a signed agent, and an agent
	// may only report or read its own detections: :id is bound to it.
	detectionBound := bindAgentRoutes(detection)
	// The detection report is the agent's own: a user token of any role is
	// refused. The capability report changes what the agent is recorded as
	// able to do, so a user needs member or above.
	detectionBound.Post("/agents/:id/report", middleware.AgentOnlyMiddleware(), h.Detection.ReportDetection)
	detectionBound.Get("/agents/:id/status", h.Detection.GetDetectionStatus) // ✅ Now accessible from web UI with JWT
	// ⭐ Agent Capability Detection endpoints - Report detected agent capabilities
	detectionBound.Post("/agents/:id/capabilities/report", middleware.MemberOrAgentMiddleware(), h.Detection.ReportCapabilities)
	detectionBound.Get("/agents/:id/capabilities/latest", h.Detection.GetLatestCapabilityReport) // ✅ Fetch latest capability report

	// Agents routes - All other agent endpoints with quad authentication (ATC, API key, Ed25519, or JWT)
	agents := v1.Group("/agents")
	agents.Use(middleware.ATCAuthMiddleware(services.Secrets.ATCVerifier()))                         // ✅ ATC first (for DECIMA agents, Phase 7)
	agents.Use(middleware.OptionalAPIKeyMiddleware(db))                                              // ✅ Try API key (for dashboard-generated keys)
	agents.Use(middleware.PQCAgentMiddleware(services.Agent))                                        // ✅ Then try Ed25519/ML-DSA/hybrid (for SDK agents)
	agents.Use(middleware.ServicePrincipalMiddleware(jwtService, repository.NewAgentRepository(db))) // ✅ Then OAuth (RFC 7523) service tokens; sets no role, gates on agents.status
	agents.Use(middleware.AuthMiddleware(jwtService))                                                // ✅ Fallback to JWT (for web UI)
	agents.Use(middleware.AgentActivityTouchMiddleware(services.Agent))                              // Touches agents.last_active on agent-authed responses (#167)
	agents.Use(middleware.RateLimitMiddleware())
	// Routes under /:id are held, not bound: an agent credential naming another
	// agent's ID is still served, and recorded on its api_calls row, until the
	// per-route count decides whether each route is bound or an exception.
	agentsHeld := holdAgentRoutes(agents)
	// A route added after the hold binds :id to the authenticated agent from
	// the start: it has no earlier caller whose requests the binding changes.
	// The runtime routes (verify-capability, log-capability, authorize) are
	// bound too: what they write counts against the agent the path names.
	agentsBound := bindAgentRoutes(agents)
	agents.Get("/", h.Agent.ListAgents)
	agents.Post("/bulk-status", h.Lifecycle.BulkStatus)                          // Bulk agent status lookup
	agents.Post("/", middleware.MemberOrAPIKeyMiddleware(), h.Agent.CreateAgent) // machine API keys (org-scoped) OR member+ JWT; other routes stay MemberMiddleware (JWT-only)
	// The challenge an agent signs to show it holds its key; open to the callers of POST /.
	agents.Post("/registration-challenges", middleware.MemberOrAPIKeyMiddleware(), h.RegChallenge.Issue)
	agentsHeld.Get("/:id", h.Agent.GetAgent)
	// Member+ JWT, OR a service principal acting on ITSELF. The TypeScript SDK's
	// updateAgent() calls this with its OAuth token; before the service-token fix
	// that worked only because MemberMiddleware admitted role="service". The
	// self-scope check keeps the SDK working while making a sibling agent
	// unreachable by construction. See middleware/service_principal.go.
	agentsHeld.Put("/:id", middleware.MemberOrSelfServiceMiddleware(), h.Agent.UpdateAgent)
	agentsHeld.Delete("/:id", middleware.ManagerMiddleware(), h.Agent.DeleteAgent)
	agentsHeld.Post("/:id/verify", middleware.ManagerMiddleware(), h.Agent.VerifyAgent)
	// The AIP section 5.1 exchange: a relying party asks for a challenge, the agent
	// signs it, and the relying party sends both back to be checked.
	agentsBound.Post("/:id/challenge", h.IdentityChallenge.Issue)
	agentsBound.Post("/:id/challenge/verify", h.IdentityChallenge.Verify)
	// Agent lifecycle management endpoints
	agentsHeld.Post("/:id/suspend", middleware.ManagerMiddleware(), h.Agent.SuspendAgent)
	agentsHeld.Post("/:id/reactivate", middleware.ManagerMiddleware(), h.Agent.ReactivateAgent)
	agentsHeld.Post("/:id/revoke", middleware.ManagerMiddleware(), h.Agent.RevokeAgent)
	agentsHeld.Post("/:id/rotate-credentials", middleware.MemberMiddleware(), h.Agent.RotateCredentials)
	agentsHeld.Put("/:id/keys", middleware.MemberMiddleware(), h.Agent.UpdateAgentKeys) // SDK key registration
	// Runtime verification endpoints - CORE functionality. Bound: a denied
	// verify-capability writes a violation against the agent the path names
	// and lowers its trust score, so an agent credential may name only itself,
	// and a user needs member or above.
	agentsBound.Post("/:id/verify-capability", middleware.MemberOrAgentMiddleware(), h.Agent.VerifyCapability)
	agentsBound.Post("/:id/log-capability/:audit_id", middleware.MemberOrAgentMiddleware(), h.Agent.LogCapabilityResult)
	// Fine-Grained Authorization (5-step decision flow with OTel span tree)
	agentsBound.Post("/:id/authorize", middleware.MemberOrAgentMiddleware(), h.Authorize.Authorize)
	// Agent Trust Credential issuance - computes the behavioral score and delegates
	// signing + transparency-log recording to the Registry (Certificate Authority)
	agentsHeld.Post("/:id/atc", middleware.ManagerMiddleware(), h.ATCIssuance.IssueATC)
	// SDK download endpoint - Download Python/Node.js/Go SDK with embedded credentials.
	// Returns agent private key material, so it is member+ (JWT) only — consistent with
	// rotate-credentials / keys / pqc-key. MemberMiddleware rejects bare API keys (no role).
	agentsHeld.Get("/:id/sdk", middleware.MemberMiddleware(), h.Agent.DownloadSDK)
	// Credentials endpoint - Get raw Ed25519 public/private keys for manual integration.
	// Returns the decrypted private key, so it is member+ (JWT) only — same rationale as above.
	agentsHeld.Get("/:id/credentials", middleware.MemberMiddleware(), h.Agent.GetCredentials)
	// MCP Server relationship management - "talks_to" endpoints
	agentsHeld.Get("/:id/mcp-servers", h.Agent.GetAgentMCPServers)                                                 // ✅ Dashboard: Get MCP servers from talks_to field
	agentsHeld.Put("/:id/mcp-servers", middleware.MemberMiddleware(), h.Agent.AddMCPServersToAgent)                // Add MCP servers (bulk)
	agentsHeld.Delete("/:id/mcp-servers/:mcp_id", middleware.MemberMiddleware(), h.Agent.RemoveMCPServerFromAgent) // Remove single MCP
	// Attestation revocation for supply chain security (when agent key is compromised)
	agentsHeld.Post("/:id/attestations/revoke-all", middleware.ManagerMiddleware(), h.MCPAttestation.RevokeAllAttestationsByAgent) // 🔴 Revoke ALL attestations by this agent
	agentsHeld.Post("/:id/mcp-servers/detect", middleware.MemberMiddleware(), h.Agent.DetectAndMapMCPServers)                      // Auto-detect MCPs from config
	// Trust Score management - RESTful endpoints under /agents/:id/trust-score/*
	agentsHeld.Get("/:id/trust-score", h.Agent.GetAgentTrustScore)                                                      // Get current trust score
	agentsHeld.Get("/:id/trust-score/history", h.Agent.GetAgentTrustScoreHistory)                                       // Get trust score history
	agentsHeld.Put("/:id/trust-score", middleware.AdminMiddleware(), h.Agent.UpdateAgentTrustScore)                     // Manually update score (admin)
	agentsHeld.Post("/:id/trust-score/recalculate", middleware.ManagerMiddleware(), h.Agent.RecalculateAgentTrustScore) // Recalculate score
	agentsBound.Get("/:id/feedback", h.TrustScore.GetUserFeedback)                                                      // Counts and average of the agent's user ratings (no comments, no raters)
	// Agent-specific alerts endpoint
	agentsHeld.Get("/:id/alerts", h.Agent.GetAgentAlerts) // Get alerts for this agent (trust score drops, security events, etc.)
	// Agent security endpoints - Key vault and audit logs per agent
	agentsHeld.Get("/:id/key-vault", h.Agent.GetAgentKeyVault)   // Get agent's key vault info (public key, expiration, rotation status)
	agentsHeld.Get("/:id/audit-logs", h.Agent.GetAgentAuditLogs) // Get audit logs for specific agent (with pagination)
	agentsHeld.Get("/:id/activity", h.Agent.GetAgentActivity)    // Get actions PERFORMED BY the agent (attestations, verifications)
	// Post-Quantum Cryptography (PQC) endpoints
	agentsHeld.Get("/:id/pqc-key", h.Agent.GetPQCKeyVault)                                    // Get agent's PQC key vault info
	agentsHeld.Post("/:id/pqc-key", middleware.MemberMiddleware(), h.Agent.RegisterPQCKey)    // Register PQC public key
	agentsHeld.Put("/:id/pqc-key", middleware.MemberMiddleware(), h.Agent.RotatePQCKey)       // Rotate PQC key
	agentsHeld.Post("/:id/hybrid-mode", middleware.MemberMiddleware(), h.Agent.SetHybridMode) // Enable/disable hybrid mode

	// Cryptographic algorithms info (public)
	crypto := v1.Group("/crypto")
	crypto.Get("/algorithms", h.Agent.GetSupportedAlgorithms) // List supported algorithms (Ed25519, ML-DSA, hybrid)

	// API keys routes (authentication required)
	apiKeys := v1.Group("/api-keys")
	apiKeys.Use(middleware.AuthMiddleware(jwtService))
	apiKeys.Use(middleware.RateLimitMiddleware())
	apiKeys.Get("/", h.APIKey.ListAPIKeys)
	apiKeys.Post("/", middleware.MemberMiddleware(), h.APIKey.CreateAPIKey)
	apiKeys.Patch("/:id/disable", middleware.MemberMiddleware(), h.APIKey.DisableAPIKey)
	apiKeys.Delete("/:id", middleware.MemberMiddleware(), h.APIKey.DeleteAPIKey)

	// Trust score routes (authentication required)
	trust := v1.Group("/trust-score")
	trust.Use(middleware.AuthMiddleware(jwtService))
	trust.Post("/calculate/:id", middleware.ManagerMiddleware(), h.TrustScore.CalculateTrustScore)
	trust.Get("/agents/:id", h.TrustScore.GetTrustScore)
	trust.Get("/agents/:id/breakdown", h.TrustScore.GetTrustScoreBreakdown) // Detailed breakdown with weights and contributions
	trust.Get("/agents/:id/history", h.TrustScore.GetTrustScoreHistory)
	trust.Post("/agents/:id/feedback", middleware.MemberMiddleware(), h.TrustScore.SubmitUserFeedback) // Submit a 1-5 user rating (feeds the user feedback trust factor)

	// Remediation tracking (public, rate-limited, no auth -- receives reports from agentpwn and HMA)
	remediation := v1.Group("/remediation")
	remediation.Use(middleware.RateLimitMiddleware())
	remediation.Post("/track", h.Remediation.RecordFinding)
	remediation.Post("/remediated", h.Remediation.RecordRemediation)
	remediation.Get("/stats", h.Remediation.GetStats)
	remediation.Get("/recent", h.Remediation.ListRecent)

	// Secrets management routes
	// POST /resolve uses ATCAuthMiddleware -> PQCAgentMiddleware (agent auth), all others use JWT
	secretsResolve := v1.Group("/secrets")
	secretsResolve.Use(middleware.ATCAuthMiddleware(services.Secrets.ATCVerifier()))
	secretsResolve.Use(middleware.PQCAgentMiddleware(services.Agent))
	secretsResolve.Use(middleware.RateLimitMiddleware())
	secretsResolve.Post("/resolve", h.Secrets.ResolveCredential)

	secretsMgmt := v1.Group("/secrets")
	secretsMgmt.Use(middleware.AuthMiddleware(jwtService))
	secretsMgmt.Use(middleware.RateLimitMiddleware())
	secretsMgmt.Post("/namespaces", middleware.MemberMiddleware(), h.Secrets.CreateNamespace)
	secretsMgmt.Get("/namespaces", h.Secrets.ListNamespaces)
	secretsMgmt.Get("/namespaces/:id", h.Secrets.GetNamespace)
	secretsMgmt.Delete("/namespaces/:id", middleware.MemberMiddleware(), h.Secrets.DeleteNamespace)
	secretsMgmt.Post("/namespaces/:id/credentials", middleware.MemberMiddleware(), h.Secrets.StoreCredential)
	secretsMgmt.Post("/namespaces/:id/rotate", middleware.MemberMiddleware(), h.Secrets.RotateCredential)
	secretsMgmt.Get("/audit", h.Secrets.GetAuditLog)

	// Admin routes (admin only)
	admin := v1.Group("/admin")
	admin.Use(middleware.AuthMiddleware(jwtService))
	admin.Use(middleware.AdminMiddleware())
	admin.Use(middleware.RateLimitMiddleware())

	// User management
	admin.Get("/users", h.Admin.ListUsers)
	admin.Get("/users/pending", h.Admin.GetPendingUsers)
	admin.Post("/users/:id/approve", h.Admin.ApproveUser)
	admin.Post("/users/:id/reject", h.Admin.RejectUser)
	admin.Put("/users/:id/role", h.Admin.UpdateUserRole)

	// User lifecycle management (soft delete and hard delete)
	admin.Post("/users/:id/deactivate", h.Admin.DeactivateUser) // Soft delete - sets deleted_at
	admin.Post("/users/:id/activate", h.Admin.ActivateUser)     // Reactivate - clears deleted_at
	admin.Delete("/users/:id", h.Admin.PermanentlyDeleteUser)   // Hard delete - removes from database

	// Registration request management. An admin lists and decides the requests
	// of its own organization; a request with no organization is a platform
	// admin's, or the only organization's (application.MayReviewUnassignedRequests).
	admin.Get("/registration-requests", h.Admin.ListRegistrationRequests)
	admin.Post("/registration-requests/:id/approve", h.Admin.ApproveRegistrationRequest)
	admin.Post("/registration-requests/:id/reject", h.Admin.RejectRegistrationRequest)

	// Organization settings (read-only - no SSO auto-approve in Community)
	admin.Get("/organization/settings", h.Admin.GetOrganizationSettings)

	// Enforcement settings (Security → Enforcement Mode)
	admin.Get("/enforcement-settings", h.Admin.GetEnforcementSettings)
	admin.Put("/enforcement-settings", h.Admin.UpdateEnforcementSettings)

	// The organization's OIDC sign-in provider (issuer, client id, client secret)
	admin.Get("/oidc-sign-in", h.OIDCSignIn.GetConfiguration)
	admin.Put("/oidc-sign-in", h.OIDCSignIn.PutConfiguration)
	admin.Delete("/oidc-sign-in", h.OIDCSignIn.DeleteConfiguration)

	// The organization's workload enrolment rules: which outside issuers' tokens can enrol an agent
	admin.Get("/workload-enrollment-rules", h.WorkloadEnrollmentRules.ListRules)
	admin.Post("/workload-enrollment-rules", h.WorkloadEnrollmentRules.CreateRule)
	admin.Post("/workload-enrollment-rules/:id/disable", h.WorkloadEnrollmentRules.DisableRule)
	admin.Delete("/workload-enrollment-rules/:id", h.WorkloadEnrollmentRules.DeleteRule)

	// Audit logs
	admin.Get("/audit-logs", h.Admin.GetAuditLogs)
	admin.Get("/audit-logs/export", h.Admin.ExportAuditLogs)
	admin.Get("/audit-logs/chain/head", h.AuditChain.GetChainHead)
	admin.Get("/audit-logs/:id", h.Admin.GetAuditLogByID)

	// Alerts
	admin.Get("/alerts", h.Admin.GetAlerts)
	admin.Get("/alerts/unacknowledged/count", h.Admin.GetUnacknowledgedAlertCount)
	admin.Post("/alerts/bulk-acknowledge", h.Admin.BulkAcknowledgeAlerts)
	admin.Post("/alerts/:id/acknowledge", h.Admin.AcknowledgeAlert)
	admin.Post("/alerts/:id/resolve", h.Admin.ResolveAlert)

	// Dashboard stats
	admin.Get("/dashboard/stats", h.Admin.GetDashboardStats)

	// Security Policy Management routes (admin only)
	admin.Get("/security-policies", h.SecurityPolicy.ListPolicies)
	admin.Get("/security-policies/:id", h.SecurityPolicy.GetPolicy)
	admin.Post("/security-policies", h.SecurityPolicy.CreatePolicy)
	admin.Put("/security-policies/:id", h.SecurityPolicy.UpdatePolicy)
	admin.Delete("/security-policies/:id", h.SecurityPolicy.DeletePolicy)
	admin.Patch("/security-policies/:id/toggle", h.SecurityPolicy.TogglePolicy)

	// Capability Request Management routes (admin only)
	admin.Get("/capability-requests", h.CapabilityRequest.ListCapabilityRequests)
	admin.Get("/capability-requests/:id", h.CapabilityRequest.GetCapabilityRequest)
	admin.Post("/capability-requests/:id/approve", h.CapabilityRequest.ApproveCapabilityRequest)
	admin.Post("/capability-requests/:id/reject", h.CapabilityRequest.RejectCapabilityRequest)

	// Verification Approval Management routes (admin only - for require_approval decorator)
	admin.Get("/verifications/pending", h.Verification.ListPendingVerifications)
	admin.Post("/verifications/:id/approve", h.Verification.ApproveVerification)
	admin.Post("/verifications/:id/deny", h.Verification.DenyVerification)

	// Registry Bridge (admin only - manual trigger for OpenA2A Registry contribution)
	admin.Post("/registry-bridge/push", h.RegistryBridge.TriggerPush)
	// An organization's own opt-in to the Registry bridge. The bridge sends for
	// an organization only when it runs and this setting is on.
	admin.Put("/registry-contribution", h.Admin.UpdateRegistryContribution)

	// Compliance routes (admin only)
	// SOC 2 and HIPAA compliance features
	compliance := v1.Group("/compliance")
	compliance.Use(middleware.AuthMiddleware(jwtService))
	compliance.Use(middleware.AdminMiddleware())
	compliance.Use(middleware.RateLimitMiddleware())
	compliance.Get("/status", h.Compliance.GetComplianceStatus)
	compliance.Get("/metrics", h.Compliance.GetComplianceMetrics)
	compliance.Get("/audit-log/access-review", h.Compliance.GetAccessReview)
	compliance.Get("/access-review", h.Compliance.GetAccessReview)
	compliance.Post("/check", h.Compliance.RunComplianceCheck)
	compliance.Get("/export", h.Compliance.ExportComplianceReport) // Export compliance report (CSV/JSON)
	// Compliance score trending - track scores over time
	compliance.Get("/trending", h.Compliance.GetComplianceTrending)     // Get compliance score history
	compliance.Post("/snapshot", h.Compliance.RecordComplianceSnapshot) // Record point-in-time compliance score
	// Evidence collection for auditors
	compliance.Get("/evidence", h.Compliance.ListEvidence)                         // List collected evidence
	compliance.Post("/evidence/collect", h.Compliance.CollectEvidence)             // Collect evidence for a check
	compliance.Get("/evidence/check/:checkName", h.Compliance.GetEvidenceForCheck) // Get evidence for specific check

	// MCP Server routes (authentication required)
	// ✅ Agent Attestation endpoints - Revolutionary zero-effort MCP verification
	// CRITICAL: These MUST be registered BEFORE JWT-protected routes to avoid middleware conflicts
	// These endpoints use Ed25519 authentication (agent-to-backend) instead of JWT (user-to-backend)
	mcpServersAgentAuth := v1.Group("/mcp-servers")
	mcpServersAgentAuth.Use(middleware.PQCAgentMiddleware(services.Agent))           // PQC signature verification (Ed25519, ML-DSA, or hybrid)
	mcpServersAgentAuth.Use(middleware.AgentActivityTouchMiddleware(services.Agent)) // Touches agents.last_active on agent-authed responses (#167)
	mcpServersAgentAuth.Use(middleware.RateLimitMiddleware())
	// PQCAgentMiddleware passes on a request it did not authenticate (one with an
	// Authorization header, or without X-Agent-ID or X-Timestamp); AuthMiddleware answers
	// it on these two routes. A request PQCAgentMiddleware authenticated, signed with
	// Ed25519, ML-DSA or both, goes on to the handler. The guard is set per route because
	// the JWT group below shares the /mcp-servers prefix, and a Use here would run it a
	// second time on every request to that group.
	mcpServersAgentAuth.Get("/:id/challenge", middleware.AuthMiddlewareUnlessAgentSigned(jwtService), h.MCPAttestation.GetAttestationChallenge) // 🔐 Get challenge for proof of key possession (MUST be called before /attest)
	mcpServersAgentAuth.Post("/:id/attest", middleware.AuthMiddlewareUnlessAgentSigned(jwtService), h.MCPAttestation.AttestMCP)                 // ✅ Submit agent attestation (Ed25519 signed, with challenge)
	// A dashboard request carries a bearer token, which the agent middleware above does not
	// authenticate; it continues to the same path in the JWT group below.
	mcpServersAgentAuth.Get("/:id/attestations", middleware.DeferBearerRequests(h.MCPAttestation.GetMCPAttestations)) // ✅ Get all attestations for this MCP
	// NOTE: /:id/agents moved to JWT-authenticated mcpServers group to fix route conflict
	// The Ed25519 middleware's c.Next() was forwarding JWT requests to wrong handler

	// Standard MCP Server management endpoints - Use JWT authentication (user-to-backend)
	mcpServers := v1.Group("/mcp-servers")
	mcpServers.Use(middleware.AuthMiddleware(jwtService))
	mcpServers.Use(middleware.RateLimitMiddleware())
	mcpServers.Get("/", h.MCP.ListMCPServers)
	mcpServers.Get("/graph", h.MCPGraph.GetConnectionGraph)         // ✅ MCP-Agent network graph (must be before /:id routes)
	mcpServers.Get("/discovered", h.MCPDiscovery.GetDiscoveredMCPs) // ✅ MCP Discovery dashboard (must be before /:id routes)
	mcpServers.Get("/by-name", h.MCP.GetMCPServerByName)            // ✅ Get MCP by name (for SDK capability caching)
	mcpServers.Post("/", middleware.MemberMiddleware(), h.MCP.CreateMCPServer)
	mcpServers.Get("/:id", h.MCP.GetMCPServer)
	mcpServers.Put("/:id", middleware.MemberMiddleware(), h.MCP.UpdateMCPServer)
	mcpServers.Delete("/:id", middleware.ManagerMiddleware(), h.MCP.DeleteMCPServer)
	mcpServers.Post("/:id/verify", middleware.ManagerMiddleware(), h.MCP.VerifyMCPServer)
	mcpServers.Post("/:id/keys", middleware.MemberMiddleware(), h.MCP.AddPublicKey)
	mcpServers.Get("/:id/verification-status", h.MCP.GetVerificationStatus)
	mcpServers.Get("/:id/capabilities", h.MCP.GetMCPServerCapabilities)                                    // ✅ Get detected capabilities
	mcpServers.Post("/:id/detect-capabilities", middleware.MemberMiddleware(), h.MCP.DetectCapabilities)   // ✅ Manually trigger capability detection
	mcpServers.Get("/:id/verification-events", h.MCP.GetMCPVerificationEvents)                             // ✅ Get verification events for MCP server
	mcpServers.Get("/:id/consensus-status", h.MCPAttestation.GetConsensusStatus)                           // 🔐 Multi-agent consensus status for verification
	mcpServers.Post("/:id/manual-attest", middleware.MemberMiddleware(), h.MCPAttestation.ManualAttestMCP) // ✅ Manual attestation (non-SDK users)
	mcpServers.Get("/:id/agents", h.MCP.GetMCPServerAgents)                                                // ✅ Dashboard: Get agents with this MCP in talks_to field
	mcpServers.Get("/:id/attestations", h.MCPAttestation.GetMCPAttestations)                               // Dashboard: attestations for this MCP server (agents use the route above)
	// Runtime verification endpoint - CORE functionality
	mcpServers.Post("/:id/verify-capability", middleware.MemberMiddleware(), h.MCP.VerifyMCPCapability)
	mcpServers.Get("/:id/connections", h.MCPGraph.GetMCPServerConnections) // ✅ Get connection graph for specific MCP server
	mcpServers.Get("/:id/audit-logs", h.MCP.GetMCPServerAuditLogs)         // ✅ Get audit logs for specific MCP server

	// Attestation management routes (authentication required)
	// 🔴 Supply chain security: Revoke attestations when agent keys are compromised
	attestations := v1.Group("/attestations")
	attestations.Use(middleware.AuthMiddleware(jwtService))
	attestations.Use(middleware.RateLimitMiddleware())
	attestations.Post("/:attestation_id/revoke", middleware.ManagerMiddleware(), h.MCPAttestation.RevokeAttestation) // 🔴 Revoke single attestation

	// ⭐ Supply Chain Analytics routes (authentication required)
	// Dashboard for MCP supply chain visibility: connections, attestations, trends
	supplyChain := v1.Group("/supply-chain")
	supplyChain.Use(middleware.AuthMiddleware(jwtService))
	supplyChain.Use(middleware.RateLimitMiddleware())
	supplyChain.Get("/analytics", h.SupplyChain.GetSupplyChainAnalytics)     // 📊 Full supply chain dashboard data
	supplyChain.Get("/drift-alerts", h.SupplyChain.GetCapabilityDriftAlerts) // 🔔 Capability drift detection alerts

	// Security routes (admin/manager)
	security := v1.Group("/security")
	security.Use(middleware.AuthMiddleware(jwtService))
	security.Use(middleware.ManagerMiddleware())
	security.Use(middleware.RateLimitMiddleware())
	security.Get("/dashboard", h.Security.GetSecurityDashboard)
	security.Get("/alerts", h.Security.ListSecurityAlerts)
	security.Get("/threats", h.Security.GetThreats)
	security.Get("/anomalies", h.Security.GetAnomalies)
	security.Get("/metrics", h.Security.GetSecurityMetrics)
	security.Get("/violations", h.Security.GetViolations)

	// Analytics routes (authentication required)
	analytics := v1.Group("/analytics")
	analytics.Use(middleware.AuthMiddleware(jwtService))
	analytics.Use(middleware.RateLimitMiddleware())
	analytics.Get("/dashboard", h.Analytics.GetDashboardStats) // Viewer-accessible dashboard stats
	analytics.Get("/usage", h.Analytics.GetUsageStatistics)
	analytics.Get("/activity", h.Analytics.GetActivitySummary)
	analytics.Get("/trends", h.Analytics.GetTrustScoreTrends)
	analytics.Get("/verification-activity", h.Analytics.GetVerificationActivity) // New endpoint for chart
	analytics.Get("/agents/activity", h.Analytics.GetAgentActivity)

	// Webhook routes (authentication required)
	webhooks := v1.Group("/webhooks")
	webhooks.Use(middleware.AuthMiddleware(jwtService))
	webhooks.Use(middleware.RateLimitMiddleware())
	webhooks.Post("/", middleware.MemberMiddleware(), h.Webhook.CreateWebhook)
	webhooks.Get("/", h.Webhook.ListWebhooks)
	webhooks.Get("/:id", h.Webhook.GetWebhook)
	webhooks.Put("/:id", middleware.MemberMiddleware(), h.Webhook.UpdateWebhook) // Update webhook
	webhooks.Delete("/:id", middleware.MemberMiddleware(), h.Webhook.DeleteWebhook)
	webhooks.Post("/:id/rotate-secret", middleware.MemberMiddleware(), h.Webhook.RotateWebhookSecret)
	webhooks.Post("/:id/test", middleware.MemberMiddleware(), h.Webhook.TestWebhook) // Test webhook endpoint; it sends a request out, so member or above

	// Alert channels: an organization's alerts sent to Slack and PagerDuty.
	// Any member of the organization reads them; changing one, or sending a
	// test message out through it, needs member or above.
	alertChannels := v1.Group("/alert-channels")
	alertChannels.Use(middleware.AuthMiddleware(jwtService))
	alertChannels.Use(middleware.RateLimitMiddleware())
	alertChannels.Post("/", middleware.MemberMiddleware(), h.AlertChannel.CreateAlertChannel)
	alertChannels.Get("/", h.AlertChannel.ListAlertChannels)
	alertChannels.Get("/:id", h.AlertChannel.GetAlertChannel)
	alertChannels.Put("/:id", middleware.MemberMiddleware(), h.AlertChannel.UpdateAlertChannel)
	alertChannels.Delete("/:id", middleware.MemberMiddleware(), h.AlertChannel.DeleteAlertChannel)
	alertChannels.Post("/:id/test", middleware.MemberMiddleware(), h.AlertChannel.TestAlertChannel)

	// Privileged access management: the capability tier registry, approval
	// requests for SUPER_PRIVILEGED capabilities, break-glass declarations and
	// certification campaigns of the caller's organization. The role each
	// route needs is in registerPAMRoutes. Mounted only when the server has a
	// PAM handler, which it builds with PAM_ENABLED=true.
	if h.PAM != nil {
		registerPAMRoutes(v1, pamRouteDeps{
			Authenticate:                middleware.AuthMiddleware(jwtService),
			Limit:                       middleware.RateLimitMiddleware(),
			RequireMember:               middleware.MemberMiddleware(),
			RequireManager:              middleware.ManagerMiddleware(),
			RequireAdmin:                middleware.AdminMiddleware(),
			ListTiers:                   h.PAM.ListTiers,
			RequestApproval:             h.PAM.RequestApproval,
			ListApprovals:               h.PAM.ListApprovals,
			GetApproval:                 h.PAM.GetApproval,
			DecideApproval:              h.PAM.DecideApproval,
			DeclareEmergency:            h.PAM.DeclareEmergency,
			ListEmergencies:             h.PAM.ListEmergencies,
			ExtendEmergency:             h.PAM.ExtendEmergency,
			RevokeEmergency:             h.PAM.RevokeEmergency,
			CreateCampaign:              h.PAM.CreateCampaign,
			ListCampaigns:               h.PAM.ListCampaigns,
			RecordCertificationDecision: h.PAM.RecordCertificationDecision,
			ListCertificationDecisions:  h.PAM.ListCertificationDecisions,
		})
	}

	// Verification routes (authentication required) - Agent action verification
	verifications := v1.Group("/verifications")
	verifications.Use(middleware.AuthMiddleware(jwtService))
	verifications.Use(middleware.RateLimitMiddleware())
	verifications.Post("/", h.Verification.CreateVerification) // Request verification for agent action
	verifications.Get("/:id", h.Verification.GetVerification)  // Get verification status by ID
	// REMOVED: `verifications.Post("/:id/result", ...)`. This mount authenticated a
	// JWT user but the handler had no ownership check, so any authenticated user of
	// any organization could rewrite any verification by UUID. It is deleted rather
	// than org-scoped: SubmitVerificationResult now refuses every caller, so an
	// org-scoped mount would authenticate a manager in order to refuse them. It had
	// no caller — apps/web referenced it only in lib/api-documentation.ts, which
	// published a `roleRequired: "manager"` contract the handler never implemented;
	// that entry is removed with it. The live approval path is the admin group.

	// Verification Event routes (authentication required) - Real-time monitoring
	mountVerificationEventRoutes(v1, h.VerificationEvent, jwtService)

	// Tag routes (authentication required)
	tags := v1.Group("/tags")
	tags.Use(middleware.AuthMiddleware(jwtService))
	tags.Use(middleware.RateLimitMiddleware())
	tags.Get("/", h.Tag.GetTags)
	tags.Post("/", middleware.MemberMiddleware(), h.Tag.CreateTag)
	tags.Put("/:id", middleware.MemberMiddleware(), h.Tag.UpdateTag)
	tags.Get("/popular", h.Tag.GetPopularTags)
	tags.Get("/search", h.Tag.SearchTags)
	tags.Delete("/:id", middleware.ManagerMiddleware(), h.Tag.DeleteTag)

	// Agent tag routes (under /agents/:id/tags)
	agentsHeld.Get("/:id/tags", h.Tag.GetAgentTags)
	agentsHeld.Post("/:id/tags", middleware.MemberMiddleware(), h.Tag.AddTagsToAgent)
	agentsHeld.Delete("/:id/tags/:tagId", middleware.MemberMiddleware(), h.Tag.RemoveTagFromAgent)
	agentsHeld.Get("/:id/tags/suggestions", h.Tag.SuggestTagsForAgent)

	// Agent capability routes (under /agents/:id/capabilities)
	agentsHeld.Get("/:id/capabilities", h.Capability.GetAgentCapabilities)
	agentsHeld.Post("/:id/capabilities", middleware.ManagerMiddleware(), h.Capability.GrantCapability)
	agentsHeld.Delete("/:id/capabilities/:capabilityId", middleware.ManagerMiddleware(), h.Capability.RevokeCapability)
	agentsHeld.Put("/:id/capabilities/:capabilityId/honeytoken", middleware.ManagerMiddleware(), h.Capability.MarkHoneytoken) // issue #293: operator marks/unmarks a granted capability as a honeytoken decoy

	// Agent violation routes (under /agents/:id/violations)
	agentsHeld.Get("/:id/violations", h.Capability.GetViolationsByAgent)

	// Capabilities routes (authentication required) - List all available capability types
	capabilities := v1.Group("/capabilities")
	capabilities.Use(middleware.AuthMiddleware(jwtService))
	capabilities.Get("/", h.Capability.ListCapabilities)

	// Capability Request routes (authentication required)
	capabilityRequests := v1.Group("/capability-requests")
	capabilityRequests.Use(middleware.AuthMiddleware(jwtService))
	capabilityRequests.Use(middleware.RateLimitMiddleware())

	// MCP server tag routes (under /mcp-servers/:id/tags)
	mcpServers.Get("/:id/tags", h.Tag.GetMCPServerTags)
	mcpServers.Post("/:id/tags", middleware.MemberMiddleware(), h.Tag.AddTagsToMCPServer)
	mcpServers.Delete("/:id/tags/:tagId", middleware.MemberMiddleware(), h.Tag.RemoveTagFromMCPServer)
	mcpServers.Get("/:id/tags/suggestions", h.Tag.SuggestTagsForMCPServer)

	// ============================================================================
	// A2A (Agent-to-Agent) Protocol Routes
	// Google A2A protocol implementation with AIM security enhancements
	// ============================================================================

	// A2A signature verification (no auth - validates incoming A2A requests)
	mountA2AVerifyRoute(v1, h.A2A.VerifyRequest)

	// A check of one credential another party issued (member or API key)
	mountCredentialVerifyRoute(v1, db, jwtService, h.CredentialVerify.Verify)

	// A2A routes (multi-auth: API key, agent signature, or JWT)
	a2a := v1.Group("/a2a")
	a2a.Use(middleware.OptionalAPIKeyMiddleware(db))
	a2a.Use(middleware.PQCAgentMiddleware(services.Agent))
	a2a.Use(middleware.AuthMiddleware(jwtService))
	a2a.Use(middleware.RateLimitMiddleware())

	// Writes under /agents/:id, and the /cards/:id aliases of the card writes,
	// bind :id to the authenticated agent: an agent may not register, refresh,
	// sign or compute for another agent. A user JWT caller is unaffected. The
	// reads stay open to peers for discovery.
	a2aBound := bindAgentRoutes(a2a)
	// The reads are held: an agent credential naming another agent is served
	// and recorded until the per-route count decides which are admitted
	// exceptions for peer discovery and which are bound.
	a2aHeld := holdAgentRoutes(a2a)
	// The writes an agent makes for itself and a user makes for an agent of
	// the organization carry MemberOrAgentMiddleware: a user needs member or
	// above, and an agent credential, which carries no role, is admitted and
	// then held to its own ID, by the path binding on /agents/:id/sign and
	// by the handler (middleware.BindAgentID) where the acting agent comes
	// from the body or from the row the request names. The three /cards
	// aliases of the card writes carry it too: they ask a user what the
	// primary card routes ask, and unlike those, which need a role
	// (MemberMiddleware) and answer an agent credential 401, they serve an
	// agent its own card.

	// Agent Card management
	a2aBound.Post("/agents/:id/card", middleware.MemberMiddleware(), h.A2A.RegisterAgentCard)
	a2aHeld.Get("/agents/:id/card", h.A2A.GetAgentCard)
	a2aBound.Post("/agents/:id/card/refresh", middleware.MemberMiddleware(), h.A2A.RefreshCardAttestation)

	// Request signing (SDK/programmatic)
	a2aBound.Post("/agents/:id/sign", middleware.MemberOrAgentMiddleware(), h.A2A.SignRequest)

	// A2A Trust Scores
	a2aHeld.Get("/agents/:id/trust-score", h.A2A.GetA2ATrustScore)
	a2aBound.Post("/agents/:id/trust-score/compute", middleware.ManagerMiddleware(), h.A2A.ComputeA2ATrustScore)
	a2aHeld.Get("/agents/:id/peers/:peer_id/trust", h.A2A.GetPeerTrustScore)

	// A2A Skills
	a2aHeld.Get("/agents/:id/skills", h.A2A.GetAgentSkills)
	a2a.Get("/skills/search", h.A2A.SearchSkills)

	// A2A Intent-Based Discovery
	a2a.Get("/route", h.A2A.RouteByIntent)
	a2a.Get("/capable-of", h.A2A.CapableOf)

	// A2A Tasks (audit trail)
	a2a.Get("/tasks", h.A2A.ListTasks)
	a2a.Post("/tasks", middleware.MemberOrAgentMiddleware(), h.A2A.LogTask)
	a2a.Put("/tasks/:id/state", middleware.MemberOrAgentMiddleware(), h.A2A.UpdateTaskState)

	// A2A Consent Management (GDPR/PSD2 compliance)
	a2a.Get("/consents", h.A2A.ListAllConsents)
	a2a.Post("/consent", middleware.MemberOrAgentMiddleware(), h.A2A.RecordConsent)
	a2a.Get("/consent/check", h.A2A.CheckConsent)
	a2a.Post("/consent/:id/revoke", middleware.MemberOrAgentMiddleware(), h.A2A.RevokeConsent)
	a2a.Get("/consent/user/:userId", h.A2A.ListUserConsents)

	// A2A Delegations: a manager grants and revokes a delegation between two of
	// the organization's agents; any caller in the organization reads them and
	// verifies a chain, which applies each delegation's trust attenuation.
	a2a.Post("/delegations", middleware.ManagerMiddleware(), h.A2ADelegation.CreateDelegation)
	a2a.Get("/delegations", h.A2ADelegation.ListDelegations)
	a2a.Post("/delegations/verify", h.A2ADelegation.VerifyDelegationChain)
	a2a.Get("/delegations/:id", h.A2ADelegation.GetDelegation)
	a2a.Post("/delegations/:id/revoke", middleware.ManagerMiddleware(), h.A2ADelegation.RevokeDelegation)

	// A2A Trust Scores (admin)
	a2a.Get("/trust-scores", h.A2A.ListAllTrustScores)

	// A2A Policy Evaluation
	a2a.Post("/policies/evaluate", h.A2A.EvaluatePolicy)

	// A2A Skill Registration (SDK compatibility)
	a2a.Post("/skills", middleware.MemberOrAgentMiddleware(), h.A2A.RegisterSkill)

	// A2A Attestations
	a2a.Post("/attestations", middleware.MemberOrAgentMiddleware(), h.A2A.AttestSkill)
	a2aHeld.Get("/attestations/:agentId/:skillId", h.A2A.GetSkillAttestations)
	a2aHeld.Get("/consensus/:agentId/:skillId", h.A2A.GetConsensusStatus)

	// A2A Security Policy Enforcement
	a2a.Post("/security/check", middleware.MemberOrAgentMiddleware(), h.A2A.CheckSecurity)
	a2a.Get("/security/settings", h.A2A.GetSecuritySettings)
	a2a.Put("/security/settings", middleware.ManagerMiddleware(), h.A2A.UpdateSecuritySettings)

	// SDK Compatibility Routes (alternative paths that SDKs expect)
	a2a.Post("/sign", middleware.MemberOrAgentMiddleware(), h.A2A.SignRequestAlt)
	a2aHeld.Get("/trust/:id", h.A2A.GetTrustScoreAlt)
	a2a.Put("/trust/:id", h.A2A.RefuseTrustScoreWrite)          // 405: the server computes the composite from task reports; no route sets it
	a2a.Post("/trust/:id/interaction", h.A2A.RecordInteraction) // answers the stored score and stores nothing
	a2a.Post("/discovery/route", h.A2A.RouteByIntentPost)
	a2a.Post("/discovery/capable", h.A2A.CapableOfPost)                                                         // Java SDK expects POST
	a2a.Get("/cards", h.A2A.ListAgentCards)                                                                     // SDK list agent cards
	a2a.Post("/cards", middleware.MemberOrAgentMiddleware(), h.A2A.RegisterAgentCardAlt)                        // Java SDK expects POST /cards
	a2aHeld.Get("/cards/:id", h.A2A.GetAgentCard)                                                               // SDK calls /cards/:id instead of /agents/:id/card
	a2aBound.Put("/cards/:id", middleware.MemberOrAgentMiddleware(), h.A2A.UpdateAgentCard)                     // SDK update agent card
	a2aBound.Post("/cards/:id/attestation", middleware.MemberOrAgentMiddleware(), h.A2A.RefreshCardAttestation) // Java SDK expects /cards/:id/attestation
	a2a.Get("/peers", h.A2A.ListPeerTrusts)                                                                     // SDK list peer trusts
	a2a.Delete("/skills/:id", middleware.MemberOrAgentMiddleware(), h.A2A.DeleteSkill)                          // SDK delete skill
	a2a.Get("/security/violations", h.A2A.GetSecurityViolations)                                                // SDK get security violations
	a2aHeld.Get("/agents/:id/attestations", h.A2A.GetAgentAttestations)                                         // SDK path: /agents/:id/attestations
	a2aHeld.Get("/agents/:id/skills/:skillId/consensus", h.A2A.GetConsensusStatus)                              // SDK path variation

	// A2A Maintenance (admin only)
	a2aAdmin := v1.Group("/a2a/maintenance")
	a2aAdmin.Use(middleware.AuthMiddleware(jwtService))
	a2aAdmin.Use(middleware.AdminMiddleware())
	a2aAdmin.Post("/cleanup-nonces", h.A2A.CleanupExpiredNonces)
	a2aAdmin.Post("/refresh-cards", h.A2A.RefreshExpiredCards)
}

// mountA2AVerifyRoute mounts POST /a2a/verify on v1, without authentication:
// the receiver of an A2A request verifies its signature with no credentials of
// its own. It is mounted before the authenticated /a2a group, and is the path's
// only mount: any other method is answered 405 here, where the group's
// authentication would answer a request without credentials 401. As it takes
// no credentials, the POST carries the shared rate limiter on its own
// registration line, as GET /did/* and GET /revocations do. It is a function of
// its own so the mounted router can be exercised in a test.
func mountA2AVerifyRoute(v1 fiber.Router, verify fiber.Handler) {
	v1.Post("/a2a/verify", middleware.RateLimitMiddleware(), verify)
	v1.All("/a2a/verify", func(c fiber.Ctx) error {
		c.Set(fiber.HeaderAllow, fiber.MethodPost)
		return fiber.ErrMethodNotAllowed
	})
}

// mountCredentialVerifyRoute mounts POST /credentials/verify on v1 for a
// member of the organization or an API key: a viewer is answered 403, an
// agent's signature is not read, and an agent's service token is refused.
// The shared rate limiter is the group's first handler, so a request without
// credentials is counted too.
// It is a function of its own so the mounted router can be exercised in a
// test.
func mountCredentialVerifyRoute(v1 fiber.Router, db *sql.DB, jwtService *auth.JWTService, verify fiber.Handler) {
	credentials := v1.Group("/credentials")
	credentials.Use(middleware.RateLimitMiddleware())
	credentials.Use(middleware.OptionalAPIKeyMiddleware(db))
	credentials.Use(middleware.AuthMiddleware(jwtService))
	credentials.Post("/verify", middleware.MemberOrAPIKeyMiddleware(), verify)
}

// credentialTrustAnchors reads CREDENTIAL_TRUST_ANCHORS: the issuers POST
// /api/v1/credentials/verify trusts, and the line the server logs at startup
// for them. The line counts the issuers and their keys and names neither. A
// value that is not a list of issuers with their keys is an error, which
// stops the server.
func credentialTrustAnchors(registry config.RegistryConfig) (atx.Anchors, string, error) {
	anchors, err := handlers.ParseCredentialTrustAnchors(registry.CredentialTrustAnchors)
	if err != nil {
		return atx.Anchors{}, "", err
	}
	if len(anchors.Issuers) == 0 {
		return anchors, "Credential check: no issuer is trusted (CREDENTIAL_TRUST_ANCHORS names none)", nil
	}
	keys := 0
	for _, issuer := range anchors.Issuers {
		keys += len(issuer.Keys)
	}
	return anchors, fmt.Sprintf("Credential check: issuers trusted: %d, with keys: %d (CREDENTIAL_TRUST_ANCHORS)", len(anchors.Issuers), keys), nil
}

// heldRevocationList is the list refresher holds, as the credential check
// asks it about one agent, and nil when refresher is nil: REGISTRY_URL is not
// set and the server holds no list of another authority.
func heldRevocationList(refresher *infraatc.CRLRefresher) handlers.HeldRevocationList {
	if refresher == nil {
		return nil
	}
	return refresher.Client()
}

// mountVerificationEventRoutes mounts /verification-events on v1. It is a
// function of its own so the mounted router can be exercised in a test without
// the database and service wiring the rest of setupRoutes needs.
func mountVerificationEventRoutes(v1 fiber.Router, h *handlers.VerificationEventHandler, jwtService *auth.JWTService) {
	verificationEvents := v1.Group("/verification-events")
	verificationEvents.Use(middleware.AuthMiddleware(jwtService))
	verificationEvents.Use(middleware.RateLimitMiddleware())
	verificationEvents.Get("/", h.ListVerificationEvents)
	verificationEvents.Get("/recent", h.GetRecentEvents)
	verificationEvents.Get("/statistics", h.GetStatistics)
	verificationEvents.Get("/stats", h.GetVerificationStats)           // ✅ Get aggregated verification stats
	verificationEvents.Get("/agent/:id", h.GetAgentVerificationEvents) // ✅ Get events for specific agent
	verificationEvents.Get("/mcp/:id", h.GetMCPVerificationEvents)     // ✅ Get events for specific MCP server
	verificationEvents.Get("/:id", h.GetVerificationEvent)
	// POST stays mounted so a caller gets a stated refusal rather than a 405:
	// CreateVerificationEvent refuses every caller with 403
	// verificationEventWriteNotAccepted until event outcomes are derived by the
	// server. Same approach as SubmitVerificationResult (sdk_api_routes.go).
	verificationEvents.Post("/", middleware.MemberMiddleware(), h.CreateVerificationEvent)
	verificationEvents.Delete("/:id", middleware.ManagerMiddleware(), h.DeleteVerificationEvent)
}

// telemetryConfig is the configuration main passes to telemetry.Init. It
// names no endpoint and sets no TLS choice, so both come from the
// OTEL_EXPORTER_OTLP_* variables. Its service version is the stamped build
// version as GET /health/ready reports it, so traces, metrics and logs carry
// the version the image tag carries; an unstamped build sets none.
func telemetryConfig() telemetry.Config {
	cfg := telemetry.Config{ServiceName: "aim-backend"}
	if v := stampedVersion(); v != nil {
		cfg.ServiceVersion = *v
	}
	return cfg
}

func customErrorHandler(c fiber.Ctx, err error) error {
	code := fiber.StatusInternalServerError
	message := "Internal Server Error"

	if e, ok := err.(*fiber.Error); ok {
		code = e.Code
		message = e.Message
	}

	// 🔍 LOG ALL ERRORS for debugging. A 404's error text repeats the path, so
	// the whole line is redacted, not just the path.
	log.Print(middleware.RedactBootstrapTokens(fmt.Sprintf("ERROR [%d] %s %s - %v", code, c.Method(), c.Path(), err)))

	return c.Status(code).JSON(fiber.Map{
		"error":     true,
		"message":   message,
		"timestamp": time.Now().UTC(),
	})
}

// reportRecordPathStart reads the audit record path's start state, writes its
// start line and sets its gauges. A failed read is logged and the server
// starts.
func reportRecordPathStart(db *sql.DB) {
	m, err := recordstore.NewStartMetrics(metrics.Registerer())
	if err != nil {
		log.Printf("WARNING: failed to register the record path's start metrics: %v", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := recordstore.ReportStart(ctx, db, log.Default(), m); err != nil {
		log.Printf("WARNING: failed to read the record path's start state: %v", err)
	}
}

// runMigrations executes all pending database migrations automatically on startup
// This ensures production deployments have the correct schema without manual intervention
func runMigrations(db *sql.DB) error {
	log.Println("Running database migrations...")

	// Create migrations table if it doesn't exist
	if err := createMigrationsTable(db); err != nil {
		return fmt.Errorf("failed to create migrations table: %w", err)
	}

	// Get migration files from migrations directory
	files, err := getMigrationFiles()
	if err != nil {
		return fmt.Errorf("failed to read migration files: %w", err)
	}

	if len(files) == 0 {
		log.Println("No migration files found")
		return nil
	}

	// Get applied migrations from database
	applied, err := getAppliedMigrations(db)
	if err != nil {
		return fmt.Errorf("failed to get applied migrations: %w", err)
	}

	// Apply pending migrations
	pendingCount := 0
	for _, file := range files {
		version := getMigrationVersion(file)
		if applied[version] {
			log.Printf("Skipping %s (already applied)", file)
			continue
		}

		log.Printf("Applying %s...", file)

		// Read migration file
		content, err := os.ReadFile(filepath.Join("migrations", file))
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", file, err)
		}

		// Execute migration in a transaction for safety
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("failed to start transaction for %s: %w", file, err)
		}

		// Where row-level security is forced on the tenant-scoped tables, a
		// transaction that declares no scope reads and writes nothing on them.
		// A migration that backfills is cross-tenant by definition, so declare
		// the named service scope first — otherwise a DML migration would
		// update zero rows and report success. Transaction-local: it goes with
		// the commit. Where no policy reads the setting, it changes nothing.
		if _, err := tx.Exec(`SELECT set_config('app.rls_service_scope', 'on', true)`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("failed to enter service scope for %s: %w", file, err)
		}

		// Execute migration SQL
		if _, err := tx.Exec(string(content)); err != nil {
			tx.Rollback()
			return fmt.Errorf("failed to execute %s: %w", file, err)
		}

		// Record migration
		if _, err := tx.Exec("INSERT INTO schema_migrations (version) VALUES ($1)", version); err != nil {
			tx.Rollback()
			return fmt.Errorf("failed to record migration %s: %w", version, err)
		}

		// Commit transaction
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("failed to commit migration %s: %w", file, err)
		}

		log.Printf("Applied %s", file)
		pendingCount++
	}

	if pendingCount == 0 {
		log.Println("All migrations already applied (database is up to date)")
	} else {
		log.Printf("Successfully applied %d pending migration(s)", pendingCount)
	}

	return nil
}

// createMigrationsTable creates the schema_migrations table if it doesn't exist.
// It looks first because CREATE TABLE IF NOT EXISTS still needs CREATE on the
// schema: a server connected as a role that owns no table (see
// migrate_command.go) would otherwise stop here with every migration applied.
func createMigrationsTable(db *sql.DB) error {
	var exists bool
	if err := db.QueryRow(`SELECT to_regclass('schema_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	query := `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			id SERIAL PRIMARY KEY,
			version VARCHAR(255) NOT NULL UNIQUE,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`
	_, err := db.Exec(query)
	return err
}

// getMigrationFiles returns sorted list of .up.sql migration files
func getMigrationFiles() ([]string, error) {
	entries, err := os.ReadDir("migrations")
	if err != nil {
		// If migrations directory doesn't exist, return empty list (not an error)
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("failed to read migrations directory: %w", err)
	}

	var migrations []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		// Only include .up.sql files for forward migrations
		if strings.HasSuffix(entry.Name(), ".up.sql") ||
			(strings.HasSuffix(entry.Name(), ".sql") && !strings.Contains(entry.Name(), ".down.sql")) {
			migrations = append(migrations, entry.Name())
		}
	}

	sort.Strings(migrations)
	return migrations, nil
}

// getAppliedMigrations returns map of already-applied migration versions
func getAppliedMigrations(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query("SELECT version FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	applied := make(map[string]bool)
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			return nil, err
		}
		applied[version] = true
	}

	return applied, nil
}

// getMigrationVersion extracts version from migration filename
func getMigrationVersion(filename string) string {
	// Use full filename as version for unique tracking
	return filename
}

// startExpirationCleanupJob starts a background goroutine that periodically
// marks expired verification events as expired. This implements the
// "Time-Limited" JIT access feature documented in README.md.
//
// Expiration rules:
// - Pending verifications: expire after 1 hour (if not approved/denied)
// - Approved verifications: expire after 24 hours (access window closes)
// - Password reset tokens: cleared once they can no longer be redeemed
//
// Returns a channel that should be closed to stop the cleanup job.
func startExpirationCleanupJob(db *sql.DB) chan struct{} {
	stopChan := make(chan struct{})
	ticker := time.NewTicker(5 * time.Minute) // Run every 5 minutes

	go func() {
		log.Println("Starting JIT access expiration cleanup job (runs every 5 minutes)")

		for {
			select {
			case <-ticker.C:
				runExpirationCleanup(db)
			case <-stopChan:
				ticker.Stop()
				log.Println("Stopping JIT access expiration cleanup job")
				return
			}
		}
	}()

	return stopChan
}

// startMCPTrustRescore runs application.RescoreMCPServersOnce in a background
// goroutine. A run that cannot finish, or in which any server failed to score,
// leaves the marker unset, so the next start tries again.
func startMCPTrustRescore(markers application.SystemMarkerStore, servers application.MCPServerIDLister, calculator *application.MCPTrustCalculator) {
	go func() {
		result, err := application.RescoreMCPServersOnce(context.Background(), markers, servers, calculator)
		if err != nil {
			log.Printf("MCP trust rescoring did not complete, will retry at next start: %v", err)
			return
		}
		if result.AlreadyDone {
			return
		}
		if len(result.Failed) > 0 {
			log.Printf("MCP trust rescoring did not complete, will retry at next start: %d server(s) scored, %d left unchanged after a scoring failure", result.Scored, len(result.Failed))
			return
		}
		log.Printf("MCP trust rescoring complete: %d server(s) scored", result.Scored)
	}()
}

// runExpirationCleanup is one tick of the expiration cleanup job. Each sweep
// runs even when the one before it fails.
func runExpirationCleanup(db *sql.DB) {
	if err := expireOldVerifications(db); err != nil {
		log.Printf("Expiration cleanup error: %v", err)
	}

	cleared, err := clearExpiredPasswordResetTokens(db)
	if err != nil {
		log.Printf("Password reset token cleanup error: %v", err)
	} else if cleared > 0 {
		log.Printf("Cleared %d expired password reset token(s)", cleared)
	}

	deleted, err := repository.NewRegistrationChallengeRepository(db).DeleteExpired(context.Background(), time.Now())
	if err != nil {
		log.Printf("Registration challenge cleanup error: %v", err)
	} else if deleted > 0 {
		log.Printf("Deleted %d expired registration challenge(s)", deleted)
	}

	expired, err := repository.NewAgentIdentityChallengeRepository(db).DeleteExpired(context.Background(), time.Now())
	if err != nil {
		log.Printf("Agent identity challenge cleanup error: %v", err)
	} else if expired > 0 {
		log.Printf("Deleted %d expired agent identity challenge(s)", expired)
	}

	swept, err := application.SweepWorkloadEnrollmentTokens(context.Background(), repository.NewWorkloadEnrollmentTokenRepository(db), time.Now())
	if err != nil {
		log.Printf("Workload enrolment token cleanup error: %v", err)
	} else if swept > 0 {
		log.Printf("Deleted %d workload enrolment token row(s) past their expiry", swept)
	}

	// The database's clock decides which entries are old enough, as it
	// decides which the revocation list reads.
	gone, err := application.SweepDeletedAgentEntries(context.Background(), repository.NewIssuerRevocationListRepository(db))
	if err != nil {
		log.Printf("Deleted agent revocation entry cleanup error: %v", err)
	} else if gone > 0 {
		log.Printf("Deleted %d revocation entry(ies) of deleted agents past the list's entry life", gone)
	}
}

// clearExpiredPasswordResetTokens removes reset tokens that can no longer be
// redeemed: those past their expiry, and any token stored without an expiry,
// which the reset lookup never accepts. Without this sweep an unused token
// stays on the users row until the user requests another reset. A row that
// holds no token is not matched, so the count is of tokens cleared.
//
// The statement does not set updated_at, but the BEFORE UPDATE trigger on
// users still stamps it on each cleared row. Nothing is read back, so only
// the count reaches the log.
func clearExpiredPasswordResetTokens(db *sql.DB) (int64, error) {
	result, err := db.Exec(`
		UPDATE users
		SET password_reset_token = NULL,
		    password_reset_expires_at = NULL
		WHERE password_reset_token IS NOT NULL
		  AND (password_reset_expires_at <= NOW() OR password_reset_expires_at IS NULL)
	`)
	if err != nil {
		return 0, fmt.Errorf("password reset token cleanup failed: %w", err)
	}
	return result.RowsAffected()
}

// startConsensusVerificationRecheck runs
// MCPAttestationService.RecheckConsensusVerifications in a background
// goroutine, once per start.
func startConsensusVerificationRecheck(attestations *application.MCPAttestationService) {
	if attestations == nil {
		return
	}
	go func() {
		result, err := attestations.RecheckConsensusVerifications(context.Background())
		if err != nil {
			log.Printf("MCP consensus recheck did not complete: %v", err)
			return
		}
		log.Printf("MCP consensus recheck complete: %d server(s) checked, %d withdrawn, %d left unchanged after a failure", result.Checked, result.Withdrawn, len(result.Failed))
	}()
}

// expireVerificationsSQL is the statement of the background expiry.
//
// It expires two kinds of event. A pending event, stored with status 'pending'
// and no result, created before $2: its result becomes 'expired' and its status
// 'timeout', so it is no longer stored as pending and is not counted as a
// failed verification of its agent. An approved event, stored with the result
// 'verified', created before $3: its result becomes 'expired' and its status is
// kept. An event that holds the text 'pending' as its result, which no code
// writes today, is expired as before. Each expired event gains the metadata keys
// expiredAt, originalResult and expirationReason; the original result of an
// event that had none is recorded as 'pending'. Metadata that is not an object
// is replaced by those keys.
//
// The statement does not name allowed_with_warning. The trigger of migration
// 157 runs on each row it writes and stores the flag false on it, as on every
// row whose result is 'expired'.
const expireVerificationsSQL = `
	UPDATE verification_events
	SET
		result = 'expired',
		status = CASE
			WHEN result IS NULL THEN 'timeout'
			ELSE status
		END,
		reason = CASE
			WHEN result IS NULL OR result = 'pending' THEN 'Pending verification expired after 1 hour (automatic)'
			WHEN result = 'verified' THEN 'Approved access expired after 24 hours (automatic)'
			ELSE 'Access expired automatically'
		END,
		metadata = (CASE WHEN jsonb_typeof(metadata) = 'object' THEN metadata ELSE '{}'::jsonb END) || jsonb_build_object(
			'expiredAt', $1::text,
			'originalResult', COALESCE(result, 'pending'),
			'expirationReason', 'automatic_background_cleanup'
		),
		updated_at = NOW()
	WHERE
		(status = 'pending' AND result IS NULL AND created_at < $2)
		OR
		(result = 'pending' AND created_at < $2)
		OR
		(result = 'verified' AND created_at < $3)
	RETURNING id
`

// approvedVerificationLifetime is how long an approved verification lasts
// before the background expiry stores it as expired.
const approvedVerificationLifetime = 24 * time.Hour

// expireOldVerifications stores as expired every pending verification past
// domain.PendingVerificationWindow and every approved one past
// approvedVerificationLifetime.
func expireOldVerifications(db *sql.DB) error {
	now := time.Now()
	query := expireVerificationsSQL

	pendingExpiry := now.Add(-domain.PendingVerificationWindow)
	approvedExpiry := now.Add(-approvedVerificationLifetime)

	rows, err := db.Query(query, now.Format(time.RFC3339), pendingExpiry, approvedExpiry)
	if err != nil {
		return fmt.Errorf("expiration query failed: %w", err)
	}
	defer rows.Close()

	expiredCount := 0
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			continue
		}
		expiredCount++
	}

	if expiredCount > 0 {
		log.Printf("Expired %d verification(s) (pending >1h or approved >24h)", expiredCount)
	}

	return nil
}

// nonceCleaner deletes A2A request nonces that can no longer be replayed.
type nonceCleaner interface {
	CleanupExpiredNonces(ctx context.Context) (int, error)
}

// startNonceCleanupJob starts a background goroutine that deletes expired A2A
// request nonces every interval. The admin maintenance route stays a manual
// trigger of the same cleanup. The returned stop function cancels a cleanup
// in flight, ends the job and returns once the goroutine has exited, so
// nothing the job logs or runs outlives the call. Calling it again does
// nothing.
func startNonceCleanupJob(cleaner nonceCleaner, interval time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ticker := time.NewTicker(interval)
	log.Printf("A2A nonce cleanup job started (runs every %s)", interval)

	go func() {
		defer close(done)
		for {
			select {
			case <-ticker.C:
				runNonceCleanup(ctx, cleaner)
			case <-ctx.Done():
				ticker.Stop()
				log.Println("A2A nonce cleanup job stopped")
				return
			}
		}
	}()

	return func() {
		cancel()
		<-done
	}
}

// runNonceCleanup is one tick of the nonce cleanup job. Only the count of
// deleted rows reaches the log.
func runNonceCleanup(ctx context.Context, cleaner nonceCleaner) {
	deleted, err := cleaner.CleanupExpiredNonces(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return // the job is stopping and cancelled this run
		}
		log.Printf("A2A nonce cleanup error: %v", err)
		return
	}
	if deleted > 0 {
		log.Printf("A2A nonce cleanup deleted %d expired nonce(s)", deleted)
	}
}

// logIntervalWarning logs the warning a background job's interval reader
// returned for an unusable value, and nothing for an empty one.
func logIntervalWarning(warning string) {
	if warning != "" {
		log.Printf("WARNING: %s", warning)
	}
}

// driftMonitorDays is how many days back each drift monitor run reads
// capability drift.
const driftMonitorDays = 1

// capabilityDriftAlerts reads an organization's capability drift. The MCP
// capability repository's read also records an alert for each drift that has
// no unacknowledged one.
type capabilityDriftAlerts interface {
	GetCapabilityDriftAlerts(orgID uuid.UUID, days int) ([]repository.CapabilityDriftAlert, *repository.CapabilityDriftStats, error)
}

// capabilityDriftWebhooks sends an event to an organization's webhooks.
type capabilityDriftWebhooks interface {
	TriggerEvent(ctx context.Context, orgID uuid.UUID, event domain.WebhookEvent, data map[string]interface{}) error
}

// capabilityDriftMonitor reads the capability drift of every organization with
// a registered MCP server and sends security.capability_drift to the
// organization's webhooks for each drift it has not sent before.
type capabilityDriftMonitor struct {
	listOrganizations func(ctx context.Context) ([]uuid.UUID, error)
	drift             capabilityDriftAlerts
	webhooks          capabilityDriftWebhooks
	// dispatched holds the drift already sent, keyed by MCP server, capability
	// and drift type, for as long as the server process runs.
	dispatched map[string]bool
}

// startCapabilityDriftMonitor runs a capability drift check every interval.
// The returned stop function ends a check under way before its next
// organization, stops the monitor and returns once its goroutine has exited.
// Calling it again does nothing.
func startCapabilityDriftMonitor(monitor *capabilityDriftMonitor, interval time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ticker := time.NewTicker(interval)
	log.Printf("Capability drift monitor started (runs every %s)", interval)

	go func() {
		defer close(done)
		for {
			select {
			case <-ticker.C:
				monitor.check(ctx)
			case <-ctx.Done():
				ticker.Stop()
				log.Println("Capability drift monitor stopped")
				return
			}
		}
	}()

	return func() {
		cancel()
		<-done
	}
}

// check is one run of the drift monitor. A drift whose send fails is sent
// again on the next run.
func (m *capabilityDriftMonitor) check(ctx context.Context) {
	orgIDs, err := m.listOrganizations(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return // the monitor is stopping and cancelled this run
		}
		log.Printf("Drift monitor: failed to list organizations: %v", err)
		return
	}

	for _, orgID := range orgIDs {
		if ctx.Err() != nil {
			return
		}
		alerts, _, err := m.drift.GetCapabilityDriftAlerts(orgID, driftMonitorDays)
		if err != nil {
			log.Printf("Drift monitor: failed to get drift alerts for org %s: %v", orgID, err)
			continue
		}
		for _, alert := range alerts {
			key := alert.MCPServerID + ":" + alert.CapabilityName + ":" + alert.DriftType
			if m.dispatched[key] {
				continue
			}
			payload := map[string]interface{}{
				"serverName":     alert.MCPServerName,
				"capabilityName": alert.CapabilityName,
				"driftType":      alert.DriftType,
				"severity":       alert.Severity,
				"detectedAt":     time.Now().UTC().Format(time.RFC3339),
			}
			if err := m.webhooks.TriggerEvent(context.Background(), orgID, domain.WebhookEventCapabilityDrift, payload); err != nil {
				log.Printf("Drift monitor: webhook dispatch failed for org %s: %v", orgID, err)
				continue
			}
			m.dispatched[key] = true
		}
	}
}

// driftMonitorOrganizations lists the organizations that have a registered MCP
// server, the ones each drift monitor run reads. It is a system task's
// listing, never a tenant request's.
func driftMonitorOrganizations(db *sql.DB) func(ctx context.Context) ([]uuid.UUID, error) {
	return func(ctx context.Context) ([]uuid.UUID, error) {
		rows, err := db.QueryContext(ctx,
			`SELECT DISTINCT organization_id FROM mcp_servers WHERE organization_id IS NOT NULL`)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		var orgIDs []uuid.UUID
		for rows.Next() {
			var orgID uuid.UUID
			if err := rows.Scan(&orgID); err != nil {
				return nil, err
			}
			orgIDs = append(orgIDs, orgID)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return orgIDs, nil
	}
}

// accountDeletionPurger deletes the accounts whose deletion request is due.
type accountDeletionPurger interface {
	Purge(ctx context.Context) (int, error)
}

// startAccountDeletionPurgeJob starts a background goroutine that runs the
// account deletion purge at once and then every interval. The returned
// stop function cancels a purge in flight, ends the job and returns once the
// goroutine has exited, so nothing the job logs or runs outlives the call.
// Calling it again does nothing.
func startAccountDeletionPurgeJob(purger accountDeletionPurger, interval time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ticker := time.NewTicker(interval)
	log.Printf("Account deletion purge job started (runs every %s; deletes an account %d days after its deletion request)",
		interval, int(domain.AccountDeletionDelay/(24*time.Hour)))

	go func() {
		defer close(done)
		runAccountDeletionPurge(ctx, purger)
		for {
			select {
			case <-ticker.C:
				runAccountDeletionPurge(ctx, purger)
			case <-ctx.Done():
				ticker.Stop()
				log.Println("Account deletion purge job stopped")
				return
			}
		}
	}()

	return func() {
		cancel()
		<-done
	}
}

// runAccountDeletionPurge is one run of the account deletion purge. A run that
// deletes accounts logs their count, and a failed run its error.
func runAccountDeletionPurge(ctx context.Context, purger accountDeletionPurger) {
	deleted, err := purger.Purge(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return // the job is stopping and cancelled this run
		}
		log.Printf("Account deletion purge error, %d account(s) deleted before it: %v", deleted, err)
		return
	}
	if deleted > 0 {
		log.Printf("Account deletion purge deleted %d account(s)", deleted)
	}
}

// actionRequestNoncePurger deletes action-request nonces past expires_at + K.
type actionRequestNoncePurger interface {
	Purge(ctx context.Context) (application.ActionRequestNoncePurgeResult, error)
}

// startActionRequestNoncePurgeJob logs the signed action-request constants,
// runs one purge, then purges every interval. The returned stop function
// cancels a purge in flight, ends the job and returns once the goroutine has
// exited, so nothing the job logs or runs outlives the call. Calling it
// again does nothing.
func startActionRequestNoncePurgeJob(purger actionRequestNoncePurger, interval time.Duration) (stop func()) {
	log.Printf("Signed action-request statements: window %ds, nonces kept %ds past expiry, purge every %s, "+
		"admission timeout %s, signedBytes at most %d bytes (%d base64url characters), body at most %d bytes "+
		"(allowance %d), payload depth at most %d",
		domain.ActionRequestWindowSeconds, domain.ActionRequestNonceRetentionSeconds, interval,
		domain.ActionRequestAdmissionTimeout, domain.ActionRequestMaxSignedBytes,
		domain.ActionRequestMaxSignedBytesChars, domain.ActionRequestMaxRawBody,
		domain.ActionRequestRawBodyAllowance, domain.ActionRequestMaxDepth)
	ctx, cancel := context.WithCancel(context.Background())
	runActionRequestNoncePurge(ctx, purger)

	done := make(chan struct{})
	ticker := time.NewTicker(interval)
	go func() {
		defer close(done)
		for {
			select {
			case <-ticker.C:
				runActionRequestNoncePurge(ctx, purger)
			case <-ctx.Done():
				ticker.Stop()
				log.Println("Action-request nonce purge job stopped")
				return
			}
		}
	}()

	return func() {
		cancel()
		<-done
	}
}

// runActionRequestNoncePurge is one purge run, bounded by the purge interval
// so a run blocked on a lock cannot hold up the server's start. Its line
// carries counts and the duration only, never an organization or a nonce. A
// run the job cancelled while stopping writes no line.
func runActionRequestNoncePurge(jobCtx context.Context, purger actionRequestNoncePurger) {
	ctx, cancel := context.WithTimeout(jobCtx, domain.ActionRequestNoncePurgeInterval)
	defer cancel()
	result, err := purger.Purge(ctx)
	if err != nil {
		if jobCtx.Err() != nil {
			return // the job is stopping and cancelled this run
		}
		log.Printf("s6_nonce_purge success=false deleted=%d organizations=%d duration_ms=%d",
			result.Deleted, result.Organizations, result.Duration.Milliseconds())
		return
	}
	log.Printf("s6_nonce_purge success=true deleted=%d organizations=%d duration_ms=%d",
		result.Deleted, result.Organizations, result.Duration.Milliseconds())
}

// newRegistryBridgeService builds the Registry bridge, which pushes aggregated
// attestation data to the Registry at REGISTRY_BRIDGE_URL. It returns nil
// unless REGISTRY_BRIDGE_ENABLED is "true", so a server started without the
// variable has no bridge and startRegistryBridgeJob starts no job for it.
func newRegistryBridgeService(cfg config.RegistryConfig, repos *Repositories) *application.RegistryBridgeService {
	if !cfg.BridgeEnabled {
		return nil
	}
	return application.NewRegistryBridgeService(
		repos.Organization,
		repos.Agent,
		repos.MCPAttestation,
		repos.MCPServer,
		repos.AuditLog,
		cfg.BridgeURL,
	)
}

// startRegistryBridgeJob starts a background goroutine that periodically
// aggregates anonymized attestation data and pushes it to the OpenA2A Registry.
// The bridge runs every 6 hours and is opt-in via REGISTRY_BRIDGE_ENABLED=true:
// for a nil bridge it starts no goroutine, logs nothing and returns a stop
// function that does nothing. The start line is logged before it returns and
// the stop line by the stop function, not by the goroutine.
func startRegistryBridgeJob(bridgeService *application.RegistryBridgeService) (stop func()) {
	if bridgeService == nil {
		return func() {}
	}
	stopChan := make(chan struct{})
	ticker := time.NewTicker(6 * time.Hour)
	log.Println("Registry bridge enabled (runs every 6 hours)")

	go func() {
		for {
			select {
			case <-ticker.C:
				if err := bridgeService.AggregateAndPush(context.Background()); err != nil {
					log.Printf("Registry bridge error: %v", err)
				}
			case <-stopChan:
				ticker.Stop()
				return
			}
		}
	}()

	return func() {
		close(stopChan)
		log.Println("Registry bridge stopped")
	}
}
