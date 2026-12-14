package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// fakeSink records everything the plugin reports.
type fakeSink struct {
	mu      sync.Mutex
	devices map[string]pluginsdk.Device
	removed []string
	states  map[string]report
	nState  int // number of State calls
	logs    []string
}

func newSink() *fakeSink {
	return &fakeSink{devices: map[string]pluginsdk.Device{}, states: map[string]report{}}
}

func (s *fakeSink) UpsertDevice(d pluginsdk.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices[d.ExternalID] = d
	return nil
}

func (s *fakeSink) RemoveDevice(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.devices, id)
	s.removed = append(s.removed, id)
	return nil
}

func (s *fakeSink) StateWithReason(id string, a pluginsdk.Availability, reason string, rep any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nState++
	r := report{avail: a, reason: reason}
	if m, ok := rep.(map[string]any); ok {
		r.value = m
	}
	s.states[id] = r
	return nil
}

func (s *fakeSink) Logf(level, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, level+": "+fmt.Sprintf(format, args...))
}

func (s *fakeSink) logged(level string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, l := range s.logs {
		if strings.HasPrefix(l, level+":") {
			out = append(out, l)
		}
	}
	return out
}

func (s *fakeSink) state(id string) report {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.states[id]
}

// fakeAPI is a scripted Proxmox connection.
type fakeAPI struct {
	mu        sync.Mutex
	res       []resource
	err       error // returned by every call while set
	name      string
	powered   []string
	powerErr  error
	versionOK bool
	nodeVer   map[string]string
}

func (f *fakeAPI) Version(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	return "8.2.4", nil
}

func (f *fakeAPI) NodeVersion(_ context.Context, node string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	return f.nodeVer[node], nil
}

func (f *fakeAPI) ClusterName(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.name, f.err
}

func (f *fakeAPI) Resources(context.Context) ([]resource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return append([]resource(nil), f.res...), nil
}

func (f *fakeAPI) Power(_ context.Context, kind, node string, vmid int, action string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.powerErr != nil {
		return f.powerErr
	}
	f.powered = append(f.powered, fmt.Sprintf("%s/%s/%d/%s", kind, node, vmid, action))
	return nil
}

func (f *fakeAPI) set(res []resource, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.res, f.err = res, err
}

// testHandler is a started handler in manual mode (tests call poll).
func testHandler(t *testing.T, f *fakeAPI) (*handler, *fakeSink) {
	t.Helper()
	sink := newSink()
	h := &handler{dataDir: t.TempDir(), locale: "de", manual: true}
	h.newAPI = func(record) api { return f }
	if err := h.start(context.Background(), sink, nil); err != nil {
		t.Fatal(err)
	}
	return h, sink
}

func only(t *testing.T, h *handler) *cluster {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clusters) != 1 {
		t.Fatalf("%d clusters", len(h.clusters))
	}
	for _, c := range h.clusters {
		return c
	}
	return nil
}

func addPVE(t *testing.T, h *handler, host string) map[string]any {
	t.Helper()
	body := fmt.Sprintf(`{"url":%q,"token_id":%q,"secret":%q}`, host, testToken, testSecret)
	raw, err := h.Action(context.Background(), "add", json.RawMessage(body))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPollReportsDevicesAndStates(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t), name: "homelab", nodeVer: map[string]string{"pve1": "8.2.4"}}
	h, sink := testHandler(t, f)
	out := addPVE(t, h, "pve1")
	if out["name"] != "homelab" || out["url"] != "https://pve1:8006" {
		t.Errorf("add result %v", out)
	}
	c := only(t, h)
	c.poll(context.Background())
	if len(sink.devices) != 6 {
		t.Errorf("%d devices", len(sink.devices))
	}
	id := "pve-" + c.rec.ID
	if r := sink.state(id + "-qemu-100/running"); r.avail != pluginsdk.Available || r.value["on"] != true {
		t.Errorf("running %+v", r)
	}
	if r := sink.state(id + "-n-pve2/cpu"); r.avail != pluginsdk.Unavailable {
		t.Errorf("offline node cpu %+v", r)
	}
	if r := sink.state(id + "-n-pve1/cpu_cores"); r.avail != pluginsdk.Available || r.value["value"] != 8.0 {
		t.Errorf("node cores %+v", r)
	}
	if r := sink.state(id + "-n-pve1/version"); r.avail != pluginsdk.Available || r.value["value"] != "8.2.4" {
		t.Errorf("node version %+v", r)
	}
	// A second identical poll reports nothing new.
	n := sink.nState
	nd := len(sink.logs)
	c.poll(context.Background())
	if sink.nState != n {
		t.Errorf("%d state reports for an unchanged poll", sink.nState-n)
	}
	if len(sink.logs) != nd {
		t.Errorf("logs %v", sink.logs[nd:])
	}
}

