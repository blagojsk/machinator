package hub

import (
	"context"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Bounds on the reads below. anomalyBaselineWindow and minBaselinePoints are
// the trailing window a baseline is drawn from and the floor below which it
// is not trusted; incidentMaxLogSubjects and incidentLogLines bound how much
// log an incident summary fetches, since each subject is a round trip to an
// agent bounded by the logs command timeout.
const (
	anomalyBaselineWindow  = 7 * 24 * time.Hour
	minBaselinePoints      = 24
	anomalyZThreshold      = 3.0
	incidentMaxLogSubjects = 5
	incidentLogLines       = 50
)

// aiopsMetrics is every metric anomalies scores and incident_summary reports,
// in the order both answer with.
var aiopsMetrics = []string{model.MetricCPUPercent, model.MetricMemoryPercent, model.MetricDiskMaxPercent, model.MetricLoad1}

// percentOf is a byte count as a percentage of a total, 0 for a total of
// zero -- the mount or filesystem simply has no figures yet, not 100% full.
func percentOf(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) / float64(total) * 100
}

// diskMaxPercent is the highest percentage any of a sample's mounts was full
// at, root filesystem included: no column holds this directly, since a
// sample carries the root's own usage and a separate list of mounts.
func diskMaxPercent(sm model.Sample) float64 {
	max := percentOf(sm.DiskUsed, sm.DiskTotal)
	for _, m := range sm.Mounts {
		if pct := percentOf(m.Used, m.Total); pct > max {
			max = pct
		}
	}
	return max
}

// sampleMetric reads one of aiopsMetrics off a sample. disk_max_percent is
// not one of these: samples read from the store carry no Mounts (only a
// host's latest sample does), so it is read through DiskMaxPercentSeries
// instead -- see metricSeries.
func sampleMetric(sm model.Sample, metric string) (float64, bool) {
	switch metric {
	case model.MetricCPUPercent:
		return sm.CPUPercent, true
	case model.MetricMemoryPercent:
		if sm.MemTotal == 0 {
			return 0, false
		}
		return percentOf(sm.MemUsed, sm.MemTotal), true
	case model.MetricLoad1:
		return sm.Load1, true
	}
	return 0, false
}

// metricSeries reads one metric's values for hostID from since onward, out
// of tier. disk_max_percent is the one metric with no column of its own, so
// it is the one that reaches store.OrgStore.DiskMaxPercentSeries; the other
// three are read off the same Samples a metrics endpoint already uses.
func (s *Service) metricSeries(ctx context.Context, org *store.OrgStore, hostID, metric string, since time.Time, tier model.Tier) ([]float64, error) {
	if metric == model.MetricDiskMaxPercent {
		return org.DiskMaxPercentSeries(ctx, hostID, since, tier)
	}
	samples, err := org.Samples(ctx, hostID, since, 0, tier)
	if err != nil {
		return nil, err
	}
	values := make([]float64, 0, len(samples))
	for _, sm := range samples {
		if v, ok := sampleMetric(sm, metric); ok {
			values = append(values, v)
		}
	}
	return values, nil
}

// meanOf is the arithmetic mean, 0 for no values.
func meanOf(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	var sum float64
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

// meanStddev is the mean and the population standard deviation of values,
// both 0 for no values.
func meanStddev(values []float64) (mean, stddev float64) {
	mean = meanOf(values)
	if len(values) == 0 {
		return 0, 0
	}
	var sumSq float64
	for _, v := range values {
		d := v - mean
		sumSq += d * d
	}
	return mean, math.Sqrt(sumSq / float64(len(values)))
}

// MetricStat is one metric's minimum, maximum and average over a window.
type MetricStat struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
	Avg float64 `json:"avg"`
}

