package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// DigitalOceanBaseURL is the production DigitalOcean API's base URL. A test
// passes a httptest server's URL to [NewDigitalOcean] instead.
const DigitalOceanBaseURL = "https://api.digitalocean.com/v2"

// digitalOceanClient is [Provider] over the DigitalOcean API
// (https://docs.digitalocean.com/reference/api/): POST /droplets,
// GET /droplets/{id}, DELETE /droplets/{id}, POST /droplets/{id}/actions, GET /regions, GET /sizes and
// GET /images?type=distribution, all bearer-authenticated.
type digitalOceanClient struct {
	baseURL string
	token   string
	hc      *http.Client
}

// NewDigitalOcean returns a [Provider] over the DigitalOcean API at
// baseURL. A nil hc means [http.DefaultClient].
func NewDigitalOcean(baseURL, token string, hc *http.Client) Provider {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &digitalOceanClient{baseURL: baseURL, token: token, hc: hc}
}

// digitalOceanDroplet is the "droplet" object every droplet-shaped response
// nests, read into a [Server] by digitalOceanServerOf.
type digitalOceanDroplet struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"` // "new", "active", "off", ...
	Networks struct {
		V4 []struct {
			IPAddress string `json:"ip_address"`
			Type      string `json:"type"` // "public" or "private"
		} `json:"v4"`
	} `json:"networks"`
}

// digitalOceanServerOf reads one digitalOceanDroplet into the shape every
// provider answers in, taking the first public v4 address there is: a fresh
// droplet has none yet, and GetServer is polled until one appears.
func digitalOceanServerOf(d digitalOceanDroplet) Server {
	s := Server{ID: strconv.FormatInt(d.ID, 10), Name: d.Name, Status: d.Status}
	for _, n := range d.Networks.V4 {
		if n.Type == "public" && n.IPAddress != "" {
			s.IPv4 = n.IPAddress
			break
		}
	}
	return s
}

// digitalOceanDropletResponse is what POST /droplets and GET /droplets/{id}
// both answer with.
type digitalOceanDropletResponse struct {
	Droplet digitalOceanDroplet `json:"droplet"`
}

// digitalOceanCreateRequest is POST /droplets' body.
type digitalOceanCreateRequest struct {
	Name     string `json:"name"`
	Region   string `json:"region"`
	Size     string `json:"size"`
	Image    string `json:"image"`
	UserData string `json:"user_data,omitempty"`
}

// digitalOceanErrorResponse is the shape every DigitalOcean error answers
// in: {"id": "not_found", "message": "..."}.
type digitalOceanErrorResponse struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// digitalOceanErrorMessage reads the one field of an error body this
// package shows a caller, the same fallback hetznerErrorMessage keeps for a
// body that does not parse as JSON at all.
func digitalOceanErrorMessage(body []byte) string {
	var e digitalOceanErrorResponse
	if err := json.Unmarshal(body, &e); err != nil || e.Message == "" {
		return "digitalocean: request failed"
	}
	return e.Message
}

// do sends one request. path is normally relative to c.baseURL, but a
// pagination cursor DigitalOcean hands back in links.pages.next is already
// the full URL for the next page, so it is used as-is rather than doubled
// up with the base.
func (c *digitalOceanClient) do(ctx context.Context, method, path string, body, out any) error {
	url := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		url = c.baseURL + path
	}
	status, respBody, err := doJSON(ctx, c.hc, method, url, c.token, body)
	if err != nil {
		return err
	}
	if status >= 300 {
		return &Error{Provider: "digitalocean", Status: status, Message: digitalOceanErrorMessage(respBody)}
	}
	if out == nil || len(respBody) == 0 {
		return nil
	}
	return json.Unmarshal(respBody, out)
}

// CreateServer sends POST /droplets.
func (c *digitalOceanClient) CreateServer(ctx context.Context, req CreateRequest) (Server, error) {
	body := digitalOceanCreateRequest{
		Name: req.Name, Region: req.Region, Size: req.Size, Image: req.Image, UserData: req.UserData,
	}
	var resp digitalOceanDropletResponse
	if err := c.do(ctx, http.MethodPost, "/droplets", body, &resp); err != nil {
		return Server{}, err
	}
	return digitalOceanServerOf(resp.Droplet), nil
}

