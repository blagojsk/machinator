package model

import "time"

// CloudProvider names a provider machinator can create and delete a server
// at. These two are the whole vocabulary; a third is a new constant here, a
// new client in internal/hub/cloud, and a CHECK in the next migration.
type CloudProvider string

const (
	Hetzner      CloudProvider = "hetzner"
	DigitalOcean CloudProvider = "digitalocean"
)

// CloudProviders is every provider, in the order a picker offers them.
var CloudProviders = []CloudProvider{Hetzner, DigitalOcean}

// Valid reports whether p is one of the two known providers.
func (p CloudProvider) Valid() bool {
	for _, known := range CloudProviders {
		if p == known {
			return true
		}
	}
	return false
}

// CloudCredential is one provider account as machinator holds it: never the
// token itself, which is encrypted at rest and returned by no read -- `mach`,
// the API and the dashboard all show a credential by its name and provider
// only.
type CloudCredential struct {
	ID        string        `json:"id"` // eight hex characters, assigned when it is created
	OrgID     string        `json:"org_id"`
	Provider  CloudProvider `json:"provider"`
	Name      string        `json:"name"` // unique per organization
	CreatedAt time.Time     `json:"created_at"`
}

// CloudServerStatus is where a provisioned server is in its lifecycle.
type CloudServerStatus string

const (
	CloudServerCreating CloudServerStatus = "creating"
	CloudServerRunning  CloudServerStatus = "running"
	CloudServerDeleting CloudServerStatus = "deleting"
	CloudServerDeleted  CloudServerStatus = "deleted"
	CloudServerFailed   CloudServerStatus = "failed"
)

// CloudServer is a server the hub created at a provider, together with the
// machinator host it installed the agent onto. HostID is set as soon as the
// host row is created -- before the provider has answered -- so the
// cloud-init handed to it can carry that host's own token.
type CloudServer struct {
	ID            string            `json:"id"` // eight hex characters, assigned when it is created
	OrgID         string            `json:"org_id"`
	CredentialID  string            `json:"credential_id"`
	Provider      CloudProvider     `json:"provider"`
	ProviderID    string            `json:"provider_id"` // the id the provider itself assigned the server
	Name          string            `json:"name"`
	Region        string            `json:"region"`
	Size          string            `json:"size"`
	Image         string            `json:"image"`
	IPv4          string            `json:"ipv4"`
	Status        CloudServerStatus `json:"status"`
	HostID        string            `json:"host_id"`    // the machinator host this server reports as
	ProjectID     string            `json:"project_id"` // where it was provisioned for, "" for none
	EnvironmentID string            `json:"environment_id"`
	CreatedAt     time.Time         `json:"created_at"`
	DeletedAt     time.Time         `json:"deleted_at"` // the zero time while the server is live
}