func TestPollChangesAndRemovals(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t)}
	h, sink := testHandler(t, f)
	addPVE(t, h, "pve1")
	c := only(t, h)
	ctx := context.Background()
	c.poll(ctx)
	id := "pve-" + c.rec.ID
	// The VM stops, the container is deleted.
	res := fixtureResources(t)
	res[2].Status, res[2].Uptime, res[2].CPU = "stopped", 0, 0
	f.set(append(res[:3:3], res[4:]...), nil)
	c.poll(ctx)
	if r := sink.state(id + "-qemu-100/running"); r.value["on"] != false {
		t.Errorf("running after stop %+v", r)
	}
	if r := sink.state(id + "-qemu-100/state"); r.value["value"] != "stopped" {
		t.Errorf("state after stop %+v", r)
	}
	if len(sink.removed) != 1 || sink.removed[0] != id+"-lxc-200" {
		t.Errorf("removed %v", sink.removed)
	}
	if _, ok := sink.devices[id+"-lxc-200"]; ok {
		t.Error("deleted container still reported")
	}
}

func TestUnreachableAndRecovery(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t)}
	h, sink := testHandler(t, f)
	addPVE(t, h, "pve1")
	c := only(t, h)
	ctx := context.Background()
	c.poll(ctx)
	id := "pve-" + c.rec.ID
	f.set(nil, &apiError{Status: 401})
	for i := 0; i < 3; i++ {
		c.poll(ctx)
	}
	r := sink.state(id + "-qemu-100/cpu")
	if r.avail != pluginsdk.Unavailable || r.reason != "Token abgelehnt" {
		t.Errorf("cpu while failing %+v", r)
	}
	if r := sink.state(id + "-qemu-100/start"); r.avail != pluginsdk.Unavailable {
		t.Errorf("button while failing %+v", r)
	}
	if w := sink.logged("warn"); len(w) != 1 {
		t.Errorf("warnings %v", w)
	}
	// A different error is a change: one more warning.
	f.set(nil, errors.New("dial tcp: connection refused"))
	c.poll(ctx)
	c.poll(ctx)
	if w := sink.logged("warn"); len(w) != 2 {
		t.Errorf("warnings %v", w)
	}
	if r := sink.state(id + "-qemu-100/cpu"); r.reason != "Proxmox nicht erreichbar" {
		t.Errorf("reason %q", r.reason)
	}
	// Recovery: values are back, one info line.
	f.set(fixtureResources(t), nil)
	c.poll(ctx)
	if r := sink.state(id + "-qemu-100/cpu"); r.avail != pluginsdk.Available || r.value["value"] != 25.0 {
		t.Errorf("cpu after recovery %+v", r)
	}
	if i := sink.logged("info"); len(i) != 1 || !strings.Contains(i[0], "reachable again") {
		t.Errorf("info %v", i)
	}
	if len(sink.removed) != 0 {
		t.Errorf("devices removed during the outage: %v", sink.removed)
	}
}

