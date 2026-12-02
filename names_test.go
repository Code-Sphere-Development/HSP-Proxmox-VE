package main

import "testing"

func TestNormalizeLocale(t *testing.T) {
	for in, want := range map[string]string{"de": "de", "DE-de": "de", "en": "en", "en_US": "en", "": "de", "fr": "de"} {
		if got := normalizeLocale(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestNamesBothLanguages(t *testing.T) {
	if len(textDE) != len(textEN) {
		t.Errorf("de has %d names, en %d", len(textDE), len(textEN))
	}
	for k, v := range textDE {
		if v == "" || textEN[k] == "" {
			t.Errorf("key %s: de %q, en %q", k, v, textEN[k])
		}
	}
	for _, code := range []string{codeUnreachable, codeCertUntrusted, codeCertChanged, codeAuthFailed, codePermission, codeNotProxmox, codeAPI} {
		if text("de", "reason."+code) == "" || text("en", "reason."+code) == "" {
			t.Errorf("no availability reason for %s", code)
		}
	}
	if text("en", "start") != "Start" || text("de", "reboot") != "Neustarten" || text("xx", "state") != "Zustand" {
		t.Error("names follow the system language")
	}
}
