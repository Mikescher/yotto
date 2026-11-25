/** Parses the element's data-props JSON (templ.JSONString). */
export function readProps<T>(el: HTMLElement, fallback: T): T {
  const raw = el.dataset.props;
  if (!raw) return fallback;
  try {
    return { ...fallback, ...(JSON.parse(raw) as T) };
  } catch (err) {
    console.error("invalid data-props", el, err);
    return fallback;
  }
}

/** Parses a <script type="application/json" id="…"> block (templ.JSONScript). */
export function jsonScript<T>(id: string): T | undefined {
  const el = document.getElementById(id);
  if (!el || !el.textContent) return undefined;
  try {
    return JSON.parse(el.textContent) as T;
  } catch (err) {
    console.error(`invalid JSON in #${id}`, err);
    return undefined;
  }
}
