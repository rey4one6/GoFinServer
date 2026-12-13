"use strict";
// GoFin web face — TypeScript.
//
// The TV face (plain JS in a WebView shell) ported rule
// for rule into TypeScript: same server, same API call
// shapes, same screens, same navigation law — selection
// is a pop, never a box. The pane-list engine, the
// library cache, Continue Watching, Search, the full
// detail screen, Settings, and the fullscreen player
// with its fallback ladder, press-chain scrub, CC
// panel, caption overlay and the credits-point
// autoplay card.
//
// One deliberate behaviour change from the TV face: the
// browse wheel's level swap (series -> seasons ->
// episodes and back) does not hard-cut. Focus warms the
// next level into a small wheel cache, and the swap
// itself glides: the outgoing list is pinned where it
// stands while both containers crossfade and slide
// ~200 ms. Focus still lands instantly; only the
// containers move.
//
// Server traffic takes one of two wires, chosen once at
// boot by the CONFIG resolution below: inside the Android
// shell the face resolves the shell's server base (the
// loopback proxy) and calls it with the server's raw
// paths, exactly as the shipped app does; served by this
// project's Node host it carries no base and its calls
// ride the host's /api/* and /img/* proxy prefixes. Either
// way the calls are shaped exactly as the shipped app
// shapes them against the server itself.
Object.defineProperty(exports, "__esModule", { value: true });
/* ================= CONFIG =================
   Server resolution, as in the TV face: a ?server=
   parameter wins and is saved; a saved value is next;
   a page the GoFin server itself serves (its :8096/
   :8097 ports) talks to its own origin. One deliberate
   narrowing from the TV face: its last resort is a
   direct server address, but here the last resort is
   NO base — a page no server was named for was served
   by a host that proxies for it (this project's Node
   server), so its calls ride that host's /api and /img
   prefixes instead.

   The resolution yields only the wire's two prefixes;
   nothing else in the client knows the switch exists.
   A resolved base (in a native shell: the loopback
   proxy) makes API and media ride it with the server's
   raw paths; no base keeps the prefixes, and the wire
   is otherwise unchanged. */
const SERVER_BASE = (function () {
    try {
        const q = new URLSearchParams(location.search).get("server");
        if (q) {
            localStorage.setItem("gofin.tvapp.server", q);
            return q.replace(/\/+$/, "");
        }
        const saved = localStorage.getItem("gofin.tvapp.server");
        if (saved)
            return saved.replace(/\/+$/, "");
    }
    catch { /* storage refused — fall through */ }
    if (/^https?:$/.test(location.protocol) && (location.port === "8096" || location.port === "8097"))
        return "";
    return null;
})();
const API_BASE = SERVER_BASE !== null ? SERVER_BASE : "/api";
const IMG_BASE = SERVER_BASE !== null ? SERVER_BASE : "/img";
const GOFIN_USER = "User"; /* the server's default user name */
const FIN = '<svg class="p-fin" viewBox="0 0 64 48" aria-hidden="true"><path fill="#FFFFFF" d="M10 36c4-14 14-26 30-32-2 10-1 20 6 32-6-3-12-4-18-4s-12 1-18 4Z"/></svg>';
const FINHEAD = '<svg viewBox="0 0 64 48" aria-hidden="true"><path fill="currentColor" d="M10 36c4-14 14-26 30-32-2 10-1 20 6 32-6-3-12-4-18-4s-12 1-18 4Z"/></svg>';
void FINHEAD; /* the markup carries the brand inline; kept unused */
/* ================= API layer ================= */
const session = { token: "", userId: "", userName: "" };
async function api(path, opts) {
    const headers = { "Content-Type": "application/json" };
    if (session.token)
        headers["X-Emby-Token"] = session.token;
    const r = await fetch(API_BASE + path, {
        method: opts?.method || "GET",
        headers,
        body: opts?.body !== undefined ? JSON.stringify(opts.body) : undefined,
    });
    if (!r.ok)
        throw new Error("GoFin " + r.status + " on " + path);
    if (r.status === 204)
        return null;
    return (await r.json().catch(() => null));
}
async function signIn() {
    const r = await fetch(API_BASE + "/Users/AuthenticateByName", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ Username: GOFIN_USER, Pw: "" }),
    });
    if (!r.ok)
        throw new Error("sign-in " + r.status);
    const d = (await r.json());
    session.token = d.AccessToken;
    session.userId = d.User.Id;
    session.userName = d.User.Name;
    return d;
}
/* media URLs ride the api_key query parameter (the server's
   token-from-request reads it) — <img> and <video> cannot
   send headers. The stream and playlist routes take it;
   the image routes answer either way. Media rides the
   IMG_BASE wire the CONFIG resolution picked. */
function mediaURL(path) {
    if (!session.token)
        return IMG_BASE + path;
    return IMG_BASE + path + (path.indexOf("?") >= 0 ? "&" : "?") + "api_key=" + encodeURIComponent(session.token);
}
/* image requests carry a size box: the
   server serves a right-sized rendition instead of
   the multi-megabyte original. Posters ask the
   standard 500×750, backdrops 1280 wide, thumbs the
   standard capture canvas 640×360; an
   explicit maxW overrides the type's box. Logo — and
   any other type — keeps the original bytes: no size
   params. */
function itemImage(itemId, type, tag, maxW) {
    const q = [];
    if (tag)
        q.push("tag=" + tag);
    if (maxW)
        q.push("maxWidth=" + maxW);
    else if (type === "Primary") {
        q.push("maxWidth=500");
        q.push("maxHeight=750");
    }
    else if (type === "Backdrop") {
        q.push("maxWidth=1280");
    }
    else if (type === "Thumb") {
        q.push("maxWidth=640");
        q.push("maxHeight=360");
    }
    return mediaURL("/Items/" + itemId + "/Images/" + type + (q.length ? "?" + q.join("&") : ""));
}
/* the item's backdrop URL (1280 wide, via itemImage), or ""
   when the server holds none — the browse screens' fanart
   background rides on this, off the DTO's own
   BackdropImageTags, exactly as the server web face's
   backdropurl keys off the item's backdrop image */
function backdropOf(dto) {
    return dto && dto.BackdropImageTags && dto.BackdropImageTags.length
        ? itemImage(dto.Id, "Backdrop", dto.BackdropImageTags[0]) : "";
}
/* one fanart painter per screen (the detail screen
   shares it too): paints a backdrop URL into the
   screen's [data-fanart] layer — preloaded before it is
   shown (no half-painted swaps), sequenced so a slow load
   never lands over a newer paint, and faded out where
   there is no backdrop at all, leaving the stage
   gradient (the server web face's own fallback) */
function makeFanartPainter(elm) {
    let url = "", seq = 0;
    return (next) => {
        if (!elm)
            return;
        const el = elm;
        next = next || "";
        if (next === url)
            return;
        url = next;
        const mine = ++seq;
        if (!next) {
            el.classList.remove("on");
            return;
        }
        const img = new Image();
        img.onload = () => {
            if (mine !== seq)
                return;
            el.style.backgroundImage = 'url("' + next + '")';
            el.classList.add("on");
        };
        img.onerror = () => {
            if (mine === seq)
                el.classList.remove("on");
        };
        img.src = next;
    };
}
/* ================= small helpers ================= */
function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c]));
}
function ticksToMin(t) { return Math.round((t || 0) / 10000000 / 60); }
function runtimeLabel(t) {
    const m = ticksToMin(t);
    if (m >= 60)
        return Math.floor(m / 60) + "h " + (m % 60) + "m";
    return m + " min";
}
function clockLabel(secIn) {
    const sec = Math.max(0, Math.floor(secIn || 0));
    const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), s = sec % 60;
    return (h > 0 ? h + ":" + String(m).padStart(2, "0") : String(m)) + ":" + String(s).padStart(2, "0");
}
function ratingLabel(r) { return r ? " · ★ " + Number(r).toFixed(1) : ""; }
const LANGS = { eng: "English", spa: "Spanish", jpn: "Japanese", fra: "French", fre: "French",
    deu: "German", ger: "German", por: "Portuguese", ita: "Italian", kor: "Korean",
    zho: "Chinese", chi: "Chinese", rus: "Russian", ara: "Arabic", hin: "Hindi", und: "" };
function langName(code) { return (code && LANGS[code]) || (code ? code.toUpperCase() : ""); }
function codecLabel(c) {
    if (!c)
        return "";
    const map = { hevc: "HEVC", h264: "H.264", av1: "AV1", vp9: "VP9", mpeg4: "MPEG-4",
        eac3: "E-AC-3", ac3: "AC-3", dts: "DTS", truehd: "TrueHD", aac: "AAC", flac: "FLAC", opus: "Opus" };
    return map[c.toLowerCase()] || c.toUpperCase();
}
function chanLabel(ch) {
    return { 1: "1.0", 2: "2.0", 3: "2.1", 6: "5.1", 7: "6.1", 8: "7.1" }[ch || 0] || "";
}
void chanLabel; /* carried from the shipped helpers; the badge row reads TechInfo's own channel label */
function aspectLabel(w, h) {
    if (!w || !h)
        return "";
    const r = w / h;
    if (Math.abs(r - 16 / 9) < 0.03)
        return "16:9";
    if (Math.abs(r - 4 / 3) < 0.03)
        return "4:3";
    if (Math.abs(r - 2.39) < 0.05)
        return "2.39:1";
    if (Math.abs(r - 1.85) < 0.03)
        return "1.85:1";
    return "";
}
void aspectLabel; /* as above — the spec lines it fed are retired */
/* a placeholder palette, kept for titles the
   server has no art for (the fin placeholder look) */
const PALETTE = [["#1D6E8C", "#0A3247"], ["#7A4E7E", "#2A1E3E"], ["#3E6B4F", "#12291D"],
    ["#8C5A1D", "#3D2708"], ["#1D4E7A", "#0B2138"], ["#2E7D6B", "#0E332A"], ["#6B2E2E", "#2E0E0E"]];
function paletteFor(name) {
    let h = 0;
    for (let i = 0; i < name.length; i++)
        h = (h * 31 + name.charCodeAt(i)) >>> 0;
    return PALETTE[h % PALETTE.length];
}
/* ================= under-poster badges =================
   The badge row that stands where the browse pane-under
   and the detail rail repeated the title / year ·
   duration · genre · ★ rating text: the real audio logo,
   the video codec's proper name, the resolution tier and
   the channel layout — from the DTO's TechInfo, probed
   server-side from the item's file (a series or season
   carries its first episode's facts). The title text
   lives on the list side only now. The logos are the
   vendors' own sourced artwork, embedded identically
   here and in the server's badges.go — white on the
   blue, one row, no chips, no boxes. */
/* The marks are the vendors' own artwork, not drawn
   here — don't invent; take from real sources — under
   the SYMBOL STANDARD (one mark per family, symbol
   only, on every face). Any Dolby format
   shows ONLY the double-D symbol -- extracted from
   the genuine Atmos artwork (Commons File:Dolby
   Atmos (logo).svg): that file's single path carries
   the symbol as two discrete subpaths ahead of the
   "Dolby" letterforms, embedded below character-
   for-character, the viewBox cropped tight to the
   symbol. Any DTS format shows ONLY the current
   lowercase dts wordmark (Commons File:DTS
   (2020).svg, from dts.com). Tier lockups are out.
   The server's badges.go embeds the identical strings. */
const DOLBY_SYMBOL = '<svg class="badge-logo badge-dolby" viewBox="0 0 17.088 12.017" fill="currentColor" aria-hidden="true"><path d="M0,12.0169983h1.772995c3.3100128,0,6.006012-2.697998,6.006012-6.0039978c0-3.3089905-2.6959991-6.0079956-6.006012-6.0079956H0 V12.0169983z M17.0879974,0.0050049h-1.7709961c-3.3099976,0-6.0079956,2.6990051-6.0079956,6.0079956 c0,3.3059998,2.697998,6.0039978,6.0079956,6.0039978h1.7709961V0.0050049z"/></svg>';
const DTS_LOGO = '<svg class="badge-logo badge-dts" viewBox="0 0 344.61862 135.127" fill="currentColor" aria-hidden="true"><g transform="translate(88.54177,-80.698349)" ><g transform="matrix(0.65880063,0,0,0.66141458,-548.71401,-86.308832)" ><path d="m 1183.1,403.5 -24.6,-24.6 c -3.2,-3.2 -5.2,-7.6 -5.2,-12.5 0,-9.8 7.9,-17.7 17.7,-17.7 h 12.2 c 4,0 7.2,-3.2 7.2,-7.2 v -13.3 h -101.5 c -17.2,0 -31.1,13.9 -31.1,31.1 0,8.6 3.5,16.3 9.1,22 l 24.6,24.6 c 3.2,3.2 5.2,7.6 5.2,12.5 0,9.8 -7.9,17.7 -17.7,17.7 h -38 c -15,0 -27.1,-12.1 -27.1,-27.1 v -60.2 h 23.3 c 4,0 7.2,-3.2 7.2,-7.2 V 328.3 H 1014 V 262 l -79.5,35 v 31.3 H 896 v -75.8 h -59 c -11.3,0 -20.5,9.2 -20.5,20.5 v 55.3 H 774 c -44.4,0 -75.5,24.1 -75.5,64.2 0,35.9 36.5,64.2 75.6,64.2 H 869 c 15,0 27.1,-12.1 27.1,-27.1 v -80.7 h 38.5 c 0,0 0,41.6 0,52.5 0,29.7 18,55.4 54.6,55.4 h 172.1 c 17.2,0 31.1,-13.9 31.1,-31.1 -0.2,-8.9 -3.6,-16.6 -9.3,-22.2 z m -366.7,28 c 0,2.5 -2,4.4 -4.4,4.4 h -2.7 c -27.6,0 -37.8,-19 -38,-43.7 0.3,-25.5 10.9,-43.7 38,-43.7 0,0 7.2,0 7.2,0 v 83 z" /><g ><path d="m 1213.6,447.2 c 1.5,-0.4 2.5,-1.5 2.5,-3.2 v -0.1 c 0,-0.9 -0.3,-1.7 -0.9,-2.2 -0.7,-0.7 -1.8,-1.2 -3.3,-1.2 h -4.8 v 10.7 h 2 v -3.7 h 2.2 0.1 l 2.6,3.7 h 2.4 z m -4.3,-1.4 v -3.4 h 2.7 c 1.3,0 2.1,0.6 2.1,1.7 v 0.1 c 0,1 -0.8,1.7 -2.1,1.7 h -2.7 z" /><path d="m 1211.4,436 c -5.8,0 -10.3,4.7 -10.3,10.3 v 0.1 c 0,5.6 4.5,10.2 10.2,10.2 5.8,0 10.3,-4.7 10.3,-10.3 v -0.1 c 0,-5.6 -4.5,-10.2 -10.2,-10.2 z m 8.6,10.2 c 0,4.8 -3.7,8.7 -8.7,8.7 -4.9,0 -8.6,-3.9 -8.6,-8.7 v -0.1 c 0,-4.8 3.7,-8.7 8.7,-8.7 4.9,0.1 8.6,4 8.6,8.8 z" /></g></g></g></svg>';
function audioLogo(tech) {
    let fam = tech.AudioFamily || "";
    if (!fam) {
        if (tech.AudioTier === "Atmos" || tech.AudioTier === "DolbyDigitalPlus" || tech.AudioTier === "DolbyDigital")
            fam = "Dolby";
        else if (tech.AudioTier === "DTSHD" || tech.AudioTier === "DTS")
            fam = "DTS";
    }
    if (fam === "Dolby")
        return DOLBY_SYMBOL;
    if (fam === "DTS")
        return DTS_LOGO;
    return "";
}
function badgeRowHTML(tech) {
    if (!tech)
        return "";
    const parts = [];
    const logo = audioLogo(tech);
    if (logo)
        parts.push(logo);
    [tech.VideoCodec, tech.Resolution, tech.Channels].forEach((x) => {
        if (x)
            parts.push('<span class="badge-txt">' + esc(x) + "</span>");
    });
    if (!parts.length)
        return "";
    return '<span class="badge-row">' + parts.join("") + "</span>";
}
/* ================= DTO → view-model mapping =================
   The item shape ({t, y, sub, specs, plot}) filled
   from the server's DTOs; poster/still carry real art URLs. */
