# AI比价 launcher artwork

The desktop launchers use the same two-colour 比 mark as the AI比价 website. This directory contains both SVG originals and the four PNG exports used to build the launchers.

* `icon.svg` is the application icon master. Its SHA-256 is `1e6c457c9c8f0153dd1b5ec3035b90d419749db3f0aa637f4c5fa3a7cf18cd6d`.
* `favicon.svg` is the simplified mark for small displays. The 16, 32 and 48 pixel PNGs use this version. The 512 pixel PNG uses `icon.svg`.

The SVGs use filled and stroked paths. All artwork needed to build the launchers is included here. The macOS build uses the native `sips` and `iconutil` tools to produce the standard and Retina icon representations.
