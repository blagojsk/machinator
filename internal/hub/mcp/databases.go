package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// The database tools. Each is thin over Service exactly as the deploy tools
// are: the four that change something take the act scope and leave an action
// event, and none of them waits for the work to finish -- they answer with
// the row, and list_databases and list_backups are how the outcome is read.
//
// There is deliberately no tool that returns a connection URL. It is the
// database's password, and the one read that hands it back is an endpoint a
// person reaches with `mach db show --reveal`.

// databaseIn is the three names a database is addressed by: a database is
// unique inside its environment, and an environment inside its project.
type databaseIn struct {
	Project     string `json:"project" jsonschema:"the project, by id or name"`
	Environment string `json:"environment" jsonschema:"the environment inside that project, by id or name"`
	Database    string `json:"database" jsonschema:"the database, by id or name"`
}

// listDatabasesIn narrows a listing; both fields may be left out, which lists
// every database in the organization.
type listDatabasesIn struct {
	Project     string `json:"project,omitempty" jsonschema:"limit to this project, by id or name"`
	Environment string `json:"environment,omitempty" jsonschema:"limit to this environment; give project as well, since an environment's name is unique only inside its project"`
}

// listBackupsIn adds how many of a database's backups to return.
type listBackupsIn struct {
	databaseIn
	Limit int `json:"limit,omitempty" jsonschema:"how many to return, newest first; default 100"`
}

// createDatabaseIn is create_database's argument.
type createDatabaseIn struct {
	Project     string `json:"project" jsonschema:"the project, by id or name"`
	Environment string `json:"environment" jsonschema:"the environment inside that project, by id or name"`
	Name        string `json:"name" jsonschema:"the database's name, unique inside the environment: lower-case letters, digits and _, starting with a letter"`
	Engine      string `json:"engine" jsonschema:"postgresql, mysql, mariadb or redis"`
	Host        string `json:"host" jsonschema:"the host it runs on, by id or by the name it was added with"`
	Version     string `json:"version,omitempty" jsonschema:"the image tag; omit for the engine's own default"`
	PublicPort  int    `json:"public_port,omitempty" jsonschema:"publish the engine on this port of the host; omit to leave it unpublished"`
}

// backupDatabaseIn adds which storage target to write to.
type backupDatabaseIn struct {
	databaseIn
	Target string `json:"target,omitempty" jsonschema:"the storage target, by id or name; omit for the database's own schedule's target"`
}

// backupIn names one backup by the id list_backups returns.
type backupIn struct {
	Backup string `json:"backup" jsonschema:"the backup's id, as list_backups returns it"`
}

const descListDatabases = "List the organization's managed databases, optionally narrowed to one project or " +
	"one environment: the engine, the version, the host and whether each one is running. The connection URL is " +
	"never in this -- it is the database's password, and no tool returns one."

// listDatabases returns the managed databases matching whatever was named.
func (t *toolset) listDatabases(ctx context.Context, _ *mcp.CallToolRequest, in listDatabasesIn) (*mcp.CallToolResult, []model.Database, error) {
	var projectID, environmentID string
	if in.Project != "" {
		project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
		if err != nil {
			return nil, nil, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
		}
		projectID = project.ID
	}
	if in.Environment != "" {
		env, err := t.svc.ResolveEnvironment(ctx, t.caller(ctx), projectID, in.Environment)
		if err != nil {
			return nil, nil, t.toolErr(err, fmt.Sprintf("environment %q", in.Environment))
		}
		environmentID = env.ID
	}
	databases, err := t.svc.Databases(ctx, t.caller(ctx), environmentID)
	if err != nil {
		return nil, nil, t.toolErr(err, "databases")
	}
	if environmentID != "" || projectID == "" {
		return nil, databases, nil
	}
	// A whole project's databases, narrowed here rather than by a second
	// store method: the list is one query and a project holds a handful of
	// environments, not a fleet.
	kept := make([]model.Database, 0, len(databases))
	for _, db := range databases {
		if db.ProjectID == projectID {
			kept = append(kept, db)
		}
	}
	return nil, kept, nil
}

const descListBackups = "List one database's backups, newest first: when each was taken, the object it was " +
	"written to, how big it is, and whether it succeeded, failed, or has been verified by restoring it into a " +
	"scratch container. `verified` is the only status that means the dump has actually been read back."

// listBackups returns one database's backup history.
func (t *toolset) listBackups(ctx context.Context, _ *mcp.CallToolRequest, in listBackupsIn) (*mcp.CallToolResult, []model.Backup, error) {
	db, err := t.resolveDatabase(ctx, in.databaseIn)
	if err != nil {
		return nil, nil, err
	}
	rows, err := t.svc.Backups(ctx, t.caller(ctx), db.ID, in.Limit)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("backups of %q", db.Name))
	}
	return nil, rows, nil
}

