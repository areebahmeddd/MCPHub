# Landing

Landing page for [superbox.1mindlabs.org](https://superbox.1mindlabs.org).

## Tech Stack

| Layer      | Choice                                                |
| ---------- | ----------------------------------------------------- |
| Framework  | Astro, built to static HTML                           |
| Language   | TypeScript                                            |
| Styling    | Tailwind CSS v4                                       |
| Fonts      | Geist, Geist Mono and Geist Pixel, through Fontsource |
| Icons      | Lucide, and Simple Icons for logos                    |
| Formatting | Prettier                                              |
| Deployment | Cloudflare Pages                                      |

## Structure

| Path                    | Holds                                                                          |
| ----------------------- | ------------------------------------------------------------------------------ |
| `src/pages/index.astro` | The order of the sections                                                      |
| `src/components/`       | One file per section, and the parts they share                                 |
| `src/lib/site.ts`       | The title, the description and the links that the sections share               |
| `src/lib/figure.ts`     | The dithered drawings, made at build time                                      |
| `src/scripts/page.ts`   | The copy buttons, and motion that waits until it is in view                    |
| `src/styles/global.css` | Colors, type and motion. The palette is that of `internal/render/svg.go`       |
| `public/theme.js`       | The light and dark theme. It loads first, so that a saved theme does not flash |

Four rules keep it consistent:

- **Type:** sans for reading, mono for what superbox prints or you type, pixel for the name and the headline.
- **Color:** blue is `proved`, red is `broken`, amber is `unproved`.
- **Motion:** everything moves once, for less than 5 seconds, and not at all with reduced motion.
- **Links:** a link that leaves the site uses `src/components/Link.astro`, which opens a new tab.

The terminal text is real output of superbox, shortened. When the output changes, update `src/components/Demo.astro`.

## SEO and Crawlers

- `src/layouts/Page.astro` holds the metadata and the JSON-LD.
- `public/llms.txt` describes superbox to AI assistants. Keep it in line with the main README.
- `public/og.png` shows the headline. Make a new one when the headline changes.

## Security

`public/_headers` allows no inline script or style. `astro.config.ts` therefore turns off inlining, and `style` attributes do not work. Use a class.

## Getting Started

### Prerequisites

- Node.js 22.23.4+
- npm

### Installation

```bash
git clone https://github.com/areebahmeddd/superbox
cd superbox/landing
npm install
```

### Running Locally

```bash
npm run dev
```

Available at `http://localhost:4321`

## Deployment

| Cloudflare Pages setting | Value           |
| ------------------------ | --------------- |
| Root directory           | `landing`       |
| Build command            | `npm run build` |
| Build output directory   | `dist`          |

The install command on the page shows the `version` of `package.json`, so update it with each release.
