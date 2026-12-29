package executor

import (
	"errors"
	"strings"
	"testing"
)

func TestPlanRender(t *testing.T) {
	plan := &Plan{Modules: []PlannedModule{
		{Name: "noop", Type: "debug", HostPlans: map[string]HostPlan{
			"b": {},
		}},
		{Name: "change", Type: "file", HostPlans: map[string]HostPlan{
			"b": {WillChange: true, Changes: []string{"Create /tmp/x"}},
			"a": {WillChange: true, Changes: []string{"Set mode"}},
		}},
		{Name: "broken", Type: "stat", HostPlans: map[string]HostPlan{
			"a": {Error: errors.New("boom")},
		}},
	}}

	compact := plan.Render(false)
	if strings.Contains(compact, "Step: noop") {
		t.Fatalf("compact plan should omit unchanged steps:\n%s", compact)
	}
	if !strings.Contains(compact, "Step: broken") || !strings.Contains(compact, "Error: boom") {
		t.Fatalf("compact plan should include errors:\n%s", compact)
	}
	if strings.Index(compact, "Host: a") > strings.Index(compact, "Host: b") {
		t.Fatalf("hosts should be sorted:\n%s", compact)
	}
	if !strings.Contains(compact, "Steps: 3 | Hosts: 2 | Changed: 2 | Errors: 1 | Unchanged: 1") {
		t.Fatalf("unexpected summary:\n%s", compact)
	}

	full := plan.String()
	if !strings.Contains(full, "Step: noop") || !strings.Contains(full, "No changes required") {
		t.Fatalf("full plan should include unchanged steps:\n%s", full)
	}
}
