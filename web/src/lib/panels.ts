import { useCallback, useState, useSyncExternalStore } from "react";

// The three layouts of the console (issue #481): the width decides how the menu and the right column behave.
//   wide   1280 px and wider: menu open, right column beside the list, both resizable.
//   tablet 768 to 1279 px:    menu is a rail (page lists open as layers), right column is a drawer over the list.
//   phone  under 768 px:      menu is a drawer opened from the top bar, right column is below the list or not used.
export type Layout = "wide" | "tablet" | "phone";

const WIDE = "(min-width: 1280px)";
const TABLET = "(min-width: 768px)";

function subscribe(cb: () => void) {
  const queries = [matchMedia(WIDE), matchMedia(TABLET)];
  queries.forEach((q) => q.addEventListener("change", cb));
  return () => queries.forEach((q) => q.removeEventListener("change", cb));
}
const snapshot = (): Layout => (matchMedia(WIDE).matches ? "wide" : matchMedia(TABLET).matches ? "tablet" : "phone");

export const useLayout = () => useSyncExternalStore(subscribe, snapshot);

// A value kept in this browser (local storage), like the color mode. Storage can be blocked: then the value lasts
// until reload.
export function useStored<T>(key: string, initial: T, valid: (v: unknown) => v is T): [T, (v: T) => void] {
  const [value, setValue] = useState<T>(() => {
    try {
      const raw = localStorage.getItem(key);
      if (raw !== null) {
        const v: unknown = JSON.parse(raw);
        if (valid(v)) return v;
      }
    } catch { /* blocked or damaged: use the default */ }
    return initial;
  });
  const set = useCallback((v: T) => {
    setValue(v);
    try { localStorage.setItem(key, JSON.stringify(v)); } catch { /* blocked: lasts until reload */ }
  }, [key]);
  return [value, set];
}

export const clamp = (n: number, min: number, max: number) => Math.min(max, Math.max(min, n));
export const isNumber = (v: unknown): v is number => typeof v === "number" && Number.isFinite(v);

// What the middle (tablet) layout saves for the menu: only whether the rail is collapsed. It has no resize handle, so no
// width. An older record that also has a width is still valid: the width is ignored and is not written back (#712).
export const isRailSaved = (v: unknown): v is { collapsed: boolean } =>
  !!v && typeof v === "object" && typeof (v as { collapsed?: unknown }).collapsed === "boolean";
