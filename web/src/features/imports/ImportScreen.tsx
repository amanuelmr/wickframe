// SPDX-License-Identifier: AGPL-3.0-only

import { Link } from '@tanstack/react-router';
import { useState } from 'react';
import { ProblemError } from '../../api/fetch';
import {
  type CandleImport,
  deleteCandleImport,
  startCandleImport,
  useGetCandleImport,
} from '../../api/generated/wickframe';
import { ScrollRegion } from '../../ui/ScrollRegion';
import { uploadImport } from './upload';

const problemText = (err: unknown) =>
  err instanceof ProblemError
    ? err.problem.detail || err.problem.title
    : err instanceof Error
      ? err.message
      : 'The server could not be reached';

const timeframes = [
  '1m',
  '3m',
  '5m',
  '15m',
  '30m',
  '1h',
  '2h',
  '4h',
  '6h',
  '12h',
  '1D',
  '1W',
  '1M',
];
const layouts = [
  ['wickframe', 'Wickframe CSV'],
  ['binance', 'Binance bulk klines (data.binance.vision)'],
  ['kraken', 'Kraken OHLCVT'],
] as const;

const utc = (t: number) => `${new Date(t).toISOString().slice(0, 16).replace('T', ' ')} UTC`;

const field = 'max-w-full rounded border border-border bg-background px-2 py-1';

