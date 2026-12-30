package collect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// Docker talks to the Docker Engine API with net/http over whatever
// connection its Dial opens.
type Docker struct {
	client *http.Client
	base   string // e.g. "http://docker"; empty means no socket is configured
	// dial is the same seam client reaches the daemon through, kept for the
	// one call that cannot go through net/http's client at all: an exec with
	// a TTY, whose connection stops being a request and becomes the terminal
	// itself. nil means no socket, exactly as an empty base does.
	dial Dial
	// mountinfoPath is the file naming the container this process runs in, /proc/self/mountinfo; Stop refuses that
	// container. Empty means no check.
	mountinfoPath string
	// gate is set when the socket must be the read-only proxy; nil lets every request through.
	gate *proxyGate
	// stackDeadline overrides the stack verbs' 20 seconds; tests shorten it.
	stackDeadline time.Duration

	// mu guards cpuReadings, Stats' own previous-reading bookkeeping. Nothing
	// else about Docker is mutable after NewDocker builds it.
	mu          sync.Mutex
	cpuReadings map[string]cpuReading
}

// Dial opens one connection to a Docker daemon's socket. It is the seam the
// daemon is reached through: locally a Unix socket on this machine, in SSH
// mode a stream forwarded to the socket on the remote host. Nothing below
// it can tell the two apart, because both are a net.Conn speaking HTTP.
type Dial func(ctx context.Context) (net.Conn, error)

// UnixSocket is the Dial that reaches a daemon over a Unix socket on this
// machine. An empty path yields nil, which NewDocker reads as "no Docker
// here".
func UnixSocket(path string) Dial {
	if path == "" {
		return nil
	}
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}
}

// NewDocker returns a Docker that reaches the daemon through dial; a nil
// dial yields a Docker that is never Available.
func NewDocker(dial Dial) *Docker {
	if dial == nil {
		return &Docker{}
	}
	return &Docker{
		dial: dial,
		client: &http.Client{
			Transport: &http.Transport{
				// net/http hands its dialer the network and address it
				// parsed out of the URL below. Both are discarded: the
				// destination is whatever dial connects to, and the URL is
				// only there to build a request line.
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dial(ctx)
				},
			},
		},
		// The host in this URL is never resolved — every request goes down
		// the connection above — so it only needs to be a valid, stable
		// placeholder for net/http to build request lines against.
		base: "http://docker",
	}
}

// newDockerWith builds a Docker that sends requests to base through client,
// bypassing the Unix socket dialer above. Tests use it with an httptest TCP
// server: macOS caps a Unix socket path at 104 bytes, and a path under
// t.TempDir() routinely runs longer than that, so a real socket is not an
// option here.
func newDockerWith(client *http.Client, base string) *Docker {
	d := &Docker{client: client, base: base}
	// The same address client sends to, dialled directly, so a test exercises
	// the hijacked exec stream against the same httptest server rather than
	// skipping the one call that cannot use client at all.
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		address := u.Host
		d.dial = func(ctx context.Context) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "tcp", address)
		}
	}
	return d
}

// Available reports whether GET /_ping answers 200.
func (d *Docker) Available(ctx context.Context) bool {
	if d.base == "" {
		return false
	}
	resp, err := d.do(ctx, http.MethodGet, "/_ping", nil)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body) //nolint:errcheck // draining lets the connection be reused; the ping's result is the status code
	return resp.StatusCode == http.StatusOK
}

// dockerContainer is one element of `GET /containers/json`'s array, named as
// Docker's API names it.
type dockerContainer struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Created int64             `json:"Created"` // unix seconds
	Labels  map[string]string `json:"Labels"`
	// HostConfig is read for NetworkMode alone, which says whose network namespace the container joined.
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
}

// maxLabelKeyBytes and maxLabels bound what a container's labels cost to
// carry and to store: a key this long, or this many of them, is not what an
// existing deployment tool's own project or environment marker looks like,
// and a report is no place for whatever put them there to grow unbounded.
const (
	maxLabelKeyBytes = 256
	maxLabels        = 64
)

