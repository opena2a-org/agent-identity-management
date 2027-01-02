package telemetry

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests read the server's source. A function that calls one of
// decisionCalls takes part in deciding what an agent may do. It either emits
// the tool call decision event itself, and is in toolCallEmitSites, or it is in
// notToolCallAnswers with the reason it does not. A path added later is in
// neither and fails. What they cannot see is a path that decides without
// calling any of these: add the call it decides with to decisionCalls.

// decisionCalls are the functions and methods, by name, that check an agent's
// grants, its status or its policies.
var decisionCalls = map[string]bool{
	"Authorize": true, "VerifyCapability": true, "VerifyAction": true, "VerifyMCPCapability": true, "CheckA2ASecurity": true,
	"DecisionPermitted": true, "decisionPermittedFor": true, "checkCapability": true,
	"HasCapability": true, "HasCapabilityNoAlert": true, "hasCapability": true, "matchesCapability": true,
	"GetActiveCapabilitiesByAgentID": true, "EvaluateCapabilityViolation": true,
	"AgentStatusPermitsAuth": true, "statusRefusalAuditEntry": true,
}

// toolCallEmitSites are the functions that answer an agent's tool call and emit
// the event: every use of the table outside this package.
var toolCallEmitSites = []string{
	"internal/application/fga_engine.go FGAEngine.Authorize",
	"internal/interfaces/http/handlers/action_request_statement.go VerificationHandler.createVerificationFromStatement",
	"internal/interfaces/http/handlers/agent_handler.go AgentHandler.VerifyCapability",
	"internal/interfaces/http/handlers/verification_handler.go VerificationHandler.CreateVerification",
	"internal/interfaces/http/handlers/verification_handler.go VerificationHandler.decideAndRecord",
}

const (
	partOfDecision = "part of a decision; the function that answers the call emits: "
	notAToolCall   = "not a tool call: "
)

var notToolCallAnswers = map[string]string{
	"internal/application/agent_decision_status.go AgentService.DecisionPermitted":            partOfDecision + "FGAEngine.Authorize",
	"internal/application/agent_decision_status.go AgentService.decisionPermittedFor":         partOfDecision + "FGAEngine.Authorize, or the caller of VerifyCapability",
	"internal/application/agent_has_capability_no_alert.go AgentService.HasCapabilityNoAlert": partOfDecision + "decideAndRecord, which asks it whether to raise an alert",
	"internal/application/agent_service.go AgentService.HasCapability":                        partOfDecision + "FGAEngine.Authorize",
	"internal/application/agent_service.go AgentService.VerifyCapability":                     partOfDecision + "AgentHandler.VerifyCapability or decideAndRecord",
	"internal/application/capability_grant_kind.go AgentService.executionModeFor":             partOfDecision + "decideAndRecord, which reads the mode from the grant report",
	"internal/application/fga_engine.go FGAEngine.checkCapability":                            partOfDecision + "FGAEngine.Authorize",
	"internal/interfaces/http/handlers/authorize_handler.go AuthorizeHandler.Authorize":       partOfDecision + "FGAEngine.Authorize, whose answer it returns unchanged",

	"internal/application/agent_registered_tool_name.go AgentService.RegisteredToolName": "reads the registered name for the event and decides nothing",
	"internal/application/agent_service.go AgentService.detectHoneytoken":                "raises the honeytoken alert and changes no answer",
	"internal/application/agent_service.go AgentService.CreateCapabilityViolation":       "writes a violation record; nothing calls it",
	"internal/application/capability_service.go CapabilityService.VerifyAction":          "runs for no request (uncalled_service_methods.tsv)",
	"internal/application/capability_service.go CapabilityService.GetAgentCapabilities":  "lists an agent's grants",
	"internal/application/capability_service.go CapabilityService.MarkHoneytoken":        "an admin marks a grant",
	"internal/application/granted_capabilities.go activeCapabilityTokens":                "lists an agent's grants for its credential and card",

	"internal/application/a2a_service.go agentStatusRefusal":                                           notAToolCall + "a request between two agents",
	"internal/application/a2a_service.go A2AService.AutoAttestAfterTask":                               notAToolCall + "one agent's attestation of another",
	"internal/application/a2a_service.go A2AService.VerifyA2ARequest":                                  notAToolCall + "the signature of a request between two agents",
	"internal/domain/a2a_delegation_chain.go delegationHopError":                                       notAToolCall + "one hop of a delegation between agents",
	"internal/domain/mcp_attestation.go MCPAttestation.CountsTowardConsensus":                          notAToolCall + "whether an attestation of an MCP server counts",
	"internal/application/workload_enrollment_service.go WorkloadEnrollmentService.Enroll":             notAToolCall + "enrolment",
	"internal/application/a2a_service.go A2AService.CheckA2ASecurity":                                  notAToolCall + "a request between two agents",
	"internal/interfaces/http/handlers/a2a_handler.go A2AHandler.CheckSecurity":                        notAToolCall + "a request between two agents",
	"internal/interfaces/http/handlers/mcp_handler.go MCPHandler.VerifyMCPCapability":                  notAToolCall + "asks about an MCP server, and names no agent",
	"internal/application/secrets_service.go SecretsService.Resolve":                                   notAToolCall + "hands an agent a stored credential",
	"internal/application/workload_enrollment_service.go AgentService.heldCapabilityTypes":             notAToolCall + "enrolment",
	"internal/application/agent_identity_challenge_service.go trustedEd25519Key":                       notAToolCall + "proof of an agent's identity",
	"internal/application/atc_issuance_service.go ATCIssuanceService.IssueForAgent":                    notAToolCall + "issues a credential",
	"internal/infrastructure/atc/agent_status_revocation.go AgentStatusRevocation.AgentRevoked":        notAToolCall + "whether a credential is revoked",
	"internal/interfaces/http/middleware/agent_status.go agentStatusPermitsAuth":                       notAToolCall + "authentication",
	"internal/interfaces/http/middleware/service_principal.go ServicePrincipalMiddleware":              notAToolCall + "authentication",
	"internal/interfaces/http/handlers/aip_handler.go AIPHandler.ResolveDID":                           notAToolCall + "an agent's public identity document",
	"internal/interfaces/http/handlers/oauth_token_handler.go OAuthTokenHandler.processTokenRequest":   notAToolCall + "issues a token",
	"internal/interfaces/http/handlers/verification_handler.go VerificationHandler.GetVerificationSDK": notAToolCall + "reads a decision already made",
}

