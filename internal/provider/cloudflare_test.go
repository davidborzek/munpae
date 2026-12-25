package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/davidborzek/munpae/internal/endpoint"
	"github.com/davidborzek/munpae/internal/plan"
)

// fakeCF implements cfAPI.
type fakeCF struct {
	zones   []cfZone
	records []cfRecord
	created []cfRecord
	updated []cfRecord
	deleted []string
}

func (f *fakeCF) ListZones(context.Context) ([]cfZone, error) { return f.zones, nil }

func (f *fakeCF) ListDNSRecords(context.Context, string) ([]cfRecord, error) {
	return f.records, nil
}

func (f *fakeCF) CreateDNSRecord(_ context.Context, _ string, r cfRecord) error {
	f.created = append(f.created, r)
	return nil
}

func (f *fakeCF) UpdateDNSRecord(_ context.Context, _ string, r cfRecord) error {
	f.updated = append(f.updated, r)
	return nil
}

func (f *fakeCF) DeleteDNSRecord(_ context.Context, _, recordID string) error {
	f.deleted = append(f.deleted, recordID)
	return nil
}

func TestRecordsMerge(t *testing.T) {
	f := &fakeCF{
		zones: []cfZone{{ID: "z1", Name: "example.com"}},
		records: []cfRecord{
			{Type: "A", Name: "rr.example.com", Content: "10.0.0.1", TTL: 300},
			{Type: "A", Name: "rr.example.com", Content: "10.0.0.2", TTL: 300},
			{Type: "CNAME", Name: "c.example.com", Content: "anchor.example.com", TTL: 1, Proxied: true},
		},
	}
	c := &Cloudflare{api: f}
	eps, err := c.Records(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]endpoint.Endpoint{}
	for _, e := range eps {
		byKey[e.Key()] = e
	}
	cn, ok := byKey["CNAME/c.example.com"]
	if !ok {
		t.Fatal("CNAME record missing")
	}
	// Two A records for one name merge into one endpoint with two targets.
	if a := byKey["A/rr.example.com"]; len(a.Targets) != 2 {
		t.Fatalf("multi-value A must merge into one endpoint: %+v", a)
	}
	// Proxied flag round-trips into the label.
	if cn.Labels["cloudflare-proxied"] != "true" {
		t.Fatalf("proxied CNAME label = %q, want true", cn.Labels["cloudflare-proxied"])
	}
	if byKey["A/rr.example.com"].Labels["cloudflare-proxied"] != "false" {
		t.Fatalf("unproxied A label = %q, want false", byKey["A/rr.example.com"].Labels["cloudflare-proxied"])
	}
}

func TestRecordsUnquotesTXT(t *testing.T) {
	long := strings.Repeat("a", 300)
	f := &fakeCF{
		zones: []cfZone{{ID: "z1", Name: "example.com"}},
		records: []cfRecord{
			// CF returns TXT content wrapped in quotes; long values arrive as
			// adjacent 255-byte quoted chunks.
			{Type: "TXT", Name: "munpae.cname-app.example.com", Content: `"heritage=munpae,munpae/owner=me"`, TTL: 1},
			{Type: "TXT", Name: "big.example.com", Content: `"` + long[:255] + `" "` + long[255:] + `"`, TTL: 1},
		},
	}
	c := &Cloudflare{api: f}
	eps, err := c.Records(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]endpoint.Endpoint{}
	for _, e := range eps {
		byKey[e.Key()] = e
	}
	// Ownership TXT must read back without the surrounding quotes, so it stays
	// byte-identical to what the registry writes (no spurious diff/churn).
	if got := byKey["TXT/munpae.cname-app.example.com"].Targets[0]; got != "heritage=munpae,munpae/owner=me" {
		t.Fatalf("TXT content = %q, want unquoted", got)
	}
	// Chunked long value reassembles to the raw string.
	if got := byKey["TXT/big.example.com"].Targets[0]; got != long {
		t.Fatalf("chunked TXT content len = %d, want %d", len(got), len(long))
	}
}

