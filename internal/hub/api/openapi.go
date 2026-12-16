package api

import (
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

// openAPIPath is where the OpenAPI document is served, behind the read door
// like every other non-agent /api/* route: "one credential per door, both
// ways" makes no exception for a client that does not hold one yet.
const openAPIPath = "/api/openapi.json"

// Document is the root of an OpenAPI 3.1 document, hand-written rather than
// built with a library: the table already carries everything a document
// needs, and a library would need to be taught this API's own shapes anyway.
type Document struct {
	OpenAPI    string               `json:"openapi"`
	Info       Info                 `json:"info"`
	Servers    []Server             `json:"servers"`
	Paths      map[string]*PathItem `json:"paths"`
	Components Components           `json:"components"`
}

// Info is the document's own identity: the hub's build version, so a
// generated client can tell which hub it was pointed at.
type Info struct {
	Title   string `json:"title"`
	Version string `json:"version"`
}

// Server is one base URL a client can reach the API at. The hub is served
// behind whatever host and scheme its reverse proxy terminates, so the one
// server here is relative: "/".
type Server struct {
	URL string `json:"url"`
}

// PathItem groups every method registered on one pattern. The API only ever
// uses these four.
type PathItem struct {
	Get    *Operation `json:"get,omitempty"`
	Post   *Operation `json:"post,omitempty"`
	Put    *Operation `json:"put,omitempty"`
	Delete *Operation `json:"delete,omitempty"`
}

// Operation is one method on one path. XScope names the door beyond "some
// bearer token" a caller needs -- agent, read or act -- which plain OpenAPI
// security has no room for: a vendor extension, since both an x-prefixed
// field and an unrecognised one are always legal wherever an object is.
type Operation struct {
	Summary     string                `json:"summary"`
	Parameters  []Parameter           `json:"parameters,omitempty"`
	RequestBody *RequestBody          `json:"requestBody,omitempty"`
	Responses   map[string]Response   `json:"responses"`
	Security    []map[string][]string `json:"security,omitempty"`
	XScope      string                `json:"x-scope,omitempty"`
}

// Parameter is one path or query parameter.
type Parameter struct {
	Name        string  `json:"name"`
	In          string  `json:"in"`
	Required    bool    `json:"required"`
	Description string  `json:"description,omitempty"`
	Schema      *Schema `json:"schema"`
}

// RequestBody is what an operation decodes.
type RequestBody struct {
	Required bool                 `json:"required"`
	Content  map[string]MediaType `json:"content"`
}

// Response is one status code's answer.
type Response struct {
	Description string               `json:"description"`
	Content     map[string]MediaType `json:"content,omitempty"`
	Headers     map[string]Header    `json:"headers,omitempty"`
}

// Header describes one response header beyond Content-Type -- the release
// download's own X-Machinator-Sha256 being the one case so far.
type Header struct {
	Description string  `json:"description"`
	Schema      *Schema `json:"schema"`
}

// MediaType carries one content type's schema.
type MediaType struct {
	Schema *Schema `json:"schema"`
}

// Schema is a JSON Schema fragment, the small subset schemaFor produces:
// primitives, arrays, objects with named properties, a $ref to a named one
// in Components.Schemas, and additionalProperties for a map. Description is
// never reflected -- it carries what a Go type cannot, a stream's own
// repetition chief among them -- so it is set by hand wherever an endpoint's
// table entry asks for it.
type Schema struct {
	Ref                  string             `json:"$ref,omitempty"`
	Type                 string             `json:"type,omitempty"`
	Format               string             `json:"format,omitempty"`
	Description          string             `json:"description,omitempty"`
	Items                *Schema            `json:"items,omitempty"`
	Properties           map[string]*Schema `json:"properties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	AdditionalProperties *Schema            `json:"additionalProperties,omitempty"`
}

// Components holds every named schema the paths reference, and the one
// security scheme every door but none needs.
type Components struct {
	Schemas         map[string]*Schema        `json:"schemas"`
	SecuritySchemes map[string]SecurityScheme `json:"securitySchemes"`
}

// SecurityScheme describes the one credential shape the API and MCP take: a
// bearer token, host or API alike -- which one is a fact about the door, in
// x-scope, not about the scheme itself.
type SecurityScheme struct {
	Type   string `json:"type"`
	Scheme string `json:"scheme"`
}

// getOpenAPI handles GET /api/openapi.json: the document rendered from the
// table, behind the same read door as every other read endpoint.
func (a *api) getOpenAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.openAPIDocument())
}

// openAPIDocument renders the table into an OpenAPI 3.1 document. Every path
// is spelled exactly once in the table; this walks it and nowhere else.
func (a *api) openAPIDocument() Document {
	schemas := map[string]*Schema{}
	paths := map[string]*PathItem{}
	for _, ep := range a.table() {
		item := paths[ep.Pattern]
		if item == nil {
			item = &PathItem{}
			paths[ep.Pattern] = item
		}
		op := operationFor(ep, schemas)
		switch ep.Method {
		case http.MethodGet:
			item.Get = op
		case http.MethodPost:
			item.Post = op
		case http.MethodPut:
			item.Put = op
		case http.MethodDelete:
			item.Delete = op
		}
	}
	return Document{
		OpenAPI: "3.1.0",
		Info:    Info{Title: "machinator", Version: a.version},
		Servers: []Server{{URL: "/"}},
		Paths:   paths,
		Components: Components{
			Schemas:         schemas,
			SecuritySchemes: map[string]SecurityScheme{"bearer": {Type: "http", Scheme: "bearer"}},
		},
	}
}

// operationFor builds one operation from a table entry, registering whatever
// schemas its request and response reference.
func operationFor(ep endpoint, schemas map[string]*Schema) *Operation {
	op := &Operation{Summary: ep.Summary, Responses: map[string]Response{}}
	for _, p := range ep.Params {
		op.Parameters = append(op.Parameters, Parameter{
			Name: p.Name, In: p.In, Required: p.Required || p.In == "path",
			Description: p.Description, Schema: &Schema{Type: p.Type},
		})
	}
	if ep.Request != nil {
		ct := ep.RequestContentType
		if ct == "" {
			ct = "application/json"
		}
		op.RequestBody = &RequestBody{
			Required: !ep.BodyOptional,
			Content:  map[string]MediaType{ct: {Schema: schemaFor(ep.Request, schemas)}},
		}
	}
	status := ep.Status
	if status == 0 {
		status = http.StatusOK
	}
	resp := Response{Description: http.StatusText(status)}
	switch {
	case ep.ResponseText != "":
		ct := ep.ResponseContentType
		if ct == "" {
			ct = "text/plain"
		}
		resp.Content = map[string]MediaType{ct: {Schema: &Schema{Type: "string", Description: ep.ResponseText}}}
	case ep.ResponseBinary:
		ct := ep.ResponseContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		resp.Content = map[string]MediaType{ct: {Schema: &Schema{Type: "string", Format: "binary"}}}
	case ep.Response != nil:
		ct := ep.ResponseContentType
		if ct == "" {
			ct = "application/json"
		}
		schema := schemaFor(ep.Response, schemas)
		if ep.StreamDescription != "" {
			schema.Description = ep.StreamDescription
		}
		content := map[string]MediaType{ct: {Schema: schema}}
		if ep.AltResponseContentType != "" {
			content[ep.AltResponseContentType] = MediaType{
				Schema: &Schema{Type: "string", Description: ep.AltResponseDescription},
			}
		}
		resp.Content = content
	}
	if len(ep.ResponseHeaders) > 0 {
		resp.Headers = make(map[string]Header, len(ep.ResponseHeaders))
		for name, description := range ep.ResponseHeaders {
			resp.Headers[name] = Header{Description: description, Schema: &Schema{Type: "string"}}
		}
	}
	op.Responses[strconv.Itoa(status)] = resp
	if ep.Door != doorNone {
		op.Security = []map[string][]string{{"bearer": {}}}
		op.XScope = string(ep.Door)
	}
	return op
}

// timeType is what every model.Time field actually is, compared once rather
// than reconstructed on every call.
var timeType = reflect.TypeOf(time.Time{})

// schemaFor returns t's schema, registering a struct type into schemas under
// its own name (once, however many fields reference it) and returning a
// $ref to it rather than inlining it every time. Pointers are unwrapped to
// their element's schema -- a pointer's own optionality is the caller
// field's to record, in Required, not the schema's to carry.
func schemaFor(t reflect.Type, schemas map[string]*Schema) *Schema {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == timeType {
		return &Schema{Type: "string", Format: "date-time"}
	}
	switch t.Kind() {
	case reflect.String:
		return &Schema{Type: "string"}
	case reflect.Bool:
		return &Schema{Type: "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return &Schema{Type: "integer"}
	case reflect.Float32, reflect.Float64:
		return &Schema{Type: "number"}
	case reflect.Slice, reflect.Array:
		return &Schema{Type: "array", Items: schemaFor(t.Elem(), schemas)}
	case reflect.Map:
		if t.Elem().Kind() == reflect.Interface {
			// A map to any (model.Source, a channel's Config values) has no
			// further constraint to express: any JSON value is valid.
			return &Schema{Type: "object"}
		}
		return &Schema{Type: "object", AdditionalProperties: schemaFor(t.Elem(), schemas)}
	case reflect.Interface:
		return &Schema{}
	case reflect.Struct:
		name := t.Name()
		if _, ok := schemas[name]; !ok {
			schemas[name] = structSchema(t, schemas)
		}
		return &Schema{Ref: "#/components/schemas/" + name}
	default:
		return &Schema{}
	}
}

// apiTag is the struct tag key a field carries to opt its whole struct into
// explicit-required mode: see hasAPITag.
const apiTag = "api"

// hasAPITag reports whether any field of t carries an api tag at all, which
// is what tells structSchema apart a request struct that has opted into
// explicit-required mode from every other struct -- a response, or an
// internal contract such as model.Report or model.CommandResult -- that has
// not and still gets the pointer/omitempty inference below.
func hasAPITag(t reflect.Type) bool {
	for i := 0; i < t.NumField(); i++ {
		if _, ok := t.Field(i).Tag.Lookup(apiTag); ok {
			return true
		}
	}
	return false
}

// structSchema reflects one struct's own fields into an object schema. An
// embedded field with no json tag of its own is inlined -- encoding/json
// promotes its fields the same way -- rather than nested, which is what
// hub.CheckStatus and hub.ContainerStatus both rely on to read as a check or
// a container with one field added.
//
// required ordinarily comes from the same signal encoding/json itself reads:
// a pointer field, or one tagged omitempty, is optional and everything else
// is not. That heuristic is wrong for a request body a handler defaults
// fields on -- POST /api/checks's own interval_seconds, timeout_seconds and
// expect_status are plain, non-pointer ints with no omitempty, and none of
// them is a field a caller has to send. A struct that carries an api struct
// tag on any field opts out of the heuristic entirely: required then lists
// only the fields tagged api:"required", and every other field, tagged or
// not, is optional -- api:"optional" is nothing but documentation once a
// struct has opted in, since anything but "required" already means that.
func structSchema(t reflect.Type, schemas map[string]*Schema) *Schema {
	props := map[string]*Schema{}
	var required []string
	explicit := hasAPITag(t)
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue // unexported; json ignores it too
		}
		tag, hasTag := f.Tag.Lookup("json")
		if tag == "-" {
			continue
		}
		name, omitempty := jsonTagName(tag)

		if f.Anonymous && !hasTag {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && ft != timeType {
				embedded := structSchema(ft, schemas)
				for k, v := range embedded.Properties {
					props[k] = v
				}
				required = append(required, embedded.Required...)
				continue
			}
		}

		if name == "" {
			name = f.Name
		}
		ft := f.Type
		optional := omitempty
		for ft.Kind() == reflect.Pointer {
			optional = true
			ft = ft.Elem()
		}
		props[name] = schemaFor(f.Type, schemas)
		switch {
		case explicit:
			if f.Tag.Get(apiTag) == "required" {
				required = append(required, name)
			}
		case !optional:
			required = append(required, name)
		}
	}
	sort.Strings(required)
	return &Schema{Type: "object", Properties: props, Required: required}
}

// jsonTagName splits a struct field's json tag into the name it renames the
// field to ("" keeps the field's own name) and whether it carries
// omitempty.
func jsonTagName(tag string) (name string, omitempty bool) {
	parts := strings.Split(tag, ",")
	name = parts[0]
	for _, opt := range parts[1:] {
		if opt == "omitempty" {
			omitempty = true
		}
	}
	return name, omitempty
}
