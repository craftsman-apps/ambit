import { createContext, useContext, useState, type ReactNode } from "react";

// What the Sessions list and a replay tell each other when the person moves between them: the card that was opened (the list gives it the focus
// again on Back or Esc), the list's choices (the replay's Back link returns to them), and one note that the list says once after an address of the
// replay was dropped. One object for the whole page, made by the provider in main.tsx; changing it does not draw anything again, which is meant.
export type Opened = { address: string; list: string; note: string };

const Nav = createContext<Opened | null>(null);

export function SessionsNavProvider({ children }: { children: ReactNode }) {
  const [opened] = useState<Opened>(() => ({ address: "", list: "", note: "" }));
  return <Nav.Provider value={opened}>{children}</Nav.Provider>;
}

export function useOpened(): Opened {
  const o = useContext(Nav);
  if (!o) throw new Error("useOpened needs a SessionsNavProvider above it (main.tsx)");
  return o;
}
