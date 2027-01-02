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

// BackupStorage is an object store and the key to it, in clear: whoever holds one signs its own requests.
type BackupStorage struct {
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	Bucket          string `json:"bucket"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	PathStyle       bool   `json:"path_style"`
}
