package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const testSecret = "11111111-2222-3333-4444-555555555555"
const testToken = "homesphere@pve!ro"

// pveServer is a fake Proxmox VE API over TLS (self-signed certificate of
// httptest). It records the requests it saw.
type pveServer struct {
	*httptest.Server
	mu    sync.Mutex
	seen  []string // "METHOD path"
	auth  []string
	reply func(w http.ResponseWriter, r *http.Request) bool // return true if handled
}

func newPVE(t *testing.T) *pveServer {
	t.Helper()
	p := &pveServer{}
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.seen = append(p.seen, r.Method+" "+r.URL.Path)
		p.auth = append(p.auth, r.Header.Get("Authorization"))
		reply := p.reply
		p.mu.Unlock()
		if reply != nil && reply(w, r) {
			return
		}
		switch r.URL.Path {
		case "/api2/json/version":
			w.Write([]byte(`{"data":{"version":"8.2.4","release":"8.2"}}`))
		case "/api2/json/nodes/pve1/version":
			w.Write([]byte(`{"data":{"version":"8.2.4","release":"8.2","repoid":"abc"}}`))
		case "/api2/json/cluster/status":
			w.Write([]byte(`{"data":[{"type":"cluster","name":"homelab"},{"type":"node","name":"pve1"}]}`))
		case "/api2/json/cluster/resources":
			w.Write([]byte(resourcesJSON))
		default:
			if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/status/") {
				w.Write([]byte(`{"data":"UPID:pve1:0001:0002:0003:qmstart:100:user@pve!ro:"}`))
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *pveServer) base(t *testing.T) *url.URL {
	t.Helper()
	u, err := normalizeURL(p.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (p *pveServer) fingerprint() string { return fingerprintOf(p.Certificate().Raw) }

func (p *pveServer) roots() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(p.Certificate())
	return pool
}

func TestClientPinned(t *testing.T) {
	p := newPVE(t)
	c := newClient(p.base(t), testToken, testSecret, p.fingerprint(), nil)
	v, err := c.Version(context.Background())
	if err != nil || v != "8.2.4" {
		t.Fatalf("version = %q, %v", v, err)
	}
	if got := p.auth[0]; got != "PVEAPIToken="+testToken+"="+testSecret {
		t.Errorf("Authorization = %q", got)
	}
	if nv, err := c.NodeVersion(context.Background(), "pve1"); err != nil || nv != "8.2.4" {
		t.Errorf("node version = %q, %v", nv, err)
	}
	if _, err := c.NodeVersion(context.Background(), "../x"); err == nil {
		t.Error("invalid node name accepted")
	}
	name, err := c.ClusterName(context.Background())
	if err != nil || name != "homelab" {
		t.Errorf("cluster name = %q, %v", name, err)
	}
	res, err := c.Resources(context.Background())
	if err != nil || len(res) != 9 {
		t.Errorf("resources = %d, %v", len(res), err)
	}
}

func TestClientCertificate(t *testing.T) {
	p := newPVE(t)
	ctx := context.Background()
	// Self-signed without a pin: not trusted.
	_, err := newClient(p.base(t), testToken, testSecret, "", nil).Version(ctx)
	if codeOf(err) != codeCertUntrusted {
		t.Errorf("unpinned: code %q, err %v", codeOf(err), err)
	}
	// A different pin: the certificate changed.
	other := strings.Repeat("AA:", 31) + "AA"
	_, err = newClient(p.base(t), testToken, testSecret, other, nil).Version(ctx)
	if codeOf(err) != codeCertChanged {
		t.Errorf("wrong pin: code %q, err %v", codeOf(err), err)
	}
	if len(p.seen) != 0 {
		t.Errorf("a request reached the server despite the failed certificate check: %v", p.seen)
	}
	// Verified through the roots: no pin needed.
	_, err = newClient(p.base(t), testToken, testSecret, "", p.roots()).Version(ctx)
	if err != nil {
		t.Errorf("verified roots: %v", err)
	}
}

func TestClientErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"unauthorized", 401, `{"data":null}`, codeAuthFailed},
		{"forbidden", 403, `{"data":null,"message":"Permission check failed (/vms/100, VM.PowerMgmt)"}`, codePermission},
		{"not found", 404, `not found`, codeNotProxmox},
		{"server error", 500, `{"data":null,"message":"VM 100 already running"}`, codeAPI},
		{"html with 200", 200, `<html>login</html>`, codeNotProxmox},
		{"no data member", 200, `{"foo":1}`, codeNotProxmox},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPVE(t)
			p.reply = func(w http.ResponseWriter, r *http.Request) bool {
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
				return true
			}
			c := newClient(p.base(t), testToken, testSecret, p.fingerprint(), nil)
			_, err := c.Resources(context.Background())
			if got := codeOf(err); got != tc.want {
				t.Errorf("code = %q, want %q (%v)", got, tc.want, err)
			}
		})
	}
}

