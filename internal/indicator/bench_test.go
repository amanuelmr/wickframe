// SPDX-License-Identifier: AGPL-3.0-only

package indicator_test

import (
	"testing"

	"github.com/amanuelmr/wickframe/internal/indicator"
)

// BenchmarkIndicator measures each built-in with its default params: close
// commits a bar, and update revises the forming one.
func BenchmarkIndicator(b *testing.B) {
	bars := dataset(b, "normal")
	for _, d := range indicator.Builtins.Descriptors() {
		b.Run(d.ID+"/close", func(b *testing.B) {
			ind, _ := indicator.Builtins.New(d.ID, nil)
			i := 0
			for b.Loop() {
				ind.Close(bars[i%len(bars)])
				i++
			}
		})
		b.Run(d.ID+"/update", func(b *testing.B) {
			ind, _ := indicator.Builtins.New(d.ID, nil)
			for _, bar := range bars[:1000] {
				ind.Close(bar)
			}
			for b.Loop() {
				ind.Update(bars[1000])
			}
		})
	}
}
