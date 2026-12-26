# design/

The brandbook of Workmate: what it looks and sounds like now. Whoever makes something that carries the name starts here. How a screen has to work is under [Look](../docs/plan.md#look) in the plan.

| File | What |
| --- | --- |
| [`brandbook.html`](brandbook.html) | The brandbook. Open it from disk: it needs no network and no build |
| [`tokens.css`](tokens.css) | Every value, with where it came from |
| [`check.mjs`](check.mjs) | Says when a value is not the same any more as where it came from |
| [`presets/`](presets) | One example for each kind of piece |

## Where you change what

| You want to change | Change |
| --- | --- |
| A value of the page | First `web/index.html`, then the same value in `tokens.css`. The check fails until they match |
| The icon | `cmd/workmate/icon.js`, and run it. Then its colours in `tokens.css` |
| A rule or an example | `brandbook.html`, only that part |
| A kind of piece | Its file in `presets/` |

`go test ./...` runs the check, on a computer that has Node. By itself: `node design/check.mjs`.

## Making a piece

Copy an example from `presets/` and use only values from `tokens.css`, as `var(--name)`. The words are under "Words" in the brandbook. Pieces are in English, and everything in them is made up or public.

| Example | Size | How it becomes the final file |
| --- | --- | --- |
| `presets/card.html` | 1280 × 640 pixels | `npx playwright screenshot --viewport-size=1280,640 design/presets/card.html card.png` |

The card is a start: Workmate has no printed or posted pieces yet. What is missing or contradicts itself is under "Open" in the brandbook.
