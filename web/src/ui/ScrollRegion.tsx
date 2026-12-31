// SPDX-License-Identifier: AGPL-3.0-only

import type { ReactNode } from 'react';

/**
 * A data table's box, scrolled sideways on a narrow window instead of the page (WCAG 1.4.10
 * exempts tables) and focusable, so the keyboard scrolls it too.
 */
export function ScrollRegion({
  label,
  className = '',
  children,
}: {
  label: string;
  className?: string;
  children: ReactNode;
}) {
  return (
    // biome-ignore lint/a11y/noNoninteractiveTabindex: a scrolled region must take focus to be scrolled by keyboard.
    <section tabIndex={0} aria-label={label} className={`overflow-x-auto ${className}`}>
      {children}
    </section>
  );
}
