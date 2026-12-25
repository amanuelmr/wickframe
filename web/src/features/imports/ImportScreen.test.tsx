// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { ProblemError } from '../../api/fetch';
import type { CandleImport } from '../../api/generated/wickframe';
import { ImportScreen } from './ImportScreen';
import { uploadImport } from './upload';

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}));
vi.mock('./upload', () => ({ uploadImport: vi.fn() }));

const checked: CandleImport = {
  id: 'i1',
  instrument: 'kraken:XBTUSD',
  tf: '1h',
  layout: 'kraken',
  status: 'checked',
  skipBad: false,
  written: 0,
  updatedAt: '2026-12-25T09:00:00Z',
  report: {
    rows: 2,
    badRows: 1,
    bad: [{ line: 3, reason: 'high and low do not contain open and close' }],
    first: [
      { t: 1_748_822_400_000, o: 1.1, h: 1.2, l: 1, c: 1.15, v: 100, rev: 0 },
      { t: 1_748_833_200_000, o: 1.12, h: 1.3, l: 1.1, c: 1.25, v: 100, rev: 0 },
    ],
    from: 1_748_822_400_000,
    to: 1_748_833_200_000,
    imported: 0,
  },
};

let requests: string[];
let polls: CandleImport[];

const json = (body: unknown) =>
  new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });

beforeEach(() => {
  requests = [];
  polls = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      requests.push(`${method} ${url} ${init?.body ?? ''}`.trim());
      if (method === 'DELETE') return new Response(null, { status: 204 });
      if (method === 'POST') return json({ ...checked, status: 'queued' });
      return json(
        polls.shift() ?? {
          ...checked,
          status: 'done',
          written: 2,
          report: { ...checked.report, imported: 2 },
        },
      );
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.mocked(uploadImport).mockReset();
});

// jsdom counts a stubbed file as no file for the input's required check, so the form is submitted directly.
const submit = () => {
  const form = screen.getByRole('button', { name: 'Upload and check' }).closest('form');
  if (form) fireEvent.submit(form);
};

const upload = () => {
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <ImportScreen instrument="kraken:XBTUSD" />
    </QueryClientProvider>,
  );
  const file = new File(['…'], 'XBTUSD_60.csv');
  fireEvent.change(screen.getByLabelText('File (CSV, or a ZIP holding one)'), {
    target: { files: [file] },
  });
  fireEvent.change(screen.getByLabelText('Layout'), { target: { value: 'kraken' } });
  submit();
  return file;
};

test('a checked file shows its first bars and bad rows, and imports only once bad rows are skipped', async () => {
  vi.mocked(uploadImport).mockResolvedValue(checked);
  polls = [{ ...checked, status: 'running', written: 1 }];
  const file = upload();
  await screen.findByText(
    /2 good 1h bars for kraken:XBTUSD, 2025-06-02 00:00 UTC to 2025-06-02 03:00 UTC/,
  );
  expect(vi.mocked(uploadImport).mock.calls[0]?.[0]).toEqual({
    file,
    instrument: 'kraken:XBTUSD',
    tf: '1h',
    layout: 'kraken',
  });
  expect(screen.getByRole('table', { name: 'The first bars' }).textContent).toContain('1.25');
  expect(screen.getByText('Line 3: high and low do not contain open and close')).toBeDefined();

  const start = screen.getByRole('button', { name: 'Import 2 bars' }) as HTMLButtonElement;
  expect(start.disabled).toBe(true);
  fireEvent.click(screen.getByLabelText(/Skip the bad rows/));
  fireEvent.click(start);
  await screen.findByText('Writing 1 of 2 bars');
  await screen.findByText(/Imported 2 1h bars into kraken:XBTUSD/, {}, { timeout: 2000 });
  expect(requests[0]).toBe('POST /api/v1/candle-imports/i1:start {"skipBad":true}');
});

test('a refused upload says why, and a checked file can be discarded', async () => {
  vi.mocked(uploadImport).mockRejectedValueOnce(
    new ProblemError({
      type: 'urn:wickframe:problem:validation-error',
      status: 422,
      title: 'Unprocessable Entity',
      detail: 'the file cannot be imported: line 1: no "volume" column',
    }),
  );
  upload();
  expect((await screen.findByRole('alert')).textContent).toBe(
    'the file cannot be imported: line 1: no "volume" column',
  );

  vi.mocked(uploadImport).mockResolvedValue(checked);
  submit();
  fireEvent.click(await screen.findByRole('button', { name: 'Discard' }));
  await waitFor(() => expect(requests).toEqual(['DELETE /api/v1/candle-imports/i1']));
  expect(screen.getByRole('button', { name: 'Upload and check' })).toBeDefined();
});
