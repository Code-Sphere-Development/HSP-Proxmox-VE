// Command plugin-proxmox shows Proxmox VE nodes, virtual machines, containers
// and storages in HomeSphere and starts, shuts down, stops and reboots guests
// (see plugin/plugin.yaml).
package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	defaultPollSeconds = 30
	minPollSeconds     = 10
	maxPollSeconds     = 3600
	fastWindow         = 30 * time.Second // after a command: poll often for this long …
	fastEvery          = 3 * time.Second  // … every this long
	pollTimeout        = 25 * time.Second
)

// sink is what the plugin reports to (the SDK client).
type sink interface {
	UpsertDevice(pluginsdk.Device) error
	RemoveDevice(extID string) error
	StateWithReason(extCapID string, avail pluginsdk.Availability, reason string, reported any) error
	Logf(level, format string, args ...any)
}

type handler struct {
	mu          sync.Mutex
	out         sink
	ctx         context.Context
	locale      string // system language from Welcome
	dataDir     string
	pollSeconds int
	clusters    map[string]*cluster // by ID

	// Seams (zero values select the real ones).
	newAPI func(record) api
	roots  *x509.CertPool                                    // trusted roots, nil: the system's
	probe  func(context.Context, *url.URL) (certInfo, error) // certificate probe by base URL host:port, nil: real
	manual bool                                              // no polling loops: tests call poll themselves
}

func main() { pluginsdk.Run("proxmox", &handler{}) }

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	if h.dataDir == "" {
		h.dataDir = os.Getenv(pluginsdk.EnvData)
	}
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	h.mu.Lock()
	h.out, h.ctx = out, ctx
	h.clusters = map[string]*cluster{}
	h.mu.Unlock()
	secs, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "Proxmox VE plugin configuration invalid: %v", err)
		secs = defaultPollSeconds
	}
	h.mu.Lock()
	h.pollSeconds = secs
	h.mu.Unlock()
	recs, skipped, err := store{h.dataDir}.load()
	if err != nil {
		out.Logf("warn", "reading the stored Proxmox connections failed: %v", err)
	}
	for _, s := range skipped {
		out.Logf("warn", "skipped a stored Proxmox connection, %s", s)
	}
	for _, r := range recs {
		h.startCluster(r)
	}
	return nil
}

// parseConfig validates the plugin configuration and returns the poll
// interval in seconds.
func parseConfig(raw json.RawMessage) (int, error) {
	var in struct {
		PollSeconds *int `json:"poll_seconds"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return 0, errors.New("configuration is not a JSON object of the expected shape")
		}
	}
	if p := in.PollSeconds; p != nil {
		if *p < minPollSeconds || *p > maxPollSeconds {
			return 0, fmt.Errorf("configuration: poll_seconds must be between %d and %d", minPollSeconds, maxPollSeconds)
		}
		return *p, nil
	}
	return defaultPollSeconds, nil
}

// ConfigChanged applies a new configuration live; an invalid one is rejected.
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	secs, err := parseConfig(raw)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.pollSeconds = secs
	cs := h.sortedClusters()
	h.mu.Unlock()
	for _, c := range cs {
		c.wake()
	}
	return nil
}

func (h *handler) pollEvery() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pollSeconds == 0 {
		return defaultPollSeconds * time.Second
	}
	return time.Duration(h.pollSeconds) * time.Second
}

// sortedClusters returns the connections by name then ID. The caller holds h.mu.
func (h *handler) sortedClusters() []*cluster {
	cs := make([]*cluster, 0, len(h.clusters))
	for _, c := range h.clusters {
		cs = append(cs, c)
	}
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].rec.Name != cs[j].rec.Name {
			return cs[i].rec.Name < cs[j].rec.Name
		}
		return cs[i].rec.ID < cs[j].rec.ID
	})
	return cs
}

func (h *handler) apiFor(r record) api {
	if h.newAPI != nil {
		return h.newAPI(r)
	}
	base, _ := normalizeURL(r.URL)
	return newClient(base, r.TokenID, r.Secret, r.Fingerprint, h.roots)
}

// startCluster begins polling one connection.
func (h *handler) startCluster(r record) *cluster {
	ctx, cancel := context.WithCancel(h.ctx)
	c := &cluster{h: h, rec: r, api: h.apiFor(r), cancel: cancel, done: make(chan struct{}),
		kick: make(chan struct{}, 1), sentDev: map[string]string{}, sentState: map[string]string{}}
	h.mu.Lock()
	h.clusters[r.ID] = c
	manual := h.manual
	h.mu.Unlock()
	if manual {
		close(c.done)
	} else {
		go c.run(ctx)
	}
	return c
}

// Command handles the buttons of a VM or container.
func (h *handler) Command(ctx context.Context, extCapID, name string, _ map[string]any) error {
	if name != "press" {
		return pluginsdk.Errorf(codeInvalidArgs, "capability takes only the command press")
	}
	h.mu.Lock()
	var (
		c *cluster
		t target
	)
	for _, cl := range h.clusters {
		if tt, ok := cl.targetOf(extCapID); ok {
			c, t = cl, tt
			break
		}
	}
	h.mu.Unlock()
	if c == nil {
		return pluginsdk.Errorf(codeUnknownCap, "unknown capability")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := c.api.Power(ctx, t.kind, t.node, t.vmid, t.action); err != nil {
		code := codeOf(err)
		c.h.out.Logf("warn", "%s: %s of %s %d failed: %s", c.rec.Name, t.action, t.kind, t.vmid, code)
		return pluginsdk.Errorf(code, "%s", commandMessage(code, err))
	}
	c.boost()
	return nil
}

// commandMessage is the text of a failed command: the cause in plain words
// plus, for API errors, the (sanitized) message of Proxmox.
func commandMessage(code string, err error) string {
	switch code {
	case codePermission:
		return "the API token has no right for this action (needs VM.PowerMgmt on the guest)"
	case codeAuthFailed:
		return "the API token was rejected"
	case codeAPI:
		var ae *apiError
		if errors.As(err, &ae) && ae.Msg != "" {
			return ae.Msg
		}
	}
	return code
}

func (h *handler) Snapshot(context.Context, string) ([]byte, string, error) {
	return nil, "", pluginsdk.Errorf("unsupported", "the Proxmox VE plugin has no snapshots")
}
