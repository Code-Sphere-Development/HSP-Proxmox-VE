package main

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const maxNameLen = 64

func errCode(code, msg string) error { return pluginsdk.Errorf(code, "%s", msg) }

// decodeStrict decodes an object and rejects unknown fields.
func decodeStrict(b []byte, v any) error {
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// Action implements the plugin actions of the UI pages (all admin-only, see
// plugin.yaml): list, probe, add, remove.
func (h *handler) Action(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	var (
		res any
		err error
	)
	switch action {
	case "list":
		res = h.actionList()
	case "probe":
		res, err = h.actionProbe(ctx, payload)
	case "add":
		res, err = h.actionAdd(ctx, payload)
	case "remove":
		res, err = h.actionRemove(payload)
	default:
		return nil, pluginsdk.Errorf(codeUnknownAction, "unknown action %q", action)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// clusterView is one connection as shown on the overview page. It never
// contains the secret.
type clusterView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	TokenID     string `json:"token_id"`
	Pinned      bool   `json:"pinned"`
	Fingerprint string `json:"fingerprint"`
	Status      string `json:"status"` // pending, ok, error
	Error       string `json:"error"`  // plugin error code while status is error
	Nodes       int    `json:"nodes"`
	Guests      int    `json:"guests"`
	Storages    int    `json:"storages"`
}

// actionList lists the connections sorted by name.
func (h *handler) actionList() map[string]any {
	h.mu.Lock()
	cs := h.sortedClusters()
	h.mu.Unlock()
	views := make([]clusterView, 0, len(cs))
	for _, c := range cs {
		c.mu.Lock()
		v := clusterView{ID: c.rec.ID, Name: c.rec.Name, URL: c.rec.URL, TokenID: c.rec.TokenID,
			Pinned: c.rec.Fingerprint != "", Fingerprint: c.rec.Fingerprint, Status: "pending",
			Nodes: c.mdl.nodes, Guests: c.mdl.guests, Storages: c.mdl.stores}
		switch {
		case c.failCode != "":
			v.Status, v.Error = "error", c.failCode
		case c.haveMdl:
			v.Status = "ok"
		}
		c.mu.Unlock()
		views = append(views, v)
	}
	sort.SliceStable(views, func(i, j int) bool {
		a, b := strings.ToLower(views[i].Name), strings.ToLower(views[j].Name)
		if a != b {
			return a < b
		}
		return views[i].ID < views[j].ID
	})
	return map[string]any{"clusters": views}
}

// actionProbe reads the certificate of the server so the administrator can
// decide whether to trust it. No credentials are involved.
func (h *handler) actionProbe(ctx context.Context, payload json.RawMessage) (any, error) {
	var p struct {
		URL string `json:"url"`
	}
	if err := decodeStrict(payload, &p); err != nil {
		return nil, errCode(codeInvalidArgs, "payload must be {url}")
	}
	base, err := normalizeURL(p.URL)
	if err != nil {
		return nil, errCode(codeInvalidURL, err.Error())
	}
	var info certInfo
	if h.probe != nil {
		info, err = h.probe(ctx, base)
	} else {
		info, err = probeCert(ctx, base, h.roots)
	}
	if err != nil {
		return nil, errCode(codeOf(err), "the server could not be reached")
	}
	return map[string]any{"url": base.String(), "host": base.Hostname(), "certificate": info}, nil
}

type addPayload struct {
	URL         string `json:"url"`
	TokenID     string `json:"token_id"`
	Secret      string `json:"secret"`
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
}

func checkName(n string) bool {
	if utf8.RuneCountInString(n) > maxNameLen {
		return false
	}
	for _, r := range n {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// actionAdd verifies the token against the server, then stores and starts the
// connection. The secret is used for this and stored, never returned or logged.
func (h *handler) actionAdd(ctx context.Context, payload json.RawMessage) (any, error) {
	var p addPayload
	if err := decodeStrict(payload, &p); err != nil {
		return nil, errCode(codeInvalidArgs, "payload must be {url, token_id, secret, fingerprint, name}")
	}
	base, err := normalizeURL(p.URL)
	if err != nil {
		return nil, errCode(codeInvalidURL, err.Error())
	}
	p.TokenID = strings.TrimSpace(p.TokenID)
	p.Secret = strings.TrimSpace(p.Secret)
	p.Name = strings.TrimSpace(p.Name)
	if !validTokenID(p.TokenID) || !validSecret(p.Secret) {
		return nil, errCode(codeInvalidToken, "token ID must look like user@realm!name, the secret must not be empty")
	}
	if !checkName(p.Name) {
		return nil, errCode(codeInvalidArgs, "invalid name")
	}
	fp := ""
	if strings.TrimSpace(p.Fingerprint) != "" {
		var ok bool
		if fp, ok = normalizeFingerprint(p.Fingerprint); !ok {
			return nil, errCode(codeInvalidFP, "fingerprint must be 32 hex pairs")
		}
	}
	id := clusterID(base)
	h.mu.Lock()
	_, dup := h.clusters[id]
	n := len(h.clusters)
	h.mu.Unlock()
	if dup {
		return nil, errCode(codeDuplicate, "this Proxmox VE is already added")
	}
	if n >= maxClusters {
		return nil, errCode(codeInvalidArgs, "too many connections")
	}
	rec := record{ID: id, Name: p.Name, URL: base.String(), TokenID: p.TokenID, Secret: p.Secret, Fingerprint: fp}
	cli := h.apiFor(rec)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := cli.Version(ctx); err != nil {
		return nil, errCode(codeOf(err), "connecting failed")
	}
	if _, err := cli.Resources(ctx); err != nil {
		return nil, errCode(codeOf(err), "the token cannot read the resources")
	}
	if rec.Name == "" {
		if name, err := cli.ClusterName(ctx); err == nil && name != "" && checkName(name) {
			rec.Name = name
		} else {
			rec.Name = base.Hostname()
		}
	}
	if err := h.register(rec); err != nil {
		return nil, err
	}
	return map[string]any{"id": rec.ID, "name": rec.Name, "url": rec.URL}, nil
}

// register persists rec and starts it.
func (h *handler) register(rec record) error {
	h.mu.Lock()
	if _, dup := h.clusters[rec.ID]; dup {
		h.mu.Unlock()
		return errCode(codeDuplicate, "this Proxmox VE is already added")
	}
	recs := h.recordsLocked()
	h.mu.Unlock()
	if err := (store{h.dataDir}).save(append(recs, rec)); err != nil {
		h.out.Logf("warn", "saving the Proxmox connections failed: %v", err)
		return errCode(codeStore, "saving failed")
	}
	h.startCluster(rec)
	return nil
}

// recordsLocked returns the stored form of all connections, sorted by ID.
func (h *handler) recordsLocked() []record {
	recs := make([]record, 0, len(h.clusters))
	for _, c := range h.clusters {
		recs = append(recs, c.rec)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].ID < recs[j].ID })
	return recs
}

func (h *handler) actionRemove(payload json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeStrict(payload, &p); err != nil || p.ID == "" {
		return nil, errCode(codeInvalidArgs, "payload must be {id}")
	}
	h.mu.Lock()
	c, ok := h.clusters[p.ID]
	if !ok {
		h.mu.Unlock()
		return nil, errCode(codeUnknownCluster, "unknown connection")
	}
	var recs []record
	for _, r := range h.recordsLocked() {
		if r.ID != p.ID {
			recs = append(recs, r)
		}
	}
	if err := (store{h.dataDir}).save(recs); err != nil {
		h.mu.Unlock()
		h.out.Logf("warn", "saving the Proxmox connections failed: %v", err)
		return nil, errCode(codeStore, "saving failed")
	}
	delete(h.clusters, p.ID)
	h.mu.Unlock()
	c.stop()
	return map[string]any{"id": p.ID, "name": c.rec.Name}, nil
}