const descCreateDatabase = "Create a managed database on one host: the hub generates its password, writes a " +
	"one-service compose file and the host brings it up. Requires the act scope and records an action event " +
	"naming the caller. It returns immediately with the row still `creating` -- read list_databases to see it " +
	"running. Applications in the same environment get its connection URL as DATABASE_URL_<NAME> on their next " +
	"deploy; the URL itself is not returned to a tool." + progressSentence

// createDatabase checks the act scope and creates a managed database.
func (t *toolset) createDatabase(ctx context.Context, req *mcp.CallToolRequest, in createDatabaseIn) (*mcp.CallToolResult, model.Database, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Database{}, err
	}
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return nil, model.Database{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	env, err := t.svc.ResolveEnvironment(ctx, t.caller(ctx), project.ID, in.Environment)
	if err != nil {
		return nil, model.Database{}, t.toolErr(err, fmt.Sprintf("environment %q", in.Environment))
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.Database{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	progress := t.startProgress(ctx, req)
	defer progress.close()
	db, _, err := t.svc.CreateDatabase(ctx, t.caller(ctx), hub.NewDatabase{
		Project:     project,
		Environment: env,
		Host:        host,
		Name:        in.Name,
		Engine:      model.DatabaseEngine(in.Engine),
		Version:     in.Version,
		PublicPort:  in.PublicPort,
	})
	if err != nil {
		return nil, model.Database{}, t.toolErr(err, fmt.Sprintf("database %q", in.Name))
	}
	return nil, t.followDatabase(ctx, progress, db), nil
}

const descBackupDatabase = "Dump one database to its storage target. Requires the act scope and records an " +
	"action event naming the caller. It returns immediately with the backup still running -- a dump is minutes " +
	"of work -- so read list_backups to find out how it went." + progressSentence

// backupDatabase checks the act scope and queues a dump.
func (t *toolset) backupDatabase(ctx context.Context, req *mcp.CallToolRequest, in backupDatabaseIn) (*mcp.CallToolResult, model.Backup, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Backup{}, err
	}
	db, err := t.resolveDatabase(ctx, in.databaseIn)
	if err != nil {
		return nil, model.Backup{}, err
	}
	progress := t.startProgress(ctx, req)
	defer progress.close()
	row, err := t.svc.BackupDatabase(ctx, t.caller(ctx), db, in.Target, "")
	if err != nil {
		return nil, model.Backup{}, t.toolErr(err, fmt.Sprintf("backup of %q", db.Name))
	}
	return nil, t.followBackup(ctx, progress, row), nil
}

const descVerifyBackup = "Restore a backup into a scratch container of the same engine and version and check " +
	"that it answers, leaving the real database untouched. Requires the act scope and records an action event " +
	"naming the caller. It returns immediately; the backup's status becomes `verified` if the copy came back, " +
	"which list_backups is where to read."

// verifyBackup checks the act scope and queues a verification.
func (t *toolset) verifyBackup(ctx context.Context, _ *mcp.CallToolRequest, in backupIn) (*mcp.CallToolResult, model.Backup, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Backup{}, err
	}
	b, err := t.svc.Backup(ctx, t.caller(ctx), in.Backup)
	if err != nil {
		return nil, model.Backup{}, t.toolErr(err, fmt.Sprintf("backup %q", in.Backup))
	}
	row, err := t.svc.VerifyBackup(ctx, t.caller(ctx), b)
	if err != nil {
		return nil, model.Backup{}, t.toolErr(err, fmt.Sprintf("verification of backup %q", in.Backup))
	}
	return nil, row, nil
}

const descRestoreBackup = "Put a backup back into the database it came from. It is restored into a scratch " +
	"container and checked first, exactly as verify_backup does, and the real restore happens only if that copy " +
	"answered. Requires the act scope and records an action event naming the caller. **This replaces what the " +
	"database currently holds**, and it returns before the work is done -- read list_events for the outcome." +
	progressSentence

// restoreBackup checks the act scope and queues a restore.
func (t *toolset) restoreBackup(ctx context.Context, req *mcp.CallToolRequest, in backupIn) (*mcp.CallToolResult, model.Backup, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Backup{}, err
	}
	b, err := t.svc.Backup(ctx, t.caller(ctx), in.Backup)
	if err != nil {
		return nil, model.Backup{}, t.toolErr(err, fmt.Sprintf("backup %q", in.Backup))
	}
	progress := t.startProgress(ctx, req)
	defer progress.close()
	row, since, err := t.svc.RestoreBackup(ctx, t.caller(ctx), b)
	if err != nil {
		return nil, model.Backup{}, t.toolErr(err, fmt.Sprintf("restore of backup %q", in.Backup))
	}
	return nil, t.followRestore(ctx, progress, row, since), nil
}

