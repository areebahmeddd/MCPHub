const root = document.documentElement;
const key = "superbox-theme";
let sweep;

function apply(theme) {
  root.dataset.theme = theme;
  for (const meta of document.querySelectorAll('meta[name="theme-color"]')) {
    meta.media = meta.dataset.for === theme ? "all" : "not all";
  }
}

try {
  const saved = localStorage.getItem(key);
  if (saved === "light" || saved === "dark") apply(saved);
} catch {}

document.addEventListener("click", ({ target, clientX, clientY }) => {
  if (sweep && target === root) {
    sweep.skipTransition();
    const under = document.elementFromPoint(clientX, clientY);
    under?.closest("a, button, label")?.click();
    return;
  }
  if (!target.closest("[data-theme-toggle]")) return;
  const dark = matchMedia("(prefers-color-scheme: dark)").matches;
  const current = root.dataset.theme ?? (dark ? "dark" : "light");
  const next = current === "dark" ? "light" : "dark";
  const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (still || !document.startViewTransition) {
    apply(next);
  } else {
    sweep = document.startViewTransition(() => apply(next));
    sweep.ready.catch(() => {});
  }
  try {
    localStorage.setItem(key, next);
  } catch {}
});
