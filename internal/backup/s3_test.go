package backup

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// The credentials every published Signature Version 4 example uses. They are
// AWS's own documentation values and authorise nothing anywhere.
const (
	exampleKeyID  = "AKIAIOSFODNN7EXAMPLE"
	exampleSecret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

// TestSignMatchesTheKnownVector is what pins this signer: AWS's own
// "GET Object" example from the Signature Version 4 documentation, whose
// expected Authorization header is published to the byte. A signature is
// either exactly right or useless, and nothing but a fixed vector can say
// which this implementation is.
func TestSignMatchesTheKnownVector(t *testing.T) {
	t.Parallel()
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)

	req, err := http.NewRequest(http.MethodGet, "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Range", "bytes=0-9")
	sign(req, emptyPayload, exampleKeyID, exampleSecret, "us-east-1", at)

	const want = "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request," +
		"SignedHeaders=host;range;x-amz-content-sha256;x-amz-date," +
		"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := req.Header.Get("Authorization"); got != want {
		t.Errorf("Authorization\n got %s\nwant %s", got, want)
	}
	if got := req.Header.Get("X-Amz-Date"); got != "20130524T000000Z" {
		t.Errorf("X-Amz-Date = %q", got)
	}
	if got := req.Header.Get("X-Amz-Content-Sha256"); got != emptyPayload {
		t.Errorf("X-Amz-Content-Sha256 = %q", got)
	}
}

