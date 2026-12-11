import type { Page } from "@playwright/test";

// The console menu shows one section's pages at a time (issue #493), so a test that opens a page from another section
// first chooses that section. The pages of each section, in menu order (admin):
export const MENU = {
  Govern: ["Overview", "Models", "Access rules", "MCP servers", "Budgets"],
  Evidence: ["Audit", "Sessions", "Usage", "Savings"],
  You: ["My connections", "My keys", "Agents"],
  Settings: ["Sign-in", "Apps", "All keys", "Service accounts", "Offboarding", "Evidence export", "Content capture", "Dependencies"],
} as const;

export const menu = (page: Page) => page.getByRole("navigation", { name: "Console" });

// Opens a page by its menu name (a string matches like Playwright does: a part of the name, any case; or a RegExp).
// The menu is open at the default 1280 px width; the section's button is clicked only when its list is not shown.
export async function goTo(page: Page, name: string | RegExp) {
  const nav = menu(page);
  const link = nav.getByRole("link", { name });
  if (!(await link.first().isVisible())) {
    const hit = (p: string) => (typeof name === "string" ? p.toLowerCase().includes(name.toLowerCase()) : name.test(p));
    const section = Object.entries(MENU).find(([, pages]) => pages.some(hit))?.[0];
    if (!section) throw new Error(`no menu page matches ${name}`);
    await nav.getByRole("button", { name: new RegExp(`^${section}`) }).click();
  }
  await link.first().click();
}
