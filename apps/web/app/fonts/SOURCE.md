# Inter

The eight `.woff2` files in this folder and `LICENSE.txt` are copied, unchanged, from one npm package. They are
committed so that a build of the dashboard fetches no font.

- Package: `@fontsource-variable/inter`
- Version: `6.0.3`
- Licence: OFL-1.1, the text in `LICENSE.txt` (the package's `LICENSE`). It travels with the files.
- Registry integrity of the package's tarball:
  `sha512-QzlUocp2GxMmIfps17LnUZytDXffgL7UM+1t2h36j0am6bKF1WMsyaBspS5/J3vTF6me+IIyvO0xzKwE82dkDw==`

What was copied: the package's `files/inter-*-wght-normal.woff2`, the upright variable font with the weight axis
(100 to 900), one file for each subset the package ships. `inter.css` holds the eight `@font-face` rules of the
package's `wght.css`, with the family named `Inter` and each `url()` pointing at the file beside it. The package's
italic files, its optical-size (`opsz`) files and its static weights are not copied.

## Files

The sha256 of each file, as `shasum -a 256` prints it. `inter.test.ts` compares each file with its line here.

| File | Bytes | sha256 |
| --- | --- | --- |
| `inter-cyrillic-ext-wght-normal.woff2` | 25008 | `72df9828b1f4f9188360171a63a4d799c4bbb90c9bb4aa0783ec0f639f48a578` |
| `inter-cyrillic-wght-normal.woff2` | 18084 | `0d5174e53fd0f68a521bda9803aaf8a0ad223f3093c2c7a7fc3c9e261b2f47e9` |
| `inter-extra-wght-normal.woff2` | 104368 | `298321fce5694208974b067cd95e597e1a35f04cc7f04745e113e0413820b4f3` |
| `inter-greek-ext-wght-normal.woff2` | 10532 | `c6fe6df2ee08bcd8c79e2c50db965f03dcf12a63a49233402a2a8a6bdfce4f57` |
| `inter-greek-wght-normal.woff2` | 18308 | `82e58a8dd5ed367f44a68d569ca5b1dbf8829881a6f2caf945961eedd59213c1` |
| `inter-latin-ext-wght-normal.woff2` | 82588 | `35b75a84a2e9c82874ad9829b1248b70c939fe440f1a57658ba3c0843ceb9d29` |
| `inter-latin-wght-normal.woff2` | 49304 | `04a94066b3f3282baf91bb2c94e745800515861b7e88241428ff3f70f619e192` |
| `inter-vietnamese-wght-normal.woff2` | 9448 | `30f0e4a1589dde4efc4c4390fe565652b4013a9ee21fff28459ac572955e0262` |

## Updating

Fetch the tarball of the new version into a folder outside the repository, compare its sha512 with the integrity
the registry gives, run nothing from it, copy the same files, and write the new version, integrity and sha256
values here.

The "Inter Fallback" face in `inter.css` is not from the package. Its four values (`ascent-override: 90.44%`,
`descent-override: 22.52%`, `line-gap-override: 0%`, `size-adjust: 107.12%`) are the ones the build emitted for
Inter over Arial when `next/font` produced the faces, copied from that build's CSS.
