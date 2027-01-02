package tracker_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/byranZA/smith/internal/tracker"
)

func TestDiscoverNamesTheWorkBranchBeforeApplyingTriageLabels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		gh     *fakeGH
		number int
		title  string
	}{
		{"native parent", childOf(74, "Widgets"), 74, "Widgets"},
		{"fallback parent", &fakeGH{replies: map[string]string{
			specView(82):                        `{"number":82,"title":"Fix","body":"Part of #74","labels":[{"name":"spec"}]}`,
			"issue view 74 --json number,title": `{"number":74,"title":"Widgets"}`,
		}}, 74, "Widgets"},
		{"standalone", &fakeGH{replies: map[string]string{specView(82): `{"number":82,"title":"Fix"}`}}, 82, "Fix"},
		{"issue with children", parentOf(82, `{"name":"ready-for-agent"}`), 82, "Widgets"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, err := tracker.NewGitHub(tt.gh, tracker.DefaultLabels()).Discover(t.Context(), 82)
			if err != nil {
				t.Fatalf("Discover(82) error = %v", err)
			}
			n, title := d.WorkBranchIssue()
			if n != tt.number || title != tt.title {
				t.Errorf("Discover(82).WorkBranchIssue() = %d, %q, want %d, %q", n, title, tt.number, tt.title)
			}
		})
	}
}

func TestReadRefusesAChildMadeASpecByTheSelectedLabel(t *testing.T) {
	t.Parallel()
	gh := childOf(74, "Widgets")
	d, err := tracker.NewGitHub(gh, tracker.DefaultLabels()).Discover(t.Context(), 82)
	if err != nil {
		t.Fatalf("Discover(82) error = %v", err)
	}
	selected := tracker.NewGitHub(gh, tracker.Labels{Spec: "ready-for-agent", Agent: "queued", Human: "manual"})
	got, err := selected.Read(t.Context(), d)
	want := `#82 belongs to #74 but the selected spec label "ready-for-agent" makes #82 a spec on its own branch`
	if err == nil || err.Error() != want {
		t.Errorf("Read(#82) = %+v, %v, want refusal %q", got, err, want)
	}
}

func TestReadUsesTheSelectedAudienceForTheChildAlone(t *testing.T) {
	t.Parallel()
	gh := childOf(74, "Widgets")
	d, err := tracker.NewGitHub(gh, tracker.DefaultLabels()).Discover(t.Context(), 82)
	if err != nil {
		t.Fatalf("Discover(82) error = %v", err)
	}
	selected := tracker.NewGitHub(gh, tracker.Labels{Spec: "plan", Agent: "queued", Human: "ready-for-agent"})
	got, err := selected.Read(t.Context(), d)
	want := tracker.Execution{Number: 74, Title: "Widgets", Single: true, Tasks: []tracker.Task{
		{Number: 82, Title: "Task 82", Open: true, For: tracker.Human, Labels: []string{"ready-for-agent"}},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Read(#82) = %+v, %v, want %+v, nil", got, err, want)
	}
}

func TestDiscoverKeepsAnIssueWithFallbackChildrenOnItsOwnBranch(t *testing.T) {
	t.Parallel()
	gh := childOf(74, "Widgets")
	gh.replies[`issue list --state all --limit 1000 --search "Part of #82" in:body --json number,body`] = `[{"number":83,"body":"Part of #82"}]`
	gh.replies[taskView(83)] = agentTask(83, "OPEN", `{"nodes":[],"totalCount":0}`)
	trackerGH := tracker.NewGitHub(gh, tracker.DefaultLabels())
	d, err := trackerGH.Discover(t.Context(), 82)
	if err != nil {
		t.Fatalf("Discover(82) error = %v", err)
	}
	n, title := d.WorkBranchIssue()
	if n != 82 || title != "Task 82" {
		t.Fatalf("Discover(82).WorkBranchIssue() = %d, %q, want 82, Task 82", n, title)
	}
	got, err := trackerGH.Read(t.Context(), d)
	want := tracker.Execution{Number: 82, Title: "Task 82", Tasks: []tracker.Task{
		{Number: 83, Title: "Task 83", Open: true, For: tracker.Agent, Labels: []string{"ready-for-agent"}},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Read(#82) = %+v, %v, want %+v, nil", got, err, want)
	}
}

func TestDiscoverRefusesAMissingFallbackParent(t *testing.T) {
	t.Parallel()
	gh := &fakeGH{replies: map[string]string{specView(82): `{"number":82,"title":"Fix","body":"Part of #74"}`}}
	_, err := tracker.NewGitHub(gh, tracker.DefaultLabels()).Discover(t.Context(), 82)
	var missing *tracker.NotFoundError
	if !errors.As(err, &missing) || missing.Number != 74 {
		t.Errorf("Discover(82) error = %v, want missing parent #74", err)
	}
}
