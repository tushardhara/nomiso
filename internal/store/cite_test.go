package store

import "testing"

// ScrubWithdrawn drops the sentences citing the entry (not #120 for #12),
// replaces the heading of a section that lost one, keeps the server's Open
// questions heading, drops a section left empty, and leaves the rest as
// ScrubUnderstanding would.
func TestScrubWithdrawn(t *testing.T) {
	md := "## Twelve speaks\n- Twelve says so. [#12]\n- Forty agrees. [#40]\n\n" +
		"## Only twelve\n- Again twelve. [#12, #40]\n\n" +
		"## Untouched\n- One hundred twenty. [#120]\n\n" +
		"## " + OpenQuestionsHeading + "\n- Does twelve hold? [#12]\n- Does forty hold? [#40]\n"
	want := "## " + WithdrawnHeading + "\n- Forty agrees. [#40]\n\n" +
		"## Untouched\n- One hundred twenty. [#120]\n\n" +
		"## " + OpenQuestionsHeading + "\n- Does forty hold? [#40]\n"
	if got := ScrubWithdrawn(md, 12); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if got := ScrubWithdrawn(md, 7); got != ScrubUnderstanding(md, func(int64) bool { return true }) {
		t.Fatalf("an entry it does not cite changed it: %q", got)
	}
	if ScrubWithdrawn("## A\n- Only. [#3]\n", 3) != "" || ScrubWithdrawn("", 3) != "" {
		t.Fatal("an understanding of its sentences only is not empty")
	}
	for text, want := range map[string]bool{"see #12.": true, "#12": true, "#120": false, "#1": false, "#12, #120": true, "x#123 #12": true} {
		if mentions(text, 12) != want {
			t.Errorf("mentions(%q, 12) = %v", text, !want)
		}
	}
}
