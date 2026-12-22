package main

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSampleReplay(t *testing.T) {
	raw, err := os.ReadFile("sample/client-inbox.json")
	if err != nil {
		t.Fatal(err)
	}
	var data Dataset
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	result, err := buildQueue(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Decisions) != 24 {
		t.Fatalf("got %d decisions, want 24", len(result.Decisions))
	}
	expected := map[string]struct{ queue, related, snippet string }{
		"m01": {"consolidate", "m15", ""},
		"m03": {"priority_service", "", ""},
		"m04": {"review_draft", "", "abhi assign nahi hua"},
		"m05": {"review_draft", "", "12 December 2026, 14:00-17:00 IST"},
		"m07": {"consolidate", "m15", ""},
		"m08": {"restricted_privacy", "", ""},
		"m10": {"review_draft", "", "awaiting a part"},
		"m11": {"urgent_safety", "", ""},
		"m12": {"consolidate", "m22", ""},
		"m13": {"service_changes", "", ""},
		"m14": {"manual_review", "", ""},
		"m15": {"priority_service", "", ""},
		"m20": {"priority_service", "", ""},
		"m21": {"manual_review", "", ""},
		"m22": {"review_draft", "", "12 December 2026, 10:00-13:00 IST"},
		"m24": {"review_draft", "", "14 December 2026"},
	}
	for i, decision := range result.Decisions {
		if decision.MessageID != data.Inbox[i].ID {
			t.Fatalf("decision %d changed message order: %+v", i, decision)
		}
		if decision.Queue != "review_draft" && decision.Draft != "" {
			t.Fatalf("%s generated a draft in %s", decision.MessageID, decision.Queue)
		}
		if want, ok := expected[decision.MessageID]; ok {
			if decision.Queue != want.queue || decision.Related != want.related || !strings.Contains(decision.Draft, want.snippet) {
				t.Errorf("%s: got %+v, want %+v", decision.MessageID, decision, want)
			}
		}
	}

	output, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(output), "4521 8890") || strings.Contains(string(output), "90000 11223") {
		t.Fatal("generated queue exposed a raw identity or phone number")
	}

	checkedIn, err := os.ReadFile("sample/review-queue.json")
	if err != nil {
		t.Fatal(err)
	}
	var expectedReport ReviewQueue
	if err := json.Unmarshal(checkedIn, &expectedReport); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result, expectedReport) {
		t.Fatal("checked-in output is stale. Run go run . > sample/review-queue.json")
	}
}

func TestDraftGuardrails(t *testing.T) {
	for _, body := range []string{
		"SR-40112 status please. There are sparks coming from the unit.",
		"SR-40112 status please. My Aadhaar number is attached.",
		"SR-4011 status please.",
		"SR-40112 and SR-40144: status please.",
	} {
		route, _, _ := classify(Message{Body: body})
		if route == "" {
			t.Errorf("draft allowed for %q", body)
		}
	}

	at := time.Date(2026, 12, 11, 12, 0, 0, 0, ist)
	message := Message{Received: at, Body: "SR-40112 status please"}
	ticket := Ticket{ID: "SR-40112", Status: "scheduled", VisitDate: "2026-12-11", Slot: "10:00-13:00"}
	for _, tc := range []struct {
		name     string
		snapshot time.Time
		visit    string
		slot     string
	}{
		{"started visit", at.Add(-time.Hour), ticket.VisitDate, ticket.Slot},
		{"stale snapshot", at.Add(-25 * time.Hour), "2026-12-12", ticket.Slot},
		{"future snapshot", at.Add(time.Hour), "2026-12-12", ticket.Slot},
		{"missing slot", at.Add(-time.Hour), "2026-12-12", ""},
		{"inverted slot", at.Add(-time.Hour), "2026-12-12", "13:00-10:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checked := ticket
			checked.VisitDate, checked.Slot = tc.visit, tc.slot
			if draft, reason := statusDraft(message, checked, tc.snapshot); draft != "" || reason == "" {
				t.Errorf("got draft %q with reason %q; want blocked draft", draft, reason)
			}
		})
	}
}
