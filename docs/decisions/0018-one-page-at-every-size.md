# 18. One page at every size, and a review that can fail

**Status:** accepted, P17.

**Question.** How does the page stay usable at every size and without a pointer, also after the next change?

**Decision.**

- **The height of the window counts too.** The old rules looked only at the width. A laptop at 200% zoom is wide and very low. Wide, low windows put story and map side by side, or the controls above the map.
- **Rules that can be measured are measured.** At nine sizes nothing moves while it loads, nothing is wider than the window, the seat and the main button are on the first screen, and everything that can be pressed is at least 24 pixels high. In three engines, because each has its own idea of a table or a slider.
- **The keyboard is walked, not assumed.** A test presses Tab from the first to the last element and asks each time: is there a ring, is the element on the screen, does something lie on top of it? Another one takes the tour with every picture hidden.
- **No button without an effect.** A test presses each kind of button once and wants to see that something changed. It waits until the page is quiet first: something that still plays would make a dead button look alive. That found two.
- **The review is reviewed.** Nine finished pages are made worse, one way each, and all have to be noticed.
- **Fonts are part of the build.** `next/font` loads them first and computes a stand-in of the same width. Before, the same fonts arrived late and moved the lines.
- **Recordings load when their section is near**, and only when it is seen for somebody who saves data.

**Cost.** 76 kB of fonts are loaded before anything else. The style sheet has more rules for windows of a certain height, and each new section has to be looked at in them.

**Not chosen.** A separate phone version. It would be a second page to keep true.

**Reconsider when** somebody who uses a screen reader every day has tried it. No test here replaces that.
