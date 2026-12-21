// The term note: a technical word with a dotted underline. Tap, click, Enter or mouse hover opens a note with one or two plain
// sentences and a link "All terms" to /glossary. Only the first use of a term on a page is a note; later uses are plain text.
// Plain TypeScript without JSX, so that site/scripts/terms.test.mjs can render it with React in node.
// An unknown id throws, so the build fails. A term inside a link cannot be seen while rendering: scripts/check-terms.mjs finds it
// in the built pages (a button inside a link is invalid HTML).
import {Fragment, createContext, createElement, useContext, useId, useRef, useState} from 'react';
import type {MouseEvent, PointerEvent, ReactNode, SyntheticEvent} from 'react';
import {TERMS} from '../../data/terms.ts';

// The first Term of each id on the page owns the note. Keyed by React id, so a re-render keeps the same owner.
const Scope = createContext<Map<string, string> | null>(null);

export function TermPage({children}: {children?: ReactNode}): ReactNode {
  const [owners] = useState(() => new Map<string, string>());
  return createElement(Scope.Provider, {value: owners}, children);
}

export function termEntry(id: string) {
  const entry = Object.hasOwn(TERMS, id) ? TERMS[id] : undefined;
  if (!entry) throw new Error(`Unknown term "${id}": add it to site/src/data/terms.ts`);
  return entry;
}

function place(button: HTMLElement, note: HTMLElement) {
  const r = button.getBoundingClientRect();
  note.style.top = `${Math.max(8, Math.min(r.bottom + 6, window.innerHeight - note.offsetHeight - 8))}px`;
  note.style.left = `${Math.max(8, Math.min(r.left, window.innerWidth - note.offsetWidth - 8))}px`;
}

export function Term({id, children}: {id: string; children?: ReactNode}): ReactNode {
  const entry = termEntry(id);
  const owners = useContext(Scope);
  const me = useId();
  const button = useRef<HTMLButtonElement>(null);
  const note = useRef<HTMLSpanElement>(null);
  const hover = useRef(false);
  if (owners && !owners.has(id)) owners.set(id, me);
  const label = children ?? entry.title;
  if (owners && owners.get(id) !== me) return createElement(Fragment, null, label);

  const closeOnScroll = () => note.current?.hidePopover();
  const onToggle = (e: SyntheticEvent) => {
    const open = (e.nativeEvent as ToggleEvent).newState === 'open';
    if (open && button.current && note.current) place(button.current, note.current);
    if (open) window.addEventListener('scroll', closeOnScroll, {passive: true, once: true});
    else { hover.current = false; window.removeEventListener('scroll', closeOnScroll); }
  };
  const noteId = `tn${me.replace(/[^a-zA-Z0-9]/g, '')}`;
  return createElement(
    Fragment,
    null,
    createElement('button', {
      ref: button, type: 'button', className: 'term', 'data-term': id, popoverTarget: noteId, 'aria-describedby': noteId,
      onPointerEnter: (e: PointerEvent) => {
        if (e.pointerType === 'mouse' && note.current && !note.current.matches(':popover-open')) { hover.current = true; note.current.showPopover(); }
      },
      onPointerLeave: () => { if (hover.current) note.current?.hidePopover(); },
      onClick: (e: MouseEvent) => { if (hover.current) { hover.current = false; e.preventDefault(); } },
    }, label),
    createElement(
      'span',
      {ref: note, id: noteId, className: 'tn', popover: 'auto', role: 'note', onToggle},
      createElement('b', null, entry.title),
      entry.text, ' ',
      createElement('a', {href: `/glossary#${id}`}, 'All terms'),
    ),
  );
}
