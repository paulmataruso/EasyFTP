// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/paulmataruso/easyftp/internal/mail"
)

// MailJobs returns the email outbox jobs: delivery every 15 seconds (an unconfigured SMTP leaves
// messages queued) and a daily purge of messages older than the retention period.
func MailJobs(m *mail.Mailer, log *slog.Logger) []Job {
	return []Job{
		{Name: "mail.outbox.send", Interval: 15 * time.Second, Immediate: true, Run: func(ctx context.Context) error {
			_, err := m.ProcessBatch(ctx)
			return err
		}},
		{Name: "mail.outbox.purge", Interval: 6 * time.Hour, Immediate: true, Run: func(ctx context.Context) error {
			n, err := m.Purge(ctx)
			if err == nil && n > 0 {
				log.Info("email outbox purged", "rows", n)
			}
			return err
		}},
	}
}
