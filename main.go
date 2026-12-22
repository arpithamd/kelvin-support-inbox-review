package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

type Message struct {
	ID       string    `json:"id"`
	Received time.Time `json:"received"`
	Subject  string    `json:"subject"`
	Body     string    `json:"body"`
}

type Ticket struct {
	ID        string `json:"ticket"`
	Status    string `json:"status"`
	VisitDate string `json:"visit_date"`
	Slot      string `json:"slot"`
}

type Dataset struct {
	Inbox  []Message `json:"inbox"`
	Export struct {
		At      time.Time `json:"exported_at"`
		Tickets []Ticket  `json:"tickets"`
	} `json:"open_tickets_export"`
}

type Decision struct {
	MessageID string `json:"message_id"`
	Queue     string `json:"queue"`
	Reason    string `json:"reason"`
	Ticket    string `json:"ticket,omitempty"`
	Related   string `json:"related_message_id,omitempty"`
	Draft     string `json:"draft,omitempty"`
}

type ReviewQueue struct {
	SnapshotAt time.Time      `json:"ticket_snapshot_at"`
	Counts     map[string]int `json:"counts"`
	Decisions  []Decision     `json:"decisions"`
}

var (
	ticketRef     = regexp.MustCompile(`(?i)\bsr[- ]([0-9]+)\b`)
	ticketID      = regexp.MustCompile(`^SR-[0-9]{5}$`)
	safety        = regexp.MustCompile(`\b(burning|burnt|smoke|sparks?|electric shock|fire|safe to use)\b`)
	identity      = regexp.MustCompile(`\b(aadhaar|aadhar|passport|identity document)\b|\b[0-9]{4}[ -]?[0-9]{4}[ -]?[0-9]{4}\b`)
	complaint     = regexp.MustCompile(`\b(consumer forum|rude|extra in cash|leaking|third (visit|mail)|very disappointed)\b`)
	statusRequest = regexp.MustCompile(`\b(status|any update|scheduled|service date|confirm(ed)? (the date|for)|where is my technician|when (will|he)|kab (hoga|aayega)|is it tomorrow)\b`)
	hindi         = regexp.MustCompile(`\bkab (hoga|aayega)\b`)
	slotFormat    = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]-([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

var ist = time.FixedZone("IST", 5*60*60+30*60)

// This allowlist only covers the observed status requests. Unknown intent and
// conflicting ticket references stay in the team's queue.
func classify(message Message) (queue, reason, ref string) {
	content := strings.ToLower(message.Subject + "\n" + message.Body)
	switch {
	case safety.MatchString(content):
		return "urgent_safety", "Possible appliance safety incident", ""
	case identity.MatchString(content):
		return "restricted_privacy", "Possible identity document or number", ""
	case complaint.MatchString(content):
		return "priority_service", "Complaint, repeated failure, or conduct allegation", ""
	case strings.Contains(content, "refund"):
		return "refunds", "Requires order and refund records", ""
	case strings.Contains(content, "cancel"):
		return "service_changes", "Requested cancellation requires verification and action", ""
	case strings.Contains(content, "invoice") && strings.Contains(content, "overdue"):
		return "accounts_payable", "Supplier payment reminder", ""
	case strings.Contains(content, "partnership"):
		return "business_inquiries", "Commercial outreach", ""
	case strings.Contains(content, "book installation"):
		return "service_intake", "New installation request", ""
	case !statusRequest.MatchString(content):
		return "manual_review", "Outside the supported status workflow", ""
	}

	var exact string
	for _, match := range ticketRef.FindAllStringSubmatch(content, -1) {
		if len(match[1]) != 5 {
			return "manual_review", "Incomplete service ticket reference", ""
		}
		candidate := "SR-" + match[1]
		if exact != "" && exact != candidate {
			return "manual_review", "Multiple service ticket references", ""
		}
		exact = candidate
	}
	if exact == "" {
		return "manual_review", "No exact service ticket reference", ""
	}
	return "", "", exact
}

func statusDraft(message Message, ticket Ticket, snapshot time.Time) (draft, reason string) {
	if snapshot.IsZero() || snapshot.After(message.Received) || message.Received.Sub(snapshot) > 24*time.Hour {
		return "", "Ticket snapshot is unavailable or stale for this message"
	}
	isHindi := hindi.MatchString(strings.ToLower(message.Subject + "\n" + message.Body))
	switch ticket.Status {
	case "scheduled":
		date, err := time.ParseInLocation("2006-01-02", ticket.VisitDate, ist)
		if err != nil || !slotFormat.MatchString(ticket.Slot) || ticket.Slot[:5] >= ticket.Slot[6:] {
			return "", "Scheduled visit has incomplete or invalid details"
		}
		start, _ := time.ParseDuration(strings.ReplaceAll(ticket.Slot[:5], ":", "h") + "m")
		if !date.Add(start).After(message.Received) {
			return "", "The visit window has started. Verify dispatch before replying"
		}
		if isHindi {
			return fmt.Sprintf("Namaste, hamare service record mein %s ki visit %s ko %s IST ke beech scheduled hai. Technician ka exact arrival time abhi confirm nahi hai.", ticket.ID, date.Format("2 January 2006"), ticket.Slot), ""
		}
		return fmt.Sprintf("Hi, our service record shows %s scheduled for %s, %s IST. We don't have a confirmed arrival time within that window.", ticket.ID, date.Format("2 January 2006"), ticket.Slot), ""
	case "unassigned":
		if ticket.VisitDate != "" || ticket.Slot != "" {
			return "", "Unassigned ticket has conflicting visit details"
		}
		if isHindi {
			return fmt.Sprintf("Namaste, hamare service record mein %s ke liye technician abhi assign nahi hua hai. Visit ka samay confirm nahi hai.", ticket.ID), ""
		}
		return fmt.Sprintf("Hi, our service record shows that a technician has yet to be assigned to %s. A visit time is still unconfirmed.", ticket.ID), ""
	case "awaiting_part":
		if ticket.VisitDate != "" || ticket.Slot != "" {
			return "", "Ticket awaiting a part has conflicting visit details"
		}
		return fmt.Sprintf("Hi, our service record shows %s is awaiting a part. We don't have a confirmed visit date yet.", ticket.ID), ""
	default:
		return "", "Ticket status requires human interpretation"
	}
}

func buildQueue(data Dataset) (ReviewQueue, error) {
	queue := ReviewQueue{
		SnapshotAt: data.Export.At,
		Counts:     map[string]int{},
		Decisions:  make([]Decision, len(data.Inbox)),
	}
	if len(data.Inbox) == 0 || data.Export.At.IsZero() {
		return queue, fmt.Errorf("expected an inbox and a timestamped service ticket export")
	}

	tickets := make(map[string]Ticket, len(data.Export.Tickets))
	for _, ticket := range data.Export.Tickets {
		if _, exists := tickets[ticket.ID]; exists || !ticketID.MatchString(ticket.ID) {
			return queue, fmt.Errorf("ticket export has an invalid or duplicate ticket ID")
		}
		tickets[ticket.ID] = ticket
	}

	// Work newest first so one ticket never gets competing status drafts.
	// Preserve input order in the final report for easy review.
	order := make([]int, len(data.Inbox))
	ids := make(map[string]bool, len(data.Inbox))
	for i, message := range data.Inbox {
		if message.ID == "" || message.Received.IsZero() || ids[message.ID] {
			return queue, fmt.Errorf("inbox has a missing or duplicate message ID or missing timestamp")
		}
		ids[message.ID] = true
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		return data.Inbox[order[i]].Received.After(data.Inbox[order[j]].Received)
	})

	latestStatus := make(map[string]string)
	for _, i := range order {
		message := data.Inbox[i]
		destination, reason, ref := classify(message)
		decision := Decision{MessageID: message.ID, Queue: destination, Reason: reason, Ticket: ref}

		// A newer complaint with a single valid ticket reference also blocks
		// older routine drafts on that ticket. Safety and privacy stay separate.
		if destination == "priority_service" {
			matches := ticketRef.FindAllStringSubmatch(message.Body, -1)
			if len(matches) == 1 && len(matches[0][1]) == 5 {
				ref := "SR-" + matches[0][1]
				decision.Ticket = ref
				if _, seen := latestStatus[ref]; !seen {
					latestStatus[ref] = message.ID
				}
			}
		}

		if destination == "" {
			switch ticket, found := tickets[ref]; {
			case !found:
				decision.Queue, decision.Reason = "manual_review", "Referenced ticket is absent from the export"
			case latestStatus[ref] != "":
				decision.Queue, decision.Reason = "consolidate", "Review together with the newer message"
				decision.Related = latestStatus[ref]
			default:
				latestStatus[ref] = message.ID
				decision.Draft, decision.Reason = statusDraft(message, ticket, data.Export.At)
				decision.Queue = "manual_review"
				if decision.Draft != "" {
					decision.Queue, decision.Reason = "review_draft", "Exact ticket match. Verify customer and current status before sending"
				}
			}
		}
		queue.Decisions[i] = decision
		queue.Counts[decision.Queue]++
	}
	return queue, nil
}

func run(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var data Dataset
	if err := json.Unmarshal(raw, &data); err != nil {
		return fmt.Errorf("invalid inbox JSON: %w", err)
	}
	queue, err := buildQueue(data)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(queue)
}

func main() {
	input := flag.String("input", "sample/client-inbox.json", "path to the inbox and service ticket export")
	flag.Parse()
	if err := run(*input); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
