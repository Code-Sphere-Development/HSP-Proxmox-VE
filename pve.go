package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Limits of the Proxmox VE client.
const (
	requestTimeout = 15 * time.Second
	maxBody        = 8 << 20 // bytes read from one response
	maxMessage     = 200     // characters of a server message kept in an error
	defaultPort    = "8006"
)

// Error codes of the plugin. The page translates "proxmox.err.<code>".
const (
	codeInvalidArgs    = "invalid_args"
	codeInvalidURL     = "invalid_url"
	codeInvalidToken   = "invalid_token"
	codeInvalidFP      = "invalid_fingerprint"
	codeDuplicate      = "duplicate"
	codeUnknownCluster = "unknown_cluster"
	codeUnreachable    = "unreachable"
	codeCertUntrusted  = "certificate_untrusted"
	codeCertChanged    = "certificate_changed"
	codeAuthFailed     = "auth_failed"
	codePermission     = "permission_denied"
	codeNotProxmox     = "not_proxmox"
	codeAPI            = "api_error"
	codeStore          = "store_failed"
	codeUnknownAction  = "unknown_action"
	codeUnknownCap     = "unknown_capability"
)

// errorCodes lists every code the plugin returns (tested against the texts).
var errorCodes = []string{codeInvalidArgs, codeInvalidURL, codeInvalidToken, codeInvalidFP, codeDuplicate, codeUnknownCluster,
	codeUnreachable, codeCertUntrusted, codeCertChanged, codeAuthFailed, codePermission, codeNotProxmox, codeAPI, codeStore}

// apiError is an error answer of the Proxmox API.
type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string {
	if e.Msg == "" {
		return fmt.Sprintf("Proxmox API answered HTTP %d", e.Status)
	}
	return fmt.Sprintf("Proxmox API answered HTTP %d: %s", e.Status, e.Msg)
}

// errCertChanged is returned when the pinned certificate is not presented.
var errCertChanged = errors.New("the server certificate differs from the trusted one")

// errNotProxmox is returned for answers that are not Proxmox VE API JSON.
var errNotProxmox = errors.New("the answer is not from the Proxmox VE API")

// codeOf maps an error from the client to a plugin error code.
func codeOf(err error) string {
	var ae *apiError
	var ua x509.UnknownAuthorityError
	var ci x509.CertificateInvalidError
	var hn x509.HostnameError
	var ne net.Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errCertChanged):
		return codeCertChanged
	case errors.As(err, &ua), errors.As(err, &ci), errors.As(err, &hn):
		return codeCertUntrusted
	case errors.Is(err, errNotProxmox):
		return codeNotProxmox
	case errors.As(err, &ae):
		switch {
		case ae.Status == http.StatusUnauthorized:
			return codeAuthFailed
		case ae.Status == http.StatusForbidden:
			return codePermission
		case ae.Status == http.StatusNotFound:
			return codeNotProxmox
		}
		return codeAPI
	case errors.As(err, &ne), errors.Is(err, context.DeadlineExceeded):
		return codeUnreachable
	}
	if strings.Contains(err.Error(), "certificate") {
		return codeCertUntrusted
	}
	return codeUnreachable
}

// api is what the plugin needs from a Proxmox VE connection (a seam for tests).
type api interface {
	Version(ctx context.Context) (string, error)
	NodeVersion(ctx context.Context, node string) (string, error)
	ClusterName(ctx context.Context) (string, error)
	Resources(ctx context.Context) ([]resource, error)
	Power(ctx context.Context, kind, node string, vmid int, action string) error
}

// client talks to one Proxmox VE API with an API token.
type client struct {
	base   *url.URL
	auth   string // "PVEAPIToken=user@realm!id=secret"; never logged
	secret string
	http   *http.Client
}