// resolveDatabase turns the three names every database tool takes into the
// database, through exactly the resolvers the API's own path does.
func (t *toolset) resolveDatabase(ctx context.Context, in databaseIn) (model.Database, error) {
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return model.Database{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	env, err := t.svc.ResolveEnvironment(ctx, t.caller(ctx), project.ID, in.Environment)
	if err != nil {
		return model.Database{}, t.toolErr(err, fmt.Sprintf("environment %q", in.Environment))
	}
	db, err := t.svc.ResolveDatabase(ctx, t.caller(ctx), env.ID, in.Database)
	if err != nil {
		return model.Database{}, t.toolErr(err, fmt.Sprintf("database %q", in.Database))
	}
	return db, nil
}

// databaseView is get_database's answer: the row, and the connection_url
// field the route's own answer has, which here is always empty.
type databaseView struct {
	model.Database
	ConnectionURL string `json:"connection_url"`
}

const descGetDatabase = "Return one managed database: the engine, the version, the host and whether it is " +
	"running. connection_url is always empty here -- it is the database's password, and there is no way to ask " +
	"a tool for it."

// getDatabase resolves one database. It never calls Service.DatabaseURL, the
// one method that reveals a connection URL, and takes no input that could ask
// it to.
func (t *toolset) getDatabase(ctx context.Context, _ *mcp.CallToolRequest, in databaseIn) (*mcp.CallToolResult, databaseView, error) {
	db, err := t.resolveDatabase(ctx, in)
	if err != nil {
		return nil, databaseView{}, err
	}
	return nil, databaseView{Database: db}, nil
}

const descDeleteDatabase = "Delete a database's record from the hub. Requires the act scope and records an " +
	"action event naming the caller. Only the record goes: the container and its volume stay on the host; " +
	"destroy_database removes those too."

// deleteDatabase checks the act scope and removes one database's record.
func (t *toolset) deleteDatabase(ctx context.Context, _ *mcp.CallToolRequest, in databaseIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	db, err := t.resolveDatabase(ctx, in)
	if err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteDatabase(ctx, t.caller(ctx), db); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("database %q", in.Database))
	}
	return nil, struct{}{}, nil
}

const descDestroyDatabase = "Remove a database's container and its volume from its host, then its record, its schedule " +
	"and its backup history. This cannot be undone: the data on the host is gone; backup objects already in the " +
	"bucket stay. Requires the act scope and records action events naming the caller. It answers before the work " +
	"is done: the host must be online, and list_databases or the event log says how it went."

// destroyDatabase checks the act scope and asks the host to remove one database's container and volume.
func (t *toolset) destroyDatabase(ctx context.Context, _ *mcp.CallToolRequest, in databaseIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	db, err := t.resolveDatabase(ctx, in)
	if err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DestroyDatabase(ctx, t.caller(ctx), db); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("database %q", in.Database))
	}
	return nil, struct{}{}, nil
}

const descGetBackupSchedule = "Return a database's backup schedule: how often, how many backups are kept and " +
	"which storage target they go to."

// getBackupSchedule resolves a database and returns its schedule.
func (t *toolset) getBackupSchedule(ctx context.Context, _ *mcp.CallToolRequest, in databaseIn) (*mcp.CallToolResult, model.BackupSchedule, error) {
	db, err := t.resolveDatabase(ctx, in)
	if err != nil {
		return nil, model.BackupSchedule{}, err
	}
	sched, err := t.svc.BackupSchedule(ctx, t.caller(ctx), db.ID)
	if err != nil {
		return nil, model.BackupSchedule{}, t.toolErr(err, fmt.Sprintf("backup schedule of %q", in.Database))
	}
	return nil, sched, nil
}

// setBackupScheduleIn is set_backup_schedule's argument.
type setBackupScheduleIn struct {
	databaseIn
	EveryHours int    `json:"every_hours" jsonschema:"how many hours between backups"`
	Keep       int    `json:"keep" jsonschema:"how many backups to keep"`
	Target     string `json:"target" jsonschema:"the storage target to write to, by id or name"`
	AtMinute   int    `json:"at_minute,omitempty" jsonschema:"the minute past the hour a backup starts; default 0"`
}

const descSetBackupSchedule = "Schedule a database's backups. A database has one schedule, so this replaces " +
	"whatever it had. Requires the act scope and records an action event naming the caller."

