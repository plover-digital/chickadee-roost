package fleet

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ArchiveSettled runs on the single reconciliation loop only after usage
// publication succeeds. No active recovery ever depends on an archive file.
func (b *Broker) ArchiveSettled(now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lock == nil || b.failed {
		return errors.New("broker unavailable for archival")
	}
	if len(b.assignments) < 2048 {
		info, err := os.Stat(filepath.Join(b.dir, "assignments.json"))
		if os.IsNotExist(err) && len(b.assignments) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Size() < 4<<20 {
			return nil
		}
	}
	// Retain the highest durable revision for each queue, including all
	// credits at that revision. The listener seeds its next revision from it.
	high := map[string]uint64{}
	for _, a := range b.assignments {
		high[a.QueueID] = max(high[a.QueueID], a.LastDemandRevision)
	}
	var history, keep []Assignment
	for _, a := range b.assignments {
		if a.Phase != Complete || a.CredentialUncertain || a.VMID == "" ||
			!now.After(a.CompletedAt.Add(10*time.Minute)) || a.LastDemandRevision >= high[a.QueueID] {
			keep = append(keep, a)
		} else {
			history = append(history, a)
		}
	}
	if len(history) == 0 {
		return nil
	}
	raw, err := json.Marshal(journal{1, b.id, history})
	if err != nil {
		return err
	}
	name := fmt.Sprintf("completed-%x.json", sha256.Sum256(raw))
	// Sync the history first. A crash before the second rename can leave
	// overlapping records, which are never treated as another usage source.
	if err = writeSnapshot(b.dir, name, raw); err != nil {
		return err
	}
	b.assignments = keep
	return b.persist()
}