function specLines(dto) {
    /* the detail rail under the badge row carries the
       duration alone: the video line
       (codec · resolution · aspect) and the audio line
       (codec, channels, language) duplicated what the
       badges already say — HEVC · 4K · 5.1 beside the
       family mark — so both are gone. The duration is
       the one fact the badge row does not carry. End
       state of the rail: poster, badge row, duration. */
    const lines = [];
    if (dto.RunTimeTicks)
        lines.push(runtimeLabel(dto.RunTimeTicks));
    return lines;
}
function peopleOf(dto) {
    return (dto.People || []).map((p) => {
        let img = "";
        if (p.ImageUrl) {
            let u = p.ImageUrl;
            /* cast faces ask the server for a 300×300
               rendition — only People primary
               URLs carry the box; any other shape rides
               through untouched */
            if (u.indexOf("/People/") >= 0 && u.indexOf("/Images/Primary") >= 0 && u.indexOf("?") < 0) {
                u += "?maxWidth=300&maxHeight=300";
            }
            img = mediaURL(u);
        }
        return { n: p.Name, r: p.Role || p.Type || "", img };
    });
}
function mapMovie(dto, lib) {
    const pal = paletteFor(dto.Name);
    const genre = (dto.Genres || [])[0];
    return {
        kind: "movie", id: dto.Id, dto, lib,
        t: dto.Name, y: dto.ProductionYear || "",
        sub: [dto.ProductionYear, runtimeLabel(dto.RunTimeTicks), genre].filter(Boolean).join(" · ") + ratingLabel(dto.CommunityRating),
        plot: dto.Overview || "", specs: specLines(dto), tech: dto.TechInfo || null,
        /* the poster ask is unconditional —
           the server answers every Primary request, with the
           item's art or with the default GoFin poster, so a
           title with no art wears the one branded placeholder
           instead of this app's palette tile */
        poster: itemImage(dto.Id, "Primary", dto.ImageTags && dto.ImageTags.Primary),
        fanart: backdropOf(dto),
        p1: pal[0], p2: pal[1],
    };
}
function mapSeries(dto, lib) {
    const pal = paletteFor(dto.Name);
    const genre = (dto.Genres || [])[0];
    return {
        kind: "series", id: dto.Id, dto, lib,
        t: dto.Name, y: dto.ProductionYear || "",
        sub: [dto.ProductionYear, genre].filter(Boolean).join(" · ") + ratingLabel(dto.CommunityRating),
        plot: dto.Overview || "", specs: specLines(dto), tech: dto.TechInfo || null,
        /* the unconditional poster ask, as in mapMovie */
        poster: itemImage(dto.Id, "Primary", dto.ImageTags && dto.ImageTags.Primary),
        fanart: backdropOf(dto),
        p1: pal[0], p2: pal[1],
    };
}
function mapSeason(dto, series) {
    const pal = paletteFor(dto.Name);
    return {
        kind: "season", id: dto.Id, dto, series,
        t: dto.Name, y: dto.ProductionYear || series.y || "",
        sub: [dto.ProductionYear || series.y, dto.ChildCount ? dto.ChildCount + (dto.ChildCount === 1 ? " episode" : " episodes") : ""].filter(Boolean).join(" · "),
        plot: dto.Overview || "", specs: [], tech: dto.TechInfo || null,
        poster: dto.ImageTags && dto.ImageTags.Primary ? itemImage(dto.Id, "Primary", dto.ImageTags.Primary) : series.poster,
        /* a season's own backdrop, else the series' — the
           browser's seasons walk never leaves the series page,
           so its fanart is the series' throughout */
        fanart: backdropOf(dto) || series.fanart || "",
        p1: pal[0], p2: pal[1],
    };
}
function epBadge(ep) {
    const s = ep.ParentIndexNumber, e = ep.IndexNumber;
    if (s == null || e == null)
        return "";
    return "S" + String(s).padStart(2, "0") + "E" + String(e).padStart(2, "0");
}
function epTitle(ep) {
    /* a leading "Series - " in an episode's name reads
       once, not twice */
    let name = ep.Name || "";
    if (ep.SeriesName && name.indexOf(ep.SeriesName + " - ") === 0)
        name = name.slice(ep.SeriesName.length + 3);
    const b = epBadge(ep);
    if (b && name.indexOf(b + " - ") === 0)
        name = name.slice(b.length + 3);
    return name;
}
function mapEpisode(dto, season, series) {
    const pal = paletteFor(dto.Name);
    return {
        kind: "episode", id: dto.Id, dto, season, series,
        t: epTitle(dto), badge: epBadge(dto), y: dto.ProductionYear || "",
        sub: [season.t, "Episode " + (dto.IndexNumber || ""), runtimeLabel(dto.RunTimeTicks)].filter(Boolean).join(" · "),
        plot: dto.Overview || "", specs: specLines(dto), tech: dto.TechInfo || null,
        /* episode art on detail = the season's cover (fallback the
           series art); the chapter capture itself
           rides the episodes pane */
        poster: season.poster || series.poster,
        fanart: backdropOf(dto) || season.fanart || "",
        /* the chapter capture is asked at the capture
           standard — the Thumb route at 640x360, the exact
           canvas the server conforms onto. An episode with no
           Thumb recorded keeps the old Primary-at-640 ask. */
        still: dto.ImageTags && dto.ImageTags.Thumb ? itemImage(dto.Id, "Thumb", dto.ImageTags.Thumb)
            : dto.ImageTags && dto.ImageTags.Primary ? itemImage(dto.Id, "Primary", dto.ImageTags.Primary, 640) : "",
        p1: pal[0], p2: pal[1],
    };
}
const stage = document.getElementById("stage");
function posterHTML(item, lg) {
    if (item.poster) {
        return '<div class="poster has-img' + (lg ? " poster-lg" : "") + '"><img class="poster-img" src="' + item.poster + '" alt="" loading="lazy"></div>';
    }
    return '<div class="poster' + (lg ? " poster-lg" : "") + '" style="--p1:' + item.p1 + ";--p2:" + item.p2 + '">'
        + FIN + '<div class="p-title">' + esc(item.t) + "</div>"
        + '<div class="p-year">' + (item.y || "") + "</div></div>";
}
function captureHTML(ep, season) {
    if (ep.still) {
        return '<div class="capture has-img"><img class="capture-img" src="' + ep.still + '" alt=""></div>';
    }
    if (season && season.poster) {
        return '<div class="capture has-img"><img class="capture-img capture-poster" src="' + season.poster + '" alt=""></div>';
    }
    /* the chain's bottom: no still and no
       season cover — the episode's capture slot itself,
       whose serve for a capture-less episode is the
       server's default capture, the one branded
       placeholder on the 640×360 canvas. The order is
       unchanged: still, then the season cover whole,
       then the default. */
    return '<div class="capture has-img"><img class="capture-img" src="' + itemImage(ep.id, "Thumb", null) + '" alt=""></div>';
}
function makePaneList(screenId, opts) {
    const screen = document.getElementById(screenId);
    const frame = screen.querySelector("[data-paneframe]");
    const nameEl = screen.querySelector("[data-panename]");
    const subEl = screen.querySelector("[data-panesub]");
    /* a screen whose pane-under is the badge zone
       carries [data-paneunder] instead of the name/sub
       pair — the badge row paints there, and the title
       text lives on the list side only. Screens without
       it (Continue Watching, whose under line is its own
       time-in/codec design) keep the name/sub path. */
    const underEl = screen.querySelector("[data-paneunder]");
    const countEl = screen.querySelector("[data-count]");
    const windows = {};
    const tracks = {};
    const rows = {};
    const state = { level: "", focus: 0, season: 0, seriesIdx: 0 };
    let layers = [];
    /* the fanart background: the focused item's
       backdrop, painted the server web face's way — the
       same layer its item pages wear, here following
       focus the way the pane poster already does */
    const fanartEl = screen.querySelector("[data-fanart]");
    const paintFanart = makeFanartPainter(fanartEl);
    function buildLayer(html) {
        const d = document.createElement("div");
        d.className = "pane-layer";
        d.innerHTML = html;
        frame.appendChild(d);
        layers.push(d);
        return d;
    }
    function showLayer(html) {
        const l = buildLayer(html);
        void l.offsetWidth;
        l.classList.add("show");
        layers.forEach((x) => { if (x !== l)
            x.classList.remove("show"); });
        setTimeout(() => {
            layers = layers.filter((x) => x === l || !x.parentNode);
            layers.forEach((x) => { if (x !== l && x.parentNode)
                x.parentNode.removeChild(x); });
            layers = [l];
        }, 260);
    }
    function buildWindow(key, items, onOpen) {
        const win = (screen.querySelector('[data-window="' + key + '"]') || screen.querySelector(".v51-window"));
        const track = win.querySelector("[data-track]");
        windows[key] = win;
        tracks[key] = track;
        rows[key] = [];
        items.forEach((item, i) => {
            const r = document.createElement("div");
            r.className = "row";
            /* inside its series — the episodes
               window alone — an episode's row is the cyan badge,
               " – ", and the episode's OWN title only, cut by
               epCardTitle (the countdown card's cutter: it cuts
               through the badge segment of a catalogue name
               whose show prefix is not the SeriesName). Every
               other window (search, Continue Watching, the
               library lists) keeps the badge + epTitle form it
               has always worn */
            let rowTitle = item.t, badgeSep = "";
            const vi = item;
            if (key === "episodes" && vi.badge && vi.dto) {
                rowTitle = epCardTitle(vi.dto);
                badgeSep = " – ";
            }
            r.innerHTML = '<div class="r-title">' + (vi.badge ? '<span class="badge">' + vi.badge + "</span>" + badgeSep : "") + esc(rowTitle) + '</div><div class="r-sub">' + esc(item.sub) + "</div>";
            r.addEventListener("click", () => {
                setFocus(key, i);
                onOpen(item, i);
            });
            /* WEB: hovering a row moves focus to it — the same
               .focused pop the remote's Up/Down lands on; the
               click above stays the Enter. Only the standing
               window answers (a swap's outgoing window is on
               its way out). */
            r.addEventListener("mouseenter", () => {
                if (state.level === key)
                    setFocus(key, i);
            });
            track.appendChild(r);
            rows[key].push(r);
        });
    }
    function rebuildWindow(key, items, onOpen) {
        const win = (screen.querySelector('[data-window="' + key + '"]') || screen.querySelector(".v51-window"));
        const track = win.querySelector("[data-track]");
        track.innerHTML = "";
        buildWindow(key, items, onOpen);
    }
    let unit = 48;
    function measure(win) {
        unit = win.clientHeight / 10;
        win.style.setProperty("--u", unit + "px");
        Object.keys(rows).forEach((k) => {
            rows[k].forEach((r) => { r.style.setProperty("--u", unit + "px"); });
        });
    }
    function layout() {
        const key = state.level, list = rows[key];
        if (!list)
            return;
        list.forEach((r, i) => {
            r.classList.toggle("focused", i === state.focus);
            r.style.height = (i === state.focus ? unit * 2 : unit) + "px";
        });
        const total = list.length + 1;
        const offset = Math.min(Math.max(state.focus - 4, 0), Math.max(total - 10, 0));
        tracks[key].style.transform = "translateY(" + (-offset * unit) + "px)";
        const item = opts.items(key, state);
        if (item) {
            if (underEl)
                underEl.innerHTML = badgeRowHTML(item.tech);
            else if (nameEl && subEl) {
                nameEl.textContent = item.t;
                subEl.textContent = item.sub || "";
            }
            showLayer(opts.paneArt(key, item, state));
        }
        paintFanart(item ? item.fanart : "");
        if (countEl && opts.count)
            countEl.textContent = opts.count(key, state);
        if (opts.onLayout)
            opts.onLayout(key, state);
    }
    function setFocus(key, i) {
        state.level = key;
        const list = rows[key];
        if (!list || !list.length)
            return;
        state.focus = Math.max(0, Math.min(list.length - 1, i));
        Object.keys(windows).forEach((k) => { windows[k].hidden = k !== key; });
        layout();
    }
    /* ---------- the level-swap glide ----------
       A level change on the TV wheel (series -> seasons ->
       episodes, and the Back peel home) used to be a hard
       cut: the old window hid and the new one stood in its
       place in the same frame. swapTo glides it instead.
       The outgoing window is pinned exactly where it
       stands — inline geometry, out of the flex flow — so
       the incoming window takes the slot at once, and the
       pane's own widening at the episodes level (the
       shipped 240 ms flex-basis / aspect-ratio transitions)
       animates the slot with the lists riding it. The two
       containers then crossfade and slide past each other
       over ~200 ms ease-out (the .swap-move class in the
       markup). Focus itself never rides the animation:
       state and layout() are set synchronously, so the
       focused row stands popped and underlined from the
       first frame — the glide classes live on the windows,
       never on a row or focus carrier.
       A swap asked for mid-glide finishes the standing one
       instantly first (endSwap restores the plain
       one-window-standing invariant). */
    let swapTimer = 0;
    let swapOut = null;
    function endSwap() {
        if (swapTimer) {
            window.clearTimeout(swapTimer);
            swapTimer = 0;
        }
        if (!swapOut)
            return;
        swapOut = null;
        Object.keys(windows).forEach((k) => {
            const w = windows[k];
            w.classList.remove("swap-pin", "swap-move");
            w.style.left = "";
            w.style.top = "";
            w.style.width = "";
            w.style.height = "";
            w.style.opacity = "";
            w.style.transform = "";
            w.hidden = k !== state.level;
        });
    }
    function swapTo(key, i, dir) {
        const inWin = windows[key];
        const list = rows[key];
        if (!inWin || !list || !list.length || key === state.level) {
            setFocus(key, i);
            return;
        }
        endSwap();
        const outWin = windows[state.level];
        if (!outWin || outWin === inWin) {
            setFocus(key, i);
            return;
        }
        /* pin the outgoing window where it stands */
        outWin.classList.add("swap-pin");
        outWin.style.left = outWin.offsetLeft + "px";
        outWin.style.top = outWin.offsetTop + "px";
        outWin.style.width = outWin.offsetWidth + "px";
        outWin.style.height = outWin.offsetHeight + "px";
        /* focus lands NOW — the first frame already wears it */
        state.level = key;
        state.focus = Math.max(0, Math.min(list.length - 1, i));
        inWin.hidden = false;
        const slide = 26;
        inWin.classList.add("swap-move");
        inWin.style.opacity = "0";
        inWin.style.transform = "translateX(" + (dir >= 0 ? slide : -slide) + "px)";
        outWin.classList.add("swap-move");
        void outWin.offsetWidth; /* one reflow: both start lines stand before either moves */
        inWin.style.opacity = "";
        inWin.style.transform = "";
        outWin.style.opacity = "0";
        outWin.style.transform = "translateX(" + (dir >= 0 ? -slide : slide) + "px)";
        layout();
        swapOut = outWin;
        swapTimer = window.setTimeout(endSwap, 230);
    }
    return {
        buildWindow,
        rebuildWindow,
        setFocus,
        swapTo,
        state,
        measureAll: () => {
            Object.keys(windows).forEach((k) => {
                const was = windows[k].hidden;
                windows[k].hidden = false;
                measure(windows[k]);
                windows[k].hidden = was;
            });
            layout();
        },
        up: () => { if (state.focus > 0) {
            state.focus--;
            layout();
        } },
        down: () => { if (state.focus < rows[state.level].length - 1) {
            state.focus++;
            layout();
        } },
        open: () => { opts.open(state); },
        layout,
    };
}
/* ---------- live library state ---------- */
let libraries = []; /* Views, in the server's order */
let currentLib = null; /* the library the browse screens show */
let movieItems = []; /* mapped movies of currentLib */
let seriesItems = []; /* mapped series of currentLib */
let seasonItems = []; /* mapped seasons of the open series */
let episodeItems = []; /* mapped episodes of the open season */
function itemsURL(libId, extra) {
    return "/Users/" + session.userId + "/Items?ParentId=" + libId + "&Recursive=true&Fields=MediaSources,People,Genres" + (extra || "");
}
const libCache = {}; /* lib Id -> { fp, items } — mapped items */
const libRefresh = {}; /* lib Id -> true while a refresh flies */
function libFingerprint(dtos) {
    let played = 0, maxCreated = "";
    const ids = (dtos || []).map((dto) => {
        const ud = dto.UserData || {};
        if (ud.Played)
            played++;
        if (dto.DateCreated && dto.DateCreated > maxCreated)
            maxCreated = dto.DateCreated;
        return dto.Id;
    });
    return ids.length + "|" + played + "|" + maxCreated + "|" + ids.join(",");
}
function applyMovieLib(lib, mapped, focus) {
    movieItems = mapped;
    moviesList.rebuildWindow("main", movieItems, (item) => { openDetail(item, "movies"); });
    moviesList.state.level = "main";
    document.querySelector("#scr-movies [data-pane-label], #scr-movies .pane-label").textContent = lib.Name;
    moviesList.setFocus("main", focus || 0);
    moviesList.measureAll();
}
function loadMovieLib(lib) {
    return api(itemsURL(lib.Id, "&IncludeItemTypes=Movie&Limit=1000")).then((d) => {
        const dtos = d.Items || [];
        const mapped = dtos.map((dto) => mapMovie(dto, lib));
        libCache[lib.Id] = { fp: libFingerprint(dtos), items: mapped };
        applyMovieLib(lib, mapped, 0);
    });
}
function refreshMovieLib(lib) {
    if (libRefresh[lib.Id])
        return;
    libRefresh[lib.Id] = true;
    api(itemsURL(lib.Id, "&IncludeItemTypes=Movie&Limit=1000")).then((d) => {
        const dtos = d.Items || [];
        const fp = libFingerprint(dtos);
        const entry = libCache[lib.Id];
        if (entry && entry.fp === fp)
            return;
        const mapped = dtos.map((dto) => mapMovie(dto, lib));
        libCache[lib.Id] = { fp, items: mapped };
        /* swap the screen only if it stands on this library —
           anywhere else the new cache is enough; the next entry
           renders from it */
        if (current === "movies" && currentLib && currentLib.Id === lib.Id) {
            applyMovieLib(lib, mapped, moviesList.state.focus);
        }
    }).catch(() => undefined).then(() => { libRefresh[lib.Id] = false; });
}
function applySeriesLib(lib, mapped, focus) {
    seriesItems = mapped;
    tvList.rebuildWindow("series", seriesItems, (_item, i) => { openSeries(i); });
    tvList.state.level = "series";
    tvList.setFocus("series", focus || 0);
    tvList.measureAll();
}
function loadSeriesLib(lib) {
    return api(itemsURL(lib.Id, "&IncludeItemTypes=Series&Limit=1000")).then((d) => {
        const dtos = d.Items || [];
        const mapped = dtos.map((dto) => mapSeries(dto, lib));
        libCache[lib.Id] = { fp: libFingerprint(dtos), items: mapped };
        applySeriesLib(lib, mapped, 0);
    });
}
function refreshSeriesLib(lib) {
    if (libRefresh[lib.Id])
        return;
    libRefresh[lib.Id] = true;
    api(itemsURL(lib.Id, "&IncludeItemTypes=Series&Limit=1000")).then((d) => {
        const dtos = d.Items || [];
        const fp = libFingerprint(dtos);
        const entry = libCache[lib.Id];
        if (entry && entry.fp === fp)
            return;
        const mapped = dtos.map((dto) => mapSeries(dto, lib));
        libCache[lib.Id] = { fp, items: mapped };
        /* the seasons/episodes windows hang off the series list
           the user is walking — swap the screen only at the
           series level itself; deeper in, the new cache waits
           for the next entry and the walk keeps its own data */
        if (current === "tv" && currentLib && currentLib.Id === lib.Id && tvList.state.level === "series") {
            applySeriesLib(lib, mapped, tvList.state.focus);
        }
    }).catch(() => undefined).then(() => { libRefresh[lib.Id] = false; });
}
const seasonWheel = {}; /* series Id -> its seasons */
const episodeWheel = {}; /* season Id -> its episodes */
const WHEEL_MAX = 16; /* entries per cache, oldest out first */
function trimWheel(cache) {
    const keys = Object.keys(cache);
    while (keys.length > WHEEL_MAX) {
        const k = keys.shift();
        delete cache[k];
    }
}
function fetchSeasons(series) {
    return api("/Shows/" + series.id + "/Seasons").then((d) => (d.Items || []).map((dto) => mapSeason(dto, series)));
}
function fetchEpisodes(series, season) {
    return api("/Shows/" + series.id + "/Episodes?SeasonId=" + season.id).then((d) => (d.Items || []).map((dto) => mapEpisode(dto, season, series)));
}
function seasonsOf(series) {
    let e = seasonWheel[series.id];
    if (!e) {
        e = { items: null, promise: fetchSeasons(series).then((items) => { e.items = items; trimWheel(seasonWheel); return items; }) };
        seasonWheel[series.id] = e;
        e.promise.catch(() => { if (seasonWheel[series.id] === e)
            delete seasonWheel[series.id]; });
    }
    return e.promise;
}
function episodesOf(series, season) {
    let e = episodeWheel[season.id];
    if (!e) {
        e = { items: null, promise: fetchEpisodes(series, season).then((items) => { e.items = items; trimWheel(episodeWheel); return items; }) };
        episodeWheel[season.id] = e;
        e.promise.catch(() => { if (episodeWheel[season.id] === e)
            delete episodeWheel[season.id]; });
    }
    return e.promise;
}
/* the prefetch itself: fire and forget — the catch is the
   whole point (silence), and the screen never moves */
function prefetchSeasons(series) { seasonsOf(series).catch(() => undefined); }
function prefetchEpisodes(series, season) { episodesOf(series, season).catch(() => undefined); }
function applySeasons(mapped) {
    seasonItems = mapped;
    tvList.rebuildWindow("seasons", seasonItems, (_item, j) => { openSeason(j); });
    tvList.swapTo("seasons", 0, 1);
    tvList.measureAll();
}
function openSeries(i) {
    const series = seriesItems[i];
    if (!series)
        return;
    tvList.state.seriesIdx = i;
    const warm = seasonWheel[series.id];
    if (warm && warm.items) {
        applySeasons(warm.items);
        return;
    }
    seasonsOf(series).then((items) => { applySeasons(items); }).catch(() => undefined);
}
function applyEpisodes(mapped) {
    episodeItems = mapped;
    tvList.rebuildWindow("episodes", episodeItems, (item) => { openDetail(item, "tv"); });
    tvList.swapTo("episodes", 0, 1);
    tvList.measureAll();
}
function openSeason(j) {
    const season = seasonItems[j];
    const series = seriesItems[tvList.state.seriesIdx];
    if (!season || !series)
        return;
    tvList.state.season = j;
    const warm = episodeWheel[season.id];
    if (warm && warm.items) {
        applyEpisodes(warm.items);
        return;
    }
    episodesOf(series, season).then((items) => { applyEpisodes(items); }).catch(() => undefined);
}
function openLibrary(lib) {
    currentLib = lib;
    const entry = libCache[lib.Id];
    if (lib.CollectionType === "tvshows") {
        show("tv");
        if (entry) {
            applySeriesLib(lib, entry.items, 0);
            refreshSeriesLib(lib);
        }
        else {
            loadSeriesLib(lib).catch(() => undefined);
        }
    }
    else {
        show("movies");
        if (entry) {
            applyMovieLib(lib, entry.items, 0);
            refreshMovieLib(lib);
        }
        else {
            loadMovieLib(lib).catch(() => undefined);
        }
    }
}
/* movies list */
const moviesList = makePaneList("scr-movies", {
    items: () => movieItems[moviesList.state.focus],
    paneArt: (_key, item) => posterHTML(item, true),
    count: () => movieItems.length + (movieItems.length === 1 ? " title" : " titles"),
    open: (st) => { openDetail(movieItems[st.focus], "movies"); },
});
moviesList.buildWindow("main", [], () => undefined);
moviesList.state.level = "main";
/* series wheel: series level, seasons level, episodes level —
   the library's series stacked on top */
