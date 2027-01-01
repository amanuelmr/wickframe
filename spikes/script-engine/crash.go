// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"strings"

	"github.com/dop251/goja"
)

// crashes are the reproducers from goja issue #848 and its comments, as of
// 2026-11 (items 10, 11 and 13 have no public reproducer), plus three ways to
// reach item 12's unbounded native recursion.
var crashes = []struct{ id, src string }{
	{"1 null-prototype array", `const a = [1, 2, 3]; Object.setPrototypeOf(a, null); a.shift();`},
	{"2 empty TypedArray set", `new Uint8Array(0).set(new Uint8Array(0));`},
	{"3 find on a hole", `[,].findIndex(String);`},
	{"4 Array.from with a hole", `Array.from({ length: 1 }, String);`},
	{"5 Proxy ownKeys with a hole", `const p = new Proxy({}, { ownKeys: () => { const a = ['x']; a.length = 2; return a; } }); Object.keys(p);`},
	{"6 nil this in Promise.finally", `Promise.resolve().finally(Array.prototype.findLast);`},
	{"7 lone minus key", `({})["-"];`},
	{"8 fromEntries short entry", `Object.fromEntries([[]]);`},
	{"9 toLocaleString without toString", `Object.prototype.toLocaleString.call(Object.create(null));`},
	{"12a Proxy prototype cycle", `const t = {}; const p = new Proxy(t, {}); Object.setPrototypeOf(t, p); p.x;`},
	{"12b cyclic Error name", `const e = new Error(); e.name = e; String(e);`},
	{"12c recursive getter", `const o = { get x() { return this.x; } }; o.x;`},
}

// runCrash runs one crash input with the call-stack limit set and a recover
// around the call, the most an embedder can do in process.
func runCrash(id string) {
	for _, c := range crashes {
		if c.id != id {
			continue
		}
		defer func() {
			if p := recover(); p != nil {
				fmt.Println("host recovered a Go panic:", firstLine(fmt.Sprint(p)))
			}
		}()
		vm := goja.New()
		vm.SetMaxCallStackSize(1000)
		if _, err := vm.RunString(c.src); err != nil {
			fmt.Println("JS exception:", firstLine(err.Error()))
			return
		}
		fmt.Println("no error")
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.ReplaceAll(s, "|", "/")
}

func crashTable() {
	fmt.Print("## goja crash inputs (issue #848)\n\nEach input runs in a child process with `SetMaxCallStackSize(1000)` and a `recover` around `RunString`.\n\n| Input | Result |\n|---|---|\n")
	for _, c := range crashes {
		out, code, fatal := child("crash", c.id)
		if code != 0 {
			out = fmt.Sprintf("**process died** (exit %d): %s", code, fatal)
		}
		fmt.Printf("| %s | %s |\n", c.id, out)
	}
	fmt.Println()
}
