// SPDX-License-Identifier: AGPL-3.0-only

package backup

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, files map[string]string) (dir string, names []string) {
	t.Helper()
	dir = t.TempDir()
	for _, n := range []string{"a.copy", "b.copy"} {
		if v, ok := files[n]; ok {
			if err := os.WriteFile(filepath.Join(dir, n), []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
			names = append(names, n)
		}
	}
	return dir, names
}

func TestAnArchiveRoundTripsWithItsManifest(t *testing.T) {
	dir, names := write(t, map[string]string{"a.copy": "first", "b.copy": "second"})
	path := filepath.Join(t.TempDir(), "b.tar.gz")
	m := Manifest{Version: "v1.2.3", Schema: 13, Driver: "sqlite", CreatedAt: time.UnixMilli(1_767_225_600_000).UTC(), MarketData: true}
	if err := Write(path, m, dir, names); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	got, err := Extract(path, out)
	if err != nil {
		t.Fatal(err)
	}
	if got.Format != Format || got.Version != "v1.2.3" || got.Schema != 13 || got.Driver != "sqlite" || !got.CreatedAt.Equal(m.CreatedAt) || !got.MarketData {
		t.Errorf("manifest %+v", got)
	}
	if len(got.Files) != 2 || got.Files[0].Name != "a.copy" || got.Files[1].Name != "b.copy" || got.Files[0].Size != 5 || len(got.Files[0].SHA256) != 64 {
		t.Errorf("files %+v, want both in order with their size and checksum", got.Files)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "b.copy")); string(b) != "second" { //nolint:gosec // G304: the test's own directory
		t.Errorf("b.copy = %q", b)
	}
}

// archive writes a tar.gz of entries, in order, as a damaged or crafted archive would be.
func archive(t *testing.T, entries ...[2]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.tar.gz")
	f, err := os.Create(path) //nolint:gosec // G304: the test's own directory
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e[0], Mode: 0o600, Size: int64(len(e[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestADamagedOrCraftedArchiveIsRefused(t *testing.T) {
	dir, names := write(t, map[string]string{"a.copy": "first"})
	good := filepath.Join(t.TempDir(), "good.tar.gz")
	if err := Write(good, Manifest{Driver: "sqlite"}, dir, names); err != nil {
		t.Fatal(err)
	}
	manifest := func(t *testing.T) string {
		t.Helper()
		m, err := Extract(good, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return `{"format":1,"driver":"sqlite","files":[{"name":"a.copy","size":` + "5" + `,"sha256":"` + m.Files[0].SHA256 + `"}]}`
	}(t)
	for name, tc := range map[string]struct {
		path, want string
	}{
		"a changed byte":   {archive(t, [2]string{"a.copy", "firsT"}, [2]string{manifestName, manifest}), "checksum"},
		"a missing file":   {archive(t, [2]string{manifestName, manifest}), "missing a.copy"},
		"an unlisted file": {archive(t, [2]string{"a.copy", "first"}, [2]string{"z.copy", "x"}, [2]string{manifestName, manifest}), "does not list"},
		"no manifest":      {archive(t, [2]string{"a.copy", "first"}), "no manifest"},
		"a path outside":   {archive(t, [2]string{"../a.copy", "first"}, [2]string{manifestName, manifest}), "never does"},
		"another format":   {archive(t, [2]string{manifestName, `{"format":2}`}), "format is 2"},
		"not an archive":   {good + ".missing", "open the archive"},
	} {
		if _, err := Extract(tc.path, t.TempDir()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error saying %q", name, err, tc.want)
		}
	}
}
