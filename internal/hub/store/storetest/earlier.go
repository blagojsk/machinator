package storetest

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
)

//go:embed testdata/earlier_release.sql
var earlierRelease string

const earlierMasterKey = "the key of an earlier release..."

// EarlierSecretsKey is the key the sealed values of [EarlierRelease] are under, as MACHINATOR_SECRETS_KEY carries it.
var EarlierSecretsKey = base64.StdEncoding.EncodeToString([]byte(earlierMasterKey))

// EarlierProject is one project of [EarlierRelease], with its one application and its one managed database, both on
// the host. The stacks are the compose projects the release ran them as.
type EarlierProject struct {
	Project, ProjectName         string
	Environment                  string // production
	Application, ApplicationName string
	ApplicationStack             string
	Database, DatabaseStack      string
}

// EarlierPreview is one preview of [EarlierRelease] and the application that holds it, "" once the preview is over.
type EarlierPreview struct{ ID, Application string }

// Earlier is the ids of the rows [EarlierRelease] stores. Whatever is not in One or Two and belongs to a project
// belongs to One: the previews of its application, the first three deployments, the cloud servers and the runbook.
type Earlier struct {
	One, Two EarlierProject

	PreviewEnvironment                         string
	Preview, RemovingPreview, DismissedPreview EarlierPreview // active, removing and dismissed, on the relay

	SucceededDeployment, FailedDeployment, RunningDeployment string
	QueuedDeployment                                         string // of Two

	GitSource, Registry, TunnelCredential, CloudCredential, StorageTarget string

	Domain, Task, Backup                          string
	RunningServer, CreatingServer, DeletingServer string

	// ApprovedRun waits with an approver and PendingRun without one, which is what PendingAlertKey is open for.
	Runbook, FinishedRun, RunningRun, ApprovedRun, PendingRun string
	PendingAlertKey                                           string

	EngineTarget, EngineRule string
}

// EarlierRelease stores what an earlier release left in the tables of the features that no longer write them: two
// projects of orgID with an application and a managed database each on host, and at least one row of everything else
// that release could deploy, schedule or hold, previews and a tunnel's relay being on relay. It gives st the key the
// values are sealed under, [EarlierSecretsKey].
//
// It writes the rows of testdata/earlier_release.sql, which that release's own code made, and uses no method of the
// store, so it works without the methods that wrote them. The ids are fixed: a database takes it once. Every time is
// before 2026-01-02.
func EarlierRelease(t *testing.T, st *store.Store, orgID, host, relay string) Earlier {
	t.Helper()
	dsn, ok := opened.Load(st)
	if !ok {
		t.Fatal("storetest: EarlierRelease on a store that Open did not return")
	}
	if err := st.UseSecretsKey(EarlierSecretsKey); err != nil {
		t.Fatalf("storetest: %v", err)
	}
	return EarlierReleaseAt(t, dsn.(string), orgID, host, relay)
}

var (
	rowID  = regexp.MustCompile(`^[0-9a-f]+$`)
	sealed = regexp.MustCompile(`<seal:(.*?)>'`)
)

// EarlierReleaseAt is [EarlierRelease] for a database that [DSN] made and a store already migrated. What opens it
// has to be given [EarlierSecretsKey].
func EarlierReleaseAt(t *testing.T, dsn, orgID, host, relay string) Earlier {
	t.Helper()
	for _, id := range []string{orgID, host, relay} {
		if !rowID.MatchString(id) {
			t.Fatalf("storetest: %q is not an id", id)
		}
	}
	rows := sealed.ReplaceAllStringFunc(earlierRelease, func(s string) string {
		return `\x` + hex.EncodeToString(seal(t, orgID, sealed.FindStringSubmatch(s)[1])) + "'"
	})
	rows = strings.NewReplacer("<org>", orgID, "<host>", host, "<relay>", relay).Replace(rows)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("storetest: connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, rows); err != nil {
		t.Fatalf("storetest: store the rows of an earlier release: %v", err)
	}
	return earlier
}

// seal is the store's own sealing of an organization's value, which it does not export.
func seal(t *testing.T, orgID, value string) []byte {
	t.Helper()
	salt := []byte("machinator/variables/v1")
	key, err := hkdf.Key(sha256.New, []byte(earlierMasterKey), salt, "organization "+orgID, 32)
	if err != nil {
		t.Fatalf("storetest: derive the key: %v", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("storetest: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("storetest: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatalf("storetest: read random bytes: %v", err)
	}
	return gcm.Seal(nonce, nonce, []byte(value), []byte(orgID))
}

var earlier = Earlier{
	One: EarlierProject{
		Project:          "5c5dd082",
		ProjectName:      "shop",
		Environment:      "20d8433f",
		Application:      "11d185e6",
		ApplicationName:  "storefront",
		ApplicationStack: "shop-production-storefront-11d185e6",
		Database:         "036c9d55",
		DatabaseStack:    "shop-production-db-036c9d55",
	},
	Two: EarlierProject{
		Project:          "64553ebc",
		ProjectName:      "ledger",
		Environment:      "44dd2afe",
		Application:      "a9c7e808",
		ApplicationName:  "api",
		ApplicationStack: "ledger-production-api-a9c7e808",
		Database:         "9a847e98",
		DatabaseStack:    "ledger-production-db-9a847e98",
	},
	Preview:             EarlierPreview{ID: "5a7ce952", Application: "7cc323c8"},
	RemovingPreview:     EarlierPreview{ID: "5a52729d", Application: "91f862de"},
	DismissedPreview:    EarlierPreview{ID: "711bd935"},
	GitSource:           "3b6b2a55",
	Registry:            "4bc9710a",
	PreviewEnvironment:  "aa11b3aa",
	SucceededDeployment: "bbc802d1",
	FailedDeployment:    "c6ade6a2",
	RunningDeployment:   "cd658e5d",
	QueuedDeployment:    "a259a5d3",
	Domain:              "6a274114",
	TunnelCredential:    "c6eb52b1",
	Task:                "3ab2864b",
	StorageTarget:       "896b6b4e",
	Backup:              "a0768b58",
	CloudCredential:     "367b0e15",
	RunningServer:       "87a4b00b",
	CreatingServer:      "1269a09d",
	DeletingServer:      "dc800c10",
	Runbook:             "91a607c1",
	FinishedRun:         "66ef419f",
	RunningRun:          "9194f185",
	ApprovedRun:         "ee02cbe0",
	PendingRun:          "9dba5e9e",
	PendingAlertKey:     "runbook_pending||release",
	EngineTarget:        "b2efbbd9",
	EngineRule:          "e4fa92b7",
}
