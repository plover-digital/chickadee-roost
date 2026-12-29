package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/plover-digital/chickadee-roost/internal/dispatch"
	"github.com/plover-digital/chickadee-roost/internal/fleet"
)

func TestObservation(t *testing.T) {
	id := strings.Repeat("a", 32)
	done := time.Unix(12345, 0).UTC()
	q := dispatch.Queue{Key: "org|test", Scope: "org", Label: "test", ScaleSet: "test", ClientID: "app", InstallationID: 2, RunnerGroupID: 3, ImageDigest: "image", KeyFile: "private-key-path"}
	for _, scenario := range []string{"success", "boundary", "early", "terminal", "certain", "runner", "queue", "archive", "pin", "lookup", "clock", "write"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			a := fleet.Assignment{ID: id, RunnerName: "chickadee-" + id, VMID: "vm", Worker: fleet.Identity{BrokerID: "broker", WorkerID: "worker", Generation: 4}, ScopeURL: q.Scope, QueueID: q.Key, Label: q.Label, Profile: fleet.Profile{Digest: "image"}, Phase: fleet.Complete, CredentialUncertain: true, ReservedAt: done.Add(-time.Minute), CompletedAt: done}
			saved := archivedBackend{Queue: q, SetID: 5}
			pin := "app:2:3:5"
			start := done.Add(fleet.RegistrationGuard + time.Second)
			path := filepath.Join(dir, "registration-absence-"+id+".json")
			switch scenario {
			case "boundary":
				start = done.Add(fleet.RegistrationGuard)
			case "early":
				start = done
			case "terminal":
				a.Phase = fleet.Terminal
			case "certain":
				a.CredentialUncertain = false
			case "runner":
				a.RunnerName = "other"
			case "queue":
				a.ScopeURL = "other"
			case "archive":
				saved.Queue.InstallationID++
			case "pin":
				pin = "app:2:3:6"
			case "write":
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			before := a
			called := false
			err := recordObservation(dir, a, q, saved, pin, func() time.Time {
				if called && scenario == "clock" {
					return start.Add(-time.Second)
				}
				return start
			}, func(ctx context.Context, got dispatch.Queue, set int, name string) error {
				if called || got != q || set != 5 || name != a.RunnerName {
					t.Fatal("wrong lookup")
				}
				called = true
				if scenario == "lookup" {
					return errors.New("private diagnostic")
				}
				return nil
			})
			if a != before {
				t.Fatal("history changed")
			}
			data, readErr := os.ReadFile(path)
			if scenario != "success" {
				if err == nil || readErr == nil || strings.Contains(err.Error(), "private") {
					t.Fatal("unsafe result")
				}
				if called != (scenario == "lookup" || scenario == "clock" || scenario == "write") {
					t.Fatal("unexpected lookup")
				}
				return
			}
			var got absenceEvidence
			if err != nil || !called || readErr != nil || json.Unmarshal(data, &got) != nil || got.Version != 1 || got.Worker != a.Worker || got.AssignmentID != id || got.VMID != "vm" || got.SetID != 5 || !got.ObservedAt.Equal(start) || strings.Contains(string(data), q.KeyFile) {
				t.Fatal("invalid observation", err)
			}
			if st, e := os.Stat(path); e != nil || st.Mode().Perm() != 0600 {
				t.Fatal("unsafe mode")
			}
		})
	}
}

func TestObservationJournal(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c := dispatch.FleetConfig{StateDir: dir, BrokerID: "broker", Workers: make([]dispatch.WorkerConfig, 1)}
	c.Budget.MaxVMs, c.Budget.MaxCPUs, c.Budget.MaxMemoryMiB = 1, 1, 1024
	w := &c.Workers[0].Identity
	w.BrokerID, w.WorkerID, w.Generation = "broker", "worker", 4
	q := dispatch.Queue{Key: "org|test", Scope: "org", Label: "test", ScaleSet: "test", ClientID: "app", InstallationID: 2, RunnerGroupID: 3, ImageDigest: "image"}
	id := strings.Repeat("b", 32)
	a := fleet.Assignment{ID: id, RunnerName: "chickadee-" + id, VMID: "vm", Worker: fleet.Identity{BrokerID: "broker", WorkerID: "worker", Generation: 4}, ScopeURL: q.Scope, QueueID: q.Key, Label: q.Label, Profile: fleet.Profile{Digest: "image", CPUs: 1, MemoryMiB: 1024, DiskGiB: 8}, Phase: fleet.Complete, CredentialUncertain: true, ReservedAt: time.Now().UTC().Add(-time.Hour), CompletedAt: time.Now().UTC().Add(-time.Hour / 2), DemandRevision: 1, LastDemandRevision: 1}
	state := struct {
		Version     int
		BrokerID    string
		Assignments []fleet.Assignment
	}{1, c.BrokerID, []fleet.Assignment{a}}
	if err := writeJSON(dir, "assignments.json", state); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(dir, "backend-identities.json", map[string]archivedBackend{q.Key: {Queue: q, SetID: 5}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	run := func() error {
		return observeAssignment(c, []dispatch.Queue{q}, id, "app:2:3:5", func(context.Context, dispatch.Queue, int, string) error { calls++; return nil })
	}
	b, err := fleet.Open(dir, c.BrokerID, c.Limits())
	if err != nil {
		t.Fatal(err)
	}
	if run() == nil {
		t.Fatal("ignored lock")
	}
	b.Close()
	w.Generation++
	if run() == nil {
		t.Fatal("ignored generation")
	}
	w.Generation--
	if err := run(); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	b, err = fleet.Open(dir, c.BrokerID, c.Limits())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if got := b.Assignments(); len(got) != 1 || got[0] != a {
		t.Fatal("history changed on reopen")
	}
}
