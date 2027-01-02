// SPDX-License-Identifier: AGPL-3.0-only

// Package runtime compiles and runs user scripts, custom indicators written
// in Starlark (ADR-0018), as indicator.Indicator instances. Scripts read
// price series and built-in indicators, keep their state in a value that
// init() returns, and return one value per plot from step(). The package
// bounds steps, state and the size of what one operation may build; the
// worker process it runs in bounds memory.
package runtime
