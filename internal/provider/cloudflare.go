package provider

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/dns"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zones"
	"golang.org/x/time/rate"

	"github.com/davidborzek/munpae/internal/endpoint"
	"github.com/davidborzek/munpae/internal/plan"
)

// proxiedLabel carries a per-record Cloudflare proxied override in Endpoint.Labels.
const proxiedLabel = "cloudflare-proxied"

// cfZone and cfRecord are the fields the provider needs from the Cloudflare API.
type cfZone struct{ ID, Name string }

type cfRecord struct {
	ID, Type, Name, Content string
	TTL                     int
	Proxied                 bool
}

// cfAPI is the subset of the Cloudflare API the provider uses (fakeable in tests).
type cfAPI interface {
	ListZones(ctx context.Context) ([]cfZone, error)
	ListDNSRecords(ctx context.Context, zoneID string) ([]cfRecord, error)
	CreateDNSRecord(ctx context.Context, zoneID string, r cfRecord) error
	UpdateDNSRecord(ctx context.Context, zoneID string, r cfRecord) error
	DeleteDNSRecord(ctx context.Context, zoneID, recordID string) error
}

// Cloudflare programs DNS records in every zone the API token can access.
// A/AAAA/CNAME records are proxied per the global default, overridable per
// record via the `cloudflare-proxied` label; TXT is never proxied.
type Cloudflare struct {
	api     cfAPI
	proxied bool
}

// NewCloudflare builds the provider from an API token.
func NewCloudflare(token string, proxied bool) (*Cloudflare, error) {
	if token == "" {
		return nil, fmt.Errorf("cloudflare: API token required (MUNPAE_CF_API_TOKEN)")
	}
	return &Cloudflare{api: newCFClient(option.WithAPIToken(token)), proxied: proxied}, nil
}

