// SPDX-License-Identifier: AGPL-3.0-only

// Package backup reads and writes Wickframe's backup archives (08-storage §5):
// a gzipped tar of the database's files followed by a manifest that names the
// version, the schema and the driver and has each file's checksum.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Format is the archive layout this package writes and reads.
const Format = 1

const manifestName = "manifest.json"

// MarketTables hold the candles, which can be fetched again, and their
// coverage; a backup without market data leaves them out.
var MarketTables = []string{"candles", "candle_coverage", "candle_gaps"}

// ErrInUse means a running server holds the database.
var ErrInUse = errors.New("a running Wickframe server is using the database: stop it before restoring")

// ErrNotEmpty means the database already has data that a restore would replace.
var ErrNotEmpty = errors.New("the database is not empty: restore with --force to replace it")

// Manifest describes an archive.
type Manifest struct {
	Format     int       `json:"format"`
	Version    string    `json:"version"`
	Schema     int64     `json:"schema"`
	Driver     string    `json:"driver"`
	CreatedAt  time.Time `json:"createdAt"`
	MarketData bool      `json:"marketData"`
	Files      []File    `json:"files"`
}

// File is one file of an archive, in the order it is restored.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Write archives the named files of dir to path, with m and their checksums,
// replacing path only once the archive is complete.
func Write(path string, m Manifest, dir string, names []string) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".wickframe-backup-*")
	if err != nil {
		return fmt.Errorf("create the archive: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	gz := gzip.NewWriter(tmp)
	tw := tar.NewWriter(gz)
	m.Format, m.Files = Format, nil
	for _, name := range names {
		f, err := add(tw, filepath.Join(dir, name), name)
		if err != nil {
			return err
		}
		m.Files = append(m.Files, f)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode the manifest: %w", err)
	}
	hdr := &tar.Header{Name: manifestName, Mode: 0o600, Size: int64(len(b)), ModTime: m.CreatedAt}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("write the manifest: %w", err)
	}
	if _, err := tw.Write(b); err != nil {
		return fmt.Errorf("write the manifest: %w", err)
	}
	if err := errors.Join(tw.Close(), gz.Close(), tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("write the archive: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write the archive: %w", err)
	}
	return nil
}

func add(tw *tar.Writer, path, name string) (File, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a file the backup just wrote
	if err != nil {
		return File{}, fmt.Errorf("archive %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return File{}, fmt.Errorf("archive %s: %w", name, err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: st.Size(), ModTime: st.ModTime()}); err != nil {
		return File{}, fmt.Errorf("archive %s: %w", name, err)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tw, h), f); err != nil {
		return File{}, fmt.Errorf("archive %s: %w", name, err)
	}
	return File{Name: name, Size: st.Size(), SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

// Extract unpacks the archive at path into dir and returns its manifest, once
// every file it lists is there with its checksum and nothing else is.
func Extract(path, dir string) (Manifest, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the archive the user named
	if err != nil {
		return Manifest{}, fmt.Errorf("open the archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return Manifest{}, fmt.Errorf("%s is not a Wickframe backup: %w", path, err)
	}
	tr := tar.NewReader(gz)
	sums := map[string]File{}
	var m *Manifest
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Manifest{}, fmt.Errorf("read the archive: %w", err)
		}
		// Every name is a plain file name: nothing may land outside dir.
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != hdr.Name || !filepath.IsLocal(hdr.Name) {
			return Manifest{}, fmt.Errorf("the archive holds %q, which a Wickframe backup never does", hdr.Name)
		}
		if hdr.Name == manifestName {
			m = new(Manifest)
			if err := json.UnmarshalRead(tr, m); err != nil {
				return Manifest{}, fmt.Errorf("read the manifest: %w", err)
			}
			continue
		}
		if _, dup := sums[hdr.Name]; dup {
			return Manifest{}, fmt.Errorf("the archive holds %s twice", hdr.Name)
		}
		file, err := extract(tr, filepath.Join(dir, hdr.Name), hdr.Name) //nolint:gosec // G305: the name was checked to be a plain local file name above
		if err != nil {
			return Manifest{}, err
		}
		sums[hdr.Name] = file
	}
	if m == nil {
		return Manifest{}, fmt.Errorf("%s has no manifest, so it is not a Wickframe backup", path)
	}
	if m.Format != Format {
		return Manifest{}, fmt.Errorf("the archive's format is %d and this Wickframe reads %d", m.Format, Format)
	}
	for _, want := range m.Files {
		got, ok := sums[want.Name]
		if !ok {
			return Manifest{}, fmt.Errorf("the archive is missing %s", want.Name)
		}
		if got != want {
			return Manifest{}, fmt.Errorf("%s does not match its checksum: the archive is damaged", want.Name)
		}
		delete(sums, want.Name)
	}
	if len(sums) > 0 {
		return Manifest{}, fmt.Errorf("the archive holds %v, which its manifest does not list", slices.Sorted(maps.Keys(sums)))
	}
	return *m, nil
}

func extract(r io.Reader, path, name string) (File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a plain name inside the restore's own directory
	if err != nil {
		return File{}, fmt.Errorf("extract %s: %w", name, err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	if err = errors.Join(err, f.Close()); err != nil {
		return File{}, fmt.Errorf("extract %s: %w", name, err)
	}
	return File{Name: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}
