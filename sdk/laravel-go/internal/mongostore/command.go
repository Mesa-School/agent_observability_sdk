package mongostore

import (
	"context"
	"errors"
	"flag"

	"go.laravel.com/console"
)

// maxTTLDays keeps the TTL within the seconds MongoDB can count.
const maxTTLDays = 20_000

// MigrateCommand creates the collection's indexes. Laravel's own migrate
// command can't, because it only works with SQL databases.
type MigrateCommand struct {
	URL, Database, Collection string

	ttlDays int
}

// Name implements laravel.Command.
func (*MigrateCommand) Name() string { return "llmtrace:migrate" }

// Description implements laravel.Command.
func (*MigrateCommand) Description() string { return "Create the MongoDB indexes that llmtrace needs" }

// Flags declares --ttl-days.
func (m *MigrateCommand) Flags(flags *flag.FlagSet) {
	flags.IntVar(&m.ttlDays, "ttl-days", 0, "Have MongoDB delete spans older than this many `days` (0 keeps them)")
}

// Run implements laravel.Command.
func (m *MigrateCommand) Run(ctx context.Context, c *console.Console) error {
	if m.URL == "" {
		return errors.New("set LLMTRACE_MONGO_URL first")
	}
	if m.ttlDays < 0 || m.ttlDays > maxTTLDays {
		return console.Usagef("--ttl-days must be between 0 and %d", maxTTLDays)
	}
	store := New(m.URL, m.Database, m.Collection)
	defer store.Close(context.WithoutCancel(ctx))
	if err := store.Migrate(ctx, m.ttlDays); err != nil {
		return err
	}
	c.Successf("Created the indexes of %s.%s.", m.Database, m.Collection)
	return nil
}