// TestSignMatchesThePutVector is the same documentation's "PUT Object"
// example. It signs a payload and a key with a character net/url would leave
// alone, so it pins escapePath as well as the signature.
func TestSignMatchesThePutVector(t *testing.T) {
	t.Parallel()
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	const body = "Welcome to Amazon S3."
	const payload = "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072"

	req, err := http.NewRequest(http.MethodPut, "https://examplebucket.s3.amazonaws.com/", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	// The path is set after the parse for the same reason the client sets it:
	// "$" has to reach the signature as %24, and net/url leaves it alone.
	req.URL.Path = "/test$file.text"
	req.URL.RawPath = "/" + escapePath("test$file.text")
	req.Header.Set("Date", "Fri, 24 May 2013 00:00:00 GMT")
	req.Header.Set("X-Amz-Storage-Class", "REDUCED_REDUNDANCY")
	sign(req, payload, exampleKeyID, exampleSecret, "us-east-1", at)

	const want = "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request," +
		"SignedHeaders=date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class," +
		"Signature=98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"
	if got := req.Header.Get("Authorization"); got != want {
		t.Errorf("Authorization\n got %s\nwant %s", got, want)
	}
}

func TestEscapePath(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain", in: "machinator/0a1b/2c3d/x.dump.gz", want: "machinator/0a1b/2c3d/x.dump.gz"},
		{name: "unreserved stay", in: "a-b_c.d~e", want: "a-b_c.d~e"},
		{name: "dollar", in: "test$file.text", want: "test%24file.text"},
		{name: "space and plus", in: "a b+c", want: "a%20b%2Bc"},
		{name: "percent", in: "100%", want: "100%25"},
		{name: "utf8", in: "é", want: "%C3%A9"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := escapePath(tc.in); got != tc.want {
				t.Errorf("escapePath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestObjectURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		storage model.BackupStorage
		key     string
		want    string
		wantErr bool
	}{
		{
			name:    "path style",
			storage: model.BackupStorage{Endpoint: "http://127.0.0.1:9000", Bucket: "dumps", PathStyle: true},
			key:     "machinator/0a1b/2c3d/x.dump.gz",
			want:    "http://127.0.0.1:9000/dumps/machinator/0a1b/2c3d/x.dump.gz",
		},
		{
			name:    "virtual host",
			storage: model.BackupStorage{Endpoint: "https://s3.example.com", Bucket: "dumps"},
			key:     "x.dump.gz",
			want:    "https://dumps.s3.example.com/x.dump.gz",
		},
		{
			name:    "trailing slash on the endpoint",
			storage: model.BackupStorage{Endpoint: "http://127.0.0.1:9000/", Bucket: "dumps", PathStyle: true},
			key:     "x",
			want:    "http://127.0.0.1:9000/dumps/x",
		},
		{
			name:    "no endpoint",
			storage: model.BackupStorage{Bucket: "dumps"},
			key:     "x",
			wantErr: true,
		},
		{
			name:    "no bucket",
			storage: model.BackupStorage{Endpoint: "http://127.0.0.1:9000"},
			key:     "x",
			wantErr: true,
		},
		{
			name:    "not http",
			storage: model.BackupStorage{Endpoint: "ftp://example.com", Bucket: "dumps"},
			key:     "x",
			wantErr: true,
		},
		{
			name:    "key climbing out",
			storage: model.BackupStorage{Endpoint: "http://127.0.0.1:9000", Bucket: "dumps", PathStyle: true},
			key:     "../elsewhere",
			wantErr: true,
		},
		{
			name:    "absolute key",
			storage: model.BackupStorage{Endpoint: "http://127.0.0.1:9000", Bucket: "dumps", PathStyle: true},
			key:     "/elsewhere",
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, err := objectURL(tc.storage, tc.key)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("objectURL(%q) = %s, want an error", tc.key, u)
				}
				return
			}
			if err != nil {
				t.Fatalf("objectURL: %v", err)
			}
			if got := u.String(); got != tc.want {
				t.Errorf("objectURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClientRoundTrip(t *testing.T) {
	t.Parallel()
	objects := map[string][]byte{}
	var methods []string
	var authorizations []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		authorizations = append(authorizations, r.Header.Get("Authorization"))
		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			objects[r.URL.Path] = body
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			body, ok := objects[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("<Error><Code>NoSuchKey</Code></Error>"))
				return
			}
			_, _ = w.Write(body)
		case http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(server.Close)

	storage := model.BackupStorage{
		Endpoint:        server.URL,
		Region:          "eu-central-1",
		Bucket:          "dumps",
		AccessKeyID:     exampleKeyID,
		SecretAccessKey: exampleSecret,
		PathStyle:       true,
	}
	client := NewClient(server.Client(), nil)
	ctx := context.Background()
	const key = "machinator/0a1b2c3d/4e5f6a7b/20250101T000000Z.dump.gz"
	const body = "a dump"

	if err := client.Put(ctx, storage, key, strings.NewReader(body), int64(len(body)), sumsOf(body)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if got := string(objects["/dumps/"+key]); got != body {
		t.Errorf("stored object = %q, want %q", got, body)
	}
	rc, err := client.Get(ctx, storage, key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != body {
		t.Errorf("fetched object = %q, want %q", got, body)
	}
	if err := client.Delete(ctx, storage, key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := objects["/dumps/"+key]; ok {
		t.Error("the object is still there after Delete")
	}
	for i, a := range authorizations {
		if !strings.HasPrefix(a, "AWS4-HMAC-SHA256 Credential="+exampleKeyID+"/") {
			t.Errorf("request %d (%s) was not signed: %q", i, methods[i], a)
		}
	}
}

// sumsOf is the digests of body as a caller takes them while it spools.
func sumsOf(body string) Sums {
	h := NewHasher()
	_, _ = h.Write([]byte(body))
	return h.Sums()
}

// contentMD5 is the Content-MD5 of body, computed here and not by the code under test.
func contentMD5(body []byte) string {
	sum := md5.Sum(body)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// TestPutSendsTheContentMD5 reads the request a store receives: a bucket with object lock refuses a PUT without
// Content-MD5, and the value is checked against digests of the received bytes, not against the Hasher's.
func TestPutSendsTheContentMD5(t *testing.T) {
	t.Parallel()
	var header http.Header
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		header = r.Header.Clone()
		received, _ = io.ReadAll(r.Body)
	}))
	t.Cleanup(server.Close)

	storage := model.BackupStorage{Endpoint: server.URL, Bucket: "dumps", PathStyle: true}
	const body = "a dump"
	err := NewClient(server.Client(), nil).Put(context.Background(), storage, "x", strings.NewReader(body),
		int64(len(body)), sumsOf(body))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if got, want := header.Get("Content-Md5"), contentMD5(received); got != want {
		t.Errorf("Content-MD5 = %q, want %q", got, want)
	}
	if got, want := header.Get("X-Amz-Content-Sha256"), hashHex(received); got != want {
		t.Errorf("x-amz-content-sha256 = %q, want %q", got, want)
	}
	if auth := header.Get("Authorization"); !strings.Contains(auth, "SignedHeaders=content-md5;host;") {
		t.Errorf("content-md5 is not signed: %q", auth)
	}
}

func TestClientReportsWhatTheServerSaid(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<Error><Code>SignatureDoesNotMatch</Code></Error>"))
	}))
	t.Cleanup(server.Close)

	storage := model.BackupStorage{Endpoint: server.URL, Bucket: "dumps", PathStyle: true}
	_, err := NewClient(server.Client(), nil).Get(context.Background(), storage, "x")
	if err == nil {
		t.Fatal("Get answered no error for a 403")
	}
	if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Errorf("error does not carry the status and the body: %v", err)
	}
}

// listStore is an object store that answers ListObjectsV2 and checks the signature the way a real one does: it
// rebuilds the canonical query from the parameters it parsed, sorted and escaped by its own copy of the rule, signs
// that and refuses a request whose Authorization differs, whatever order or escaping the client used.
type listStore struct {
	t        *testing.T
	keys     []Object
	pageSize int
	at       time.Time
	region   string

	mu       sync.Mutex
	requests []string // the raw query of each request, as it was sent
	auths    []string
}

// tokenFor and indexOf make the continuation tokens hold "/", "+" and "=", which a query has to escape.
func tokenFor(i int) string { return "t/+=" + strconv.Itoa(i) + "/+=" }

func indexOf(token string) int {
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(token, "t/+="), "/+="))
	if err != nil {
		return -1
	}
	return n
}

