package agent

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

func TestConstraintBlockEmpty(t *testing.T) {
	if got := constraintBlock(nil); got != "" {
		t.Fatalf("nil store: %q", got)
	}
	d := testDB(t)
	defer d.Close()
	task, err := d.CreateTask("Constraint fixture", "Check the authorized endpoint", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	ts := d.Exploration(task.ExplorationID)
	if got := constraintBlock(ts); got != "" {
		t.Fatalf("empty constraints: %q", got)
	}
	if _, err = ts.AddConstraint("allow", " \t ", "human"); err != nil {
		t.Fatal(err)
	}
	if got := constraintBlock(ts); got != "" {
		t.Fatalf("blank constraint: %q", got)
	}
}

// Both execution roles consume the same operation-constraint contract. Check
// the real request assembly so a prompt fix cannot silently miss one role or
// bypass the task's existing constraint-injection switch.
func TestConstraintBlockReachesPlannerAndWorker(t *testing.T) {
	for _, role := range []string{"planner", "worker"} {
		for _, inject := range []bool{true, false} {
			name := role + "/disabled"
			if inject {
				name = role + "/enabled"
			}
			t.Run(name, func(t *testing.T) {
				d := testDB(t)
				defer d.Close()
				goal := "Read the HTTP status of the operator-authorized https://api.example.test/health."
				task, err := d.CreateTask("Constraint injection fixture", goal, nil, 0, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer d.DeleteTask(task.ID)
				ts := d.Exploration(task.ExplorationID)
				rules := []db.Constraint{
					{Kind: "allow", Text: "Public proxies may be used."},
					{Kind: "deny", Text: "Do not issue DELETE requests."},
					{Kind: "allow", Text: "ONLY api.example.test may be accessed."},
					{Kind: "allow", Text: "Authorized target scope: https://api.example.test on port 443."},
				}
				for _, r := range rules {
					if _, err = ts.AddConstraint(r.Kind, r.Text, "human"); err != nil {
						t.Fatal(err)
					}
				}
				block := constraintBlock(ts)
				if strings.Contains(block, "unless it falls within the allowed range above") {
					t.Fatal("ordinary allow entries are still treated as a complete target whitelist")
				}
				for _, semantic := range []string{"additional permission", "not a complete whitelist", "scope declaration", "every deny", "nor expands target scope", "actual destination and operation", "still denied, even", "platform authorization denial", "merely sharing infrastructure does not establish target equivalence", "stop only that action"} {
					if !strings.Contains(block, semantic) {
						t.Fatalf("missing constraint distinction: %s", semantic)
					}
				}
				requests := 0
				provider := &progressProbeProvider{response: func(_ int, req llm.CompletionRequest) (llm.Message, string, error) {
					requests++
					system := strings.Join(req.System, "\n\n")
					for _, r := range rules {
						if strings.Contains(system, r.Text) != inject {
							t.Fatalf("%s constraint injection=%v, rule=%q", role, inject, r.Text)
						}
					}
					if inject && !strings.Contains(system, block) {
						t.Fatal("the shared constraint contract was not injected intact")
					}
					if role == "planner" && inject {
						found := false
						for _, m := range req.Messages {
							for _, b := range m.Content {
								found = found || strings.Contains(b.Text, strings.TrimSpace(block))
							}
						}
						if !found {
							t.Fatal("planner goal anchor lost operation constraints")
						}
					}
					return progressText("No tools executed in this request-assembly fixture."), "end_turn", nil
				}}
				if role == "planner" {
					planner := NewPlanner(provider, "fixture", t.TempDir(), nil, 100000, 2)
					planner.SetNonStreaming(func() bool { return true })
					planner.SetConstraintInject(func() bool { return inject })
					_, _, err = planner.Plan(t.Context(), task.ID, nil, ts, goal, nil, nil, nil)
					if err != nil && !isEmptyPlanningRound(err) {
						t.Fatal(err)
					}
				} else {
					id, e := ts.AddIntent(map[string]any{"summary": goal}, 0, nil, "fixture")
					if e != nil {
						t.Fatal(e)
					}
					intent, e := ts.GetNode(id)
					if e != nil {
						t.Fatal(e)
					}
					worker := NewWorker(provider, "fixture", t.TempDir(), nil, 100000, 2)
					worker.SetNonStreaming(func() bool { return true })
					worker.SetConstraintInject(func() bool { return inject })
					if _, _, err = worker.Execute(t.Context(), "fixture-worker", task.ID, nil, ts, intent, nil, nil, nil, nil); err != nil {
						t.Fatal(err)
					}
				}
				if requests == 0 {
					t.Fatal("no assembled model request observed")
				}
			})
		}
	}
}
