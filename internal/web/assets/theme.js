(() => {
  try {
    const saved = localStorage.getItem("color-scheme");
    const meta = document.querySelector('meta[name="color-scheme"]');
    if (meta && (saved === "light" || saved === "dark")) {
      meta.content = saved;
    }
  } catch {
    // Storage unavailable; keep default "light dark" system preference.
  }

  window.addEventListener("storage", (event) => {
    if (event.key !== "color-scheme") return;
    const meta = document.querySelector('meta[name="color-scheme"]');
    if (!meta) return;
    meta.content =
      event.newValue === "light" || event.newValue === "dark"
        ? event.newValue
        : "light dark";
  });
})();
