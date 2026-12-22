// Package confdiff compares rendered machine configs as normalized YAML.
//
// A config is split into its documents, each keyed by kind and name (the
// v1alpha1 document by "v1alpha1"), and flattened into path → value. Two
// configs are equal when their flattened forms are equal, so indentation,
// quoting, key order and document order never count as differences.
//
package confdiff

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Tree maps "<cluster>/<hostname>" to the node's rendered machine config.
type Tree map[string][]byte

// Absent is the value of a path or file that does not exist on one side.
const Absent = "(absent)"

// FilePath is the path of a change that concerns the whole config file.
const FilePath = "(file)"

// Change is one path whose value differs between the old and the new config.
type Change struct {
	Path, Old, New string
}

// NodeDiff lists the changes of one node, sorted by path.
type NodeDiff struct {
	Node    string
	Changes []Change
}

// ReadTree reads <dir>/<cluster>/*.yaml. Other files (a
// talosconfig) are ignored. A missing dir is an empty tree.
func ReadTree(dir string) (Tree, error) {
	tree := Tree{}
	clusters, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return tree, nil
	}
	if err != nil {
		return nil, err
	}
	for _, c := range clusters {
		if !c.IsDir() {
			continue
		}
		files, err := filepath.Glob(filepath.Join(dir, c.Name(), "*.yaml"))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			tree[c.Name()+"/"+strings.TrimSuffix(filepath.Base(f), ".yaml")] = raw
		}
	}

	return tree, nil
}

// Diff compares two trees node by node. It returns only nodes with changes,
// sorted by node.
func Diff(old, new Tree) ([]NodeDiff, error) {
	nodes := slices.Sorted(maps.Keys(old))
	for n := range new {
		if _, ok := old[n]; !ok {
			nodes = append(nodes, n)
		}
	}
	sort.Strings(nodes)

	var out []NodeDiff
	for _, n := range nodes {
		o, inOld := old[n]
		nw, inNew := new[n]
		switch {
		case !inOld:
			out = append(out, NodeDiff{n, []Change{{FilePath, Absent, "present"}}})
			continue
		case !inNew:
			out = append(out, NodeDiff{n, []Change{{FilePath, "present", Absent}}})
			continue
		}
		changes, err := diffConfigs(o, nw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
		if len(changes) > 0 {
			out = append(out, NodeDiff{n, changes})
		}
	}

	return out, nil
}

func diffConfigs(old, new []byte) ([]Change, error) {
	o, err := Flatten(old)
	if err != nil {
		return nil, err
	}
	n, err := Flatten(new)
	if err != nil {
		return nil, err
	}
	paths := slices.Collect(maps.Keys(o))
	for p := range n {
		if _, ok := o[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)

	var changes []Change
	for _, p := range paths {
		ov, ok := o[p]
		if !ok {
			ov = Absent
		}
		nv, ok := n[p]
		if !ok {
			nv = Absent
		}
		if ov != nv {
			changes = append(changes, Change{p, redact(p, ov), redact(p, nv)})
		}
	}

	return changes, nil
}

// Flatten decodes a multi-document machine config into path → value.
// Values are rendered as quoted strings, numbers, booleans, null, {} or [].
func Flatten(config []byte) (map[string]string, error) {
	out := map[string]string{}
	dec := yaml.NewDecoder(bytes.NewReader(config))
	for {
		var doc any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if doc == nil {
			continue
		}
		m, ok := doc.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("document is a %T, not a mapping", doc)
		}
		key := docKey(m)
		for i := 2; hasPrefix(out, key); i++ {
			key = fmt.Sprintf("%s#%d", docKey(m), i)
		}
		flatten(key, m, out)
	}

	return out, nil
}

func docKey(doc map[string]any) string {
	kind, ok := doc["kind"].(string)
	if !ok {
		return "v1alpha1"
	}
	if name, ok := doc["name"].(string); ok {
		return kind + "/" + name
	}

	return kind
}

func hasPrefix(flat map[string]string, key string) bool {
	for p := range flat {
		if strings.HasPrefix(p, key+"/") {
			return true
		}
	}

	return false
}

func flatten(prefix string, v any, out map[string]string) {
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 {
			out[prefix] = "{}"
		}
		for k, x := range t {
			flatten(prefix+"/"+k, x, out)
		}
	case map[any]any:
		if len(t) == 0 {
			out[prefix] = "{}"
		}
		for k, x := range t {
			flatten(fmt.Sprintf("%s/%v", prefix, k), x, out)
		}
	case []any:
		if len(t) == 0 {
			out[prefix] = "[]"
		}
		for i, x := range t {
			flatten(fmt.Sprintf("%s[%d]", prefix, i), x, out)
		}
	case string:
		out[prefix] = strconv.Quote(t)
	case nil:
		out[prefix] = "null"
	default:
		out[prefix] = fmt.Sprint(t)
	}
}

var secretKey = regexp.MustCompile(`(?i)(key|token|secret)$`)

// redact replaces the values of secret-looking keys by a fingerprint, so a
// gate run with the real bundle never prints secrets but still shows that
// two values differ.
func redact(path, value string) string {
	if value == Absent || !secretKey.MatchString(path) {
		return value
	}
	sum := sha256.Sum256([]byte(value))

	return "redacted sha256:" + hex.EncodeToString(sum[:6])
}

// WriteDiffs prints node diffs, one block per node.
func WriteDiffs(w io.Writer, diffs []NodeDiff) {
	for _, d := range diffs {
		fmt.Fprintf(w, "  %s\n", d.Node)
		for _, c := range d.Changes {
			fmt.Fprintf(w, "    %s: %s -> %s\n", c.Path, short(c.Old), short(c.New))
		}
	}
}

func short(v string) string {
	const limit = 200
	if len(v) <= limit {
		return v
	}

	return v[:limit] + fmt.Sprintf("... (%d bytes)", len(v))
}
