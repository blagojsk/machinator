package model

import "time"

// Alert is one raised condition as the API, MCP and the dashboard show it.
type Alert struct {
	ID         int64      `json:"id"`
	Kind       string     `json:"kind"`
	HostID     string     `json:"host_id"` // "" for an alert that belongs to no host, such as a check's
	Subject    string     `json:"subject"`
	Severity   Severity   `json:"severity"`
	Message    string     `json:"message"`
	OpenedAt   time.Time  `json:"opened_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	HeldBy     string     `json:"held_by"` // the snooze that holds its notification, or ""
}