// newClient builds a client for base (https://host:port). With a fingerprint
// the server's certificate must be exactly that one (pin) and nothing else is
// checked; without, the certificate must verify against roots (nil: the
// system's).
func newClient(base *url.URL, tokenID, secret, fingerprint string, roots *x509.CertPool) *client {
	return &client{
		base: base, secret: secret,
		auth: "PVEAPIToken=" + tokenID + "=" + secret,
		http: &http.Client{
			Timeout: requestTimeout,
			Transport: &http.Transport{
				Proxy:                 nil, // credentials go straight to the host
				TLSClientConfig:       tlsConfig(base.Hostname(), fingerprint, roots),
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: requestTimeout,
				MaxIdleConns:          2,
				IdleConnTimeout:       60 * time.Second,
			},
			// A redirect would carry the token to another place.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func tlsConfig(host, fingerprint string, roots *x509.CertPool) *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: host}
	if fingerprint != "" {
		cfg.InsecureSkipVerify = true // replaced by the pin below
		cfg.VerifyPeerCertificate = func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 || fingerprintOf(raw[0]) != fingerprint {
				return errCertChanged
			}
			return nil
		}
	}
	return cfg
}

// fingerprintOf is the SHA-256 fingerprint of a DER certificate in the form
// Proxmox shows it: upper-case hex pairs separated by colons.
func fingerprintOf(der []byte) string {
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, 32)
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}

var fingerprintRe = regexp.MustCompile(`^[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){31}$`)

// normalizeFingerprint accepts the hex form with or without colons.
func normalizeFingerprint(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) == 64 && !strings.Contains(s, ":") {
		var b strings.Builder
		for i := 0; i < 64; i += 2 {
			if i > 0 {
				b.WriteByte(':')
			}
			b.WriteString(s[i : i+2])
		}
		s = b.String()
	}
	if !fingerprintRe.MatchString(s) {
		return "", false
	}
	return strings.ToUpper(s), true
}

// call performs one request; out (if not nil) receives the "data" member.
func (c *client) call(ctx context.Context, method, path string, out any) error {
	u := *c.base
	u.Path = "/api2/json" + path
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.auth)
	req.Header.Set("Accept", "application/json")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return c.scrub(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return c.scrub(err)
	}
	if len(body) > maxBody {
		return errNotProxmox
	}
	if resp.StatusCode != http.StatusOK {
		return &apiError{Status: resp.StatusCode, Msg: c.message(body)}
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Data == nil {
		return errNotProxmox
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return errNotProxmox
	}
	return nil
}

// scrub makes sure the token secret cannot leak through an error text.
func (c *client) scrub(err error) error {
	if c.secret != "" && strings.Contains(err.Error(), c.secret) {
		return errors.New("request failed")
	}
	return err
}

// message extracts a short, printable server message from an error body.
func (c *client) message(body []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	msg := ""
	if json.Unmarshal(body, &e) == nil {
		msg = e.Message
	}
	msg = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, msg)
	msg = strings.TrimSpace(strings.ReplaceAll(msg, c.secret, "***"))
	if r := []rune(msg); len(r) > maxMessage {
		msg = string(r[:maxMessage])
	}
	return msg
}

func (c *client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	if err := c.call(ctx, http.MethodGet, "/version", &v); err != nil {
		return "", err
	}
	if v.Version == "" {
		return "", errNotProxmox
	}
	return v.Version, nil
}

// NodeVersion is the Proxmox VE version of one node ("8.2.4").
func (c *client) NodeVersion(ctx context.Context, node string) (string, error) {
	if !nodeRe.MatchString(node) {
		return "", errors.New("invalid node name")
	}
	var v struct {
		Version string `json:"version"`
	}
	if err := c.call(ctx, http.MethodGet, "/nodes/"+node+"/version", &v); err != nil {
		return "", err
	}
	return v.Version, nil
}

// ClusterName is the name of the cluster, "" for a single node.
func (c *client) ClusterName(ctx context.Context) (string, error) {
	var st []struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if err := c.call(ctx, http.MethodGet, "/cluster/status", &st); err != nil {
		return "", err
	}
	for _, s := range st {
		if s.Type == "cluster" {
			return s.Name, nil
		}
	}
	return "", nil
}

func (c *client) Resources(ctx context.Context) ([]resource, error) {
	var r []resource
	if err := c.call(ctx, http.MethodGet, "/cluster/resources", &r); err != nil {
		return nil, err
	}
	return r, nil
}

