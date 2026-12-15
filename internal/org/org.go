// Package org is the organization a Nōmiso installation serves: its profile,
// display name and work context (open-source PRD section 3, "First-run admin
// and organization setup"). Every text that names the team takes its words
// from here, so a third-party installation never reads "Playable".
//
// The organization's name and context are data an administrator typed. They
// are validated and bounded here, and the texts that carry them quote or
// escape them, separate from the fixed system instructions.
package org

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Profiles. ProfileDefault is the public, neutral wording. ProfilePlayable is
// the founding team's original wording, kept word for word (golden files in
// internal/mcpserver, internal/web and internal/extract) and chosen only
// explicitly: by NOMISO_PROFILE, or by the upgrade marker migration 0012
// writes into a database that already had people.
const (
	ProfileDefault  = "default"
	ProfilePlayable = "playable"
)

// Limits on what an administrator may type.
const (
	MaxNameRunes    = 60
	MaxContextRunes = 500
)

// Org is the organization.
type Org struct {
	Profile string // ProfileDefault or ProfilePlayable
	// Name is the display name, such as "Acme Research"; "" means none was
	// set, and the texts say "your team". The Playable profile's is
	// "Playable".
	Name string
	// Context is an optional line about the team's work, shown to
	// assistants as background, never as instructions. Unused by the
	// Playable profile, whose texts are fixed.
	Context string
}

// Playable is the founding team's profile.
var Playable = Org{Profile: ProfilePlayable, Name: "Playable"}

// New validates a profile, name and context. An empty profile is
// ProfileDefault.
func New(profile, name, context string) (Org, error) {
	profile = strings.ToLower(strings.TrimSpace(profile))
	name, context = strings.TrimSpace(name), strings.TrimSpace(context)
	switch profile {
	case "", ProfileDefault:
		profile = ProfileDefault
	case ProfilePlayable:
		// Its texts are fixed; a name or context would be silently ignored.
		if name != "" || context != "" {
			return Org{}, fmt.Errorf("org: the %s profile has fixed texts; leave the organization name and context empty", ProfilePlayable)
		}
		return Playable, nil
	default:
		return Org{}, fmt.Errorf("org: profile %q: want %q or %q", profile, ProfileDefault, ProfilePlayable)
	}
	if err := ValidName(name); err != nil {
		return Org{}, err
	}
	if err := ValidContext(context); err != nil {
		return Org{}, err
	}
	return Org{Profile: profile, Name: name, Context: context}, nil
}

// ValidName allows letters, digits, spaces and . , & ' - ( ), at most
// MaxNameRunes. The name sits inside sentences an assistant reads, so it can
// hold no quotes, brackets, newlines or markup.
func ValidName(s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("org: the organization name is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(s); n > MaxNameRunes {
		return fmt.Errorf("org: the organization name has %d characters; at most %d", n, MaxNameRunes)
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || strings.ContainsRune(".,&'-()", r) {
			continue
		}
		return fmt.Errorf("org: the organization name may hold letters, digits, spaces and . , & ' - ( ) only, not %q", r)
	}
	return nil
}

// ValidContext allows one line of printable text, at most MaxContextRunes.
func ValidContext(s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("org: the organization context is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(s); n > MaxContextRunes {
		return fmt.Errorf("org: the organization context has %d characters; at most %d", n, MaxContextRunes)
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return fmt.Errorf("org: the organization context must be one line of printable text")
		}
	}
	return nil
}

// IsPlayable reports whether o is the founding team's profile.
func (o Org) IsPlayable() bool { return o.Profile == ProfilePlayable }

// Team names the team inside a sentence: "the Acme team", or "your team"
// when no name is set.
func (o Org) Team() string {
	if o.Name == "" {
		return "your team"
	}
	return "the " + o.Name + " team"
}

// Member is what one person on the team is called: "founder" for Playable,
// "teammate" otherwise.
func (o Org) Member() string {
	if o.IsPlayable() {
		return "founder"
	}
	return "teammate"
}

// Everyone names who sees what is shared: "all three founders" for Playable,
// "everyone on the team" otherwise.
func (o Org) Everyone() string {
	if o.IsPlayable() {
		return "all three founders"
	}
	return "everyone on the team"
}

// DefaultZone is the profile's time zone when NOMISO_TIMEZONE is not set:
// India time for Playable (the zone its schedules always ran in), UTC
// otherwise.
func (o Org) DefaultZone() string {
	if o.IsPlayable() {
		return "Asia/Kolkata"
	}
	return "UTC"
}

// ZoneLabel names a zone after a clock time in text people read: "India
// time" for Asia/Kolkata, as the Playable texts always said, else the zone's
// name, such as "UTC" or "Europe/Berlin time".
func ZoneLabel(loc *time.Location) string {
	switch name := loc.String(); name {
	case "Asia/Kolkata":
		return "India time"
	case "UTC":
		return "UTC"
	default:
		return name + " time"
	}
}