/** Uploads a file of candles, shows its check and first bars, then imports it and follows its progress. */
export function ImportScreen({ instrument: initial = '' }: { instrument?: string | undefined }) {
  const [file, setFile] = useState<File>();
  const [instrument, setInstrument] = useState(initial);
  const [tf, setTf] = useState('1h');
  const [layout, setLayout] = useState('wickframe');
  const [sent, setSent] = useState<number>();
  const [checked, setChecked] = useState<CandleImport>();
  const [skipBad, setSkipBad] = useState(false);
  const [started, setStarted] = useState(false);
  const [notice, setNotice] = useState('');

  const upload = async () => {
    if (!file) return;
    setNotice('');
    setSent(0);
    try {
      setChecked(await uploadImport({ file, instrument, tf, layout }, setSent));
    } catch (err) {
      setNotice(problemText(err));
    } finally {
      setSent(undefined);
    }
  };
  const start = async (id: string) => {
    setNotice('');
    try {
      await startCandleImport(id, { skipBad });
      setStarted(true);
    } catch (err) {
      setNotice(problemText(err));
    }
  };
  const discard = async (id: string) => {
    setNotice('');
    try {
      await deleteCandleImport(id);
    } catch (err) {
      setNotice(problemText(err));
    }
    setChecked(undefined);
  };

  return (
    <section className="flex max-w-4xl flex-col gap-3">
      <h1 className="text-lg font-medium">Import candles</h1>
      <Link to="/settings/sources" className="self-start text-sm underline">
        Back to data sources
      </Link>
      <p className="text-muted-foreground text-sm">
        Fills history a source cannot give, such as Kraken's bars older than 720, or adds an
        instrument no source has: import into <code>csv:</code> and a symbol to make one. Imported
        bars are never replaced by a source's. Bars missing from the file stay missing.
      </p>
      {notice && (
        <p role="alert" className="font-medium">
          {notice}
        </p>
      )}
      {!checked ? (
        <form
          className="flex flex-col gap-2 text-sm"
          onSubmit={(e) => {
            e.preventDefault();
            void upload();
          }}
        >
          <label className="flex flex-col gap-1">
            File (CSV, or a ZIP holding one)
            <input
              type="file"
              accept=".csv,.zip,text/csv,application/zip"
              required
              onChange={(e) => setFile(e.target.files?.[0])}
            />
          </label>
          <label className="flex flex-col gap-1">
            Instrument
            <input
              className={field}
              required
              placeholder="csv:EURUSD or kraken:XBTUSD"
              value={instrument}
              onChange={(e) => setInstrument(e.target.value)}
            />
          </label>
          <div className="flex flex-wrap gap-3">
            <label className="flex flex-col gap-1">
              Timeframe of its bars
              <select className={field} value={tf} onChange={(e) => setTf(e.target.value)}>
                {timeframes.map((t) => (
                  <option key={t}>{t}</option>
                ))}
              </select>
            </label>
            <label className="flex min-w-0 flex-col gap-1">
              Layout
              <select className={field} value={layout} onChange={(e) => setLayout(e.target.value)}>
                {layouts.map(([id, name]) => (
                  <option key={id} value={id}>
                    {name}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <button type="submit" className="self-start underline" disabled={sent !== undefined}>
            Upload and check
          </button>
          {sent !== undefined && (
            <label className="flex items-center gap-2">
              Uploading
              <progress max={1} value={sent} />
            </label>
          )}
        </form>
      ) : started ? (
        <Progress id={checked.id} />
      ) : (
        <Check
          imp={checked}
          skipBad={skipBad}
          onSkipBad={setSkipBad}
          onStart={() => void start(checked.id)}
          onDiscard={() => void discard(checked.id)}
        />
      )}
    </section>
  );
}

function Check({
  imp,
  skipBad,
  onSkipBad,
  onStart,
  onDiscard,
}: {
  imp: CandleImport;
  skipBad: boolean;
  onSkipBad: (skip: boolean) => void;
  onStart: () => void;
  onDiscard: () => void;
}) {
  const r = imp.report;
  return (
    <div className="flex flex-col gap-2 text-sm">
      <p>
        {r.rows} good {imp.tf} bars for {imp.instrument}
        {r.from !== undefined && r.to !== undefined && `, ${utc(r.from)} to ${utc(r.to)}`}.
      </p>
      {r.first.length > 0 && (
        <ScrollRegion label="First rows">
          <table className="num w-full text-left">
            <caption className="text-left text-muted-foreground">The first bars</caption>
            <thead className="border-b border-border text-muted-foreground">
              <tr>
                {['Time', 'Open', 'High', 'Low', 'Close', 'Volume'].map((h) => (
                  <th key={h} className="py-1 font-normal">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {r.first.map((b) => (
                <tr key={b.t}>
                  <td>{utc(b.t)}</td>
                  <td>{b.o}</td>
                  <td>{b.h}</td>
                  <td>{b.l}</td>
                  <td>{b.c}</td>
                  <td>{b.v}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </ScrollRegion>
      )}
      {r.badRows > 0 && (
        <div className="flex flex-col gap-1">
          <p className="font-medium">
            {r.badRows} bad {r.badRows === 1 ? 'row' : 'rows'}
            {r.badRows > r.bad.length && `, the first ${r.bad.length}`}:
          </p>
          <ul className="max-h-48 overflow-auto text-muted-foreground">
            {r.bad.map((b) => (
              <li key={b.line}>
                Line {b.line}: {b.reason}
              </li>
            ))}
          </ul>
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={skipBad}
              onChange={(e) => onSkipBad(e.target.checked)}
            />
            Skip the bad rows and import the good ones; otherwise fix the file
          </label>
        </div>
      )}
      <div className="flex gap-3">
        <button
          type="button"
          className="underline"
          disabled={r.rows === 0 || (r.badRows > 0 && !skipBad)}
          onClick={onStart}
        >
          Import {r.rows} bars
        </button>
        <button type="button" className="underline" onClick={onDiscard}>
          Discard
        </button>
      </div>
    </div>
  );
}

function Progress({ id }: { id: string }) {
  const q = useGetCandleImport(id, {
    query: {
      refetchInterval: (query) =>
        query.state.data?.status === 'done' || query.state.data?.status === 'failed' ? false : 500,
    },
  });
  const imp = q.data;
  if (q.isError) return <p role="alert">{problemText(q.error)}</p>;
  if (!imp) return null;
  switch (imp.status) {
    case 'done':
      return (
        <p role="status" className="text-sm">
          Imported {imp.report.imported} {imp.tf} bars into {imp.instrument}.{' '}
          <Link to="/" className="underline">
            Back to the chart
          </Link>
        </p>
      );
    case 'failed':
      return (
        <p role="alert" className="text-sm">
          The import failed: {imp.error}
        </p>
      );
    default:
      return (
        <label className="flex items-center gap-2 text-sm">
          {imp.status === 'queued'
            ? 'Waiting for another import'
            : `Writing ${imp.written} of ${imp.report.rows} bars`}
          <progress max={imp.report.rows} value={imp.written} />
        </label>
      );
  }
}
