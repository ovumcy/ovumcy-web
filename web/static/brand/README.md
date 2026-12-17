# Ovumcy Brand Assets

Files:
- `ovumcy-icon.svg`: the egg symbol for light backgrounds (`/static/favicon.svg` is its
  small-size cut, with wider gaps that stay open at 16–24 px)
- `ovumcy-icon-dark.svg`: the symbol for dark backgrounds
- `ovumcy-logo-horizontal.svg`: lockup (symbol + curved wordmark) for light backgrounds
- `ovumcy-logo-horizontal-dark.svg`: lockup for dark backgrounds
- `ovumcy-botanical.svg`: the flower spray on the sign-in, registration and not-found screens;
  decorative (`alt=""`), one file for both themes

The wordmark is outlined, so no font is needed. The header renders both lockups as separate
`<img>` elements and shows one per theme; separate images keep each file's gradient ids from
colliding.

Palette (light-background assets):
- Outer wrap: `#6226A7` → `#9455D9` → `#BE96F3`
- Cover: `#AD5EDA` → `#F66C93` → `#FF9A7C`
- Core: `#FF9B7F` → `#FC5679`
- Wordmark: `#351D45`

The `-dark.svg` assets lighten the wrap (`#9863E5` → `#B78AF8` → `#BE96F3`) and the cover's start
(`#C689F7`), keep the core, and set the wordmark to `#FFF8EF`.

Usage notes:
- The SVGs carry no `<style>`, script or external reference: the Content Security Policy
  (`style-src 'self'`) is sent on static responses too, so an inline style block would be refused.
- Tab, home-screen and app icons show the symbol only, and the PNG and ICO icons keep their padding —
  do not replace them with a tightly cropped symbol.
- No icon ever shows a cycle phase, a date or any other data.
