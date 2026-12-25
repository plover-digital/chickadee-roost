package usage

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func sampleBatch(n int) []Record {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := make([]Record, n)
	for i := range rows {
		rows[i] = Record{ID: fmt.Sprint(i), Scope: "https://github.com/example", Label: "medium", Reserved: now, Completed: now.Add(time.Minute)}
	}
	return rows
}
func TestBatchReplay(t *testing.T) {
	d := t.TempDir()
	rows := sampleBatch(3)
	rows[2].Completed = rows[2].Completed.AddDate(0, 0, 31)
	rows[2].Reserved = rows[2].Reserved.AddDate(0, 0, 31)
	if err := AppendBatch(d, []Record{rows[0], rows[0], rows[1], rows[2]}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(d)
	if err != nil || !slices.Equal(got, rows[2:]) {
		t.Fatal(got, err)
	}
	name := filepath.Join(d, "usage.json")
	before, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err = AppendBatch(d, rows[2:]); err != nil {
		t.Fatal(err)
	}
	if AppendBatch(d, []Record{rows[0], {}}) == nil {
		t.Fatal("invalid batch accepted")
	}
	after, err := os.Stat(name)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("unexpected write")
	}
}
func BenchmarkUsageReplay(b *testing.B) {
	for _, batch := range []bool{false, true} {
		b.Run(fmt.Sprintf("batch=%t", batch), func(b *testing.B) {
			d := b.TempDir()
			rows := sampleBatch(1400)
			if err := AppendBatch(d, rows); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if batch {
					if err := AppendBatch(d, rows); err != nil {
						b.Fatal(err)
					}
				} else {
					for _, r := range rows {
						if err := Append(d, r); err != nil {
							b.Fatal(err)
						}
					}
				}
			}
		})
	}
}
