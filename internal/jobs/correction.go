package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/store"
)

// KindCorrection emails the one-line correction notice its author asked for
// after withdrawing an entry that was in a digest or brief already emailed
// (PRD 10.5 step 5; store.RequestCorrectionNotice queues it, once per
// entry). Its payload is CorrectionPayload.
const KindCorrection = store.CorrectionJobKind

// CorrectionPayload is a correction job's payload.
type CorrectionPayload struct {
	EntryID int64 `json:"entry_id"`
}

// Corrector sends correction notices to every enabled person, the people the
// digest went to. Emails already delivered cannot be recalled (PRD 10.5);
// the notice says the entry was withdrawn, by id and digest date, and holds
// nothing of its text.
type Corrector struct {
	Store  *store.Store
	Mailer mail.Mailer
	Zone   *time.Location // TeamZone
	Logf   func(format string, args ...any)
}

// Handle is the job handler for KindCorrection. A send that fails is retried
// by the queue; each person's copy has its own Idempotency-Key, so a retry
// does not deliver it twice (see Digester).
func (c *Corrector) Handle(ctx context.Context, j Job) error {
	var p CorrectionPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.EntryID <= 0 {
		return Permanent(errors.New("correction: payload has no entry_id"))
	}
	digests, err := c.Store.CorrectionDigests(ctx, p.EntryID)
	if err != nil {
		return fmt.Errorf("correction: %w", err)
	}
	if len(digests) == 0 {
		return nil
	}
	subject, text := CorrectionNoticeText(p.EntryID, digests, c.Zone)
	people, err := c.Store.People(ctx)
	if err != nil {
		return fmt.Errorf("correction: %w", err)
	}
	var errs []error
	sent := 0
	for _, person := range people {
		if !person.Member() { // disabled, or invited and not signed in yet
			continue
		}
		h := sha256.Sum256([]byte(strings.ToLower(person.Email)))
		err := c.Mailer.Send(ctx, mail.Message{To: person.Email, Subject: subject, Text: text,
			IdempotencyKey: "nomiso-correction/" + strconv.FormatInt(p.EntryID, 10) + "/" + hex.EncodeToString(h[:8])})
		if err != nil {
			errs = append(errs, fmt.Errorf("to %s: %w", person.Name, err))
			continue
		}
		sent++
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("correction for entry %d: sent %d: %w", p.EntryID, sent, err)
	}
	if c.Logf != nil {
		c.Logf("correction: notice for entry %d sent to %d people", p.EntryID, sent)
	}
	return nil
}

// DigestName names a stored digest or brief as its email did: "the digest
// of Mon 7 Dec 2026", "the meeting brief for Thu 10 Dec 2026, 16:00".
func DigestName(d store.DigestRef, loc *time.Location) string {
	if d.Kind == store.DigestMeeting {
		return "the meeting brief for " + meetingDate(d.PeriodEnd, loc)
	}
	return "the digest of " + digestDate(d.PeriodEnd, loc)
}

// CorrectionNoticeText is the notice's subject and its one line.
func CorrectionNoticeText(entryID int64, digests []store.DigestRef, loc *time.Location) (subject, text string) {
	names := make([]string, len(digests))
	for i, d := range digests {
		names[i] = DigestName(d, loc)
	}
	list := names[0]
	if n := len(names); n > 1 {
		list = strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	subject = fmt.Sprintf("Nōmiso correction: entry #%d was withdrawn", entryID)
	text = fmt.Sprintf("Entry #%d, in %s, was withdrawn by its author: please disregard it.\n", entryID, list)
	return subject, text
}