// minMaxAvg summarises values, the zero MetricStat for none.
func minMaxAvg(values []float64) MetricStat {
	if len(values) == 0 {
		return MetricStat{}
	}
	stat := MetricStat{Min: values[0], Max: values[0]}
	var sum float64
	for _, v := range values {
		if v < stat.Min {
			stat.Min = v
		}
		if v > stat.Max {
			stat.Max = v
		}
		sum += v
	}
	stat.Avg = sum / float64(len(values))
	return stat
}

// FleetOverview is the fleet-wide answer fleet_overview and GET /api/overview
// give: one row per host, the checks currently down, event counts over the
// last hour, and totals.
type FleetOverview struct {
	GeneratedAt time.Time           `json:"generated_at"`
	Hosts       []FleetHostOverview `json:"hosts"`
	ChecksDown  []FleetCheckDown    `json:"checks_down"`
	Events      FleetEventCounts    `json:"events"`
	Totals      FleetTotals         `json:"totals"`
}

// FleetHostOverview is one host's row on the fleet overview.
type FleetHostOverview struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Status         string    `json:"status"` // "online" or "offline"
	CPUPercent     float64   `json:"cpu_percent"`
	MemoryPercent  float64   `json:"memory_percent"`
	DiskMaxPercent float64   `json:"disk_max_percent"`
	Load1          float64   `json:"load1"`
	UnitsFailed    int       `json:"units_failed"`
	ContainersDown int       `json:"containers_down"`
	Discovered     int       `json:"discovered"` // applications an existing deployment tool's labels group this host's containers into
	LastSeen       time.Time `json:"last_seen"`
}

// FleetCheckDown is one failing check on the fleet overview. Since is when
// its alert opened, when one is open, and its latest probe's own time
// otherwise -- which only happens if the alert that should have opened for
// it never did.
type FleetCheckDown struct {
	ID    int64     `json:"id"`
	Name  string    `json:"name"`
	URL   string    `json:"url"`
	Since time.Time `json:"since"`
}

// FleetEventCounts is how many events of each severity the organization
// logged in the last hour.
type FleetEventCounts struct {
	Critical int `json:"critical"`
	Warning  int `json:"warning"`
	Info     int `json:"info"`
}

// FleetTotals is the fleet's size: how many hosts, and how many of them are
// currently online or offline.
type FleetTotals struct {
	Hosts   int `json:"hosts"`
	Online  int `json:"online"`
	Offline int `json:"offline"`
}

