# Design and accessibility review

Phase 17, 25 December 2026. The page was looked at in Chromium, Firefox and WebKit at 320, 390, 768, 1024, 1440 and 1920 pixels, in a short laptop window (1280 by 600), at 200% zoom (720 by 450) and on a phone held sideways (844 by 390). A scanner ([axe](https://github.com/dequelabs/axe-core), with its best-practice rules) looked too. The keyboard was tried by hand and by test.

What was found is fixed. [design.spec.ts](../web/e2e/design.spec.ts) checks it on every run of `rush gate p17`.

## What the scanner said before, and what a person saw

The scanner had no complaint about the old page. These were found by looking and by pressing keys:

| Found | Now |
| --- | --- |
| At 200% zoom the seat, the point of the whole page, was below the first screen | Story and map stand side by side in wide, low windows |
| In a short laptop window the controls were below the first screen | They come directly under the story |
| On a phone only one section could be reached from the top, at 320 pixels none | A **Sections** button lists all seven. Escape closes it and gives the focus back |
| The sections were listed in another order than they have on the page | Same order |
| The page moved by itself while fonts and recordings arrived, and a link to a stop of the tour jumped almost a whole screen | Nothing moves. The fonts are loaded first and stood in for by fonts of the same width |
| Links in lines of their own were 14 to 21 pixels high | At least 24, which is what WCAG 2.2 asks for |
| The main button of the tour, such as "Zoom out to a whole sale", did not say that it leads to the next stop | "Next: zoom out to a whole sale" |
| The panel of the tour touched both edges of the window while everything else had a margin | It lines up with the page |
| No way past the navigation for somebody with a keyboard | The first press of Tab offers "Skip to the content" |
| "C-07" could break into "C-" and "07" at the end of a line | Seat names stay together |
| In high-contrast themes of Windows the marks that carry a meaning lost it | Seats, bars and dots keep their own colors, with their shapes and words |
| Pressing the dot of a payment that was already open did nothing | It leads to the trace |
| In the crowd, "Previous change" did nothing in the moments before the first change, and "Next change" nothing after the last | They go to the start and to the end |
| The recording of the crashes was loaded even by somebody who never scrolled there | Every recording waits until its section is near. For somebody who asked to save data, until it is seen |
| At 1024 pixels the slider for the steps was as short as its own knob | It has the width of the row |

Three of these, the dead dot, the dead steps and the recording that always loaded, were found by the new tests, not by looking. So was one mistake of the repair itself: with the new clock, the experiments were ten pixels too wide at 320 pixels.

## Before and after

**200% zoom on a laptop**, before and after. The seat was below the edge.

![Before: only the headline and the buttons are visible](images/review/zoom-before.png)
![After: headline, button and the seat C-07 are visible together](images/review/zoom-after.png)

**A short laptop window.** The controls were below the edge.

![Before: the map fills the window and no control is visible](images/review/short-before.png)
![After: play, steps, speed and slider are directly under the story](images/review/short-after.png)

**A link to the third stop of the tour.**

![Before: the panel touches both edges of the window](images/review/tour-before.png)
![After: the panel lines up with the page, and the button says what comes next](images/review/tour-after.png)

**A phone.**

![Before: one link to one section](images/review/phone-before.png)
![After: all seven sections, two touches away](images/review/phone-after.png)

## Without a pointer and without pictures

The test hides every drawing and canvas, and uses nothing but the keyboard. It walks all four stops of the tour and finds the same insight in text: two order numbers for one seat, one buyer who was refused in the protected run, one payment for two attempts, and a full sale with its separate check. The map has a list of all seats beside it at any time.

Color never stands alone. A disputed ticket says "Disputed", a seat sold twice has a cross and says so, and a finding has a mark in front of it.

## The first load

Measured by [firstload.mjs](../scripts/firstload.mjs) with an empty cache, from a local server that compresses with gzip, in Chromium. "Useful" means that the first step of the race is on the screen after somebody pressed **Next step** as early as possible. The values are in [first-load.json](../evidence/design/first-load.json).

| | phone | laptop |
| --- | --- | --- |
| Conditions | 390 by 844, 1.6 Mbit/s, 150 ms delay, processor slowed down four times | 1440 by 900, 10 Mbit/s, 40 ms delay |
| Transferred before the race can start | 317 kB | 317 kB |
| First text on the screen, median of 5 | 1.01 s | 0.28 s |
| Useful, median of 5 | 2.47 s | 0.64 s |
| Useful, all of them | 2.46 to 2.48 s | 0.62 to 0.64 s |

The 317 kB are programs 195 kB, fonts 76 kB, the page 33 kB, styles 11 kB and the recording of the race 3 kB.

It is a third of the megabyte that was the target. The largest part is React and Next.js, the smallest the recording itself. The two conditions are settings of the browser on a fast desktop computer. They are not a phone.

## Not verified

- No real phone, and no real Safari. WebKit here is Playwright's build for Windows, which has the engine of Safari but not its interface.
- No screen reader was used. Names, roles, headings and announcements were checked by the scanner and by test.
- Nobody but the author of the page has looked at it.
- WebKit leaves links out of the order of Tab, as Safari does unless its owner changes that. So the walk through all links was done in Chromium and Firefox.
- Firefox had to be started from a copy in `.tools/browsers`, because its programs do not find each other in the folder where Playwright puts them when the terminal belongs to a packaged app. Where an engine is missing, the gate fails and says so. It does not pass without it.
