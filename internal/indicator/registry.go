// SPDX-License-Identifier: AGPL-3.0-only

package indicator

import (
	"errors"
	"fmt"
)

// ErrUnknown means no indicator has the requested id.
var ErrUnknown = errors.New("unknown indicator")

// Registry holds indicator descriptors and constructors.
type Registry struct {
	ids  []string
	byID map[string]registration
}

type registration struct {
	d     Descriptor
	build func(Params) Indicator
}

// Builtins is the registry of built-in indicators.
var Builtins = builtins()

func builtins() *Registry {
	r := &Registry{byID: make(map[string]registration)}
	r.register(smaDescriptor, newSMA)
	r.register(emaDescriptor, newEMA)
	r.register(rsiDescriptor, newRSI)
	r.register(wmaDescriptor, newWMA)
	r.register(vwmaDescriptor, newVWMA)
	r.register(demaDescriptor, newDEMA)
	r.register(temaDescriptor, newTEMA)
	r.register(hmaDescriptor, newHMA)
	r.register(bbandsDescriptor, newBBands)
	r.register(atrDescriptor, newATR)
	r.register(keltnerDescriptor, newKeltner)
	r.register(donchianDescriptor, newDonchian)
	r.register(macdDescriptor, newMACD)
	r.register(stochDescriptor, newStoch)
	r.register(cciDescriptor, newCCI)
	r.register(willrDescriptor, newWillR)
	r.register(adxDescriptor, newADX)
	r.register(sarDescriptor, newSAR)
	r.register(ichimokuDescriptor, newIchimoku)
	r.register(volumeDescriptor, newVolume)
	r.register(obvDescriptor, newOBV)
	r.register(mfiDescriptor, newMFI)
	r.register(vwapDescriptor, newVWAP)
	return r
}

func (r *Registry) register(d Descriptor, build func(Params) Indicator) {
	if _, ok := r.byID[d.ID]; ok || len(d.Outputs) > MaxOutputs || d.WarmUp == nil || d.Settle == nil {
		panic("indicator: bad registration of " + d.ID)
	}
	r.ids = append(r.ids, d.ID)
	r.byID[d.ID] = registration{d, build}
}

// Descriptors returns the descriptors in registration order.
func (r *Registry) Descriptors() []Descriptor {
	ds := make([]Descriptor, len(r.ids))
	for i, id := range r.ids {
		ds[i] = r.byID[id].d
	}
	return ds
}

// Lookup returns the descriptor of indicator id.
func (r *Registry) Lookup(id string) (Descriptor, bool) {
	reg, ok := r.byID[id]
	return reg.d, ok
}

// New returns indicator id with params, which are checked against its
// descriptor.
func (r *Registry) New(id string, params map[string]any) (Indicator, error) {
	reg, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknown, id)
	}
	p, err := reg.d.Resolve(params)
	if err != nil {
		return nil, err
	}
	return reg.build(p), nil
}
