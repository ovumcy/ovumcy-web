### Fixed

- **Keyboard focus is visible on every control.** The skip link, language switcher, password toggle, toggles, toast close button and other controls drew their focus ring in faint translucent colours, and the cycle-length slider and symptom icons showed focus only as a soft shadow that disappears in Windows high-contrast mode. They now all use the solid focus colour, and the dark-theme ring is lighter so it stands out next to primary buttons too.
- **The confirmation dialog's buttons always have a name.** "Cancel" and "Yes, delete" are now part of the page itself in your language, instead of appearing only once the dialog's script has run.
- **Screen readers hear the dashboard's cycle map once, not day by day.** The map used to announce every day of the cycle as a separate image. Its spoken summary now also says which days have a logged entry, so the individual days are hidden from screen readers.
