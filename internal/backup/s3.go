package backup

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// The object store, spoken to over net/http with a Signature Version 4 of
// this package's own. There is no SDK here on purpose: three verbs against
// one bucket -- put an object, get it back, delete it -- is a smaller thing
// than the dependency that would do it, and the signature is a page of
// HMAC-SHA256 that a known test vector pins exactly.

// emptyPayload is the SHA-256 of no bytes at all, which is what a GET or a
// DELETE signs over.
const emptyPayload = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// defaultRegion is what an endpoint that named no region is signed for.
// Every S3-compatible server accepts it, and most self-hosted ones ignore the
// region entirely -- but the signature is computed over one, so there has to
// be a value and it has to be the same one on both sides.
const defaultRegion = "us-east-1"

// service is the third component of a signing scope: this signer speaks to
// object stores and nothing else.
const service = "s3"

// Client puts, gets and deletes objects in an S3-compatible bucket.
type Client struct {
	http *http.Client
	now  func() time.Time
}

// NewClient returns a Client that signs with the clock now -- time.Now when
// it is nil -- and sends over h, or a client with a generous timeout when
// that is nil: a dump is minutes of upload, not a page load.
func NewClient(h *http.Client, now func() time.Time) *Client {
	if h == nil {
		h = &http.Client{Timeout: 30 * time.Minute}
	}
	if now == nil {
		now = time.Now
	}
	return &Client{http: h, now: now}
}

