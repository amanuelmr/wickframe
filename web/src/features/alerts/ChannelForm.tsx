// SPDX-License-Identifier: AGPL-3.0-only

import { type FormEvent, useState } from 'react';
import type { Channel, ChannelKind } from '../../api/generated/wickframe';
import { field } from '../auth/problem';
import { kindLabels } from './labels';

/** What the form gives: a secret is in secrets only when one was typed. */
export interface ChannelFormValues {
  name: string;
  settings: Record<string, string>;
  secrets: Record<string, string>;
}

/**
 * A channel's settings, generated from its kind: a text field per setting, a secret one
 * as a password field that is never filled in, shows whether it is set and keeps its
 * value unless another is typed.
 */
export function ChannelForm({
  kind,
  channel,
  onSubmit,
  onCancel,
}: {
  kind: ChannelKind;
  channel?: Channel;
  onSubmit: (values: ChannelFormValues) => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(channel?.name ?? kindLabels[kind.kind]);
  const [values, setValues] = useState<Record<string, string>>(() => ({ ...channel?.settings }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const settings: Record<string, string> = {};
    const secrets: Record<string, string> = {};
    for (const s of kind.settings) {
      const v = values[s.id] ?? '';
      if (v !== '') (s.secret ? secrets : settings)[s.id] = v;
    }
    onSubmit({ name: name.trim(), settings, secrets });
  };
  return (
    <form
      onSubmit={submit}
      aria-label={channel ? `${channel.name} settings` : `New ${kindLabels[kind.kind]} channel`}
      className="flex flex-col gap-2 rounded border border-border p-3"
    >
      <label className="flex flex-col text-sm">
        Name
        <input
          required
          maxLength={100}
          value={name}
          onChange={(e) => setName(e.target.value)}
          className={field}
        />
      </label>
      {kind.settings.map((s) => {
        const set = channel?.secrets.includes(s.id);
        return (
          <label key={s.id} className="flex flex-col text-sm">
            {s.title}
            <input
              type={s.secret ? 'password' : 'text'}
              autoComplete={s.secret ? 'new-password' : 'off'}
              required={s.required && !set}
              placeholder={set ? 'set' : ''}
              value={values[s.id] ?? ''}
              onChange={(e) => setValues((old) => ({ ...old, [s.id]: e.target.value }))}
              className={field}
            />
          </label>
        );
      })}
      <div className="flex gap-2">
        <button type="submit" className="rounded border border-border px-2 py-1">
          {channel ? 'Save' : 'Add'}
        </button>
        <button type="button" onClick={onCancel} className="rounded px-2 py-1">
          Cancel
        </button>
      </div>
    </form>
  );
}