// GetServer sends GET /droplets/{id}.
func (c *digitalOceanClient) GetServer(ctx context.Context, id string) (Server, error) {
	var resp digitalOceanDropletResponse
	if err := c.do(ctx, http.MethodGet, "/droplets/"+id, nil, &resp); err != nil {
		return Server{}, err
	}
	return digitalOceanServerOf(resp.Droplet), nil
}

// DeleteServer sends DELETE /droplets/{id}, which DigitalOcean answers with
// 204 and no body.
func (c *digitalOceanClient) DeleteServer(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/droplets/"+id, nil, nil)
}

// RebootServer sends POST /droplets/{id}/actions with {"type": "reboot"},
// DigitalOcean's soft reboot.
func (c *digitalOceanClient) RebootServer(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/droplets/"+id+"/actions", map[string]string{"type": "reboot"}, nil)
}

// digitalOceanLinks is the pagination block on every DigitalOcean list
// response: links.pages.next is the full URL of the next page, empty once
// there is none -- https://docs.digitalocean.com/reference/api/#section/Introduction/Links.
type digitalOceanLinks struct {
	Links struct {
		Pages struct {
			Next string `json:"next"`
		} `json:"pages"`
	} `json:"links"`
}

// digitalOceanRegionsResponse is GET /regions' body.
type digitalOceanRegionsResponse struct {
	Regions []struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"regions"`
	digitalOceanLinks
}

// digitalOceanSizesResponse is GET /sizes' body. Description is a category
// ("Basic", "General Purpose"), not a per-size name, so the slug itself --
// "s-1vcpu-1gb" -- is what a caller sees and what CreateRequest.Size takes
// back; vCPUs and memory are folded in so the choice means something without
// a second call.
type digitalOceanSizesResponse struct {
	Sizes []struct {
		Slug   string `json:"slug"`
		VCPUs  int    `json:"vcpus"`
		Memory int    `json:"memory"` // MB
	} `json:"sizes"`
	digitalOceanLinks
}

// digitalOceanImagesResponse is GET /images' body. Slug is what
// CreateRequest.Image takes back for a public distribution image; a private
// or snapshot image has none and is skipped, since this package has no way
// to hand its numeric id back through the same string field.
type digitalOceanImagesResponse struct {
	Images []struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"images"`
	digitalOceanLinks
}

// Options reads GET /regions, GET /sizes and GET /images?type=distribution,
// following links.pages.next on each until DigitalOcean stops returning one
// -- an account with more than one page of any of them would otherwise see
// only its first.
func (c *digitalOceanClient) Options(ctx context.Context) (regions, sizes, images []Option, err error) {
	for path := "/regions"; path != ""; {
		var r digitalOceanRegionsResponse
		if err = c.do(ctx, http.MethodGet, path, nil, &r); err != nil {
			return nil, nil, nil, err
		}
		for _, region := range r.Regions {
			regions = append(regions, Option{ID: region.Slug, Name: firstNonEmpty(region.Name, region.Slug)})
		}
		path = r.Links.Pages.Next
	}

	for path := "/sizes"; path != ""; {
		var sz digitalOceanSizesResponse
		if err = c.do(ctx, http.MethodGet, path, nil, &sz); err != nil {
			return nil, nil, nil, err
		}
		for _, size := range sz.Sizes {
			name := size.Slug
			if size.VCPUs > 0 || size.Memory > 0 {
				name += " (" + strconv.Itoa(size.VCPUs) + " vCPU, " + strconv.Itoa(size.Memory) + "MB)"
			}
			sizes = append(sizes, Option{ID: size.Slug, Name: name})
		}
		path = sz.Links.Pages.Next
	}

	for path := "/images?type=distribution"; path != ""; {
		var im digitalOceanImagesResponse
		if err = c.do(ctx, http.MethodGet, path, nil, &im); err != nil {
			return nil, nil, nil, err
		}
		for _, image := range im.Images {
			if image.Slug == "" {
				continue
			}
			images = append(images, Option{ID: image.Slug, Name: firstNonEmpty(image.Name, image.Slug)})
		}
		path = im.Links.Pages.Next
	}
	return regions, sizes, images, nil
}
