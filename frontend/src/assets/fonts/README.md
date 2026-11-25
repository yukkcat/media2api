# Bundled fonts

The unmodified WOFF2 asset is the latin, normal-style variable subset from
the following Fontsource package. Vite bundles it locally; runtime rendering
never requests a remote font service. Other scripts use system fallbacks.

| Asset | Source package | Variable weight | Bytes |
| --- | --- | --- | ---: |
| `lora-latin-wght-normal.woff2` | `@fontsource-variable/lora@5.3.0` | 400–700 | 37,788 |

Lora is by the Lora Project Authors and uses the SIL Open Font License 1.1.
The full upstream notice and license are preserved in
`frontend/public/licenses/fonts/Lora-LICENSE.txt` so they also ship in the
production build at `/licenses/fonts/Lora-LICENSE.txt`.

Upstream sources:

- https://fontsource.org/fonts/lora
- https://github.com/fontsource/font-files/tree/main/fonts/variable/lora

SHA-256:

```text
lora-latin-wght-normal.woff2
ddb8c66035104e233fc024669183aad3738b6daa16deee2ebb1241bd0f98ace1
```

Only `styles/fonts.css` declares the font face. `styles/tokens.css` uses the
complete New API Anthropic serif stack for all UI text, including titles and
controls; code keeps a separate monospace stack. The reference is the
`--font-serif` token in New API's `web/src/styles/theme.css`, applied globally
by the Anthropic preset through `--font-body` and inherited by UI surfaces.

Lora is a bundled webfont, not a browser-provided font. The named Chinese
fonts are system fallbacks and do not cause downloads. Their appearance can
vary by operating system. Keep the font asset and its license together when
updating the subset or its source package version.
