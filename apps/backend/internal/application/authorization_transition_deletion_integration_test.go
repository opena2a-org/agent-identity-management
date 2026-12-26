//go:build integration

package application

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/crypto"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/repository"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record/store"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record/transition"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// a2aService returns an A2A service that signs for the fixture's agents. It
// holds no transition recorder: signing reads an agent and writes nothing.
func (f *transitionFixture) a2aService(t *testing.T) *A2AService {
	t.Helper()
	masterKey := make([]byte, 32)
	_, err := rand.Read(masterKey)
	require.NoError(t, err)
	vault, err := crypto.NewKeyVault(base64.StdEncoding.EncodeToString(masterKey))
	require.NoError(t, err)
	return NewA2AService(nil, nil, nil, nil, nil, nil, repository.NewA2ARequestNonceRepository(f.db),
		nil, nil, nil, nil, repository.NewAgentRepository(f.db), nil, vault, nil)
}

// violate asks for a capability the agent was never granted, with the trust
// score set so that this one violation crosses the compromise threshold.
func (f *transitionFixture) violate(t *testing.T, agentID uuid.UUID) {
	t.Helper()
	_, err := f.db.Exec(`UPDATE agents SET trust_score = 0.35 WHERE id = $1`, agentID)
	require.NoError(t, err)
	res, err := f.capSvc.VerifyAction(context.Background(), agentID, "admin:exfiltrate", nil, nil, nil, nil)
	require.NoError(t, err)
	require.False(t, res.IsAuthorized)
}

func (f *transitionFixture) status(t *testing.T, agentID uuid.UUID) string {
	t.Helper()
	var status string
	require.NoError(t, f.db.QueryRow(`SELECT status FROM agents WHERE id = $1`, agentID).Scan(&status))
	return status
}

