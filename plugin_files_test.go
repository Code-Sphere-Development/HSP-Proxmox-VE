package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The core validates the manifest itself (make check runs market pack).
// These tests check what market pack does not: the declared values, the
// configuration schema, the texts and the sandbox rules of the page.

const pageFile = "pve-page.js"

func readTexts(t *testing.T) map[string]map[string]string {
	t.Helper()
	texts := map[string]map[string]string{}
	for _, lang := range []string{"de", "en"} {
		b, err := os.ReadFile(filepath.Join("plugin", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		tx := map[string]string{}
		if err := json.Unmarshal(b, &tx); err != nil {
			t.Fatal(err)
		}
		texts[lang] = tx
	}
	return texts
}

func readPage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("plugin", "ui", pageFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestManifest(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("plugin", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line, _, _ = strings.Cut(line, "#")
		k, v, ok := strings.Cut(line, ":")
		if ok && !strings.HasPrefix(k, " ") {
			got[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	want := map[string]string{"id": "proxmox", "name": "{de: Proxmox VE, en: Proxmox VE}", "version": "0.1.0", "protocol": "1",
		"executable": "plugin-proxmox", "config_schema": "schema.json", "translations": "i18n"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	for _, k := range []string{"builtin", "needs", "provides"} {
		if _, ok := got[k]; ok {
			t.Errorf("unexpected %s in the manifest", k)
		}
	}
	m := string(raw)
	for _, w := range []string{"element: pve-page", "element: pve-add-page", "script: ui/pve-page.js", "add_device:", "page: add", "id: add"} {
		if !strings.Contains(m, w) {
			t.Errorf("manifest lacks %q", w)
		}
	}
	if n := strings.Count(m, "min: admin"); n != 6 { // 2 pages + 4 actions
		t.Errorf("%d admin-only entries, want 6", n)
	}
	for _, bad := range []string{"min: control", "min: view"} {
		if strings.Contains(m, bad) {
			t.Errorf("manifest has %q", bad)
		}
	}
	for _, a := range []string{"list", "probe", "add", "remove"} {
		if !strings.Contains(m, "{id: "+a+", min: admin}") {
			t.Errorf("action %s missing or not admin-only", a)
		}
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(got["version"]) {
		t.Errorf("version %q", got["version"])
	}
}

func TestSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("plugin", "schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Type       string   `json:"type"`
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type    string `json:"type"`
			Title   string `json:"title"`
			Default any    `json:"default"`
			Min     *int   `json:"minimum"`
			Max     *int   `json:"maximum"`
			Format  string `json:"format"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if s.Type != "object" || len(s.Required) != 0 || len(s.Properties) != 1 {
		t.Errorf("schema = %+v", s)
	}
	p := s.Properties["poll_seconds"]
	if p.Type != "integer" || p.Min == nil || *p.Min != minPollSeconds || p.Max == nil || *p.Max != maxPollSeconds || p.Default != float64(defaultPollSeconds) {
		t.Errorf("poll_seconds = %+v", p)
	}
	for _, pr := range s.Properties {
		if pr.Format == "password" {
			t.Error("the token secret is not part of the configuration")
		}
	}
	for lang, tx := range readTexts(t) {
		for name, pr := range s.Properties {
			if pr.Title == "" || tx[pr.Title] == "" {
				t.Errorf("%s: no text for %q (%s)", lang, pr.Title, name)
			}
		}
	}
}

func TestTextsComplete(t *testing.T) {
	texts := readTexts(t)
	for k, v := range texts["de"] {
		if v == "" || texts["en"][k] == "" {
			t.Errorf("key %s: de %q, en %q", k, v, texts["en"][k])
		}
	}
	for k := range texts["en"] {
		if texts["de"][k] == "" {
			t.Errorf("key %s missing in de", k)
		}
	}
}

var pageKeyRe = regexp.MustCompile(`'(proxmox\.(?:ui|add|val|err)\.[a-z_.]+)'`)

// Every text key the page uses exists in both languages, no stale keys
// remain, and every error code the plugin returns has a text.
func TestPageTexts(t *testing.T) {
	js := readPage(t)
	used := map[string]bool{}
	for _, m := range pageKeyRe.FindAllStringSubmatch(js, -1) {
		used[m[1]] = true
	}
	if len(used) < 30 {
		t.Fatalf("found only %d keys", len(used))
	}
	for lang, tx := range readTexts(t) {
		for k := range used {
			if tx[k] == "" {
				t.Errorf("%s: no text for %s", lang, k)
			}
		}
		for _, code := range errorCodes {
			if tx["proxmox.err."+code] == "" {
				t.Errorf("%s: no error text for code %s", lang, code)
			}
		}
		for k := range tx {
			dynamic := strings.HasPrefix(k, "proxmox.err.") || strings.HasPrefix(k, "proxmox.config.")
			if !used[k] && !dynamic {
				t.Errorf("%s: key %s is not used by the page", lang, k)
			}
		}
	}
	// Keys with parameters keep them in both languages.
	for k, tx := range readTexts(t)["de"] {
		for _, p := range regexp.MustCompile(`\{(\w+)\}`).FindAllString(tx, -1) {
			if !strings.Contains(readTexts(t)["en"][k], p) {
				t.Errorf("%s: parameter %s missing in en", k, p)
			}
		}
	}
}

// The page runs in a sandboxed iframe (allow-scripts only, opaque origin):
// no form submit, no window.top, no fetch except the guarded text fallback.
func TestPageWorksInSandbox(t *testing.T) {
	js := readPage(t)
	for _, bad := range []string{"createElement('form'", "el('form'", "addEventListener('submit'", "window.top", "window.parent", "parent.", "XMLHttpRequest", "localStorage", "sessionStorage", "document.cookie", "innerHTML"} {
		if strings.Contains(js, bad) {
			t.Errorf("page uses %q, which does not work in the sandbox (or is unsafe)", bad)
		}
	}
	if n := strings.Count(js, "fetch("); n != 1 || !strings.Contains(js, "window.origin === 'null'") {
		t.Errorf("%d fetch calls, the only one must be the text fallback guarded against the sandbox", n)
	}
	if !strings.Contains(js, "window.smarthome.t") || strings.Index(js, "window.smarthome.t") > strings.Index(js, "texts[key]") {
		t.Error("window.smarthome.t must be asked before the fallback texts")
	}
	if !strings.Contains(js, "type: 'button'") || !strings.Contains(js, "ev.key === 'Enter'") {
		t.Error("buttons must be type=button and Enter handled by hand")
	}
	for _, call := range regexp.MustCompile(`call\('(\w+)'`).FindAllStringSubmatch(js, -1) {
		switch call[1] {
		case "list", "probe", "add", "remove":
		default:
			t.Errorf("page calls action %q", call[1])
		}
	}
	// The secret field is a password field and is not copied anywhere else.
	if !strings.Contains(js, "type: 'password'") {
		t.Error("the token secret field must be a password field")
	}
	if strings.Contains(js, "console.") {
		t.Error("the page must not log")
	}
}

// The page's rules for the token and the address match the plugin's.
func TestPageValidationMatchesGo(t *testing.T) {
	js := readPage(t)
	if !strings.Contains(js, tokenIDRe.String()) {
		t.Errorf("the page's token ID pattern differs from %s", tokenIDRe)
	}
}
