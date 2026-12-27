package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

const (
	registryBridgeToolName    = "aim-server"
	registryBridgeToolVersion = "1.5.0"
)

// RegistryBridgeService builds contribution batches from attestation data and
// pushes them to the OpenA2A Registry. It builds a batch only for an active
// organization whose CommunityIntelligenceEnabled setting is on, which an
// administrator of that organization sets through
// PUT /api/v1/admin/registry-contribution. The fields it sends are listed in
// docs/DEPLOYMENT.md under "What the Registry bridge sends".
type RegistryBridgeService struct {
	orgRepo         domain.OrganizationRepository
	agentRepo       domain.AgentRepository
	attestationRepo domain.MCPAttestationRepository
	mcpServerRepo   domain.MCPServerRepository
	auditLogRepo    domain.AuditLogRepository
	registryURL     string
	httpClient      *http.Client
	// packageIdentity reads a tool server's package ecosystem and name. It is
	// toolServerPackageIdentity unless a test sets another.
	packageIdentity func(server *domain.MCPServer) (ecosystem, name string, ok bool)
}

// NewRegistryBridgeService creates a new bridge service that pushes aggregated
// attestation data to the specified registry URL.
func NewRegistryBridgeService(
	orgRepo domain.OrganizationRepository,
	agentRepo domain.AgentRepository,
	attestationRepo domain.MCPAttestationRepository,
	mcpServerRepo domain.MCPServerRepository,
	auditLogRepo domain.AuditLogRepository,
	registryURL string,
) *RegistryBridgeService {
	return &RegistryBridgeService{
		orgRepo:         orgRepo,
		agentRepo:       agentRepo,
		attestationRepo: attestationRepo,
		mcpServerRepo:   mcpServerRepo,
		auditLogRepo:    auditLogRepo,
		registryURL:     registryURL,
		httpClient:      &http.Client{Timeout: 30 * time.Second},
		packageIdentity: toolServerPackageIdentity,
	}
}

// AggregateAndPush goes over the organizations, builds contribution events for
// each active one whose opt-in is on, and POSTs them to the OpenA2A Registry.
// An organization that is inactive or has not opted in gets no batch.
func (s *RegistryBridgeService) AggregateAndPush(ctx context.Context) error {
	orgs, err := s.orgRepo.ListAll()
	if err != nil {
		return fmt.Errorf("failed to list organizations: %w", err)
	}

	secret := os.Getenv("REGISTRY_BRIDGE_SECRET")
	if secret == "" {
		return fmt.Errorf("REGISTRY_BRIDGE_SECRET environment variable is not set")
	}

	var totalEvents int
	var pushedOrgs int
	var pushErrors int

	for _, org := range orgs {
		if !org.IsActive {
			continue
		}

		events, err := s.buildOrgContribution(ctx, org.ID)
		if err != nil {
			log.Printf("Registry bridge: failed to build contribution for org %s: %v", org.ID, err)
			continue
		}

		if len(events) == 0 {
			continue
		}

		token := generateContributorToken(org.ID, secret)
		batch := domain.ContributionBatch{
			ContributorToken: token,
			Events:           events,
			SubmittedAt:      time.Now().UTC().Format(time.RFC3339),
		}

		if err := s.pushBatch(ctx, &batch); err != nil {
			log.Printf("Registry bridge: failed to push batch for org %s: %v", org.ID, err)
			pushErrors++
			continue
		}

		totalEvents += len(events)
		pushedOrgs++
	}

	log.Printf("Registry bridge: pushed %d events from %d of %d orgs (%d errors)", totalEvents, pushedOrgs, len(orgs), pushErrors)
	return nil
}