const tvList = makePaneList("scr-tv", {
    items: (key, st) => {
        if (key === "episodes")
            return episodeItems[st.focus];
        if (key === "seasons")
            return seasonItems[st.focus];
        return seriesItems[st.focus];
    },
    paneArt: (key, item, st) => {
        if (key === "episodes") {
            return captureHTML(episodeItems[st.focus], seasonItems[st.season]);
        }
        return posterHTML(item, true);
    },
    count: (key) => {
        if (key === "episodes") {
            const n = episodeItems.length;
            return n + (n === 1 ? " episode" : " episodes");
        }
        if (key === "seasons") {
            const m = seasonItems.length;
            return m + (m === 1 ? " season" : " seasons");
        }
        return seriesItems.length + (seriesItems.length === 1 ? " series" : " series");
    },
    onLayout: (key) => {
        const cols = document.getElementById("tvCols");
        cols.classList.toggle("at-episodes", key === "episodes");
        const label = key === "episodes" ? seasonItems[tvList.state.season].t
            : key === "seasons" ? seriesItems[tvList.state.seriesIdx].t
                : (currentLib ? currentLib.Name : "");
        document.querySelector("#scr-tv [data-pane-label]").textContent = label;
        document.querySelector("#scr-tv [data-backlink]").innerHTML =
            key === "episodes" ? "← Seasons" : key === "seasons" ? "← Series" : "← Libraries";
        /* standing on a row warms the next level down
           — the focused series' seasons, the focused season's
           episodes — so the Enter that follows swaps from the
           wheel cache instead of paying the fetch in the press.
           layout() runs on every focus landing (walk, swap,
           screen entry), which is exactly "gains focus"; the
           prefetches are deduped by the cache and silent on
           failure, and they never touch the screen. */
        if (key === "series") {
            const s = seriesItems[tvList.state.focus];
            if (s)
                prefetchSeasons(s);
        }
        else if (key === "seasons") {
            const sn = seasonItems[tvList.state.focus];
            const sr = seriesItems[tvList.state.seriesIdx];
            if (sn && sr)
                prefetchEpisodes(sr, sn);
        }
    },
    open: (st) => {
        if (st.level === "series")
            openSeries(st.focus);
        else if (st.level === "seasons")
            openSeason(st.focus);
        else
            openDetail(episodeItems[st.focus], "tv");
    },
});
tvList.buildWindow("series", [], () => undefined);
tvList.buildWindow("seasons", [], () => undefined);
tvList.buildWindow("episodes", [], () => undefined);
tvList.state.level = "series";
tvList.state.seriesIdx = 0;
/* ---------- unfinished: Continue Watching + Up Next ----------
   One list, two kinds, behind the home menu's clock: everything
   part-watched (the server's Resume list — a resume point
   standing, not played, newest activity first) and the next
   unwatched episode of each series in progress. The server
   has no NextUp route, so the next episode is computed here,
   from the TV libraries' episode lists and their user data —
   the same seasons/episodes the TV wheel walks. The screen is
   the browse two-pane itself; selecting a row plays it,
   resumed, with no detail screen in between. */
let unfItems = [];
const unfList = makePaneList("scr-unfinished", {
    items: () => unfItems[unfList.state.focus],
    paneArt: (_key, item) => posterHTML(item, true),
    onLayout: () => {
        /* the description under the poster is this view's own:
           time in first, then the codec lighter — written over
           the meta line the engine just laid down */
        const entry = unfItems[unfList.state.focus];
        const subEl = document.querySelector("#scr-unfinished [data-panesub]");
        if (entry && subEl) {
            subEl.innerHTML = '<span class="unf-timein">' + entry.minsIn + " min in</span>"
                + (entry.codec ? ' · <span class="unf-codec">' + esc(entry.codec) + "</span>" : "");
        }
    },
    open: (st) => { playUnfinished(unfItems[st.focus]); },
});
unfList.buildWindow("main", [], () => undefined);
unfList.state.level = "main";
function videoCodecOf(dto) {
    const ms = (dto.MediaSources || [])[0];
    let vs = null;
    ((ms && ms.MediaStreams) || []).forEach((s) => {
        if (s.Type === "Video" && !vs)
            vs = s;
    });
    return vs ? codecLabel(vs.Codec) : "";
}
/* a series' own DTO and its season DTOs, fetched once per
   series — the season poster and the mapped season/series
   the player path wants ride on these */
const seriesInfoCache = {};
function seriesInfo(seriesId) {
    if (!seriesInfoCache[seriesId]) {
        seriesInfoCache[seriesId] = Promise.all([
            api("/Users/" + session.userId + "/Items/" + seriesId).catch(() => null),
            api("/Shows/" + seriesId + "/Seasons").then((d) => d.Items || []).catch(() => []),
        ]).then((r) => ({ dto: r[0], seasons: r[1] }));
    }
    return seriesInfoCache[seriesId];
}
function epRowTitle(dto) {
    return (dto.SeriesName || "") + " — " + epBadge(dto) + " · " + epTitle(dto);
}
function epMetaLine(dto, seriesDto) {
    const genre = seriesDto && (seriesDto.Genres || [])[0];
    const year = dto.ProductionYear || (seriesDto && seriesDto.ProductionYear) || "";
    const rating = dto.CommunityRating || (seriesDto && seriesDto.CommunityRating);
    return [year, runtimeLabel(dto.RunTimeTicks), genre].filter(Boolean).join(" · ") + ratingLabel(rating || undefined);
}
/* one episode entry, either kind: the row is the series-named
   title with its browse meta line; the pane art is the season
   poster; the player takes the mapped episode */
function epEntry(dto, resumeTicks, info) {
    const seriesDto = info.dto;
    let seasonDto = null;
    info.seasons.forEach((s) => { if (s.Id === dto.SeasonId)
        seasonDto = s; });
    const seriesVM = seriesDto ? mapSeries(seriesDto, null) : {
        kind: "series", id: dto.SeriesId || "", dto, t: dto.SeriesName || "", y: dto.ProductionYear || "",
        sub: "", plot: "", specs: [], tech: null, poster: "", fanart: "", p1: "#1D6E8C", p2: "#0A3247",
    };
    const seasonVM = seasonDto ? mapSeason(seasonDto, seriesVM) : {
        kind: "season", id: dto.SeasonId || "", dto, series: seriesVM,
        t: "Season " + (dto.ParentIndexNumber || ""), y: seriesVM.y, sub: "", plot: "", specs: [], tech: null,
        poster: seriesVM.poster, fanart: "", p1: seriesVM.p1, p2: seriesVM.p2,
    };
    const playItem = mapEpisode(dto, seasonVM, seriesVM);
    return {
        kind: "episode", id: dto.Id, dto,
        t: epRowTitle(dto), sub: epMetaLine(dto, seriesDto), y: dto.ProductionYear || seriesVM.y || "",
        poster: seasonVM.poster || seriesVM.poster, fanart: seriesVM.fanart || "", p1: playItem.p1, p2: playItem.p2,
        minsIn: ticksToMin(resumeTicks), codec: videoCodecOf(dto),
        resumeTicks: resumeTicks || 0, playItem,
    };
}
function loadUnfinished() {
    const resumeP = api("/Users/" + session.userId + "/Items/Resume")
        .then((d) => d.Items || [])
        .catch(() => []);
    const tvLibs = libraries.filter((l) => l.CollectionType === "tvshows");
    const epsP = Promise.all(tvLibs.map((lib) => api(itemsURL(lib.Id, "&IncludeItemTypes=Episode&Limit=1000"))
        .then((d) => d.Items || [])
        .catch(() => []))).then((lists) => {
        let all = [];
        lists.forEach((l) => { all = all.concat(l); });
        return all;
    });
    return Promise.all([resumeP, epsP]).then((res) => {
        const resumeDtos = res[0], allEps = res[1];
        /* the next episode of each series in progress: walk the
           series' episodes in season/episode order; the series
           is in progress when some episode is played or holds a
           resume point, and its next is the first unplayed
           episode after the last one touched */
        const bySeries = {};
        allEps.forEach((ep) => {
            if (!ep.SeriesId)
                return;
            (bySeries[ep.SeriesId] = bySeries[ep.SeriesId] || []).push(ep);
        });
        const nextBySeries = {};
        Object.keys(bySeries).forEach((sid) => {
            const eps = bySeries[sid].slice().sort((a, b) => {
                const sa = a.ParentIndexNumber || 0, sb = b.ParentIndexNumber || 0;
                if (sa !== sb)
                    return sa - sb;
                return (a.IndexNumber || 0) - (b.IndexNumber || 0);
            });
            let lastTouched = -1;
            eps.forEach((ep, i) => {
                const ud = ep.UserData || {};
                if (ud.Played || (ud.PlaybackPositionTicks || 0) > 0)
                    lastTouched = i;
            });
            if (lastTouched < 0)
                return;
            for (let i = lastTouched + 1; i < eps.length; i++) {
                const ud = eps[i].UserData;
                if (!(ud && ud.Played)) {
                    nextBySeries[sid] = eps[i];
                    break;
                }
            }
        });
        /* entry jobs in list order — part-watched in the
           server's Resume order first, then the next episodes
           in the order their series were met; Promise.all
           holds the order however the fetches land */
        const jobs = [];
        resumeDtos.forEach((dto) => {
            const pos = (dto.UserData && dto.UserData.PlaybackPositionTicks) || 0;
            if (dto.Type === "Episode" && dto.SeriesId) {
                jobs.push(seriesInfo(dto.SeriesId).then((info) => epEntry(dto, pos, info)));
            }
            else if (dto.Type === "Movie") {
                const mv = mapMovie(dto, null);
                jobs.push(Promise.resolve({
                    kind: "movie", id: dto.Id, dto,
                    t: mv.t, sub: mv.sub, y: mv.y,
                    poster: mv.poster, fanart: mv.fanart || "", p1: mv.p1, p2: mv.p2,
                    minsIn: ticksToMin(pos), codec: videoCodecOf(dto),
                    resumeTicks: pos, playItem: mv,
                }));
            }
        });
        Object.keys(nextBySeries).forEach((sid) => {
            const dto = nextBySeries[sid];
            jobs.push(seriesInfo(sid).then((info) => epEntry(dto, 0, info)));
        });
        return Promise.all(jobs);
    });
}
let unfCache = null; /* { fp, entries } */
let unfRefresh = false;
function unfFingerprint(entries) {
    return entries.map((e) => e.id + ":" + (e.resumeTicks || 0)).join(",");
}
function renderUnfinished(entries) {
    unfItems = entries;
    renderUnfShelf(entries);
    unfList.rebuildWindow("main", unfItems, (item) => { playUnfinished(item); });
    unfList.state.level = "main";
    unfList.setFocus("main", 0);
    unfList.measureAll();
}
function refreshUnfinished() {
    if (unfRefresh)
        return;
    unfRefresh = true;
    loadUnfinished().then((entries) => {
        const fp = unfFingerprint(entries);
        if (unfCache && unfCache.fp === fp)
            return;
        unfCache = { fp, entries };
        renderUnfShelf(entries);
        if (current === "unfinished") {
            const f = unfList.state.focus;
            unfItems = entries;
            unfList.rebuildWindow("main", unfItems, (item) => { playUnfinished(item); });
            unfList.state.level = "main";
            unfList.setFocus("main", f);
            unfList.measureAll();
        }
    }).catch(() => undefined).then(() => { unfRefresh = false; });
}
function openUnfinished() {
    show("unfinished");
    if (unfCache) {
        renderUnfinished(unfCache.entries);
        refreshUnfinished();
        return;
    }
    loadUnfinished().then((entries) => {
        unfCache = { fp: unfFingerprint(entries), entries };
        renderUnfinished(entries);
    }).catch(() => undefined);
}
function playUnfinished(entry) {
    if (!entry)
        return;
    /* straight to the player, resumed — the detail screen is
       not visited; leaving the player lands back on this list,
       which never stopped being the current screen */
    detailItem = entry.playItem;
    startPlay(entry.resumeTicks || 0);
}
/* ---------- screens ---------- */
const screens = ["desktop", "home", "unfinished", "movies", "tv", "detail", "settings", "search"];
let current = "home";
let lastList = "movies";
function show(name) {
    current = name;
    screens.forEach((s) => {
        document.getElementById("scr-" + s).classList.toggle("active", s === name);
    });
    if (name === "movies")
        moviesList.measureAll();
    if (name === "tv")
        tvList.measureAll();
    if (name === "unfinished")
        unfList.measureAll();
    if (name === "settings")
        measureSettings();
    if (name === "search")
        searchList.measureAll();
    stage.focus({ preventScroll: true });
}
document.querySelectorAll("[data-backlink]").forEach((elm) => {
    const el = elm;
    el.style.cursor = "pointer";
    el.addEventListener("click", () => {
        if (current === "tv" && tvList.state.level === "episodes") {
            tvList.swapTo("seasons", tvList.state.season, -1);
        }
        else if (current === "tv" && tvList.state.level === "seasons") {
            tvList.swapTo("series", tvList.state.seriesIdx, -1);
        }
        else
            show("home");
    });
});
/* ---------- exit: the home menu's Exit closes the app ----------
   There is no start screen: the app opens on the home
   menu, and its Exit is the way out — the same close
   the start screen's Exit once did. */
/* Exit means CLOSE THE APP: inside the
   Android shell the bridge finishes the activity; in a
   plain browser face there is nothing to close, so the
   old desktop screen stands as the harmless fallback */
function closeApp() {
    if (window.GoFinShell && window.GoFinShell.exit) {
        window.GoFinShell.exit();
        return;
    }
    show("desktop");
}
/* ---------- home: one shelf at a time, slide-in, Settings keeps the shelf ----------
   The menu is the clock, then the server's library
   list, then Settings, then Exit. */
const homeSide = document.getElementById("homeSide");
const homeMenuEl = document.getElementById("homeMenu");
let homeItems = [];
let homeFocus = 0;
let lastShelfKey = "";
function visibleShelfKey() {
    const v = homeSide.querySelector('.home-preview:not([hidden]):not([data-set="unfinished"])');
    return v ? v.dataset.set : lastShelfKey;
}
function homeLayout() {
    homeItems.forEach((li, i) => { li.classList.toggle("focused", i === homeFocus); });
    if (!homeItems.length)
        return;
    const li = homeItems[homeFocus];
    let target = li.dataset.preview;
    if (target === "settings" || target === "exit")
        target = visibleShelfKey();
    homeSide.querySelectorAll(".home-preview").forEach((node) => {
        const p = node;
        const showIt = p.dataset.set === target;
        const was = p.hidden;
        p.hidden = !showIt;
        if (showIt && was) {
            p.classList.remove("slide-in");
            void p.offsetWidth;
            p.classList.add("slide-in");
            if (p.dataset.set !== "settings" && p.dataset.set !== "unfinished")
                lastShelfKey = p.dataset.set;
        }
    });
}
/* the Continue Watching glyph: the iPhone face's
   history mark, the standard on every face — paths verbatim */
const CLOCK_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3.51 15a9 9 0 1 0 2.13-9.36L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l4 2"/></svg>';
/* the library each menu entry opens, by entry index —
   the shipped app hung it on the element itself */
const homeLibByEl = new Map();
function buildHome() {
    homeMenuEl.innerHTML = "";
    homeSide.innerHTML = "";
    homeItems = [];
    homeLibByEl.clear();
    /* the clock stands above the first library — the icon
       alone, no label; its side pane previews the list
       itself, on the libraries' own shelf */
    const clockLi = document.createElement("li");
    clockLi.className = "clock-entry";
    clockLi.dataset.act = "unfinished";
    clockLi.dataset.preview = "unfinished";
    clockLi.setAttribute("role", "button");
    clockLi.setAttribute("aria-label", "Continue Watching");
    clockLi.innerHTML = CLOCK_SVG;
    homeMenuEl.appendChild(clockLi);
    homeItems.push(clockLi);
    const ud = document.createElement("div");
    ud.className = "home-preview";
    ud.dataset.set = "unfinished";
    ud.hidden = true;
    ud.innerHTML = '<div class="home-posters"></div>';
    homeSide.appendChild(ud);
    libraries.forEach((lib) => {
        const li = document.createElement("li");
        li.textContent = lib.Name;
        li.dataset.act = "lib";
        li.dataset.preview = "lib-" + lib.Id;
        homeLibByEl.set(li, lib);
        homeMenuEl.appendChild(li);
        homeItems.push(li);
        const d = document.createElement("div");
        d.className = "home-preview";
        d.dataset.set = "lib-" + lib.Id;
        d.hidden = true;
        d.innerHTML = '<div class="side-label">' + esc(lib.Name) + '</div><div class="home-posters"></div>';
        homeSide.appendChild(d);
    });
    const setLi = document.createElement("li");
    setLi.textContent = "Settings";
    setLi.dataset.act = "settings";
    setLi.dataset.preview = "settings";
    homeMenuEl.appendChild(setLi);
    homeItems.push(setLi);
    const exitLi = document.createElement("li");
    exitLi.textContent = "Exit";
    exitLi.dataset.act = "exit";
    exitLi.dataset.preview = "exit";
    homeMenuEl.appendChild(exitLi);
    homeItems.push(exitLi);
    const sd = document.createElement("div");
    sd.className = "home-preview";
    sd.dataset.set = "settings";
    sd.hidden = true;
    sd.innerHTML = '<div class="side-label">Settings</div><div class="home-settings-note"><span class="s-brand"><svg viewBox="0 0 64 48" aria-hidden="true"><path fill="#00C8FF" d="M10 36c4-14 14-26 30-32-2 10-1 20 6 32-6-3-12-4-18-4s-12 1-18 4Z"/></svg><span>GO<b>FIN</b></span></span><p>Server, libraries and playback</p></div>';
    homeSide.appendChild(sd);
    homeItems.forEach((li, i) => {
        li.addEventListener("click", () => {
            homeFocus = i;
            homeLayout();
            runHomeItem(li);
        });
        /* WEB: hovering a menu entry focuses it, shelf and
           all — the click above stays the Enter */
        li.addEventListener("mouseenter", () => {
            homeFocus = i;
            homeLayout();
        });
    });
    homeFocus = 0;
    if (libraries.length)
        lastShelfKey = "lib-" + libraries[0].Id;
    homeLayout();
    libraries.forEach((lib) => { loadShelf(lib); });
    loadUnfinished().then((entries) => {
        unfCache = { fp: unfFingerprint(entries), entries };
        renderUnfShelf(entries);
    }).catch(() => undefined);
}
function runHomeItem(li) {
    if (li.dataset.act === "exit")
        closeApp();
    else if (li.dataset.act === "settings")
        show("settings");
    else if (li.dataset.act === "unfinished")
        openUnfinished();
    else if (li.dataset.act === "lib") {
        const lib = homeLibByEl.get(li);
        if (lib)
            openLibrary(lib);
    }
}
function loadShelf(lib) {
    const extra = lib.CollectionType === "tvshows" ? "&IncludeItemTypes=Series&Limit=5" : "&IncludeItemTypes=Movie&Limit=5";
    api(itemsURL(lib.Id, extra)).then((d) => {
        const items = (d.Items || []).map((dto) => lib.CollectionType === "tvshows" ? mapSeries(dto, lib) : mapMovie(dto, lib));
        const shelf = homeSide.querySelector('.home-preview[data-set="lib-' + lib.Id + '"] .home-posters');
        if (!shelf)
            return;
        shelf.innerHTML = items.map((m, i) => '<div class="home-tile' + (i >= 3 ? " tv-tile" : "") + '"><div class="mini">' + posterHTML(m, false) + '</div><div class="cap">' + esc(m.t) + "</div></div>").join("");
    }).catch(() => undefined);
}
/* the Continue Watching preview: the view's own entries,
   first five, on the libraries' shelf markup — fed by the
   same loadUnfinished the view itself opens with, so the
   pane previews exactly what the menu entry opens */
function renderUnfShelf(entries) {
    const shelf = homeSide.querySelector('.home-preview[data-set="unfinished"] .home-posters');
    if (!shelf)
        return;
    shelf.innerHTML = entries.slice(0, 5).map((m, i) => '<div class="home-tile' + (i >= 3 ? " tv-tile" : "") + '"><div class="mini">' + posterHTML(m, false) + '</div><div class="cap">' + esc(m.t) + "</div></div>").join("");
}
/* the side posters are display only — no click
   handler stands on homeSide any more. The menu is the
   only way in; a poster can never take focus or a press. */
/* ---------- search ----------
   Right on a menu opens it — the header pill made real.
   Typing asks the server (its Items SearchTerm, the whole
   catalogue); the results stand in the browse two-pane
   like a library list: Up/Down walk, Enter opens, and
   Left (or Esc) returns to the menu the press came from.
   A movie or episode result opens its detail page (whose
   own back step returns here); a series result goes to
   the TV library, focused on that series. */
