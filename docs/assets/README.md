# Brand Assets · owl Identity v1.0

The owl mark: an owl wearing round glasses, a graduation cap and a bow tie, standing on
a line of text. Original vector artwork (not derived from the Go Gopher). Colors:
primary `#00ADD8`, wing `#0089AC`, facial disc `#FFF7E8`, outline `#0E2A3A`.

## Files

| File | Use |
|---|---|
| `mark-color.svg` | Primary mark, color. Preferred for README / site / pkg.go.dev |
| `mark-reverse.svg` | Dark-background version (white outline); do not place on white |
| `mark-mono.svg` | Monochrome version for print / watermark |
| `lockup-horizontal.svg` | Horizontal lockup: mark + owl wordmark + English tagline (vector source) |
| `lockup-horizontal.png` | Rasterized lockup — **use this for README headers**: pkg.go.dev's image pipeline does not serve SVG, and this PNG renders reliably on GitHub |
| `lockup-vertical.svg` | Vertical lockup, same elements stacked |
| `mark-512.png` | Color mark, 512 px transparent PNG (when SVG is not suitable) |

## Usage rules

- **Spacing**: gap between mark and wordmark ≥ 0.5 × mark height; clear space on all
  sides ≥ 0.25 × mark height.
- **Minimum size**: mark 32 px; horizontal lockup width ≥ 240 px.
- **Dark backgrounds**: use `mark-reverse` with a white wordmark; do not use the color
  mark directly.
- **Don'ts**: no stretching, rotating, recoloring, drop shadows or altering the glasses.

The wordmark is **owl** (lowercase); the tagline is "UNIVERSAL DOCUMENT PARSING".
No Chinese text is used inside the logo. In the SVG files the wordmark and tagline are
live system sans-serif text (not outlined, so rendering depends on platform fonts); use
the PNG lockup for README headers. Convert text to outlines before professional print.
