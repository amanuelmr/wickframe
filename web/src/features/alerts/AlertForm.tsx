// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { type FormEvent, useState } from 'react';
import {
  type AlertConditionOp,
  type AlertOperand,
  type AlertSettings,
  type AlertSettingsPolicy,
  type AlertSettingsTf,
  createAlert,
  getListAlertsQueryKey,
  useListChannels,
  useListIndicators,
} from '../../api/generated/wickframe';
import { field, problemText } from '../auth/problem';
import type { ChartIndicator } from '../indicators/spec';
import { drawnOpLabel, kindLabels, operandLabel, opLabels, policyLabels } from './labels';

const channel = (op: AlertConditionOp) => op === 'enters_channel' || op === 'exits_channel';

/** A drawing an alert can follow (FR-ALERT-03), with the conditions it takes. */
export const drawingAlerts: Partial<Record<string, { name: string; ops: AlertConditionOp[] }>> = {
  horizontal_line: {
    name: 'the horizontal line',
    ops: ['crosses_above', 'crosses_below', 'crosses', 'greater_than', 'less_than'],
  },
  trend_line: {
    name: 'the trend line',
    ops: ['crosses_above', 'crosses_below', 'crosses', 'greater_than', 'less_than'],
  },
  ray: {
    name: 'the ray',
    ops: ['crosses_above', 'crosses_below', 'crosses', 'greater_than', 'less_than'],
  },
  rectangle: { name: 'the rectangle', ops: ['enters_channel', 'exits_channel'] },
};
const moves = (op: AlertConditionOp) => op === 'moves_up_pct' || op === 'moves_down_pct';

/**
 * Makes an alert on the chart's instrument and timeframe, on its price or an output of
 * one of its indicators. The server evaluates it whether or not a browser is open.
 */