// The suspension of an agent whose violations cross the compromise threshold
// and an agent's deletion each write exactly one record with the trigger of
// its path and the agent's state before and after. A deletion's new_state is
// null, and replay ends the agent's history there. A signature asked for an
// agent that holds its own key is refused: no key is generated for it, its
// registered key stays, and no record is written.
func TestTransitionTriggerOfAServerKeyACompromiseAndADeletion(t *testing.T) {
	f := newTransitionFixture(t)
	ctx := context.Background()
	userCtx := transition.WithActor(ctx, transition.User(f.userID))
	signer := f.a2aService(t)

	before, err := transition.CurrentState(ctx, f.db, f.orgID, f.agentID)
	require.NoError(t, err)
	require.Len(t, before.Keys, 1)
	agentHeld := before.Keys[0]
	require.Equal(t, transition.KeyCustodyExternal, agentHeld.Custody)

	_, err = f.capSvc.GrantCapability(ctx, f.agentID, "files:read", nil, &f.userID, "")
	require.NoError(t, err)

	// The agent registered its own key and the server holds no private key
	// for it: a signature is refused, and the row keeps the key it had.
	var publicKey string
	require.NoError(t, f.db.QueryRow(`SELECT public_key FROM agents WHERE id = $1`, f.agentID).Scan(&publicKey))
	_, err = signer.SignA2ARequest(userCtx, f.agentID, "POST", "/a2a/tasks", []byte(`{}`))
	require.ErrorIs(t, err, ErrAgentNoServerSigningKey)
	var stillPublic string
	var encrypted sql.NullString
	require.NoError(t, f.db.QueryRow(`SELECT public_key, encrypted_private_key FROM agents WHERE id = $1`, f.agentID).Scan(&stillPublic, &encrypted))
	assert.Equal(t, publicKey, stillPublic, "a refused signature replaced the agent's registered key")
	assert.False(t, encrypted.Valid && encrypted.String != "", "a refused signature stored a server key")

	// A violation that crosses the threshold suspends the agent; a later one
	// finds it suspended and leaves it as it is.
	f.violate(t, f.agentID)
	assert.Equal(t, "suspended", f.status(t, f.agentID))
	f.violate(t, f.agentID)

	// A revoked agent that crosses the threshold stays revoked.
	revoked := uuid.New()
	f.insertAgent(t, revoked)
	require.NoError(t, f.agentSvc.RevokeAgent(userCtx, revoked))
	f.violate(t, revoked)
	assert.Equal(t, "revoked", f.status(t, revoked))

	require.NoError(t, f.agentSvc.DeleteAgent(userCtx, f.agentID))
	var rows int
	require.NoError(t, f.db.QueryRow(`SELECT COUNT(*) FROM agents WHERE id = $1`, f.agentID).Scan(&rows))
	assert.Zero(t, rows)
	require.NoError(t, f.db.QueryRow(`SELECT COUNT(*) FROM agent_capabilities WHERE agent_id = $1`, f.agentID).Scan(&rows))
	assert.Zero(t, rows)

	got := f.transitions(t)
	require.Len(t, got, 4, "one record per change, none for a change that changed nothing or for a refused signature")
	user, system := "user:"+f.userID.String(), "system"
	var mine []transitionRecord
	for _, r := range got {
		if r.Agent == f.agentID.String() {
			mine = append(mine, r)
		} else {
			assert.Equal(t, revoked.String(), r.Agent)
			assert.Equal(t, "agent_revoked", r.Trigger, "the revoked agent's only record is its revocation")
		}
	}
	require.Len(t, mine, 3)
	want := []struct{ trigger, actor string }{
		{"direct_grant", user},
		{"compromise_suspension", system},
		{"agent_deleted", user},
	}
	for i, w := range want {
		r := mine[i]
		assert.Equal(t, w.trigger, r.Trigger, "seq %d", r.Seq)
		assert.Equal(t, w.actor, r.Actor, "seq %d", r.Seq)
		assert.False(t, r.PreviousNull, "seq %d", r.Seq)
		if i > 0 {
			assert.Equal(t, mine[i-1].New, r.Previous, "seq %d: previous_state is not the new_state before it", r.Seq)
		}
	}

	// The agent's key is the one it registered, through every record.
	suspension := mine[1]
	assert.Equal(t, []transition.Key{agentHeld}, suspension.Previous.Opena2a.Keys)
	assert.Equal(t, "verified", suspension.Previous.Opena2a.Status)
	assert.Equal(t, "suspended", suspension.New.Opena2a.Status)
	assert.Equal(t, []string{"files:read"}, suspension.New.Opena2a.GrantedScope)
	assert.Empty(t, suspension.New.Scope)
	assert.Equal(t, []transition.Key{agentHeld}, suspension.New.Opena2a.Keys)

	deletion := mine[2]
	assert.True(t, deletion.NewNull, "a deletion's new_state is null")
	assert.Equal(t, "suspended", deletion.Previous.Opena2a.Status)

	replayed, err := transition.CheckReplay(ctx, f.db, f.orgID, f.keys.publicKey())
	require.NoError(t, err)
	assert.True(t, replayed.Deleted[f.agentID])
	_, held := replayed.States[f.agentID]
	assert.False(t, held, "a deleted agent has no state")
	require.Len(t, replayed.Seqs[f.agentID], 4, "the opening state and the three changes")
	assert.Equal(t, "revoked", replayed.States[revoked].Status)
}

