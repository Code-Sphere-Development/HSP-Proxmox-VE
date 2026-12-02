package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testRecord(host string) record {
	base, _ := normalizeURL(host)
	return record{ID: clusterID(base), Name: "lab", URL: base.String(), TokenID: testToken, Secret: testSecret,
		Fingerprint: strings.TrimSuffix(strings.Repeat("AB:", 32), ":")}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := store{dir}
	if recs, skipped, err := s.load(); err != nil || len(recs) != 0 || len(skipped) != 0 {
		t.Fatalf("empty: %v %v %v", recs, skipped, err)
	}
	in := []record{testRecord("pve1"), testRecord("pve2:8007")}
	in[1].Fingerprint = ""
	if err := s.save(in); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(s.path())
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", st.Mode(), err)
	}
	out, skipped, err := s.load()
	if err != nil || len(skipped) != 0 || len(out) != 2 || out[0] != in[0] || out[1] != in[1] {
		t.Errorf("round trip: %+v %v %v", out, skipped, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestStoreSkipsInvalid(t *testing.T) {
	dir := t.TempDir()
	good := testRecord("pve1")
	raw := `{"clusters":[
 {"name":"a","url":"http://pve1:8006","token_id":"root@pam!x","secret":"s"},
 {"name":"b","url":"https://pve2:8006","token_id":"bad","secret":"s"},
 {"name":"c","url":"https://pve3:8006","token_id":"root@pam!x","secret":"s","fingerprint":"nope"},
 {"name":"d","url":"https://pve1:8006","token_id":"root@pam!x","secret":"` + testSecret + `"},
 {"name":"dup","url":"https://PVE1","token_id":"root@pam!x","secret":"s"}
]}`
	os.WriteFile(filepath.Join(dir, storeFile), []byte(raw), 0o600)
	recs, skipped, err := store{dir}.load()
	if err != nil || len(recs) != 1 || recs[0].ID != good.ID || recs[0].Name != "d" || len(skipped) != 4 {
		t.Fatalf("%+v %v %v", recs, skipped, err)
	}
	for _, s := range skipped {
		if strings.Contains(s, testSecret) || strings.Contains(s, "pve") {
			t.Errorf("skipped note quotes values: %s", s)
		}
	}
}

func TestStoreErrors(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, storeFile), []byte("{not json"), 0o600)
	if _, _, err := (store{dir}).load(); err == nil || strings.Contains(err.Error(), "not json") {
		t.Errorf("err %v", err)
	}
	if err := (store{}).save(nil); err == nil {
		t.Error("save without a directory")
	}
	if recs, _, err := (store{}).load(); err != nil || recs != nil {
		t.Error("load without a directory")
	}
}

func TestClusterIDStable(t *testing.T) {
	a, _ := normalizeURL("PVE.lan")
	b, _ := normalizeURL("https://pve.lan:8006/")
	c, _ := normalizeURL("pve.lan:8007")
	if clusterID(a) != clusterID(b) || clusterID(a) == clusterID(c) || len(clusterID(a)) != 10 {
		t.Error(clusterID(a), clusterID(b), clusterID(c))
	}
}
