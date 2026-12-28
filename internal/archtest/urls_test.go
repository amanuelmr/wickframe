// SPDX-License-Identifier: AGPL-3.0-only

package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The hosts that URLs in non-test Go code may name, so that nothing leaves the
// machine unless the operator configures it (FR-OPS-06, 12-observability §7).
var allowedHosts = []string{
	"", // a scheme alone, joined to a configured or loopback address
	// Data sources' APIs, called once the user adds that source.
	"data-api.binance.vision", "data-stream.binance.vision",
	"api.coinbase.com", "advanced-trade-ws.coinbase.com",
	"api.kraken.com", "ws.kraken.com",
	"data.alpaca.markets", "stream.data.alpaca.markets", "paper-api.alpaca.markets", "api.alpaca.markets",
	"api.bybit.com", "stream.bybit.com", "openapi.okx.com", "ws.okx.com",
	"api-fxpractice.oanda.com", "stream-fxpractice.oanda.com", "api-fxtrade.oanda.com", "stream-fxtrade.oanda.com",
	// Notification services, called once the user adds a channel of theirs.
	"api.telegram.org",
	// Links shown to the user, never fetched.
	"www.binance.com", "www.coinbase.com", "www.kraken.com", "s3.amazonaws.com", "github.com", "charts.example.com",
	"www.bybit.com", "www.okx.com", "www1.oanda.com",
}

var urlPattern = regexp.MustCompile(`(?i)\b(?:https?|wss?)://([a-z0-9.-]*)`)

func TestURLsNameOnlyAllowedHosts(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	found := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".claude", "node_modules", "testdata", "web", "tools":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Errorf("%s: %v", fset.Position(lit.Pos()), err)
				return true
			}
			for _, m := range urlPattern.FindAllStringSubmatch(s, -1) {
				found++
				if !slices.Contains(allowedHosts, strings.ToLower(m[1])) {
					t.Errorf("%s: %s names a host outside allowedHosts: nothing may leave the machine unless the operator configures it", fset.Position(lit.Pos()), m[0])
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Fatal("no URLs were found; is the module root right?")
	}
}