// FleetOverview answers the fleet-wide question in one call: every host's
// current numbers, what checks are down and since when, and how many events
// of each severity landed in the last hour.
func (s *Service) FleetOverview(ctx context.Context, p model.Principal) (FleetOverview, error) {
	org := s.org(p)
	hosts, err := org.ListHosts(ctx)
	if err != nil {
		return FleetOverview{}, err
	}
	now := s.now()
	overview := FleetOverview{
		GeneratedAt: now,
		Hosts:       make([]FleetHostOverview, 0, len(hosts)),
		ChecksDown:  []FleetCheckDown{},
	}
	for _, h := range hosts {
		row := FleetHostOverview{ID: h.ID, Name: h.Name, LastSeen: h.LastSeen, Status: "offline"}
		overview.Totals.Hosts++
		if h.Online {
			row.Status = "online"
			overview.Totals.Online++
		} else {
			overview.Totals.Offline++
		}
		if h.Latest != nil {
			row.CPUPercent = h.Latest.CPUPercent
			row.MemoryPercent = percentOf(h.Latest.MemUsed, h.Latest.MemTotal)
			row.DiskMaxPercent = diskMaxPercent(*h.Latest)
			row.Load1 = h.Latest.Load1
		}
		failed, err := org.Units(ctx, h.ID, unitFailed)
		if err != nil {
			return FleetOverview{}, err
		}
		row.UnitsFailed = len(failed)
		containers, err := org.Containers(ctx, h.ID, "")
		if err != nil {
			return FleetOverview{}, err
		}
		for _, c := range containers {
			if c.State != containerRunning {
				row.ContainersDown++
			}
		}
		ownApps, err := org.ApplicationsOnHost(ctx, h.ID)
		if err != nil {
			return FleetOverview{}, err
		}
		ownIDs := make(map[string]bool, len(ownApps))
		for _, a := range ownApps {
			ownIDs[a.ID] = true
		}
		row.Discovered = len(DiscoverApplications(containers, s.appLabels, ownIDs))
		overview.Hosts = append(overview.Hosts, row)
	}

	checks, err := org.ListChecks(ctx)
	if err != nil {
		return FleetOverview{}, err
	}
	checkProjects, err := s.reachedApplications(ctx, p)
	if err != nil {
		return FleetOverview{}, err
	}
	openAlerts, err := org.OpenAlerts(ctx)
	if err != nil {
		return FleetOverview{}, err
	}
	downSince := make(map[string]time.Time, len(openAlerts))
	for _, a := range openAlerts {
		if a.Kind == model.EventCheckDown {
			downSince[a.Subject] = a.OpenedAt
		}
	}
	for _, c := range checks {
		if !checkReached(p, checkProjects, c) {
			continue
		}
		latest, ok, err := org.LatestCheckResult(ctx, c.ID)
		if err != nil {
			return FleetOverview{}, err
		}
		if !ok || latest.OK {
			continue
		}
		since := latest.At
		if openedAt, found := downSince[c.Name]; found {
			since = openedAt
		}
		overview.ChecksDown = append(overview.ChecksDown, FleetCheckDown{ID: c.ID, Name: c.Name, URL: c.URL, Since: since})
	}

	counts, err := org.EventSeverityCounts(ctx, now.Add(-time.Hour))
	if err != nil {
		return FleetOverview{}, err
	}
	overview.Events.Critical = counts[model.Critical]
	overview.Events.Warning = counts[model.Warning]
	overview.Events.Info = counts[model.Info]
	return overview, nil
}

// IncidentSubject is what an incident summary is about: a host or a check,
// by id and by name.
type IncidentSubject struct {
	Kind string `json:"kind"` // "host" or "check"
	ID   string `json:"id"`
	Name string `json:"name"`
}

// IncidentWindow is the time span an incident summary covers.
type IncidentWindow struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// IncidentMetrics is a host's resource use over an incident summary's
// window, from the tier the window selects.
type IncidentMetrics struct {
	CPUPercent     MetricStat `json:"cpu_percent"`
	MemoryPercent  MetricStat `json:"memory_percent"`
	DiskMaxPercent MetricStat `json:"disk_max_percent"`
	Load1          MetricStat `json:"load1"`
	Tier           model.Tier `json:"tier"`
}

// IncidentLog is one unit's or one container's trailing log lines, exactly
// one of Unit and Container set.
type IncidentLog struct {
	Unit      string   `json:"unit,omitempty"`
	Container string   `json:"container,omitempty"`
	Lines     []string `json:"lines"`
}

// IncidentSummary is what incident_summary and GET /api/incidents/summary
// answer: the subject's events, a host's resource use, and, for a host that
// is online, its failed units' and down containers' trailing logs.
type IncidentSummary struct {
	Subject        IncidentSubject   `json:"subject"`
	Window         IncidentWindow    `json:"window"`
	Events         []model.Event     `json:"events"`
	Metrics        *IncidentMetrics  `json:"metrics,omitempty"` // host only
	FailedUnits    []model.Unit      `json:"failed_units"`
	ContainersDown []model.Container `json:"containers_down"`
	Logs           []IncidentLog     `json:"logs"`
	LogsAvailable  bool              `json:"logs_available"`
	// Applications is, for a host, every application and discovered application on it with its health, sorted by
	// name; a pointer so a host with none answers [] while a check's summary has no such key.
	Applications *[]IncidentApplication `json:"applications,omitempty"`
}

// IncidentApplication is one application, or discovered application, on the host an incident summary is about.
type IncidentApplication struct {
	Name        string                  `json:"name"`
	Environment string                  `json:"environment"`
	Health      model.ApplicationHealth `json:"health"`
}