func TestClientNoRedirectAndNoSecretInErrors(t *testing.T) {
	p := newPVE(t)
	p.reply = func(w http.ResponseWriter, r *http.Request) bool {
		// The server echoes the secret in its message: it must not leak.
		if r.URL.Path == "/api2/json/cluster/resources" {
			w.WriteHeader(500)
			w.Write([]byte(`{"message":"bad token ` + testSecret + `\nnext line"}`))
			return true
		}
		http.Redirect(w, r, "https://elsewhere.invalid/", http.StatusFound)
		return true
	}
	c := newClient(p.base(t), testToken, testSecret, p.fingerprint(), nil)
	_, err := c.Version(context.Background())
	if codeOf(err) != codeAPI {
		t.Errorf("redirect: code %q, err %v", codeOf(err), err)
	}
	_, err = c.Resources(context.Background())
	if err == nil || strings.Contains(err.Error(), testSecret) || strings.Contains(err.Error(), "\n") {
		t.Errorf("error leaks the secret or has a newline: %v", err)
	}
}

func TestClientBodyLimit(t *testing.T) {
	p := newPVE(t)
	p.reply = func(w http.ResponseWriter, r *http.Request) bool {
		w.Write([]byte(`{"data":"`))
		chunk := strings.Repeat("a", 1<<20)
		for i := 0; i < 9; i++ {
			w.Write([]byte(chunk))
		}
		w.Write([]byte(`"}`))
		return true
	}
	_, err := newClient(p.base(t), testToken, testSecret, p.fingerprint(), nil).Version(context.Background())
	if codeOf(err) != codeNotProxmox {
		t.Errorf("code = %q, err %v", codeOf(err), err)
	}
}

func TestClientUnreachable(t *testing.T) {
	p := newPVE(t)
	base := p.base(t)
	fp := p.fingerprint()
	p.Close()
	_, err := newClient(base, testToken, testSecret, fp, nil).Version(context.Background())
	if codeOf(err) != codeUnreachable {
		t.Errorf("code = %q, err %v", codeOf(err), err)
	}
}

