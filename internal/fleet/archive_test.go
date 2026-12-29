package fleet

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArchiveRestart(t *testing.T) {
	b, w, _, d := fixture(t)
	now := time.Now().UTC()
	for i := 0; i < 4096; i++ {
		id := fmt.Sprint(i)
		b.assignments = append(b.assignments, Assignment{ID: id, VMID: id, RunnerName: "runner" + id, ScopeURL: d.ScopeURL, QueueID: d.QueueID, Label: d.Label, Profile: d.Profile, Worker: w.inventory.Identity, Phase: Complete, ReservedAt: now.Add(-time.Hour), CompletedAt: now.Add(-30 * time.Minute), DemandRevision: 1, LastDemandRevision: 1})
	}
	b.assignments[0].Phase = Delivered
	b.assignments[0].CompletedAt = time.Time{}
	b.assignments[1].CredentialUncertain = true
	b.assignments[2].CompletedAt = now.Add(-10 * time.Minute)
	b.assignments[3].LastDemandRevision = 2
	b.assignments[4].QueueID = "other"
	b.assignments[5].VMID = ""
	b.assignments[6].LastDemandRevision = 2
	if err := b.persist(); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(b.dir, "assignments.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ArchiveSettled(now); err != nil {
		t.Fatal(err)
	}
	paths, _ := filepath.Glob(filepath.Join(b.dir, "completed-*.json"))
	if len(paths) != 1 {
		t.Fatal("missing history")
	}
	var part journal
	raw, err := os.ReadFile(paths[0])
	if err != nil || json.Unmarshal(raw, &part) != nil || len(part.Assignments) != 4089 || part.BrokerID != b.id {
		t.Fatal("archive contents")
	}
	if st, e := os.Stat(paths[0]); e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("unsafe archive permissions")
	}
	b.Close()
	// Simulate interruption between the two durable renames.
	if err := writeSnapshot(b.dir, "assignments.json", original); err != nil {
		t.Fatal(err)
	}
	r, err := Open(b.dir, b.id, b.limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Assignments()) != 4096 {
		t.Fatal("archive overrode active state")
	}
	if err := r.ArchiveSettled(now); err != nil {
		t.Fatal(err)
	}
	r.Close()
	r, err = Open(b.dir, b.id, b.limits)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(r.Assignments()) != 7 || r.completedCredits(d.QueueID, 2) != 2 {
		t.Fatal("recovery lost credits")
	}
	for i, a := range r.Assignments() {
		if a.ID != fmt.Sprint(i) {
			t.Fatal("lost protected record")
		}
	}
	if paths, _ := filepath.Glob(filepath.Join(b.dir, "completed-*.json")); len(paths) != 1 {
		t.Fatal("duplicate snapshot")
	}
}
