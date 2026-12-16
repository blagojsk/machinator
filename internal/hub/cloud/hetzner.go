package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// HetznerBaseURL is the production Hetzner Cloud API's base URL. A test
// passes a httptest server's URL to [NewHetzner] instead.
const HetznerBaseURL = "https://api.hetzner.cloud/v1"

// hetznerClient is [Provider] over the Hetzner Cloud API
// (https://docs.hetzner.cloud/): POST /servers, GET /servers/{id},
// DELETE /servers/{id}, POST /servers/{id}/actions/reboot, GET /locations, GET /server_types and
// GET /images?type=system, all bearer-authenticated.
type hetznerClient struct {
	baseURL string
	token   string
	hc      *http.Client
}

// NewHetzner returns a [Provider] over the Hetzner Cloud API at baseURL. A
// nil hc means [http.DefaultClient].
func NewHetzner(baseURL, token string, hc *http.Client) Provider {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &hetznerClient{baseURL: baseURL, token: token, hc: hc}
}

// hetznerServer is the "server" object every server-shaped Hetzner response
// nests, read into a [Server] by hetznerServerOf. The location and
// server_type a create request took by name come back as objects on read;
// this package never needs them back, so they are not modelled here.
type hetznerServer struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	PublicNet struct {
		IPv4 struct {
			IP string `json:"ip"`
		} `json:"ipv4"`
	} `json:"public_net"`
}

// hetznerServerOf reads one hetznerServer into the shape every provider
// answers in.
func hetznerServerOf(s hetznerServer) Server {
	return Server{
		ID:     strconv.FormatInt(s.ID, 10),
		Name:   s.Name,
		Status: s.Status,
		IPv4:   s.PublicNet.IPv4.IP,
	}
}

// hetznerServerResponse is what POST /servers and GET /servers/{id} both
// answer with: the server, and -- on create -- the action that is creating
// it, which this package has no use for beyond knowing the call succeeded.
type hetznerServerResponse struct {
	Server hetznerServer `json:"server"`
}

// hetznerCreateRequest is POST /servers' body.
type hetznerCreateRequest struct {
	Name       string   `json:"name"`
	ServerType string   `json:"server_type"`
	Image      string   `json:"image"`
	Location   string   `json:"location"`
	UserData   string   `json:"user_data,omitempty"`
	SSHKeys    []string `json:"ssh_keys,omitempty"`
}

// hetznerErrorResponse is the shape every Hetzner error answers in:
// {"error": {"code": "...", "message": "..."}}.
type hetznerErrorResponse struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// hetznerErrorMessage reads the one field of an error body this package
// shows a caller. body that does not parse -- a proxy's own HTML error page,
// say -- becomes a generic message rather than a decode failure, since a
// provider failure that could not be understood should still read as a
// provider failure.
func hetznerErrorMessage(body []byte) string {
	var e hetznerErrorResponse
	if err := json.Unmarshal(body, &e); err != nil || e.Error.Message == "" {
		return "hetzner: request failed"
	}
	return e.Error.Message
}

func (c *hetznerClient) do(ctx context.Context, method, path string, body, out any) error {
	status, respBody, err := doJSON(ctx, c.hc, method, c.baseURL+path, c.token, body)
	if err != nil {
		return err
	}
	if status >= 300 {
		return &Error{Provider: "hetzner", Status: status, Message: hetznerErrorMessage(respBody)}
	}
	if out == nil || len(respBody) == 0 {
		return nil
	}
	return json.Unmarshal(respBody, out)
}

// CreateServer sends POST /servers.
func (c *hetznerClient) CreateServer(ctx context.Context, req CreateRequest) (Server, error) {
	body := hetznerCreateRequest{
		Name:       req.Name,
		ServerType: req.Size,
		Image:      req.Image,
		Location:   req.Region,
		UserData:   req.UserData,
		SSHKeys:    req.SSHKeys,
	}
	var resp hetznerServerResponse
	if err := c.do(ctx, http.MethodPost, "/servers", body, &resp); err != nil {
		return Server{}, err
	}
	return hetznerServerOf(resp.Server), nil
}

