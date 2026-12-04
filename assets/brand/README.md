# AI比价 launcher artwork

The website and desktop launchers use the same two-colour 比 mark. These six files are byte-for-byte copies of `chu-aibj/design/assets` at commit `30f3e0e8a6609122246fdaecef7aebb2e1ad0cba`. The website selects `icon.svg` for its brand icon in `apps/web/brand-assets.ts`.

* `icon.svg` is the application icon master. Its SHA-256 is `1e6c457c9c8f0153dd1b5ec3035b90d419749db3f0aa637f4c5fa3a7cf18cd6d`.
* `favicon.svg` is the simplified mark for small displays. The website's `design/export-assets.py` renders this version at 16, 32 and 48 pixels and the application master at 512 pixels. The corresponding PNG files here preserve those approved exports.

The SVGs use filled and stroked paths. All artwork needed to build the launchers is included here. The macOS build uses the native `sips` and `iconutil` tools to produce the standard and Retina icon representations.