func TestPower(t *testing.T) {
	p := newPVE(t)
	c := newClient(p.base(t), testToken, testSecret, p.fingerprint(), nil)
	ctx := context.Background()
	for _, a := range []string{"start", "shutdown", "stop", "reboot"} {
		if err := c.Power(ctx, "qemu", "pve1", 100, a); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	if err := c.Power(ctx, "lxc", "pve1", 200, "start"); err != nil {
		t.Error(err)
	}
	want := []string{"POST /api2/json/nodes/pve1/qemu/100/status/start", "POST /api2/json/nodes/pve1/qemu/100/status/shutdown",
		"POST /api2/json/nodes/pve1/qemu/100/status/stop", "POST /api2/json/nodes/pve1/qemu/100/status/reboot",
		"POST /api2/json/nodes/pve1/lxc/200/status/start"}
	if strings.Join(p.seen, "|") != strings.Join(want, "|") {
		t.Errorf("requests = %v", p.seen)
	}
	// Invalid requests never reach the server.
	n := len(p.seen)
	for _, bad := range []struct {
		kind, node string
		vmid       int
		action     string
	}{{"vm", "pve1", 100, "start"}, {"qemu", "../x", 100, "start"}, {"qemu", "pve1", 0, "start"}, {"qemu", "pve1", 100, "delete"}, {"qemu", "pve1/x", 100, "stop"}} {
		if err := c.Power(ctx, bad.kind, bad.node, bad.vmid, bad.action); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if len(p.seen) != n {
		t.Error("an invalid power request was sent")
	}
}

func TestFlexNum(t *testing.T) {
	var r []resource
	if err := json.Unmarshal([]byte(`[{"vmid":"101","cpu":0.5,"mem":"1024","maxmem":null,"uptime":"x","template":1}]`), &r); err != nil {
		t.Fatal(err)
	}
	if r[0].VMID != 101 || r[0].CPU != 0.5 || r[0].Mem != 1024 || r[0].MaxMem != 0 || r[0].Uptime != 0 || r[0].Template != 1 {
		t.Errorf("%+v", r[0])
	}
}

func TestNormalizeURL(t *testing.T) {
	cases := map[string]string{
		"pve":                          "https://pve:8006",
		"PVE.local":                    "https://pve.local:8006",
		"pve.local:8007":               "https://pve.local:8007",
		"https://10.0.0.5:8006/":       "https://10.0.0.5:8006",
		"https://[fe80::1]:8006":       "https://[fe80::1]:8006",
		"  https://pve.lan  ":          "https://pve.lan:8006",
		"https://pve.lan:8006":         "https://pve.lan:8006",
		"https://my_host.example.org/": "https://my_host.example.org:8006",
	}
	for in, want := range cases {
		u, err := normalizeURL(in)
		if err != nil || u.String() != want {
			t.Errorf("%q -> %v, %v; want %s", in, u, err, want)
		}
	}
	for _, bad := range []string{"", "http://pve:8006", "ftp://pve", "https://user:pw@pve", "https://pve/api", "https://pve?x=1", "https://pve:0", "https://pve:99999", "https://pve:abc",
		"https://-bad.host", "https://a b", "https://pve#x", strings.Repeat("a", 301)} {
		if u, err := normalizeURL(bad); err == nil {
			t.Errorf("%q accepted as %v", bad, u)
		}
	}
}

func TestValidTokenAndSecret(t *testing.T) {
	for _, ok := range []string{"root@pam!homesphere", "homesphere@pve!ro", "a.b@my-realm!tok_en"} {
		if !validTokenID(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "root@pam", "root!x", "root@pam!", "@pam!x", "root@pam!a b", "root@pam!x=y", "root@pam!x\n"} {
		if validTokenID(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	if !validSecret(testSecret) || validSecret("") || validSecret("a b") || validSecret("a\x00") || validSecret(strings.Repeat("a", 201)) {
		t.Error("validSecret")
	}
}

func TestFingerprint(t *testing.T) {
	hex := strings.Repeat("ab", 32)
	want := strings.TrimSuffix(strings.Repeat("AB:", 32), ":")
	got, ok := normalizeFingerprint(hex)
	if !ok || got != want {
		t.Errorf("%q, %v", got, ok)
	}
	if got, ok = normalizeFingerprint(strings.ToLower(want)); !ok || got != want {
		t.Errorf("%q, %v", got, ok)
	}
	for _, bad := range []string{"", "abc", strings.Repeat("zz", 32), want + ":AA", hex[:62]} {
		if _, ok := normalizeFingerprint(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestProbeCert(t *testing.T) {
	p := newPVE(t)
	ctx := context.Background()
	info, err := probeCert(ctx, p.base(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if info.Trusted || info.Fingerprint != p.fingerprint() || info.NotAfter == "" {
		t.Errorf("%+v", info)
	}
	if len(p.seen) != 0 {
		t.Errorf("the probe sent a request: %v", p.seen)
	}
	// Trusted when the roots contain the certificate (httptest's one is for example.com / 127.0.0.1).
	info, err = probeCert(ctx, p.base(t), p.roots())
	if err != nil || !info.Trusted {
		t.Errorf("with roots: %+v, %v", info, err)
	}
	p.Close()
	if _, err := probeCert(ctx, p.base(t), nil); codeOf(err) != codeUnreachable {
		t.Errorf("closed server: %v", err)
	}
}

func TestCodeOfGenericError(t *testing.T) {
	if codeOf(nil) != "" {
		t.Error("nil")
	}
}
