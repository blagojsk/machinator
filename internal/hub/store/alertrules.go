package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const alertRuleColumns = `id, org_id, name, host_id, metric, op, threshold, for_seconds, severity, enabled, created_at`

// validOps is the same closed vocabulary the migration's CHECK constraint
// holds, checked here first so a mistake in the body reads as a sentence
// rather than a constraint violation; the metric's is model.RuleMetrics.
var validOps = map[string]bool{model.OpGreaterThan: true, model.OpLessThan: true}

// validSeverities is the same vocabulary model.Severity's three constants
// name, checked here because a rule's severity is what an event fired from it
// carries, and an unknown one would be unrepresentable in the event log.
var validSeverities = map[model.Severity]bool{model.Info: true, model.Warning: true, model.Critical: true}

// AddAlertRule creates a threshold rule and returns it with the id and
// created_at the database assigned. host_id, when given, must name a host in
// this organization -- checked here rather than left to the foreign key, so
// a rule pointed at another organization's host fails the way a foreign
// resource always does in this package, not with a constraint violation.
func (o *OrgStore) AddAlertRule(ctx context.Context, r model.AlertRule) (model.AlertRule, error) {
	r.Name = strings.TrimSpace(r.Name)
	switch {
	case r.Name == "":
		return model.AlertRule{}, model.Refused(errors.New("store: alert rule name is required"))
	case !model.ValidRuleMetric(r.Metric):
		return model.AlertRule{}, fmt.Errorf("store: alert rule %q: %w", r.Name, model.RuleMetricError(r.Metric))
	case !validOps[r.Op]:
		return model.AlertRule{}, model.Refused(fmt.Errorf("store: unknown op %q", r.Op))
	case !validSeverities[r.Severity]:
		return model.AlertRule{}, model.Refused(fmt.Errorf("store: unknown severity %q", r.Severity))
	case r.ForSeconds < 0:
		return model.AlertRule{}, model.Refused(errors.New("store: for_seconds cannot be negative"))
	}
	r.OrgID = o.orgID
	id, err := o.st.freeID(ctx, `SELECT COUNT(*) FROM alert_rules WHERE id = $1`)
	if err != nil {
		return model.AlertRule{}, fmt.Errorf("store: add alert rule %q: %w", r.Name, err)
	}
	r.ID = id
	r.CreatedAt = o.st.now()
	err = o.within(ctx, func(tx pgx.Tx) error {
		if r.HostID != "" {
			var exists int
			const count = `SELECT COUNT(*) FROM hosts WHERE org_id = $1 AND id = $2`
			if err := tx.QueryRow(ctx, count, o.orgID, r.HostID).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				return fmt.Errorf("host %q: %w", r.HostID, ErrNotFound)
			}
		}
		var taken int
		const count = `SELECT COUNT(*) FROM alert_rules WHERE org_id = $1 AND name = $2`
		if err := tx.QueryRow(ctx, count, o.orgID, r.Name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("alert rule %q already exists", r.Name))
		}
		const q = `INSERT INTO alert_rules (id, org_id, name, host_id, metric, op, threshold, for_seconds,
			severity, enabled, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`
		_, err := tx.Exec(ctx, q, r.ID, o.orgID, r.Name, nullString(r.HostID), r.Metric, r.Op,
			r.Threshold, r.ForSeconds, string(r.Severity), r.Enabled, r.CreatedAt)
		return err
	})
	if err != nil {
		err = nameTaken(err, "alert rule %q already exists", r.Name)
		return model.AlertRule{}, fmt.Errorf("store: add alert rule %q: %w", r.Name, err)
	}
	return r, nil
}

