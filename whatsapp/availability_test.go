package whatsapp

import (
	"strings"
	"testing"
	"time"
)

func TestParseClockTime(t *testing.T) {
	cases := []struct {
		in     string
		expect bool // parses successfully
	}{
		{"5pm", true},
		{"17:00", true},
		{"5:30pm", true},
		{"noon", true},
		{"midnight", true},
		{"12am", true},
		{"12pm", true},
		{"garbage", false},
		{"25:00", false},
		{"", false},
	}
	for _, c := range cases {
		got, ok := parseClockTime(c.in)
		if ok != c.expect {
			t.Errorf("parseClockTime(%q) ok=%v, want %v (got %v)", c.in, ok, c.expect, got)
		}
		if ok {
			// Result must always be in the future (rolls to tomorrow).
			if !got.After(time.Now()) {
				t.Errorf("parseClockTime(%q) returned a past time: %v", c.in, got)
			}
		}
	}
}

func TestParseClockTimePMConversion(t *testing.T) {
	got, ok := parseClockTime("3pm")
	if !ok {
		t.Fatal("3pm should parse")
	}
	if got.Hour() != 15 {
		t.Errorf("3pm should be hour 15, got %d", got.Hour())
	}
}

func TestParseDurationPhrase(t *testing.T) {
	cases := []struct {
		in     string
		expect time.Duration
		ok     bool
	}{
		{"2 hours", 2 * time.Hour, true},
		{"30 minutes", 30 * time.Minute, true},
		{"1 day", 24 * time.Hour, true},
		{"1 week", 7 * 24 * time.Hour, true},
		{"45 mins", 45 * time.Minute, true},
		{"nonsense", 0, false},
		{"0 hours", 0, false},
		{"", 0, false},
	}
	for _, c := range cases {
		got, ok := parseDurationPhrase(c.in)
		if ok != c.ok {
			t.Errorf("parseDurationPhrase(%q) ok=%v, want %v", c.in, ok, c.ok)
		}
		if ok && got != c.expect {
			t.Errorf("parseDurationPhrase(%q) = %v, want %v", c.in, got, c.expect)
		}
	}
}

func TestShouldEnforceAvailability(t *testing.T) {
	b := &Bot{}
	shouldMatch := []string{
		"are you free tomorrow?",
		"can we meet this week?",
		"are you available for a call?",
		"want to grab coffee?",
		"book a meeting?",
		"schedule a call please",
		"when are you free",
	}
	shouldNotMatch := []string{
		"hey how are you",
		"what do you think about this",
		"thanks for the info",
		"free",
	}
	for _, m := range shouldMatch {
		if !b.shouldEnforceAvailability(m) {
			t.Errorf("shouldEnforceAvailability(%q) = false, want true", m)
		}
	}
	for _, m := range shouldNotMatch {
		if b.shouldEnforceAvailability(m) {
			t.Errorf("shouldEnforceAvailability(%q) = true, want false", m)
		}
	}
}

func TestRelationshipFor(t *testing.T) {
	cases := map[string]string{
		"Wilma":     "wife",
		"wilma":     "wife",
		"WILMA":     "wife",
		"Stephanie": "sister",
		"Nicki":     "sister",
		"nicki":     "sister",
		"George":    "dad",
		"george":    "dad",
		"Gee M":     "dad",
		"gee m":     "dad",
		"dad":       "dad",
		"Dad":       "dad",
		"  Wilma  ": "wife", // trims whitespace
		"Elise":     "",     // daughter, not a pet-name target
		"Random":    "",
		"":          "",
	}
	for name, want := range cases {
		if got := relationshipFor(name); got != want {
			t.Errorf("relationshipFor(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestIsBusyToggle(t *testing.T) {
	b := &Bot{}

	// Default: available.
	if b.isBusy() {
		t.Error("fresh bot should not be busy")
	}

	// Set busy in the future.
	b.busyUntil = time.Now().Add(time.Hour)
	if !b.isBusy() {
		t.Error("bot with future busyUntil should be busy")
	}

	// Set busy in the past -> expired.
	b.busyUntil = time.Now().Add(-time.Hour)
	if b.isBusy() {
		t.Error("expired busyUntil should not be busy")
	}

	// Zero value -> available.
	b.busyUntil = time.Time{}
	if b.isBusy() {
		t.Error("zero busyUntil should not be busy")
	}
}

func TestBuildAvailabilitySection(t *testing.T) {
	b := &Bot{}

	// Available -> empty section.
	if s := b.buildAvailabilitySection(); s != "" {
		t.Errorf("available bot should produce empty section, got %q", s)
	}

	// Busy -> non-empty section mentioning unavailability.
	b.busyUntil = time.Now().Add(2 * time.Hour)
	b.busyReason = "with family"
	s := b.buildAvailabilitySection()
	if s == "" {
		t.Fatal("busy bot should produce a non-empty section")
	}
	if !strings.Contains(s, "UNAVAILABLE") {
		t.Errorf("section should mention UNAVAILABLE, got %q", s)
	}
	if !strings.Contains(s, "with family") {
		t.Errorf("section should include the reason, got %q", s)
	}
}
