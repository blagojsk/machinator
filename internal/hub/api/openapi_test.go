package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestOpenAPIDocument checks the document GET /api/openapi.json answers
// against the table it is rendered from: every entry has an operation, every
// $ref it carries resolves to a schema that exists, and the document is
// stable -- the same bytes on a second request, since a client diffing two
// fetches should see nothing move that it did not ask to change.
func TestOpenAPIDocument(t *testing.T) {
	h := newTestHub(t)

	resp := h.do(http.MethodGet, openAPIPath, h.readToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	raw := body(t, resp)

	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode document: %v", err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Errorf("openapi = %v, want 3.1.0", doc["openapi"])
	}
	info, _ := doc["info"].(map[string]any)
	if info["version"] != testVersion {
		t.Errorf("info.version = %v, want %q", info["version"], testVersion)
	}

	paths, _ := doc["paths"].(map[string]any)
	if len(paths) == 0 {
		t.Fatal("paths is empty")
	}
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)

	a := &api{svc: h.svc, version: testVersion}
	entries := a.table()
	if len(entries) == 0 {
		t.Fatal("table() is empty")
	}
	methodKey := map[string]string{
		http.MethodGet: "get", http.MethodPost: "post",
		http.MethodPut: "put", http.MethodDelete: "delete",
	}
	for _, ep := range entries {
		item, ok := paths[ep.Pattern].(map[string]any)
		if !ok {
			t.Errorf("%s %s: no path item in the document", ep.Method, ep.Pattern)
			continue
		}
		if _, ok := item[methodKey[ep.Method]]; !ok {
			t.Errorf("%s %s: no operation in the document", ep.Method, ep.Pattern)
		}
	}

	var walk func(v any)
	walk = func(v any) {
		switch val := v.(type) {
		case map[string]any:
			if ref, ok := val["$ref"].(string); ok {
				name := strings.TrimPrefix(ref, "#/components/schemas/")
				if _, ok := schemas[name]; !ok {
					t.Errorf("dangling $ref %q", ref)
				}
			}
			for _, vv := range val {
				walk(vv)
			}
		case []any:
			for _, vv := range val {
				walk(vv)
			}
		}
	}
	walk(doc)

	resp2 := h.do(http.MethodGet, openAPIPath, h.readToken, nil)
	raw2 := body(t, resp2)
	if raw != raw2 {
		t.Fatal("the document is not stable across two requests")
	}
}

// TestOpenAPIRequiresToken checks the document sits behind the same read
// door as every other non-agent /api/* route: "one credential per door,
// both ways" makes no exception for a client that has not fetched the
// document yet, and a host token is not the credential this door takes
// either.
func TestOpenAPIRequiresToken(t *testing.T) {
	h := newTestHub(t)

	resp := h.do(http.MethodGet, openAPIPath, "", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
	}

	resp2 := h.do(http.MethodGet, openAPIPath, h.hostSecret, nil)
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("host token: status = %d, want %d", resp2.StatusCode, http.StatusUnauthorized)
	}

	resp3 := h.do(http.MethodGet, openAPIPath, h.readToken, nil)
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("read token: status = %d, want %d", resp3.StatusCode, http.StatusOK)
	}
}

// schemaOf decodes doc's components.schemas[name] into the same shape
// structSchema produces, or fails the test: every case below names a schema
// the document is expected to carry.
func schemaOf(t *testing.T, doc map[string]any, name string) map[string]any {
	t.Helper()
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	schema, ok := schemas[name].(map[string]any)
	if !ok {
		t.Fatalf("schema %q not found among %v", name, mapKeys(schemas))
	}
	return schema
}

func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// requiredOf reads a schema's own "required" list, or nil when it carries
// none.
func requiredOf(schema map[string]any) []string {
	raw, ok := schema["required"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, len(raw))
	for i, v := range raw {
		out[i] = v.(string)
	}
	return out
}

