// SPDX-License-Identifier: AGPL-3.0-only

import { type FormEvent, useState } from 'react';
import type { ConnectorType, Source } from '../../api/generated/wickframe';

interface SettingSchema {
  title?: string;
  writeOnly?: boolean;
  enum?: string[];
}

/** What the form gives: a secret is in credentials only when one was typed. */
export interface SourceFormValues {
  name: string;
  slug?: string;
  settings: Record<string, string>;
  credentials: Record<string, string>;
  enabled?: boolean;
}

/**
 * A source's settings, generated from its connector's schema: a text field per
 * setting, a choice for one with options, and a secret one as a password field that
 * shows whether it is set and keeps its value unless another is typed.
 */
export function SourceForm({
  connector,
  source,
  onSubmit,
  onCancel,
}: {
  connector: ConnectorType;
  source?: Source;
  onSubmit: (values: SourceFormValues) => void;
  onCancel: () => void;
}) {
  const props = (connector.settings.properties ?? {}) as Record<string, SettingSchema>;
  const required = (connector.settings.required ?? []) as string[];
  const [name, setName] = useState(source?.name ?? connector.name);
  const [slug, setSlug] = useState('');
  const [enabled, setEnabled] = useState(true);
  const [values, setValues] = useState<Record<string, string>>(() => ({ ...source?.settings }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const settings: Record<string, string> = {};
    const credentials: Record<string, string> = {};
    for (const [id, schema] of Object.entries(props)) {
      const v = values[id] ?? '';
      if (v !== '') (schema.writeOnly ? credentials : settings)[id] = v;
    }
    onSubmit({
      name: name.trim(),
      settings,
      credentials,
      ...(!source && { enabled, ...(slug && { slug }) }),
    });
  };
  const field = 'rounded border border-border bg-background px-2 py-1';
  return (
    <form
      onSubmit={submit}
      aria-label={source ? `${source.name} settings` : `New ${connector.name} source`}
      className="flex flex-col gap-2 rounded border border-border p-3"
    >
      <label className="flex flex-col text-sm">
        Name
        <input
          required
          maxLength={64}
          value={name}
          onChange={(e) => setName(e.target.value)}
          className={field}
        />
      </label>
      {!source && (
        <label className="flex flex-col text-sm">
          Slug, the start of its instrument keys; it cannot change later
          <input
            pattern="[a-z][a-z0-9\-]{0,31}"
            placeholder={connector.id}
            value={slug}
            onChange={(e) => setSlug(e.target.value)}
            className={`${field} font-mono`}
          />
        </label>
      )}
      {Object.entries(props).map(([id, schema]) => {
        const configured = source?.credentials[id];
        if (schema.enum)
          return (
            <label key={id} className="flex flex-col text-sm">
              {schema.title ?? id}
              <select
                value={values[id] ?? schema.enum[0]}
                onChange={(e) => setValues((old) => ({ ...old, [id]: e.target.value }))}
                className={field}
              >
                {schema.enum.map((o) => (
                  <option key={o}>{o}</option>
                ))}
              </select>
            </label>
          );
        return (
          <label key={id} className="flex flex-col text-sm">
            {schema.title ?? id}
            <input
              type={schema.writeOnly ? 'password' : 'text'}
              autoComplete={schema.writeOnly ? 'new-password' : 'off'}
              required={required.includes(id) && !configured}
              placeholder={
                configured ? `configured${configured.last4 ? ` …${configured.last4}` : ''}` : ''
              }
              value={values[id] ?? ''}
              onChange={(e) => setValues((old) => ({ ...old, [id]: e.target.value }))}
              className={field}
            />
          </label>
        );
      })}
      {!source && (
        <label className="flex items-center gap-2 text-sm">
          <input
            type="checkbox"
            checked={enabled}
            onChange={(e) => setEnabled(e.target.checked)}
            className="accent-accent"
          />
          Enabled
        </label>
      )}
      <div className="flex gap-2">
        <button type="submit" className="rounded border border-border px-2 py-1">
          {source ? 'Save' : 'Add'}
        </button>
        <button type="button" onClick={onCancel} className="rounded px-2 py-1">
          Cancel
        </button>
      </div>
    </form>
  );
}