func (s *listStore) canonicalQuery(r *http.Request) string {
	q := r.URL.Query()
	names := make([]string, 0, len(q))
	for name := range q {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		var b strings.Builder
		for _, c := range []byte(q.Get(name)) {
			if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~", c) >= 0 {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, "%%%02X", c)
			}
		}
		parts = append(parts, name+"="+b.String())
	}
	return strings.Join(parts, "&")
}

func (s *listStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.URL.RawQuery)
	s.auths = append(s.auths, r.Header.Get("Authorization"))

	expect, err := http.NewRequest(r.Method, "http://"+r.Host+r.URL.EscapedPath()+"?"+s.canonicalQuery(r), nil)
	if err != nil {
		s.t.Errorf("rebuild the request: %v", err)
	}
	sign(expect, emptyPayload, exampleKeyID, exampleSecret, s.region, s.at)
	if got := r.Header.Get("Authorization"); got != expect.Header.Get("Authorization") {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<Error><Code>SignatureDoesNotMatch</Code><Message>query " + r.URL.RawQuery + "</Message></Error>"))
		return
	}

	prefix := r.URL.Query().Get("prefix")
	var match []Object
	for _, o := range s.keys {
		if strings.HasPrefix(o.Key, prefix) {
			match = append(match, o)
		}
	}
	start := 0
	if token := r.URL.Query().Get("continuation-token"); token != "" {
		if start = indexOf(token); start < 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	end := len(match)
	truncated := false
	if s.pageSize > 0 && start+s.pageSize < end {
		end, truncated = start+s.pageSize, true
	}
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\"?><ListBucketResult>")
	fmt.Fprintf(&b, "<IsTruncated>%t</IsTruncated>", truncated)
	if truncated {
		b.WriteString("<NextContinuationToken>" + tokenFor(end) + "</NextContinuationToken>")
	}
	for _, o := range match[start:end] {
		fmt.Fprintf(&b, "<Contents><Key>%s</Key><Size>%d</Size></Contents>", o.Key, o.Size)
	}
	b.WriteString("</ListBucketResult>")
	_, _ = w.Write([]byte(b.String()))
}

// listClient reaches the store whatever host the target names, so the Host header, which is signed, is fixed.
func listClient(server *httptest.Server, at time.Time) *Client {
	h := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}}
	return NewClient(h, func() time.Time { return at })
}

