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

  const autos: Array<{list: HTMLElement; start: () => void; stop: () => void; playing: () => boolean}> = [];
  const stillButtons = Array.from(root.querySelectorAll<HTMLElement>('[data-still]'));
  const syncStill = () => {
    const playing = autos.some((a) => a.playing());
    const still = autos.length > 0 && !playing;
    if (autos.length > 0) root.classList.toggle('still', still);
    stillButtons.forEach((b) => {
      if (reduce) { b.hidden = true; return; }
      b.hidden = false;
      b.setAttribute('aria-pressed', String(still));
      b.textContent = still ? 'Play motion' : 'Pause motion';
    });
  };

  // Tabs: [data-tabs] holds role=tab buttons whose aria-controls name the panels. data-auto=<ms> advances on its own
  // until the reader points at or focuses anything in the walkthrough, picks a tab or presses Pause motion.
  root.querySelectorAll<HTMLElement>('[data-tabs]').forEach((list) => {
    const tabs = Array.from(list.querySelectorAll<HTMLElement>('[role="tab"]'));
    let timer: ReturnType<typeof setInterval> | undefined;
    off.push(() => { if (timer) clearInterval(timer); });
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
      syncStill();
    };
    const startAuto = () => {
      if (reduce || timer) return;
      list.classList.remove('paused');
      timer = setInterval(() => {
        const i = tabs.findIndex((t) => t.getAttribute('aria-selected') === 'true');
        select(tabs[(i + 1) % tabs.length], false);
      }, Math.max(1000, parseInt(list.getAttribute('data-auto') || '6000', 10)));
      syncStill();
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
      autos.push({list, start: startAuto, stop: stopAuto, playing: () => timer !== undefined});
      const scope = list.closest('section') || root;
      on(scope, 'focusin', (e: FocusEvent) => {
        const target = e.target instanceof Element ? e.target : null;
        if (target && target.closest('[data-still]')) return;
        stopAuto();
      });
      on(scope, 'pointerenter', stopAuto);
      if (reduce) list.classList.add('paused');
      else startAuto();
    }
  });

  // Pause motion: stops every auto-advancing strip; Play motion resumes it. Hidden under reduced motion.
  stillButtons.forEach((b) => {
    if (reduce) b.hidden = true;
    on(b, 'click', () => {
      if (reduce) return;
      const playing = autos.some((a) => a.playing());
      autos.forEach((a) => { if (playing) a.stop(); else a.start(); });
      syncStill();
    });
  });
  syncStill();

  // Copy buttons: data-copy holds the text. Icon buttons show a check mark; text buttons say "Copied" or "Copy failed"
  // for a moment, and the same polite status region announces either result for screen readers.
  const copyStatus = root.querySelector<HTMLElement>('[data-copy-status]');
  root.querySelectorAll<HTMLElement>('[data-copy]').forEach((b) => {
    const label = b.getAttribute('aria-label') || '';
    const icon = b.querySelector('svg') !== null;
    const text = b.textContent || '';
    let reset: ReturnType<typeof setTimeout> | undefined;
    off.push(() => { if (reset) clearTimeout(reset); });
    const show = (ok: boolean) => {
      if (reset) clearTimeout(reset);
      const message = ok ? 'Copied' : 'Copy failed';
      b.classList.toggle('ok', ok);
      b.classList.toggle('err', !ok);
      if (icon) b.setAttribute('aria-label', message);
      else b.textContent = message;
      if (copyStatus) copyStatus.textContent = message;
      reset = setTimeout(() => {
        b.classList.remove('ok', 'err');
        if (icon) b.setAttribute('aria-label', label);
        else b.textContent = text;
        if (copyStatus) copyStatus.textContent = '';
      }, 1600);
    };
    on(b, 'click', () => {
      const value = b.getAttribute('data-copy') || '';
      if (!navigator.clipboard?.writeText) { show(false); return; }
      try {
        navigator.clipboard.writeText(value).then(() => show(true), () => show(false));
      } catch {
        show(false);
      }
    });
  });

  return () => off.forEach((f) => f());
}
