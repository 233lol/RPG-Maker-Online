import { ref } from "vue";

export type ThemeMode = "dark" | "light";
const THEME_KEY = "rmo_theme";

function readTheme(): ThemeMode {
  try {
    return localStorage.getItem(THEME_KEY) === "light" ? "light" : "dark";
  } catch {
    return "dark";
  }
}

export const theme = ref<ThemeMode>(readTheme());

export function applyTheme(mode: ThemeMode = theme.value) {
  theme.value = mode;
  try {
    const root = document.documentElement;
    root.dataset.theme = mode;
    root.classList.toggle("dark", mode === "dark");
    root.style.colorScheme = mode;
    localStorage.setItem(THEME_KEY, mode);
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute("content", mode === "light" ? "#f2f4fb" : "#0b0d15");
  } catch {
    /* ignore */
  }
}

export function setTheme(mode: ThemeMode) {
  applyTheme(mode);
}

export function toggleTheme() {
  applyTheme(theme.value === "dark" ? "light" : "dark");
}

export function initTheme() {
  applyTheme(theme.value);
}