// Put writes one object. body is read exactly once, sums are the digests of
// what it will produce, and size is how many bytes that is -- all computed
// while the dump was spooled, so nothing here has to hold the object in
// memory to sign it.
func (c *Client) Put(ctx context.Context, t model.BackupStorage, key string, body io.Reader, size int64,
	sums Sums) error {
	req, err := c.request(ctx, t, http.MethodPut, key, body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-MD5", sums.MD5)
	resp, err := c.send(req, t, sums.SHA256)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Get reads one object. The caller closes what comes back.
func (c *Client) Get(ctx context.Context, t model.BackupStorage, key string) (io.ReadCloser, error) {
	req, err := c.request(ctx, t, http.MethodGet, key, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.send(req, t, emptyPayload)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Delete removes one object. An object that is not there is not an error:
// S3 answers 204 either way, and a prune that has already run once should
// not fail the second time.
func (c *Client) Delete(ctx context.Context, t model.BackupStorage, key string) error {
	req, err := c.request(ctx, t, http.MethodDelete, key, nil)
	if err != nil {
		return err
	}
	resp, err := c.send(req, t, emptyPayload)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Object is one entry of a listing: a key and its size in bytes.
type Object struct {
	Key  string
	Size int64
}

// List returns every object whose key begins with prefix, following the
// continuation tokens until the listing is complete. It answers a non-nil
// empty slice for no object, and refuses an empty prefix so that a caller's
// mistake cannot list, and then prune, a whole bucket.
func (c *Client) List(ctx context.Context, t model.BackupStorage, prefix string) ([]Object, error) {
	if prefix == "" {
		return nil, fmt.Errorf("backup: a listing needs a prefix")
	}
	objects := []Object{}
	token := ""
	for {
		page, next, err := c.listPage(ctx, t, prefix, token)
		if err != nil {
			return nil, err
		}
		objects = append(objects, page...)
		if next == "" {
			return objects, nil
		}
		token = next
	}
}

// listResult is the part of ListObjectsV2's answer this client reads.
type listResult struct {
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
	Contents              []struct {
		Key  string `xml:"Key"`
		Size int64  `xml:"Size"`
	} `xml:"Contents"`
}

// listPage fetches one page and returns the token of the next, or "" after the last.
func (c *Client) listPage(ctx context.Context, t model.BackupStorage, prefix, token string) ([]Object, string, error) {
	u, err := bucketURL(t)
	if err != nil {
		return nil, "", err
	}
	u.RawQuery = listQuery(prefix, token)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("backup: build request: %w", err)
	}
	req.URL = u
	resp, err := c.send(req, t, emptyPayload)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	var res listResult
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&res); err != nil {
		return nil, "", fmt.Errorf("backup: decode listing of %s: %w", req.URL.Redacted(), err)
	}
	page := make([]Object, 0, len(res.Contents))
	for _, o := range res.Contents {
		page = append(page, Object{Key: o.Key, Size: o.Size})
	}
	if !res.IsTruncated {
		return page, "", nil
	}
	if res.NextContinuationToken == "" {
		return nil, "", fmt.Errorf("backup: listing of %s is truncated and names no continuation token", req.URL.Redacted())
	}
	return page, res.NextContinuationToken, nil
}

// listQuery is the query string of a ListObjectsV2 request, already canonical: sign takes RawQuery as it stands,
// so the names are sorted and every value is escaped the way S3 signs one.
func listQuery(prefix, token string) string {
	q := "list-type=2&prefix=" + escapeQuery(prefix)
	if token != "" {
		q = "continuation-token=" + escapeQuery(token) + "&" + q
	}
	return q
}

// bucketURL is where the bucket itself lives, which a listing is a request to.
func bucketURL(t model.BackupStorage) (*url.URL, error) {
	u, err := objectURL(t, "x")
	if err != nil {
		return nil, err
	}
	if t.PathStyle {
		u.Path = "/" + t.Bucket
		u.RawPath = "/" + escapePath(t.Bucket)
	} else {
		u.Path, u.RawPath = "/", ""
	}
	return u, nil
}

// send signs a request, makes it, and turns a non-2xx answer into an error
// carrying what the server said -- S3's own XML, which names the condition
// far better than the status alone.
func (c *Client) send(req *http.Request, t model.BackupStorage, payloadHash string) (*http.Response, error) {
	sign(req, payloadHash, t.AccessKeyID, t.SecretAccessKey, regionOf(t), c.now())
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("backup: %s %s: %w", req.Method, req.URL.Redacted(), err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		return nil, fmt.Errorf("backup: %s %s: status %d: %s",
			req.Method, req.URL.Redacted(), resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp, nil
}

// request builds the unsigned request for one object.
func (c *Client) request(ctx context.Context, t model.BackupStorage, method, key string, body io.Reader) (*http.Request, error) {
	u, err := objectURL(t, key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, fmt.Errorf("backup: build request: %w", err)
	}
	// NewRequest parses the string back, which loses the RawPath that carries
	// the escaping S3 signs over. The URL built above is the authority.
	req.URL = u
	return req, nil
}

// objectURL is where one key lives: under the bucket as a path when the
// target is path-style, and under the bucket as a subdomain otherwise.
//
// Path and RawPath are both set, because the two differ: RawPath carries
// S3's own escaping, which is not Go's -- "$" is left alone by net/url and
// has to be "%24" in the string a signature is computed over.
func objectURL(t model.BackupStorage, key string) (*url.URL, error) {
	if t.Endpoint == "" {
		return nil, fmt.Errorf("backup: the storage target names no endpoint")
	}
	if t.Bucket == "" {
		return nil, fmt.Errorf("backup: the storage target names no bucket")
	}
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "..") {
		return nil, fmt.Errorf("backup: %q is not an object key", key)
	}
	base, err := url.Parse(strings.TrimRight(t.Endpoint, "/"))
	if err != nil {
		return nil, fmt.Errorf("backup: storage endpoint %q: %w", t.Endpoint, err)
	}
	if base.Scheme != "http" && base.Scheme != "https" {
		return nil, fmt.Errorf("backup: storage endpoint %q is not http or https", t.Endpoint)
	}
	u := &url.URL{Scheme: base.Scheme, Host: base.Host}
	if t.PathStyle {
		u.Path = "/" + t.Bucket + "/" + key
		u.RawPath = "/" + escapePath(t.Bucket) + "/" + escapePath(key)
	} else {
		u.Host = t.Bucket + "." + base.Host
		u.Path = "/" + key
		u.RawPath = "/" + escapePath(key)
	}
	return u, nil
}

// regionOf is the region a target is signed for.
func regionOf(t model.BackupStorage) string {
	if t.Region == "" {
		return defaultRegion
	}
	return t.Region
}

// sign adds the x-amz-date, x-amz-content-sha256 and Authorization headers
// that make a request a signed one.
//
// Every header already on the request is signed, plus Host, which is a field
// rather than a header in Go. That is the whole rule: the transport adds
// User-Agent and Accept-Encoding after this runs, and neither is named in
// SignedHeaders, so neither can invalidate what was signed.
func sign(req *http.Request, payloadHash, accessKeyID, secretAccessKey, region string, now time.Time) {
	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	canonicalHeaders, signedHeaders := canonicalize(req)
	canonicalRequest := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		req.URL.RawQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := strings.Join([]string{dateStamp, region, service, "aws4_request"}, "/")
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hashHex([]byte(canonicalRequest)),
	}, "\n")

	key := signingKey(secretAccessKey, dateStamp, region)
	signature := hex.EncodeToString(hmacSHA256(key, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s,SignedHeaders=%s,Signature=%s",
		accessKeyID, scope, signedHeaders, signature))
}

// canonicalize renders the headers a signature covers: each one lower-cased,
// its value trimmed, sorted by name, and the names again as the signed list.
func canonicalize(req *http.Request) (canonicalHeaders, signedHeaders string) {
	values := map[string]string{"host": req.URL.Host}
	for name, vs := range req.Header {
		values[strings.ToLower(name)] = strings.TrimSpace(strings.Join(vs, ","))
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		b.WriteString(name)
		b.WriteByte(':')
		b.WriteString(values[name])
		b.WriteByte('\n')
	}
	return b.String(), strings.Join(names, ";")
}

// signingKey derives the key one day's requests to one region are signed
// with: four nested HMACs, which is what makes a leaked signature useless
// tomorrow and elsewhere.
func signingKey(secretAccessKey, dateStamp, region string) []byte {
	k := hmacSHA256([]byte("AWS4"+secretAccessKey), dateStamp)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	return hmacSHA256(k, "aws4_request")
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// escapePath encodes a path the way S3 signs one: every byte outside the
// unreserved set percent-encoded with upper-case hex, and "/" left as the
// separator it is. net/url will not do this -- it leaves the sub-delimiters
// alone, and a key with "$" or "+" in it would then be signed one way and
// requested another.
func escapePath(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~', c == '/':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// escapeQuery encodes a query value the way S3 signs one: every byte outside the unreserved set percent-encoded
// with upper-case hex, "/" included, which escapePath leaves alone because it is right for a path and a 403 here.
func escapeQuery(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