// setBackupSchedule checks the act scope and writes a database's schedule.
func (t *toolset) setBackupSchedule(ctx context.Context, _ *mcp.CallToolRequest, in setBackupScheduleIn) (*mcp.CallToolResult, model.BackupSchedule, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.BackupSchedule{}, err
	}
	db, err := t.resolveDatabase(ctx, in.databaseIn)
	if err != nil {
		return nil, model.BackupSchedule{}, err
	}
	stored, err := t.svc.SetBackupSchedule(ctx, t.caller(ctx), db, model.BackupSchedule{
		EveryHours: in.EveryHours, AtMinute: in.AtMinute, Keep: in.Keep, TargetID: in.Target,
	})
	if err != nil {
		return nil, model.BackupSchedule{}, t.requestErr(err, fmt.Sprintf("backup schedule of %q", in.Database))
	}
	return nil, stored, nil
}

const descDeleteBackupSchedule = "Remove a database's backup schedule. Requires the act scope and records an " +
	"action event naming the caller. The backups already taken are kept."

// deleteBackupSchedule checks the act scope and removes a database's schedule.
func (t *toolset) deleteBackupSchedule(ctx context.Context, _ *mcp.CallToolRequest, in databaseIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	db, err := t.resolveDatabase(ctx, in)
	if err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteBackupSchedule(ctx, t.caller(ctx), db); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("backup schedule of %q", in.Database))
	}
	return nil, struct{}{}, nil
}

const descListStorageTargets = "List the buckets backups are written to: the endpoint, the bucket and the access " +
	"key id. The secret access key is never in the result."

// listStorageTargets returns every storage target.
func (t *toolset) listStorageTargets(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.StorageTarget, error) {
	targets, err := t.svc.StorageTargets(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "storage targets")
	}
	return nil, orEmpty(targets), nil
}

// createStorageTargetIn is create_storage_target's argument. The secret access
// key goes in and never comes out.
type createStorageTargetIn struct {
	Name            string `json:"name" jsonschema:"the target's name, unique inside the organization"`
	Endpoint        string `json:"endpoint" jsonschema:"the S3-compatible endpoint, including http:// or https://"`
	Bucket          string `json:"bucket" jsonschema:"the bucket backups are written to"`
	AccessKeyID     string `json:"access_key_id" jsonschema:"the access key id"`
	SecretAccessKey string `json:"secret_access_key" jsonschema:"the secret access key; sealed at rest and never returned"`
	Region          string `json:"region,omitempty" jsonschema:"the bucket's region, where the provider wants one"`
	PathStyle       bool   `json:"path_style,omitempty" jsonschema:"address the bucket by path and not by subdomain"`
}

const descCreateStorageTarget = "Add a bucket to write backups to. Requires the act scope and records an action " +
	"event naming the caller. The secret access key is written and never read back."

// createStorageTarget checks the act scope and stores one target.
func (t *toolset) createStorageTarget(ctx context.Context, _ *mcp.CallToolRequest, in createStorageTargetIn) (*mcp.CallToolResult, model.StorageTarget, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.StorageTarget{}, err
	}
	created, err := t.svc.AddStorageTarget(ctx, t.caller(ctx), model.StorageTarget{
		Name: in.Name, Endpoint: in.Endpoint, Region: in.Region, Bucket: in.Bucket,
		AccessKeyID: in.AccessKeyID, PathStyle: in.PathStyle,
	}, in.SecretAccessKey)
	if err != nil {
		return nil, model.StorageTarget{}, t.requestErr(err, fmt.Sprintf("storage target %q", in.Name))
	}
	return nil, created, nil
}

// deleteStorageTargetIn is delete_storage_target's argument.
type deleteStorageTargetIn struct {
	Target string `json:"target" jsonschema:"the storage target's id or name, as list_storage_targets returns it"`
}

const descDeleteStorageTarget = "Delete a storage target. Requires the act scope and records an action event " +
	"naming the caller. It is refused while a backup or a schedule still names it."

// deleteStorageTarget checks the act scope and removes one target.
func (t *toolset) deleteStorageTarget(ctx context.Context, _ *mcp.CallToolRequest, in deleteStorageTargetIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	target, err := t.svc.ResolveStorageTarget(ctx, t.caller(ctx), in.Target)
	if err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("storage target %q", in.Target))
	}
	if err := t.svc.DeleteStorageTarget(ctx, t.caller(ctx), target.ID); err != nil {
		return nil, struct{}{}, t.requestErr(err, fmt.Sprintf("storage target %q", in.Target))
	}
	return nil, struct{}{}, nil
}