func TestCommands(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t)}
	h, sink := testHandler(t, f)
	addPVE(t, h, "pve1")
	c := only(t, h)
	ctx := context.Background()
	c.poll(ctx)
	id := "pve-" + c.rec.ID
	for _, tc := range []struct{ cap, want string }{
		{id + "-qemu-100/start", "qemu/pve1/100/start"}, {id + "-qemu-100/shutdown", "qemu/pve1/100/shutdown"},
		{id + "-lxc-200/stop", "lxc/pve1/200/stop"}, {id + "-lxc-200/reboot", "lxc/pve1/200/reboot"},
	} {
		if err := h.Command(ctx, tc.cap, "press", nil); err != nil {
			t.Errorf("%s: %v", tc.cap, err)
		}
		if got := f.powered[len(f.powered)-1]; got != tc.want {
			t.Errorf("%s powered %s, want %s", tc.cap, got, tc.want)
		}
	}
	// A command boosts the polling.
	c.mu.Lock()
	boosted := time.Until(c.fastUntil) > 0
	c.mu.Unlock()
	if !boosted {
		t.Error("no fast polling after a command")
	}
	if len(c.kick) != 1 {
		t.Error("no poll requested after a command")
	}
	// Errors.
	var perr *pluginsdk.Error
	if err := h.Command(ctx, id+"-qemu-100/start", "turn_on", nil); !errors.As(err, &perr) || perr.Code != codeInvalidArgs {
		t.Errorf("wrong command: %v", err)
	}
	if err := h.Command(ctx, "pve-nope/x", "press", nil); !errors.As(err, &perr) || perr.Code != codeUnknownCap {
		t.Errorf("unknown cap: %v", err)
	}
	if err := h.Command(ctx, id+"-n-pve1/online", "press", nil); !errors.As(err, &perr) || perr.Code != codeUnknownCap {
		t.Errorf("sensor cap: %v", err)
	}
	f.powerErr = &apiError{Status: 403, Msg: "Permission check failed (/vms/100, VM.PowerMgmt)"}
	if err := h.Command(ctx, id+"-qemu-100/start", "press", nil); !errors.As(err, &perr) || perr.Code != codePermission || !strings.Contains(perr.Message, "VM.PowerMgmt") {
		t.Errorf("forbidden: %v", err)
	}
	f.powerErr = &apiError{Status: 500, Msg: "VM 100 already running"}
	if err := h.Command(ctx, id+"-qemu-100/start", "press", nil); !errors.As(err, &perr) || perr.Code != codeAPI || perr.Message != "VM 100 already running" {
		t.Errorf("api error: %v", err)
	}
	f.powerErr = &apiError{Status: 401}
	if err := h.Command(ctx, id+"-qemu-100/start", "press", nil); !errors.As(err, &perr) || perr.Code != codeAuthFailed {
		t.Errorf("unauthorized: %v", err)
	}
	_ = sink
}

func TestAddErrors(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t)}
	h, _ := testHandler(t, f)
	ctx := context.Background()
	add := func(body string) error {
		_, err := h.Action(ctx, "add", json.RawMessage(body))
		return err
	}
	code := func(err error) string {
		var pe *pluginsdk.Error
		if errors.As(err, &pe) {
			return pe.Code
		}
		return fmt.Sprint(err)
	}
	good := fmt.Sprintf(`"token_id":%q,"secret":%q`, testToken, testSecret)
	for body, want := range map[string]string{
		`{"url":"","` + strings.TrimPrefix(good, `"`) + `}`:                    codeInvalidURL,
		`{"url":"http://pve1",` + good + `}`:                                   codeInvalidURL,
		`{"url":"pve1","token_id":"nope","secret":"x"}`:                        codeInvalidToken,
		`{"url":"pve1","token_id":"` + testToken + `","secret":""}`:            codeInvalidToken,
		`{"url":"pve1",` + good + `,"fingerprint":"zz"}`:                       codeInvalidFP,
		`{"url":"pve1",` + good + `,"name":"a\u0007"}`:                         codeInvalidArgs,
		`{"url":"pve1",` + good + `,"name":"` + strings.Repeat("ü", 65) + `"}`: codeInvalidArgs,
		`{"url":"pve1",` + good + `,"extra":1}`:                                codeInvalidArgs,
		`not json`:                                                             codeInvalidArgs,
	} {
		if got := code(add(body)); got != want {
			t.Errorf("%s: code %s, want %s", body, got, want)
		}
	}
	for err, want := range map[error]string{
		&apiError{Status: 401}:                codeAuthFailed,
		&apiError{Status: 403}:                codePermission,
		errCertChanged:                        codeCertChanged,
		errNotProxmox:                         codeNotProxmox,
		errors.New("connection refused"):      codeUnreachable,
		context.DeadlineExceeded:              codeUnreachable,
		fmt.Errorf("tls: %w", errCertChanged): codeCertChanged,
	} {
		f.set(nil, err)
		if got := code(add(`{"url":"pve1",` + good + `}`)); got != want {
			t.Errorf("%v: code %s, want %s", err, got, want)
		}
	}
	if len(h.clusters) != 0 {
		t.Error("a failed add registered a connection")
	}
	// Duplicate (same address spelled differently).
	f.set(fixtureResources(t), nil)
	addPVE(t, h, "pve1")
	if got := code(add(`{"url":"https://PVE1:8006/",` + good + `}`)); got != codeDuplicate {
		t.Errorf("duplicate: %s", got)
	}
	// Name: given wins, cluster name otherwise, host as the last resort.
	f.name = ""
	out := addPVE(t, h, "pve2")
	if out["name"] != "pve2" {
		t.Errorf("name %v", out["name"])
	}
	raw, _ := h.Action(ctx, "add", json.RawMessage(`{"url":"pve3",`+good+`,"name":"  Keller  "}`))
	if !strings.Contains(string(raw), `"Keller"`) {
		t.Errorf("%s", raw)
	}
}

