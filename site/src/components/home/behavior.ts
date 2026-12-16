// The homepage's small interactions: tabs, the Pause motion button of the console strip, and copy buttons. The new
// flow diagram is static HTML and SVG, with no script. The page is rendered once by React; these only change classes,
// attributes and text that React does not manage. attach() returns the cleanup for when the reader leaves the page.

export function attach(root: HTMLElement): () => void {
  const off: Array<() => void> = [];
  const on = <K extends keyof HTMLElementEventMap>(el: EventTarget, type: K | string, fn: (e: any) => void) => {
    el.addEventListener(type, fn);
    off.push(() => el.removeEventListener(type, fn));
  };
  let reduce = false;
  try { reduce = matchMedia('(prefers-reduced-motion: reduce)').matches; } catch { /* old browser: animate */ }

  const autos: Array<{list: HTMLElement; start: () => void; stop: () => void}> = [];

  // Tabs: [data-tabs] holds role=tab buttons whose aria-controls name the panels. data-auto=<ms> advances on its own
  // until the reader points at it, focuses it, picks a tab or presses Pause motion.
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
    const stopAuto = () => {
      if (timer) { clearInterval(timer); timer = undefined; }
      list.classList.add('paused');
    };
    const startAuto = () => {
      if (reduce || timer) return;
      timer = setInterval(() => {
        const i = tabs.findIndex((t) => t.getAttribute('aria-selected') === 'true');
        select(tabs[(i + 1) % tabs.length], false);
      }, Math.max(1000, parseInt(list.getAttribute('data-auto') || '6000', 10)));
      off.push(() => { if (timer) clearInterval(timer); });
    };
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
    if (ms) {
      autos.push({list, start: startAuto, stop: stopAuto});
      on(list, 'focusin', stopAuto);
      on(list, 'pointerenter', stopAuto);
      if (reduce) list.classList.add('paused');
      else startAuto();
    }
  });

  // Pause motion: stops the auto-advancing console strip; Play motion resumes it.
  root.querySelectorAll<HTMLElement>('[data-still]').forEach((b) => {
    on(b, 'click', () => {
      const still = root.classList.toggle('still');
      b.setAttribute('aria-pressed', String(still));
      b.textContent = still ? 'Play motion' : 'Pause motion';
      autos.forEach((a) => {
        if (still) a.stop();
        else { a.list.classList.remove('paused'); a.start(); }
      });
    });
  });

  // Copy buttons: data-copy holds the text. Icon buttons show a check mark; text buttons say "Copied" for a moment,
  // and a polite status region announces it for screen readers.
  const copyStatus = root.querySelector<HTMLElement>('[data-copy-status]');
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
        if (copyStatus) copyStatus.textContent = 'Copied';
        setTimeout(() => {
          b.classList.remove('ok');
          if (icon) b.setAttribute('aria-label', label);
          else b.textContent = text;
          if (copyStatus) copyStatus.textContent = '';
        }, 1600);
      };
      // The site is served over HTTPS, where the Clipboard API is available; without it the button does nothing.
      navigator.clipboard?.writeText(value).then(done, () => {});
    });
  });

  return () => off.forEach((f) => f());
}
