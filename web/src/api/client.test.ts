// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test } from 'vitest';
import { getGetInstrumentUrl } from './generated/wickframe';

test('the generated client encodes a path parameter, as an instrument key can hold a slash', () => {
  expect(getGetInstrumentUrl('kraken:BTC/USD')).toBe('/api/v1/instruments/kraken%3ABTC%2FUSD');
});
