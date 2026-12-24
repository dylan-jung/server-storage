# cabinet brand

## Name

`cabinet`, lowercase. Weight 700, letter-spacing -0.04em beside the mark.

## Mark

A `c` written in one stroke that runs on into an underline: the letter sits
on a shelf. It follows the same rules as the labbook mark, so the two read as
one family, and differs in outline (wide and low where labbook's is tall and
narrow) and in colour, so they are not mistaken for each other.

- One stroke, width 2.9 on a 32 grid, round ends and joins. Never filled,
  slanted or shadowed.
- One colour: blue `#2456c9` on light, `#7da2f0` on dark, cream `#fbfaf6` on
  the blue tile.
- The gap between mark and name is a third of the mark's width.

| File | Use |
|---|---|
| `brand/mark.svg`, `brand/mark-dark.svg` | the mark on light and dark grounds |
| `brand/mark-mono.svg` | one colour (`currentColor`) |
| `brand/app-icon.svg` | app icon: blue rounded square, cream stroke |
| `web/public/favicon.svg` | favicon, the same at 32 |

On screen the stroke is drawn by `Logo` in `web/src/ui.tsx`. Change the
stroke in all of these together.