// IncidentSummary assembles everything known about one subject -- a host or
// a check, never both -- over the window starting at since. Naming neither
// or both is refused rather than guessed at: a caller that meant one of them
// learns which is missing or spare, instead of silently getting an answer
// about the other.
func (s *Service) IncidentSummary(ctx context.Context, p model.Principal, hostIDOrName, checkIDOrName string, since time.Time) (IncidentSummary, error) {
	switch {
	case hostIDOrName == "" && checkIDOrName == "":
		return IncidentSummary{}, ErrIncidentSubjectRequired
	case hostIDOrName != "" && checkIDOrName != "":
		return IncidentSummary{}, ErrIncidentSubjectAmbiguous
	}
	window := IncidentWindow{From: since, To: s.now()}
	if hostIDOrName != "" {
		return s.hostIncidentSummary(ctx, p, hostIDOrName, window)
	}
	return s.checkIncidentSummary(ctx, p, checkIDOrName, window)
}

// hostIncidentSummary is IncidentSummary for a host subject.
func (s *Service) hostIncidentSummary(ctx context.Context, p model.Principal, hostIDOrName string, window IncidentWindow) (IncidentSummary, error) {
	host, err := s.ResolveHost(ctx, p, hostIDOrName)
	if err != nil {
		return IncidentSummary{}, err
	}
	org := s.org(p)
	summary := IncidentSummary{
		Subject:        IncidentSubject{Kind: "host", ID: host.ID, Name: host.Name},
		Window:         window,
		ContainersDown: []model.Container{},
		Logs:           []IncidentLog{},
	}

	events, err := org.EventsForIncident(ctx, store.EventFilter{HostID: host.ID, Since: window.From})
	if err != nil {
		return IncidentSummary{}, err
	}
	summary.Events = events

	tier := s.tierFor(window.From)
	metrics := IncidentMetrics{Tier: tier}
	for _, metric := range aiopsMetrics {
		values, err := s.metricSeries(ctx, org, host.ID, metric, window.From, tier)
		if err != nil {
			return IncidentSummary{}, err
		}
		stat := minMaxAvg(values)
		switch metric {
		case model.MetricCPUPercent:
			metrics.CPUPercent = stat
		case model.MetricMemoryPercent:
			metrics.MemoryPercent = stat
		case model.MetricDiskMaxPercent:
			metrics.DiskMaxPercent = stat
		case model.MetricLoad1:
			metrics.Load1 = stat
		}
	}
	summary.Metrics = &metrics

	applications, err := s.incidentApplications(ctx, p, host.ID)
	if err != nil {
		return IncidentSummary{}, err
	}
	summary.Applications = &applications

	failed, err := org.Units(ctx, host.ID, unitFailed)
	if err != nil {
		return IncidentSummary{}, err
	}
	summary.FailedUnits = failed
	containers, err := org.Containers(ctx, host.ID, "")
	if err != nil {
		return IncidentSummary{}, err
	}
	for _, c := range containers {
		if c.State != containerRunning {
			summary.ContainersDown = append(summary.ContainersDown, c)
		}
	}

	if !host.Online {
		// Never a 503: a host that is not polling simply has no logs to show.
		return summary, nil
	}
	logs, available, err := s.incidentLogs(ctx, p, host, failed, summary.ContainersDown)
	if err != nil {
		return IncidentSummary{}, err
	}
	summary.Logs = logs
	summary.LogsAvailable = available
	return summary, nil
}