let searchFrom = "home";
let searchItems = [];
let searchTimer = null;
const searchInput = document.getElementById("searchInput");
const searchNote = document.getElementById("searchNote");
const searchList = makePaneList("scr-search", {
    items: () => searchItems[searchList.state.focus],
    paneArt: (_key, item) => posterHTML(item, true),
    count: () => "",
    open: (st) => { openSearchResult(searchItems[st.focus]); },
});
searchList.buildWindow("main", [], () => undefined);
searchList.state.level = "main";
function openSearch() {
    searchFrom = current === "settings" ? "settings" : "home";
    show("search");
    /* the box takes the keys: on the TV face the WebView
       raises the system keyboard for a focused input */
    searchInput.focus();
}
function closeSearch() {
    show(searchFrom);
}
function libFor(dto) {
    return libraries.filter((l) => l.Id === dto.ParentId)[0] || null;
}
function runSearch() {
    const term = searchInput.value.trim();
    if (!term) {
        searchItems = [];
        searchNote.textContent = "";
        searchList.rebuildWindow("main", [], () => undefined);
        searchList.setFocus("main", 0);
        searchList.measureAll();
        return;
    }
    api("/Users/" + session.userId + "/Items?Recursive=true&SearchTerm=" + encodeURIComponent(term) +
        "&IncludeItemTypes=Movie,Series,Episode&Fields=MediaSources,People,Genres&Limit=50")
        .then((d) => {
        if (current !== "search" || searchInput.value.trim() !== term)
            return undefined; /* a newer term owns the pane */
        const jobs = (d.Items || []).map((dto) => {
            if (dto.Type === "Movie")
                return Promise.resolve(mapMovie(dto, libFor(dto)));
            if (dto.Type === "Series")
                return Promise.resolve(mapSeries(dto, libFor(dto)));
            if (dto.Type === "Episode") {
                /* an episode maps off its season + series, the
                   same pair the TV wheel builds — fetched once
                   per series through seriesInfo */
                if (!dto.SeriesId)
                    return Promise.resolve(null);
                return seriesInfo(dto.SeriesId).then((info) => {
                    if (!info.dto)
                        return null;
                    const series = mapSeries(info.dto, null);
                    const sdto = (info.seasons || []).filter((s) => s.Id === dto.SeasonId)[0];
                    if (!sdto)
                        return null;
                    return mapEpisode(dto, mapSeason(sdto, series), series);
                }).catch(() => null);
            }
            return Promise.resolve(null);
        });
        return Promise.all(jobs).then((mapped) => {
            if (current !== "search" || searchInput.value.trim() !== term)
                return;
            searchItems = mapped.filter((m) => Boolean(m));
            searchNote.textContent = searchItems.length ? "" : "No titles match \u201C" + term + "\u201D";
            searchList.rebuildWindow("main", searchItems, (item) => { openSearchResult(item); });
            searchList.state.level = "main";
            searchList.setFocus("main", 0);
            searchList.measureAll();
        });
    }).catch(() => undefined);
}
function openSearchResult(item) {
    if (!item)
        return;
    if (item.kind === "series") {
        const lib = item.lib || libFor(item.dto);
        if (!lib)
            return;
        openLibrary(lib);
        /* the library lands async (cache or load) — walk the
           series window to the title once it stands; if it
           never does, the list stands at its head, no worse */
        let tries = 0;
        const iv = window.setInterval(() => {
            tries++;
            let idx = -1;
            seriesItems.forEach((s, i) => { if (s.id === item.id)
                idx = i; });
            if (idx >= 0) {
                tvList.setFocus("series", idx);
                tvList.measureAll();
                window.clearInterval(iv);
            }
            else if (tries > 30 || current !== "tv")
                window.clearInterval(iv);
        }, 100);
        return;
    }
    openDetail(item, "search");
}
searchInput.addEventListener("input", () => {
    if (searchTimer !== null)
        window.clearTimeout(searchTimer);
    searchTimer = window.setTimeout(runSearch, 250);
});
searchInput.addEventListener("keydown", (e) => {
    /* while typing, the document handler steps aside for
       the box (its input guard) — the keys that leave the
       box are handled here: Down or Enter hands the keys
       to the results, Esc leaves search */
    if (e.key === "ArrowDown" || e.key === "Enter") {
        e.preventDefault();
        searchInput.blur();
        stage.focus({ preventScroll: true });
    }
    else if (e.key === "Escape") {
        e.preventDefault();
        closeSearch();
    }
});
document.getElementById("searchBack").addEventListener("click", () => { closeSearch(); });
/* WEB: the home header's search pill is a mouse carrier
   like every other. It was missed because the keyboard
   never focuses it — Right opens search directly, so the
   focus walk has no slot for it and the port's hover
   wiring (which hangs off the focus carriers) had
   nothing to hang on. Hover wears the focus pop; a
   click is the Right press itself — openSearch lands
   on the search screen with the cursor in the box. */
const searchPill = document.querySelector("#scr-home .s-search");
searchPill.addEventListener("mouseenter", () => { searchPill.classList.add("focused"); });
searchPill.addEventListener("mouseleave", () => { searchPill.classList.remove("focused"); });
searchPill.addEventListener("click", () => { openSearch(); });
/* ---------- detail ---------- */
let detailItem = null, playing = false, playerOpen = false;
/* the pending .on removal behind the player's
   close fade (exitPlayer arms it, revealPlayer cancels) */
let playerCloseTimer = 0;
let likes = null;
let finished = false;
const detailBtns = Array.prototype.slice.call(document.querySelectorAll("#detailActions button"));
let detailFocus = 0;
let subOpen = false, subFocus = 0, subChoice = "off";
let subOpts = [];
let castList = [], castStart = 0, castFocus = -1;
/* the detail screen's fanart: the server's web item
   page lays the item's OWN backdrop under its blue —
   its backdropurl keys off the item alone, no
   inheritance, and an episode carries no backdrop of
   its own (episodes hold stills only), so an episode
   page sits on the plain gradient. But the last menu
   for shows wears THAT SHOW'S backdrop — the detail
   now falls back to the item's inherited fanart (the
   browse chain's season → series fallback) when the
   item has no backdrop of its own. A movie's own
   backdrop is its fanart either way, so movie detail
   is unchanged */
const paintDetailFanart = makeFanartPainter(document.querySelector("#scr-detail [data-fanart]"));
function castPageSize() { return stage.classList.contains("tv") ? 4 : 5; } /* the browser face pages cast five at a time; four only under TV scale */
function renderCast() {
    const rowEl = document.getElementById("castRow");
    rowEl.innerHTML = "";
    castList.forEach((p, i) => {
        const d = document.createElement("div");
        d.className = "cast-person";
        const inWin = i >= castStart && i < castStart + castPageSize();
        if (!inWin)
            d.hidden = true;
        const face = p.img
            ? '<img class="cast-face" src="' + p.img + '" alt="">'
            : '<div class="cast-face cast-initial" style="--p1:' + p.p1 + ";--p2:" + p.p2 + '">' + esc(p.n.charAt(0)) + "</div>";
        d.innerHTML = face + '<span class="cast-name">' + esc(p.n) + '</span><span class="cast-role">' + esc(p.r) + "</span>";
        /* WEB: hovering a member focuses it, the same member
           walk the arrows walk (a member carries no action,
           on hover or on Enter) */
        d.addEventListener("mouseenter", () => {
            castFocus = i;
            paintCastFocus();
            detailLayout();
        });
        rowEl.appendChild(d);
    });
    document.querySelector("#scr-detail .cast-head").style.display = castList.length ? "" : "none";
    document.getElementById("castPrev").classList.toggle("off", castStart === 0);
    document.getElementById("castNext").classList.toggle("off", castStart + castPageSize() >= castList.length);
    paintCastFocus();
}
/* castFocus: -1 stands on the icon row; 0..
   castList.length-1 is the focused cast MEMBER — the
   cast row is a member walk now, not the two paging
   buttons (they keep their click paging below, and a
   page turn carries the member focus to the page head) */
function paintCastFocus() {
    Array.prototype.forEach.call(document.querySelectorAll("#castRow .cast-person"), (el, i) => {
        el.classList.toggle("focused", i === castFocus);
    });
}
function ensureCastVisible() {
    if (castFocus < 0)
        return;
    const size = castPageSize();
    if (castFocus < castStart)
        castStart = castFocus;
    else if (castFocus >= castStart + size)
        castStart = castFocus - size + 1;
}
function pageCast(dir) {
    const size = castPageSize();
    castStart = Math.max(0, Math.min(castList.length - size, castStart + dir * size));
    if (dir > 0 && castStart + size >= castList.length)
        castStart = Math.max(0, castList.length - size);
    if (castFocus >= 0)
        castFocus = castStart;
    renderCast();
    /* a page TURN crossfades the band (container only);
       the member walk's own renderCast calls never come through
       here, so focus stays instant */
    const rowEl = document.getElementById("castRow");
    rowEl.classList.remove("page-in");
    void rowEl.offsetWidth;
    rowEl.classList.add("page-in");
}
document.getElementById("castPrev").addEventListener("click", () => { pageCast(-1); });
document.getElementById("castNext").addEventListener("click", () => { pageCast(1); });
/* subtitle menu from the item's own streams, filled
   with the file's real tracks; bitmap tracks
   ride disabled, as the browser player cannot show them */
const BITMAP_SUBS = { pgssub: 1, hdmv_pgs_subtitle: 1, dvd_subtitle: 1, dvb_subtitle: 1, vobsub: 1 };
function buildSubMenu(dto) {
    const menu = document.getElementById("subMenu");
    menu.innerHTML = "";
    subOpts = [];
    const off = document.createElement("button");
    off.type = "button";
    off.className = "sub-opt";
    off.dataset.sub = "off";
    off.textContent = "Off";
    menu.appendChild(off);
    subOpts.push(off);
    const ms = (dto.MediaSources || [])[0];
    ((ms && ms.MediaStreams) || []).forEach((s) => {
        if (s.Type !== "Subtitle")
            return;
        const b = document.createElement("button");
        b.type = "button";
        b.className = "sub-opt";
        b.dataset.sub = String(s.Index);
        b.dataset.subLang = s.Language || "";
        let label = s.DisplayTitle || langName(s.Language) || ("Track " + s.Index);
        if (BITMAP_SUBS[(s.Codec || "").toLowerCase()]) {
            b.disabled = true;
            b.classList.add("disabled");
            b.title = "Bitmap subtitle track — the browser player cannot show it";
            label += " (bitmap)";
        }
        b.textContent = label;
        menu.appendChild(b);
        subOpts.push(b);
    });
    subOpts.forEach((o, i) => {
        o.addEventListener("click", () => {
            if (o.disabled)
                return;
            subChoice = o.dataset.sub;
            subFocus = i;
            paintSubs();
            closeSubs();
            applySubs();
        });
        /* WEB: hovering a row focuses it — disabled rows are
           skipped, exactly as the arrow walk skips them */
        o.addEventListener("mouseenter", () => {
            if (o.disabled)
                return;
            subFocus = i;
            paintSubs();
        });
    });
    subChoice = "off";
    subFocus = 0;
    paintSubs();
}
function openSubs() {
    subOpen = true;
    subFocus = 0;
    document.getElementById("subMenu").classList.add("on");
    paintSubs();
    detailLayout();
}
function closeSubs() {
    subOpen = false;
    document.getElementById("subMenu").classList.remove("on");
    detailLayout();
}
function paintSubs() {
    subOpts.forEach((o, i) => {
        o.classList.toggle("focused", subOpen && i === subFocus);
        o.classList.toggle("on", o.dataset.sub === subChoice);
    });
}
function openDetail(item, from) {
    detailItem = item;
    lastList = from || lastList;
    document.getElementById("detailFrame").innerHTML = posterHTML(item, true);
    /* the badge row stands under the detail poster
       where the title/sub text stood — the title lives on
       the list side now */
    document.getElementById("detailBadges").innerHTML = badgeRowHTML(item.tech);
    document.getElementById("detailSpecs").innerHTML = (item.specs || []).map((s) => "<span>" + esc(s) + "</span>").join("");
    document.getElementById("detailPlot").textContent = item.plot || "";
    document.getElementById("detailBackWord").textContent = "Back to " +
        (from === "search" ? "Search" : from === "tv" ? (item.series ? item.series.t : "TV Shows") : (item.lib ? item.lib.Name : "Movies"));
    likes = item.dto.UserData && item.dto.UserData.Likes != null ? item.dto.UserData.Likes : null;
    paintLikes();
    finished = !!(item.dto.UserData && item.dto.UserData.Played);
    paintFinished();
    castList = peopleOf(item.dto).map((p) => {
        const pal = paletteFor(p.n);
        return { n: p.n, r: p.r, img: p.img, p1: pal[0], p2: pal[1] };
    });
    castStart = 0;
    castFocus = -1;
    renderCast();
    buildSubMenu(item.dto);
    paintDetailFanart(backdropOf(item.dto) || item.fanart || "");
    detailFocus = 0;
    detailLayout();
    closeSubs();
    exitPlayer();
    show("detail");
    /* a fresh copy of the DTO (full user data rides it), so the
       resume point and thumbs are the server's current truth */
    api("/Users/" + session.userId + "/Items/" + item.id).then((dto) => {
        if (!dto || detailItem !== item)
            return;
        item.dto = dto;
        paintDetailFanart(backdropOf(dto) || item.fanart || "");
        item.plot = dto.Overview || item.plot;
        item.tech = dto.TechInfo || item.tech;
        document.getElementById("detailBadges").innerHTML = badgeRowHTML(item.tech);
        item.specs = specLines(dto);
        document.getElementById("detailPlot").textContent = item.plot;
        document.getElementById("detailSpecs").innerHTML = item.specs.map((s) => "<span>" + esc(s) + "</span>").join("");
        likes = dto.UserData && dto.UserData.Likes != null ? dto.UserData.Likes : null;
        paintLikes();
        finished = !!(dto.UserData && dto.UserData.Played);
        paintFinished();
        castList = peopleOf(dto).map((p) => {
            const pal = paletteFor(p.n);
            return { n: p.n, r: p.r, img: p.img, p1: pal[0], p2: pal[1] };
        });
        castStart = 0;
        renderCast();
        buildSubMenu(dto);
    }).catch(() => undefined);
}
function detailLayout() {
    detailBtns.forEach((b, i) => { b.classList.toggle("focused", castFocus < 0 && !subOpen && i === detailFocus); });
    /* while focus is in the cast, the icon row paints
       NOTHING selected — the like/dislike/finished state lights
       (.on) dim with it, or a lit icon reads as a second
       selection sitting alongside the cast focus. The state
       itself is untouched; the lights return with the focus. */
    document.getElementById("detailActions").classList.toggle("in-cast", castFocus >= 0);
}
function paintLikes() {
    detailBtns.forEach((b) => {
        if (b.dataset.act === "like")
            b.classList.toggle("on", likes === true);
        if (b.dataset.act === "dislike")
            b.classList.toggle("on", likes === false);
    });
}
function saveLikes() {
    if (!detailItem)
        return;
    api("/Users/" + session.userId + "/Items/" + detailItem.id + "/UserData", {
        method: "POST", body: { Likes: likes },
    }).catch(() => undefined);
}
function paintFinished() {
    detailBtns.forEach((b) => {
        if (b.dataset.act === "finished") {
            b.classList.toggle("on", finished === true);
            b.setAttribute("aria-pressed", finished === true ? "true" : "false");
        }
    });
}
/* ---------- finished: the checkmark ----------
   The check is the title's played state, worked through
   the server's own routes: POST /Users/{id}/PlayedItems/
   {item} marks it, DELETE un-marks it, and each answers
   the item's UserDataDto (the UserData POST the thumbs
   ride honours Likes only — played keeps its own route).
   One wrinkle the app covers: the server's mark clears
   the resume point (a finished item has nothing to
   resume), so before marking, the app stashes the
   standing position; un-marking writes it back through
   the playback-report path — a Progress report saves the
   point, and a zero-position Stopped under the same
   session id removes the brief reported session without
   settling anything — and the title returns to Continue
   Watching at its old spot. A title marked somewhere
   else carries no stash: un-marking it just clears the
   flag, and it stays out of the list until it is played
   again. */
const FINPOS_KEY = "gofin.tvapp.finishedpos";
function finPosMap() {
    try {
        return (JSON.parse(localStorage.getItem(FINPOS_KEY) || "{}") || {});
    }
    catch {
        return {};
    }
}
function stashFinPos(id, ticks) {
    const m = finPosMap();
    if (ticks > 0)
        m[id] = ticks;
    else
        delete m[id];
    try {
        localStorage.setItem(FINPOS_KEY, JSON.stringify(m));
    }
    catch { /* storage closed */ }
}
function takeFinPos(id) {
    const m = finPosMap(), t = m[id] || 0;
    if (t) {
        delete m[id];
        try {
            localStorage.setItem(FINPOS_KEY, JSON.stringify(m));
        }
        catch { /* storage closed */ }
    }
    return t;
}
function restoreResumePoint(id, ticks) {
    const sid = "finpos-" + Date.now() + "-" + Math.floor(Math.random() * 1e9);
    return api("/Sessions/Playing/Progress", { method: "POST", body: {
            ItemId: id, PlaySessionId: sid, PositionTicks: ticks, IsPaused: true,
        } }).catch(() => undefined).then(() => api("/Sessions/Playing/Stopped", { method: "POST", body: {
            ItemId: id, PlaySessionId: sid, PositionTicks: 0, IsPaused: false,
        } }).catch(() => undefined));
}
function setFinished(on) {
    if (!detailItem)
        return;
    const item = detailItem, id = item.id;
    finished = on;
    paintFinished();
    if (on) {
        const ud = (item.dto && item.dto.UserData) || {};
        stashFinPos(id, ud.PlaybackPositionTicks || 0);
        api("/Users/" + session.userId + "/PlayedItems/" + id, { method: "POST" }).then((dto) => {
            if (detailItem === item && item.dto && dto)
                item.dto.UserData = dto;
        }).catch(() => undefined);
    }
    else {
        api("/Users/" + session.userId + "/PlayedItems/" + id, { method: "DELETE" }).then((dto) => {
            if (detailItem === item && item.dto && dto)
                item.dto.UserData = dto;
            const stash = takeFinPos(id);
            if (stash > 0) {
                restoreResumePoint(id, stash).then(() => {
                    if (detailItem === item && item.dto && item.dto.UserData)
                        item.dto.UserData.PlaybackPositionTicks = stash;
                });
            }
        }).catch(() => undefined);
    }
}
function runDetail() {
    const act = detailBtns[detailFocus].dataset.act;
    if (act === "play")
        startPlay(0);
    if (act === "resume") {
        const ticks = detailItem && detailItem.dto.UserData ? detailItem.dto.UserData.PlaybackPositionTicks || 0 : 0;
        startPlay(ticks);
    }
    if (act === "finished") {
        setFinished(!finished);
    }
    if (act === "like") {
        likes = likes === true ? null : true;
        paintLikes();
        saveLikes();
    }
    if (act === "dislike") {
        likes = likes === false ? null : false;
        paintLikes();
        saveLikes();
    }
    if (act === "subs") {
        if (subOpen)
            closeSubs();
        else
            openSubs();
    }
    if (act === "back") {
        show(lastList);
    }
}
detailBtns.forEach((b, i) => {
    b.addEventListener("click", () => {
        castFocus = -1;
        paintCastFocus();
        if (subOpen && b.dataset.act !== "subs")
            closeSubs();
        detailFocus = i;
        detailLayout();
        runDetail();
    });
    /* WEB: hovering an icon focuses it and brings the
       focus home from the cast row — the click above
       stays the Enter */
    b.addEventListener("mouseenter", () => {
        castFocus = -1;
        paintCastFocus();
        detailFocus = i;
        detailLayout();
    });
});
/* WEB: the detail screen's back button above the poster
   — a mouse surface only, in the search pill's
   pattern: the keyboard's focus walk
   and Back key are untouched. Hover wears the carriers'
   pop; the click is the remote's Back press itself —
   the very keydown the document handler answers,
   dispatched the way the wheel dispatches its arrows —
   so the peel is the handler's own (sub menu → cast →
   the list the detail came from), never a copy of it
   and never a hard-coded target. */
const detailBackBtn = document.getElementById("detailBack");
detailBackBtn.addEventListener("mouseenter", () => { detailBackBtn.classList.add("focused"); });
detailBackBtn.addEventListener("mouseleave", () => { detailBackBtn.classList.remove("focused"); });
detailBackBtn.addEventListener("click", () => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
});
/* ---------- fullscreen player: Play takes the whole screen ----------
   A real player: the server's web player's own flow
   (its item page is the reference) — PlaybackInfo
   negotiates the session, the browser is asked the
   whole codec question before any load, direct play
   goes first, and a refusal swaps ONCE to the
   transcode (HLS where the browser plays HLS natively,
   the progressive MP4 elsewhere). Sessions report
   Playing / Progress / Stopped, so resume points and
   watched state land in the server's user data.
   Leaving pauses — and the Stopped report is what
   writes the resume point; teardown never clears it. */
