package payments

import (
	"context"
	"testing"
)

// stages returns the stages of the reminders that are due now.
func (h *harness) stages() []string {
	h.t.Helper()
	list, err := h.s.Reminders(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, r := range list {
		if r.UserID != 7 || r.Name != "pro" || r.Plan.ID != "pro" {
			h.t.Errorf("reminder about the wrong thing: %+v", r)
		}
		out = append(out, r.Stage)
	}
	return out
}

func is(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestRemindersForAccessBoughtForAFixedTime(t *testing.T) {
	h := newHarness(t)
	h.apply(paidEvent("evt_1", "pi_1", "pro-30d", 1000))

	// With weeks left nobody is bothered.
	if got := h.stages(); len(got) != 0 {
		t.Fatalf("with 30 days left: %v", got)
	}
	// A week left: once.
	h.advance(24 * day)
	if got := h.stages(); !is(got, ReminderWeek) {
		t.Fatalf("with 6 days left: %v", got)
	}
	if got := h.stages(); len(got) != 0 {
		t.Fatalf("asked again the same day: %v", got)
	}
	h.advance(2 * day)
	if got := h.stages(); len(got) != 0 {
		t.Fatalf("with 4 days left, already told: %v", got)
	}
	// A day left: once.
	h.advance(3*day + 12*60*60*1e9)
	if got := h.stages(); !is(got, ReminderDay) {
		t.Fatalf("with half a day left: %v", got)
	}
	// Ended: once, and then never again.
	h.advance(day)
	if got := h.stages(); !is(got, ReminderEnded) {
		t.Fatalf("after it ended: %v", got)
	}
	h.advance(day)
	if got := h.stages(); len(got) != 0 {
		t.Fatalf("a day after the ended notice: %v", got)
	}
}

func TestNoReminderAfterRenewingOrWhenHeldAnotherWay(t *testing.T) {
	h := newHarness(t)
	h.apply(paidEvent("evt_1", "pi_1", "pro-30d", 1000))
	h.advance(25 * day)
	// Renewed before the reminder went out: the end is a month further on.
	h.apply(paidEvent("evt_2", "pi_2", "pro-30d", 1000))
	if got := h.stages(); len(got) != 0 {
		t.Fatalf("after renewing early: %v", got)
	}
	// Near the new end the reminder is about the new end, once.
	h.advance(30 * day)
	if got := h.stages(); !is(got, ReminderWeek) {
		t.Fatalf("near the renewed end: %v", got)
	}

	// Someone who also holds the access for good is never reminded.
	h2 := newHarness(t)
	h2.apply(paidEvent("evt_1", "pi_1", "pro-30d", 1000))
	h2.apply(paidEvent("evt_2", "pi_2", "pro-life", 19900))
	h2.advance(29 * day)
	if got := h2.stages(); len(got) != 0 {
		t.Fatalf("with a one-time purchase as well: %v", got)
	}
	// Nor someone it was granted to by hand without an end.
	h3 := newHarness(t)
	h3.apply(paidEvent("evt_1", "pi_1", "pro-30d", 1000))
	if err := h3.s.Grant(context.Background(), 7, "pro", h3.clock().Add(400*day)); err != nil {
		t.Fatal(err)
	}
	h3.advance(29 * day)
	if got := h3.stages(); len(got) != 0 {
		t.Fatalf("with a longer grant as well: %v", got)
	}
}

func TestNoReminderAfterARefundOrLongAfterTheEnd(t *testing.T) {
	h := newHarness(t)
	h.apply(paidEvent("evt_1", "pi_1", "pro-30d", 1000))
	h.advance(2 * day)
	h.apply(PaymentRefunded{EventInfo: EventInfo{EventID: "evt_2", EventType: "charge.refunded"}, ProviderID: "pi_1", Refunded: 1000, Full: true})
	if h.entitled(7, "pro") {
		t.Fatal("still entitled after the refund")
	}
	if got := h.stages(); len(got) != 0 {
		t.Fatalf("after a refund: %v", got)
	}

	// Access that ended while nobody was looking (the job did not run for
	// two weeks) is not brought up now.
	h2 := newHarness(t)
	h2.apply(paidEvent("evt_1", "pi_1", "pro-30d", 1000))
	h2.advance(45 * day)
	if got := h2.stages(); len(got) != 0 {
		t.Fatalf("two weeks after the end: %v", got)
	}
}

func TestTwoServersAskingTogetherGetOneReminder(t *testing.T) {
	h := newHarness(t)
	h.apply(paidEvent("evt_1", "pi_1", "pro-30d", 1000))
	h.advance(25 * day)
	results := make(chan int, 8)
	for i := 0; i < 8; i++ {
		go func() {
			list, _ := h.s.Reminders(context.Background())
			results <- len(list)
		}()
	}
	total := 0
	for i := 0; i < 8; i++ {
		total += <-results
	}
	if total != 1 {
		t.Fatalf("%d reminders handed out; want 1", total)
	}
}
