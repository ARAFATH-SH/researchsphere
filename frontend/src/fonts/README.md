# Fonts

Source Sans 3, the design's font, self-hosted so that `next dev` and `next build` never reach
fonts.googleapis.com (`docs/decisions.md`, 2026-11-25). `src/app/layout.tsx` loads these files
with `next/font/local`.

| File | Weight |
| --- | --- |
| `SourceSans3-Regular.woff2` | 400 |
| `SourceSans3-Medium.woff2` | 500 |
| `SourceSans3-Bold.woff2` | 700 |

Licence: SIL Open Font License 1.1, copyright Adobe; see `OFL.txt`.

Each file holds Google Fonts' **latin and latin-ext** subsets together (one file per weight,
because `next/font/local` cannot give each file its own `unicode-range`).

## Where they come from

`ofl/sourcesans3/SourceSans3[wght].ttf` and `OFL.txt` of
[google/fonts](https://github.com/google/fonts) at commit
`6ebe737e44fd64ee736bbc6feed6136a6dbfd222`: the variable font Google Fonts serves its files
from. The unicode ranges are Google's `latin` and `latin-ext` ranges for Source Sans 3 (css2 API,
2026-11-25).

## Regenerate

Run in an empty temporary folder; needs `uv` (fonttools is fetched for the run only, it is not
a project dependency).

```sh
SHA=6ebe737e44fd64ee736bbc6feed6136a6dbfd222
curl -fL -o 'SourceSans3[wght].ttf' "https://raw.githubusercontent.com/google/fonts/$SHA/ofl/sourcesans3/SourceSans3%5Bwght%5D.ttf"
curl -fL -o OFL.txt "https://raw.githubusercontent.com/google/fonts/$SHA/ofl/sourcesans3/OFL.txt"
FT="uvx --from fonttools[woff]==4.60.1"
UNI="U+0000-00FF,U+0131,U+0152-0153,U+02BB-02BC,U+02C6,U+02DA,U+02DC,U+0304,U+0308,U+0329,U+2000-206F,U+20AC,U+2122,U+2191,U+2193,U+2212,U+2215,U+FEFF,U+FFFD,U+0100-02BA,U+02BD-02C5,U+02C7-02CC,U+02CE-02D7,U+02DD-02FF,U+1D00-1DBF,U+1E00-1E9F,U+1EF2-1EFF,U+2020,U+20A0-20AB,U+20AD-20C4,U+2113,U+2C60-2C7F,U+A720-A7FF"
for w in 400:Regular 500:Medium 700:Bold; do
  $FT fonttools varLib.instancer 'SourceSans3[wght].ttf' "wght=${w%%:*}" --update-name-table -q -o "SourceSans3-${w##*:}.ttf"
  $FT pyftsubset "SourceSans3-${w##*:}.ttf" --unicodes="$UNI" --layout-features='*' --name-IDs='*' \
    --flavor=woff2 --output-file="SourceSans3-${w##*:}.woff2"
done
```

Then copy the three `.woff2` files and `OFL.txt` here.
