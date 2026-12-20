// The mark cards of the Ambit Proven strip. Kept as plain TypeScript (no JSX, no local runtime imports) so the
// render test in site/scripts/home-proven.test.mjs can render it with React without a JSX transform.
// site/src/data/ambit-proven.json shape: { version, checkedAt, marks: [{ id, label, value, detail, href }] }.
// A mark with an empty value is not rendered; at most 8 marks are shown.
import {createElement} from 'react';
import type {ReactNode} from 'react';
import type {ProvenData} from '../../data/ambit-proven';

const MAX_MARKS = 8;

export default function ProvenMarks({data}: {data: ProvenData}): ReactNode {
  const marks = data.marks.filter((mark) => mark.value.trim() !== '').slice(0, MAX_MARKS);
  return createElement(
    'ul',
    {className: 'mgrid'},
    marks.map((mark) =>
      createElement(
        'li',
        {key: mark.id},
        createElement(
          'a',
          {className: 'mm', href: mark.href},
          createElement('span', {className: 'n'}, mark.label),
          createElement('b', null, mark.value),
          createElement('span', {className: 'lw'}, mark.detail),
        ),
      ),
    ),
  );
}
