// The homepage's small interactions: tabs, copy buttons, and the hero diagram (wires from each group card into the
// Ambit box, with pulses in step with the lamps). The page is rendered once by React; these only change classes and
// attributes that React does not manage. attach() returns the cleanup for when the reader leaves the page.

const STEP = 6000;   // one lamp cycle in the CSS (.gates .lb, 6 s)

export function attach(root: HTMLElement): () => void {
  const off: Array<() => void> = [];
  const on = <K extends keyof HTMLElementEventMap>(el: EventTarget, type: K | string, fn: (e: any) => void) => {
    el.addEventListener(type, fn);
    off.push(() => el.removeEventListener(type, fn));
  };
  let reduce = false;
  try { reduce = matchMedia('(prefers-reduced-motion: reduce)').matches; } catch { /* old browser: animate */ }

  const stops: Array<() => void> = [];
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
    stops.push(stopAuto);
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

  // Pause motion (WCAG 2.2.2): freezes the CSS animations, which also stops the hero pulses, and the slideshow.
  root.querySelectorAll<HTMLElement>('[data-still]').forEach((b) => {
    on(b, 'click', () => {
      const still = root.classList.toggle('still');
      b.setAttribute('aria-pressed', String(still));
      b.textContent = still ? 'Play motion' : 'Pause motion';
      if (still) stops.forEach((f) => f());
    });
  });

  // Copy buttons: data-copy holds the text. The label says "Copied" for a moment, for screen readers too.
  root.querySelectorAll<HTMLElement>('[data-copy]').forEach((b) => {
    const label = b.getAttribute('aria-label') || '';
    on(b, 'click', () => {
      const text = b.getAttribute('data-copy') || '';
      const done = () => {
        b.classList.add('ok'); b.setAttribute('aria-label', 'Copied');
        setTimeout(() => { b.classList.remove('ok'); b.setAttribute('aria-label', label); }, 1600);
      };
      // The site is served over HTTPS, where the Clipboard API is available; without it the button does nothing.
      navigator.clipboard?.writeText(text).then(done, () => {});
    });
  });

  const bus = root.querySelector<HTMLElement>('.bus');
  const core = root.querySelector<HTMLElement>('.core');
  if (bus && core) off.push(wires(bus, core, reduce, on));
  return () => off.forEach((f) => f());
}

type Wire = {path: SVGPathElement; len: number; ax: number; ay: number; sq?: SVGElement};

