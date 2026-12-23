// SPDX-License-Identifier: AGPL-3.0-only

/** The decimals a tick size implies: 0.01 → 2, 0.5 → 1, 0.00001 → 5, 1e-8 → 8, 5 → 0. */
export function decimalsFromTick(tick: number): number {
  const m = /^\d+(?:\.(\d+))?(?:e([+-]\d+))?$/.exec(String(tick));
  if (!m || !(tick > 0)) throw new RangeError(`invalid tick size: ${tick}`);
  return Math.max(0, (m[1]?.length ?? 0) - Number(m[2] ?? 0));
}

const formats = new Map<string, Intl.NumberFormat>();
function format(opts: Intl.NumberFormatOptions): Intl.NumberFormat {
  const key = JSON.stringify(opts);
  let f = formats.get(key);
  if (!f) {
    f = new Intl.NumberFormat(undefined, opts);
    formats.set(key, f);
  }
  return f;
}

/** A price, or another value in its units, to the given decimals. */
export function formatPrice(price: number, decimals: number): string {
  return format({ minimumFractionDigits: decimals, maximumFractionDigits: decimals }).format(price);
}

const minus = (s: string) => s.replace('-', '\u2212');

/** A change with its sign, a minus (−) when down, never "−0.00". */
export function formatChange(change: number, decimals: number): string {
  return minus(
    format({
      minimumFractionDigits: decimals,
      maximumFractionDigits: decimals,
      signDisplay: 'exceptZero',
    }).format(change),
  );
}

/** A ratio as a signed percentage: 0.0123 → "+1.23%", −0.0123 → "−1.23%". */
export function formatPercent(ratio: number): string {
  return minus(
    format({
      style: 'percent',
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
      signDisplay: 'exceptZero',
    }).format(ratio),
  );
}

/** A volume shortened to three significant digits: 1234 → "1.23K", 3400000 → "3.4M". */
export function formatVolume(volume: number): string {
  return format({ notation: 'compact', maximumSignificantDigits: 3 }).format(volume);
}
