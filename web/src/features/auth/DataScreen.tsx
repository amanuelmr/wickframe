// SPDX-License-Identifier: AGPL-3.0-only

import { useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { type ChangeEvent, useState } from 'react';
import { exportData, importData } from '../../api/generated/wickframe';
import { problemText } from './problem';

/** Exports the caller's layouts, drawings and watchlists as an archive, and imports one. */
export function DataScreen() {
  const qc = useQueryClient();
  const [notice, setNotice] = useState('');
  const download = async () => {
    setNotice('');
    try {
      const archive = await exportData();
      const url = URL.createObjectURL(
        new Blob([JSON.stringify(archive, null, 2)], { type: 'application/json' }),
      );
      const a = document.createElement('a');
      a.href = url;
      a.download = 'wickframe-export.json';
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      setNotice(problemText(err));
    }
  };
  const upload = async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setNotice('');
    try {
      const n = await importData(JSON.parse(await file.text()));
      setNotice(`Imported ${n.layouts} layouts and ${n.watchlists} watchlists.`);
      await qc.invalidateQueries();
    } catch (err) {
      setNotice(
        err instanceof SyntaxError ? 'The file is not a Wickframe export' : problemText(err),
      );
    }
  };
  return (
    <section className="flex max-w-xl flex-col gap-3">
      <h1 className="text-lg font-medium">Export and import</h1>
      <Link to="/" className="self-start text-sm underline">
        Back to the chart
      </Link>
      <p className="text-sm text-muted-foreground">
        An export holds your layouts with their drawings, and your watchlists. Importing one adds
        them to yours; a name you already use gets a number.
      </p>
      {notice && (
        <p role="alert" className="font-medium">
          {notice}
        </p>
      )}
      <button
        type="button"
        onClick={() => void download()}
        className="self-start rounded border border-border px-2 py-1"
      >
        Export
      </button>
      <label className="flex flex-col gap-1 text-sm">
        Import an export
        <input type="file" accept="application/json,.json" onChange={(e) => void upload(e)} />
      </label>
    </section>
  );
}
