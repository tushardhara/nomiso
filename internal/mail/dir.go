package mail

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Dir writes each message to a file in a directory instead of sending it.
// For local development only, chosen explicitly with NOMISO_DEV_MAILDIR:
// sign-in codes never go to a log, so this is how a developer reads them.
// Files are readable by the owner only.
type Dir struct {
	Path string
	n    atomic.Int64
}

// Send writes m to <Path>/<time>-<n>.txt.
func (d *Dir) Send(_ context.Context, m Message) error {
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		return fmt.Errorf("mail: dev maildir: %w", err)
	}
	name := fmt.Sprintf("%s-%d.txt", time.Now().UTC().Format("20060102T150405"), d.n.Add(1))
	var b strings.Builder
	fmt.Fprintf(&b, "To: %s\nSubject: %s\n\n%s", m.To, m.Subject, m.Text)
	if err := os.WriteFile(filepath.Join(d.Path, name), []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("mail: dev maildir: %w", err)
	}
	return nil
}