// sourceFunction is one declared function of the server.
type sourceFunction struct {
	key  string // file, a space, Receiver.Name
	body *ast.BlockStmt
}

func sourceFunctions(t *testing.T, files map[string]string) []sourceFunction {
	t.Helper()
	var functions []sourceFunction
	fset := token.NewFileSet()
	for name, src := range files {
		file, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			key := fn.Name.Name
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				receiver := fn.Recv.List[0].Type
				if star, ok := receiver.(*ast.StarExpr); ok {
					receiver = star.X
				}
				if ident, ok := receiver.(*ast.Ident); ok {
					key = ident.Name + "." + key
				}
			}
			functions = append(functions, sourceFunction{key: name + " " + key, body: fn.Body})
		}
	}
	sort.Slice(functions, func(i, j int) bool { return functions[i].key < functions[j].key })
	return functions
}

func calledName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		return fun.Sel.Name
	}
	return ""
}

// firstCall returns the position of the first call to a function names holds,
// and whether it is inside a deferred function.
func firstCall(body ast.Node, names map[string]bool) (pos token.Pos, deferred bool) {
	var deferSpans [][2]token.Pos
	ast.Inspect(body, func(n ast.Node) bool {
		if d, ok := n.(*ast.DeferStmt); ok {
			deferSpans = append(deferSpans, [2]token.Pos{d.Pos(), d.End()})
		}
		call, ok := n.(*ast.CallExpr)
		if ok && names[calledName(call)] && (pos == token.NoPos || call.Pos() < pos) {
			pos = call.Pos()
		}
		return true
	})
	for _, span := range deferSpans {
		deferred = deferred || (pos >= span[0] && pos < span[1])
	}
	return pos, deferred
}

// returnsBetween counts the function's own returns after from and before to,
// except those of an `if err != nil`: a decision that failed answers 500.
func returnsBetween(body ast.Node, from, to token.Pos) int {
	count := 0
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.IfStmt:
			if cond, ok := n.Cond.(*ast.BinaryExpr); ok && cond.Op == token.NEQ {
				x, xOK := cond.X.(*ast.Ident)
				y, yOK := cond.Y.(*ast.Ident)
				if xOK && yOK && x.Name == "err" && y.Name == "nil" {
					return false
				}
			}
		case *ast.ReturnStmt:
			if n.Pos() > from && n.Pos() < to {
				count++
			}
		}
		return true
	})
	return count
}

// toolCallSites returns the functions of files that emit the event, and one
// sentence for each function that decides without emitting and is not in
// exempt, that begins a call and does not emit it, or that can return between
// the decision and the event.
func toolCallSites(functions []sourceFunction, exempt map[string]string) (emitting, faults []string) {
	for _, fn := range functions {
		decides, _ := firstCall(fn.body, decisionCalls)
		begins, _ := firstCall(fn.body, map[string]bool{"BeginToolCall": true})
		emits, deferred := firstCall(fn.body, map[string]bool{"EmitDecision": true})
		if begins != token.NoPos || emits != token.NoPos {
			emitting = append(emitting, fn.key)
			if begins == token.NoPos || emits == token.NoPos {
				faults = append(faults, fn.key+" calls one of BeginToolCall and EmitDecision without the other")
			} else if n := returnsBetween(fn.body, decides, emits); decides != token.NoPos && !deferred && n > 0 {
				faults = append(faults, fmt.Sprintf("%s has %d returns between the decision and the event", fn.key, n))
			}
			continue
		}
		if decides != token.NoPos && exempt[fn.key] == "" {
			faults = append(faults, fn.key+" decides and emits no tool call decision event")
		}
	}
	return emitting, faults
}