export function AlertForm({
  symbol,
  tf,
  indicators,
  adjusted = false,
  onDone,
  drawing,
}: {
  symbol: string;
  tf: AlertSettingsTf;
  indicators: ChartIndicator[];
  /** Whether the chart shows prices adjusted for corporate actions, which alerts do not use. */
  adjusted?: boolean;
  onDone: () => void;
  /** The drawing the alert follows, and a func that saves it first. */
  drawing?: { layout: string; id: string; tool: string; save: () => Promise<void> } | undefined;
}) {
  const drawn = drawing && drawingAlerts[drawing.tool];
  const qc = useQueryClient();
  const catalogue = useListIndicators().data?.indicators ?? [];
  const channels = useListChannels().data?.items ?? [];
  // Shifted outputs, such as Ichimoku's spans, are drawn ahead of the bar they belong to.
  const operands: AlertOperand[] = [
    { kind: 'price' },
    ...indicators.flatMap((ind) =>
      (catalogue.find((d) => d.id === ind.id)?.outputs ?? [])
        .filter((o) => !o.shift)
        .map((o) => ({
          kind: 'indicator' as const,
          indicator: ind.id,
          params: ind.params,
          output: o.id,
        })),
    ),
  ];
  const [name, setName] = useState(`${symbol} ${tf}${drawn ? ` ${drawn.name}` : ''}`);
  const [subject, setSubject] = useState(0);
  const [op, setOp] = useState<AlertConditionOp>(drawn?.ops[0] ?? 'crosses_above');
  const [against, setAgainst] = useState(-1); // -1 is a value
  const [value, setValue] = useState('');
  const [upper, setUpper] = useState('');
  const [percent, setPercent] = useState('');
  const [bars, setBars] = useState('1');
  const [policy, setPolicy] = useState<AlertSettingsPolicy>('once_per_bar_close');
  const [rearm, setRearm] = useState('60');
  const [expires, setExpires] = useState('');
  const [notify, setNotify] = useState<string[]>([]);
  const [message, setMessage] = useState('');
  const [notice, setNotice] = useState('');
  const num = (s: string): AlertOperand => ({ kind: 'value', value: Number(s) });
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const a = moves(op) ? { kind: 'price' as const } : (operands[subject] ?? { kind: 'price' });
    const body: AlertSettings = {
      name,
      instrument: symbol,
      tf,
      policy,
      condition: drawing
        ? { op, a, drawing: { layout: drawing.layout, id: drawing.id } }
        : moves(op)
          ? { op, a, percent: Number(percent), bars: Number(bars) }
          : channel(op)
            ? { op, a, b: num(value), upper: num(upper) }
            : { op, a, b: against < 0 ? num(value) : (operands[against] ?? num(value)) },
      ...(policy === 'every_time' && { rearmSeconds: Number(rearm) }),
      ...(expires && { expiresAt: new Date(`${expires}T00:00:00Z`).toISOString() }),
      ...(notify.length > 0 && { channels: notify }),
      ...(message && { message }),
    };
    setNotice('');
    try {
      await drawing?.save();
      await createAlert(body);
      await qc.invalidateQueries({ queryKey: getListAlertsQueryKey() });
      onDone();
    } catch (err) {
      setNotice(problemText(err));
    }
  };
  const label = 'flex flex-col text-sm';
  return (
    <form
      onSubmit={submit}
      aria-label="New alert"
      className="flex flex-wrap items-end gap-2 rounded border border-border p-3"
    >
      <label className={label}>
        Name
        <input
          className={field}
          required
          maxLength={80}
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
      </label>
      {!moves(op) && (
        <label className={label}>
          When
          <select
            className={field}
            value={subject}
            onChange={(e) => setSubject(Number(e.target.value))}
          >
            {operands.map((o, i) => (
              <option key={`${o.indicator}:${JSON.stringify(o.params)}:${o.output}`} value={i}>
                {operandLabel(o, catalogue)}
              </option>
            ))}
          </select>
        </label>
      )}
      <label className={label}>
        Condition
        <select
          className={field}
          value={op}
          onChange={(e) => setOp(e.target.value as AlertConditionOp)}
        >
          {Object.entries(opLabels)
            .filter(([k]) => !drawn || drawn.ops.includes(k as AlertConditionOp))
            .map(([k, v]) => (
              <option key={k} value={k}>
                {moves(k as AlertConditionOp)
                  ? `Price ${v}`
                  : drawn
                    ? `${drawnOpLabel(k as AlertConditionOp)} ${drawn.name}`
                    : v}
              </option>
            ))}
        </select>
      </label>
      {drawn ? null : moves(op) ? (
        <>
          <label className={label}>
            Percent
            <input
              className={field}
              type="number"
              required
              min="0"
              step="any"
              value={percent}
              onChange={(e) => setPercent(e.target.value)}
            />
          </label>
          <label className={label}>
            Within bars
            <input
              className={field}
              type="number"
              required
              min="1"
              max="1000"
              value={bars}
              onChange={(e) => setBars(e.target.value)}
            />
          </label>
        </>
      ) : channel(op) ? (
        <>
          <label className={label}>
            Lower
            <input
              className={field}
              type="number"
              required
              step="any"
              value={value}
              onChange={(e) => setValue(e.target.value)}
            />
          </label>
          <label className={label}>
            Upper
            <input
              className={field}
              type="number"
              required
              step="any"
              value={upper}
              onChange={(e) => setUpper(e.target.value)}
            />
          </label>
        </>
      ) : (
        <>
          <label className={label}>
            Against
            <select
              className={field}
              value={against}
              onChange={(e) => setAgainst(Number(e.target.value))}
            >
              <option value={-1}>A value</option>
              {operands.map((o, i) => (
                <option key={`${o.indicator}:${JSON.stringify(o.params)}:${o.output}`} value={i}>
                  {operandLabel(o, catalogue)}
                </option>
              ))}
            </select>
          </label>
          {against < 0 && (
            <label className={label}>
              Value
              <input
                className={field}
                type="number"
                required
                step="any"
                value={value}
                onChange={(e) => setValue(e.target.value)}
              />
            </label>
          )}
        </>
      )}
      <label className={label}>
        Fires
        <select
          className={field}
          value={policy}
          onChange={(e) => setPolicy(e.target.value as AlertSettingsPolicy)}
        >
          {Object.entries(policyLabels).map(([k, v]) => (
            <option key={k} value={k}>
              {v}
            </option>
          ))}
        </select>
      </label>
      {policy === 'every_time' && (
        <label className={label}>
          Re-arm after seconds
          <input
            className={field}
            type="number"
            required
            min="10"
            value={rearm}
            onChange={(e) => setRearm(e.target.value)}
          />
        </label>
      )}
      <label className={label}>
        Expires
        <input
          className={field}
          type="date"
          value={expires}
          onChange={(e) => setExpires(e.target.value)}
        />
      </label>
      {channels.length > 0 && (
        <fieldset className="flex basis-full flex-wrap gap-x-3 text-sm">
          <legend>Also notify</legend>
          {channels.map((c) => (
            <label key={c.id} className="flex items-center gap-1">
              <input
                type="checkbox"
                className="accent-accent"
                checked={notify.includes(c.id)}
                disabled={!notify.includes(c.id) && notify.length >= 10}
                onChange={(e) =>
                  setNotify(e.target.checked ? [...notify, c.id] : notify.filter((x) => x !== c.id))
                }
              />
              {c.name} <span className="text-muted-foreground">{kindLabels[c.kind]}</span>
            </label>
          ))}
        </fieldset>
      )}
      {notify.length > 0 && (
        <label className={`${label} basis-full`}>
          Message, a template; empty for the default
          <textarea
            className={`${field} font-mono`}
            maxLength={2000}
            rows={2}
            placeholder="{{.Alert.Name}}: {{.Instrument}} {{.Timeframe}} at {{num .Price}}"
            value={message}
            onChange={(e) => setMessage(e.target.value)}
          />
        </label>
      )}
      <button type="submit" className="rounded border border-border px-2 py-1">
        Create alert
      </button>
      <button type="button" className="px-2 py-1 underline" onClick={onDone}>
        Cancel
      </button>
      {adjusted && (
        <p className="basis-full text-muted-foreground text-xs">
          Alerts use raw prices, as the source sent them, not the adjusted prices on this chart.
        </p>
      )}
      {notice && (
        <p role="alert" className="basis-full font-medium">
          {notice}
        </p>
      )}
    </form>
  );
}