const fsPlayer = document.getElementById("fsPlayer");
const video = document.getElementById("fpVideo");
let fellBack = false, wantedPlay = false;
let started = false, stopped = false, fsWanted = false;
let playSessionId = "", mediaSourceId = "";
let progressTimer = null, watchdogTimer = null, stallTimer = null;
let directSrc = "", transcodeSrc = "";
let hlsPlayer = null; /* the live hls.js instance, if the HLS path runs through it */
let lastTimeSeen = -1, stuckCount = 0;
let revealed = false, hudTimer = null;
const fpHud = fsPlayer.querySelector(".fp-hud");
const fpTrack = document.getElementById("fpTrack");
const fpChip = document.getElementById("fpChip");
const fpNextCard = document.getElementById("fpNextCard");
const fpNextTitle = document.getElementById("fpNextTitle");
const fpNextImg = document.getElementById("fpNextImg");
const fpNextCount = document.getElementById("fpNextCount");
const fpCC = document.getElementById("fpCC");
const fpCCPanel = document.getElementById("fpCCPanel");
const fpGhost = document.getElementById("fpGhost");
const fpMarker = document.getElementById("fpMarker");
const fpReadout = document.getElementById("fpReadout");
const fpCaption = document.getElementById("fpCaption");
const fpCaptionText = document.getElementById("fpCaptionText");
/* a text track that appears on the element mid-play —
   one hls.js materializes for a playlist rendition —
   stands disabled from birth: applySubs
   re-disables the whole list the moment one is added, so
   no pipeline track can sit "showing" between its
   creation and the next applySubs call site */
if (video.textTracks && video.textTracks.addEventListener) {
    video.textTracks.addEventListener("addtrack", () => {
        if (playerOpen)
            applySubs();
    });
}
/* the player focus state: 0 rest — the bar is
   down and the arrows seek instantly — or the bar stands
   open on one of its stops: 1 the TRACK itself (Down from
   rest lands here; Left/Right scrub it through the
   press-chain), 2 the chip in the bar row's chip slot
   (Next Episode, or Skip Intro while the position is
   inside the intro zone), 3 the CC pill,
   present only when the playing item carries embedded
   text subtitle streams. Down advances stop by stop,
   Up retreats, and Up from the track closes the bar
   back to rest; Back peels panel → bar → out. */
let focusLevel = 0;
let nextInfo = null; /* {forId, item, badge, resumeTicks} for the playing episode */
function ticksNow() { return video ? Math.floor(video.currentTime * 10000000) : 0; }
function mediaDuration() {
    if (video && isFinite(video.duration) && video.duration > 0)
        return video.duration;
    return detailItem && detailItem.dto.RunTimeTicks ? detailItem.dto.RunTimeTicks / 10000000 : 0;
}
function report(path, posTicks, paused, beacon) {
    if (!detailItem)
        return;
    const body = JSON.stringify({
        ItemId: detailItem.id, PlaySessionId: playSessionId,
        MediaSourceId: mediaSourceId, PositionTicks: posTicks,
        IsPaused: !!paused, PlayMethod: fellBack ? "Transcode" : "DirectPlay",
    });
    if (beacon && navigator.sendBeacon) {
        try {
            navigator.sendBeacon(API_BASE + path, new Blob([body], { type: "application/json" }));
        }
        catch { /* beacon refused */ }
        return;
    }
    try {
        const p = fetch(API_BASE + path, { method: "POST",
            headers: { "Content-Type": "application/json", "X-Emby-Token": session.token },
            body, keepalive: true });
        if (p && p.catch)
            p.catch(() => undefined);
    }
    catch { /* report refused */ }
}
function startProgressTimer() {
    if (progressTimer !== null)
        return;
    progressTimer = window.setInterval(() => {
        if (video && started && !stopped && !video.paused && !video.ended) {
            report("/Sessions/Playing/Progress", ticksNow(), false);
        }
    }, 10000);
}
window.addEventListener("pagehide", () => {
    if (started && !stopped) {
        stopped = true;
        report("/Sessions/Playing/Stopped", ticksNow(), false, true);
    }
});
/* the codec question, asked whole — the web player's own
   probe strings (from its item page) */
function videoCodecString(vc, transfer) {
    switch (vc) {
        case "h264": return "avc1.640028";
        case "hevc": return (transfer === "smpte2084" || transfer === "arib-std-b67") ? "hev1.2.4.L120.B0" : "hev1.1.6.L120.B0";
        case "av1": return "av01.0.05M.08";
        case "vp9": return "vp09.00.10.08";
        case "vp8": return "vp8";
        case "mpeg4": return "mp4v.20.8";
    }
    return "";
}
function audioCodecString(ac) {
    switch (ac) {
        case "aac": return "mp4a.40.2";
        case "mp3": return "mp3";
        case "opus": return "opus";
        case "vorbis": return "vorbis";
        case "flac": return "flac";
        case "ac3": return "ac-3";
        case "eac3": return "ec-3";
        case "alac": return "alac";
    }
    return "";
}
function probeSaysNo(dto) {
    const ms = (dto.MediaSources || [])[0];
    if (!ms || !video.canPlayType)
        return false;
    const containerTypes = {
        mkv: "video/x-matroska", webm: "video/webm", mp4: "video/mp4", m4v: "video/mp4",
        mov: "video/quicktime", avi: "video/x-msvideo", ts: "video/mp2t", m2ts: "video/mp2t",
        wmv: "video/x-ms-wmv", flv: "video/x-flv", ogv: "video/ogg", "3gp": "video/3gpp",
    };
    const ct = containerTypes[(ms.Container || dto.Container || "").toLowerCase()];
    if (!ct)
        return false;
    let vs = null, as = null, transfer = "";
    (ms.MediaStreams || []).forEach((s) => {
        if (s.Type === "Video" && !vs) {
            vs = s;
            transfer = s.ColorTransfer || "";
        }
        if (s.Type === "Audio" && (!as || s.IsDefault))
            as = s;
    });
    const codecs = [];
    const vc = vs ? videoCodecString(vs.Codec || "", transfer) : "";
    if (vc)
        codecs.push(vc);
    const ac = as ? audioCodecString(as.Codec || "") : "";
    if (ac)
        codecs.push(ac);
    const probe = codecs.length ? ct + '; codecs="' + codecs.join(", ") + '"' : ct;
    return !video.canPlayType(probe);
}
function paintPlayer() {
    const dur = mediaDuration();
    const cur = video ? video.currentTime || 0 : 0;
    document.getElementById("fpFill").style.width = (dur > 0 ? Math.min(100, cur / dur * 100) : 0) + "%";
    document.getElementById("fpTime").textContent = clockLabel(cur) + " / " + clockLabel(dur);
    document.getElementById("fpState").innerHTML = playing ? PLAY_ICON_SVG : PAUSE_ICON_SVG; /* drawn Material paths, no font glyphs */
    /* safety net: a stream that is demonstrably presenting
       (data ready, clock moving) reveals even if the frame
       callback never landed */
    if (!revealed && playerOpen && video && video.readyState >= 3 && cur > 0)
        revealPlayer();
    updateChip();
    paintCaption();
    paintCC();
}
/* the HUD comes up with the picture and on any keypress,
   then fades after 5 s of untouched playback; while paused
   it stays up — the viewer is reading it */
function showHud() {
    if (!fpHud)
        return;
    fpHud.classList.remove("dim");
    if (hudTimer !== null) {
        window.clearTimeout(hudTimer);
        hudTimer = null;
    }
    if (playing) {
        hudTimer = window.setTimeout(() => {
            hudTimer = null;
            if (!playerOpen || !playing)
                return;
            /* the open CC track panel is a menu being picked
               from, not the bar standing idle — it owns the
               keys while it stands, so it is left standing */
            if (ccOpen) {
                showHud();
                return;
            }
            /* the bar fades after
               5 s no matter where focus sits in it — a focused
               button in the row no longer holds it up. Focus
               falls back to rest as the bar goes, so the
               arrows seek and Enter plays/pauses straight
               away again. A surfaced chip needs no guard
               here: updateChip holds the HUD up on its own
               for the chip's whole zone */
            if (focusLevel !== 0)
                setPlayerFocus(0);
            fpHud.classList.add("dim");
        }, 5000);
    }
}
/* focus in the player is the bar and its stops: rest
   (0), the track (1), the chip (2), the CC pill (3) —
   the track wears the ring; the chip and the CC pill
   are lit-up only when focused */
function setPlayerFocus(level) {
    focusLevel = level;
    if (fpTrack)
        fpTrack.classList.toggle("focused", level === 1);
    if (fpChip)
        fpChip.classList.toggle("focused", level === 2);
    if (fpCC)
        fpCC.classList.toggle("focused", level === 3);
}
/* the stops the open bar holds for this item, in walk
   order: the track always; the chip when its slot is
   filled; the CC pill when the item carries text
   subtitle streams */
function focusStops() {
    const stops = [1];
    if (chipSlot())
        stops.push(2);
    if (ccStreams.length)
        stops.push(3);
    return stops;
}
/* the directions line under the bar is deleted: the
   bar stands on its own — no hint text in any state,
   rest, row open, or panel open. There is no seek
   readout either: a skip moves the fill and the clock,
   and that is the whole of its feedback. */
/* the black player stays hidden until the video is actually
   presenting — no empty black screen ahead of the picture */
function revealPlayer() {
    if (revealed)
        return;
    revealed = true;
    /* a reopen inside the close fade cancels the pending
       removal: the new picture never gets stripped */
    if (playerCloseTimer) {
        window.clearTimeout(playerCloseTimer);
        playerCloseTimer = 0;
    }
    fsPlayer.classList.remove("closing");
    fsPlayer.classList.add("on");
    showHud();
}
function onPlayingReveal() { revealPlayer(); }
/* reveal on the first PAINTED frame, not merely on the
   'playing' event (which can precede the frame and showed
   the engine's grey play-glyph poster); engines without
   the frame callback keep the 'playing' road */
let frameCb = 0;
function armFrameReveal() {
    if (video.requestVideoFrameCallback) {
        frameCb = video.requestVideoFrameCallback(() => { frameCb = 0; revealPlayer(); });
    }
    else {
        video.addEventListener("playing", onPlayingReveal);
    }
}
function disarmFrameReveal() {
    if (frameCb && video.cancelVideoFrameCallback) {
        try {
            video.cancelVideoFrameCallback(frameCb);
        }
        catch { /* already gone */ }
    }
    frameCb = 0;
    video.removeEventListener("playing", onPlayingReveal);
}
function pausePlay() {
    playing = false;
    if (video)
        video.pause();
    if (started && !stopped)
        report("/Sessions/Playing/Progress", ticksNow(), true);
    paintPlayer();
}
/* ---------- instant seek ----------
   jellyfin-web's shape, ported from its own code.
   There, a skip is one relative jump applied at once:
   playbackmanager.seekRelative adds the offset to the
   current position and seek() sets it directly on the
   element (player.currentTime(...)), clamped at 0;
   fastForward() / rewind() feed it the user's skip
   lengths — userSettings' defaults, 30000 ms forward
   and 10000 ms back. No preview, no commit delay, no
   memory between presses: every → press is +30 s, from
   wherever the position stands, and the picture keeps
   its play state through the jump. In the player —
   and only in the player — Left is the rewind:
   −10 s through this same
   seekBy (the 10000 ms back length above), in every
   player state. Everywhere else in the app Left
   does nothing at all; Back alone goes back.
   Every keydown is one press (auto-repeats
   included, keyup never read — the remote's manners,
   unchanged). Inside the player that rewind law is
   narrower: at rest the instant seekBy still rules,
   but on the focused TRACK Left/Right run the
   press-chain scrub below, with the settled tap sizes
   as its only steps (no ladder) — and on the chip/CC
   stops the arrows do nothing at all. */
const SKIP_FWD_SEC = 30;
const SKIP_BACK_SEC = 10;
function seekBy(offsetSec) {
    if (!video || !playerOpen)
        return;
    discardChain(); /* a direct jump supersedes a pending chain */
    const dur = mediaDuration();
    let t = (video.currentTime || 0) + offsetSec;
    if (t < 0)
        t = 0;
    if (dur > 0 && isFinite(dur) && t > dur)
        t = dur;
    try {
        video.currentTime = t;
    }
    catch { /* element refused */ }
    paintPlayer();
    showHud();
}
let chain = null; /* {dir, count, target, lastTime, wasPlaying} */
let chainTimer = null;
function chainStep(dir) {
    return dir < 0 ? -SKIP_BACK_SEC : SKIP_FWD_SEC;
}
function paintChain() {
    if (!fpGhost || !fpMarker || !fpReadout)
        return;
    if (!chain) {
        fpGhost.style.display = "none";
        fpMarker.style.display = "none";
        fpReadout.hidden = true;
        fpReadout.textContent = "";
        return;
    }
    const dur = mediaDuration();
    const cur = video ? video.currentTime || 0 : 0;
    const cp = dur > 0 ? cur / dur * 100 : 0, tp = dur > 0 ? chain.target / dur * 100 : 0;
    fpGhost.style.display = "block";
    fpGhost.style.left = Math.min(cp, tp) + "%";
    fpGhost.style.width = Math.abs(tp - cp) + "%";
    fpMarker.style.display = "block";
    fpMarker.style.left = tp + "%";
    const off = chain.target - cur;
    fpReadout.textContent = (off < 0 ? "−" : "+") + clockLabel(Math.abs(off)) + " → " + clockLabel(chain.target) + " / " + clockLabel(dur);
    fpReadout.hidden = false;
}
function seekChainPress(dir) {
    if (!video || !playerOpen)
        return;
    const now = Date.now();
    const dur = mediaDuration();
    function clamp(t) {
        if (t < 0)
            return 0;
        if (dur > 0 && isFinite(dur) && t > dur)
            return dur;
        return t;
    }
    if (chain && chain.dir === dir && (now - chain.lastTime) <= 900) {
        /* same direction inside the window: the chain continues */
        chain.count++;
        chain.target = clamp(chain.target + chainStep(dir));
        chain.lastTime = now;
    }
    else {
        /* a fresh chain: it starts from the pending target when
           one is sitting there (a direction change keeps the
           ground gained), else from the current position; the
           first press pauses the picture and remembers whether
           it was playing */
        const base = chain ? chain.target : (video.currentTime || 0);
        const was = chain ? chain.wasPlaying : playing;
        if (!chain && playing)
            pausePlay();
        chain = { dir, count: 1, target: clamp(base + chainStep(dir)), lastTime: now, wasPlaying: was };
    }
    if (chainTimer !== null)
        window.clearTimeout(chainTimer);
    chainTimer = window.setTimeout(() => { chainTimer = null; commitChain(); }, 900);
    paintChain();
    showHud();
}
function commitChain() {
    if (!chain)
        return;
    if (chainTimer !== null) {
        window.clearTimeout(chainTimer);
        chainTimer = null;
    }
    const was = chain.wasPlaying, target = chain.target;
    chain = null;
    if (video) {
        try {
            video.currentTime = target;
        }
        catch { /* element refused */ }
    }
    paintChain();
    if (was)
        resumePlay();
    else
        pausePlay();
    paintPlayer();
    showHud();
}
function discardChain() {
    if (chainTimer !== null) {
        window.clearTimeout(chainTimer);
        chainTimer = null;
    }
    chain = null;
    paintChain();
}
/* ---------- the chip slot: Next Episode + Skip Intro ----------
   One slot at the right end of the bar row, two chips in
   the same family. Next Episode stands there whenever the
   playing episode has a successor; Skip Intro takes the
   slot while the position is inside the intro zone — the
   opening minutes, where Next Episode has no business.
   The successor is the episode after the playing one in
   season order, crossing season boundaries, found with
   the same machinery Continue Watching walks (the TV
   libraries' episode lists in season/episode order, the
   epEntry mapping); its resume point is read fresh off
   its own DTO, the way the view's entries read theirs. */
const seriesEpsCache = {};
function seriesEpisodes(seriesId) {
    if (!seriesEpsCache[seriesId]) {
        const tvLibs = libraries.filter((l) => l.CollectionType === "tvshows");
        seriesEpsCache[seriesId] = Promise.all(tvLibs.map((lib) => api(itemsURL(lib.Id, "&IncludeItemTypes=Episode&Limit=1000"))
            .then((d) => d.Items || [])
            .catch(() => []))).then((lists) => {
            let all = [];
            lists.forEach((l) => { all = all.concat(l); });
            return all.filter((ep) => ep.SeriesId === seriesId).sort((a, b) => {
                const sa = a.ParentIndexNumber || 0, sb = b.ParentIndexNumber || 0;
                if (sa !== sb)
                    return sa - sb;
                return (a.IndexNumber || 0) - (b.IndexNumber || 0);
            });
        });
    }
    return seriesEpsCache[seriesId];
}
function refreshNextEpisode() {
    nextInfo = null;
    if (!detailItem || detailItem.kind !== "episode" || !detailItem.dto || !detailItem.dto.SeriesId)
        return;
    const forId = detailItem.id, sid = detailItem.dto.SeriesId;
    seriesEpisodes(sid).then((eps) => {
        if (!detailItem || detailItem.id !== forId)
            return;
        let idx = -1;
        eps.forEach((ep, i) => { if (ep.Id === forId)
            idx = i; });
        if (idx < 0 || idx >= eps.length - 1)
            return;
        const ndto = eps[idx + 1];
        /* the successor's own DTO, read fresh: its standing
           resume point is the truth the chip quotes */
        api("/Users/" + session.userId + "/Items/" + ndto.Id).then((fresh) => {
            if (!detailItem || detailItem.id !== forId)
                return;
            const dto = fresh && fresh.Id ? fresh : ndto;
            const pos = (dto.UserData && dto.UserData.PlaybackPositionTicks) || 0;
            seriesInfo(sid).then((info) => {
                if (!detailItem || detailItem.id !== forId)
                    return;
                const entry = epEntry(dto, pos, info);
                nextInfo = { forId, item: entry.playItem, badge: epBadge(dto), resumeTicks: pos };
                updateChip();
            }).catch(() => undefined);
        }).catch(() => {
            if (!detailItem || detailItem.id !== forId)
                return;
            const pos = (ndto.UserData && ndto.UserData.PlaybackPositionTicks) || 0;
            seriesInfo(sid).then((info) => {
                if (!detailItem || detailItem.id !== forId)
                    return;
                const entry = epEntry(ndto, pos, info);
                nextInfo = { forId, item: entry.playItem, badge: epBadge(ndto), resumeTicks: pos };
                updateChip();
            }).catch(() => undefined);
        });
    }).catch(() => undefined);
}
/* the intro, from the episode's own chapters: the end is
   the FIRST chapter boundary landing between 30 s and
   240 s in. No boundary in the window — or no chapters at
   all — means the data names no intro, and there is none */
function introEndSec() {
    if (!detailItem || detailItem.kind !== "episode" || !detailItem.dto)
        return 0;
    const chs = detailItem.dto.Chapters || [];
    for (let i = 0; i < chs.length; i++) {
        const s = (chs[i].StartPositionTicks || 0) / 10000000;
        if (s >= 30 && s <= 240)
            return s;
    }
    return 0;
}
function chipSlot() {
    if (!playerOpen || !detailItem)
        return null;
    if (detailItem.kind === "episode") {
        const end = introEndSec();
        const pos = video ? video.currentTime || 0 : 0;
        if (end > 0 && pos >= 3 && pos < end)
            return { kind: "intro", end };
    }
    if (nextInfo && nextInfo.forId === detailItem.id)
        return { kind: "next", info: nextInfo };
    return null;
}
/* near-end: the final 60 seconds. A plain last-minute
   rule, not a proportion of the runtime — on real
   episodes a fraction of the runtime would hold the HUD
   up for many minutes; a minute is the alert's whole job.
   (Dormant: nothing raises the bar at the end any
   more — the countdown card owns the end.) */
