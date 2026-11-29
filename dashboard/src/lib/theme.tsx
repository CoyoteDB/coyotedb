// The system's light or dark theme until the person picks one with the
// toggle; their choice is then remembered per browser (audit B11).
// public/theme-init.js applies it before first paint.
import { useEffect, useState } from 'preact/hooks';
import * as I from '../components/icons';

const KEY = 'coyote-theme';
type Theme = 'light' | 'dark';

export function currentTheme(): Theme {
  return document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light';
}

function saved(): Theme | null {
  try {
    const v = localStorage.getItem(KEY);
    return v === 'dark' || v === 'light' ? v : null;
  } catch {
    return null;
  }
}

function apply(t: Theme): void {
  if (t === 'dark') document.documentElement.dataset.theme = 'dark';
  else delete document.documentElement.dataset.theme;
}

export function setTheme(t: Theme): void {
  apply(t);
  try {
    localStorage.setItem(KEY, t);
  } catch {
    /* private mode: the choice lasts for this page only */
  }
}

export function ThemeToggle() {
  const [t, setT] = useState(currentTheme);
  // Follow the system while the person has not chosen.
  useEffect(() => {
    const mq = window.matchMedia?.('(prefers-color-scheme: dark)');
    if (!mq) return;
    const onChange = () => {
      if (saved()) return;
      const next: Theme = mq.matches ? 'dark' : 'light';
      apply(next);
      setT(next);
    };
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, []);
  const next = t === 'dark' ? 'light' : 'dark';
  return (
    <button
      type="button"
      class="icon-btn"
      aria-label={`Switch to ${next} theme`}
      title={`Switch to ${next} theme`}
      onClick={() => {
        setTheme(next);
        setT(next);
      }}
    >
      {t === 'dark' ? <I.Sun /> : <I.Moon />}
    </button>
  );
}
