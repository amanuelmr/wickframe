// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportCSVRefusesAFileWithBadRowsUnlessSkipping(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "XBTUSD_60.csv")
	if err := os.WriteFile(file, []byte("1767225600,1,2,0.5,1.5,10,3\n1767225600,1,2,0.5,1.5,10,3\n1767232800,1,2,0.5,1.5,10,3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(extra ...string) (string, error) {
		var out bytes.Buffer
		cmd := newRootCmd()
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(append([]string{"import", "csv", file, "--instrument", "csv:XBTUSD", "--tf", "1h", "--layout", "kraken", "--data-dir", dir}, extra...))
		err := cmd.ExecuteContext(t.Context())
		return out.String(), err
	}
	out, err := run()
	if err == nil || !strings.Contains(out, "line 2: a second bar") || !strings.Contains(out, "imported 0 bars") {
		t.Errorf("without --skip-bad: %q, %v; want line 2 reported and nothing imported", out, err)
	}
	if out, err = run("--skip-bad"); err != nil || !strings.Contains(out, "2 good 1h bars") || !strings.Contains(out, "imported 2 bars") {
		t.Errorf("with --skip-bad: %q, %v", out, err)
	}
}