// serverSource reads the server's own Go source, tests aside, keyed by its
// path in apps/backend. This package is left out: it is the emitter.
func serverSource(t *testing.T) map[string]string {
	t.Helper()
	const root = "../.."
	files := map[string]string{}
	for _, dir := range []string{"internal", "cmd"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil || strings.HasPrefix(filepath.ToSlash(rel), "internal/telemetry/") {
				return err
			}
			raw, err := os.ReadFile(path)
			files[filepath.ToSlash(rel)] = string(raw)
			return err
		}))
	}
	require.Greater(t, len(files), 100, "the server's source was not found")
	return files
}

func TestToolCallDecision_EveryDecisionPathEmitsTheEvent(t *testing.T) {
	functions := sourceFunctions(t, serverSource(t))
	emitting, faults := toolCallSites(functions, notToolCallAnswers)
	assert.Empty(t, faults, "emit the event (BeginToolCall, then EmitDecision with the answer given), or give the reason in notToolCallAnswers")
	assert.Equal(t, toolCallEmitSites, emitting, "the emit sites that use the table")

	decides := map[string]bool{}
	for _, fn := range functions {
		if pos, _ := firstCall(fn.body, decisionCalls); pos != token.NoPos {
			decides[fn.key] = true
		}
	}
	for key, reason := range notToolCallAnswers {
		assert.True(t, decides[key], "%s is exempt and no longer decides anything; remove its row", key)
		assert.NotEmpty(t, reason, key)
	}
}

// A decision path planted without the event fails, in each form it can take.
func TestToolCallDecision_APlantedPathWithoutTheEventIsAFault(t *testing.T) {
	const begin, emit = "ctx, call := telemetry.BeginToolCall(ctx)\n", "call.EmitDecision(ctx, facts, answer)\n"
	const decide = "ok, _, _, err := h.agents.VerifyCapability(ctx, id, name, res, nil, ip)\n"
	const failed = "if err != nil { return err }\n"
	for _, tc := range []struct{ name, body, fault string }{
		{"no event", decide + failed + "return answerWith(ok)", "decides and emits no tool call decision event"},
		{"by the grants alone", "g, _ := h.repo.GetActiveCapabilitiesByAgentID(id)\nreturn answerWith(len(g) > 0)", "decides and emits no tool call decision event"},
		{"begun and never emitted", begin + decide + failed + "return answerWith(ok)", "without the other"},
		{"a denial returned before the event", begin + decide + failed + "if !ok { return refuse() }\n" + emit + "return nil", "1 returns between"},
		{"emitted", begin + decide + failed + emit + "return answerWith(ok)", ""},
		{"emitted by a deferred function", begin + "defer func() { " + emit + " }()\n" + decide + "if !ok { return refuse() }\nreturn nil", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"planted.go": "package p\nfunc (h *Handler) Decide(ctx C) error {\n" + tc.body + "\n}\n"}
			_, faults := toolCallSites(sourceFunctions(t, files), notToolCallAnswers)
			if tc.fault == "" {
				assert.Empty(t, faults)
				return
			}
			require.Len(t, faults, 1)
			assert.Contains(t, faults[0], "planted.go Handler.Decide")
			assert.Contains(t, faults[0], tc.fault)
		})
	}
}

// The names that belong to the event alone are written in the table's file and
// in no other source file, the demo's and the documentation's included, so a
// rename is a change of one file. docs/DEPLOYMENT.md alone lists them too, for
// operators; sdk/typescript/tests/docs-decision-event-attributes.test.ts fails
// when its list and the table differ.
func TestToolCallDecisionNames_AreWrittenOnlyInTheTable(t *testing.T) {
	names := ToolCallDecisionNames
	files := serverSource(t)
	for _, path := range []string{
		"../../deployments/otel-demo/README.md", "../../deployments/otel-demo/tool-call-decision/main.go",
		"../../docs/OBSERVABILITY.md", "../../../../CHANGELOG.md", "../../.env.example",
		"tool_call_decision.go", "genai_attrs.go", "init.go",
	} {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		files[path] = string(raw)
	}
	for _, name := range []string{names.Event.Name, names.Decision.Name, names.Rule.Name, names.ToolName.Name} {
		for path, src := range files {
			assert.NotContains(t, src, name, path)
		}
	}
	require.Equal(t, 10, reflect.TypeOf(names).NumField(), "a row was added: decide whether its name belongs in this test")
}