func TestList(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 3, 30, 7, 0, time.UTC)
	target := model.BackupStorage{
		Endpoint: "http://s3.test:9000", Region: "us-east-1", Bucket: "dumps", PathStyle: true,
		AccessKeyID: exampleKeyID, SecretAccessKey: exampleSecret,
	}
	hub := []Object{
		{"machinator-hub/a.enc", 1}, {"machinator-hub/b.enc", 2}, {"machinator-hub/c.enc", 3},
		{"machinator-hub/d.enc", 4}, {"machinator-hub/e.enc", 5}, {"other/x", 9},
	}
	tests := []struct {
		name      string
		keys      []Object
		pageSize  int
		prefix    string
		virtual   bool
		want      []Object
		wantQuery []string
	}{
		{
			name: "one page", keys: hub, prefix: "machinator-hub/", want: hub[:5],
			wantQuery: []string{"list-type=2&prefix=machinator-hub%2F"},
		},
		{
			name: "three pages joined by their tokens", keys: hub, pageSize: 2, prefix: "machinator-hub/", want: hub[:5],
			wantQuery: []string{
				"list-type=2&prefix=machinator-hub%2F",
				"continuation-token=t%2F%2B%3D2%2F%2B%3D&list-type=2&prefix=machinator-hub%2F",
				"continuation-token=t%2F%2B%3D4%2F%2B%3D&list-type=2&prefix=machinator-hub%2F",
			},
		},
		{
			name: "no object is an empty slice", keys: hub, prefix: "nothing/", want: []Object{},
			wantQuery: []string{"list-type=2&prefix=nothing%2F"},
		},
		{
			name: "a space and a dollar", keys: []Object{{"a b$/x", 7}}, prefix: "a b$/", want: []Object{{"a b$/x", 7}},
			wantQuery: []string{"list-type=2&prefix=a%20b%24%2F"},
		},
		{
			name: "virtual host", keys: hub, prefix: "machinator-hub/", virtual: true, want: hub[:5],
			wantQuery: []string{"list-type=2&prefix=machinator-hub%2F"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &listStore{t: t, keys: tc.keys, pageSize: tc.pageSize, at: at, region: "us-east-1"}
			server := httptest.NewServer(store)
			t.Cleanup(server.Close)
			tg := target
			tg.PathStyle = !tc.virtual
			got, err := listClient(server, at).List(context.Background(), tg, tc.prefix)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if got == nil || fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Errorf("List = %v, want %v", got, tc.want)
			}
			if fmt.Sprint(store.requests) != fmt.Sprint(tc.wantQuery) {
				t.Errorf("queries sent\n got %q\nwant %q", store.requests, tc.wantQuery)
			}
		})
	}
}

func TestListSignsTheKnownRequest(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 3, 30, 7, 0, time.UTC)
	store := &listStore{t: t, keys: nil, at: at, region: "us-east-1"}
	server := httptest.NewServer(store)
	t.Cleanup(server.Close)
	target := model.BackupStorage{
		Endpoint: "http://s3.test:9000", Bucket: "dumps", PathStyle: true,
		AccessKeyID: exampleKeyID, SecretAccessKey: exampleSecret,
	}
	if _, err := listClient(server, at).List(context.Background(), target, "machinator-hub/"); err != nil {
		t.Fatal(err)
	}
	// Worked out by an independent implementation of Signature Version 4, not by sign.
	const want = "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20261214/us-east-1/s3/aws4_request," +
		"SignedHeaders=host;x-amz-content-sha256;x-amz-date," +
		"Signature=16ef450720e55ac694e7f92983c247ea093097da94cfc67f8ec4b1882b649900"
	if len(store.auths) != 1 || store.auths[0] != want {
		t.Errorf("Authorization\n got %v\nwant %s", store.auths, want)
	}
}

func TestListErrors(t *testing.T) {
	t.Parallel()
	target := model.BackupStorage{Bucket: "dumps", PathStyle: true}
	t.Run("an empty prefix is refused", func(t *testing.T) {
		t.Parallel()
		target := target
		target.Endpoint = "http://127.0.0.1:1"
		if _, err := NewClient(nil, nil).List(context.Background(), target, ""); err == nil {
			t.Fatal("List accepted an empty prefix")
		}
	})
	t.Run("a 403 carries the server's text", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<Error><Code>AccessDenied</Code></Error>"))
		}))
		t.Cleanup(server.Close)
		target := target
		target.Endpoint = server.URL
		_, err := NewClient(server.Client(), nil).List(context.Background(), target, "p/")
		if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "AccessDenied") {
			t.Errorf("error = %v, want the status and the body", err)
		}
	})
	t.Run("a truncated page with no token is an error", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<ListBucketResult><IsTruncated>true</IsTruncated></ListBucketResult>"))
		}))
		t.Cleanup(server.Close)
		target := target
		target.Endpoint = server.URL
		if _, err := NewClient(server.Client(), nil).List(context.Background(), target, "p/"); err == nil {
			t.Fatal("List accepted a truncated page that names no token")
		}
	})
}

func TestEscapeQuery(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"machinator-hub/": "machinator-hub%2F", "a b$": "a%20b%24", "t/+=": "t%2F%2B%3D", "a-b_c.d~e": "a-b_c.d~e",
	} {
		if got := escapeQuery(in); got != want {
			t.Errorf("escapeQuery(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := url.ParseQuery(listQuery("a/b", "t/+=")); err != nil {
		t.Errorf("listQuery does not parse: %v", err)
	}
}
