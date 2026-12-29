package fleet

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func saturated(t *testing.T) (*Broker, *fakeWorker, *fakeBackend, Demand) {
	t.Helper()
	b, w, api, d := fixture(t)
	w.inventory.Draining = true
	w.inventory.Used = CapacityUsed{}
	w.inventory.Profiles[0].Ready = 0
	for i := range workerJournalLimit {
		id := fmt.Sprintf("old-%04d", i)
		w.records[id] = Record{Request: Request{AssignmentID: id, VMID: "vm-" + id, Identity: w.inventory.Identity, ProfileDigest: d.Profile.Digest, CPUs: 4, MemoryMiB: 8192, DiskGiB: 48}, State: "terminal", CompletedAt: time.Now().UTC()}
	}
	b.assignments = []Assignment{{ID: "absent", RunnerName: "chickadee-absent", QueueID: d.QueueID, ScopeURL: d.ScopeURL, Label: d.Label, Profile: d.Profile, Worker: w.inventory.Identity, WorkerProfileID: d.Profile.ID, Phase: Intent, DemandRevision: 1, LastDemandRevision: 1, ReservedAt: time.Now().UTC()}}
	if err := b.persist(); err != nil {
		t.Fatal(err)
	}
	return b, w, api, d
}

func TestFullJournalRecoveryAndRestart(t *testing.T) {
	b, w, api, d := saturated(t)
	_, spare, _, _ := fixture(t)
	spare.inventory.Identity.WorkerID = "worker-b"
	workers := map[string]Worker{"worker-a": w, "worker-b": spare}
	backends := map[string]Backend{d.QueueID: api}
	sync := func() {
		t.Helper()
		if err := b.Sync(t.Context(), []Demand{d}, workers, backends); err != nil {
			t.Fatal(err)
		}
	}
	w.unavailable = true
	sync()
	if spare.reserve != 0 {
		t.Fatal("partition released capacity")
	}
	w.unavailable = false
	sync()
	if w.reserve != 0 || spare.deliver != 1 || api.jit != 1 || len(b.assignments) != 1 || b.assignments[0].Worker != spare.inventory.Identity {
		t.Fatal("no safe replacement")
	}
	b.Close()
	var err error
	b, err = Open(b.dir, b.id, b.limits)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	sync()
	if api.jit != 1 || len(b.assignments) != 1 {
		t.Fatal("duplicate after restart")
	}
}

type statusFailure struct{ *fakeWorker }

func (w statusFailure) Status(context.Context, string) (Record, error) {
	return Record{}, errors.New("timeout")
}

func TestFullJournalNeedsDefinitiveAbsence(t *testing.T) {
	b, w, api, d := saturated(t)
	if err := b.Sync(t.Context(), []Demand{d}, map[string]Worker{"worker-a": statusFailure{w}}, map[string]Backend{d.QueueID: api}); err != nil {
		t.Fatal(err)
	}
	if len(b.assignments) != 1 || b.assignments[0].ID != "absent" {
		t.Fatal("lost uncertain intent")
	}
	s, _ := w.Inventory(t.Context())
	s.Draining = false
	s.Profiles[0].Ready = 1
	if _, _, ok := b.place(d.Profile, map[string]Inventory{"worker-a": s}, []string{"worker-a"}); ok {
		t.Fatal("placed on legacy full worker")
	}
}

func TestJournalExclusionGuard(t *testing.T) {
	b, w, _, _ := saturated(t)
	for _, kind := range []string{"short", "duplicate", "bound", "uncertain", "active", "present", "generation", "live", "profile", "open", "used", "completed"} {
		a := b.assignments[0]
		s, _ := w.Inventory(t.Context())
		s.Profiles = append([]ProfileInventory(nil), s.Profiles...)
		switch kind {
		case "short":
			s.Records = s.Records[1:]
		case "duplicate":
			s.Records[0] = s.Records[1]
		case "bound":
			a.VMID = "vm"
		case "uncertain":
			a.CredentialUncertain = true
		case "active":
			s.Records[0].State = "reserved"
		case "present":
			s.Records[0].Request.AssignmentID = a.ID
		case "generation":
			s.Identity.Generation++
		case "live":
			a.Phase = Delivered
		case "profile":
			s.Profiles[0].Digest = "changed"
		case "open":
			s.Draining = false
		case "used":
			s.Used.VMs = 1
		case "completed":
			a.GitHubCompletedRevision = 1
		}
		if fullJournalExcludes(a, s) {
			t.Fatalf("unsafe retirement: %s", kind)
		}
	}
}
