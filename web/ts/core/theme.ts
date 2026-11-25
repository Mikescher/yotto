import { prefs } from "./prefs";

export type Theme = "system" | "light" | "dark";

// views/layout.templ (themeInitJS) reads the same key before first paint
const KEY = "theme";
export const THEME_EVENT = "yotto:theme";

declare global {
  interface DocumentEventMap {
    [THEME_EVENT]: CustomEvent<Theme>;
  }
}

function normalize(v: unknown): Theme {
  return v === "light" || v === "dark" ? v : "system";
}

export function getTheme(): Theme {
  return normalize(prefs.get<unknown>(KEY, null));
}

function apply(t: Theme): void {
  const root = document.documentElement;
  if (t === "system") delete root.dataset.theme;
  else root.dataset.theme = t;
  document.dispatchEvent(new CustomEvent<Theme>(THEME_EVENT, { detail: t }));
}

export function setTheme(t: Theme): void {
  if (t === "system") prefs.remove(KEY);
  else prefs.set(KEY, t);
  apply(t);
}

/** Follows theme changes made in other tabs. */
export function initTheme(): void {
  window.addEventListener("storage", (e) => {
    if (e.key === prefs.storageKey(KEY) || e.key === null) apply(getTheme());
  });
}