func TestProxiedResolution(t *testing.T) {
	labeled := func(v string) endpoint.Endpoint {
		e := endpoint.New("x.example.com", []string{"1.2.3.4"}, endpoint.TypeA, 0)
		e.Labels = map[string]string{"cloudflare-proxied": v}
		return e
	}
	if !(&Cloudflare{proxied: false}).proxiedFor(labeled("true")) {
		t.Error("label true must override global false")
	}
	if (&Cloudflare{proxied: true}).proxiedFor(labeled("false")) {
		t.Error("label false must override global true")
	}
	plainA := endpoint.New("x.example.com", []string{"1.2.3.4"}, endpoint.TypeA, 0)
	if !(&Cloudflare{proxied: true}).proxiedFor(plainA) {
		t.Error("no label must fall back to the global default")
	}
	txt := endpoint.New("x.example.com", []string{"v"}, endpoint.TypeTXT, 0)
	txt.Labels = map[string]string{"cloudflare-proxied": "true"}
	if (&Cloudflare{proxied: true}).proxiedFor(txt) {
		t.Error("TXT must never be proxied")
	}
}

func TestParamsProxyAndTTL(t *testing.T) {
	proxied := &Cloudflare{proxied: true}
	cn := endpoint.New("app.example.com", []string{"anchor.example.com"}, endpoint.TypeCNAME, 300)
	p := proxied.record(cn, cn.Targets[0], "")
	if !p.Proxied || p.TTL != 1 || p.Content != "anchor.example.com" {
		t.Fatalf("proxied CNAME: proxied=%v ttl=%d content=%s", p.Proxied, p.TTL, p.Content)
	}
	plain := &Cloudflare{proxied: false}
	pa := plain.record(endpoint.New("h.example.com", []string{"192.0.2.1"}, endpoint.TypeA, 120), "192.0.2.1", "")
	if pa.Proxied || pa.TTL != 120 {
		t.Fatalf("unproxied A: proxied=%v ttl=%d", pa.Proxied, pa.TTL)
	}
}

func TestParamsQuoteTXT(t *testing.T) {
	c := &Cloudflare{}
	raw := "heritage=munpae,munpae/owner=me"
	txt := endpoint.New("munpae.cname-app.example.com", []string{raw}, endpoint.TypeTXT, 0)

	// TXT content is sent pre-quoted so Cloudflare does not add the quotes
	// itself (and stop warning about it).
	cp := c.record(txt, raw, "")
	if cp.Content != `"`+raw+`"` {
		t.Fatalf("TXT content = %q, want quoted", cp.Content)
	}
	// Write-then-read must round-trip: what we send, quoted, unquotes back to raw.
	if got := unquoteTXT(cp.Content); got != raw {
		t.Fatalf("quote/unquote round-trip = %q, want %q", got, raw)
	}
	// Non-TXT content is untouched.
	a := endpoint.New("h.example.com", []string{"192.0.2.1"}, endpoint.TypeA, 0)
	if got := c.record(a, "192.0.2.1", "").Content; got != "192.0.2.1" {
		t.Fatalf("A content = %q, want unquoted", got)
	}
}

func TestApplyCreatePerTarget(t *testing.T) {
	f := &fakeCF{zones: []cfZone{{ID: "z1", Name: "example.com"}}}
	c := &Cloudflare{api: f}
	e := endpoint.New("multi.example.com", []string{"10.0.0.1", "10.0.0.2"}, endpoint.TypeA, 0)
	if err := c.ApplyChanges(context.Background(), &plan.Changes{Create: []endpoint.Endpoint{e}}); err != nil {
		t.Fatal(err)
	}
	if len(f.created) != 2 {
		t.Fatalf("multi-target create must emit one record per target, got %d", len(f.created))
	}
}

