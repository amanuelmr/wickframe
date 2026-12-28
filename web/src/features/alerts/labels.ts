// SPDX-License-Identifier: AGPL-3.0-only

import type {
  AlertCondition,
  AlertConditionOp,
  AlertOperand,
  AlertSettingsPolicy,
  ChannelKindKind,
  Descriptor,
} from '../../api/generated/wickframe';
import { indicatorLabel } from '../indicators/spec';

export const opLabels: Record<AlertConditionOp, string> = {
  crosses_above: 'crosses above',
  crosses_below: 'crosses below',
  crosses: 'crosses',
  greater_than: 'is above',
  less_than: 'is below',
  enters_channel: 'enters the channel',
  exits_channel: 'exits the channel',
  moves_up_pct: 'moves up by',
  moves_down_pct: 'moves down by',
};

export const policyLabels: Record<AlertSettingsPolicy, string> = {
  once: 'Once, then pause',
  once_per_bar: 'Once per bar',
  once_per_bar_close: 'Once per bar, on its close',
  every_time: 'Every time it becomes true',
};

/** An operand as the user reads it, such as "RSI 14 close" or "70". */
export function operandLabel(o: AlertOperand, catalogue: Descriptor[] = []): string {
  if (o.kind === 'price') return 'Price';
  if (o.kind === 'value') return String(o.value);
  if (o.kind === 'line') return 'a line';
  const d = catalogue.find((x) => x.id === o.indicator);
  const label = indicatorLabel(d, { id: o.indicator ?? '', params: o.params ?? {} });
  return d && d.outputs.length > 1 ? `${label} ${o.output}` : label;
}

/** A condition as a sentence, such as "Price crosses above 100". */
export function conditionLabel(c: AlertCondition, catalogue: Descriptor[] = []): string {
  const a = operandLabel(c.a, catalogue);
  const op = opLabels[c.op];
  if (c.drawing) return `${a} ${drawnOpLabel(c.op)} a drawing`;
  switch (c.op) {
    case 'enters_channel':
    case 'exits_channel':
      return `${a} ${op} ${c.b && operandLabel(c.b, catalogue)} to ${c.upper && operandLabel(c.upper, catalogue)}`;
    case 'moves_up_pct':
    case 'moves_down_pct':
      return `${a} ${op} ${c.percent}% in ${c.bars} bars`;
    default:
      return `${a} ${op} ${c.b && operandLabel(c.b, catalogue)}`;
  }
}

/** A condition on a drawing as the user reads it, before what it is drawn on. */
export function drawnOpLabel(op: AlertConditionOp): string {
  if (op === 'enters_channel') return 'enters';
  if (op === 'exits_channel') return 'exits';
  return opLabels[op];
}

export const kindLabels: Record<ChannelKindKind, string> = {
  webhook: 'Webhook',
  email: 'Email',
  telegram: 'Telegram',
  discord: 'Discord',
  ntfy: 'ntfy',
};
