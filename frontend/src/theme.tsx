import { Icon } from './icons';

const themeKey = 'factory.theme';

function applyTheme(theme: string | null) {
  if (theme === 'light' || theme === 'dark') document.documentElement.dataset.theme = theme;
  else delete document.documentElement.dataset.theme;
}

try {
  applyTheme(localStorage.getItem(themeKey));
} catch {
  // Storage may be blocked. Keep following the system preference.
}

export function chooseTheme(theme: string) {
  applyTheme(theme);
  try {
    localStorage.setItem(themeKey, theme);
  } catch {
    // The selection still applies to this page.
  }
}

export function ThemeSwitch() {
  return (
    <div className="theme" role="radiogroup" aria-label="Theme">
      Theme
      <div className="theme-options">
        {([['Light', 'sun'], ['Dark', 'moon'], ['System', 'monitor']] as const).map(([label, icon]) => (
          <label key={icon} title={label}>
            <input type="radio" name="theme" aria-label={label} value={label.toLowerCase()}
              defaultChecked={(document.documentElement.dataset.theme ?? 'system') === label.toLowerCase()}
              onChange={event => chooseTheme(event.currentTarget.value)} />
            <Icon name={icon} />
          </label>
        ))}
      </div>
    </div>
  );
}
