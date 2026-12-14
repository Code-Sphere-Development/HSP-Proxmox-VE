package main

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// cluster is one Proxmox VE connection with its polling loop.
type cluster struct {
	h      *handler
	rec    record
	api    api
	cancel context.CancelFunc
	done   chan struct{} // closed when the loop has ended
	kick   chan struct{} // poll now

	mu        sync.Mutex
	mdl       model
	haveMdl   bool
	versions  map[string]versionInfo // by node name; the last known value stays
	cores     map[string]flexNum     // by node ID: cores of a node, which an offline node does not report
	failCode  string                 // "" while the last poll worked
	fastUntil time.Time
	sentDev   map[string]string // device ID -> JSON of what was reported
	sentState map[string]string // capability ID -> JSON of the last report
}

func (c *cluster) wake() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// boost polls often for a short time (after a command, to see its effect).
func (c *cluster) boost() {
	c.mu.Lock()
	c.fastUntil = time.Now().Add(fastWindow)
	c.mu.Unlock()
	c.wake()
}

func (c *cluster) targetOf(extCapID string) (target, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.mdl.targets[extCapID]
	return t, ok
}

func (c *cluster) run(ctx context.Context) {
	defer close(c.done)
	for {
		c.poll(ctx)
		wait := c.h.pollEvery()
		c.mu.Lock()
		if time.Now().Before(c.fastUntil) {
			wait = fastEvery
		}
		c.mu.Unlock()
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-c.kick:
			t.Stop()
			// Let a burst of commands settle, then poll once.
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
		case <-t.C:
		}
	}
}

// poll fetches the resources once and reports devices and states, or marks
// everything unavailable if Proxmox cannot be reached.
func (c *cluster) poll(ctx context.Context) {
	pctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	res, err := c.api.Resources(pctx)
	if ctx.Err() != nil {
		return // shutting down: an interrupted poll says nothing
	}
	if err != nil {
		c.fail(err)
		return
	}
	c.h.mu.Lock()
	locale := c.h.locale
	c.h.mu.Unlock()
	c.rememberCores(res)
	m := buildModel(c.rec.ID, locale, res, c.nodeVersions(pctx, res))
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failCode != "" {
		c.h.out.Logf("info", "%s: Proxmox VE is reachable again", c.rec.Name)
		c.failCode = ""
	}
	c.mdl, c.haveMdl = m, true
	c.apply(m)
}

// versionInfo is a node's Proxmox VE version and when it was read.
type versionInfo struct {
	v  string
	at time.Time
}

// versionEvery is how often the version of a node is read again.
const versionEvery = time.Hour

// rememberCores keeps the core count of the nodes: an offline node reports no
// figures, which must not change its description.  Only the polling
// goroutine touches it.
func (c *cluster) rememberCores(res []resource) {
	if c.cores == nil {
		c.cores = map[string]flexNum{}
	}
	for i := range res {
		if res[i].Type != "node" {
			continue
		}
		if res[i].MaxCPU >= 1 {
			c.cores[res[i].Node] = res[i].MaxCPU
		} else if v, ok := c.cores[res[i].Node]; ok {
			res[i].MaxCPU = v
		}
	}
}

// nodeVersions returns the known version of every node. Online nodes are
// asked when they have none yet or it is an hour old; a failed request keeps
// the old value. Only the
// polling goroutine touches the cache.
func (c *cluster) nodeVersions(ctx context.Context, res []resource) map[string]string {
	if c.versions == nil {
		c.versions = map[string]versionInfo{}
	}
	out := map[string]string{}
	for _, r := range res {
		if r.Type != "node" || r.Node == "" {
			continue
		}
		known, have := c.versions[r.Node]
		if r.Status == "online" && (!have || time.Since(known.at) >= versionEvery) {
			if v, err := c.api.NodeVersion(ctx, r.Node); err == nil && v != "" {
				known, have = versionInfo{v, time.Now()}, true
				c.versions[r.Node] = known
			} else if have {
				known.at = time.Now() // try again in an hour, not at every poll
				c.versions[r.Node] = known
			}
		}
		if have {
			out[r.Node] = known.v
		}
	}
	return out
}

// fail marks every known capability unavailable; the warning is logged once
// per change of the error.
func (c *cluster) fail(err error) {
	code := codeOf(err)
	c.h.mu.Lock()
	locale := c.h.locale
	c.h.mu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failCode != code {
		c.h.out.Logf("warn", "%s: Proxmox VE not available (%s): %v", c.rec.Name, code, err)
		c.failCode = code
	}
	reason := text(locale, "reason."+code)
	ids := make([]string, 0, len(c.sentState))
	for id := range c.sentState {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	key := "unavailable:" + code
	for _, id := range ids {
		if c.sentState[id] == key {
			continue
		}
		if c.h.out.StateWithReason(id, pluginsdk.Unavailable, reason, nil) == nil {
			c.sentState[id] = key
		}
	}
}

// apply reports what changed against what was reported before. The caller
// holds c.mu.
func (c *cluster) apply(m model) {
	out := c.h.out
	now := map[string]bool{}
	for _, d := range m.devices {
		now[d.ExternalID] = true
		raw, _ := json.Marshal(d)
		if c.sentDev[d.ExternalID] == string(raw) {
			continue
		}
		if err := out.UpsertDevice(d); err != nil {
			out.Logf("warn", "%s: reporting %s failed: %v", c.rec.Name, d.Name, err)
			continue
		}
		c.sentDev[d.ExternalID] = string(raw)
	}
	var gone []string
	for id := range c.sentDev {
		if !now[id] {
			gone = append(gone, id)
		}
	}
	sort.Strings(gone)
	for _, id := range gone {
		if err := out.RemoveDevice(id); err != nil {
			out.Logf("warn", "%s: removing a device failed: %v", c.rec.Name, err)
			continue
		}
		delete(c.sentDev, id)
		for cap := range c.sentState {
			if strings.HasPrefix(cap, id+"/") {
				delete(c.sentState, cap)
			}
		}
	}
	ids := make([]string, 0, len(m.states))
	for id := range m.states {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		r := m.states[id]
		var rep any
		if r.value != nil {
			rep = r.value
		}
		raw, _ := json.Marshal([]any{r.avail, r.reason, r.value})
		if c.sentState[id] == string(raw) {
			continue
		}
		if out.StateWithReason(id, r.avail, r.reason, rep) == nil {
			c.sentState[id] = string(raw)
		}
	}
}

// stop ends the loop and removes the devices from HomeSphere.
func (c *cluster) stop() {
	c.cancel()
	<-c.done
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]string, 0, len(c.sentDev))
	for id := range c.sentDev {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := c.h.out.RemoveDevice(id); err != nil {
			c.h.out.Logf("warn", "%s: removing a device failed: %v", c.rec.Name, err)
		}
	}
	c.sentDev, c.sentState = map[string]string{}, map[string]string{}
}
