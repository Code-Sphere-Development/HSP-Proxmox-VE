package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// storeFile holds the connections added in the UI, in the plugin's data
// directory. It contains the API token secrets: mode 0600, never logged and
// never returned by an action.
const storeFile = "clusters.json"

const maxClusters = 20

// record is one Proxmox VE connection.
type record struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"` // https://host:port
	TokenID     string `json:"token_id"`
	Secret      string `json:"secret"`
	Fingerprint string `json:"fingerprint,omitempty"` // pinned certificate, "" for a verified one
}

type storedList struct {
	Clusters []record `json:"clusters"`
}

// clusterID is derived from the address, so adding the same Proxmox twice is
// recognised and the IDs of devices stay stable.
func clusterID(base *url.URL) string {
	sum := sha256.Sum256([]byte(base.Host))
	return hex.EncodeToString(sum[:])[:10]
}

// store persists the connections. A zero dir means no storage.
type store struct{ dir string }

func (s store) path() string { return filepath.Join(s.dir, storeFile) }

// load reads the list. A missing file is an empty list; invalid records are
// skipped and reported in skipped ("#<n>: reason", no values).
func (s store) load() (recs []record, skipped []string, err error) {
	if s.dir == "" {
		return nil, nil, nil
	}
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var l storedList
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, nil, fmt.Errorf("%s is not valid JSON", storeFile)
	}
	seen := map[string]bool{}
	for i, r := range l.Clusters {
		base, uerr := normalizeURL(r.URL)
		switch {
		case uerr != nil:
			err = uerr
		case !validTokenID(r.TokenID) || !validSecret(r.Secret):
			err = errors.New("invalid token")
		case r.Fingerprint != "" && !fingerprintRe.MatchString(r.Fingerprint):
			err = errors.New("invalid fingerprint")
		case seen[clusterID(base)]:
			err = errors.New("address repeated")
		default:
			err = nil
		}
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("#%d: %v", i+1, err))
			continue
		}
		r.URL, r.ID = base.String(), clusterID(base)
		seen[r.ID] = true
		recs = append(recs, r)
	}
	return recs, skipped, nil
}

// save writes the list atomically (temporary file in the same directory,
// synced, then renamed) with mode 0600.
func (s store) save(recs []record) error {
	if s.dir == "" {
		return errors.New("no data directory")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	l := storedList{Clusters: append([]record{}, recs...)}
	raw, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, storeFile+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path())
}