function nearEnd() {
    if (!nextInfo || !detailItem || nextInfo.forId !== detailItem.id || !video)
        return false;
    const dur = mediaDuration();
    if (dur <= 0)
        return false;
    return dur - (video.currentTime || 0) <= 60;
}
function chipSurfaced() {
    const slot = chipSlot();
    if (!slot)
        return false;
    return slot.kind === "intro" || nearEnd();
}
void chipSurfaced; /* dormant — see nearEnd above */
/* the bar's icons are the genuine Material Design
   paths — the same set Jellyfin-web ships (Apache
   2.0) — never invented shapes: the same real-artwork
   standard as the audio badges. Font glyphs render
   inconsistently across devices; drawn paths render
   the same everywhere. */
const NEXT_ICON_SVG = '<svg class="fp-next-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 18l8.5-6L6 6v12zM16 6v12h2V6h-2z"/></svg>';
const PLAY_ICON_SVG = '<svg class="fp-state-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5v14l11-7z"/></svg>';
const PAUSE_ICON_SVG = '<svg class="fp-state-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 19h4V5H6v14zm8-14v14h4V5h-4z"/></svg>';
function updateChip() {
    if (!fpChip)
        return;
    const slot = chipSlot();
    if (slot && slot.kind === "intro") {
        fpChip.textContent = "Skip Intro";
        fpChip.classList.remove("icon");
        fpChip.hidden = false;
    }
    /* the pill is the drawn skip_next icon —
       no episode code, no words, no font glyphs; the
       bar row is flex (track flex:1, chip flex:none
       content-width), so the freed width goes to
       the bar */
    else if (slot) {
        fpChip.innerHTML = NEXT_ICON_SVG;
        fpChip.classList.add("icon");
        fpChip.hidden = false;
    }
    else {
        fpChip.textContent = "";
        fpChip.classList.remove("icon");
        fpChip.hidden = true;
    }
    /* a focused stop that stops standing hands focus to
       the stop that still stands — the CC pill, else the
       track (the bar stays open on it) */
    if (focusLevel === 2 && !slot)
        setPlayerFocus(ccStreams.length ? 3 : 1);
    if (focusLevel === 3 && !ccStreams.length)
        setPlayerFocus(chipSlot() ? 2 : 1);
    /* only the intro chip holds the HUD up on its own —
       the intro zone is an alert, and an alert nobody
       sees is not one. The Next Episode pill NEVER does
       the pill is a during-
       episode control the viewer summons with the bar;
       the end of an episode belongs to the countdown
       card alone, and nothing automatic bridges them —
       no near-end bar raise */
    if (slot && slot.kind === "intro") {
        if (fpHud)
            fpHud.classList.remove("dim");
        if (hudTimer !== null) {
            window.clearTimeout(hudTimer);
            hudTimer = null;
        }
    }
}
function activateChip() {
    const slot = chipSlot();
    if (!slot)
        return;
    if (slot.kind === "intro")
        skipIntro();
    else
        playNextEpisode();
}
function skipIntro() {
    const slot = chipSlot();
    if (!slot || slot.kind !== "intro" || !video)
        return;
    try {
        video.currentTime = slot.end;
    }
    catch { /* element refused */ }
    setPlayerFocus(0);
    paintPlayer();
    showHud();
}
function playNextEpisode() {
    if (!nextInfo || !detailItem || nextInfo.forId !== detailItem.id)
        return;
    const info = nextInfo;
    /* out through the normal exit path — the current
       episode's Stopped report lands and writes its resume
       point — then the detail screen lands on the next
       episode and it starts the way Continue Watching
       starts one: at its resume point, or from the
       beginning. Focus returns to rest with the new play */
    exitPlayer();
    openDetail(info.item, lastList);
    startPlay(info.resumeTicks || 0);
}
/* ---------- the autoplay countdown ----------
   When an episode ends and a next episode stands, a
   countdown runs — its face is the pop-up card, not
   the pill — and at zero the next episode starts on
   its own, down the same road a press takes. Enter
   skips the wait; Back or Left cancels and the episode
   just ends; any other key cancels too, then does its
   normal job — no surprise starts, ever. A finale has
   no next episode, so nothing starts and it just ends */
const AUTOPLAY_SECONDS = 10;
let autoplayTimer = null, autoplayLeft = 0;
let nextHealTimer = null; /* the ended-side rebuild watch */
/* the server's measured credits point for the
 * playing item (seconds; 0 = no data — the countdown
 * then belongs to the file end, as before). */
let creditsAt = 0, creditsFired = false;
/* the countdown's face is the pop-up card:
   bottom-right — "Next Episode – " and
   the episode's TITLE only (no SxxExx code on the card),
   the episode's own chapter capture under it at 16:9
   (the same capture the episodes pane rides — nothing
   new rendered), and "Playing in" with the count big.
   The pill in the bar stays plain for a manual press */
/* the card's title is the episode's OWN title: catalogue
   names can carry a show prefix that isn't the series
   name ("Some Show 2099 - S01E02 - Episode Title",
   SeriesName "Some Show"), which epTitle's strips
   miss — the card cuts everything through the badge
   segment instead */
function epCardTitle(dto) {
    const name = (dto && dto.Name) || "";
    const m = name.match(/ - S\d+E\d+ - (.+)$/);
    if (m)
        return m[1];
    const b = epBadge(dto);
    if (b && name.indexOf(b + " - ") === 0)
        return name.slice(b.length + 3);
    return epTitle(dto);
}
function paintAutoplayCard() {
    if (!fpNextCard || !nextInfo || !nextInfo.item)
        return;
    const item = nextInfo.item;
    fpNextTitle.textContent = "Next Episode – " + (item.dto ? epCardTitle(item.dto) : item.t);
    const img = item.still || item.fanart || "";
    if (img) {
        fpNextImg.src = img;
        fpNextImg.hidden = false;
    }
    else
        fpNextImg.hidden = true;
    fpNextCount.textContent = String(autoplayLeft);
    fpNextCard.hidden = false;
}
function hideAutoplayCard() { if (fpNextCard)
    fpNextCard.hidden = true; }
function startAutoplayCountdown() {
    cancelAutoplay();
    if (nextHealTimer !== null) {
        window.clearInterval(nextHealTimer);
        nextHealTimer = null;
    }
    if (!nextInfo || !detailItem || nextInfo.forId !== detailItem.id) {
        /* the next-episode data is fetched once at play
           start and every failure in that chain is silent
           — one slow fetch, or a mid-playback fallback
           re-running the fetch into a busy moment, left
           nextInfo empty and the countdown died with the
           episode (the Stopped report landed, no card ever
           stood). Rebuild the data now, at the end, and
           start the countdown when it lands. */
        if (detailItem && detailItem.kind === "episode" && playerOpen) {
            const wantId = detailItem.id;
            let tries = 0;
            refreshNextEpisode();
            nextHealTimer = window.setInterval(() => {
                if (!playerOpen || !detailItem || detailItem.id !== wantId) {
                    if (nextHealTimer !== null)
                        window.clearInterval(nextHealTimer);
                    nextHealTimer = null;
                    return;
                }
                if (nextInfo && nextInfo.forId === wantId) {
                    if (nextHealTimer !== null)
                        window.clearInterval(nextHealTimer);
                    nextHealTimer = null;
                    startAutoplayCountdown();
                    return;
                }
                tries++;
                if (tries === 3)
                    refreshNextEpisode();
                if (tries >= 8) {
                    if (nextHealTimer !== null)
                        window.clearInterval(nextHealTimer);
                    nextHealTimer = null;
                }
            }, 700);
        }
        return;
    }
    autoplayLeft = AUTOPLAY_SECONDS;
    autoplayTimer = window.setInterval(() => {
        autoplayLeft--;
        if (autoplayLeft <= 0) {
            cancelAutoplay();
            playNextEpisode();
            return;
        }
        if (fpNextCount)
            fpNextCount.textContent = String(autoplayLeft);
    }, 1000);
    paintAutoplayCard();
    updateChip();
    /* the card stands alone over the picture: the end
       is the card's, so the bar
       is not brought up for it at all — it fades straight
       out as the card appears and stays down while the
       card counts */
    if (fpHud) {
        if (hudTimer !== null) {
            window.clearTimeout(hudTimer);
            hudTimer = null;
        }
        fpHud.classList.add("dim");
    }
}
function cancelAutoplay() {
    if (autoplayTimer !== null) {
        window.clearInterval(autoplayTimer);
        autoplayTimer = null;
    }
    if (nextHealTimer !== null) {
        window.clearInterval(nextHealTimer);
        nextHealTimer = null;
    }
    autoplayLeft = 0;
    hideAutoplayCard();
}
function resumePlay() {
    playing = true;
    if (video) {
        const p = video.play();
        if (p && p.catch)
            p.catch(() => undefined);
    }
    paintPlayer();
}
/* the player's first HUD line is a status, not a warning:
   which path the picture is taking, named plainly — the
   transcode state carries the item's own source codec, in
   the same label the detail page's spec line renders */
function paintNote(transcoding) {
    const el = document.getElementById("fpNote");
    if (!el)
        return;
    if (transcoding) {
        const c = detailItem && detailItem.dto ? videoCodecOf(detailItem.dto) : "";
        el.textContent = "Transcoding" + (c ? " · " + c : "");
    }
    else {
        el.textContent = "Direct play";
    }
    el.hidden = false;
}
/* ---------- HLS attach ----------
   jellyfin-web's answer to the same problem, ported: on
   Chromium the playlist does NOT go to the WebView's
   native HLS pipeline, whose buffering the page can
   neither see nor steer — hls.js (bundled, hls.min.js)
   stands in front of the element with explicit buffer
   targets: hold up to 30 s ahead, never throw away what
   is behind the playhead. Where hls.js cannot run (no
   MSE), the element takes the playlist natively, exactly
   as before; where the browser cannot take HLS at all,
   the progressive pipe is the last resort, unchanged. */
function destroyHls() {
    if (hlsPlayer) {
        try {
            hlsPlayer.destroy();
        }
        catch { /* already gone */ }
        hlsPlayer = null;
    }
}
/* the hls.js subtitle guard: the playlist's own
   renditions must never become a second renderer.
   Left to itself hls.js auto-selects the rendition the
   playlist flags DEFAULT=YES — a file can flag a
   foreign-language track that way, so bare captions
   in that language showed with subtitles never on —
   and stands the selected track
   "showing" (its subtitleDisplay default), which the
   WebView renders in its own style under the overlay.
   Two switches close both doors, on the library's own
   mechanics: subtitleDisplay=false makes any selected
   track stand "hidden" instead, and writing
   subtitleTrack=-1 deselects AND clears the
   controller's default-pick, so no rendition is chosen
   or even loaded. The write must land even when the
   getter already reads -1: the getter shows the pick,
   not the default-pick flag — only the write clears
   it. It also only bites once loadSource has run (the
   manifest load resets the default-pick), so the guard
   runs after attachMedia and re-asserts across the
   lifecycle — manifest parsed, track updates and
   switches, level switches. The deselect announces
   itself with a track-switch event, so a busy flag
   keeps the re-assert from chasing its own
   announcement. The caption overlay, fed by the
   /Subtitles/ endpoint, stays the only renderer. */
