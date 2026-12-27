package application

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
)

// statedViolationCause is the cause a request stated for the attempt it asks
// about, with the identities the service verified by a credential in that
// same request. It travels to the service on the request's context.
type statedViolationCause struct {
	kind     string
	ref      string
	verified []domain.VerifiedIdentity
}

type statedViolationCauseKey struct{}

// WithStatedViolationCause returns a context carrying the cause a request
// stated: where the attempt came from (kind) and a reference to it (ref). A
// violation the service records for a decision made with that context
// carries the cause. verified names the identities the service verified by a
// credential in this request, and nothing else: an identity a request only
// claims does not belong in it.
//
// The cause is refused, with an error wrapping
// domain.ErrViolationCauseRefused, when the kind is not one a request may
// state or the reference is the address of a machine or a network. A blank
// kind with a blank reference states no cause and returns ctx as it is.
func WithStatedViolationCause(ctx context.Context, kind, ref string, verified ...domain.VerifiedIdentity) (context.Context, error) {
	if strings.TrimSpace(kind) == "" && strings.TrimSpace(ref) == "" {
		return ctx, nil
	}
	// Validate now, so a refused cause never reaches the decision.
	if _, err := domain.NewViolationCause(kind, ref, nil); err != nil {
		return ctx, err
	}
	stated := statedViolationCause{kind: kind, ref: ref, verified: append([]domain.VerifiedIdentity(nil), verified...)}
	return context.WithValue(ctx, statedViolationCauseKey{}, stated), nil
}

// ViolationCauseFor is the cause a violation recorded for agentID under ctx
// carries: the zero value, which reads "not stated", when the request stated
// none. A cause naming another agent is never verified by the credential of
// the agent the violation is recorded against: that agent is not another one.
func ViolationCauseFor(ctx context.Context, agentID uuid.UUID) domain.ViolationCause {
	if ctx == nil {
		return domain.ViolationCause{}
	}
	stated, ok := ctx.Value(statedViolationCauseKey{}).(statedViolationCause)
	if !ok {
		return domain.ViolationCause{}
	}
	verified := make([]domain.VerifiedIdentity, 0, len(stated.verified))
	for _, identity := range stated.verified {
		if identity.Kind == domain.ViolationCauseOtherAgent && strings.EqualFold(identity.ID, agentID.String()) {
			continue
		}
		verified = append(verified, identity)
	}
	cause, err := domain.NewViolationCause(stated.kind, stated.ref, verified)
	if err != nil {
		// WithStatedViolationCause refused it already; nothing reaches here.
		return domain.ViolationCause{}
	}
	return cause
}

// noPenaltyApplied is the applied penalty of a violation whose handling
// changes no stored score.
func noPenaltyApplied() *float64 {
	none := 0.0
	return &none
}

// storeTrustScoreForViolation writes newScore as the agent's stored score for
// the violation just recorded and writes, on the record, the change that
// write made to the stored score. It is the only place an applied penalty is
// taken from, and it takes it from the store: the score before the write and
// the score after it, as the statement that wrote it read them. The score the
// request read before deciding is not used, so a score another request
// lowered in between is not counted on this record again.
//
// The value written is the one the caller worked out, as before. The error is
// the score write's. A store that does not report what its write changed, a
// violation that was not written (nil, or no id) and a change that could not
// be written on the record leave the record showing no penalty: it never
// shows one that did not land.
func storeTrustScoreForViolation(agents domain.AgentRepository, violations domain.CapabilityRepository, violation *domain.CapabilityViolation, agentID uuid.UUID, newScore float64) error {
	reporting, ok := agents.(domain.TrustScoreChangeWriter)
	if !ok {
		return agents.UpdateTrustScore(agentID, newScore)
	}
	before, after, err := reporting.UpdateTrustScoreReturningChange(agentID, newScore)
	if err != nil {
		return err
	}
	if violation == nil || violation.ID == uuid.Nil {
		return nil
	}
	applied := domain.AppliedPenaltyBetween(before, after)
	if err := violations.RecordViolationAppliedPenalty(violation.ID, applied); err != nil {
		fmt.Printf("Warning: the applied penalty of violation %s was not recorded: %v\n", violation.ID, err)
		return nil
	}
	violation.AppliedPenalty = &applied
	return nil
}