// TestOpenAPIRequestRequiredFields checks the explicit api:"required" marker
// drives the document's required list for a request struct rather than the
// pointer/omitempty inference every other struct still gets: checkRequest's
// own name and url are required, but interval_seconds, timeout_seconds and
// expect_status are not, even though all three are plain non-pointer ints
// with no omitempty -- POST /api/checks defaults every one of them.
func TestOpenAPIRequestRequiredFields(t *testing.T) {
	h := newTestHub(t)
	doc := decodeDocument(t, h)

	checkReq := schemaOf(t, doc, "checkRequest")
	if got := requiredOf(checkReq); len(got) != 2 || got[0] != "name" || got[1] != "url" {
		t.Errorf("checkRequest required = %v, want [name url]", got)
	}
	if props, _ := checkReq["properties"].(map[string]any); props["interval_seconds"] == nil {
		t.Error("checkRequest has no interval_seconds property")
	}

	snoozeReq := schemaOf(t, doc, "snoozeRequest")
	if got := requiredOf(snoozeReq); len(got) != 1 || got[0] != "level" {
		t.Errorf("snoozeRequest required = %v, want [level]", got)
	}
}

// decodeDocument fetches and decodes the OpenAPI document into a plain
// map, the shape every test in this file that inspects it by hand shares.
func decodeDocument(t *testing.T, h *testHub) map[string]any {
	t.Helper()
	resp := h.do(http.MethodGet, openAPIPath, h.readToken, nil)
	raw := body(t, resp)
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode document: %v", err)
	}
	return doc
}

// pathOperation reads doc.paths[pattern][method], or fails the test.
func pathOperation(t *testing.T, doc map[string]any, pattern, method string) map[string]any {
	t.Helper()
	paths, _ := doc["paths"].(map[string]any)
	item, ok := paths[pattern].(map[string]any)
	if !ok {
		t.Fatalf("no path item for %q among %v", pattern, mapKeys(paths))
	}
	op, ok := item[method].(map[string]any)
	if !ok {
		t.Fatalf("%s %q: no operation", method, pattern)
	}
	return op
}

// TestOpenAPITailBodyIsOptional checks a tail operation's own
// requestBody.required is false: the handler accepts no body at all, and
// the document must say so rather than claim every Request-carrying
// endpoint's body is mandatory.
func TestOpenAPITailBodyIsOptional(t *testing.T) {
	h := newTestHub(t)
	doc := decodeDocument(t, h)

	op := pathOperation(t, doc, "/api/hosts/{host}/units/{unit}/tail", "post")
	reqBody, ok := op["requestBody"].(map[string]any)
	if !ok {
		t.Fatal("tail operation has no requestBody")
	}
	if required, _ := reqBody["required"].(bool); required {
		t.Error("tail requestBody.required = true, want false")
	}
}

// TestOpenAPIEventsExportDescribesBothMediaTypes checks the events export
// operation's 200 response carries both its media types: application/x-ndjson
// with the Event schema's own description explaining the stream OpenAPI has
// no shape for, and text/csv described on its own terms.
func TestOpenAPIEventsExportDescribesBothMediaTypes(t *testing.T) {
	h := newTestHub(t)
	doc := decodeDocument(t, h)

	op := pathOperation(t, doc, "/api/events/export", "get")
	responses, _ := op["responses"].(map[string]any)
	resp, ok := responses["200"].(map[string]any)
	if !ok {
		t.Fatal("events export operation has no 200 response")
	}
	content, _ := resp["content"].(map[string]any)

	ndjson, ok := content["application/x-ndjson"].(map[string]any)
	if !ok {
		t.Fatal("events export response has no application/x-ndjson media type")
	}
	schema, _ := ndjson["schema"].(map[string]any)
	if desc, _ := schema["description"].(string); desc == "" {
		t.Error("events export ndjson schema has no description explaining the stream")
	}

	csv, ok := content["text/csv"].(map[string]any)
	if !ok {
		t.Fatal("events export response has no text/csv media type")
	}
	csvSchema, _ := csv["schema"].(map[string]any)
	if desc, _ := csvSchema["description"].(string); desc == "" {
		t.Error("events export csv schema has no description")
	}
}
