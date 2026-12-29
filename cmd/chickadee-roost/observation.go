package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/plover-digital/chickadee-roost/internal/dispatch"
	"github.com/plover-digital/chickadee-roost/internal/fleet"
	"github.com/plover-digital/chickadee-roost/internal/github"
)

var assignmentPattern = regexp.MustCompile("^[a-f0-9]{32}$")
var errObservation = errors.New("registration observation unavailable")

type absenceEvidence struct {
	Version                                                                      int
	Worker                                                                       fleet.Identity
	AssignmentID, VMID, RunnerName, QueueID, ScopeURL, Label, ClientID, ScaleSet string
	InstallationID                                                               int64
	RunnerGroupID, SetID                                                         int
	ReservedAt, CompletedAt, LookupStartedAt, ObservedAt                         time.Time
}

func observeRegistration(catalog string, c dispatch.FleetConfig, id, pin string) error {
	queues, _, err := dispatch.LoadCatalog(catalog, c.ImageDigests)
	if err != nil {
		return err
	}
	return observeAssignment(c, queues, id, pin, github.CheckAbsent)
}

type absenceLookup func(context.Context, dispatch.Queue, int, string) error

func observeAssignment(c dispatch.FleetConfig, queues []dispatch.Queue, id, pin string, lookup absenceLookup) error {
	b, err := fleet.OpenForObservation(c.StateDir, c.BrokerID, c.Limits())
	if err != nil {
		return err
	}
	defer b.Close()
	f, err := os.OpenFile(filepath.Join(c.StateDir, "backend-identities.json"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 2<<20 {
		return errObservation
	}
	var archive map[string]archivedBackend
	raw, err := io.ReadAll(io.LimitReader(f, 2<<20+1))
	if err != nil || len(raw) > 2<<20 || json.Unmarshal(raw, &archive) != nil {
		return errObservation
	}
	// The broker writes canonical JSON. Refuse duplicate or unexpected keys.
	canonical, err := json.Marshal(archive)
	if err != nil || !bytes.Equal(raw, canonical) {
		return errObservation
	}
	for _, a := range b.Assignments() {
		if a.ID != id {
			continue
		}
		for _, w := range c.Workers {
			if a.Worker.WorkerID != w.Identity.WorkerID || a.Worker.BrokerID != w.Identity.BrokerID || a.Worker.Generation != w.Identity.Generation {
				continue
			}
			for _, q := range queues {
				if q.Key == a.QueueID {
					return recordObservation(c.StateDir, a, q, archive[a.QueueID], pin, time.Now, lookup)
				}
			}
		}
	}
	return errObservation
}

func recordObservation(dir string, a fleet.Assignment, q dispatch.Queue, saved archivedBackend, pin string, now func() time.Time, lookup absenceLookup) error {
	start := now().UTC()
	if !assignmentPattern.MatchString(a.ID) || a.RunnerName != "chickadee-"+a.ID || a.VMID == "" ||
		a.Phase != fleet.Complete || !a.CredentialUncertain || a.CompletedAt.IsZero() ||
		!start.After(a.CompletedAt.Add(fleet.RegistrationGuard)) || start.Before(a.RegistrationCheckedAt) {
		return errObservation
	}
	// The queue archive can change on reload. Require an independent historical pin.
	expected := fmt.Sprintf("%s:%d:%d:%d", q.ClientID, q.InstallationID, q.RunnerGroupID, saved.SetID)
	if pin != expected || saved.SetID <= 0 || saved.Queue != q || q.Key != a.QueueID ||
		q.Scope != a.ScopeURL || q.Label != a.Label || q.ImageDigest != a.Profile.Digest {
		return errObservation
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if lookup(ctx, q, saved.SetID, a.RunnerName) != nil || ctx.Err() != nil {
		return errObservation
	}
	end := now().UTC()
	if end.Before(start) || end.Sub(start) > 30*time.Second {
		return errObservation
	}
	evidence := absenceEvidence{Version: 1,
		Worker: a.Worker, AssignmentID: a.ID, VMID: a.VMID, RunnerName: a.RunnerName,
		QueueID: a.QueueID, ScopeURL: a.ScopeURL, Label: a.Label,
		ClientID: q.ClientID, ScaleSet: q.ScaleSet, InstallationID: q.InstallationID,
		RunnerGroupID: q.RunnerGroupID, SetID: saved.SetID,
		ReservedAt: a.ReservedAt, CompletedAt: a.CompletedAt,
		LookupStartedAt: start, ObservedAt: end,
	}
	return writeJSON(dir, "registration-absence-"+a.ID+".json", evidence)
}
