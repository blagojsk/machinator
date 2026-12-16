package mcpserver_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// TestDatabaseScheduleAndStorageTargetTools drives get_database,
// delete_database, the backup schedule tools and the storage target tools.
func TestDatabaseScheduleAndStorageTargetTools(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host, _, err := f.org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	project, env := f.databaseEnv(t, actor, "shop")
	db := f.addDatabase(t, actor, project, env, host, "appdb")
	scratch := f.addDatabase(t, actor, project, env, host, "scratchdb")
	target := f.addStorageTarget(t, actor, "offsite")

	neighbour := f.otherOrgPrincipal(t)
	otherProject, otherEnv := f.databaseEnv(t, neighbour, "theirs")
	otherHost, _, err := f.st.Org(neighbour.OrgID).AddHost(ctx, "their-host")
	if err != nil {
		t.Fatalf("AddHost (other org): %v", err)
	}
	otherDB := f.addDatabase(t, neighbour, otherProject, otherEnv, otherHost, "theirdb")
	otherTarget := f.addStorageTarget(t, neighbour, "theirs")
	cs := f.actorServer(t)

	const accessSecret = "brand-new-secret-access-key"
	var newTargetID any
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "get_database answers connection_url empty and writes no event", tool: "get_database",
			args: dbArgs(project, env, db),
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got map[string]any
				decode(t, res, &got)
				if url, ok := got["connection_url"]; !ok || url != "" {
					t.Errorf("connection_url = %v (present: %v), want it present and empty", url, ok)
				}
				f.sameAsRoute(t, res, "/api/projects/"+project.ID+"/environments/"+env.ID+"/databases/"+db.ID)
			},
		},
		{
			name: "get_database of another organization's database", tool: "get_database",
			args:    map[string]any{"project": project.ID, "environment": env.ID, "database": otherDB.ID},
			wantErr: "not found: database",
		},
		{
			name: "get_backup_schedule before there is one", tool: "get_backup_schedule",
			args: dbArgs(project, env, db), wantErr: "not found",
		},
		{
			name: "set_backup_schedule", tool: "set_backup_schedule", events: 1,
			args: map[string]any{"project": project.ID, "environment": env.ID, "database": db.ID,
				"every_hours": 6, "keep": 4, "target": "offsite", "at_minute": 15},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.BackupSchedule
				decode(t, res, &got)
				if got.EveryHours != 6 || got.Keep != 4 || got.AtMinute != 15 || got.TargetID != target.ID {
					t.Errorf("schedule = %+v", got)
				}
			},
		},
		{
			name: "set_backup_schedule again leaves one schedule", tool: "set_backup_schedule", events: 1,
			args: map[string]any{"project": project.ID, "environment": env.ID, "database": db.ID,
				"every_hours": 12, "keep": 2, "target": target.ID},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.BackupSchedule
				decode(t, res, &got)
				if got.EveryHours != 12 || got.AtMinute != 0 {
					t.Errorf("schedule = %+v, want the second call's, replaced whole", got)
				}
			},
		},
		{
			name: "get_backup_schedule", tool: "get_backup_schedule", args: dbArgs(project, env, db),
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.BackupSchedule
				decode(t, res, &got)
				if got.EveryHours != 12 {
					t.Errorf("schedule = %+v, want the replaced one", got)
				}
				f.sameAsRoute(t, res,
					"/api/projects/"+project.ID+"/environments/"+env.ID+"/databases/"+db.ID+"/schedule")
			},
		},
		{
			name: "set_backup_schedule refuses a target of another organization", tool: "set_backup_schedule",
			args: map[string]any{"project": project.ID, "environment": env.ID, "database": db.ID,
				"every_hours": 6, "keep": 4, "target": otherTarget.ID},
			wantErr: "not found",
		},
		{
			name: "set_backup_schedule refuses an interval the route refuses", tool: "set_backup_schedule",
			args: map[string]any{"project": project.ID, "environment": env.ID, "database": db.ID,
				"every_hours": 0, "keep": 4, "target": "offsite"},
			wantErr: "every",
		},
		{
			name: "delete_storage_target is refused while a schedule names it", tool: "delete_storage_target",
			args: map[string]any{"target": "offsite"}, wantErr: "still name it",
		},
		{
			name: "delete_backup_schedule of another organization's database", tool: "delete_backup_schedule",
			args:    map[string]any{"project": project.ID, "environment": env.ID, "database": otherDB.ID},
			wantErr: "not found: database",
		},
		{
			name: "delete_backup_schedule", tool: "delete_backup_schedule", events: 1,
			args: dbArgs(project, env, db),
		},
		{
			name: "list_storage_targets never carries the secret access key", tool: "list_storage_targets",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if n := listLen(t, res); n != 1 {
					t.Errorf("targets = %d, want this organization's one", n)
				}
				absentFrom(t, res, "s3cr3t-access-key")
				f.sameAsRoute(t, res, "/api/storage-targets")
			},
		},
		{
			name: "create_storage_target never answers its secret access key", tool: "create_storage_target", events: 1,
			args: map[string]any{"name": "cold", "endpoint": "https://s3.cold.example.com", "bucket": "cold-backups",
				"access_key_id": "AKIACOLD", "secret_access_key": accessSecret, "path_style": true},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				absentFrom(t, res, accessSecret)
				var got model.StorageTarget
				decode(t, res, &got)
				if got.Name != "cold" || got.Bucket != "cold-backups" || !got.PathStyle {
					t.Errorf("target = %+v", got)
				}
				newTargetID = idOf(t, res)
			},
		},
		{
			name: "create_storage_target refuses an endpoint that is no url", tool: "create_storage_target",
			args: map[string]any{"name": "bad", "endpoint": "s3.example.com", "bucket": "b",
				"access_key_id": "k", "secret_access_key": "s"},
			wantErr: "not http or https",
		},
		{
			name: "delete_storage_target of another organization's target", tool: "delete_storage_target",
			args: map[string]any{"target": otherTarget.ID}, wantErr: "not found: storage target",
		},
		{
			name: "delete_storage_target", tool: "delete_storage_target", events: 1,
			argsFn: func() map[string]any { return map[string]any{"target": newTargetID} },
		},
		{
			name: "delete_database of another organization's database", tool: "delete_database",
			args:    map[string]any{"project": project.ID, "environment": env.ID, "database": otherDB.ID},
			wantErr: "not found: database",
		},
		{
			name: "delete_database removes the hub's record", tool: "delete_database", events: 1,
			args: dbArgs(project, env, scratch),
			check: func(t *testing.T, res *mcp.CallToolResult) {
				left, err := f.svc.Databases(ctx, actor, env.ID)
				if err != nil || len(left) != 1 || left[0].ID != db.ID {
					t.Errorf("databases = %+v, %v, want only appdb", left, err)
				}
			},
		},
	})

	t.Run("delete_storage_target is refused while a backup names it", func(t *testing.T) {
		backedUp := f.addStorageTarget(t, actor, "backed-up")
		if _, err := f.svc.BackupDatabase(ctx, actor, db, backedUp.ID, ""); err != nil {
			t.Fatalf("BackupDatabase: %v", err)
		}
		f.runToolCases(t, cs, "actor", []toolCase{
			{name: "refused", tool: "delete_storage_target", args: map[string]any{"target": "backed-up"},
				wantErr: "still name it"},
		})
	})

	t.Run("get_database has no reveal and never reaches the connection url", func(t *testing.T) {
		list, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("ListTools: %v", err)
		}
		for _, tool := range list.Tools {
			if tool.Name != "get_database" {
				continue
			}
			raw, _ := json.Marshal(tool.InputSchema)
			var schema struct {
				Properties map[string]any `json:"properties"`
			}
			_ = json.Unmarshal(raw, &schema)
			if _, ok := schema.Properties["reveal"]; ok {
				t.Errorf("get_database takes a reveal: %s", raw)
			}
			want := map[string]any{"project": nil, "environment": nil, "database": nil}
			got := map[string]any{}
			for k := range schema.Properties {
				got[k] = nil
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("get_database takes %v, want only the three names", got)
			}
			return
		}
		t.Fatal("get_database is not registered")
	})

	t.Run("the connection url stays out of the answer however the database was made", func(t *testing.T) {
		url, err := f.svc.DatabaseURL(ctx, actor, db)
		if err != nil || url == "" {
			t.Fatalf("DatabaseURL = %q, %v", url, err)
		}
		res := callTool(t, mcpserverClient(t, f), "get_database", dbArgs(project, env, db))
		absentFrom(t, res, url)
	})
}

// mcpserverClient is a connected client whose token only reads.
func mcpserverClient(t *testing.T, f *fixture) *mcp.ClientSession {
	t.Helper()
	return connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
}