// sanitizeLabels keeps every label whose key is under maxLabelKeyBytes, and
// at most maxLabels of them -- the lowest maxLabels keys, sorted, so which
// ones survive is the same every time rather than whatever order the
// daemon's own map happened to range over.
func sanitizeLabels(labels map[string]string) map[string]string {
	out := make(map[string]string, len(labels))
	if len(labels) == 0 {
		return out
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		if len(k) < maxLabelKeyBytes {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) > maxLabels {
		keys = keys[:maxLabels]
	}
	for _, k := range keys {
		out[k] = labels[k]
	}
	return out
}

// Containers calls GET /containers/json?all=1 and maps the result.
func (d *Docker) Containers(ctx context.Context) ([]model.Container, error) {
	body, err := d.getBody(ctx, "/containers/json?all=1", "")
	if err != nil {
		return nil, err
	}
	var raw []dockerContainer
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("docker: containers: parse response: %w", err)
	}
	containers := make([]model.Container, 0, len(raw))
	for _, c := range raw {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/") // Docker always prefixes the primary name with "/"
		}
		containers = append(containers, model.Container{
			ID:      c.ID,
			Name:    name,
			Image:   c.Image,
			State:   c.State,
			Status:  c.Status,
			Created: time.Unix(c.Created, 0),
			Labels:  sanitizeLabels(c.Labels),
		})
	}
	return containers, nil
}