var (
	nodeRe   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,62})$`)
	powerSet = map[string]bool{"start": true, "shutdown": true, "stop": true, "reboot": true}
)

// Power starts, shuts down, stops or reboots a VM (kind "qemu") or container
// (kind "lxc"). The answer is a task ID; the plugin does not wait for it.
func (c *client) Power(ctx context.Context, kind, node string, vmid int, action string) error {
	if (kind != "qemu" && kind != "lxc") || !nodeRe.MatchString(node) || vmid < 1 || !powerSet[action] {
		return errors.New("invalid power request")
	}
	return c.call(ctx, http.MethodPost, "/nodes/"+node+"/"+kind+"/"+strconv.Itoa(vmid)+"/status/"+action, nil)
}

// flexNum reads a JSON number or numeric string (Proxmox is not consistent).
type flexNum float64

func (f *flexNum) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(bytes.TrimSpace(b), `"`)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	v, err := strconv.ParseFloat(string(b), 64)
	if err != nil {
		return nil // unusable values count as missing
	}
	*f = flexNum(v)
	return nil
}

// resource is one entry of /cluster/resources.
type resource struct {
	ID       string  `json:"id"`
	Type     string  `json:"type"`
	Node     string  `json:"node"`
	Name     string  `json:"name"`
	Storage  string  `json:"storage"`
	Status   string  `json:"status"`
	Plugin   string  `json:"plugintype"`
	VMID     flexNum `json:"vmid"`
	CPU      flexNum `json:"cpu"`
	MaxCPU   flexNum `json:"maxcpu"`
	Mem      flexNum `json:"mem"`
	MaxMem   flexNum `json:"maxmem"`
	Disk     flexNum `json:"disk"`
	MaxDisk  flexNum `json:"maxdisk"`
	Uptime   flexNum `json:"uptime"`
	Template flexNum `json:"template"`
	Shared   flexNum `json:"shared"`
}

// --- addresses --------------------------------------------------------------

// normalizeURL turns what an administrator typed ("pve", "pve:8006",
// "https://pve.lan:8006/") into the base URL https://host:port.
func normalizeURL(in string) (*url.URL, error) {
	s := strings.TrimSpace(in)
	if s == "" || len(s) > 300 {
		return nil, errors.New("empty or too long")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return nil, errors.New("not an https address")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("only host and port, no path")
	}
	host := u.Hostname()
	if !validHost(host) {
		return nil, errors.New("invalid host")
	}
	port := u.Port()
	if port == "" {
		port = defaultPort
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return nil, errors.New("invalid port")
	}
	hostport := net.JoinHostPort(strings.ToLower(host), port)
	return &url.URL{Scheme: "https", Host: hostport}, nil
}

// validHost accepts an IP address (no zone) or an RFC 1123 style hostname.
func validHost(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return true
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}

var tokenIDRe = regexp.MustCompile(`^[^@!\s:=/]{1,64}@[A-Za-z0-9._-]{1,64}![A-Za-z0-9._-]{1,64}$`)

// validTokenID checks "user@realm!tokenname".
func validTokenID(s string) bool { return tokenIDRe.MatchString(s) }

// validSecret accepts what Proxmox generates (a UUID) and similar printable
// secrets without whitespace.
func validSecret(s string) bool {
	if s == "" || len(s) > 200 {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// --- certificate probe ------------------------------------------------------

// certInfo describes the certificate a server presents.
type certInfo struct {
	Fingerprint string `json:"fingerprint"`
	Trusted     bool   `json:"trusted"` // verifies against the trusted roots
	Subject     string `json:"subject"`
	Issuer      string `json:"issuer"`
	NotAfter    string `json:"not_after"`
}

// probeCert connects to base and reads the certificate, sending no request
// and no credentials (the handshake without verification is the point: the
// administrator is asked to trust the fingerprint).
func probeCert(ctx context.Context, base *url.URL, roots *x509.CertPool) (certInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	d := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 8 * time.Second},
		Config:    &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, ServerName: base.Hostname()},
	}
	conn, err := d.DialContext(ctx, "tcp", base.Host)
	if err != nil {
		return certInfo{}, err
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return certInfo{}, errors.New("the server presented no certificate")
	}
	leaf := certs[0]
	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	_, verr := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, DNSName: base.Hostname()})
	return certInfo{
		Fingerprint: fingerprintOf(leaf.Raw),
		Trusted:     verr == nil,
		Subject:     leaf.Subject.String(),
		Issuer:      leaf.Issuer.String(),
		NotAfter:    leaf.NotAfter.UTC().Format(time.RFC3339),
	}, nil
}
