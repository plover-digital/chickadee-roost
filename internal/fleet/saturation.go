package fleet

// Worker API v1 permits at most 1024 records. The worker retains terminal
// tombstones until a generation change fences every request from the old one.
const workerJournalLimit = 1024

// The caller also requires authenticated Status(not_found) for this exact ID.
// Neither age, a missing record alone nor failure to reach a worker suffices.
func fullJournalExcludes(a Assignment, s Inventory) bool {
	if a.Phase != Intent || a.VMID != "" || a.CredentialUncertain || a.Resources != nil ||
		a.GitHubCompletedRevision != 0 || !a.CompletedAt.IsZero() || !a.RegistrationCheckedAt.IsZero() ||
		s.Identity != a.Worker || !s.Draining || s.Used != (CapacityUsed{}) || len(s.Records) != workerJournalLimit {
		return false
	}
	matched := false
	for _, p := range s.Profiles {
		if p.Ready != 0 || p.Booting != 0 {
			return false
		}
		if p.ID == a.WorkerProfileID && sameProfile(p.Profile, a.Profile) {
			matched = true
		}
	}
	if !matched {
		return false
	}
	ids := make(map[string]bool, workerJournalLimit)
	vms := make(map[string]bool, workerJournalLimit)
	for _, r := range s.Records {
		q := r.Request
		if q.Identity != a.Worker || r.State != "terminal" || r.CompletedAt.IsZero() || q.AssignmentID == a.ID || q.AssignmentID == "" || q.VMID == "" || ids[q.AssignmentID] || vms[q.VMID] {
			return false
		}
		ids[q.AssignmentID] = true
		vms[q.VMID] = true
	}
	return true
}