function guardHlsSubs(h) {
    if (h.__subGuard)
        return;
    h.__subGuard = true;
    try {
        h.subtitleDisplay = false;
        h.subtitleTrack = -1;
    }
    catch { /* library refused */ }
    h.__subGuard = false;
}
function attachNative(target, at) {
    video.src = target;
    video.load();
    if (at > 0) {
        const restore = () => {
            video.removeEventListener("loadedmetadata", restore);
            try {
                video.currentTime = at;
            }
            catch { /* element refused */ }
        };
        video.addEventListener("loadedmetadata", restore);
    }
    if (wantedPlay) {
        const p = video.play();
        if (p && p.catch)
            p.catch(() => undefined);
    }
}
function attachHls(url, at) {
    destroyHls();
    const h = new Hls({
        /* the buffer is the cushion against a TV's Wi-Fi,
           whose radio delivers in clumps even at close
           range (measured 26 ms average pings, spikes to
           130 ms). 90 s of runway means a clump of any
           realistic length never reaches the picture. */
        maxBufferLength: 90,
        maxMaxBufferLength: 120,
        backBufferLength: Infinity,
        lowLatencyMode: false,
        manifestLoadingTimeOut: 20000,
        startPosition: at > 0 ? at : -1,
    });
    hlsPlayer = h;
    h.on(Hls.Events.MANIFEST_PARSED, () => {
        /* the playlist's own subtitle renditions are not a
           second renderer: the caption overlay is the only
           one, so every text track hls.js made stands
           hidden — the same rule applySubs keeps. The
           guard re-asserts first: this event precedes the
           level load where hls.js would make its pick */
        guardHlsSubs(h);
        applySubs();
    });
    /* the pick can also be (re)made when the track list
       updates, when a switch lands, or when the level
       changes under a playing stream — the guard
       re-asserts on each, without touching track modes
       itself (applySubs owns those; feeding mode changes
       back into hls.js' own event cascade could churn
       its text-track sync) */
    h.on(Hls.Events.SUBTITLE_TRACKS_UPDATED, () => { guardHlsSubs(h); });
    h.on(Hls.Events.SUBTITLE_TRACK_SWITCH, () => { guardHlsSubs(h); });
    h.on(Hls.Events.LEVEL_SWITCHED, () => { guardHlsSubs(h); });
    h.on(Hls.Events.ERROR, (_evt, data) => {
        if (!data || !data.fatal || hlsPlayer !== h)
            return;
        /* hls.js gave up on the playlist — hand it to the
           native pipeline, the plain path, rather than
           leaving the viewer on a dead element */
        destroyHls();
        attachNative(url, at);
    });
    h.loadSource(url);
    h.attachMedia(video);
    /* after attachMedia, not before: loadSource's
       manifest load resets the controller's default-pick,
       so a deselect queued earlier would be dropped —
       asserted here, both switches land before the
       manifest can arrive and any pick can be made */
    guardHlsSubs(h);
    if (wantedPlay) {
        const p = video.play();
        if (p && p.catch)
            p.catch(() => undefined);
    }
}
function fallBack() {
    if (!video || fellBack || transcodeSrc === directSrc)
        return;
    fellBack = true;
    discardChain();
    cancelAutoplay();
    stopStallWatch();
    paintNote(true);
    let at = 0;
    try {
        at = video.currentTime || 0;
    }
    catch { /* element refused */ }
    if (video.canPlayType && video.canPlayType("application/vnd.apple.mpegurl")) {
        const hlsUrl = mediaURL("/Videos/" + detailItem.id + "/master.m3u8");
        if (typeof Hls !== "undefined" && Hls.isSupported && Hls.isSupported()) {
            attachHls(hlsUrl, at);
        }
        else {
            attachNative(hlsUrl, at);
        }
    }
    else {
        attachNative(transcodeSrc, at);
    }
    /* the source swap may drop a pending frame callback —
       re-arm so the fallback's first frame still reveals */
    disarmFrameReveal();
    armFrameReveal();
}
function stopStallWatch() {
    if (watchdogTimer !== null) {
        window.clearTimeout(watchdogTimer);
        watchdogTimer = null;
    }
    if (stallTimer !== null) {
        window.clearInterval(stallTimer);
        stallTimer = null;
    }
}
function armStallWatch() {
    stopStallWatch();
    lastTimeSeen = -1;
    stuckCount = 0;
    /* patience, tuned for a TV's clumpy Wi-Fi —
       the old ~6 s fuses fired inside ordinary radio gaps
       and the renegotiation WAS the long freeze. Startup
       gets 15 s; a mid-show stall must hold through eight
       stuck checks (~16–18 s) before fallBack. (The watch
       only ever guards the first-attempt path: after
       fallBack, hls.js's own recovery governs — its buffer
       is deepened in attachHls.) */
    watchdogTimer = window.setTimeout(() => {
        if (video && video.readyState === 0)
            fallBack();
    }, 15000);
    stallTimer = window.setInterval(() => {
        if (!video || video.paused || video.ended || fellBack)
            return;
        if (video.readyState < 2)
            return;
        if (lastTimeSeen >= 0 && Math.abs(video.currentTime - lastTimeSeen) < 0.05) {
            if (++stuckCount >= 8)
                fallBack();
        }
        else
            stuckCount = 0;
        lastTimeSeen = video.currentTime;
    }, 2000);
}
function buildTracks(dto) {
    video.querySelectorAll("track").forEach((t) => { t.remove(); });
    const ms = (dto.MediaSources || [])[0];
    ((ms && ms.MediaStreams) || []).forEach((s) => {
        if (s.Type !== "Subtitle" || BITMAP_SUBS[(s.Codec || "").toLowerCase()])
            return;
        const tr = document.createElement("track");
        tr.kind = "subtitles";
        tr.label = s.DisplayTitle || langName(s.Language) || ("Track " + s.Index);
        tr.srclang = s.Language || "";
        tr.src = mediaURL("/Videos/" + detailItem.id + "/Subtitles/" + s.Index);
        tr.setAttribute("data-sub-index", String(s.Index));
        video.appendChild(tr); /* modes are applySubs' job, once the
           track exists in the player's own list */
    });
}
const capCache = {}; /* "itemId/index" -> parsed cue array */
let capKey = ""; /* the key capCues belongs to */
let capCues = [];
let capShown = ""; /* the text on the overlay right now */
let capFetchSeq = 0;
function vttSeconds(s) {
    let sec = 0;
    const parts = String(s || "").split(":");
    for (let i = 0; i < parts.length; i++)
        sec = sec * 60 + (parseFloat(parts[i]) || 0);
    return sec;
}
function parseVTT(text) {
    const cues = [];
    const blocks = String(text || "").replace(/\r\n?/g, "\n").split(/\n\s*\n/);
    blocks.forEach((block) => {
        const lines = block.split("\n");
        if (!lines.length || /^NOTE\b/.test(lines[0]) || /^STYLE\b/.test(lines[0]) || /^REGION\b/.test(lines[0]))
            return;
        let ti = -1;
        for (let i = 0; i < lines.length; i++) {
            if (lines[i].indexOf("-->") >= 0) {
                ti = i;
                break;
            }
        }
        if (ti < 0)
            return;
        const sides = lines[ti].split("-->");
        const start = vttSeconds(sides[0].trim());
        const end = vttSeconds((sides[1] || "").trim().split(/\s+/)[0]);
        const txt = lines.slice(ti + 1).join("\n")
            .replace(/<[^>]*>/g, "")
            .replace(/&lt;/g, "<").replace(/&gt;/g, ">")
            .replace(/&quot;/g, '"').replace(/&#39;|&apos;/g, "'")
            .replace(/&nbsp;/g, " ").replace(/&amp;/g, "&")
            .trim();
        if (txt && end > start)
            cues.push({ start, end, text: txt });
    });
    return cues;
}
function cueTextAt(t) {
    for (let i = 0; i < capCues.length; i++) {
        if (t < capCues[i].start)
            break;
        if (t < capCues[i].end)
            return capCues[i].text;
    }
    return "";
}
function ensureCaptions() {
    if (!detailItem || subChoice === "off") {
        paintCaption();
        return;
    }
    const key = detailItem.id + "/" + subChoice;
    if (capKey === key) {
        paintCaption();
        return;
    }
    capKey = key;
    capCues = capCache[key] || [];
    paintCaption();
    if (capCache[key])
        return;
    const seq = ++capFetchSeq;
    const url = mediaURL("/Videos/" + detailItem.id + "/Subtitles/" + subChoice);
    const settle = (txt) => {
        if (txt !== null)
            capCache[key] = parseVTT(txt);
        if (seq === capFetchSeq && capKey === key) {
            capCues = capCache[key] || [];
            paintCaption();
        }
    };
    try {
        fetch(url).then((r) => (r && r.ok ? r.text() : "")).then((txt) => { settle(txt); }).catch(() => { settle(null); });
    }
    catch {
        settle(null);
    }
}
function paintCaption() {
    if (!fpCaption || !fpCaptionText)
        return;
    let txt = "";
    if (playerOpen && detailItem && subChoice !== "off" &&
        capKey === detailItem.id + "/" + subChoice) {
        txt = cueTextAt(video ? video.currentTime || 0 : 0);
    }
    if (!txt) {
        if (capShown !== "") {
            capShown = "";
            fpCaptionText.textContent = "";
        }
        if (!fpCaption.hidden)
            fpCaption.hidden = true;
        return;
    }
    if (txt !== capShown) {
        capShown = txt;
        fpCaptionText.textContent = txt;
    }
    if (fpCaption.hidden)
        fpCaption.hidden = false;
}
function applySubs() {
    /* the overlay is the only renderer: the tracks
       stay in the element for the player's own list, but no
       track is ever set to showing — on the paths where a
       browser WOULD render one (direct play, progressive)
       that would double the overlay's line. They stand
       DISABLED, never hidden: a hidden
       track still downloads its WebVTT, and on GoFin that
       download is a whole-file ffmpeg extraction serialised
       behind one server mutex — hiding every track queued
       an extraction per track ahead of the chosen one, so
       a pick on a big file waited behind all of them and
       the caption never landed inside a viewing. A
       disabled track neither renders nor downloads; the
       chosen track's cues come from ensureCaptions' own
       fetch, the one extraction a pick actually needs */
    if (video) {
        for (let i = 0; i < video.textTracks.length; i++) {
            video.textTracks[i].mode = "disabled";
        }
    }
    ensureCaptions();
}
let ccStreams = []; /* [{index, label}] of the playing item */
let ccOpts = []; /* the panel's row elements */
let ccOpen = false, ccFocus = 0;
function subStreamLabel(s) {
    const named = (s.Title || "") + " " + (s.DisplayTitle || "");
    let base = langName(s.Language) || s.Title || s.DisplayTitle || ("Track " + s.Index);
    if (/SDH|hearing/i.test(named) && !/SDH/i.test(base))
        base += " SDH";
    return base;
}
function textSubStreams(dto) {
    const out = [];
    const ms = (dto && dto.MediaSources || [])[0];
    ((ms && ms.MediaStreams) || []).forEach((s) => {
        if (s.Type !== "Subtitle")
            return;
        if (BITMAP_SUBS[(s.Codec || "").toLowerCase()])
            return;
        out.push({ index: s.Index, label: subStreamLabel(s) });
    });
    return out;
}
function buildCCPanel() {
    if (!fpCCPanel)
        return;
    fpCCPanel.innerHTML = "";
    ccOpts = [];
    const rows = [{ sub: "off", label: "Off" }].concat(ccStreams.map((st) => ({ sub: String(st.index), label: st.label })));
    rows.forEach((r, i) => {
        const b = document.createElement("button");
        b.type = "button";
        b.className = "fp-cc-opt";
        b.dataset.sub = r.sub;
        const chk = document.createElement("span");
        chk.className = "cc-check";
        b.appendChild(chk);
        const lab = document.createElement("span");
        lab.textContent = r.label;
        b.appendChild(lab);
        b.addEventListener("click", (e) => {
            e.stopPropagation();
            pickCC(i);
        });
        /* WEB: hovering a row focuses it, as the panel's
           own Up/Down walk does */
        b.addEventListener("mouseenter", () => {
            ccFocus = i;
            paintCCPanel();
        });
        fpCCPanel.appendChild(b);
        ccOpts.push(b);
    });
    paintCCPanel();
}
function paintCCPanel() {
    ccOpts.forEach((o, i) => {
        const cur = o.dataset.sub === subChoice;
        o.classList.toggle("cur", cur);
        o.classList.toggle("focused", ccOpen && i === ccFocus);
        const chk = o.querySelector(".cc-check");
        if (chk)
            chk.textContent = cur ? "✓" : "";
    });
}
function paintCC() {
    if (!fpCC)
        return;
    fpCC.hidden = !ccStreams.length;
    fpCC.classList.toggle("on", !!ccStreams.length && subChoice !== "off");
    fpCC.classList.toggle("focused", focusLevel === 3);
}
function openCCPanel() {
    if (!ccStreams.length)
        return;
    ccOpen = true;
    ccFocus = 0;
    ccOpts.forEach((o, i) => { if (o.dataset.sub === subChoice)
        ccFocus = i; });
    buildCCPanel();
    if (fpCCPanel)
        fpCCPanel.hidden = false;
    paintCCPanel();
    showHud();
}
function closeCCPanel() {
    ccOpen = false;
    if (fpCCPanel)
        fpCCPanel.hidden = true;
}
function pickCC(i) {
    const o = ccOpts[i];
    if (!o)
        return;
    subChoice = o.dataset.sub;
    /* the detail menu paints the same choice when the
       viewer lands back on it — its focus follows too */
    subOpts.forEach((d, di) => { if (d.dataset.sub === subChoice)
        subFocus = di; });
    paintSubs();
    applySubs();
    closeCCPanel();
    paintCC();
}
function startPlay(fromTicks) {
    if (!detailItem)
        return;
    const dto = detailItem.dto;
    playerOpen = true;
    /* the player's title is the short in-series form —
       badge + " – " + the episode's own title, "S01E01 –
       Pilot". (A longer series form was tried and
       withdrawn; its only fault was the doubled prefix.)
       Movies keep just their title. */
    document.getElementById("fpTitle").textContent =
        detailItem.kind === "episode" ? epBadge(dto) + " – " + epCardTitle(dto) : detailItem.t;
    document.getElementById("fpNote").hidden = true;
    playing = true;
    wantedPlay = true;
    fellBack = false;
    started = false;
    stopped = false;
    revealed = false;
    discardChain();
    cancelAutoplay();
    setPlayerFocus(0);
    closeCCPanel();
    ccStreams = textSubStreams(dto);
    buildCCPanel();
    paintCC();
    nextInfo = null;
    creditsAt = (dto && dto.CreditsStartTicks ? dto.CreditsStartTicks : 0) / 10000000;
    creditsFired = false;
    refreshNextEpisode();
    updateChip();
    armFrameReveal();
    paintPlayer();
    try {
        const fs = document.documentElement.requestFullscreen && document.documentElement.requestFullscreen();
        if (fs && fs.catch)
            fs.catch(() => undefined);
        fsWanted = true;
    }
    catch { /* fullscreen refused */ }
    buildTracks(dto);
    directSrc = mediaURL("/Videos/" + detailItem.id + "/stream?static=true");
    transcodeSrc = mediaURL("/Videos/" + detailItem.id + "/stream?static=false");
    /* negotiate the session, then run the
       web player's own decision on top of its answer */
    api("/Items/" + detailItem.id + "/PlaybackInfo", {
        method: "POST",
        body: {
            UserId: session.userId,
            EnableDirectPlay: true, EnableDirectStream: true, EnableTranscoding: true,
            DeviceProfile: {
                Name: "GoFin Web App",
                MaxStreamingBitrate: 200000000,
                DirectPlayProfiles: [
                    { Container: "mp4,m4v,mov", Type: "Video", VideoCodec: "h264,av1", AudioCodec: "aac,mp3,ac3,eac3,flac,opus" },
                ],
                TranscodingProfiles: [
                    { Container: "mp4", Type: "Video", VideoCodec: "h264", AudioCodec: "aac", Protocol: "http", Context: "Streaming" },
                    { Container: "ts", Type: "Video", VideoCodec: "h264", AudioCodec: "aac", Protocol: "hls", Context: "Streaming" },
                ],
            },
        },
    }).then((info) => {
        const ms0 = info && (info.MediaSources || [])[0];
        playSessionId = (info && info.PlaySessionId) || ("tvapp-" + Date.now().toString(36));
        mediaSourceId = ms0 ? (ms0.Id || "") : (((dto.MediaSources || [])[0] || {}).Id || "");
        if (!playerOpen)
            return;
        if ((ms0 && ms0.SupportsDirectPlay === false) || probeSaysNo(dto))
            fallBack();
        if (!fellBack) {
            video.src = directSrc;
            paintNote(false);
        }
        armStallWatch();
        const p = video.play();
        if (p && p.catch)
            p.catch(() => undefined);
        if (fromTicks > 0) {
            const seek = () => {
                video.removeEventListener("loadedmetadata", seek);
                try {
                    video.currentTime = fromTicks / 10000000;
                }
                catch { /* element refused */ }
            };
            if (video.readyState >= 1)
                seek();
            else
                video.addEventListener("loadedmetadata", seek);
        }
        started = true;
        report("/Sessions/Playing", fromTicks || 0, false);
        startProgressTimer();
        applySubs();
    }).catch(() => {
        /* no negotiation, no session id from the server — play
           anyway on the web player's own probe, with a local id */
        if (!playerOpen)
            return;
        playSessionId = "tvapp-" + Date.now().toString(36);
        mediaSourceId = ((dto.MediaSources || [])[0] || {}).Id || "";
        if (probeSaysNo(dto))
            fallBack();
        if (!fellBack) {
            video.src = directSrc;
            paintNote(false);
        }
        armStallWatch();
        const p = video.play();
        if (p && p.catch)
            p.catch(() => undefined);
        started = true;
        report("/Sessions/Playing", fromTicks || 0, false);
        startProgressTimer();
        applySubs();
    });
}
function exitPlayer() {
    /* leaving fullscreen pauses; the
       Stopped report writes the resume point before teardown */
    if (!playerOpen)
        return;
    discardChain();
    cancelAutoplay();
    if (started && !stopped) {
        stopped = true;
        report("/Sessions/Playing/Stopped", ticksNow(), false);
    }
    playing = false;
    wantedPlay = false;
    stopStallWatch();
    if (progressTimer !== null) {
        window.clearInterval(progressTimer);
        progressTimer = null;
    }
    if (hudTimer !== null) {
        window.clearTimeout(hudTimer);
        hudTimer = null;
    }
    if (fpHud)
        fpHud.classList.remove("dim");
    if (video) {
        destroyHls();
        disarmFrameReveal();
        video.pause();
        video.removeAttribute("src");
        video.load();
    }
    playerOpen = false;
    revealed = false;
    paintCaption();
    closeCCPanel();
    setPlayerFocus(0);
    nextInfo = null;
    /* the picture is already torn down above — what
       fades is the empty black container, a 140 ms visual tail.
       State flipped synchronously; revealPlayer cancels the
       pending removal if a new play opens inside the fade. */
    fsPlayer.classList.add("closing");
    if (playerCloseTimer)
        window.clearTimeout(playerCloseTimer);
    playerCloseTimer = window.setTimeout(() => {
        playerCloseTimer = 0;
        fsPlayer.classList.remove("on");
        fsPlayer.classList.remove("closing");
    }, 140);
    if (fsWanted && document.fullscreenElement) {
        try {
            document.exitFullscreen();
        }
        catch { /* not in fullscreen */ }
    }
    fsWanted = false;
    /* the item page's Resume control now points at the spot
       playback reached — the server holds it in user data.
       The item is captured: a next-episode jump replaces
       detailItem before this lands, and the old episode's
       DTO must never be written onto the new one */
    const playedItem = detailItem;
    if (playedItem) {
        api("/Users/" + session.userId + "/Items/" + playedItem.id).then((dto) => {
            if (dto)
                playedItem.dto = dto;
        }).catch(() => undefined);
    }
}
video.addEventListener("timeupdate", paintPlayer);
video.addEventListener("loadedmetadata", paintPlayer);
video.addEventListener("play", () => { playing = true; paintPlayer(); showHud(); });
video.addEventListener("pause", () => { if (playerOpen) {
    playing = false;
    paintPlayer();
    showHud();
} });
video.addEventListener("error", () => { if (playerOpen)
    fallBack(); });
video.addEventListener("canplay", () => { if (watchdogTimer !== null) {
    window.clearTimeout(watchdogTimer);
    watchdogTimer = null;
} });
video.addEventListener("ended", () => {
    if (started && !stopped) {
        stopped = true;
        report("/Sessions/Playing/Stopped", ticksNow(), false);
    }
    playing = false;
    paintPlayer();
    startAutoplayCountdown();
});
/* the Plex way: when the server measured a
 * credits point for this item, the countdown fires
 * THERE, not at the file's last frame. The ended
 * listener above stays the fallback for items with no
 * data. The check rides timeupdate, so a nextInfo that
 * lands late (or a seek into the credits zone) still
 * fires on the next tick; the duration guard keeps a
 * bogus point past the end from firing at all. */
video.addEventListener("timeupdate", () => {
    if (creditsFired || !creditsAt || !nextInfo || autoplayTimer !== null)
        return;
    if (!playerOpen)
        return;
    const d = video.duration || 0;
    if (video.currentTime >= creditsAt && d > 0 && video.currentTime < d - 2) {
        creditsFired = true;
        startAutoplayCountdown();
    }
});
fsPlayer.addEventListener("click", (e) => {
    const tgt = e.target;
    if (tgt.closest && tgt.closest(".fp-chip"))
        return; /* the chip has its own handler */
    if (tgt.closest && tgt.closest(".fp-cc"))
        return; /* the CC pill has its own handler */
    if (tgt.closest && tgt.closest(".fp-cc-panel"))
        return; /* panel rows have their own handlers */
    /* WEB: a click on the autoplay countdown card is the
       Enter it answers to — play the next episode now */
    if (autoplayTimer !== null && tgt.closest && tgt.closest(".fp-next-card")) {
        cancelAutoplay();
        playNextEpisode();
        return;
    }
    /* WEB: any other click first cancels a standing
       countdown, then does its job — the keys' own rule */
    if (autoplayTimer !== null) {
        cancelAutoplay();
        updateChip();
    }
    /* WEB: a click outside the open CC panel peels it
       shut, Back's first step */
    if (ccOpen) {
        closeCCPanel();
        return;
    }
    const track = tgt.closest ? tgt.closest(".fp-track") : null;
    if (track) {
        discardChain(); /* a direct jump supersedes a pending chain */
        const rect = track.getBoundingClientRect();
        const dur = mediaDuration();
        if (dur > 0 && video) {
            try {
                video.currentTime = Math.min(dur - 0.25, Math.max(0, (e.clientX - rect.left) / rect.width * dur));
            }
            catch { /* element refused */ }
            paintPlayer();
        }
        return;
    }
    /* WEB: a click on the video area toggles the control
       bar the remote's way — at rest it opens the bar ON
       THE TRACK (Down's job); with the bar open it closes
       back to rest (Up-from-the-track's job, a standing
       scrub committed first). Play/pause stays on Enter,
       Space and the media keys, as on the remote. (The
       TV face's click-elsewhere play/pause is the one
       behaviour this face deliberately replaces.)
       "Open" is the bar's own state — the HUD standing
       undimmed, or focus up in it — never focusLevel
       alone: the mousemove preceding every real click
       raises the bar (showHud) while focus stays at
       rest, so a toggle keyed on focus reads a
       mouse-raised bar as "at rest" and only ever
       opens; and a close that merely re-runs showHud
       un-dims instead of putting the bar down. Closing
       here does what the fade timer does when it lands:
       the scrub commits, focus falls to rest, the fade
       timer is cleared and the HUD dims at once. */
    const barUp = fpHud ? !fpHud.classList.contains("dim") : false;
    if (barUp || focusLevel !== 0) {
        commitChain();
        setPlayerFocus(0);
        if (hudTimer !== null) {
            window.clearTimeout(hudTimer);
            hudTimer = null;
        }
        if (fpHud)
            fpHud.classList.add("dim");
    }
    else {
        showHud();
        setPlayerFocus(1);
    }
});
/* WEB: moving the mouse raises the bar, as any keypress
   does; hovering a stop focuses it, as Down's walk does —
   the clicks stand as the Enter on each stop */
fsPlayer.addEventListener("mousemove", () => { if (playerOpen)
    showHud(); });
fpTrack.addEventListener("mouseenter", () => { if (playerOpen) {
    showHud();
    setPlayerFocus(1);
} });
fpChip.addEventListener("mouseenter", () => { if (playerOpen) {
    showHud();
    setPlayerFocus(2);
} });
if (fpCC)
    fpCC.addEventListener("mouseenter", () => { if (playerOpen) {
        showHud();
        setPlayerFocus(3);
    } });
fpChip.addEventListener("click", (e) => {
    e.stopPropagation();
    activateChip();
});
if (fpCC)
    fpCC.addEventListener("click", (e) => {
        e.stopPropagation();
        if (!ccStreams.length)
            return;
        setPlayerFocus(3);
        if (ccOpen)
            closeCCPanel();
        else
            openCCPanel();
    });
document.getElementById("scr-desktop").addEventListener("click", () => { show("home"); });
/* ---------- settings ----------
   The rows are rebuilt from the server's own
   configuration (GET /System/Configuration) instead of
   stand-in values. Theme and Accent apply to the stage
   as you cycle them and ride the Save; TV scale is this
   browser only, never sent to the server. The TMDB key
   and the password are shown as bullets or "none" —
   never their values. */
let setStops = [];
let setFocus = 0;
let setUnit = 48;
let serverConfig = null;
const ACCENTS = { Blue: "#00C8FF", Purple: "#7C5CFF", Orange: "#E8862E", Green: "#43A047", Red: "#D64545" };
function accentName(hex) {
    for (const k in ACCENTS)
        if (ACCENTS[k].toLowerCase() === String(hex || "").toLowerCase())
            return k;
    return "";
}
function measureSettings() {
    const win = document.querySelector("#scr-settings .set-window");
    if (!win)
        return;
    setUnit = win.clientHeight / 10;
    document.querySelectorAll("#setTrack .set-row").forEach((r) => { r.style.minHeight = setUnit + "px"; });
    setLayout();
}
function setLayout() {
    setStops.forEach((r, i) => { r.classList.toggle("focused", i === setFocus); });
    const track = document.getElementById("setTrack");
    const el = setStops[setFocus];
    if (el && track) {
        const y = el.getBoundingClientRect().top - track.getBoundingClientRect().top;
        const winH = document.querySelector("#scr-settings .set-window").clientHeight;
        const maxY = Math.max(track.scrollHeight - winH, 0);
        track.style.transform = "translateY(" + (-Math.min(Math.max(y - setUnit * 3, 0), maxY)) + "px)";
    }
}
function cycleRow(row, dir) {
    const vals = (row.dataset.values || "").split("|");
    if (!vals.length)
        return;
    const valEl = row.querySelector(".s-val");
    let idx = vals.indexOf(valEl.textContent.trim());
    idx = (idx + dir + vals.length) % vals.length;
    valEl.textContent = vals[idx];
    applySetting(row.dataset.key, vals[idx]);
}
function applySetting(key, value) {
    if (key === "theme") {
        stage.classList.toggle("light", value === "Light");
    }
    if (key === "accent") {
        stage.style.setProperty("--sel", ACCENTS[value] || "#00C8FF");
    }
    if (key === "tvmode") {
        try {
            if (value === "Always TV scale")
                localStorage.setItem("gofin.tvmode", "always");
            else
                localStorage.removeItem("gofin.tvmode");
        }
        catch { /* storage closed */ }
        setTV(value === "Always TV scale");
    }
}
function setRowVal(key) {
    const row = document.querySelector('#setTrack .set-row[data-key="' + key + '"]');
    return row ? row.querySelector(".s-val").textContent.trim() : "";
}
function saveSettings() {
    if (!serverConfig)
        return;
    const out = JSON.parse(JSON.stringify(serverConfig));
    out.Theme = setRowVal("theme") === "Light" ? "light" : "dark";
    const an = setRowVal("accent");
    if (ACCENTS[an])
        out.Accent = ACCENTS[an];
    out.HardwareAcceleration = setRowVal("hwaccel") === "VA-API (Intel GPU)" ? "vaapi" : "none";
    const sw = document.querySelector("#setTrack .switch");
    if (sw)
        out.TranscodingEnabled = sw.getAttribute("aria-checked") === "true";
    api("/System/Configuration", { method: "POST", body: out }).then(() => {
        serverConfig = out;
        return api("/System/Configuration");
    }).then((cfg) => { if (cfg)
        serverConfig = cfg; }).catch(() => undefined);
}
function rescanLibraries() {
    api("/Library/Refresh", { method: "POST", body: {} }).catch(() => undefined);
}
function activateSetStop() {
    const el = setStops[setFocus];
    if (!el)
        return;
    if (el.dataset.setact === "save") {
        saveSettings();
        return;
    }
    if (el.dataset.setact === "rescan") {
        rescanLibraries();
        return;
    }
    if (el.dataset.setact)
        return;
    if (el.dataset.kind === "switch") {
        const sw = el.querySelector(".switch");
        sw.setAttribute("aria-checked", sw.getAttribute("aria-checked") === "true" ? "false" : "true");
    }
    else if (el.dataset.kind === "cycle") {
        cycleRow(el, 1);
    }
}
function buildSettings() {
    const cfg = serverConfig || {};
    const track = document.getElementById("setTrack");
    let tvStored = false;
    try {
        tvStored = localStorage.getItem("gofin.tvmode") === "always";
    }
    catch { /* storage closed */ }
    let html = "";
    html += '<div class="set-group-h">General</div>';
    html += '<div class="set-row" data-kind="value"><span class="s-name">Server name</span><span class="s-val">' + esc(cfg.ServerName || "GoFin") + "</span></div>";
    html += '<div class="set-row" data-kind="value"><span class="s-name">User name<span class="s-hint">The one user the TV, phone and web apps sign in as.</span></span><span class="s-val">' + esc(cfg.UserName || session.userName || "") + "</span></div>";
    html += '<div class="set-row" data-kind="value"><span class="s-name">Password<span class="s-hint">Only its hash is ever stored.</span></span><span class="s-val">' + (cfg.UserPasswordHash ? "••••••••" : "None set") + "</span></div>";
    html += '<div class="set-row" data-kind="cycle" data-key="theme" data-values="Dark|Light"><span class="s-name">Theme</span><span class="s-val">' + (cfg.Theme === "light" ? "Light" : "Dark") + "</span></div>";
    html += '<div class="set-row" data-kind="cycle" data-key="accent" data-values="Blue|Purple|Orange|Green|Red"><span class="s-name">Accent colour</span><span class="s-val">' + esc(accentName(cfg.Accent) || cfg.Accent || "Blue") + "</span></div>";
    html += '<div class="set-group-h">Transcoding</div>';
    html += '<div class="set-row" data-kind="switch"><span class="s-name">Transcoding enabled</span><span class="switch" role="switch" aria-checked="' + (cfg.TranscodingEnabled ? "true" : "false") + '" aria-label="Transcoding enabled"></span></div>';
    html += '<div class="set-row" data-kind="value"><span class="s-name">ffmpeg path<span class="s-hint">Leave blank to find ffmpeg on the PATH.</span></span><span class="s-val">' + esc(cfg.FFmpegPath || "On PATH") + "</span></div>";
    html += '<div class="set-row" data-kind="cycle" data-key="hwaccel" data-values="None (CPU)|VA-API (Intel GPU)"><span class="s-name">Hardware acceleration</span><span class="s-val">' + (cfg.HardwareAcceleration === "vaapi" ? "VA-API (Intel GPU)" : "None (CPU)") + "</span></div>";
    html += '<div class="set-row" data-kind="value"><span class="s-name">VA-API device<span class="s-hint">If the device is missing or fails, transcoding falls back to the CPU automatically.</span></span><span class="s-val">' + esc(cfg.VaapiDevice || "—") + "</span></div>";
    html += '<div class="set-group-h">Metadata</div>';
    html += '<div class="set-row" data-kind="value"><span class="s-name">TMDB API key<span class="s-hint">Blank = online metadata off — local artwork and .nfo files always work.</span></span><span class="s-val">' + (cfg.TMDBAPIKey ? "••••••••" : "—") + "</span></div>";
    html += '<div class="set-group-h">Libraries</div>';
    (cfg.Libraries || []).forEach((l) => {
        html += '<div class="set-row" data-kind="value"><span class="s-name">' + esc(l.Name) + '</span><span class="s-val">' + esc(l.Type) + " · " + esc(l.Path) + "</span></div>";
    });
    html += '<div class="set-actions-row"><span data-setact="save">Save settings</span><span data-setact="rescan">Rescan libraries now</span></div>';
    html += '<div class="set-group-h">Display — this browser only, never sent to the server</div>';
    html += '<div class="set-row" data-kind="cycle" data-key="tvmode" data-values="Never TV scale|Always TV scale"><span class="s-name">TV scale<span class="s-hint">The app&rsquo;s own scale switch. “Always” is the escape hatch for a browser with a generic user agent.</span></span><span class="s-val">' + (tvStored ? "Always TV scale" : "Never TV scale") + "</span></div>";
    track.innerHTML = html;
    setStops = Array.prototype.slice.call(document.querySelectorAll("#setTrack .set-row, #setTrack .set-actions-row span"));
    setStops.forEach((el, i) => {
        el.addEventListener("click", () => { setFocus = i; setLayout(); activateSetStop(); });
        /* WEB: hovering a row focuses it — the click above
           stays the Enter (cycle / toggle / save / rescan) */
        el.addEventListener("mouseenter", () => { setFocus = i; setLayout(); });
    });
    setFocus = 0;
    /* the stage wears the server's theme and accent until the
       rows say otherwise (the web face ships the same values) */
    stage.classList.toggle("light", cfg.Theme === "light");
    if (cfg.Accent)
        stage.style.setProperty("--sel", cfg.Accent);
    if (current === "settings")
        measureSettings();
    else
        setLayout();
}
/* ---------- TV scale (off — the browser face's default) ---------- */
let tvOn = false;
function setTV(on) {
    tvOn = on;
    void tvOn;
    stage.classList.toggle("tv", on);
    renderCast();
    if (current === "movies")
        moviesList.measureAll();
    if (current === "tv")
        tvList.measureAll();
    if (current === "unfinished")
        unfList.measureAll();
    if (current === "settings")
        measureSettings();
}
/* ---------- keyboard ---------- */
/* the app is class-driven — a button holding DOM focus
   only paints the WebView's native ring (a white box
   on the detail row). Buttons never keep it. */
document.addEventListener("focusin", (e) => {
    const t = e.target;
    if (t && t.tagName === "BUTTON")
        t.blur();
});
document.addEventListener("keydown", (e) => {
    const tgt = e.target;
    if (tgt && tgt.closest && tgt.closest("input,textarea,select"))
        return;
    const down = e.key === "ArrowDown", up = e.key === "ArrowUp";
    const left = e.key === "ArrowLeft", right = e.key === "ArrowRight";
    const back = e.key === "Escape" || e.key === "Backspace";
    if (playerOpen) {
        showHud();
        /* the CC panel, while open, owns the keys: Up/Down
           walk its rows, Enter picks (live, through
           applySubs) and closes, Esc closes with no change —
           Esc must not fall through to leaving the player.
           Left does NOT close it: Left is the
           rewind everywhere in the player, panel included. */
        if (ccOpen) {
            if (back) {
                e.preventDefault();
                closeCCPanel();
            }
            else if (left) {
                e.preventDefault();
                seekBy(-SKIP_BACK_SEC);
            }
            else if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                pickCC(ccFocus);
            }
            else if (down || up) {
                e.preventDefault();
                ccFocus = Math.max(0, Math.min(ccOpts.length - 1, ccFocus + (down ? 1 : -1)));
                paintCCPanel();
            }
            else
                e.preventDefault();
            return;
        }
        /* the autoplay countdown takes the keys first:
           Enter skips the wait and plays the next
           episode now; Back cancels the autoplay and
           nothing else — the episode just ends, the pill
           stays for a manual press; any other key cancels,
           then falls through to its normal job (Left's job
           is the rewind now) */
        if (autoplayTimer !== null) {
            if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                cancelAutoplay();
                playNextEpisode();
                return;
            }
            if (back) {
                e.preventDefault();
                cancelAutoplay();
                updateChip();
                return;
            }
            cancelAutoplay();
            updateChip();
        }
        /* Left ≡ Back is DEAD: Back alone peels — panel
           (above), then the bar, then out of the player —
           exactly as Back always behaved. The player's
           arrows have their own focus model: at rest
           Left/Right are the instant −10 s / +30 s seeks;
           on the focused track they run the press-chain
           scrub; on the chip/CC stops they do nothing at
           all. Outside the player Left does nothing
           anywhere (the detail screens' own Left/Right walk
           is the one exemption, below). */
        if (back) {
            e.preventDefault();
            if (focusLevel !== 0)
                setPlayerFocus(0);
            else
                exitPlayer();
        }
        else if (left) {
            e.preventDefault();
            if (focusLevel === 1)
                seekChainPress(-1);
            else if (focusLevel === 0)
                seekBy(-SKIP_BACK_SEC);
            /* on the chip / CC stops Left does nothing */
        }
        else if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            /* Enter confirms the focused stop while the bar
               is open; on the track and at rest it only ever
               plays/pauses — jellyfin's playpause command —
               and never seeks */
            if (focusLevel === 2)
                activateChip();
            else if (focusLevel === 3)
                openCCPanel();
            else if (focusLevel === 1 && chain)
                chain.wasPlaying = !chain.wasPlaying; /* mid-chain, Enter flips what the commit resumes to */
            else if (playing)
                pausePlay();
            else
                resumePlay();
        }
        else if (e.key === "MediaPlayPause" || e.key === "MediaPlay" || e.key === "MediaPause") {
            e.preventDefault();
            /* a remote's own transport keys land on the same
               toggle; MediaPlay / MediaPause act one-way,
               like jellyfin's separate play / pause commands */
            if (e.key === "MediaPlay") {
                if (!playing)
                    resumePlay();
            }
            else if (e.key === "MediaPause") {
                if (playing)
                    pausePlay();
            }
            else if (playing)
                pausePlay();
            else
                resumePlay();
        }
        else if (down) {
            e.preventDefault();
            /* Down opens the bar ON THE TRACK, then advances
               stop by stop — track → chip → CC — and stops at
               the last stop that stands */
            const stops = focusStops();
            if (focusLevel === 0)
                setPlayerFocus(1);
            else {
                const si = stops.indexOf(focusLevel);
                if (si >= 0 && si < stops.length - 1)
                    setPlayerFocus(stops[si + 1]);
            }
        }
        else if (up) {
            e.preventDefault();
            /* Up retreats stop by stop — CC → chip → track —
               and Up from the track commits a pending scrub
               and closes the bar back to rest */
            if (focusLevel === 3)
                setPlayerFocus(chipSlot() ? 2 : 1);
            else if (focusLevel === 2)
                setPlayerFocus(1);
            else if (focusLevel === 1) {
                commitChain();
                setPlayerFocus(0);
            }
        }
        else if (right) {
            e.preventDefault();
            if (focusLevel === 1)
                seekChainPress(1);
            else if (focusLevel === 0) {
                /* at rest Right seeks — the jellyfin jump,
                   applied on the press: → +30 s. (Left is the
                   −10 s rewind, its own branch above.) */
                seekBy(SKIP_FWD_SEC);
            }
            /* on the chip / CC stops Right does nothing */
        }
        return;
    }
    /* unhandled arrows must not fall through to the
       WebView's native focus walk — a Left or Right with
       no branch below would land in the native focus
       engine and drag its white box around the page's
       focusable elements. Swallowing is what "disabled"
       means: outside the player (which returned above) and
       outside the search box (the input guard at the top
       already stepped aside for caret movement), Left has
       no job anywhere, so it is swallowed whole; Right is
       swallowed everywhere except home, where it keeps
       its one job — opening Search — in the chain below.
       Exemption: DETAIL screens are exempt from the
       swallow on BOTH arrows, the same way home's Right is
       exempted — the detail icon row and cast row walk
       with Left/Right, so those keys have a real branch
       below and must reach it. Everywhere else the
       swallow stands. */
    if (left && current !== "detail") {
        e.preventDefault();
        return;
    }
    if (right && current !== "home" && current !== "detail") {
        e.preventDefault();
        return;
    }
    if (current === "desktop") {
        if (e.key === "Enter" || back || e.key === " ") {
            e.preventDefault();
            show("home");
        }
        return;
    }
    if (current === "home" && (down || up)) {
        e.preventDefault();
        homeFocus = Math.max(0, Math.min(homeItems.length - 1, homeFocus + (down ? 1 : -1)));
        homeLayout();
    }
    else if (current === "home" && e.key === "Enter") {
        e.preventDefault();
        if (homeItems[homeFocus])
            runHomeItem(homeItems[homeFocus]);
    }
    else if (current === "home" && right) {
        /* Right on the main menu opens Search — it
           never travels onto the display posters */
        e.preventDefault();
        openSearch();
    }
    else if (current === "unfinished" && (down || up)) {
        e.preventDefault();
        if (down)
            unfList.down();
        else
            unfList.up();
    }
    else if (current === "unfinished" && e.key === "Enter") {
        e.preventDefault();
        unfList.open();
    }
    else if (current === "unfinished" && back) {
        /* Back alone exits to home — Left is inert here */
        e.preventDefault();
        show("home");
    }
    else if (current === "movies" && (down || up)) {
        e.preventDefault();
        lastList = "movies";
        if (down)
            moviesList.down();
        else
            moviesList.up();
    }
    else if (current === "movies" && e.key === "Enter") {
        e.preventDefault();
        lastList = "movies";
        moviesList.open();
    }
    else if (current === "movies" && back) {
        /* Back alone exits to home — Left is inert here */
        e.preventDefault();
        show("home");
    }
    else if (current === "tv" && (down || up)) {
        e.preventDefault();
        lastList = "tv";
        if (down)
            tvList.down();
        else
            tvList.up();
    }
    else if (current === "tv" && e.key === "Enter") {
        e.preventDefault();
        lastList = "tv";
        tvList.open();
    }
    else if (current === "tv" && back) {
        /* Back alone peels layer by layer — Left is inert here */
        e.preventDefault();
        if (tvList.state.level === "episodes")
            tvList.swapTo("seasons", tvList.state.season, -1);
        else if (tvList.state.level === "seasons")
            tvList.swapTo("series", tvList.state.seriesIdx, -1);
        else
            show("home");
    }
    else if (current === "search" && (down || up)) {
        /* the results walk like a library list; Up
           off the first row hands the keys back to the box */
        e.preventDefault();
        if (up && searchList.state.focus === 0)
            searchInput.focus();
        else if (down)
            searchList.down();
        else
            searchList.up();
    }
    else if (current === "search" && e.key === "Enter") {
        e.preventDefault();
        searchList.open();
    }
    else if (current === "search" && back) {
        /* Back alone leaves Search — Left is inert here */
        e.preventDefault();
        closeSearch();
    }
    else if (current === "detail" && subOpen) {
        if (down || up) {
            e.preventDefault();
            subFocus = Math.max(0, Math.min(subOpts.length - 1, subFocus + (down ? 1 : -1)));
            if (subOpts[subFocus].disabled)
                subFocus += (down ? 1 : -1);
            subFocus = Math.max(0, Math.min(subOpts.length - 1, subFocus));
            paintSubs();
        }
        else if (e.key === "Enter") {
            e.preventDefault();
            if (!subOpts[subFocus].disabled) {
                subChoice = subOpts[subFocus].dataset.sub;
                paintSubs();
                applySubs();
            }
            closeSubs();
        }
        else if (back) {
            /* Back alone peels the sub menu */
            e.preventDefault();
            closeSubs();
        }
        else if (left || right) {
            /* the sub menu is a vertical list: the arrows the
               exemption lets through have no job in it */
            e.preventDefault();
        }
    }
    else if (current === "detail") {
        /* the detail page is two horizontal
           layers. The ICON row walks with Left/Right,
           clamped at both ends; Down drops from the icons
           to the CAST row's first member; in cast Left/Right
           walk the members (clamped, the page window
           following), Up returns to the very icon the drop
           came from (detailFocus never moved), Down does
           nothing, and Enter on a member does nothing — a
           member has never carried an action (the paging
           buttons keep theirs, on click). Back peels cast →
           icons → the list it came from, as it always has.
           Left/Right are deliberately NOT preventDefaulted
           here: the exemption exists so they reach
           this branch, and the branch is their whole job. */
        if (castFocus >= 0) {
            if (left || right) {
                castFocus = Math.max(0, Math.min(castList.length - 1, castFocus + (right ? 1 : -1)));
                ensureCastVisible();
                renderCast();
            }
            else if (up || back) {
                e.preventDefault();
                castFocus = -1;
                paintCastFocus();
                detailLayout();
            }
            else if (down || e.key === "Enter") {
                e.preventDefault();
            }
        }
        else {
            if (left || right) {
                detailFocus = Math.max(0, Math.min(detailBtns.length - 1, detailFocus + (right ? 1 : -1)));
                detailLayout();
            }
            else if (down) {
                e.preventDefault();
                if (castList.length) {
                    castFocus = 0;
                    ensureCastVisible();
                    renderCast();
                    detailLayout();
                }
            }
            else if (up) {
                e.preventDefault();
            }
            else if (e.key === "Enter") {
                e.preventDefault();
                runDetail();
            }
            else if (back) {
                e.preventDefault();
                show(lastList);
            }
        }
    }
    else if (current === "settings" && (down || up)) {
        e.preventDefault();
        setFocus = Math.max(0, Math.min(setStops.length - 1, setFocus + (down ? 1 : -1)));
        setLayout();
    }
    else if (current === "settings" && e.key === "Enter") {
        e.preventDefault();
        activateSetStop();
        /* Settings has NO Right branch on purpose —
           Search lives on the main page only, so Right here
           falls through the chain and does nothing. */
    }
    else if (current === "settings" && back) {
        e.preventDefault();
        show("home");
    }
});
/* ---------- WEB: the mouse wheel ----------
   The wheel speaks Up/Down: each step dispatches the
   very keydown the arrows send, so every screen answers
   with its own standing arrow branch — the pane lists
   walk, the menus walk, the player's bar walks its
   stops, the open panels walk their rows. Nothing here
   re-implements a single move. Small trackpad deltas
   accumulate to one step; a direction change or a
   pause starts the count over. */
