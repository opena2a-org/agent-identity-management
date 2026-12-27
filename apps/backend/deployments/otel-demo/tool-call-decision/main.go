// Command tool-call-decision shows the tool call decision event arriving at an
// OpenTelemetry collector. It makes three decisions with the server's own
// authorization engine over an agent held in memory (an allowed call, a denied
// one and one let through in monitoring mode) and exports them with the
// server's own OTLP exporters.
//
//	go run ./deployments/otel-demo/tool-call-decision
//	go run ./deployments/otel-demo/tool-call-decision -endpoint <collector URL>
//
// Without -endpoint it starts a small OTLP receiver of its own on a loopback
// port, needs neither Docker nor a network, and prints each event as it came
// off the wire. With -endpoint it sends to that collector, for example the
// demo stack's.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	collectorlogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	collectormetrics "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	collectortraces "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/grpc"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/telemetry"
)

const serviceName = "aim-tool-call-decision-demo"

func main() {
	endpoint := flag.String("endpoint", "", "OTLP gRPC endpoint of a running collector; empty starts a receiver here")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := run(ctx, *endpoint, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "tool-call-decision:", err)
		os.Exit(1)
	}
}

// run makes the decisions and exports them to endpoint, or to a receiver of
// its own, whose events it prints to out.
func run(ctx context.Context, endpoint string, out io.Writer) error {
	var local *receiver
	if endpoint == "" {
		var err error
		if local, err = startReceiver(); err != nil {
			return err
		}
		defer local.server.Stop()
		endpoint = "http://" + local.address
	}

	shutdown, err := telemetry.Init(ctx, telemetry.Config{ServiceName: serviceName, Endpoint: endpoint})
	if err != nil {
		return err
	}
	telemetry.SetToolCallDecisionEvents(true)
	defer telemetry.SetToolCallDecisionEvents(false)
	decideErr := decide(ctx)
	// Shutdown exports what is still queued.
	if err := errors.Join(decideErr, shutdown(ctx)); err != nil {
		return err
	}

	if local == nil {
		fmt.Fprintf(out, "sent to %s as service.name=%s\n", endpoint, serviceName)
		return nil
	}
	events := local.received()
	for _, event := range events {
		fmt.Fprintf(out, "%s  trace_id=%x span_id=%x\n", event.EventName, event.TraceId, event.SpanId)
		for _, attr := range event.Attributes {
			fmt.Fprintf(out, "    %s = %s\n", attr.Key, attr.Value.GetStringValue())
		}
	}
	fmt.Fprintf(out, "%d events received over OTLP\n", len(events))
	return nil
}

// decide asks the engine for the three decisions.
func decide(ctx context.Context) error {
	store := &memoryStore{agents: map[uuid.UUID]*domain.Agent{}, orgs: map[uuid.UUID]*domain.Organization{}}
	verified := store.add(domain.AgentStatusVerified, domain.EnforcementModeStrict)
	pending := store.add(domain.AgentStatusPending, domain.EnforcementModeMonitoring)

	agents := application.NewAgentService(agentRepo{store: store}, nil, nil, nil, nil, nil,
		capabilityRepo{}, nil, nil, nil, orgRepo{store: store}, nil)
	engine := application.NewFGAEngine(nil, agents, slog.New(slog.DiscardHandler))
	defer func() { _ = engine.Shutdown(ctx) }()

	for _, req := range []application.FGARequest{
		{AgentID: verified, Capability: grantedTool, Resource: "customers"},
		{AgentID: verified, Capability: ungrantedTool, Resource: "customers"},
		{AgentID: pending, Capability: grantedTool, Resource: "customers"},
	} {
		if _, err := engine.Authorize(ctx, &req); err != nil {
			return err
		}
	}
	return nil
}

// The tools of the demo: both are registered, and the agents hold the first.
const (
	grantedTool   = "db:read"
	ungrantedTool = "db:export"
)

// memoryStore holds the demo's agents and their organizations. The
// repositories over it implement what a decision reads; any other method of
// the embedded nil interface panics.
type memoryStore struct {
	agents map[uuid.UUID]*domain.Agent
	orgs   map[uuid.UUID]*domain.Organization
}

func (s *memoryStore) add(status domain.AgentStatus, mode domain.EnforcementMode) uuid.UUID {
	org := &domain.Organization{ID: uuid.New(), EnforcementMode: mode}
	agent := &domain.Agent{ID: uuid.New(), OrganizationID: org.ID, Status: status, Capabilities: []string{grantedTool, ungrantedTool}}
	s.orgs[org.ID], s.agents[agent.ID] = org, agent
	return agent.ID
}

type agentRepo struct {
	domain.AgentRepository
	store *memoryStore
}

func (r agentRepo) GetByID(id uuid.UUID) (*domain.Agent, error) { return r.store.agents[id], nil }

type orgRepo struct {
	domain.OrganizationRepository
	store *memoryStore
}

func (r orgRepo) GetByID(id uuid.UUID) (*domain.Organization, error) { return r.store.orgs[id], nil }

type capabilityRepo struct{ domain.CapabilityRepository }

func (capabilityRepo) GetActiveCapabilitiesByAgentID(id uuid.UUID) ([]*domain.AgentCapability, error) {
	return []*domain.AgentCapability{{ID: uuid.New(), AgentID: id, CapabilityType: grantedTool}}, nil
}

// receiver is an OTLP gRPC endpoint that keeps the events it is sent and
// accepts everything else.
type receiver struct {
	collectorlogs.UnimplementedLogsServiceServer
	server  *grpc.Server
	address string

	mu     sync.Mutex
	events []*logspb.LogRecord
}

func startReceiver() (*receiver, error) {
	// Port 0: the system picks a free one.
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	r := &receiver{server: grpc.NewServer(), address: listener.Addr().String()}
	collectorlogs.RegisterLogsServiceServer(r.server, r)
	collectortraces.RegisterTraceServiceServer(r.server, acceptTraces{})
	collectormetrics.RegisterMetricsServiceServer(r.server, acceptMetrics{})
	go func() { _ = r.server.Serve(listener) }()
	return r, nil
}

func (r *receiver) Export(_ context.Context, req *collectorlogs.ExportLogsServiceRequest) (*collectorlogs.ExportLogsServiceResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, resource := range req.ResourceLogs {
		for _, scope := range resource.ScopeLogs {
			for _, record := range scope.LogRecords {
				if record.EventName != "" {
					r.events = append(r.events, record)
				}
			}
		}
	}
	return &collectorlogs.ExportLogsServiceResponse{}, nil
}

func (r *receiver) received() []*logspb.LogRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*logspb.LogRecord(nil), r.events...)
}

type acceptTraces struct {
	collectortraces.UnimplementedTraceServiceServer
}

func (acceptTraces) Export(context.Context, *collectortraces.ExportTraceServiceRequest) (*collectortraces.ExportTraceServiceResponse, error) {
	return &collectortraces.ExportTraceServiceResponse{}, nil
}

type acceptMetrics struct {
	collectormetrics.UnimplementedMetricsServiceServer
}

func (acceptMetrics) Export(context.Context, *collectormetrics.ExportMetricsServiceRequest) (*collectormetrics.ExportMetricsServiceResponse, error) {
	return &collectormetrics.ExportMetricsServiceResponse{}, nil
}
