package knowledge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/source"
)

const (
	manifestName  = "revision.json"
	placementName = "placement.json"
)

type revisionManifest struct {
	Format    string            `json:"format"`
	Version   int               `json:"format_version"`
	Commit    string            `json:"commit"`
	Time      time.Time         `json:"revision_time"`
	Producer  map[string]string `json:"produced_by"`
	CheckedBy string            `json:"checked_by"`
	Files     map[string]string `json:"files"`
}

var fullCommit = regexp.MustCompile("^[0-9a-f]{40}$")
var manifestField = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// readBundle returns a snapshot of the verified bytes. Indexing never reopens
// bundle files after their hashes have been checked.
func readBundle(root string, requireBundle bool) (*revisionManifest, string, map[string][]byte, error) {
	_, err := os.Lstat(filepath.Join(root, manifestName))
	if errors.Is(err, fs.ErrNotExist) {
		if requireBundle {
			return nil, "", nil, fmt.Errorf("required bundle manifest %s is missing", manifestName)
		}
		if _, placementErr := os.Lstat(filepath.Join(root, placementName)); !errors.Is(placementErr, fs.ErrNotExist) {
			return nil, "", nil, fmt.Errorf("cannot load placed bundle without %s", manifestName)
		}
		return nil, "", nil, nil
	}
	if err != nil {
		return nil, "", nil, err
	}
	if err := source.CheckRoot(root); err != nil {
		return nil, "", nil, err
	}
	raw, err := source.Read(root, manifestName, source.MaxFileBytes)
	if err != nil {
		return nil, "", nil, err
	}
	var m revisionManifest
	if err := decodeBundleJSON(raw, &m); err != nil {
		return nil, "", nil, fmt.Errorf("malformed %s: %w", manifestName, err)
	}
	if m.Format != "canon-revision-bundle" || m.Version != 1 || !fullCommit.MatchString(m.Commit) || m.Time.IsZero() {
		return nil, "", nil, fmt.Errorf("invalid bundle format, commit or revision time")
	}
	if len(m.Producer) != 2 || m.Producer["workflow"] != "build-sinapsi-canon-bundle" ||
		m.Producer["ref"] != "refs/heads/main" || m.CheckedBy != "canon-check validate" {
		return nil, "", nil, fmt.Errorf("bundle requires the main-branch producer and strict compile attestation")
	}
	for _, req := range append([]string{"playbooks/inventory.yml", "canon/rules-text.md"}, DocFiles...) {
		if m.Files[req] == "" {
			return nil, "", nil, fmt.Errorf("required source not listed: %s", req)
		}
	}

	digest := source.Digest(raw)
	if err := verifyPlacement(root, digest); err != nil {
		return nil, "", nil, err
	}
	data := make(map[string][]byte, len(m.Files))
	remaining := 32 << 20
	hasState := false
	for _, name := range slices.Sorted(maps.Keys(m.Files)) {
		if !source.ValidPath(name) || name == manifestName || name == placementName {
			return nil, "", nil, fmt.Errorf("unconfined or reserved bundle path %q", name)
		}
		body, err := source.Read(root, name, min(remaining, source.MaxFileBytes))
		if err != nil {
			return nil, "", nil, fmt.Errorf("listed file %s: %w", name, err)
		}
		if source.Digest(body) != m.Files[name] {
			return nil, "", nil, fmt.Errorf("hash differs: %s", name)
		}
		matched, _ := path.Match("state/lxc-*.md", name)
		hasState = hasState || matched
		data[name] = body
		remaining -= len(body)
	}
	if !hasState {
		return nil, "", nil, fmt.Errorf("bundle lists no top-level LXC snapshots")
	}
	err = fs.WalkDir(os.DirFS(root), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type() != 0 {
			return fmt.Errorf("non-regular file in bundle: %s", name)
		}
		if _, ok := data[name]; !ok && name != manifestName && name != placementName {
			return fmt.Errorf("unlisted file in bundle: %s", name)
		}
		return nil
	})
	if err != nil {
		return nil, "", nil, err
	}
	return &m, digest, data, nil
}

func verifyPlacement(root, digest string) error {
	raw, err := source.Read(root, placementName, source.MaxFileBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", placementName, err)
	}
	var p struct {
		Format       string `json:"format"`
		Version      int    `json:"format_version"`
		BundleDigest string `json:"bundle_digest"`
	}
	if err := decodeBundleJSON(raw, &p); err != nil {
		return fmt.Errorf("malformed %s: %w", placementName, err)
	}
	if p.Format != "canon-revision-placement" || p.Version != 1 || p.BundleDigest != digest {
		return fmt.Errorf("%s does not match the bundle manifest digest or format", placementName)
	}
	return nil
}

func decodeBundleJSON(raw []byte, target any) error {
	if err := json.Unmarshal(raw, target); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return uniqueJSONKeys(dec, true)
}

// encoding/json normally accepts repeated object keys. Refuse ambiguous
// manifests, including duplicated paths in the files object.
func uniqueJSONKeys(dec *json.Decoder, top bool) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if t != json.Delim('{') && t != json.Delim('[') {
		return nil
	}
	seen := make(map[string]bool)
	for dec.More() {
		if t == json.Delim('{') {
			token, err := dec.Token()
			if err != nil {
				return err
			}
			key := token.(string)
			if top && !manifestField.MatchString(key) {
				return fmt.Errorf("noncanonical manifest field %q", key)
			}
			if seen[key] {
				return fmt.Errorf("duplicate manifest key %q", key)
			}
			seen[key] = true
		}
		if err := uniqueJSONKeys(dec, false); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

type loadSources struct {
	tree   fs.FS
	bundle map[string][]byte
}

func (s loadSources) read(name string) ([]byte, error) {
	if s.bundle == nil {
		return fs.ReadFile(s.tree, name)
	}
	if body, ok := s.bundle[name]; ok {
		return body, nil
	}
	return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
}

func (s loadSources) glob(pattern string) []string {
	if s.bundle == nil {
		names, _ := fs.Glob(s.tree, pattern)
		return names
	}
	var names []string
	for name := range s.bundle {
		if matched, _ := path.Match(pattern, name); matched {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
