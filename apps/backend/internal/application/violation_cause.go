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

// recordAppliedPenalty writes, on the violation record, the change its
// handling made to the stored score from before to after. It is called only
// after the new score was stored, so a record never shows a penalty that did
// not land. A violation that was not written (no id) has no record to carry
// it. A failure leaves the record showing no penalty and is logged.
func recordAppliedPenalty(repo domain.CapabilityRepository, violation *domain.CapabilityViolation, before, after float64) {
	applied := domain.AppliedPenaltyBetween(before, after)
	if violation == nil || violation.ID == uuid.Nil {
		return
	}
	if err := repo.RecordViolationAppliedPenalty(violation.ID, applied); err != nil {
		fmt.Printf("Warning: the applied penalty of violation %s was not recorded: %v\n", violation.ID, err)
		return
	}
	violation.AppliedPenalty = &applied
}
