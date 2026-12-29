// Package usage records completed reserved VM time, never job secrets or billing.
package usage

import (
	"encoding/json"
	"errors"
	"github.com/plover-digital/chickadee/workerapi"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Record struct {
	Resources *workerapi.ResourceSummary `json:"resources,omitempty"`
	CPUs      int                        `json:"cpus,omitempty"`
	MemoryMiB int                        `json:"memory_mib,omitempty"`
	ID        string                     `json:"id"`
	Scope     string                     `json:"github_url"`
	Label     string                     `json:"label"`
	Reserved  time.Time                  `json:"reserved_at"`
	Completed time.Time                  `json:"completed_at"`
}
type Day struct {
	Date      string  `json:"date"`
	VMSeconds float64 `json:"vm_seconds"`
	VMs       int     `json:"vms"`
}

func Load(dir string) ([]Record, error) {
	file, err := os.Open(filepath.Join(dir, "usage.json"))
	if os.IsNotExist(err) {
		return []Record{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
	if err != nil || len(b) > 8<<20 {
		return nil, errors.New("usage store exceeds limit")
	}
	var records []Record
	if json.Unmarshal(b, &records) != nil || len(records) > 10000 {
		return nil, errors.New("invalid usage store")
	}
	return records, nil
}
func Append(dir string, record Record) error {
	return AppendBatch(dir, []Record{record})
}

// AppendBatch applies one reconciliation in order. The broker is the sole
// writer. Replaying completed assignments requires one read and no writes.
func AppendBatch(dir string, batch []Record) error {
	if len(batch) == 0 {
		return nil
	}
	for _, record := range batch {
		if !record.Resources.Valid() {
			return errors.New("invalid resource summary")
		}
		if record.ID == "" || record.Scope == "" || record.Label == "" || record.Reserved.IsZero() || record.Completed.Before(record.Reserved) || record.Completed.Sub(record.Reserved) > 25*time.Hour {
			return errors.New("invalid usage interval")
		}
	}
	kept, err := Load(dir)
	if err != nil {
		return err
	}
	// Use one high-water mark for the entire replay. Historical completions
	// may arrive out of order or be replayed after their ledger rows expire.
	var latest time.Time
	for _, rows := range [][]Record{kept, batch} {
		for _, r := range rows {
			if r.Completed.After(latest) {
				latest = r.Completed
			}
		}
	}
	cutoff := latest.UTC().AddDate(0, 0, -30)
	seen := make(map[string]bool, len(kept))
	live := kept[:0]
	for _, old := range kept {
		if old.Completed.Before(cutoff) {
			continue
		}
		seen[old.ID] = true
		live = append(live, old)
	}
	changed := len(live) != len(kept)
	kept = live
	for _, record := range batch {
		if record.Completed.Before(cutoff) || seen[record.ID] {
			continue
		}
		if len(kept) >= 10000 {
			return errors.New("usage store capacity reached")
		}
		kept = append(kept, record)
		seen[record.ID] = true
		changed = true
	}
	if !changed {
		return nil
	}
	b, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	if len(b) > 8<<20 {
		return errors.New("usage store exceeds limit")
	}
	file, err := os.CreateTemp(dir, ".usage-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(b); err != nil {
		file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), filepath.Join(dir, "usage.json")); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
func Aggregate(records []Record, scope string, now time.Time) []Day {
	now = now.UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	days := make([]Day, 7)
	for i := range days {
		days[i].Date = today.AddDate(0, 0, i-6).Format("2006-01-02")
	}
	for _, record := range records {
		if strings.ToLower(strings.TrimRight(record.Scope, "/")) != strings.ToLower(strings.TrimRight(scope, "/")) {
			continue
		}
		for i := range days {
			start := today.AddDate(0, 0, i-6)
			end := start.AddDate(0, 0, 1)
			lower := record.Reserved
			if lower.Before(start) {
				lower = start
			}
			upper := record.Completed
			if upper.After(end) {
				upper = end
			}
			if upper.After(lower) {
				days[i].VMSeconds += upper.Sub(lower).Seconds()
			}
			if !record.Completed.Before(start) && record.Completed.Before(end) {
				days[i].VMs++
			}
		}
	}
	return days
}