function wires(bus: HTMLElement, core: HTMLElement, reduce: boolean, on: (el: EventTarget, type: string, fn: (e: any) => void) => void): () => void {
  const svg = bus.querySelector<SVGSVGElement>('.wires')!;
  const pulse = core.querySelector<HTMLElement>('.pulse')!;
  const gates = core.querySelector<HTMLElement>('.gates')!;
  const lamp = core.querySelector<HTMLElement>('.gates .lb')!;
  const NS = 'http://www.w3.org/2000/svg';
  const narrow = matchMedia('(max-width:820px)');
  const chips = {L: Array.from(bus.querySelectorAll<HTMLElement>('.from [data-chip]')), R: Array.from(bus.querySelectorAll<HTMLElement>('.to [data-chip]'))};
  const ws = new Map<Element, Wire>();
  let pz: {L?: SVGElement; R?: SVGElement} = {};
  let rxg: SVGElement | null = null;
  let lit: HTMLElement[] = [];
  let raf = 0;
  let alive = true;
  const mk = (n: string, a: Record<string, string | number>, p: Element = svg) => {
    const e = document.createElementNS(NS, n);
    for (const k in a) e.setAttribute(k, String(a[k]));
    p.appendChild(e);
    return e as SVGElement;
  };
  const port = (c: HTMLElement) => c.closest('[data-port]') || c;

  function lay() {
    if (!alive) return;
    lit.forEach((e) => e.classList.remove('on'));
    svg.textContent = ''; ws.clear(); pz = {}; rxg = null; lit = [];
    // the pulse inside the box runs the width of the gate row, on the lamp line
    const w = gates.offsetWidth;
    pulse.style.left = `${gates.offsetLeft + w * 0.1 - 3}px`;
    core.style.setProperty('--runw', `${w * 0.8}px`);
    const b = bus.getBoundingClientRect(), k = core.getBoundingClientRect(), lb = lamp.getBoundingClientRect();
    const y0 = lb.top + lb.height / 2 - b.top;
    pulse.style.top = `${lb.top + lb.height / 2 - k.top - 3}px`;
    if (narrow.matches) return;
    svg.setAttribute('viewBox', `0 0 ${b.width} ${b.height}`);
    (['L', 'R'] as const).forEach((s) => chips[s].forEach((c) => {
      const p = port(c);
      if (ws.has(p)) return;
      const r = p.getBoundingClientRect();
      const ay = r.top + r.height / 2 - b.top;
      const ax = s === 'L' ? r.right - b.left : r.left - b.left;
      const tx = s === 'L' ? k.left - b.left : k.right - b.left;
      const dx = (tx - ax) * 0.5;
      const path = mk('path', {d: `M${ax} ${ay}C${ax + dx} ${ay} ${tx - dx} ${y0} ${tx} ${y0}`, class: 'w'}) as SVGPathElement;
      ws.set(p, {path, len: path.getTotalLength(), ax, ay});
    }));
    ws.forEach((wi) => { wi.sq = mk('rect', {x: wi.ax - 4, y: wi.ay - 4, width: 8, height: 8, rx: 2, class: 'port'}); });
    pz = {L: mk('circle', {r: 3.5, class: 'pz'}), R: mk('circle', {r: 3.5, class: 'pz'})};
    rxg = mk('g', {class: 'rxg'});
    mk('rect', {x: k.right - b.left + 3, y: y0 - 10, width: 3, height: 20, rx: 1, class: 'rx'}, rxg);
    mk('text', {x: k.right - b.left + 11, y: y0 - 8, class: 'rxt'}, rxg).textContent = 'refused';
  }
  lay();
  on(window, 'resize', lay);
  document.fonts?.ready.then(lay);
  if (reduce) return () => { alive = false; };

  const gcd = (a: number, b: number): number => (b ? gcd(b, a % b) : a);
  const pick = (list: HTMLElement[], c: number) => {
    const n = list.length;
    let st = Math.ceil(n / 2);
    while (gcd(st, n) !== 1) st++;
    return list[((c * st) % n + n) % n];
  };
  const move = (s: 'L' | 'R', c: HTMLElement, p: number, out: boolean) => {
    const z = pz[s], w = ws.get(port(c));
    if (!z) return;
    if (!w || p < 0) { z.style.opacity = '0'; return; }
    const pt = w.path.getPointAtLength((out ? 1 - p : p) * w.len);
    z.setAttribute('cx', String(pt.x)); z.setAttribute('cy', String(pt.y)); z.style.opacity = '1';
  };
  const light = (els: HTMLElement[]) => {
    const mark = (e: HTMLElement, v: boolean) => {
      e.classList.toggle('on', v);
      const w = ws.get(port(e));
      if (w) { w.path.classList.toggle('hot', v); w.sq?.classList.toggle('hot', v); }
    };
    lit.forEach((e) => { if (!els.includes(e)) mark(e, false); });
    els.forEach((e) => mark(e, true));
    lit = els;
  };
  const tick = () => {
    const a = lamp.getAnimations ? lamp.getAnimations()[0] : undefined;
    const ct = a ? Number(a.currentTime) : NaN;
    if (Number.isFinite(ct)) {
      const cyc = Math.floor(ct / STEP), t = (ct % STEP) / STEP;
      const refused = cyc % 4 === 3;   // every fourth call is refused inside the box
      const lc = t >= 0.84 ? pick(chips.L, cyc + 1) : pick(chips.L, cyc);
      const rc = pick(chips.R, cyc);
      move('L', lc, t >= 0.84 ? (t - 0.84) / 0.16 : -1, false);                       // arrives as Identify lights
      move('R', rc, !refused && t >= 0.8 && t < 0.96 ? (t - 0.8) / 0.16 : -1, true);  // leaves after Stop
      if (rxg) rxg.style.opacity = refused && t >= 0.8 && t < 0.98 ? '1' : '0';
      const els: HTMLElement[] = [];
      if (t < 0.8 || t >= 0.84) els.push(lc);
      if (!refused && t >= 0.9) els.push(rc);
      light(els);
    }
    raf = requestAnimationFrame(tick);
  };
  raf = requestAnimationFrame(tick);
  return () => { alive = false; cancelAnimationFrame(raf); };
}
