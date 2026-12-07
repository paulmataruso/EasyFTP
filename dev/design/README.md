# EasyFTP design (Phase 2)

| Document | What it covers |
|---|---|
| [information-architecture.md](information-architecture.md) | Navigation by role, screen inventory, key flows, content conventions, demo cast |
| [tokens.md](tokens.md) | Token layers, light and dark themes, brand derivation for white-label, contrast verification |
| [components.md](components.md) | Component inventory with states, and the React component each one becomes in Phase 6 |
| [prototype/](prototype/) | Static HTML prototype of every screen in the IA |
| [../PRODUCT.md](../PRODUCT.md) | Product context the design is built on |

## View the prototype

The pages load an SVG icon sprite, which browsers only allow over HTTP, so serve the folder:

```
python3 -m http.server 8000 --directory design/prototype
```

Open http://localhost:8000/. The index links every screen with dark-theme and brand-colour variants. Append `?theme=dark` and/or `?brand=ember|fernhill|ashworth` to any page; the choice carries over as you navigate.

## Tools

- `python3 design/tools/check_contrast.py`: WCAG 2.2 AA check over the token cascade, for both themes and every brand preset.
- `design/tools/shoot.sh OUTDIR 1440x900 page.html 'page.html?theme=dark'`: headless screenshots (Docker, Playwright Chromium image).

## Demo content and assets

- **Everything in the prototype is fictional:** Northgate Construction, every client, person, project, file and drawing. Replace it with nothing; the real app renders live data.
- `prototype/assets/demo/` contains synthetic SVG drawing thumbnails and a placeholder company logo authored for the prototype.
- **Inter** (SIL Open Font License 1.1) and **Lucide** icons (ISC) are self-hosted under `prototype/assets/`, with their licence files alongside.
