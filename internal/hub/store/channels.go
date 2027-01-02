package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const channelColumns = `id, org_id, name, kind, config, enabled, created_at`

// AddChannel creates a notification channel in the organization and returns
// it with the id the database assigned. Validation is enforced here rather
// than in the API or CLI so that a channel created from either obeys the
// same rules.
func (o *OrgStore) AddChannel(ctx context.Context, c model.Channel) (model.Channel, error) {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return model.Channel{}, model.Refused(errors.New("store: channel name is required"))
	}
	if err := c.ValidateConfig(); err != nil {
		return model.Channel{}, fmt.Errorf("store: %w", err)
	}
	c.OrgID = o.orgID
	err := o.within(ctx, func(tx pgx.Tx) error {
		// The unique constraint on (org_id, name) is the guarantee. This read
		// exists only so that the common mistake reads as a sentence instead
		// of as a constraint.
		var taken int
		const count = `SELECT COUNT(*) FROM channels WHERE org_id = $1 AND name = $2`
		if err := tx.QueryRow(ctx, count, o.orgID, c.Name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("channel %q already exists", c.Name))
		}
		created := o.st.now()
		const q = `INSERT INTO channels (org_id, name, kind, config, enabled, created_at)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`
		if err := tx.QueryRow(ctx, q, o.orgID, c.Name, string(c.Kind), c.Config, c.Enabled, created).Scan(&c.ID); err != nil {
			return err
		}
		c.CreatedAt = created
		return nil
	})
	if err != nil {
		err = nameTaken(err, "channel %q already exists", c.Name)
		return model.Channel{}, fmt.Errorf("store: add channel %q: %w", c.Name, err)
	}
	return c, nil
}

// ListChannels returns the organization's channels, sorted by name.
func (o *OrgStore) ListChannels(ctx context.Context) ([]model.Channel, error) {
	channels := make([]model.Channel, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+channelColumns+` FROM channels WHERE org_id = $1 ORDER BY name`, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanChannel(rows)
			if err != nil {
				return err
			}
			channels = append(channels, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list channels: %w", err)
	}
	return channels, nil
}

// ChannelByID returns the channel with this id. An id another organization
// holds is not found, which is the one answer a foreign resource ever gets.
func (o *OrgStore) ChannelByID(ctx context.Context, id int64) (model.Channel, error) {
	var c model.Channel
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + channelColumns + ` FROM channels WHERE org_id = $1 AND id = $2`
		var err error
		c, err = scanChannel(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Channel{}, fmt.Errorf("store: channel %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Channel{}, fmt.Errorf("store: channel %d: %w", id, err)
	}
	return c, nil
}

// ChannelByName returns the channel registered under this name. The API,
// MCP and CLI all accept either an id or a name for a channel, which is why
// both lookups exist.
func (o *OrgStore) ChannelByName(ctx context.Context, name string) (model.Channel, error) {
	var c model.Channel
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + channelColumns + ` FROM channels WHERE org_id = $1 AND name = $2`
		var err error
		c, err = scanChannel(tx.QueryRow(ctx, q, o.orgID, name))
		return err
	})
	if notFound(err) {
		return model.Channel{}, fmt.Errorf("store: channel %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return model.Channel{}, fmt.Errorf("store: channel %q: %w", name, err)
	}
	return c, nil
}

// DeleteChannel removes a channel and, through ON DELETE CASCADE, every
// route that pointed at it.
func (o *OrgStore) DeleteChannel(ctx context.Context, id int64) error {
	subject := fmt.Sprintf("store: delete channel %d", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM channels WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// ChannelsForEvent returns every enabled channel in the organization with a
// route that matches kind (or carries no kind of its own), hostID (or
// carries no host of its own), and whose min_severity floor severity clears
// -- the set an event of this shape notifies. A channel matched by more than
// one route comes back once.
func (o *OrgStore) ChannelsForEvent(ctx context.Context, kind, hostID string, severity model.Severity) ([]model.Channel, error) {
	const q = `SELECT DISTINCT ` + channelColumnsQualified + `
		FROM channels c JOIN routes r ON r.channel_id = c.id
		WHERE c.org_id = $1 AND r.org_id = $1 AND c.enabled
			AND (r.kind = '' OR r.kind = $2)
			AND (r.host_id = '' OR r.host_id = $3)
			AND severity_rank(r.min_severity) <= severity_rank($4)
		ORDER BY c.name`
	channels := make([]model.Channel, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, kind, hostID, string(severity))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanChannel(rows)
			if err != nil {
				return err
			}
			channels = append(channels, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: channels for event %q: %w", kind, err)
	}
	return channels, nil
}

// ChannelsAcrossOrganizations returns every channel of every organization,
// sorted by name. It is what the management CLI's `channel list` reads: the
// operator sees the whole hub, not one tenant's channels.
func (a *AcrossStore) ChannelsAcrossOrganizations(ctx context.Context) ([]model.Channel, error) {
	channels := make([]model.Channel, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+channelColumns+` FROM channels ORDER BY name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanChannel(rows)
			if err != nil {
				return err
			}
			channels = append(channels, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list channels: %w", err)
	}
	return channels, nil
}

// ChannelAcrossOrganizations finds a channel by id in whichever organization
// holds it, so the operator's `channel remove` can act through that
// organization's own handle.
func (a *AcrossStore) ChannelAcrossOrganizations(ctx context.Context, id int64) (model.Channel, error) {
	var c model.Channel
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + channelColumns + ` FROM channels WHERE id = $1`
		var err error
		c, err = scanChannel(tx.QueryRow(ctx, q, id))
		return err
	})
	if notFound(err) {
		return model.Channel{}, fmt.Errorf("store: channel %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Channel{}, fmt.Errorf("store: channel %d: %w", id, err)
	}
	return c, nil
}

// channelColumnsQualified is channelColumns with the table alias
// ChannelsForEvent's join needs, so scanChannel can read either query's rows
// without caring which one produced them.
const channelColumnsQualified = `c.id, c.org_id, c.name, c.kind, c.config, c.enabled, c.created_at`

// scanChannel reads one row of channelColumns (or channelColumnsQualified,
// which names the same columns in the same order).
func scanChannel(sc scanner) (model.Channel, error) {
	var c model.Channel
	var kind string
	if err := sc.Scan(&c.ID, &c.OrgID, &c.Name, &kind, &c.Config, &c.Enabled, &c.CreatedAt); err != nil {
		return model.Channel{}, err
	}
	c.Kind = model.ChannelKind(kind)
	return c, nil
}
