package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// progressSentence is what each of the seven tools that answer before the
// work is done adds to its description: the one thing a progress token
// changes.
const progressSentence = " A call that carries a progress token is told as the work moves and answers when it " +
	"ends or after 10 minutes."

// followDeployments reports a deploy's or a rollback's rows as they move and
// answers them as they finally stand: two changes per row, running and its end.
func (t *toolset) followDeployments(ctx context.Context, p *progressCall, rows []model.Deployment) []model.Deployment {
	if !p.active() {
		return rows
	}
	followers := make([]follower, 0, len(rows))
	for _, row := range rows {
		host := row.HostID
		if h, err := t.svc.ResolveHost(ctx, t.caller(ctx), row.HostID); err == nil {
			host = h.Name
		}
		id := row.ID
		followers = append(followers, &stateFollower{
			kind: hub.WorkDeployment, id: id, label: fmt.Sprintf("deployment %d on %s", row.Number, host),
			rank: ranksOf([]string{string(model.DeploymentRunning)},
				string(model.DeploymentSucceeded), string(model.DeploymentFailed)),
			read: func(ctx context.Context) (string, error) {
				d, err := t.svc.Deployment(ctx, t.caller(ctx), id)
				return string(d.Status), err
			},
		})
	}
	p.follow(ctx, 2*len(rows), followers)
	out := make([]model.Deployment, len(rows))
	for i, row := range rows {
		d, err := t.svc.Deployment(ctx, t.caller(ctx), row.ID)
		if err != nil {
			return rows
		}
		d.Log = ""
		out[i] = d
	}
	return out
}

// followDatabase reports a new database leaving creating, and answers the
// row as it then stands.
func (t *toolset) followDatabase(ctx context.Context, p *progressCall, db model.Database) model.Database {
	if !p.active() {
		return db
	}
	p.follow(ctx, 1, []follower{&stateFollower{
		kind: hub.WorkDatabase, id: db.ID, label: fmt.Sprintf("database %s", db.Name),
		rank: ranksOf(nil, string(model.DatabaseRunning), string(model.DatabaseFailed)),
		read: func(ctx context.Context) (string, error) {
			d, err := t.svc.Database(ctx, t.caller(ctx), db.ID)
			return string(d.Status), err
		},
	}})
	if now, err := t.svc.Database(ctx, t.caller(ctx), db.ID); err == nil {
		return now
	}
	return db
}

// followBackup reports a backup's end and answers the row as it then stands.
func (t *toolset) followBackup(ctx context.Context, p *progressCall, row model.Backup) model.Backup {
	if !p.active() {
		return row
	}
	p.follow(ctx, 1, []follower{&stateFollower{
		kind: hub.WorkBackup, id: row.ID, label: fmt.Sprintf("backup %s", row.ID),
		rank: ranksOf(nil, string(model.BackupSucceeded), string(model.BackupFailed)),
		read: func(ctx context.Context) (string, error) {
			b, err := t.svc.Backup(ctx, t.caller(ctx), row.ID)
			if b.Status == model.BackupRunning {
				return "", err
			}
			return string(b.Status), err
		},
	}})
	if now, err := t.svc.Backup(ctx, t.caller(ctx), row.ID); err == nil {
		now.Log = ""
		return now
	}
	return row
}

// followRestore reports a restore's end and answers the backup unchanged. since is the hub's time when the restore
// was accepted, so an earlier restore's outcome is not this one's. A notice ends the call only when it carries that
// time: the backup id is shared by every restore of it, so any other notice only wakes the call to read. A read that
// fails leaves the call waiting.
func (t *toolset) followRestore(ctx context.Context, p *progressCall, row model.Backup, since time.Time) model.Backup {
	p.follow(ctx, 1, []follower{&stateFollower{
		kind: hub.WorkRestore, id: row.ID, label: fmt.Sprintf("restore of backup %s", row.ID),
		rank: ranksOf(nil, "succeeded", "failed"),
		owns: func(n *hub.WorkNotice) bool { return n.Accepted.Equal(since) },
		read: func(ctx context.Context) (string, error) {
			outcome, done, err := t.svc.RestoreOutcomeSince(ctx, t.caller(ctx), row.ID, since)
			if err != nil || !done {
				return "", nil
			}
			return outcome, nil
		},
	}})
	return row
}

// followServer reports a provisioned server leaving creating, and answers the
// row as it then stands.
func (t *toolset) followServer(ctx context.Context, p *progressCall, server model.CloudServer) model.CloudServer {
	if !p.active() {
		return server
	}
	p.follow(ctx, 1, []follower{&stateFollower{
		kind: hub.WorkCloudServer, id: server.ID, label: fmt.Sprintf("cloud server %s", server.Name),
		rank: ranksOf(nil, string(model.CloudServerRunning), string(model.CloudServerFailed)),
		read: func(ctx context.Context) (string, error) {
			s, err := t.svc.ResolveCloudServer(ctx, t.caller(ctx), server.ID)
			if s.Status == model.CloudServerCreating {
				return "", err
			}
			return string(s.Status), err
		},
	}})
	if now, err := t.svc.ResolveCloudServer(ctx, t.caller(ctx), server.ID); err == nil {
		return now
	}
	return server
}

// followRun reports a run's claim, each step it records and its end, and
// answers the run as it then stands.
func (t *toolset) followRun(ctx context.Context, p *progressCall, run model.RunbookRun, steps int) model.RunbookRun {
	read := func(ctx context.Context) (model.RunbookRun, error) {
		return t.svc.RunbookRun(ctx, t.caller(ctx), run.ID)
	}
	p.follow(ctx, steps+2, []follower{&runFollower{id: run.ID, steps: steps, read: read}})
	if now, err := read(ctx); err == nil {
		return now
	}
	return run
}
