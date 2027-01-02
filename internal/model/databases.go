package model

import (
	"strings"
	"time"
)

// A managed database is one container on one host that an earlier release
// deployed. The hub still lists it and reports on its container.

// DatabaseEngine names what a managed database runs.
type DatabaseEngine string

// DatabaseStatus is where a managed database has got to. Creating until the
// host has brought it up, running once it has, failed when it could not be,
// and stopped for one an operator has taken down.
type DatabaseStatus string

// Database is one managed database: an engine on one host, inside one
// environment. Its password is never in this record.
type Database struct {
	ID            string         `json:"id"` // eight hex characters
	OrgID         string         `json:"org_id"`
	ProjectID     string         `json:"project_id"`
	EnvironmentID string         `json:"environment_id"`
	HostID        string         `json:"host_id"`
	Name          string         `json:"name"` // unique inside the environment
	Engine        DatabaseEngine `json:"engine"`
	Version       string         `json:"version"`
	// PublicPort is the port the engine is published on the host, or 0 for a
	// database reachable only from that host -- the same way Check's
	// ExpectStatus 0 means "any 2xx" rather than carrying a pointer to say
	// the field is absent.
	PublicPort int            `json:"public_port,omitempty"`
	Status     DatabaseStatus `json:"status"`
	CreatedAt  time.Time      `json:"created_at"`
}

// verifyContainerPrefix names the scratch container a verified restore brings
// up and takes away again inside one command.
const verifyContainerPrefix = "machinator-verify-"

// IsVerifyContainer reports whether a container on a host is one of those.
//
// The hub asks because its ingest must not diff one: a container that appears
// and disappears between two reports is `container_exited` and an alert that
// nothing can ever resolve, and a verification would leave one behind every
// time it ran.
func IsVerifyContainer(name string) bool { return strings.HasPrefix(name, verifyContainerPrefix) }

// BackupStorage is a storage target as a command carries it to a host: the
// target's own fields and the secret access key in clear.
//
// In clear because it has to be: the agent signs its own request to the
// object store, and nothing on a host can open a ciphertext the hub sealed --
// exactly as an application's variables travel in clear to become its .env.
// The channel is the agent's own authenticated long-poll to the hub, over the
// TLS the reverse proxy terminates.
type BackupStorage struct {
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	Bucket          string `json:"bucket"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	PathStyle       bool   `json:"path_style"`
}

// BackupSpec is what the two backup kinds carry: which container to dump or
// restore, the credential to do it with, and the object to write or read.
type BackupSpec struct {
	DatabaseID string         `json:"database_id"`
	Engine     DatabaseEngine `json:"engine"`
	Version    string         `json:"version"`
	Container  string         `json:"container"` // the running database's container on this host
	Name       string         `json:"name"`      // the database inside the engine
	Password   string         `json:"password"`
	Key        string         `json:"key"`
	// Verify makes a restore stop after the scratch container has answered,
	// leaving the real database untouched. A restore with it false does the
	// same scratch run first and only then puts the dump back.
	Verify  bool          `json:"verify,omitempty"`
	Storage BackupStorage `json:"storage"`
}