// buildOrgContribution creates the contribution events of one organization.
// It reads the organization first and returns no event when the organization
// is inactive or its CommunityIntelligenceEnabled setting is off, so a setting
// turned off is honoured by the next batch that is built.
//
// Each event covers one agent and one MCP server that agent has attested. A
// server without a package identity yields no event: the server's Name is free
// text typed by an operator and is never sent.
//
// What an event carries: the package ecosystem, name and version, the number of
// audit rows held for the agent, the agent's capability violation count, the
// share of the agent's verified attestations of that server, leaving out those
// revoked or invalidated, that reported a working connection and a passed
// health check, and, from two attestations up, their count, how many passed, a
// score and a verdict. No organization name, agent name, user name or audit
// entry is included, and no trust score.
//
// An attestation is read as valid from its IsValid alone. Nothing marks an
// attestation invalid when its expiry time passes, and this function does not
// compare ExpiresAt, so an expired attestation that was not revoked or
// invalidated is counted like any other.
func (s *RegistryBridgeService) buildOrgContribution(ctx context.Context, orgID uuid.UUID) ([]domain.ContributionEvent, error) {
	org, err := s.orgRepo.GetByID(orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to get organization: %w", err)
	}
	if org == nil || !org.IsActive || !org.CommunityIntelligenceEnabled {
		return nil, nil
	}

	agents, err := s.agentRepo.GetByOrganization(orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to get agents: %w", err)
	}

	if len(agents) == 0 {
		return nil, nil
	}

	events := make([]domain.ContributionEvent, 0)
	now := time.Now().UTC().Format(time.RFC3339)

	for _, agent := range agents {
		attestations, err := s.attestationRepo.GetAttestationsByAgent(agent.ID)
		if err != nil {
			log.Printf("Registry bridge: failed to get attestations for agent %s: %v", agent.ID, err)
			continue
		}

		if len(attestations) == 0 {
			continue
		}

		// Group attestations by MCP server to produce one event per MCP
		mcpAttestations := make(map[uuid.UUID][]*domain.MCPAttestation)
		for _, att := range attestations {
			mcpAttestations[att.MCPServerID] = append(mcpAttestations[att.MCPServerID], att)
		}

		for mcpServerID, atts := range mcpAttestations {
			mcpServer, err := s.mcpServerRepo.GetByID(mcpServerID)
			if err != nil {
				log.Printf("Registry bridge: failed to get MCP server %s: %v", mcpServerID, err)
				continue
			}

			// The package ecosystem and name come from the server's package
			// identity alone. Without one the server yields no event.
			ecosystem, packageName, ok := s.packageIdentity(mcpServer)
			if !ok || ecosystem == "" || packageName == "" {
				continue
			}

			// Count the attestations whose signature was verified and that
			// were not revoked or invalidated.
			var passed int
			for _, a := range atts {
				if a.SignatureVerified && a.IsValid {
					passed++
				}
			}

			// Count audit log entries for this agent as a proxy for interaction count.
			// SECURITY: scoped to the agent's own organization — see
			// AuditLogRepository.GetByAgent docstring for the IDOR rationale.
			auditLogs, err := s.auditLogRepo.GetByAgent(agent.OrganizationID, agent.ID, 1000, 0)
			interactionCount := 0
			if err != nil {
				log.Printf("Registry bridge: failed to count audit rows for agent %s: %v", agent.ID, err)
			} else {
				interactionCount = len(auditLogs)
			}

			event := domain.ContributionEvent{
				Type:        "interaction",
				Tool:        registryBridgeToolName,
				ToolVersion: registryBridgeToolVersion,
				Timestamp:   now,
				Package: &domain.PackageRef{
					Name:      packageName,
					Version:   mcpServer.Version,
					Ecosystem: ecosystem,
				},
				BehaviorSummary: &domain.BehaviorSummary{
					Interactions: interactionCount,
					SuccessRate:  countedSuccessRate(atts),
					Anomalies:    agent.CapabilityViolationCount,
				},
			}

			// If we have enough attestation data, also include a scan summary
			if len(atts) >= 2 {
				score := 0
				if len(atts) > 0 {
					score = (passed * 100) / len(atts)
				}
				verdict := "pass"
				if score < 50 {
					verdict = "fail"
				} else if score < 80 {
					verdict = "warn"
				}

				event.ScanSummary = &domain.ScanSummary{
					TotalChecks: len(atts),
					Passed:      passed,
					Score:       score,
					Verdict:     verdict,
				}
			}

			events = append(events, event)
		}
	}

	return events, nil
}

// countedSuccessRate works out a success rate from counted outcomes: the
// attestations one agent made of one tool server. An attestation is counted
// when the server verified its signature and it was not revoked or invalidated
// since, the same attestations scanSummary.passed counts. A counted attestation
// is a success when it reported a working connection and a passed health
// check. With no counted attestation there is no rate and the result is nil,
// which leaves successRate out of the event. An agent's trust score is never
// used.
func countedSuccessRate(atts []*domain.MCPAttestation) *float64 {
	var counted, succeeded int
	for _, a := range atts {
		if a == nil || !a.SignatureVerified || !a.IsValid {
			continue
		}
		counted++
		if a.AttestationData.ConnectionSuccessful && a.AttestationData.HealthCheckPassed {
			succeeded++
		}
	}
	if counted == 0 {
		return nil
	}
	rate := float64(succeeded) / float64(counted)
	return &rate
}

// toolServerPackageIdentity returns the package ecosystem and name of a tool
// server, and false when the server has none. It reads the server's two typed
// fields, PackageEcosystem and PackageName, which hold what the caller stated
// when the server was registered or edited, and it is the one place the bridge
// reads them. A server that leaves either empty has no package identity. It
// never reads Name or URL: a name typed by an operator is not a package
// identity, and a URL does not say which ecosystem a package belongs to.
func toolServerPackageIdentity(server *domain.MCPServer) (ecosystem, name string, ok bool) {
	if server == nil || server.PackageEcosystem == "" || server.PackageName == "" {
		return "", "", false
	}
	return server.PackageEcosystem, server.PackageName, true
}

// pushBatch sends a ContributionBatch to the OpenA2A Registry.
func (s *RegistryBridgeService) pushBatch(ctx context.Context, batch *domain.ContributionBatch) error {
	body, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("failed to marshal batch: %w", err)
	}

	url := s.registryURL + "/api/v1/contribute"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "aim-server/"+registryBridgeToolVersion)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("registry returned status %d", resp.StatusCode)
	}

	return nil
}

// generateContributorToken creates a deterministic, anonymous token for an org.
// The token is a SHA-256 hash of the org UUID concatenated with a server secret,
// so the registry can correlate contributions from the same source without
// learning the org identity.
func generateContributorToken(orgID uuid.UUID, secret string) string {
	h := sha256.New()
	h.Write(orgID[:])
	h.Write([]byte(secret))
	return hex.EncodeToString(h.Sum(nil))
}
