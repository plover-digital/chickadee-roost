package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/actions/scaleset"
	"github.com/hashicorp/go-retryablehttp"
	"github.com/plover-digital/chickadee-roost/internal/dispatch"
)

var errUnproven = errors.New("registration absence unproven")

// The SDK decodes missing counts as zero. Validate the exact empty list on
// the wire before permitting nil from GetRunnerByName to mean absence.
func emptyRunnerList(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, e := d.Token(); e != nil || tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		key, e := d.Token()
		if e != nil || key != "count" && key != "value" || seen[key.(string)] {
			return false
		}
		seen[key.(string)] = true
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return false
		}
		if key == "count" && string(v) != "0" {
			return false
		}
		if key == "value" {
			var list []json.RawMessage
			if json.Unmarshal(v, &list) != nil || list == nil || len(list) != 0 {
				return false
			}
		}
	}
	end, e := d.Token()
	return e == nil && end == json.Delim('}') && len(seen) == 2 && d.Decode(new(any)) == io.EOF
}

// Authentication replaces the SDK retry policy. Inspect the responses via
// its response hook, which runs before the SDK decodes either GET.
type lookupProof struct {
	setPath, name              string
	setSeen, confirmed, failed bool
}

// Even an empty or repeated pagination field makes completeness ambiguous.
func paginationMarker(h http.Header) bool {
	for key := range h {
		if strings.EqualFold(key, "Link") || strings.EqualFold(key, "X-MS-ContinuationToken") {
			return true
		}
	}
	return false
}

func (p *lookupProof) inspect(_ retryablehttp.Logger, res *http.Response) {
	req := res.Request
	if req.Method != http.MethodGet {
		if req.Method != http.MethodPost || res.StatusCode/100 != 2 {
			p.failed = true
		}
		return
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20+1))
	res.Body.Close()
	// Keep malformed lists away from the SDK, which indexes value[0] on count=1.
	res.Body = io.NopCloser(bytes.NewReader(nil))
	if p.failed || err != nil || len(raw) > 1<<20 || res.StatusCode != 200 || req.URL.Scheme != "https" ||
		paginationMarker(res.Header) || paginationMarker(res.Trailer) {
		p.failed = true
		return
	}
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	switch {
	case !p.setSeen && strings.HasSuffix(req.URL.Path, p.setPath) && validSetObject(raw):
		p.setSeen = true
	case p.setSeen && !p.confirmed && strings.HasSuffix(req.URL.Path, "/_apis/distributedtask/pools/0/agents") && req.URL.Query().Get("agentName") == p.name && len(req.URL.Query()["agentName"]) == 1 && emptyRunnerList(raw):
		p.confirmed = true
	default:
		p.failed = true
		return
	}
	res.Body = io.NopCloser(bytes.NewReader(raw))
}

func validSetObject(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return false
		}
		k := strings.ToLower(key.(string))
		if seen[k] || d.Decode(new(json.RawMessage)) != nil {
			return false
		}
		seen[k] = true
	}
	end, err := d.Token()
	return err == nil && end == json.Delim('}') && d.Decode(new(any)) == io.EOF
}

// CheckAbsent only authenticates and reads. Never open a listener or use
// registration cleanup here, even when a matching runner is present.
func CheckAbsent(ctx context.Context, q dispatch.Queue, setID int, name string) error {
	options, err := appOptions(q)
	if err != nil || setID <= 0 || name == "" {
		return errUnproven
	}
	return checkAbsent(ctx, q, setID, name, options, retryablehttp.NewClient())
}

func checkAbsent(ctx context.Context, q dispatch.Queue, setID int, name string, options scaleset.ClientWithGitHubAppConfig, client *retryablehttp.Client) error {
	proof := lookupProof{setPath: fmt.Sprintf("/_apis/runtime/runnerscalesets/%d", setID), name: name}
	client.RetryMax = 0
	client.HTTPClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.ResponseLogHook = proof.inspect
	api, err := scaleset.NewClientWithGitHubApp(options, scaleset.WithLogger(nil), scaleset.WithRetryableHTTPClint(client), scaleset.WithTimeout(15*time.Second))
	if err != nil {
		return errUnproven
	}
	set, err := api.GetRunnerScaleSetByID(ctx, setID)
	if err != nil || !proof.setSeen || proof.failed || set == nil || set.ID != setID || set.RunnerGroupID != q.RunnerGroupID || set.Name != q.ScaleSet {
		return errUnproven
	}
	runner, err := api.GetRunnerByName(ctx, name)
	if err != nil || runner != nil || proof.failed || !proof.confirmed || ctx.Err() != nil {
		return errUnproven
	}
	return nil
}