// Records lists A/AAAA/CNAME/TXT across all accessible zones, merging records
// that share a name+type into one multi-target endpoint.
func (c *Cloudflare) Records(ctx context.Context) ([]endpoint.Endpoint, error) {
	zones, err := c.api.ListZones(ctx)
	if err != nil {
		return nil, fmt.Errorf("cloudflare list zones: %w", err)
	}
	byKey := map[string]*endpoint.Endpoint{}
	var order []string
	for _, z := range zones {
		recs, err := c.api.ListDNSRecords(ctx, z.ID)
		if err != nil {
			return nil, fmt.Errorf("cloudflare list records: %w", err)
		}
		for _, r := range recs {
			rt, ok := recordType(r.Type)
			if !ok {
				continue
			}
			name := strings.TrimSuffix(r.Name, ".")
			key := string(rt) + "/" + name
			content := r.Content
			if rt == endpoint.TypeTXT {
				// Cloudflare stores TXT content wrapped in double quotes (adding
				// them on create if absent) and returns it quoted. We write
				// unquoted content, so strip the quoting here to keep read/write
				// symmetric — otherwise every diff sees `"x"` != `x` and churns.
				content = unquoteTXT(content)
			}
			if ep := byKey[key]; ep != nil {
				ep.Targets = append(ep.Targets, content)
				continue
			}
			ep := endpoint.New(name, []string{content}, rt, int64(r.TTL))
			if rt != endpoint.TypeTXT {
				ep.Labels = map[string]string{proxiedLabel: strconv.FormatBool(r.Proxied)}
			}
			byKey[key] = &ep
			order = append(order, key)
		}
	}
	out := make([]endpoint.Endpoint, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out, nil
}

// ApplyChanges creates/updates/deletes records, resolving each to its zone and
// converging the full target set per record.
func (c *Cloudflare) ApplyChanges(ctx context.Context, ch *plan.Changes) error {
	zones, err := c.api.ListZones(ctx)
	if err != nil {
		return fmt.Errorf("cloudflare list zones: %w", err)
	}
	names := make([]string, 0, len(zones))
	id := map[string]string{}
	for _, z := range zones {
		id[z.Name] = z.ID
		names = append(names, z.Name)
	}

	// Index existing records for update/delete lookups by "TYPE/name".
	type ref struct{ zone, record string }
	index := map[string][]ref{}
	for _, z := range zones {
		recs, err := c.api.ListDNSRecords(ctx, z.ID)
		if err != nil {
			return fmt.Errorf("cloudflare list records: %w", err)
		}
		for _, r := range recs {
			key := r.Type + "/" + strings.TrimSuffix(r.Name, ".")
			index[key] = append(index[key], ref{z.ID, r.ID})
		}
	}
	zoneID := func(name string) (string, error) {
		if zn := longestZone(name, names); zn != "" {
			return id[zn], nil
		}
		return "", fmt.Errorf("cloudflare: no accessible zone for %s", name)
	}
	create := func(e endpoint.Endpoint) error {
		zid, err := zoneID(e.DNSName)
		if err != nil {
			return err
		}
		for _, t := range e.Targets {
			if err := c.api.CreateDNSRecord(ctx, zid, c.record(e, t, "")); err != nil {
				return fmt.Errorf("cloudflare create %s: %w", e.DNSName, err)
			}
		}
		return nil
	}
	del := func(refs []ref) error {
		for _, r := range refs {
			if err := c.api.DeleteDNSRecord(ctx, r.zone, r.record); err != nil {
				return fmt.Errorf("cloudflare delete: %w", err)
			}
		}
		return nil
	}

	for _, e := range ch.Create {
		if err := create(e); err != nil {
			return err
		}
	}
	for _, e := range ch.Update {
		refs := index[e.Key()]
		if len(refs) == 1 && len(e.Targets) == 1 { // in-place single-value update
			r := refs[0]
			if err := c.api.UpdateDNSRecord(ctx, r.zone, c.record(e, e.Targets[0], r.record)); err != nil {
				return fmt.Errorf("cloudflare update %s: %w", e.DNSName, err)
			}
			continue
		}
		// Converge multi-value sets: replace the whole RRset.
		if err := del(refs); err != nil {
			return err
		}
		if err := create(e); err != nil {
			return err
		}
	}
	for _, e := range ch.Delete {
		if err := del(index[e.Key()]); err != nil {
			return err
		}
	}
	return nil
}

// record builds the desired Cloudflare record for one target; recordID is empty on create.
func (c *Cloudflare) record(e endpoint.Endpoint, target, recordID string) cfRecord {
	return cfRecord{
		ID:      recordID,
		Type:    string(e.RecordType),
		Name:    e.DNSName,
		Content: quoteTXT(e.RecordType, target),
		TTL:     c.ttl(e),
		Proxied: c.proxiedFor(e),
	}
}

// proxiedFor resolves the effective proxied flag: a per-record label wins over
// the global default; only A/AAAA/CNAME are ever proxied.
func (c *Cloudflare) proxiedFor(e endpoint.Endpoint) bool {
	if !proxiable(e.RecordType) {
		return false
	}
	if v, ok := e.Labels[proxiedLabel]; ok {
		return v == "true"
	}
	return c.proxied
}

func (c *Cloudflare) ttl(e endpoint.Endpoint) int {
	if c.proxiedFor(e) {
		return 1 // Cloudflare requires TTL 1 (automatic) for proxied records
	}
	if e.TTL >= 60 {
		return int(e.TTL)
	}
	return 1
}

func proxiable(t endpoint.RecordType) bool {
	return t == endpoint.TypeA || t == endpoint.TypeAAAA || t == endpoint.TypeCNAME
}

func recordType(t string) (endpoint.RecordType, bool) {
	switch t {
	case "A", "AAAA", "CNAME", "TXT":
		return endpoint.RecordType(t), true
	default:
		return "", false
	}
}

// longestZone returns the most specific accessible zone `name` belongs to, or "".
func longestZone(name string, zones []string) string {
	name = strings.TrimSuffix(name, ".")
	best := ""
	for _, z := range zones {
		z = strings.TrimSuffix(z, ".")
		if (name == z || strings.HasSuffix(name, "."+z)) && len(z) > len(best) {
			best = z
		}
	}
	return best
}

// Page sizes and pacing as in cloudflare-go v0, which this adapter replaced.
const (
	cfZonesPerPage   = 50
	cfRecordsPerPage = 100
	cfRequestsPerSec = 4 // Cloudflare's default API limit: 1200 requests / 5 min
	cfMaxRetries     = 3
)

// cfClient adapts the cloudflare-go SDK to cfAPI.
type cfClient struct{ client *cloudflare.Client }

func newCFClient(opts ...option.RequestOption) *cfClient {
	limiter := rate.NewLimiter(rate.Limit(cfRequestsPerSec), 1)
	// The SDK also picks up CLOUDFLARE_* env auth; only the configured token may count.
	opts = append([]option.RequestOption{
		option.WithBaseURL("https://api.cloudflare.com/client/v4/"),
		option.WithHeaderDel("X-Auth-Key"),
		option.WithHeaderDel("X-Auth-Email"),
		option.WithHeaderDel("X-Auth-User-Service-Key"),
		option.WithMaxRetries(cfMaxRetries),
		option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
			if err := limiter.Wait(req.Context()); err != nil {
				return nil, err
			}
			return next(req)
		}),
	}, opts...)
	return &cfClient{client: cloudflare.NewClient(opts...)}
}

