# 12. The venue is data, and a thousand seats stay SVG

**Status:** accepted, P11.

**Question.** How are 1,000 seats drawn so that everybody can choose one, that a seat never changes its place, and that the picture says only what the events say?

**Decision.**

- **Geometry is a file.** [pier-09.json](../../web/src/lib/pier-09.json) has the rows, blocks and angles, [venue.ts](../../web/src/lib/venue.ts) turns them into places. A test compares the names with the seats that the service sells and pins one hash over all 1,000 places. An event names a seat, and the seat's name is the only link to the drawing.
- **One SVG path for each seat.** Its shape shows the state: outline, dot, bar, solid or cross. Color comes on top. The browser gives focus, names for screen readers and sharp edges at any zoom without extra work.
- **One stop for the Tab key.** Arrow keys, Home, End and Page keys move inside the map. The same seats are also a list that can be searched by seat, row or buyer. The number of free, held, paying and sold seats is always there as text.
- **A click goes to the nearest seat**, up to 14 pixels beside it. On a phone a seat is smaller than a fingertip, so "Find C-07" and the zoom make seats at least 24 pixels wide.
- **Words follow the business, not the picture.** "Sold out" needs every seat paid for. If every seat is taken but some are only held, the page says that none is free right now and that some may come back. "Sold twice" has no number until the separate check has compared the order numbers. A seat alone cannot show it.
- **Playing follows the clock.** A slow computer shows fewer moments of a sale, never a slower sale. Live events are applied when they arrive, and drawn with the next frame.
- **Evidence comes by row.** The page loads a row's file when somebody chooses a seat in it, and compares it with the stream. If the two disagree, it says so instead of showing one of them.

**Why not PixiJS.** The brief allows it where profiling asks for it. Profiling did not. While the sale of 1,500 buyers was played on a desktop, no frame was dropped, at normal and at high pixel density, also at four times the speed and while zooming. At the size of a phone and with the processor slowed four times, 57 percent of the frames were dropped at real speed, which leaves about 26 per second, and 26 percent while zooming. With the map hidden, the slowed phone still reached only 35 frames per second, against 29 with it. Most of the time is the browser painting the page without a graphics processor. A canvas would have cost a dependency and a second, invisible copy of the map for keyboards and screen readers.

**What helped instead.** Everything that does not depend on the moment, such as the 1,500 marks of the buyers, is drawn once and not for every frame. A row of seats is drawn again only if one of its seats changed.

**Limits.** The frames were counted in Chromium without a screen, on one machine. The phone is that same browser with a slowed processor. No real phone was measured. The page's button still sends only 200 buyers, as [decision 10](0010-frozen-local-audience.md) says. Larger crowds are sent from the command line.

**Reconsider when** a venue has several thousand seats, or a real phone shows that the map is what slows it down.