func TestAddPinsFingerprint(t *testing.T) {
	var got record
	f := &fakeAPI{res: fixtureResources(t)}
	h, _ := testHandler(t, f)
	h.newAPI = func(r record) api { got = r; return f }
	fp := strings.Repeat("ab", 32)
	body := fmt.Sprintf(`{"url":"pve1","token_id":%q,"secret":%q,"fingerprint":%q}`, testToken, testSecret, fp)
	if _, err := h.Action(context.Background(), "add", json.RawMessage(body)); err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSuffix(strings.Repeat("AB:", 32), ":")
	if got.Fingerprint != want {
		t.Errorf("pinned %q", got.Fingerprint)
	}
	recs, _, _ := store{h.dataDir}.load()
	if len(recs) != 1 || recs[0].Fingerprint != want {
		t.Errorf("stored %+v", recs)
	}
}

func TestListRemoveAndPersistence(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t), name: "zeta"}
	h, sink := testHandler(t, f)
	addPVE(t, h, "b.lan")
	f.name = "Alpha"
	addPVE(t, h, "a.lan")
	f.name = "mid"
	addPVE(t, h, "c.lan")
	ctx := context.Background()
	for _, c := range h.clusters {
		c.poll(ctx)
	}
	raw, err := h.Action(ctx, "list", nil)
	if err != nil {
		t.Fatal(err)
	}
	var l struct{ Clusters []clusterView }
	json.Unmarshal(raw, &l)
	var names []string
	for _, c := range l.Clusters {
		names = append(names, c.Name)
		if c.Status != "ok" || c.Nodes != 2 || c.Guests != 2 || c.Storages != 2 || c.TokenID != testToken || c.Pinned {
			t.Errorf("view %+v", c)
		}
	}
	if strings.Join(names, ",") != "Alpha,mid,zeta" {
		t.Errorf("order %v", names)
	}
	// The list never contains the secret.
	if strings.Contains(string(raw), testSecret) || strings.Contains(strings.ToLower(string(raw)), "secret") {
		t.Errorf("list leaks the secret: %s", raw)
	}
	// Persistence: a new handler on the same directory brings the connections back.
	h2 := &handler{dataDir: h.dataDir, locale: "en", manual: true, newAPI: func(record) api { return f }}
	if err := h2.start(ctx, newSink(), nil); err != nil {
		t.Fatal(err)
	}
	if len(h2.clusters) != 3 {
		t.Errorf("%d connections after restart", len(h2.clusters))
	}
	// Remove one: its devices go, the file shrinks.
	id := l.Clusters[0].ID
	if _, err := h.Action(ctx, "remove", json.RawMessage(`{"id":"`+id+`"}`)); err != nil {
		t.Fatal(err)
	}
	removed := 0
	for _, r := range sink.removed {
		if strings.HasPrefix(r, "pve-"+id+"-") {
			removed++
		}
	}
	if removed != 6 {
		t.Errorf("%d devices removed with the connection", removed)
	}
	recs, _, _ := store{h.dataDir}.load()
	if len(recs) != 2 || len(h.clusters) != 2 {
		t.Errorf("%d stored, %d running", len(recs), len(h.clusters))
	}
	var pe *pluginsdk.Error
	if _, err := h.Action(ctx, "remove", json.RawMessage(`{"id":"`+id+`"}`)); !errors.As(err, &pe) || pe.Code != codeUnknownCluster {
		t.Errorf("remove twice: %v", err)
	}
	if _, err := h.Action(ctx, "remove", json.RawMessage(`{}`)); !errors.As(err, &pe) || pe.Code != codeInvalidArgs {
		t.Errorf("remove without id: %v", err)
	}
	if _, err := h.Action(ctx, "frobnicate", nil); !errors.As(err, &pe) || pe.Code != codeUnknownAction {
		t.Errorf("unknown action: %v", err)
	}
}

