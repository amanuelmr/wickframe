// SPDX-License-Identifier: AGPL-3.0-only

package csvimport

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// read returns the open times of a file's rows and its row errors by line.
func read(t *testing.T, file []byte, layout Layout) ([]Row, map[int]string) {
	t.Helper()
	r, err := Open(bytes.NewReader(file), int64(len(file)), layout)
	if err != nil {
		t.Fatal(err)
	}
	var rows []Row
	bad := map[int]string{}
	for {
		row, err := r.Next()
		var re *RowError
		switch {
		case errors.Is(err, io.EOF):
			return rows, bad
		case errors.As(err, &re):
			bad[re.Line] = re.Err.Error()
		case err != nil:
			t.Fatal(err)
		default:
			rows = append(rows, row)
		}
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, body := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, body)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestTheWickframeCSVTakesItsColumnsByNameAndEitherTimeForm(t *testing.T) {
	file := "\uFEFFtime,close,open,high,low,volume,trades\n" +
		"2026-01-01T00:00:00Z,1.5,1,2,0.5,10,3\n" +
		"1767225660000,1.6,1.5,1.7,1.4,0,\n" +
		"2026-01-01T00:02:00Z,1_000,1,2,0.5,10,3\n" +
		"2026-01-01T00:03:00Z,1,1\n"
	rows, bad := read(t, []byte(file), Wickframe)
	if len(rows) != 2 || rows[0].T != 1_767_225_600_000 || rows[0].O != 1 || rows[0].C != 1.5 || *rows[0].N != 3 || rows[0].Line != 2 ||
		rows[1].T != 1_767_225_660_000 || rows[1].N != nil || rows[1].QV != nil {
		t.Errorf("rows %+v", rows)
	}
	if len(bad) != 2 || !strings.Contains(bad[4], "close") || !strings.Contains(bad[5], "3 fields") {
		t.Errorf("bad rows %v, want line 4's underscore and line 5's short row", bad)
	}
}

func TestAWickframeCSVHeaderNamesKnownColumnsOnce(t *testing.T) {
	for header, want := range map[string]string{
		"time,open,high,low,close,vol":         `unknown column "vol"`,
		"time,open,high,low,close":             `no "volume" column`,
		"time,open,high,low,close,volume,open": `column "open" twice`,
		"2026-01-01T00:00:00Z,1,2,0.5,1.5,10":  "unknown column",
	} {
		r, err := Open(strings.NewReader(header+"\n"), int64(len(header)+1), Wickframe)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Next(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", header, err, want)
		}
	}
}

func TestBinanceFilesWithOrWithoutHeaderInMillisecondsOrMicroseconds(t *testing.T) {
	const ms = "1767225600000,1.0,2.0,0.5,1.5,10.0,1767225659999,15.0,3,5.0,7.5,0\n"
	const us = "1767225660000000,1.5,1.7,1.4,1.6,1.0,1767225719999999,1.6,1,0.5,0.8,0\n"
	header := "open_time,open,high,low,close,volume,close_time,quote_volume,count,taker_buy_volume,taker_buy_quote_volume,ignore\n"
	for name, file := range map[string][]byte{
		"plain":       []byte(ms + us),
		"with header": []byte(header + ms + us),
		"zipped":      zipOf(t, map[string]string{"BTCUSDT-1m-2026-01.csv": header + ms + us}),
	} {
		rows, bad := read(t, file, Binance)
		if len(bad) != 0 || len(rows) != 2 || rows[0].T != 1_767_225_600_000 || rows[1].T != 1_767_225_660_000 || *rows[0].QV != 15 || *rows[0].N != 3 {
			t.Errorf("%s: rows %+v, bad %v", name, rows, bad)
		}
	}
}

func TestAZIPMustHoldOneFile(t *testing.T) {
	file := zipOf(t, map[string]string{"a.csv": "", "b.csv": ""})
	if _, err := Open(bytes.NewReader(file), int64(len(file)), Binance); err == nil || !strings.Contains(err.Error(), "holds 2 files") {
		t.Errorf("err %v, want two files refused", err)
	}
}

func TestKrakenOHLCVTIsInSeconds(t *testing.T) {
	rows, bad := read(t, []byte("1767225600,1,2,0.5,1.5,10,3\n1767225660,1.5,1.7,1.4,1.6,NaN,1\n1767225720,1,2,0.5,1.5,10\n\"1767225780,1,2,0.5,1.5,10,3\n"), Kraken)
	if len(rows) != 1 || rows[0].T != 1_767_225_600_000 || *rows[0].N != 3 {
		t.Errorf("rows %+v", rows)
	}
	if len(bad) != 3 || !strings.Contains(bad[2], "volume") || !strings.Contains(bad[3], "6 fields") || bad[4] == "" {
		t.Errorf("bad rows %v, want NaN volume, a short row and an unclosed quote, each by line", bad)
	}
}
