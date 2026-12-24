// SPDX-License-Identifier: AGPL-3.0-only

import { type FormEvent, useState } from 'react';
import type { Descriptor } from '../../api/generated/wickframe';

/**
 * An indicator's settings, generated from its descriptor: one field per
 * param in descriptor order, an integer or a number as a number field within
 * its schema's bounds and an enum as a select.
 */
export function IndicatorForm({
  descriptor,
  params,
  onSubmit,
  onCancel,
}: {
  descriptor: Descriptor;
  params: Record<string, unknown>;
  onSubmit: (params: Record<string, unknown>) => void;
  onCancel: () => void;
}) {
  const [values, setValues] = useState(() =>
    Object.fromEntries(
      descriptor.params.map((p) => [p.id, String(params[p.id] ?? p.schema.default ?? '')]),
    ),
  );
  const submit = (e: FormEvent) => {
    e.preventDefault();
    onSubmit(
      Object.fromEntries(
        descriptor.params.map((p) => {
          const v = values[p.id] ?? '';
          return [p.id, p.schema.type === 'string' ? v : Number(v)];
        }),
      ),
    );
  };
  return (
    <form
      onSubmit={submit}
      aria-label={`${descriptor.name} settings`}
      className="flex flex-wrap items-end gap-2 rounded border p-2"
    >
      {descriptor.params.map((p) => {
        const { schema } = p;
        const id = `indicator-param-${p.id}`;
        const set = (v: string) => setValues((old) => ({ ...old, [p.id]: v }));
        return (
          <label key={p.id} htmlFor={id} className="flex flex-col text-sm">
            {p.title}
            {Array.isArray(schema.enum) ? (
              <select
                id={id}
                value={values[p.id]}
                onChange={(e) => set(e.target.value)}
                className="rounded border px-2 py-1"
              >
                {schema.enum.map((option) => (
                  <option key={String(option)} value={String(option)}>
                    {String(option)}
                  </option>
                ))}
              </select>
            ) : (
              <input
                id={id}
                type="number"
                required
                step={schema.type === 'integer' ? 1 : 'any'}
                min={schema.minimum as number | undefined}
                max={schema.maximum as number | undefined}
                value={values[p.id]}
                onChange={(e) => set(e.target.value)}
                className="w-24 rounded border px-2 py-1"
              />
            )}
            {typeof schema.description === 'string' && (
              <span className="max-w-xs text-muted-foreground text-xs">{schema.description}</span>
            )}
          </label>
        );
      })}
      <button type="submit" className="rounded border px-2 py-1">
        Apply
      </button>
      <button type="button" onClick={onCancel} className="rounded px-2 py-1">
        Cancel
      </button>
    </form>
  );
}
