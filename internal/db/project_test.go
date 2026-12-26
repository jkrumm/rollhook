package db

import (
	"slices"
	"testing"
	"time"
)

// addProjectJobs stores old successful jobs of the service web of one compose file: two of project a, two of
// project b and one from before the project was recorded.
func addProjectJobs(t *testing.T, store *Store) {
	t.Helper()
	base := time.Now().UTC().Add(-90 * 24 * time.Hour)
	for i, j := range []struct{ id, project string }{{"none", ""}, {"a1", "a"}, {"b1", "b"}, {"a2", "a"}, {"b2", "b"}} {
		job := makeJob(j.id, "app", "app:"+j.id)
		job.CreatedAt = base.Add(time.Duration(i) * time.Hour)
		job.UpdatedAt = job.CreatedAt
		if err := store.Insert(job); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateDiscovery(j.id, "/srv/app/compose.yml", "web", j.project); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateStatus(j.id, StatusSuccess, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func idsOf(jobs []Job) []string {
	ids := make([]string, len(jobs))
	for i, j := range jobs {
		ids[i] = j.ID
	}
	return ids
}

func TestTwoProjectsOfOneFileSeeOnlyTheirOwnJobs(t *testing.T) {
	store := newTestStore(t)
	addProjectJobs(t, store)
	for project, want := range map[string][]string{"a": {"a2", "a1", "none"}, "b": {"b2", "b1", "none"}} {
		history, err := store.ListForService("/srv/app/compose.yml", "web", project, 0)
		if got := idsOf(history); err != nil || !slices.Equal(got, want) {
			t.Errorf("history of %s = %v (%v), want %v", project, got, err, want)
		}
		filtered, err := store.ListFiltered(JobFilter{Service: "web", Project: project}, 0)
		if got := idsOf(filtered); err != nil || !slices.Equal(got, want) {
			t.Errorf("jobs of %s = %v (%v), want %v", project, got, err, want)
		}
	}
}

func TestPruneJobs_KeepsTheRollbackTargetsOfEachProject(t *testing.T) {
	store := newTestStore(t)
	addProjectJobs(t, store)
	if _, err := store.PruneJobs(t.TempDir(), 30, 1); err != nil {
		t.Fatal(err)
	}
	left, err := store.ListFiltered(JobFilter{}, 0)
	if got, want := idsOf(left), []string{"b2", "a2", "none"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("jobs left = %v (%v), want %v", got, err, want)
	}
}
