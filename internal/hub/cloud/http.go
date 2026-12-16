package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// doJSON sends one bearer-authenticated HTTP request, JSON-encoding body
// when it is not nil, and returns the raw status and response body. It
// never logs the request body or bearerToken, and it never returns them
// wrapped in an error either: a transport failure -- building the request, a
// dial or read failure -- says only that, and an HTTP-level failure is left
// for the caller to turn into an [Error] with the provider's own message,
// read out of the body this function did read but never logged.
func doJSON(ctx context.Context, hc *http.Client, method, url, bearerToken string, body any) (status int, respBody []byte, err error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("cloud: encode request: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return 0, nil, fmt.Errorf("cloud: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+bearerToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("cloud: request: %w", err)
	}
	defer resp.Body.Close()
	respBody, err = io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("cloud: read response: %w", err)
	}
	return resp.StatusCode, respBody, nil
}

// firstNonEmpty returns a, or b when a is empty -- every provider's Options
// falls back to an id when the field it would rather show is blank.
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