// incidentApplications lists the applications and the discovered applications on a host with their health, from
// the snapshot: nothing is asked of the host.
func (s *Service) incidentApplications(ctx context.Context, p model.Principal, hostID string) ([]IncidentApplication, error) {
	out := []IncidentApplication{}
	apps, err := s.ApplicationsOnHost(ctx, p, hostID)
	if err != nil {
		return nil, err
	}
	environments := make(map[string]string)
	for _, a := range apps {
		name, ok := environments[a.EnvironmentID]
		if !ok {
			env, err := s.org(p).EnvironmentByID(ctx, a.EnvironmentID)
			if err != nil {
				return nil, err
			}
			name = env.Name
			environments[a.EnvironmentID] = name
		}
		out = append(out, IncidentApplication{Name: a.Name, Environment: name, Health: a.Health})
	}
	discovered, err := s.DiscoveredApplications(ctx, p, hostID)
	if err != nil {
		return nil, err
	}
	for _, d := range discovered {
		out = append(out, IncidentApplication{Name: d.Name, Environment: d.Environment, Health: d.Health})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// checkIncidentSummary is IncidentSummary for a check subject: a check has
// no host, so it carries no metrics, no units, no containers and no logs.
func (s *Service) checkIncidentSummary(ctx context.Context, p model.Principal, checkIDOrName string, window IncidentWindow) (IncidentSummary, error) {
	check, err := s.ResolveCheck(ctx, p, checkIDOrName)
	if err != nil {
		return IncidentSummary{}, err
	}
	events, err := s.org(p).EventsForIncident(ctx, store.EventFilter{Subject: check.Name, Since: window.From})
	if err != nil {
		return IncidentSummary{}, err
	}
	return IncidentSummary{
		Subject:        IncidentSubject{Kind: "check", ID: strconv.FormatInt(check.ID, 10), Name: check.Name},
		Window:         window,
		Events:         events,
		FailedUnits:    []model.Unit{},
		ContainersDown: []model.Container{},
		Logs:           []IncidentLog{},
	}, nil
}

// incidentLogs fetches the trailing lines of up to incidentMaxLogSubjects
// failed units and down containers, units first. A host that stops
// answering mid-fetch degrades the whole section to unavailable rather than
// a partial list -- indistinguishable, from a client's point of view, from a
// host that was never polling in the first place.
//
// The whole fetch shares one deadline of s.logsTimeout rather than giving
// each subject its own: up to incidentMaxLogSubjects sequential commands,
// each allowed to run right up to the timeout, would otherwise hold the
// request for close to incidentMaxLogSubjects times as long as any single
// command ever waits, which is exactly what a request handler is never
// supposed to do.
func (s *Service) incidentLogs(ctx context.Context, p model.Principal, host model.Host, failed []model.Unit, down []model.Container) ([]IncidentLog, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.logsTimeout)
	defer cancel()

	logs := make([]IncidentLog, 0, incidentMaxLogSubjects)
	for _, u := range failed {
		if len(logs) >= incidentMaxLogSubjects {
			return logs, true, nil
		}
		res, err := s.UnitLogs(ctx, host, u.Name, LogQuery{Lines: incidentLogLines})
		if err != nil {
			if isUnreachable(err) {
				return []IncidentLog{}, false, nil
			}
			return nil, false, err
		}
		logs = append(logs, IncidentLog{Unit: u.Name, Lines: splitLines(res.Output)})
	}
	if len(down) == 0 || len(logs) >= incidentMaxLogSubjects {
		return logs, true, nil
	}
	snapshot, err := s.org(p).Containers(ctx, host.ID, "")
	if err != nil {
		return unavailableOr(err)
	}
	projects, err := s.containerProjects(ctx, p, host, snapshot)
	if err != nil {
		return unavailableOr(err)
	}
	for _, c := range down {
		if _, err := reachOfProject(p, projects[c.Name], false); err != nil {
			continue // a container the caller may not read inside is a missing entry, never a refusal
		}
		if len(logs) >= incidentMaxLogSubjects {
			return logs, true, nil
		}
		res, err := s.ContainerLogs(ctx, p, host, c.Name, LogQuery{Lines: incidentLogLines})
		if err != nil {
			if isUnreachable(err) {
				return []IncidentLog{}, false, nil
			}
			return nil, false, err
		}
		logs = append(logs, IncidentLog{Container: c.Name, Lines: splitLines(res.Output)})
	}
	return logs, true, nil
}

// unavailableOr is the answer of incidentLogs to a failed read: an unavailable section where the shared deadline ran
// out, the error otherwise.
func unavailableOr(err error) ([]IncidentLog, bool, error) {
	if isUnreachable(err) {
		return []IncidentLog{}, false, nil
	}
	return nil, false, err
}

// isUnreachable is what a log fetch turns into "unavailable" rather than a
// failed request: a host that stopped polling between the online check
// above and the command reaching it, or the shared deadline incidentLogs
// puts over the whole fetch running out before every subject got its turn.
func isUnreachable(err error) bool {
	return errors.Is(err, ErrHostUnreachable) || errors.Is(err, ErrCommandTimeout) || errors.Is(err, context.DeadlineExceeded)
}

// splitLines turns a command's combined output into the lines an incident
// log carries, never nil.
func splitLines(output string) []string {
	if output == "" {
		return []string{}
	}
	return strings.Split(strings.TrimRight(output, "\n"), "\n")
}

// Anomaly is one metric whose mean over a window sits at least
// anomalyZThreshold standard deviations from its own baseline: the mean and
// standard deviation of the same metric's hourly rollups over the preceding
// week.
type Anomaly struct {
	Host           string  `json:"host"`
	Metric         string  `json:"metric"`
	Current        float64 `json:"current"`
	BaselineMean   float64 `json:"baseline_mean"`
	BaselineStddev float64 `json:"baseline_stddev"`
	Z              float64 `json:"z"`
}

// Anomalies scores every host (or one, when hostIDOrName is given) on every
// metric in aiopsMetrics: the mean over the window starting at since against
// the mean and standard deviation of that metric's hourly rollups over the
// preceding week. A metric with fewer than minBaselinePoints hourly points,
// or with no variability at all, is skipped -- there is nothing trustworthy
// to score against yet, and a stddev of zero could only divide by itself.
// Everything scored is pure arithmetic in Go over metricSeries; nothing here
// is a new query beyond it.
func (s *Service) Anomalies(ctx context.Context, p model.Principal, hostIDOrName string, since time.Time) ([]Anomaly, error) {
	org := s.org(p)
	var hosts []model.Host
	if hostIDOrName != "" {
		host, err := s.ResolveHost(ctx, p, hostIDOrName)
		if err != nil {
			return nil, err
		}
		hosts = []model.Host{host}
	} else {
		var err error
		hosts, err = org.ListHosts(ctx)
		if err != nil {
			return nil, err
		}
	}

	now := s.now()
	baselineSince := now.Add(-anomalyBaselineWindow)
	tier := s.tierFor(since)

	anomalies := make([]Anomaly, 0)
	for _, host := range hosts {
		for _, metric := range aiopsMetrics {
			baseline, err := s.metricSeries(ctx, org, host.ID, metric, baselineSince, model.Tier1h)
			if err != nil {
				return nil, err
			}
			if len(baseline) < minBaselinePoints {
				continue
			}
			mean, stddev := meanStddev(baseline)
			if stddev == 0 {
				continue
			}
			current, err := s.metricSeries(ctx, org, host.ID, metric, since, tier)
			if err != nil {
				return nil, err
			}
			if len(current) == 0 {
				continue
			}
			currentMean := meanOf(current)
			z := (currentMean - mean) / stddev
			if math.Abs(z) < anomalyZThreshold {
				continue
			}
			anomalies = append(anomalies, Anomaly{
				Host: host.Name, Metric: metric, Current: currentMean,
				BaselineMean: mean, BaselineStddev: stddev, Z: z,
			})
		}
	}
	sort.Slice(anomalies, func(i, j int) bool {
		return math.Abs(anomalies[i].Z) > math.Abs(anomalies[j].Z)
	})
	return anomalies, nil
}
