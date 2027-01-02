package uptime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// maxProbeBody is how much of a response body Probe reads before discarding
// it. A probe cares about the status line, not the payload, but the body
// still has to be drained for the connection to be reused — capped so a
// misbehaving target cannot make a probe read forever.
const maxProbeBody = 1 << 20 // 1 MiB

// Probe performs one request for chk and returns the result without storing
// it. Exported so a "run now" can reuse it later.
func (c *Checker) Probe(ctx context.Context, chk model.Check) model.CheckResult {
	result := model.CheckResult{
		CheckID: chk.ID,
		At:      c.clock(),
	}

	timeout := time.Duration(chk.TimeoutSeconds) * time.Second
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(pctx, http.MethodGet, chk.URL, nil)
	if err != nil {
		result.Error = probeErrorText(err, chk.TimeoutSeconds)
		return result
	}
	req.Header.Set("User-Agent", c.userAgent)

	// Latency is measured to response headers, not to a fully read body: a
	// slow body has nothing to do with whether the service answered.
	start := time.Now()
	resp, err := c.http.Do(req)
	latency := time.Since(start)
	if err != nil {
		result.Error = probeErrorText(err, chk.TimeoutSeconds)
		return result
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxProbeBody))

	result.LatencyMS = latency.Milliseconds()
	result.Status = resp.StatusCode
	if chk.ExpectStatus == 0 {
		result.OK = resp.StatusCode >= 200 && resp.StatusCode < 300
	} else {
		result.OK = resp.StatusCode == chk.ExpectStatus
	}
	return result
}

// probeErrorText turns a failed request into the text a CheckResult carries.
// The stdlib's own text for an expired context ("context deadline exceeded")
// names the mechanism, not the check; this names the check's own timeout
// instead, which is what someone reading the result later actually wants.
func probeErrorText(err error, timeoutSeconds int) string {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return fmt.Sprintf("timeout after %ds", timeoutSeconds)
	}
	return strings.TrimSpace(err.Error())
}
