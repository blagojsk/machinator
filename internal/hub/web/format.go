package web

import (
	"fmt"
	"html/template"
	"time"
)

// formatFuncs is the whole FuncMap every template gets: turning a value a
// handler already computed into the text a page shows. There is no business
// logic here — a handler decides what a percentage or a duration means; this
// only decides how many decimals it gets.
func formatFuncs() template.FuncMap {
	return template.FuncMap{
		"bytes":    formatBytes,
		"percent":  formatPercent,
		"relTime":  func(t time.Time) string { return formatRelative(t, time.Now()) },
		"duration": formatDuration,
		"date":     func(t time.Time) string { return t.Format("2006-01-02 15:04") },
		"deref":    func(n *int) int { return *n },
		"utcDate":  func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
		"orDash":   formatOrDash,
	}
}

// formatOrDash is the em dash every table in the dashboard puts where a value
// is not set, so a cell is never blank and never says "0" for "nothing".
func formatOrDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// formatBytes renders a byte count the way an operator reads one: binary
// units, one decimal once it is worth showing.
func formatBytes(v uint64) string {
	const unit = 1024
	if v < unit {
		return fmt.Sprintf("%d B", v)
	}
	div, exp := uint64(unit), 0
	for n := v / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(v)/float64(div), "KMGTPE"[exp])
}

// formatPercent renders an already-computed percentage (0..100) to one
// decimal place.
func formatPercent(v float64) string {
	return fmt.Sprintf("%.1f%%", v)
}

// formatRelative renders how long ago t was, relative to now. The zero time
// means "never happened" rather than 1970, which is what a host that has
// never reported or a check that has never run looks like.
func formatRelative(t, now time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	}
}

// formatDuration renders a span as the largest two units that matter — days
// and hours once there is a day, minutes on their own once there is not an
// hour — which is what a host's uptime wants and a stopwatch does not.
func formatDuration(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	days := int(d / (24 * time.Hour))
	d -= time.Duration(days) * 24 * time.Hour
	hours := int(d / time.Hour)
	d -= time.Duration(hours) * time.Hour
	minutes := int(d / time.Minute)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, minutes)
	default:
		return fmt.Sprintf("%dm", minutes)
	}
}

// percentOf is the ratio a handler turns into a formatted percentage; a zero
// total is "no measurement" rather than a division by zero, and reads as 0%.
func percentOf(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) / float64(total) * 100
}