func TestListStatusStates(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t)}
	h, _ := testHandler(t, f)
	addPVE(t, h, "pve1")
	c := only(t, h)
	view := func() clusterView {
		raw, _ := h.Action(context.Background(), "list", nil)
		var l struct{ Clusters []clusterView }
		json.Unmarshal(raw, &l)
		return l.Clusters[0]
	}
	if v := view(); v.Status != "pending" {
		t.Errorf("before the first poll: %+v", v)
	}
	f.set(nil, &apiError{Status: 403})
	c.poll(context.Background())
	if v := view(); v.Status != "error" || v.Error != codePermission {
		t.Errorf("failing: %+v", v)
	}
}

func TestProbeAction(t *testing.T) {
	f := &fakeAPI{}
	h, _ := testHandler(t, f)
	var asked *url.URL
	h.probe = func(_ context.Context, u *url.URL) (certInfo, error) {
		asked = u
		return certInfo{Fingerprint: "AA", Trusted: false, Subject: "CN=pve", NotAfter: "2030-01-01T00:00:00Z"}, nil
	}
	raw, err := h.Action(context.Background(), "probe", json.RawMessage(`{"url":"PVE.lan"}`))
	if err != nil || asked.String() != "https://pve.lan:8006" {
		t.Fatalf("%v %v", asked, err)
	}
	var out struct {
		URL         string
		Certificate certInfo
	}
	json.Unmarshal(raw, &out)
	if out.URL != "https://pve.lan:8006" || out.Certificate.Fingerprint != "AA" || out.Certificate.Trusted {
		t.Errorf("%s", raw)
	}
	var pe *pluginsdk.Error
	if _, err := h.Action(context.Background(), "probe", json.RawMessage(`{"url":"http://x"}`)); !errors.As(err, &pe) || pe.Code != codeInvalidURL {
		t.Errorf("%v", err)
	}
	h.probe = func(context.Context, *url.URL) (certInfo, error) { return certInfo{}, errors.New("connection refused") }
	if _, err := h.Action(context.Background(), "probe", json.RawMessage(`{"url":"pve"}`)); !errors.As(err, &pe) || pe.Code != codeUnreachable {
		t.Errorf("%v", err)
	}
	// The real probe against a closed port is "unreachable" too.
	h.probe = nil
	if _, err := h.Action(context.Background(), "probe", json.RawMessage(`{"url":"127.0.0.1:1"}`)); !errors.As(err, &pe) || pe.Code != codeUnreachable {
		t.Errorf("%v", err)
	}
}

func TestSecretNeverLeaks(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t)}
	h, sink := testHandler(t, f)
	ctx := context.Background()
	var results []string
	collect := func(raw json.RawMessage, err error) {
		results = append(results, string(raw))
		if err != nil {
			results = append(results, err.Error())
			var pe *pluginsdk.Error
			if errors.As(err, &pe) {
				results = append(results, pe.Message)
			}
		}
	}
	good := fmt.Sprintf(`"token_id":%q,"secret":%q`, testToken, testSecret)
	collect(h.Action(ctx, "add", json.RawMessage(`{"url":"pve1",`+good+`}`)))
	collect(h.Action(ctx, "add", json.RawMessage(`{"url":"pve1",`+good+`}`)))                   // duplicate
	collect(h.Action(ctx, "add", json.RawMessage(`{"url":"pve2",`+good+`,"fingerprint":"x"}`))) // invalid fingerprint
	f.set(nil, &apiError{Status: 500, Msg: "oops"})
	collect(h.Action(ctx, "add", json.RawMessage(`{"url":"pve3",`+good+`}`)))
	collect(h.Action(ctx, "list", nil))
	c := only(t, h)
	f.set(fixtureResources(t), nil)
	c.poll(ctx)
	f.set(nil, errors.New("boom"))
	c.poll(ctx)
	f.powerErr = &apiError{Status: 500, Msg: "bad"}
	collect(nil, h.Command(ctx, "pve-"+c.rec.ID+"-qemu-100/start", "press", nil))
	all := strings.Join(results, "\n") + strings.Join(sink.logs, "\n")
	for _, s := range sink.devices {
		b, _ := json.Marshal(s)
		all += string(b)
	}
	for _, s := range sink.states {
		b, _ := json.Marshal(s.value)
		all += string(b) + s.reason
	}
	if strings.Contains(all, testSecret) {
		t.Error("the token secret appears in a result, log, device or state")
	}
}