// ListAlertRules returns the organization's alert rules, sorted by name.
func (o *OrgStore) ListAlertRules(ctx context.Context) ([]model.AlertRule, error) {
	rules := make([]model.AlertRule, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+alertRuleColumns+` FROM alert_rules WHERE org_id = $1 ORDER BY name`, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanAlertRule(rows)
			if err != nil {
				return err
			}
			rules = append(rules, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list alert rules: %w", err)
	}
	return rules, nil
}

// AlertRuleByID returns the rule with this id.
func (o *OrgStore) AlertRuleByID(ctx context.Context, id string) (model.AlertRule, error) {
	var r model.AlertRule
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + alertRuleColumns + ` FROM alert_rules WHERE org_id = $1 AND id = $2`
		var err error
		r, err = scanAlertRule(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.AlertRule{}, fmt.Errorf("store: alert rule %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.AlertRule{}, fmt.Errorf("store: alert rule %q: %w", id, err)
	}
	return r, nil
}

// DeleteAlertRule removes a rule and, through ON DELETE CASCADE, the state
// the evaluator kept for it.
func (o *OrgStore) DeleteAlertRule(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete alert rule %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM alert_rules WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// FiredAlertRuleHosts returns every host ruleID is currently firing on --
// the state.Fired rows in alert_rule_state -- so a caller about to delete
// the rule can resolve their alerts first: the delete cascades this state
// away, and with it the evaluator's only way to ever emit the rule_cleared
// that would otherwise resolve them.
func (o *OrgStore) FiredAlertRuleHosts(ctx context.Context, ruleID string) ([]string, error) {
	hosts := make([]string, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT host_id FROM alert_rule_state WHERE org_id = $1 AND rule_id = $2 AND fired`
		rows, err := tx.Query(ctx, q, o.orgID, ruleID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var hostID string
			if err := rows.Scan(&hostID); err != nil {
				return err
			}
			hosts = append(hosts, hostID)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: fired alert rule hosts %q: %w", ruleID, err)
	}
	return hosts, nil
}

// AlertRulesAcrossOrganizations returns every alert rule of every
// organization, sorted by name and each carrying its OrgID. It is what the
// hub's evaluator reloads from, the same shape ChecksAcrossOrganizations
// gives the uptime scheduler.
func (a *AcrossStore) AlertRulesAcrossOrganizations(ctx context.Context) ([]model.AlertRule, error) {
	rules := make([]model.AlertRule, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+alertRuleColumns+` FROM alert_rules ORDER BY name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanAlertRule(rows)
			if err != nil {
				return err
			}
			rules = append(rules, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list alert rules: %w", err)
	}
	return rules, nil
}

// AlertRuleAcrossOrganizations finds an alert rule by id in whichever
// organization holds it, so the operator's `rule remove` can then act
// through that organization's own handle -- the same shape
// HostAcrossOrganizations gives `host remove`.
func (a *AcrossStore) AlertRuleAcrossOrganizations(ctx context.Context, id string) (model.AlertRule, error) {
	var r model.AlertRule
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + alertRuleColumns + ` FROM alert_rules WHERE id = $1`
		var err error
		r, err = scanAlertRule(tx.QueryRow(ctx, q, id))
		return err
	})
	if notFound(err) {
		return model.AlertRule{}, fmt.Errorf("store: alert rule %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.AlertRule{}, fmt.Errorf("store: alert rule %q: %w", id, err)
	}
	return r, nil
}

// AlertRuleState is one rule's breach bookkeeping for one host: whether a
// breach is currently open and, if it has already crossed for_seconds,
// whether it has fired.
type AlertRuleState struct {
	BreachedSince time.Time
	Fired         bool
}

// AlertRuleState returns the current state of ruleID on hostID. found is
// false when the metric has never breached, or breached and then cleared: in
// either case there is no row, which is not an error.
func (o *OrgStore) AlertRuleState(ctx context.Context, ruleID, hostID string) (AlertRuleState, bool, error) {
	var st AlertRuleState
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT breached_since, fired FROM alert_rule_state WHERE org_id = $1 AND rule_id = $2 AND host_id = $3`
		var breached *time.Time
		if err := tx.QueryRow(ctx, q, o.orgID, ruleID, hostID).Scan(&breached, &st.Fired); err != nil {
			return err
		}
		st.BreachedSince = timeOf(breached)
		return nil
	})
	if notFound(err) {
		return AlertRuleState{}, false, nil
	}
	if err != nil {
		return AlertRuleState{}, false, fmt.Errorf("store: alert rule state %q/%q: %w", ruleID, hostID, err)
	}
	return st, true, nil
}

// SetAlertRuleState records that ruleID is breaching on hostID, since
// breachedSince, and whether it has already fired -- an upsert, since the
// evaluator calls it on every tick a breach is still open, not only the
// first.
func (o *OrgStore) SetAlertRuleState(ctx context.Context, ruleID, hostID string, breachedSince time.Time, fired bool) error {
	const q = `INSERT INTO alert_rule_state (org_id, rule_id, host_id, breached_since, fired)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (rule_id, host_id) DO UPDATE SET breached_since = EXCLUDED.breached_since, fired = EXCLUDED.fired`
	err := o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q, o.orgID, ruleID, hostID, stored(breachedSince), fired)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: set alert rule state %q/%q: %w", ruleID, hostID, err)
	}
	return nil
}

// ClearAlertRuleState removes ruleID's state for hostID: the metric is no
// longer breaching, so there is nothing left to remember. Clearing a row
// that is not there is not an error -- the ordinary case for a rule that has
// never breached on this host.
func (o *OrgStore) ClearAlertRuleState(ctx context.Context, ruleID, hostID string) error {
	err := o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM alert_rule_state WHERE org_id = $1 AND rule_id = $2 AND host_id = $3`,
			o.orgID, ruleID, hostID)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: clear alert rule state %q/%q: %w", ruleID, hostID, err)
	}
	return nil
}

// scanAlertRule reads one row of alertRuleColumns.
func scanAlertRule(sc scanner) (model.AlertRule, error) {
	var r model.AlertRule
	var hostID *string
	var severity string
	err := sc.Scan(&r.ID, &r.OrgID, &r.Name, &hostID, &r.Metric, &r.Op, &r.Threshold,
		&r.ForSeconds, &severity, &r.Enabled, &r.CreatedAt)
	if err != nil {
		return model.AlertRule{}, err
	}
	r.HostID = stringOf(hostID)
	r.Severity = model.Severity(severity)
	return r, nil
}