// With record writes failing, a deletion is refused and changes nothing,
// while a compromise suspension commits without its record, is counted and
// writes a SECURITY line that names the agent. A signature asked for an agent
// that holds its own key is refused as it is with records being written: it
// reaches no record write, so it is not counted as a failed one.
func TestTransitionTriggerOfAServerKeyOrADeletionIsRefusedWhenTheRecordPathFails(t *testing.T) {
	f := newTransitionFixture(t)
	ctx := context.Background()
	userCtx := transition.WithActor(ctx, transition.User(f.userID))
	signer := f.a2aService(t)

	_, err := f.capSvc.GrantCapability(ctx, f.agentID, "files:read", nil, &f.userID, "")
	require.NoError(t, err)
	before, err := transition.CurrentState(ctx, f.db, f.orgID, f.agentID)
	require.NoError(t, err)

	f.keys.setFail(errors.New("record key unavailable"))

	_, err = signer.SignA2ARequest(userCtx, f.agentID, "POST", "/a2a/tasks", []byte(`{}`))
	require.ErrorIs(t, err, ErrAgentNoServerSigningKey)
	var encrypted sql.NullString
	require.NoError(t, f.db.QueryRow(`SELECT encrypted_private_key FROM agents WHERE id = $1`, f.agentID).Scan(&encrypted))
	assert.False(t, encrypted.Valid && encrypted.String != "", "a refused server key was stored")

	err = f.agentSvc.DeleteAgent(userCtx, f.agentID)
	require.ErrorIs(t, err, transition.ErrRecordUnavailable)
	unchanged, err := transition.CurrentState(ctx, f.db, f.orgID, f.agentID)
	require.NoError(t, err, "a refused deletion deleted the agent")
	assert.True(t, transition.Equal(before, unchanged), "a refused change changed the agent")

	f.violate(t, f.agentID)
	assert.Equal(t, "suspended", f.status(t, f.agentID))

	assert.Zero(t, f.failures(t, store.ClassExpansion, store.ReasonSigner), "a refused signature attempts no record")
	assert.Equal(t, float64(1), f.failures(t, store.ClassDestruction, store.ReasonSigner))
	assert.Equal(t, float64(1), f.failures(t, store.ClassReduction, store.ReasonSigner))
	require.Len(t, f.transitions(t), 1, "only the grant made before the fault has a record")

	var lines []string
	for _, line := range strings.Split(f.logs.String(), "\n") {
		if strings.HasPrefix(line, "SECURITY "+transition.EventTransitionUnrecorded) {
			lines = append(lines, line)
		}
	}
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], "trigger=compromise_suspension")
	assert.Contains(t, lines[0], "organization="+f.orgID.String())
	assert.Contains(t, lines[0], "subject="+f.agentID.String())
	assert.NotContains(t, lines[0], f.userID.String())
}

// A deletion whose statement leaves the agent in place is refused. Once an
// agent's records end in its deletion, a row with its id in the tables is a
// mismatch, and a record after the deletion breaks continuity.
func TestTransitionTriggerReplayEndsAnAgentAtItsDeletion(t *testing.T) {
	f := newTransitionFixture(t)
	ctx := context.Background()
	userCtx := transition.WithActor(ctx, transition.User(f.userID))

	trace, err := transition.NewTraceID()
	require.NoError(t, err)
	_, err = f.rec.Record(ctx, transition.Change{
		OrganizationID: f.orgID,
		AgentID:        f.agentID,
		Trigger:        transition.TriggerAgentDeleted,
		Actor:          transition.User(f.userID),
		TraceID:        trace,
		Apply:          func(context.Context, *sql.Tx) error { return nil },
	})
	require.ErrorIs(t, err, transition.ErrInvalidChange)
	assert.Empty(t, f.transitions(t))

	require.NoError(t, f.agentSvc.DeleteAgent(userCtx, f.agentID))
	_, err = transition.CheckReplay(ctx, f.db, f.orgID, f.keys.publicKey())
	require.NoError(t, err)

	// A path that writes no record puts a row with the deleted agent's id back.
	f.insertAgent(t, f.agentID)
	_, err = transition.CheckReplay(ctx, f.db, f.orgID, f.keys.publicKey())
	var mismatch *transition.MismatchError
	require.True(t, errors.As(err, &mismatch), "want *MismatchError, got %v", err)
	assert.Equal(t, f.agentID, mismatch.AgentID)
	assert.True(t, mismatch.Deleted)

	require.NoError(t, f.agentSvc.SuspendAgent(userCtx, f.agentID))
	_, err = transition.Replay(ctx, f.db, f.orgID, f.keys.publicKey())
	var broken *transition.ContinuityError
	require.True(t, errors.As(err, &broken), "want *ContinuityError, got %v", err)
	assert.Equal(t, f.agentID, broken.AgentID)
	// Seq 1 is the agent's opening state, seq 2 its deletion.
	assert.Equal(t, int64(3), broken.Seq)
	assert.Equal(t, int64(2), broken.PreviousSeq)
}

