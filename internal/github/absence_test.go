package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"github.com/actions/scaleset"
	"github.com/hashicorp/go-retryablehttp"
	"github.com/plover-digital/chickadee-roost/internal/dispatch"
	"io"
	"net/http"
	"strings"
	"testing"
)

type observationTransport func(*http.Request) (*http.Response, error)

func (f observationTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestObservationSDK(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	options := scaleset.ClientWithGitHubAppConfig{GitHubConfigURL: "https://github.com/example", GitHubAppAuth: scaleset.GitHubAppAuth{ClientID: "test", InstallationID: 7, PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))}}
	q := dispatch.Queue{ScaleSet: "test", RunnerGroupID: 4}
	const set = `{"id":3,"name":"test","runnerGroupId":4}`
	const empty = `{"count":0,"value":[]}`
	for _, tc := range []struct {
		name, set, list string
		status          int
		ok              bool
	}{
		{"absent", set, empty, 200, true},
		{"present", set, `{"count":1,"value":[{"id":1}]}`, 200, false},
		{"partial", set, `{"count":1,"value":[]}`, 200, false},
		{"ambiguous", set, `{"count":0,"value":[{}]}`, 200, false},
		{"duplicate", set, `{"count":1,"count":0,"value":[]}`, 200, false},
		{"missing", set, `{"value":[]}`, 200, false},
		{"null", set, `null`, 200, false},
		{"error", set, empty, 403, false},
		{"set drift", `{"id":8,"name":"test","runnerGroupId":4}`, empty, 200, false},
		{"group drift", `{"id":3,"name":"test","runnerGroupId":5}`, empty, 200, false},
		{"duplicate set", `{"ID":8,"id":3,"name":"test","runnerGroupId":4}`, empty, 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := retryablehttp.NewClient()
			c.HTTPClient.Transport.(*http.Transport).RegisterProtocol("https", observationTransport(func(r *http.Request) (*http.Response, error) {
				status := 200
				var body string
				switch r.Method + " " + r.URL.Path {
				case "POST /app/installations/7/access_tokens", "POST /orgs/example/actions/runners/registration-token":
					status = 201
					body = `{"token":"fixture"}`
				case "POST /actions/runner-registration":
					body = `{"url":"https://actions.invalid","token":"eyJhbGciOiJIUzI1NiJ9.eyJleHAiOjQxMDI0NDQ4MDB9.Zg"}`
				case "GET /_apis/runtime/runnerscalesets/3":
					body = tc.set
				case "GET /_apis/distributedtask/pools/0/agents":
					if r.URL.Query().Get("agentName") != "runner" {
						t.Fatal("wrong name")
					}
					status = tc.status
					body = tc.list
				default:
					t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				return &http.Response{Request: r, Header: make(http.Header), StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			err := checkAbsent(context.Background(), q, 3, "runner", options, c)
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected result %v", err)
			}
		})
	}
}
