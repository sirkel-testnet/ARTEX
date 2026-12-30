package notify

import "testing"

func TestParseFilterMalformedFallsBackToMatchAll(t *testing.T) {
	// Malformed JSON, empty input, fields of the wrong type—all must degrade to a zero-value Filter,
	// i.e. "no filtering". This invariant is where "rather over-push than miss" lands:
	// If this is changed to error or partial parsing, one mistyped character from the user will silently drop all high-severity notifications.
	cases := []struct {
		name string
		raw  string
	}{
		{"Empty input", ""},
		{"Invalid JSON", `{not json`},
		{"Truncated JSON", `{"min_severity":`},
		{"Type mismatch", `{"min_severity": 123, "task_ids": "abc"}`},
		{"Top level is an array", `[1,2,3]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := ParseFilter([]byte(tc.raw))
			if f.MinSeverity != "" || len(f.TaskIDs) != 0 || len(f.AssetIDs) != 0 {
				t.Fatalf("Malformed config should degrade to a zero-value Filter, got %+v", f)
			}
			// A zero-value Filter must match any event.
			ev := Snapshot{Kind: EventFindingCreated, Severity: "low", VulnClass: "XSS"}
			if !Match(f, ev) {
				t.Fatal("A zero-value Filter should match all events")
			}
		})
	}
}

func TestMatchSeverityThreshold(t *testing.T) {
	ev := func(sev string) Snapshot {
		return Snapshot{Kind: EventFindingCreated, Severity: sev}
	}
	cases := []struct {
		min    string
		sev    string
		expect bool
	}{
		{"", "low", true},
		{"", "critical", true},
		{"high", "critical", true},
		{"high", "high", true},
		{"high", "medium", false},
		{"high", "low", false},
		{"critical", "high", false},
		{"critical", "critical", true},
		// Unknown level ordinal is 0 and should be blocked by any non-empty threshold (do not push when in doubt).
		{"low", "", false},
		{"low", "unknown", false},
		{"", "", true},
	}
	for _, tc := range cases {
		got := Match(Filter{MinSeverity: tc.min}, ev(tc.sev))
		if got != tc.expect {
			t.Errorf("min=%q sev=%q: expected %v got %v", tc.min, tc.sev, tc.expect, got)
		}
	}
}

func TestMatchScopeRestrictions(t *testing.T) {
	ev := Snapshot{
		Kind:      EventFindingCreated,
		Severity:  "high",
		TaskID:    7,
		AssetIDs:  []int64{10, 20},
		VulnClass: "SQL injection",
	}
	cases := []struct {
		name   string
		filter Filter
		expect bool
	}{
		{"Empty range = unlimited", Filter{}, true},
		{"Task matched", Filter{TaskIDs: []int64{7}}, true},
		{"Task not matched", Filter{TaskIDs: []int64{8}}, false},
		{"Multi-select task includes match", Filter{TaskIDs: []int64{8, 7}}, true},
		{"Assets overlap", Filter{AssetIDs: []int64{20, 99}}, true},
		{"No asset overlap", Filter{AssetIDs: []int64{99}}, false},
		{"Task and asset matched at the same time", Filter{TaskIDs: []int64{7}, AssetIDs: []int64{10}}, true},
		{"Task matched but asset did not match", Filter{TaskIDs: []int64{7}, AssetIDs: []int64{99}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Match(tc.filter, ev); got != tc.expect {
				t.Errorf("Expected %v, got %v", tc.expect, got)
			}
		})
	}
}

func TestMatchVulnClassKeywords(t *testing.T) {
	ev := func(class string) Snapshot {
		return Snapshot{Kind: EventFindingCreated, Severity: "high", VulnClass: class}
	}
	cases := []struct {
		name   string
		filter Filter
		class  string
		expect bool
	}{
		{"Empty include = accept all", Filter{}, "Any type", true},
		{"include matched", Filter{VulnClassInclude: []string{"SQL"}}, "SQL injection", true},
		{"include miss", Filter{VulnClassInclude: []string{"Command execution"}}, "SQL injection", false},
		{"include: any of multiple words matches", Filter{VulnClassInclude: []string{"Command execution", "SQL"}}, "SQL injection", true},
		{"Case-insensitive", Filter{VulnClassInclude: []string{"sql"}}, "SQL injection", true},
		{"Exclude match = always excluded", Filter{VulnClassExclude: []string{"Information disclosure"}}, "Information disclosure", false},
		{"exclude: allow if no match", Filter{VulnClassExclude: []string{"Information disclosure"}}, "SQL injection", true},
		// Exclusion takes precedence over inclusion: if both match, it should be excluded.
		{"Exclusion takes precedence over inclusion", Filter{
			VulnClassInclude: []string{"SQL"},
			VulnClassExclude: []string{"Injection"},
		}, "SQL injection", false},
		// Whitespace-only keywords should be ignored, otherwise it degenerates into 'matching all strings containing spaces'.
		{"Blank keywords are ignored", Filter{VulnClassInclude: []string{"", "  "}}, "SQL injection", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Match(tc.filter, ev(tc.class)); got != tc.expect {
				t.Errorf("Expected %v, got %v", tc.expect, got)
			}
		})
	}
}

func TestMatchStatusChangeRequiresOptIn(t *testing.T) {
	ev := Snapshot{Kind: EventFindingStatusChanged, Severity: "critical", FromStatus: "pending", ToStatus: "fixed"}
	// Off by default: most people who say "push vulnerabilities" mean newly discovered vulnerabilities, not a status log.
	if Match(Filter{MinSeverity: "low"}, ev) {
		t.Fatal("State change events should be skipped when not enabled")
	}
	if !Match(Filter{OnStatusChange: true}, ev) {
		t.Fatal("After enabling on_status_change, status change events should match")
	}
	// Creation events are not affected by on_status_change.
	created := Snapshot{Kind: EventFindingCreated, Severity: "critical"}
	if !Match(Filter{MinSeverity: "low"}, created) {
		t.Fatal("Creation events should not depend on on_status_change")
	}
}