// deletedAgentEntry reports whether deleted_agent_revocations holds an entry
// for the agent, and removes it when the test ends.
func (f *transitionFixture) deletedAgentEntry(t *testing.T, agentID uuid.UUID) bool {
	t.Helper()
	t.Cleanup(func() { _, _ = f.db.Exec(`DELETE FROM deleted_agent_revocations WHERE agent_id = $1`, agentID) })
	var held bool
	require.NoError(t, f.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM deleted_agent_revocations WHERE agent_id = $1)`, agentID).Scan(&held))
	return held
}

// With a transition recorder, a deletion whose record cannot be written
// deletes nothing, writes no revocation list entry and asks the Registry
// nothing. Once the record can be written, the deletion writes the entry in
// the transaction of the delete, the signed list's store reads it, and one
// request for the Registry is stored. The Registry is the test's own store.
func TestTransitionTriggerOfADeletionListsTheAgentAndAsksTheRegistryOnlyWhenItIsRecorded(t *testing.T) {
	f := newTransitionFixture(t)
	ctx := context.Background()
	userCtx := transition.WithActor(ctx, transition.User(f.userID))
	requests := newMemoryRegistryATCRevocationStore()
	f.agentSvc.SetRegistryATCRevocations(NewRegistryATCRevocations(requests, newFakeRegistryATCRevoker()))
	list := repository.NewIssuerRevocationListRepository(f.db)
	listed := func() bool {
		live, err := list.LiveRevoked(ctx, IssuerRevocationEntryLife)
		require.NoError(t, err)
		for _, agent := range live {
			if agent.ID == f.agentID {
				return true
			}
		}
		return false
	}

	f.keys.setFail(errors.New("record key unavailable"))
	err := f.agentSvc.DeleteAgent(userCtx, f.agentID)
	require.ErrorIs(t, err, transition.ErrRecordUnavailable)
	assert.Equal(t, "verified", f.status(t, f.agentID), "a refused deletion deleted the agent")
	assert.False(t, f.deletedAgentEntry(t, f.agentID), "a refused deletion wrote a revocation list entry")
	assert.False(t, listed())
	assert.False(t, requests.stored(f.agentID), "a refused deletion stored a request for the Registry")

	f.keys.setFail(nil)
	require.NoError(t, f.agentSvc.DeleteAgent(userCtx, f.agentID))
	var rows int
	require.NoError(t, f.db.QueryRow(`SELECT COUNT(*) FROM agents WHERE id = $1`, f.agentID).Scan(&rows))
	assert.Zero(t, rows)
	assert.True(t, f.deletedAgentEntry(t, f.agentID), "the deletion wrote no revocation list entry")
	assert.True(t, listed(), "the signed list's store does not read the deleted agent")
	assert.True(t, requests.stored(f.agentID), "the deletion stored no request for the Registry")

	// An agent revoked before it is deleted has its request made once, at
	// the revocation: the test's store holds one, and the deletion adds none.
	revoked := uuid.New()
	f.insertAgent(t, revoked)
	require.NoError(t, f.agentSvc.RevokeAgent(userCtx, revoked))
	require.True(t, requests.stored(revoked))
	requests.mu.Lock()
	delete(requests.rows, revoked)
	requests.mu.Unlock()
	require.NoError(t, f.agentSvc.DeleteAgent(userCtx, revoked))
	assert.True(t, f.deletedAgentEntry(t, revoked))
	assert.False(t, requests.stored(revoked), "the deletion of a revoked agent stored a second request for the Registry")
}