// GetServer sends GET /servers/{id}.
func (c *hetznerClient) GetServer(ctx context.Context, id string) (Server, error) {
	var resp hetznerServerResponse
	if err := c.do(ctx, http.MethodGet, "/servers/"+id, nil, &resp); err != nil {
		return Server{}, err
	}
	return hetznerServerOf(resp.Server), nil
}

// DeleteServer sends DELETE /servers/{id}.
func (c *hetznerClient) DeleteServer(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/servers/"+id, nil, nil)
}

// RebootServer sends POST /servers/{id}/actions/reboot, Hetzner's soft
// reboot, with no body.
func (c *hetznerClient) RebootServer(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/servers/"+id+"/actions/reboot", nil, nil)
}

// hetznerMeta is the pagination block on every Hetzner list response:
// meta.pagination.next_page is 0 once there is no next page --
// https://docs.hetzner.cloud/#pagination.
type hetznerMeta struct {
	Meta struct {
		Pagination struct {
			NextPage int `json:"next_page"`
		} `json:"pagination"`
	} `json:"meta"`
}

// hetznerLocationsResponse is GET /locations' body.
type hetznerLocationsResponse struct {
	Locations []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"locations"`
	hetznerMeta
}

// hetznerServerTypesResponse is GET /server_types' body.
type hetznerServerTypesResponse struct {
	ServerTypes []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"server_types"`
	hetznerMeta
}

// hetznerImagesResponse is GET /images' body.
type hetznerImagesResponse struct {
	Images []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"images"`
	hetznerMeta
}

// hetznerPage appends "page=n" to a path that may already carry a query
// string of its own, the way "/images?type=system" does.
func hetznerPage(path string, page int) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "page=" + strconv.Itoa(page)
}

// Options reads GET /locations, GET /server_types and GET /images?type=system,
// following meta.pagination.next_page on each until Hetzner stops returning
// one -- an account with more than one page of any of them would otherwise
// see only its first. Every id CreateRequest takes back is the name
// Hetzner's own API accepts in the create request -- "fsn1", "cx22",
// "ubuntu-24.04" -- never the numeric id the objects also carry, which
// POST /servers does not take.
func (c *hetznerClient) Options(ctx context.Context) (regions, sizes, images []Option, err error) {
	for page := 1; page != 0; {
		var locations hetznerLocationsResponse
		if err = c.do(ctx, http.MethodGet, hetznerPage("/locations", page), nil, &locations); err != nil {
			return nil, nil, nil, err
		}
		for _, l := range locations.Locations {
			regions = append(regions, Option{ID: l.Name, Name: firstNonEmpty(l.Description, l.Name)})
		}
		page = locations.Meta.Pagination.NextPage
	}

	for page := 1; page != 0; {
		var types hetznerServerTypesResponse
		if err = c.do(ctx, http.MethodGet, hetznerPage("/server_types", page), nil, &types); err != nil {
			return nil, nil, nil, err
		}
		for _, t := range types.ServerTypes {
			sizes = append(sizes, Option{ID: t.Name, Name: firstNonEmpty(t.Description, t.Name)})
		}
		page = types.Meta.Pagination.NextPage
	}

	for page := 1; page != 0; {
		var imgs hetznerImagesResponse
		if err = c.do(ctx, http.MethodGet, hetznerPage("/images?type=system", page), nil, &imgs); err != nil {
			return nil, nil, nil, err
		}
		for _, im := range imgs.Images {
			images = append(images, Option{ID: im.Name, Name: firstNonEmpty(im.Description, im.Name)})
		}
		page = imgs.Meta.Pagination.NextPage
	}
	return regions, sizes, images, nil
}