// dockerStats mirrors the fields of `GET /containers/{id}/stats` this
// package needs, named as Docker's API names them.
type dockerStats struct {
	CPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs     uint64 `json:"online_cpus"`
	} `json:"cpu_stats"`
	MemoryStats struct {
		Usage uint64 `json:"usage"`
		Limit uint64 `json:"limit"`
		Stats struct {
			InactiveFile uint64 `json:"inactive_file"`
		} `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
}

// dockerInspect is the part of `GET /containers/{id}/json` this package reads: the restart count, which the stats
// endpoint does not carry, the container's own health status and the code it exited with and its restart policy.
type dockerInspect struct {
	RestartCount int `json:"RestartCount"`
	State        struct {
		ExitCode int `json:"ExitCode"`
		Health   *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	HostConfig struct {
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
}

// cpuReading is one container's CPU counters as of its last Stats call, kept
// so the next call can compute a delta the way `docker stats` does.
// One-shot stats carry a precpu_stats that is always zero, so Docker is its
// own previous sample instead of the API's.
type cpuReading struct {
	totalUsage  uint64
	systemUsage uint64
}

// Stats calls `GET /containers/{id}/stats?stream=false&one-shot=true` and
// `GET /containers/{id}/json`, and combines them into one
// model.ContainerSample. ContainerID and At are filled in here; Name is not
// -- the stats endpoint never names the container, so the caller, which
// already has it from Containers, fills that in.
//
// CPUPercent is the delta of total_usage over system_cpu_usage since the
// previous call to Stats for this id, times the online CPU count, times
// 100 -- the same figure `docker stats` shows. The first call for an id has
// no previous reading to diff against and reports 0.
//
// The inspect's own answer comes with it: the health, healthy, unhealthy, starting, or none when the inspect carries
// no health check, and the restart policy, where Docker's empty name means the same as "no". Both are empty when the
// call failed.
func (d *Docker) Stats(ctx context.Context, id string) (model.ContainerSample, model.ContainerInspect, error) {
	if !model.ValidName(id) {
		return model.ContainerSample{}, model.ContainerInspect{}, fmt.Errorf("stats %q: %w", id, model.ErrInvalidName)
	}
	body, err := d.getBody(ctx, "/containers/"+id+"/stats?stream=false&one-shot=true", id)
	if err != nil {
		return model.ContainerSample{}, model.ContainerInspect{}, fmt.Errorf("stats %s: %w", id, err)
	}
	var stats dockerStats
	if err := json.Unmarshal(body, &stats); err != nil {
		return model.ContainerSample{}, model.ContainerInspect{}, fmt.Errorf("stats %s: parse response: %w", id, err)
	}

	inspect, err := d.inspect(ctx, id)
	if err != nil {
		return model.ContainerSample{}, model.ContainerInspect{}, fmt.Errorf("stats %s: %w", id, err)
	}
	health := model.HealthNone
	if inspect.State.Health != nil {
		if h := model.NormalizeContainerHealth(inspect.State.Health.Status); h != "" {
			health = h
		}
	}

	var rx, tx uint64
	for _, n := range stats.Networks {
		rx += n.RxBytes
		tx += n.TxBytes
	}

	return model.ContainerSample{
		ContainerID: id,
		At:          time.Now(),
		CPUPercent: d.cpuPercent(id, stats.CPUStats.CPUUsage.TotalUsage,
			stats.CPUStats.SystemCPUUsage, stats.CPUStats.OnlineCPUs),
		MemUsed:  saturatingSub(stats.MemoryStats.Usage, stats.MemoryStats.Stats.InactiveFile),
		MemLimit: stats.MemoryStats.Limit,
		NetRx:    rx,
		NetTx:    tx,
		Restarts: inspect.RestartCount,
	}, model.ContainerInspect{Health: health, RestartPolicy: inspect.restartPolicy()}, nil
}

// Exit returns the code an exited container exited with and its restart policy, read from `State.ExitCode` and
// `HostConfig.RestartPolicy.Name` on one inspect. The list response's human Status text is never parsed for it.
func (d *Docker) Exit(ctx context.Context, id string) (model.ContainerExit, error) {
	if !model.ValidName(id) {
		return model.ContainerExit{}, fmt.Errorf("exit state %q: %w", id, model.ErrInvalidName)
	}
	inspect, err := d.inspect(ctx, id)
	if err != nil {
		return model.ContainerExit{}, fmt.Errorf("exit state %s: %w", id, err)
	}
	return model.ContainerExit{Code: inspect.State.ExitCode, RestartPolicy: inspect.restartPolicy()}, nil
}

// restartPolicy is the container's policy, "no" for the empty name Docker answers when none was set: an empty value on
// the wire means not known.
func (i dockerInspect) restartPolicy() string {
	if name := i.HostConfig.RestartPolicy.Name; name != "" {
		return name
	}
	return string(model.RestartNo)
}

func (d *Docker) inspect(ctx context.Context, id string) (dockerInspect, error) {
	body, err := d.getBody(ctx, "/containers/"+id+"/json", id)
	if err != nil {
		return dockerInspect{}, fmt.Errorf("inspect: %w", err)
	}
	var inspect dockerInspect
	if err := json.Unmarshal(body, &inspect); err != nil {
		return dockerInspect{}, fmt.Errorf("parse inspect response: %w", err)
	}
	return inspect, nil
}

// cpuPercent computes one container's CPU percent from this reading and the
// one Stats last saw for the same id, then remembers the new reading for
// next time -- the per-container equivalent of Host's own busy/total
// jiffies delta.
func (d *Docker) cpuPercent(id string, totalUsage, systemUsage, onlineCPUs uint64) float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cpuReadings == nil {
		d.cpuReadings = make(map[string]cpuReading)
	}
	prev, ok := d.cpuReadings[id]
	d.cpuReadings[id] = cpuReading{totalUsage: totalUsage, systemUsage: systemUsage}
	if !ok || onlineCPUs == 0 {
		return 0
	}
	deltaTotal := saturatingSub(totalUsage, prev.totalUsage)
	deltaSystem := saturatingSub(systemUsage, prev.systemUsage)
	if deltaSystem == 0 {
		return 0
	}
	return float64(deltaTotal) / float64(deltaSystem) * float64(onlineCPUs) * 100
}

// Restart calls POST /containers/{nameOrID}/restart?t=10; output is
// "restarted <nameOrID>" on 204.
func (d *Docker) Restart(ctx context.Context, nameOrID string) (string, error) {
	if !model.ValidName(nameOrID) {
		return "", fmt.Errorf("restart %q: %w", nameOrID, model.ErrInvalidName)
	}
	resp, err := d.do(ctx, http.MethodPost, "/containers/"+nameOrID+"/restart?t=10", nil)
	if err != nil {
		return "", fmt.Errorf("restart %s: %w", nameOrID, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if err := statusError(nameOrID, resp.StatusCode, body); err != nil {
		return "", fmt.Errorf("restart %s: %w", nameOrID, err)
	}
	return "restarted " + nameOrID, nil
}

// ErrOwnContainer is what Stop answers for the container the agent runs in: it would end the agent before it
// answered.
var ErrOwnContainer = errors.New("refused: the agent's own container")

// ownContainerMount matches the mount line of /etc/hostname or /etc/hosts that Docker bind-mounts from the
// container's own directory; the root field is relative to the mounted filesystem, which may be the data-root's own
// volume.
var ownContainerMount = regexp.MustCompile(`/containers/([0-9a-f]{64})/(?:hostname|hosts)$`)

// RefuseOwnContainer makes Stop refuse the container the mountinfo file at path says this process runs in, and
// every container that shares that container's network, and returns d. Under network_mode container:X the mounts of
// /etc/hostname and /etc/hosts are X's, not the agent's own, so the agent could be X or any container joined to X:
// the stack verbs refuse the compose projects of all of them too. An empty path, the default, checks nothing.
func (d *Docker) RefuseOwnContainer(path string) *Docker {
	d.mountinfoPath = path
	return d
}

// Start calls POST /containers/{nameOrID}/start; output is "started <nameOrID>" on 204 and
// "<nameOrID> is already running" on 304.
func (d *Docker) Start(ctx context.Context, nameOrID string) (string, error) {
	return d.lifecycle(ctx, "start", "/start", "started ", " is already running", nameOrID)
}

// Stop calls POST /containers/{nameOrID}/stop?t=10; output is "stopped <nameOrID>" on 204 and
// "<nameOrID> is already stopped" on 304. It refuses the container the agent may run in, as ownIDs defines it, with
// ErrOwnContainer.
func (d *Docker) Stop(ctx context.Context, nameOrID string) (string, error) {
	if !model.ValidName(nameOrID) {
		return "", fmt.Errorf("stop %q: %w", nameOrID, model.ErrInvalidName)
	}
	own, err := d.isOwnContainer(ctx, nameOrID)
	if err != nil {
		return "", fmt.Errorf("stop %s: %w", nameOrID, err)
	}
	if own {
		return "", ErrOwnContainer
	}
	return d.lifecycle(ctx, "stop", "/stop?t=10", "stopped ", " is already stopped", nameOrID)
}

func (d *Docker) lifecycle(ctx context.Context, verb, suffix, did, settled, nameOrID string) (string, error) {
	if !model.ValidName(nameOrID) {
		return "", fmt.Errorf("%s %q: %w", verb, nameOrID, model.ErrInvalidName)
	}
	notModified, err := d.post(ctx, suffix, nameOrID, nameOrID)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", verb, nameOrID, err)
	}
	if notModified {
		return nameOrID + settled, nil
	}
	return did + nameOrID, nil
}

// post sends one container request, POST /containers/{ref}{suffix}, and reports whether Docker answered 304. label
// is what a failure names.
func (d *Docker) post(ctx context.Context, suffix, ref, label string) (notModified bool, err error) {
	resp, err := d.do(ctx, http.MethodPost, "/containers/"+ref+suffix, nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotModified {
		return true, nil
	}
	return false, statusError(label, resp.StatusCode, body)
}

// ownID is the full id of the container the mountinfo file names, or empty when no path is set, the file cannot be
// read or it names none.
func (d *Docker) ownID() string {
	if d.mountinfoPath == "" {
		return ""
	}
	data, err := os.ReadFile(d.mountinfoPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || (fields[4] != "/etc/hostname" && fields[4] != "/etc/hosts") {
			continue
		}
		if m := ownContainerMount.FindStringSubmatch(fields[3]); m != nil {
			return m[1]
		}
	}
	return ""
}

// isOwnContainer resolves nameOrID to a full id with Docker's inspect call, and only when the mountinfo file names
// a container of its own, then asks whether that id is one of ownIDs. A name Docker does not know is not the
// agent's.
func (d *Docker) isOwnContainer(ctx context.Context, nameOrID string) (bool, error) {
	if d.ownID() == "" {
		return false, nil
	}
	resp, err := d.do(ctx, http.MethodGet, "/containers/"+nameOrID+"/json", nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if err := statusError(nameOrID, resp.StatusCode, body); err != nil {
		return false, err
	}
	var inspected struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(body, &inspected); err != nil {
		return false, fmt.Errorf("parse inspect: %w", err)
	}
	all, err := d.listAll(ctx)
	if err != nil {
		return false, err
	}
	_, own := d.ownIDs(all)[inspected.ID]
	return own, nil
}

// listAll is GET /containers/json?all=1, parsed.
func (d *Docker) listAll(ctx context.Context) ([]dockerContainer, error) {
	body, err := d.getBody(ctx, "/containers/json?all=1", "")
	if err != nil {
		return nil, err
	}
	var raw []dockerContainer
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	return raw, nil
}

// ownIDs is the one place that says which containers the agent may be: the container the mountinfo file names and
// every container whose HostConfig.NetworkMode is container:<that container's id, an id prefix, or its name>. Under
// network_mode container:X the agent's /etc/hostname and /etc/hosts are X's, so the agent is X or one of the
// containers joined to it, and nothing here can tell which. The set is empty when no container is named. Stop and
// the stack verbs both refuse on it.
func (d *Docker) ownIDs(all []dockerContainer) map[string]struct{} {
	own := d.ownID()
	if own == "" {
		return nil
	}
	ids := map[string]struct{}{own: {}}
	names := map[string]bool{}
	for _, c := range all {
		if c.ID != own {
			continue
		}
		for _, n := range c.Names {
			names[strings.TrimPrefix(n, "/")] = true
		}
	}
	for _, c := range all {
		ref, ok := strings.CutPrefix(c.HostConfig.NetworkMode, "container:")
		if !ok || ref == "" {
			continue
		}
		if ref == own || names[ref] || (len(ref) >= 12 && strings.HasPrefix(own, ref)) {
			ids[c.ID] = struct{}{}
		}
	}
	return ids
}

// ErrOwnStack is what StopStack and RestartStack answer for a compose project one of whose containers may be the
// agent's own, as ownIDs defines it: stopping part of it would end the agent before it answered.
var ErrOwnStack = errors.New("refused: the agent's own stack")

const (
	composeProjectLabel = "com.docker.compose.project"
	// stackConcurrency is how many containers of a stack are acted on at once, and stackDeadline how long the
	// whole stack has: under the agent's 25-second command bound, so the result is posted before it cuts in.
	stackConcurrency = 4
	stackDeadline    = 20 * time.Second
)

// stackVerb is one of the three actions a stack takes: the request every container of it is sent, and the words
// its output lines use.
type stackVerb struct {
	name    string // "start", "stop" or "restart"
	suffix  string
	did     string
	settled string // what Docker's 304 means; empty when it cannot answer one
	own     bool   // refuse a project the agent's own container belongs to
}

var (
	startStack   = stackVerb{"start", "/start", "started ", " is already running", false}
	stopStack    = stackVerb{"stop", "/stop?t=10", "stopped ", " is already stopped", true}
	restartStack = stackVerb{"restart", "/restart?t=10", "restarted ", "", true}
)

// StartStack starts every container of the compose project; see stackAct for the output.
func (d *Docker) StartStack(ctx context.Context, project string) (string, error) {
	return d.stackAct(ctx, startStack, project)
}

// StopStack stops every container of the compose project and removes none. It refuses the project the agent's own
// container belongs to with ErrOwnStack, before anything is stopped.
func (d *Docker) StopStack(ctx context.Context, project string) (string, error) {
	return d.stackAct(ctx, stopStack, project)
}

// RestartStack restarts every container of the compose project, and refuses the agent's own project as StopStack
// does.
func (d *Docker) RestartStack(ctx context.Context, project string) (string, error) {
	return d.stackAct(ctx, restartStack, project)
}

// stackAct selects the project's containers in Go, from GET /containers/json?all=1 and the labels as Docker
// answered them, never through a filters value, and sends each the verb's request, stackConcurrency at a time under
// stackDeadline. The output is one line per container, sorted by name; the error is non-nil when any line is not a
// success.
func (d *Docker) stackAct(ctx context.Context, verb stackVerb, project string) (string, error) {
	if !model.ValidName(project) {
		return "", fmt.Errorf("%s stack %q: %w", verb.name, project, model.ErrInvalidName)
	}
	raw, err := d.listAll(ctx)
	if err != nil {
		return "", fmt.Errorf("%s stack %s: %w", verb.name, project, err)
	}
	type member struct{ id, name string }
	var members []member
	for _, c := range raw {
		if c.Labels[composeProjectLabel] != project {
			continue
		}
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		if name == "" {
			name = c.ID[:min(len(c.ID), 12)]
		}
		members = append(members, member{id: c.ID, name: name})
	}
	if len(members) == 0 {
		return "", fmt.Errorf("no containers in stack %s", project)
	}
	if verb.own {
		own := d.ownIDs(raw)
		for _, m := range members {
			if _, ok := own[m.id]; ok {
				return "", ErrOwnStack
			}
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].name < members[j].name })

	deadline := d.stackDeadline
	if deadline == 0 {
		deadline = stackDeadline
	}
	dctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	lines := make([]string, len(members))
	failed := make([]bool, len(members))
	sem := make(chan struct{}, stackConcurrency)
	var wg sync.WaitGroup
	for i, m := range members {
		select {
		case <-dctx.Done():
		case sem <- struct{}{}:
		}
		if dctx.Err() != nil {
			lines[i], failed[i] = "not reached: "+m.name, true
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if !model.ValidName(m.id) {
				lines[i], failed[i] = m.name+": invalid container id", true
				return
			}
			notModified, err := d.post(dctx, verb.suffix, m.id, m.name)
			switch {
			case err != nil && dctx.Err() != nil:
				lines[i], failed[i] = "no answer: "+m.name, true
			case err != nil:
				lines[i], failed[i] = m.name+": "+err.Error(), true
			case notModified && verb.settled != "":
				lines[i] = m.name + verb.settled
			default:
				lines[i] = verb.did + m.name
			}
		}()
	}
	wg.Wait()

	bad := 0
	for _, f := range failed {
		if f {
			bad++
		}
	}
	output := strings.Join(lines, "\n")
	if bad > 0 {
		return output, fmt.Errorf("%s stack %s: %d of %d containers failed", verb.name, project, bad, len(members))
	}
	return output, nil
}

// pruneResponse is the one field every Engine API prune endpoint's response
// shares, named as Docker's API names it: ImagesDeleted, ContainersDeleted,
// VolumesDeleted and CachesDeleted differ by endpoint and this package reads
// none of them, so they are left for json.Unmarshal to ignore.
type pruneResponse struct {
	SpaceReclaimed uint64 `json:"SpaceReclaimed"`
}

// imagesPruneFilters is the filters query value POST /images/prune is
// called with, escaped for the URL: raw, it reads as
// `{"dangling":{"false":true}}`. dangling defaults to true, which prunes
// only untagged images; false widens that to every image no container
// uses, tagged or not, which is the space an operator running this by hand
// actually means.
var imagesPruneFilters = url.QueryEscape(`{"dangling":{"false":true}}`)

// Prune runs kinds' docker_prune endpoints in PruneKinds' canonical order --
// the order Target "all" always expands to -- continuing past a kind that
// errors so one unsupported endpoint never blocks the rest: build cache
// pruning needs BuildKit, which not every daemon has, and a volumes prune on
// a socket that briefly hiccups should not cost the images prune next to it.
func (d *Docker) Prune(ctx context.Context, kinds []model.PruneKind) []model.PruneResult {
	out := make([]model.PruneResult, 0, len(kinds))
	for _, k := range kinds {
		reclaimed, err := d.pruneOne(ctx, k)
		res := model.PruneResult{Kind: k, Reclaimed: reclaimed}
		if err != nil {
			res.Error = err.Error()
		}
		out = append(out, res)
	}
	return out
}

// pruneOne runs one kind's prune endpoint and returns the bytes it reclaimed.
func (d *Docker) pruneOne(ctx context.Context, kind model.PruneKind) (uint64, error) {
	switch kind {
	case model.PruneImages:
		return d.prune(ctx, "/images/prune?filters="+imagesPruneFilters)
	case model.PruneContainers:
		// No filters: the default already prunes every stopped container,
		// which is "the four in order" this kind is one of.
		return d.prune(ctx, "/containers/prune")
	case model.PruneVolumes:
		// Deliberately no "all" filter. The Engine API added it to also
		// remove named volumes nothing currently attaches to; without it,
		// the form used here, only anonymous volumes with no container are
		// removed -- the older, safer behavior, and the one every API
		// version /_ping's own version negotiation has ever answered
		// supports, so there is no version to branch on to get it.
		return d.prune(ctx, "/volumes/prune")
	case model.PruneBuildCache:
		// No filters: the default prunes only dangling cache, the safer
		// counterpart of "all" on this endpoint too.
		return d.prune(ctx, "/build/prune")
	default:
		return 0, fmt.Errorf("docker: %q is not a prune kind", kind)
	}
}

// prune POSTs path, which names one Engine API prune endpoint and its
// filters, and returns the bytes it reports reclaimed.
func (d *Docker) prune(ctx context.Context, path string) (uint64, error) {
	resp, err := d.do(ctx, http.MethodPost, path, nil)
	if err != nil {
		return 0, fmt.Errorf("prune: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, fmt.Errorf("prune: read response: %w", err)
	}
	if err := statusError("", resp.StatusCode, body); err != nil {
		return 0, fmt.Errorf("prune: %w", err)
	}
	var decoded pruneResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return 0, fmt.Errorf("prune: parse response: %w", err)
	}
	return decoded.SpaceReclaimed, nil
}

// Logs calls GET /containers/{nameOrID}/logs?stdout=1&stderr=1&tail=<lines>
// [&since=<unix-seconds>] and returns the text with the multiplexed stream
// headers removed. lines <= 0 means 100; lines above 5000 are capped at
// 5000. When opts.Match is set, up to 5000 lines are fetched regardless of
// lines so a sparse match still finds something, and the result is
// filtered to the last matching lines in Go.
func (d *Docker) Logs(ctx context.Context, nameOrID string, lines int, opts LogOptions) (string, error) {
	if !model.ValidName(nameOrID) {
		return "", fmt.Errorf("logs %q: %w", nameOrID, model.ErrInvalidName)
	}
	path := "/containers/" + nameOrID + "/logs?stdout=1&stderr=1&tail=" + strconv.Itoa(logFetchLines(lines, opts.Match))
	since, ok, err := dockerSince(time.Now(), opts.Since)
	if err != nil {
		return "", fmt.Errorf("logs %s: %w", nameOrID, err)
	}
	if ok {
		path += "&since=" + strconv.FormatInt(since, 10)
	}
	body, err := d.getBody(ctx, path, nameOrID)
	if err != nil {
		return "", fmt.Errorf("logs %s: %w", nameOrID, err)
	}
	text := string(body)
	if isMultiplexedStream(body) {
		text = demux(body)
	}
	return matchLines(strings.TrimSuffix(text, "\n"), opts.Match, lines), nil
}

// Tail calls GET /containers/{nameOrID}/logs?follow=1&stdout=1&stderr=1
// &tail=<lines>[&since=<unix-seconds>] and writes each line to w as Docker
// sends it, de-multiplexing the stream frames on the way through, until the
// container stops, ctx is done, or a write to w fails. lines is the tail
// sent before the follow begins; opts.Match filters what is written, in Go.
func (d *Docker) Tail(ctx context.Context, nameOrID string, lines int, opts LogOptions, w io.Writer) error {
	if !model.ValidName(nameOrID) {
		return fmt.Errorf("tail %q: %w", nameOrID, model.ErrInvalidName)
	}
	// clampLines, not logFetchLines: a follow's match filters what is on its
	// way to the reader rather than a fetched block, so the tail before it
	// is the tail the caller asked for whether or not a match is set.
	path := "/containers/" + nameOrID + "/logs?follow=1&stdout=1&stderr=1&tail=" + strconv.Itoa(clampLines(lines))
	since, ok, err := dockerSince(time.Now(), opts.Since)
	if err != nil {
		return fmt.Errorf("tail %s: %w", nameOrID, err)
	}
	if ok {
		path += "&since=" + strconv.FormatInt(since, 10)
	}
	resp, err := d.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return fmt.Errorf("tail %s: %w", nameOrID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("tail %s: %w", nameOrID, statusError(nameOrID, resp.StatusCode, body))
	}

	filter := NewLineFilter(w, opts.Match)
	err = copyDockerStream(resp.Body, filter)
	// Flushed whichever way the follow ended: a line Docker sent without its
	// newline is still a line somebody was waiting to see.
	if ferr := filter.Flush(); err == nil {
		err = ferr
	}
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("tail %s: %w", nameOrID, err)
	}
	return nil
}

// copyDockerStream copies a following log response into w, stripping the
// eight-byte frame headers a container without a TTY is multiplexed with.
// Which of the two shapes it is is decided from the first eight bytes,
// exactly as a fetched log's is — a follow cannot be read whole first, so
// they are peeked rather than examined after the fact.
func copyDockerStream(r io.Reader, w io.Writer) error {
	br := bufio.NewReader(r)
	head, err := br.Peek(dockerFrameHeader)
	if err != nil {
		// Fewer than eight bytes will ever arrive, so whatever they are they
		// are not a frame header: they are the log itself.
		_, cerr := io.Copy(w, br)
		return cerr
	}
	if !isMultiplexedStream(head) {
		_, err := io.Copy(w, br)
		return err
	}
	var header [dockerFrameHeader]byte
	for {
		if _, err := io.ReadFull(br, header[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
		size := int64(binary.BigEndian.Uint32(header[4:8]))
		if size == 0 {
			continue
		}
		if _, err := io.CopyN(w, br, size); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
	}
}

// dockerSince turns a LogOptions.Since value into the unix-seconds instant
// Docker's since query parameter wants. An RFC 3339 value names an absolute
// instant and is converted directly; anything else is a duration or day
// count relative to now, evaluated on the agent's own clock — the one the
// request actually runs against, not the hub's, and Docker's API takes an
// absolute instant, never a relative one the way journalctl does. ok is
// false when since is empty, meaning no lower bound was asked for.
func dockerSince(now time.Time, since string) (unixSeconds int64, ok bool, err error) {
	if since == "" {
		return 0, false, nil
	}
	if t, err := time.Parse(time.RFC3339, since); err == nil {
		return t.Unix(), true, nil
	}
	d, err := parseSinceDuration(since)
	if err != nil {
		return 0, false, err
	}
	return now.Add(-d).Unix(), true, nil
}

// parseSinceDuration turns a duration ("30m", "2h") or day count ("7d")
// into how far back to look, tolerating a leading "-" the same way
// journalctlSince does: a caller who signed the duration meant to look
// back, not forward.
func parseSinceDuration(s string) (time.Duration, error) {
	s = strings.TrimPrefix(s, "-")
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.ParseFloat(days, 64)
		if err != nil {
			return 0, fmt.Errorf("collect: %q is not a duration", s)
		}
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("collect: %q is not a duration", s)
	}
	if d < 0 {
		d = -d
	}
	return d, nil
}

// getBody performs a GET and returns the body of a 2xx response. name, when
// non-empty, is the unit or container the request named, so a 404 can say
// what was not found rather than just that something was not found.
func (d *Docker) getBody(ctx context.Context, path, name string) ([]byte, error) {
	resp, err := d.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if err := statusError(name, resp.StatusCode, body); err != nil {
		return nil, err
	}
	return body, nil
}

// do issues one request against the configured base. It is the single place
// that knows there is no socket configured, so every public method fails the
// same way in that case instead of each checking d.base itself.
func (d *Docker) do(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	if d.base == "" {
		return nil, fmt.Errorf("docker: no socket configured")
	}
	req, err := http.NewRequestWithContext(ctx, method, d.base+path, body)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	resp, err := d.send(req)
	if err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	return resp, nil
}

// errDockerNotFound is what a 404 from the daemon comes back as, so a caller can tell a container that is not there
// from a failure.
var errDockerNotFound = errors.New("not found")

// statusError turns a non-2xx Docker response into an error, or nil for a
// 2xx.
func statusError(name string, status int, body []byte) error {
	if status >= 200 && status < 300 {
		return nil
	}
	if status == http.StatusNotFound {
		if name != "" {
			return fmt.Errorf("%s: %w", name, errDockerNotFound)
		}
		return errDockerNotFound
	}
	return fmt.Errorf("docker: status %d: %s", status, strings.TrimSpace(string(body)))
}

// isMultiplexedStream reports whether data opens with a Docker log stream
// frame header: byte 0 is the stream type (0 stdin, 1 stdout, 2 stderr) and
// bytes 1-3 are always zero. A container run with a TTY has no such framing
// and its logs are returned as-is.
func isMultiplexedStream(data []byte) bool {
	return len(data) >= dockerFrameHeader && data[0] <= 2 && data[1] == 0 && data[2] == 0 && data[3] == 0
}

// dockerFrameHeader is the size of one multiplexed log frame's header: the
// stream type, three zero bytes, and the payload size as a big-endian
// uint32.
const dockerFrameHeader = 8

// demux strips the 8-byte frame headers from a multiplexed Docker log
// stream and concatenates what remains. A frame whose declared size runs
// past what is actually left in data is truncated to what is there, rather
// than dropped, so a response cut short still yields whatever arrived.
func demux(data []byte) string {
	var out bytes.Buffer
	for len(data) >= 8 {
		size := binary.BigEndian.Uint32(data[4:8])
		data = data[8:]
		if uint64(len(data)) < uint64(size) {
			out.Write(data)
			break
		}
		out.Write(data[:size])
		data = data[size:]
	}
	return out.String()
}
