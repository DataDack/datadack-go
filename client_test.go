package datadack

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testKey = "sk_0123456789abcdef0123456789abcdef"

// fixed is a credential that hands out token-1, token-2 …
type fixed struct{ n *atomic.Int32 }

func (fixed) Kind() string    { return "fixed" }
func (fixed) ID() string      { return "fixed" }
func (fixed) Marshal() string { return "" }
func (f fixed) Exchange(context.Context, PostFunc) (Token, error) {
	return Token{Value: fmt.Sprintf("token-%d", f.n.Add(1)), Expires: time.Now().Add(time.Hour)}, nil
}

type fixture struct {
	*Client
	slept     []time.Duration
	exchanged *atomic.Int32
	lines     []string
}

func client(t *testing.T, url string) *fixture {
	t.Helper()
	f := &fixture{exchanged: &atomic.Int32{}}
	c, err := New(Config{Credential: fixed{f.exchanged}, Endpoint: url, AccountID: "acc", UserAgent: "test/1",
		Debug: func(l string) { f.lines = append(f.lines, l) }})
	if err != nil {
		t.Fatal(err)
	}
	c.sleep = func(_ context.Context, d time.Duration) error { f.slept = append(f.slept, d); return nil }
	f.Client = c
	return f
}

// answers replies with each status in turn, then 200, and records requests.
func answers(t *testing.T, header http.Header, statuses ...int) (*httptest.Server, *[]*http.Request) {
	t.Helper()
	var got []*http.Request
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r)
		status := 200
		if len(got) <= len(statuses) {
			status = statuses[len(got)-1]
		}
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"data":{},"meta":{"message":"m%d","code":"C","traceId":"tr"}}`, status)
	}))
	t.Cleanup(s.Close)
	return s, &got
}

var ctx = context.Background()

func TestReadsRetry(t *testing.T) {
	s, got := answers(t, http.Header{"Retry-After": {"7"}}, 429, 503)
	c := client(t, s.URL)
	if _, err := c.Do(ctx, Request{Method: "GET", Path: "/x"}); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 3 || len(c.slept) != 2 || c.slept[0] != 7*time.Second {
		t.Errorf("%d requests, slept %v", len(*got), c.slept)
	}
	if h := (*got)[0].Header; h.Get("Idempotency-Key") != "" || h.Get("User-Agent") != "test/1 datadack-go/"+Version {
		t.Errorf("%v", h)
	}
	s, got = answers(t, nil, 500, 500, 500, 500, 500)
	if _, err := client(t, s.URL).Do(ctx, Request{Method: "GET", Path: "/x"}); err == nil || len(*got) != maxAttempts {
		t.Errorf("%d requests, %v", len(*got), err)
	}
	s, got = answers(t, http.Header{"Retry-After": {"3600"}}, 429)
	if _, err := client(t, s.URL).Do(ctx, Request{Method: "GET", Path: "/x"}); err == nil || len(*got) != 1 {
		t.Errorf("%d requests, %v", len(*got), err)
	}
}

func TestWritesRetryOnlyWhenSafe(t *testing.T) {
	for _, status := range []int{429, 500, 502, 503, 504} {
		s, got := answers(t, nil, status)
		_, err := client(t, s.URL).Do(ctx, Request{Method: "POST", Path: "/x", Write: true})
		if len(*got) != 1 || err == nil || IsUnsure(err) != (status != 429) {
			t.Errorf("%d: sent %d times, %v", status, len(*got), err)
		}
	}
	s, got := answers(t, nil, 503, 429)
	if _, err := client(t, s.URL).Do(ctx, Request{Method: "POST", Path: "/x", Write: true, SafeToRetry: true}); err != nil {
		t.Fatal(err)
	}
	k := (*got)[0].Header.Get("Idempotency-Key")
	if len(*got) != 3 || k == "" || (*got)[2].Header.Get("Idempotency-Key") != k {
		t.Errorf("%d requests; the same key must be used each time", len(*got))
	}
	s, got = answers(t, nil, 500)
	if _, err := client(t, s.URL).Do(ctx, Request{Method: "POST", Path: "/x", Write: true, SafeToRetry: true}); err == nil || len(*got) != 1 {
		t.Errorf("a plain 500 on a write is not repeated: %d", len(*got))
	}
}

// Go's HTTP client repeats a request by itself when it carries a retry key and
// its connection drops. A write that is not safe to repeat must not carry one.
func TestUnsafeWriteIsSentOnceWhenTheConnectionDrops(t *testing.T) {
	var sent atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			sent.Add(1)
			panic(http.ErrAbortHandler)
		}
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer s.Close()
	c := client(t, s.URL)
	if _, err := c.Do(ctx, Request{Method: "GET", Path: "/x"}); err != nil { // leaves a connection to reuse
		t.Fatal(err)
	}
	if _, err := c.Do(ctx, Request{Method: "POST", Path: "/x", Write: true}); !IsUnsure(err) || sent.Load() != 1 {
		t.Errorf("sent %d times, %v", sent.Load(), err)
	}
}

// A retry can arrive while the first attempt is still running. That conflict,
// and no other, is waited out with the same key.
func TestInFlightConflictIsWaitedOut(t *testing.T) {
	for code, want := range map[string]int{"IdempotencyKeyInFlight": 3, "IdempotencyOutcomeUnknown": 1, "IdempotencyKeyReuse": 1} {
		var keys []string
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			if len(keys) < 3 {
				w.WriteHeader(409)
			}
			_, _ = fmt.Fprintf(w, `{"data":{},"meta":{"code":%q}}`, code)
		}))
		_, err := client(t, s.URL).Do(ctx, Request{Method: "POST", Path: "/x", Write: true, SafeToRetry: true})
		s.Close()
		if len(keys) != want || (err == nil) != (want == 3) || keys[0] == "" || keys[len(keys)-1] != keys[0] {
			t.Errorf("%s: %v, %v", code, keys, err)
		}
	}
}

func TestRefusedTokenIsRenewedOnce(t *testing.T) {
	s, got := answers(t, nil, 401)
	c := client(t, s.URL)
	if _, err := c.Do(ctx, Request{Method: "POST", Path: "/x", Write: true}); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 2 || (*got)[1].Header.Get("Authorization") != "Bearer token-2" {
		t.Errorf("%d requests", len(*got))
	}
	s, got = answers(t, nil, 401, 401, 401)
	if _, err := client(t, s.URL).Do(ctx, Request{Method: "GET", Path: "/x"}); err == nil || len(*got) != 2 {
		t.Errorf("%d requests, %v", len(*got), err)
	}
}

// Terraform sends ten requests at a time. When a token ends, all ten fail
// together and must share one new sign-in.
func TestManyRefusalsShareOneSignIn(t *testing.T) {
	const many = 10
	var first sync.WaitGroup
	first.Add(many)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer token-1" {
			first.Done()
			first.Wait()
			w.WriteHeader(401)
		}
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer s.Close()
	n := &atomic.Int32{}
	c, err := New(Config{Credential: fixed{n}, Endpoint: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range many {
		wg.Go(func() {
			if _, err := c.Do(ctx, Request{Method: "GET", Path: "/x"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n.Load() != 2 {
		t.Errorf("signed in %d times, want 2", n.Load())
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	leaked := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked++ }))
	defer other.Close()
	for _, status := range []int{301, 302, 307, 308} {
		s, _ := answers(t, http.Header{"Location": {other.URL}}, status, status)
		c := client(t, s.URL)
		if _, err := c.Do(ctx, Request{Method: "GET", Path: "/x"}); err == nil {
			t.Errorf("%d: no error", status)
		}
		if _, err := c.post(ctx, "/api/v1/auth/keys/token", map[string]any{"secret_access_key": "sk"}); err == nil {
			t.Errorf("%d: the key exchange followed a redirect", status)
		}
	}
	if leaked != 0 {
		t.Errorf("%d requests reached the other host", leaked)
	}
}

func TestDebugAndErrorsHoldNoSecrets(t *testing.T) {
	s, _ := answers(t, nil, 400)
	c := client(t, s.URL)
	_, err := c.Do(ctx, Request{Method: "POST", Path: "/x?q=private", Body: []byte(`{"password":"hunter22"}`), Write: true})
	all := strings.Join(c.lines, "\n") + err.Error()
	for _, bad := range []string{"token-1", "hunter22", "private"} {
		if strings.Contains(all, bad) {
			t.Errorf("%q in %s", bad, all)
		}
	}
	if len(c.lines) != 1 || !strings.Contains(err.Error(), "request tr") {
		t.Errorf("%v %v", c.lines, err)
	}
	s.Close()
	_, err = c.Do(ctx, Request{Method: "POST", Path: "/x?q=private", Write: true})
	if !IsUnsure(err) || strings.Contains(err.Error(), "private") {
		t.Errorf("%v", err)
	}
}

// Some routes answer 404 when they could not read the resource. That is not a
// deletion.
func TestNotFoundNeedsTheMessageToo(t *testing.T) {
	for msg, want := range map[string]bool{"vpc network not found": true, "Security group not found": true,
		"the service could not complete this request (ref 1234)": false, "": false} {
		if got := IsNotFound(fmt.Errorf("read: %w", &Error{Status: 404, Code: "NotFound", Message: msg})); got != want {
			t.Errorf("%q: %v", msg, got)
		}
	}
	if IsNotFound(&Error{Status: 400, Message: "parent vpc not found"}) || IsNotFound(nil) {
		t.Error("only a 404 counts")
	}
}

func TestCheckEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"https://console.datadack.cloud/": "https://console.datadack.cloud",
		"HTTPS://Example.com:8443":        "https://example.com:8443",
		"http://localhost:3000":           "http://localhost:3000",
		"http://[::1]:3000":               "http://[::1]:3000",
		"http://example.com":              "",
		"http://localhost.evil.com":       "",
		"http://10.0.0.1":                 "",
		"https://user:pw@example.com":     "",
		"https://example.com/path":        "",
		"ftp://example.com":               "",
		"example.com":                     "",
	} {
		got, err := CheckEndpoint(in)
		if got != want || (want == "") != (err != nil) {
			t.Errorf("%s: %q %v, want %q", in, got, err, want)
		}
	}
}

func TestKeysNeverPrint(t *testing.T) {
	k, err := NewAccessKey(testKey + "\n")
	if err != nil {
		t.Fatal(err)
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	seed := base64.StdEncoding.EncodeToString(priv.Seed())
	s, err := NewSigningKey([]byte(seed))
	if err != nil {
		t.Fatal(err)
	}
	out := fmt.Sprintf("%v %+v %#v %s %v %+v %#v %s", k, k, k, k, s, s, s, s)
	if strings.Contains(out, testKey) || strings.Contains(out, seed) {
		t.Errorf("a key was printed: %s", out)
	}
	bad := "pk_verysecretvalue-that-is-wrong"
	if _, err := NewAccessKey(bad); err == nil || strings.Contains(err.Error(), bad) {
		t.Errorf("bad key: %v", err)
	}
}

func TestSigningKeyFormatsAndSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(priv)
	k, err := NewSigningKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseCredential(k.Kind(), k.Marshal())
	if err != nil || again.ID() != k.ID() {
		t.Fatalf("round trip: %v", err)
	}
	post := func(_ context.Context, path string, body any) (json.RawMessage, error) {
		m := body.(map[string]any)
		sig, _ := base64.StdEncoding.DecodeString(m["signature"].(string))
		msg := m["fingerprint"].(string) + ":" + strconv.FormatInt(m["timestamp"].(int64), 10)
		if path != "/api/v1/auth/keys/sts" || !ed25519.Verify(pub, []byte(msg), sig) {
			return nil, errors.New("bad signature")
		}
		return json.RawMessage(`{"access_token":"t","token_type":"Bearer","expires_in":900}`), nil
	}
	tok, err := k.Exchange(ctx, post)
	if err != nil || tok.Value != "t" || time.Until(tok.Expires) < 14*time.Minute {
		t.Errorf("%+v %v", tok, err)
	}
	if _, err := NewSigningKey([]byte("nonsense")); err == nil {
		t.Error("accepted nonsense")
	}
}

func TestBoundAccount(t *testing.T) {
	body := base64.RawURLEncoding.EncodeToString([]byte(`{"account_id":"acc-1"}`))
	if got := (Token{Value: "h." + body + ".s"}).BoundAccount(); got != "acc-1" {
		t.Errorf("got %q", got)
	}
	if got := (Token{Value: "opaque"}).BoundAccount(); got != "" {
		t.Errorf("got %q", got)
	}
}