func TestApplyUpdateInPlaceAndConverge(t *testing.T) {
	// One existing record + one desired target → in-place update, no delete.
	f := &fakeCF{
		zones:   []cfZone{{ID: "z1", Name: "example.com"}},
		records: []cfRecord{{Type: "A", Name: "s.example.com", Content: "10.0.0.1", ID: "r1"}},
	}
	c := &Cloudflare{api: f}
	upd := endpoint.New("s.example.com", []string{"10.0.0.9"}, endpoint.TypeA, 0)
	if err := c.ApplyChanges(context.Background(), &plan.Changes{Update: []endpoint.Endpoint{upd}}); err != nil {
		t.Fatal(err)
	}
	if len(f.updated) != 1 || len(f.deleted) != 0 || f.updated[0].Content != "10.0.0.9" || f.updated[0].ID != "r1" {
		t.Fatalf("1<->1 update must be in-place: updated=%d deleted=%d", len(f.updated), len(f.deleted))
	}

	// Two existing records + one desired target → converge (delete both, create one).
	f2 := &fakeCF{
		zones: []cfZone{{ID: "z1", Name: "example.com"}},
		records: []cfRecord{
			{Type: "A", Name: "m.example.com", Content: "10.0.0.1", ID: "r1"},
			{Type: "A", Name: "m.example.com", Content: "10.0.0.2", ID: "r2"},
		},
	}
	c2 := &Cloudflare{api: f2}
	upd2 := endpoint.New("m.example.com", []string{"10.0.0.9"}, endpoint.TypeA, 0)
	if err := c2.ApplyChanges(context.Background(), &plan.Changes{Update: []endpoint.Endpoint{upd2}}); err != nil {
		t.Fatal(err)
	}
	if len(f2.deleted) != 2 || len(f2.created) != 1 {
		t.Fatalf("multi->single update must converge: deleted=%d created=%d", len(f2.deleted), len(f2.created))
	}
}

func TestApplyDeleteRemovesAll(t *testing.T) {
	f := &fakeCF{
		zones: []cfZone{{ID: "z1", Name: "example.com"}},
		records: []cfRecord{
			{Type: "A", Name: "d.example.com", Content: "10.0.0.1", ID: "r1"},
			{Type: "A", Name: "d.example.com", Content: "10.0.0.2", ID: "r2"},
		},
	}
	c := &Cloudflare{api: f}
	e := endpoint.New("d.example.com", []string{"10.0.0.1"}, endpoint.TypeA, 0)
	if err := c.ApplyChanges(context.Background(), &plan.Changes{Delete: []endpoint.Endpoint{e}}); err != nil {
		t.Fatal(err)
	}
	if len(f.deleted) != 2 {
		t.Fatalf("delete must remove all records for the key, got %d", len(f.deleted))
	}
}

func TestLongestZone(t *testing.T) {
	zones := []string{"example.com", "sub.example.com"}
	cases := map[string]string{
		"x.sub.example.com": "sub.example.com",
		"y.example.com":     "example.com",
		"example.com":       "example.com",
		"a.example.net":     "",
	}
	for name, want := range cases {
		if got := longestZone(name, zones); got != want {
			t.Errorf("longestZone(%q) = %q, want %q", name, got, want)
		}
	}
}

// cfEnvelope writes a Cloudflare v4 API response.
func cfEnvelope(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": result})
}

// cfPage serves items in pages of the requested per_page size.
func cfPage(t *testing.T, w http.ResponseWriter, r *http.Request, items []map[string]any) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	if page < 1 || perPage < 1 {
		t.Errorf("%s: page=%q per_page=%q, want explicit paging", r.URL.Path, r.URL.Query().Get("page"), r.URL.Query().Get("per_page"))
		page, perPage = 1, len(items)+1
	}
	start := min((page-1)*perPage, len(items))
	end := min(start+perPage, len(items))
	cfEnvelope(w, items[start:end])
}

func numbered(n int, item func(i int) map[string]any) []map[string]any {
	out := make([]map[string]any, n)
	for i := range out {
		out[i] = item(i)
	}
	return out
}

