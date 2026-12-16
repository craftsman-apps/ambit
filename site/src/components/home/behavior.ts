// The homepage's small interactions: tabs and copy buttons. The new flow diagram is static HTML and SVG, with no
// script. The page is rendered once by React; these only change classes, attributes and text that React does not
// manage. attach() returns the cleanup for when the reader leaves the page.

export function attach(root: HTMLElement): () => void {
  const off: Array<() => void> = [];
  const on = <K extends keyof HTMLElementEventMap>(el: EventTarget, type: K | string, fn: (e: any) => void) => {
    el.addEventListener(type, fn);
    off.push(() => el.removeEventListener(type, fn));
  };
  let reduce = false;
  try { reduce = matchMedia('(prefers-reduced-motion: reduce)').matches; } catch { /* old browser: animate */ }

  // Tabs: [data-tabs] holds role=tab buttons whose aria-controls name the panels. data-auto=<ms> advances on its own
  // until the reader points at it, focuses it, picks a tab or pauses the motion.
  root.querySelectorAll<HTMLElement>('[data-tabs]').forEach((list) => {
    const tabs = Array.from(list.querySelectorAll<HTMLElement>('[role="tab"]'));
    let timer: ReturnType<typeof setInterval> | undefined;
    const select = (btn: HTMLElement, focus: boolean) => {
      tabs.forEach((t) => {
        const sel = t === btn;
        t.setAttribute('aria-selected', String(sel));
        t.tabIndex = sel ? 0 : -1;
        const p = root.querySelector<HTMLElement>(`#${t.getAttribute('aria-controls')}`);
        if (p) p.hidden = !sel;
      });
      if (focus) btn.focus();
    };
    const stopAuto = () => { if (timer) { clearInterval(timer); timer = undefined; } list.classList.add('paused'); };
    tabs.forEach((t, i) => {
      on(t, 'click', () => { stopAuto(); select(t, false); });
      on(t, 'keydown', (e: KeyboardEvent) => {
        const n = tabs.length;
        const j = e.key === 'ArrowRight' ? (i + 1) % n : e.key === 'ArrowLeft' ? (i - 1 + n) % n
          : e.key === 'Home' ? 0 : e.key === 'End' ? n - 1 : -1;
        if (j < 0) return;
        e.preventDefault(); stopAuto();
        select(tabs[j], true);
      });
    });
    const ms = parseInt(list.getAttribute('data-auto') || '0', 10);
    if (ms) { on(list, 'focusin', stopAuto); on(list, 'pointerenter', stopAuto); }
    if (ms && !reduce) {
      timer = setInterval(() => {
        const i = tabs.findIndex((t) => t.getAttribute('aria-selected') === 'true');
        select(tabs[(i + 1) % tabs.length], false);
      }, ms);
      off.push(() => clearInterval(timer));
    } else if (ms) list.classList.add('paused');
  });

  // Copy buttons: data-copy holds the text. Icon buttons show a check mark; text buttons say "Copied" for a moment.
  root.querySelectorAll<HTMLElement>('[data-copy]').forEach((b) => {
    const label = b.getAttribute('aria-label') || '';
    const icon = b.querySelector('svg') !== null;
    const text = b.textContent || '';
    on(b, 'click', () => {
      const value = b.getAttribute('data-copy') || '';
      const done = () => {
        b.classList.add('ok');
        if (icon) b.setAttribute('aria-label', 'Copied');
        else b.textContent = 'Copied';
        setTimeout(() => {
          b.classList.remove('ok');
          if (icon) b.setAttribute('aria-label', label);
          else b.textContent = text;
        }, 1600);
      };
      // The site is served over HTTPS, where the Clipboard API is available; without it the button does nothing.
      navigator.clipboard?.writeText(value).then(done, () => {});
    });
  });

  return () => off.forEach((f) => f());
}
