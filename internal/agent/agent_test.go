package agent

import "testing"

func TestModeOf(t *testing.T) {
	cases := map[string]Mode{
		"contact-collect":    Main,
		"noise":              Main,
		"feat-reviewing":     Review,
		"AI-REVIEWING-thing": Review, // case-insensitive
		"reviewing":          Review,
	}
	for name, want := range cases {
		if got := ModeOf(name); got != want {
			t.Errorf("ModeOf(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestLaneLabelsByMode(t *testing.T) {
	if got := Working.Label(Main); got != "WORKING" {
		t.Errorf("Working/Main = %q", got)
	}
	if got := Working.Label(Review); got != "AI REVIEWING" {
		t.Errorf("Working/Review = %q", got)
	}
	if got := FinalReview.Label(Main); got != "PR REVIEW" {
		t.Errorf("FinalReview/Main = %q", got)
	}
	if got := Blocked.Label(Main); got != "BLOCKED" {
		t.Errorf("Blocked/Main = %q", got)
	}
}
