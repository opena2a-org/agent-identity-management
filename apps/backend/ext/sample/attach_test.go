package sample

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/ext/attach"
)

// The sample of the attached-data point: a counter kept beside an agent
// through an attach.Store, under the sample's own name. The store here is in
// memory, because a file under ext may not import the server's repository.
// The repository's own tests hold the same behaviour on the table.

// counterKind is the kind of record the counter is kept beside.
const counterKind = "agent"

// memoryStore is an attach.Store over a map. Like the server's store it
// refuses a key with a part missing and a value that is not JSON.
type memoryStore struct {
	mu     sync.Mutex
	values map[attach.Key]json.RawMessage
}

var _ attach.Store = (*memoryStore)(nil)

func newMemoryStore() *memoryStore {
	return &memoryStore{values: map[attach.Key]json.RawMessage{}}
}

func checkKey(k attach.Key) error {
	if k.OrganizationID == uuid.Nil || k.RecordID == uuid.Nil || k.Kind == "" || k.Namespace == "" {
		return errors.New("the key has a part missing")
	}
	return nil
}

func (s *memoryStore) Put(_ context.Context, k attach.Key, value json.RawMessage) error {
	if err := checkKey(k); err != nil {
		return err
	}
	if !json.Valid(value) {
		return errors.New("the value is not valid JSON")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[k] = append(json.RawMessage(nil), value...)
	return nil
}

func (s *memoryStore) Get(_ context.Context, k attach.Key) (json.RawMessage, bool, error) {
	if err := checkKey(k); err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	value, found := s.values[k]
	if !found {
		return nil, false, nil
	}
	return append(json.RawMessage(nil), value...), true, nil
}

func (s *memoryStore) Delete(_ context.Context, k attach.Key) error {
	if err := checkKey(k); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, k)
	return nil
}

// counter is the value the sample keeps beside an agent.
type counter struct {
	Count int `json:"count"`
}

// counterKey is the key of the sample's counter beside one agent.
func counterKey(organizationID, agentID uuid.UUID) attach.Key {
	return attach.Key{
		OrganizationID: organizationID,
		Kind:           counterKind,
		RecordID:       agentID,
		Namespace:      New().Name(),
	}
}

// putCounter stores the counter under k.
func putCounter(t *testing.T, store attach.Store, k attach.Key, count int) {
	t.Helper()
	value, err := json.Marshal(counter{Count: count})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(context.Background(), k, value); err != nil {
		t.Fatalf("put the counter: %v", err)
	}
}

// getCounter reads the counter under k and says whether one was found.
func getCounter(t *testing.T, store attach.Store, k attach.Key) (count int, found bool) {
	t.Helper()
	value, found, err := store.Get(context.Background(), k)
	if err != nil {
		t.Fatalf("get the counter: %v", err)
	}
	if !found {
		if value != nil {
			t.Fatalf("no counter was found, and the value is %s", value)
		}
		return 0, false
	}
	var c counter
	if err := json.Unmarshal(value, &c); err != nil {
		t.Fatalf("the value got is not a counter: %v", err)
	}
	return c.Count, true
}

// A value put is the value got: nothing is found before the first Put, a
// second Put replaces the value, and Delete removes it.
func TestAttachedCounterIsReadBack(t *testing.T) {
	var store attach.Store = newMemoryStore()
	k := counterKey(uuid.New(), uuid.New())

	if _, found := getCounter(t, store, k); found {
		t.Fatal("a counter was found before any was put")
	}

	putCounter(t, store, k, 1)
	if count, found := getCounter(t, store, k); !found || count != 1 {
		t.Fatalf("got count %d, found %t; want the count 1 that was put", count, found)
	}

	putCounter(t, store, k, 2)
	if count, found := getCounter(t, store, k); !found || count != 2 {
		t.Fatalf("got count %d, found %t; want the count 2 of the second put", count, found)
	}

	if err := store.Delete(context.Background(), k); err != nil {
		t.Fatalf("delete the counter: %v", err)
	}
	if _, found := getCounter(t, store, k); found {
		t.Fatal("the counter was found after it was deleted")
	}
	if err := store.Delete(context.Background(), k); err != nil {
		t.Fatalf("delete a counter that is not there: %v", err)
	}
}

// One organisation never reads another's value, and one namespace never
// reads another's: a key that differs in the organisation id only, or in the
// namespace only, finds nothing.
func TestAttachedValueIsNotReadByAnotherOrganization(t *testing.T) {
	var store attach.Store = newMemoryStore()
	k := counterKey(uuid.New(), uuid.New())
	putCounter(t, store, k, 7)

	otherOrganization := k
	otherOrganization.OrganizationID = uuid.New()
	if count, found := getCounter(t, store, otherOrganization); found {
		t.Fatalf("another organisation read the counter, count %d", count)
	}

	otherNamespace := k
	otherNamespace.Namespace = k.Namespace + "-other"
	if count, found := getCounter(t, store, otherNamespace); found {
		t.Fatalf("another namespace read the counter, count %d", count)
	}

	// A delete through either key leaves the value where it is.
	for _, other := range []attach.Key{otherOrganization, otherNamespace} {
		if err := store.Delete(context.Background(), other); err != nil {
			t.Fatalf("delete through another key: %v", err)
		}
	}
	if count, found := getCounter(t, store, k); !found || count != 7 {
		t.Fatalf("got count %d, found %t; want the count 7 its own key put", count, found)
	}
}