// The SDK auto-pager fetches follow-up pages with context.Background(), so pages
// are walked by hand to keep cancellation; a short page ends the listing.

func (c *cfClient) ListZones(ctx context.Context) ([]cfZone, error) {
	var out []cfZone
	for page := 1; ; page++ {
		res, err := c.client.Zones.List(ctx, zones.ZoneListParams{
			Page:    cloudflare.F(float64(page)),
			PerPage: cloudflare.F(float64(cfZonesPerPage)),
		})
		if err != nil {
			return nil, err
		}
		for _, z := range res.Result {
			out = append(out, cfZone{ID: z.ID, Name: z.Name})
		}
		if len(res.Result) < cfZonesPerPage {
			return out, nil
		}
	}
}

func (c *cfClient) ListDNSRecords(ctx context.Context, zoneID string) ([]cfRecord, error) {
	var out []cfRecord
	for page := 1; ; page++ {
		res, err := c.client.DNS.Records.List(ctx, dns.RecordListParams{
			ZoneID:  cloudflare.F(zoneID),
			Page:    cloudflare.F(float64(page)),
			PerPage: cloudflare.F(float64(cfRecordsPerPage)),
		})
		if err != nil {
			return nil, err
		}
		for _, r := range res.Result {
			out = append(out, cfRecord{
				ID:      r.ID,
				Type:    string(r.Type),
				Name:    r.Name,
				Content: r.Content,
				TTL:     int(r.TTL),
				Proxied: r.Proxied,
			})
		}
		if len(res.Result) < cfRecordsPerPage {
			return out, nil
		}
	}
}

func (c *cfClient) CreateDNSRecord(ctx context.Context, zoneID string, r cfRecord) error {
	_, err := c.client.DNS.Records.New(ctx, dns.RecordNewParams{
		ZoneID: cloudflare.F(zoneID),
		Body: dns.RecordNewParamsBody{
			Type:    cloudflare.F(dns.RecordNewParamsBodyType(r.Type)),
			Name:    cloudflare.F(r.Name),
			Content: cloudflare.F(r.Content),
			TTL:     cloudflare.F(dns.TTL(r.TTL)),
			Proxied: cloudflare.F(r.Proxied),
		},
	})
	return err
}

// UpdateDNSRecord patches the record in place (PATCH, like cloudflare-go v0 did).
func (c *cfClient) UpdateDNSRecord(ctx context.Context, zoneID string, r cfRecord) error {
	_, err := c.client.DNS.Records.Edit(ctx, r.ID, dns.RecordEditParams{
		ZoneID: cloudflare.F(zoneID),
		Body: dns.RecordEditParamsBody{
			Type:    cloudflare.F(dns.RecordEditParamsBodyType(r.Type)),
			Name:    cloudflare.F(r.Name),
			Content: cloudflare.F(r.Content),
			TTL:     cloudflare.F(dns.TTL(r.TTL)),
			Proxied: cloudflare.F(r.Proxied),
		},
	})
	return err
}

func (c *cfClient) DeleteDNSRecord(ctx context.Context, zoneID, recordID string) error {
	_, err := c.client.DNS.Records.Delete(ctx, recordID, dns.RecordDeleteParams{ZoneID: cloudflare.F(zoneID)})
	return err
}