// TestCFClient drives the SDK adapter against a fake Cloudflare API: auth,
// pagination of zones and records, and the request shape of create/edit/delete.
func TestCFClient(t *testing.T) {
	type call struct{ method, path, body string }
	var calls []call
	zoneItems := numbered(cfZonesPerPage+1, func(i int) map[string]any {
		return map[string]any{"id": "z" + strconv.Itoa(i), "name": "zone" + strconv.Itoa(i) + ".example"}
	})
	recordItems := numbered(cfRecordsPerPage, func(i int) map[string]any {
		return map[string]any{"id": "r" + strconv.Itoa(i), "type": "A", "name": "a.example.com", "content": "10.0.0.1", "ttl": 300}
	})
	recordItems[1] = map[string]any{"id": "r1", "type": "CNAME", "name": "c.example.com", "content": "a.example.com", "ttl": 1, "proxied": true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("X-Auth-Key"); got != "" {
			t.Errorf("X-Auth-Key from CLOUDFLARE_API_KEY leaked: %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, call{r.Method, r.URL.Path, string(body)})
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			cfPage(t, w, r, zoneItems)
		case r.Method == http.MethodGet && r.URL.Path == "/zones/z1/dns_records":
			cfPage(t, w, r, recordItems)
		default:
			cfEnvelope(w, map[string]any{"id": "x"})
		}
	}))
	defer srv.Close()

	t.Setenv("CLOUDFLARE_API_KEY", "global-key")
	c := newCFClient(option.WithBaseURL(srv.URL), option.WithAPIToken("tok"), option.WithMaxRetries(0))
	ctx := context.Background()

	zones, err := c.ListZones(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(zones) != cfZonesPerPage+1 || zones[cfZonesPerPage] != (cfZone{ID: "z50", Name: "zone50.example"}) {
		t.Fatalf("zones (paginated) = %d, last %+v", len(zones), zones[len(zones)-1])
	}
	if len(calls) != 2 {
		t.Errorf("zones: %d requests, want 2 (a short page ends the listing)", len(calls))
	}

	calls = nil
	recs, err := c.ListDNSRecords(ctx, "z1")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != cfRecordsPerPage {
		t.Fatalf("records = %d, want %d", len(recs), cfRecordsPerPage)
	}
	if recs[0] != (cfRecord{ID: "r0", Type: "A", Name: "a.example.com", Content: "10.0.0.1", TTL: 300}) ||
		recs[1] != (cfRecord{ID: "r1", Type: "CNAME", Name: "c.example.com", Content: "a.example.com", TTL: 1, Proxied: true}) {
		t.Fatalf("records = %+v, %+v", recs[0], recs[1])
	}
	if len(calls) != 2 {
		t.Errorf("records: %d requests, want 2 (full page, then empty page)", len(calls))
	}

	calls = nil
	rec := cfRecord{ID: "r1", Type: "A", Name: "a.example.com", Content: "10.0.0.9", TTL: 120}
	if err := c.CreateDNSRecord(ctx, "z1", rec); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateDNSRecord(ctx, "z1", rec); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteDNSRecord(ctx, "z1", "r1"); err != nil {
		t.Fatal(err)
	}
	wantCalls := []struct{ method, path string }{
		{http.MethodPost, "/zones/z1/dns_records"},
		{http.MethodPatch, "/zones/z1/dns_records/r1"},
		{http.MethodDelete, "/zones/z1/dns_records/r1"},
	}
	if len(calls) != len(wantCalls) {
		t.Fatalf("calls = %+v", calls)
	}
	for i, w := range wantCalls {
		if calls[i].method != w.method || calls[i].path != w.path {
			t.Errorf("call %d = %s %s, want %s %s", i, calls[i].method, calls[i].path, w.method, w.path)
		}
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(calls[0].body), &body); err != nil {
		t.Fatal(err)
	}
	if body["type"] != "A" || body["name"] != "a.example.com" || body["content"] != "10.0.0.9" || body["ttl"] != float64(120) || body["proxied"] != false {
		t.Errorf("create body = %s", calls[0].body)
	}
}

// Follow-up pages must honour the caller's context (SIGTERM, deadlines).
func TestCFClientPaginationHonoursCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	items := numbered(cfZonesPerPage*3, func(i int) map[string]any {
		return map[string]any{"id": "z" + strconv.Itoa(i), "name": "zone" + strconv.Itoa(i) + ".example"}
	})
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		cancel() // cancelled while the first page is served
		cfPage(t, w, r, items)
	}))
	defer srv.Close()

	c := newCFClient(option.WithBaseURL(srv.URL), option.WithAPIToken("tok"), option.WithMaxRetries(0))
	if _, err := c.ListZones(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if requests != 1 {
		t.Fatalf("%d requests after cancel, want 1", requests)
	}
}