func TestSecretOnlyInStoreFile(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t)}
	h, _ := testHandler(t, f)
	addPVE(t, h, "pve1")
	entries, _ := os.ReadDir(h.dataDir)
	if len(entries) != 1 || entries[0].Name() != storeFile {
		t.Fatalf("data dir: %v", entries)
	}
	info, _ := os.Stat(filepath.Join(h.dataDir, storeFile))
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode())
	}
}

func TestSaveFailureKeepsState(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t)}
	h, _ := testHandler(t, f)
	h.dataDir = filepath.Join(t.TempDir(), "file")
	os.WriteFile(h.dataDir, []byte("x"), 0o600) // a file where the directory should be
	good := fmt.Sprintf(`"token_id":%q,"secret":%q`, testToken, testSecret)
	_, err := h.Action(context.Background(), "add", json.RawMessage(`{"url":"pve1",`+good+`}`))
	var pe *pluginsdk.Error
	if !errors.As(err, &pe) || pe.Code != codeStore {
		t.Errorf("%v", err)
	}
	if len(h.clusters) != 0 {
		t.Error("connection registered although saving failed")
	}
}

func TestConfig(t *testing.T) {
	for in, want := range map[string]int{``: 30, `{}`: 30, `{"poll_seconds":10}`: 10, `{"poll_seconds":3600}`: 3600} {
		if got, err := parseConfig(json.RawMessage(in)); err != nil || got != want {
			t.Errorf("%q -> %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{`{"poll_seconds":9}`, `{"poll_seconds":3601}`, `[1]`, `{"poll_seconds":"x"}`} {
		if _, err := parseConfig(json.RawMessage(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	h, sink := testHandler(t, &fakeAPI{})
	if h.pollEvery() != 30*time.Second {
		t.Error(h.pollEvery())
	}
	if err := h.ConfigChanged(context.Background(), json.RawMessage(`{"poll_seconds":60}`)); err != nil || h.pollEvery() != time.Minute {
		t.Errorf("%v %v", err, h.pollEvery())
	}
	if err := h.ConfigChanged(context.Background(), json.RawMessage(`{"poll_seconds":1}`)); err == nil || h.pollEvery() != time.Minute {
		t.Error("an invalid configuration must be rejected and the old one kept")
	}
	// An invalid start configuration is logged and defaults apply.
	h2 := &handler{dataDir: t.TempDir(), manual: true}
	if err := h2.start(context.Background(), sink, json.RawMessage(`{"poll_seconds":1}`)); err != nil || h2.pollEvery() != 30*time.Second {
		t.Errorf("%v", err)
	}
	if len(sink.logged("warn")) != 1 {
		t.Errorf("%v", sink.logs)
	}
}

// The real polling loop: starts, reports, boosts after a command and ends
// with the context.
func TestLoopRuns(t *testing.T) {
	f := &fakeAPI{res: fixtureResources(t)}
	sink := newSink()
	ctx, cancel := context.WithCancel(context.Background())
	h := &handler{dataDir: t.TempDir(), locale: "de", newAPI: func(record) api { return f }}
	if err := h.start(ctx, sink, nil); err != nil {
		t.Fatal(err)
	}
	addPVE(t, h, "pve1")
	c := only(t, h)
	deadline := time.Now().Add(5 * time.Second)
	for {
		sink.mu.Lock()
		n := len(sink.devices)
		sink.mu.Unlock()
		if n == 6 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d devices after 5 s", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A poll request triggers a new fetch.
	f.set(nil, errors.New("down"))
	c.wake()
	for sink.state("pve-"+c.rec.ID+"-qemu-100/cpu").avail != pluginsdk.Unavailable {
		if time.Now().After(deadline) {
			t.Fatal("the kick did not poll")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the loop did not end with the context")
	}
}

func TestSnapshotUnsupported(t *testing.T) {
	h, _ := testHandler(t, &fakeAPI{})
	if _, _, err := h.Snapshot(context.Background(), "x"); err == nil {
		t.Error("snapshot")
	}
}
