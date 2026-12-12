# Why GoFin exists

*Drafted Nov 24, 2026, in the author's words and reasoning — the note that ships
with the public version when it comes.*

Run it privately for a few months first. Then make a public version, for
people to work on. And make sure they know why this road was taken.

**It started with Jellyfin forcing an OS I didn't want.** The whole homelab
runs Fedora CoreOS — one OS, everywhere, on purpose. Jellyfin was the single
holdout that would not live there cleanly, the one permanent exception, and
an exception you don't choose is a shackle. So the way out was to rebuild
the server itself: **Go** — one binary, no runtime landlord, runs on the OS
*I* pick. Go is the best way to free myself of those shackles.

**The design wave is 2013.** Sam Nazarko and OSMC had it clean back then —
minimal, intuitive, all the info you need and nothing you don't — and open
source, for everyone to use. That never stopped being ahead of its years.
GoFin's face is OSMC's discipline, ported from their own code the same way
the engine room is Jellyfin's design, ported from theirs.

**OSMC meets Jellyfin. Jellyfin meets Go.**

— Calgary