let wheelAcc = 0, wheelLast = 0;
document.addEventListener("wheel", (e) => {
    if (!stage.contains(e.target))
        return;
    e.preventDefault();
    const now = Date.now();
    if (now - wheelLast > 250)
        wheelAcc = 0;
    wheelLast = now;
    const d = e.deltaMode === 1 ? e.deltaY * 33 : e.deltaY;
    if ((d > 0 && wheelAcc < 0) || (d < 0 && wheelAcc > 0))
        wheelAcc = 0;
    wheelAcc += d;
    while (Math.abs(wheelAcc) >= 48) {
        const downStep = wheelAcc > 0;
        wheelAcc += downStep ? -48 : 48;
        document.dispatchEvent(new KeyboardEvent("keydown", {
            key: downStep ? "ArrowDown" : "ArrowUp", bubbles: true, cancelable: true,
        }));
    }
}, { passive: false });
/* ---------- connection type (home head: WiFi or LAN, left of the clock) ---------- */
const WIFI_ICON = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M2.5 9a15 15 0 0 1 19 0"/><path d="M5.6 12.6a10.5 10.5 0 0 1 12.8 0"/><path d="M8.7 16.1a6 6 0 0 1 6.6 0"/><circle cx="12" cy="19.2" r="1.4" fill="currentColor" stroke="none"/></svg>';
const LAN_ICON = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="9" width="18" height="10" rx="2"/><path d="M7.5 9V5M12 9V5M16.5 9V5"/></svg>';
function navConnection() {
    return (navigator.connection) || null;
}
function paintConn() {
    const el = document.getElementById("connType");
    if (!el)
        return;
    const conn = navConnection();
    const t = (conn && conn.type) || "";
    /* only what the device actually reports: WiFi or LAN.
       No report (or anything else) — no label, never a guess. */
    if (t === "wifi")
        el.innerHTML = WIFI_ICON + "<span>WiFi</span>";
    else if (t === "ethernet")
        el.innerHTML = LAN_ICON + "<span>LAN</span>";
    else
        el.innerHTML = "";
}
paintConn();
{
    const conn = navConnection();
    if (conn && conn.addEventListener)
        conn.addEventListener("change", paintConn);
}
/* ---------- clock ---------- */
function tickClock() {
    const s = new Date().toLocaleTimeString("en-CA", { hour: "numeric", minute: "2-digit" });
    document.querySelectorAll("[data-clock]").forEach((c) => { c.textContent = s; });
}
tickClock();
window.setInterval(tickClock, 20000);
/* ---------- sizing ---------- */
function sizeAll() {
    moviesList.measureAll();
    tvList.measureAll();
    unfList.measureAll();
    measureSettings();
}
window.addEventListener("resize", sizeAll);
/* ---------- boot ----------
   The app opens on the home menu — there is no start
   screen. The sign-in
   and the library build run behind the menu; if the
   server cannot be reached, the boot retries itself
   every five seconds until it lands. */
let bootStarted = false;
function bootLoad() {
    if (bootStarted)
        return;
    bootStarted = true;
    signIn().then(() => api("/Users/" + session.userId + "/Views")).then((d) => {
        libraries = (d.Items || []);
        buildHome();
        return api("/System/Configuration");
    }).then((cfg) => {
        if (cfg) {
            serverConfig = cfg;
            buildSettings();
        }
    }).catch(() => {
        bootStarted = false;
        window.setTimeout(bootLoad, 5000); /* server down at launch — retry */
    });
}
sizeAll();
window.setTimeout(sizeAll, 350);
try {
    if (localStorage.getItem("gofin.tvmode") === "always")
        setTV(true);
}
catch { /* storage closed */ }
stage.focus({ preventScroll: true });
bootLoad();
