<!-- 3.0 - Copyright (C) 2026 Stouthart. All rights reserved. -->

# Courant, a small self-hosted feed reader

A feed reader in one binary: it fetches your **RSS, Atom and JSON** feeds into a SQLite file and serves them as a web app you can install on a phone, tablet or Mac. Articles show as cards with their image, newest first, in your folders. It's built to run on a small always-on box such as a home router, for one person, on the home network and over a VPN. No JavaScript at all, no account, no tracking, and no cloud service in between: the only requests going out are to the feeds you follow, and the article images come through Courant, which fetches each one from its site once ([Image cache](#image-cache)), or, if you choose, straight from the sites.

<p align="center"><img src="docs/screenshot-mac-android.png" width="800" alt="Courant installed in the Dock on a Mac, in light mode: the sidebar with Favourites, All with 1,293 unread and the folders from Android to Tech with their counts, Android chosen with 207, and Settings, Courant 3.0, at its foot; the heading Android, 7 feeds, with the search, refresh and list view icons; and article cards from Android Authority, Android Headlines and XDA with their pictures, three across"></p>

This is **version 3.0**. The [release notes](RELEASE.md) list what each version changed.

## What it does

- **Cards** with image, title, source, age and the first lines of the summary: beside the sidebar two or three, each the same width; without it, on a phone, a tablet or a narrower window, one to three across, filling the width. A card without an image keeps its text level with its neighbours. An article you opened stays, with a grey title and its image in faded black and white; while read articles are hidden, on the list you opened it from, until you go to another list or Refresh. The counts are of the unread ones from the last 24 hours: an older one you haven't opened stays as it is, but no longer counts.
- **List**: the articles as rows instead, each with a small picture, its title and its source, to skim more at once; per device, in Settings, or with the toggle beside the magnifier wherever two cards fit across.
- **Folders** in a sidebar on a wide screen, under **Favourites** and **All**, with **Settings** at its foot; on a phone, a tablet or a narrower window as chips along the top. A to Z, each with its unread count, and an address of its own, such as `/tech`. The app's icon, with the green **Courant** at the top of the sidebar, or leading the header without it, leads back to all of them. The heading of All or a folder says how many feeds it has.
- **One feed** at a time: tap the source name on a card, or a feed's name on the Feeds page, for its articles alone, at an address such as `/music/synthtopia`. Its heading says how many of them are unread, after its folder, the way back to it, where two cards fit across.
- **Favourites**: point at a card and tap its heart to keep the article; the heart before **All** lists your favourites, kept past the 30 days until you take them out. On a touch screen a favourite shows its filled heart, as a sign; adding one is for a mouse, for now.
- **Search**: the magnifier at the top finds articles by the words of their title and summary, all of them, as the beginnings of words (`synth` finds Synthtopia), accents aside, or as a phrase in quotes; up to 20 words count. It searches every folder, or one you choose, read articles too, newest first, with how many it found in the heading; tapped in a folder, it starts on that folder, and tapped again, it closes the search, back to the page it was opened on. Its address keeps the words, such as `/search?q=synth`.
- **‹** and **›** (Newer and Older) page through the articles, with where you are, such as `61–120 of 1,784`.
- **Refresh** checks the working feeds of the folder you're in at once (a feed's folder on its page, the folder a search is in; every folder on All and Favourites) and shows the result. While a check runs, the next press waits its turn, and the presses after it, for its folder or all of them, wait with it rather than queuing more.
- **Feeds** manages the subscriptions: add a feed by its address or just its site's, rename it, move it to another folder, change its address, check it now, remove it; rename folders (one goes by itself when its last feed leaves it), mark one as read (its older unread articles too, up to the newest article the page knew of, so later ones stay unread), or leave a busy one out of **All** to read it on its own (its own page still has every article); export and import OPML.
- **Settings** shows your totals (feeds, unread articles of the last 24 hours including folders left out of All, and failing feeds when any are; while a feed is failing, Settings at the sidebar's foot says how many in red, orange in dark mode, and a phone's gear turns red), leads to **Feeds** on wider screens, and has **Read articles** (Hide, the default, so every page but Favourites and Search lists only the unread ones it counts, and the ones you opened from it, so going back you can still give one a heart, until you go to another list (folder, feed, All, Favourites or Search) or Refresh; or Show), **Images** (from Courant, with how many it keeps and their size, or from the sites; see [Image cache](#image-cache)), **View** (Cards or List), **Appearance** (System, Light or Dark), each kept per device. It goes back to the page it was opened from, also after a choice: its back arrow beside the sidebar, Settings at the sidebar's foot, a phone's lit gear, or ⌃⌥, again.
- **Keyboard**: ⌃⌥ and a key on a Mac (Alt on Windows, Alt+Shift in Firefox): **J** and **K** the previous and next folder, **N** and **P** the older and newer page, **A** All, **F** Favourites, **S** Search (again: close it), **R** Refresh, **V** Cards or List and **,** Settings (again: back where you were). They're the browser's own access keys, so no JavaScript; Settings lists them, and the icons' tooltips show theirs.
- **Backups**: after every change to your feeds, a dated OPML copy next to the database.

## Requirements

- **Go 1.27** or newer, to build it. It has two dependencies, [gofeed] and the pure-Go [SQLite driver], so it cross-compiles without a C compiler.
- A machine to run it on: anything Go builds for. Developed on a Mac and built for a **GL.iNet Flint 2** router (OpenWrt, arm64).
- **HTTPS with a certificate your devices trust**, to install it as an app (see [Certificate](#certificate)). Without one it serves plain HTTP, which works in a browser tab.
- To redraw the icons: macOS, for `Icon/render.swift`.

## Building

```bash
git clone https://github.com/Stouthart/Courant.git
cd Courant
go test ./...                                  # the unit tests
go build -o build.nosync/courant .             # for this machine
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -tags timetzdata -ldflags='-s -w' -o build.nosync/courant-linux-arm64 .
```

The second build is a static binary of about 15 MB for an arm64 Linux box such as the Flint 2. The web pages, styles and icons are built into the binary, and so is the time zone database (`-tags timetzdata`), because OpenWrt has none.

`swift Icon/render.swift` draws the icons in `web/static`: the app's icon at 192, 512 and 1024 px, and Apple's touch icon, from `Icon/tile.svg`, whose symbol fills the tile as the Dock and a home screen show it whole; Android's maskable icon from `Icon/icon.svg`, which it crops; and the tab's from `Icon/favicon.svg`.

## Running

```bash
./courant -db courant.db -import feeds.opml       # once: your subscriptions, such as another reader's export
./courant -db courant.db -cert home.crt -key home.key
```

| Option     | Default                         | What                                                                             |
| ---------- | ------------------------------- | -------------------------------------------------------------------------------- |
| `-addr`    | `:8843`                         | Address and port to listen on                                                    |
| `-db`      | `courant.db`                    | The SQLite database; created if it isn't there                                   |
| `-cert`    |                                 | TLS certificate (PEM); without it, plain HTTP                                    |
| `-key`     |                                 | TLS private key (PEM), with `-cert`                                              |
| `-import`  |                                 | Add the feeds in an OPML file, then exit; feeds already there are left as they are |
| `-delay`   | `30s`                           | Wait before the first check, so the clock can sync after a boot                   |
| `-backups` | `backups` next to the database  | Folder for the OPML backups                                                      |
| `-images`  | `5GB`                           | Most the [image cache](#image-cache) may take, such as `500MB` or `20GB`; `0` for none, so the images come from the sites |

It stops cleanly on Ctrl+C or `SIGTERM`, finishing requests for up to 5 seconds before the database closes; a feed check that's under way is dropped, and that feed is checked again after the next start.

Times show as how long ago (`5m`, `3h`, `2d`); only something older than a week shows a date, and the backups and the export carry one in their names. Those dates use the machine's time zone, or `TZ` when it's set, such as `TZ=Europe/Amsterdam`. On OpenWrt, set `TZ` in the startup script, from the router's own time zone: `uci get system.@system[0].zonename`, with any spaces as `_`.

## Certificate

Installing a web app needs HTTPS, and with HTTPS the browser needs a certificate it trusts. The simplest is a public one for a name of your own domain that resolves at home only, such as `courant.home.example.com`: Let's Encrypt issues it with a DNS challenge, so the name needs no public address, and every device trusts it without installing anything. One certificate for `*.home.example.com` covers every app at home; give each app its own name rather than one name with several ports, since browsers keep cookies per name, not per port.

Courant reads the certificate when it starts, so restart it after a renewal. Keep the key **outside the repository**: `.gitignore` refuses `*.key` and `*.pem` as a second line of defence.

Over HTTPS, Courant tells the browser to keep to HTTPS for its name for a year (HSTS): an `http://` address you type goes to `https://` by itself.

## Installing it on your devices

Open Courant's address and install it:

| Device       | Install the app                      |
| ------------ | ------------------------------------ |
| Android      | Edge: ⋯ › Add to phone › **Install** |
| iPhone, iPad | Share › **Add to Home Screen**       |
| Mac          | Safari: File › **Add to Dock**       |

Each device keeps its own choices: Read articles, Images, View and Appearance. The feeds, folders and favourites are Courant's, for every device.

On Android 17, a browser needs permission to reach the home network: allow **Nearby devices** (or **Local network**) in Settings › Apps › the browser › Permissions. Without it the browser can't open Courant at all.

## How it fetches

- Every minute it checks the feeds that are due: four at a time, and one at a time per site.
- Each feed has its own interval, from **15 minutes to 6 hours**, starting at 1 hour: halved when a check finds news, half as long again when it doesn't, plus up to 10 % so feeds don't all come due together. A check you ask for, with **Refresh** or **Check now**, can shorten it but never stretches it.
- It asks only for what changed (`If-None-Match`, `If-Modified-Since`), skips a body that's the same as last time, and waits as long as `Retry-After`, `Cache-Control: max-age` or an RSS `<ttl>` asks, up to 6 hours (a day while a feed fails).
- A failing feed is retried later each time, up to once a day, and shows its error on the **Feeds** page, where its folder counts the failing feeds in red and opens by itself. **Refresh** leaves failing feeds alone, so it doesn't wait for their timeouts.
- A feed that moved for good (`301`, `308`) gets its new address saved.
- One link is one article per feed: a feed that lists an article twice, or under a new ID (as BBC does), keeps one card, which takes the feed's latest title and summary, and the better image. An article the feed moves to a new link, under the same ID, keeps its card and takes the link.
- An article counts as unread for 24 hours after it was published; an older one stays unread, but no longer counts. Articles older than 30 days are deleted, unless they're favourites.
- Images: the article's own picture before the feed's thumbnail, which is used only when nothing else is offered; of the sizes on offer (`srcset`, Media RSS widths), the one closest to 768 px from above; a Blogger image at 800 px. A new article whose feed offers no image gets the share image of its page (`og:image`, else `twitter:image`): that page is read once, when the article arrives.
- It never fetches from your own network: an address that leads to the router, your devices or `localhost` is refused, also after a redirect.

## Image cache

A card's image comes through Courant: the first time a browser asks for one, Courant fetches it from its site, keeps a copy in an `images` folder next to the database, and sends that once it's whole. From then on, any of your devices gets the copy. Your browser then asks no other site for anything, an `http://` image comes over HTTPS like the page, and each image crosses the internet once, but only the images someone looks at.

- **Images** in Settings chooses, per device: **Courant**, the default, or **Sites**, which loads them from the sites, as before. The card shows how many images Courant keeps, their size, and the most they may take.
- It keeps JPEG, PNG, GIF, WebP and AVIF, by their first bytes, whatever the site calls them, up to 16 MB, as the site serves them; asking for AVIF and WebP first, it often gets those. Not SVG: it's a document, which can hold scripts.
- An image Courant can't fetch doesn't show, and isn't tried again for a day: the browser is never sent to the site. **Sites** shows whatever the sites send it.
- One image is fetched once: the same picture on several cards, or on two devices at once, waits for the first request. Eight are fetched at a time, at most. A browser that scrolls past doesn't stop it.
- A copy is kept for 30 days; one asked for after that, such as an old favourite's, is fetched again. Courant deletes them once an hour.
- The copies take at most `-images`, 5 GB unless you say otherwise: some 28,000 images at the 180 kB they average, so 30 days of most reading. Past it, the oldest go, down to nine tenths of it; one of them asked for again is fetched again. `-images 0` turns the cache off: no Images card, and every device loads the images from the sites; copies already made stay in the folder.
- When the drive has less than 1 GB free, Courant still shows new images without writing them to the cache, until there's room again. Settings says so, and the log once, either way.
- A card's image is at `/img/<article>/<key>`: the article's number, and the key that names its copy, made from the image's address. So the browser keeps it for good, and nothing but an article's own image can be fetched through it.

## Backups

At every start and after every change to your feeds or folders, Courant writes the feed list as OPML to its backups folder, as `courant-YYYYMMDD-HHMMSS.mmm.opml`, unless nothing changed since the last one. It keeps the newest 30. They hold your feeds and folders, not what you've read, your favourites, or which folders are left out of All: OPML has no place for them. **Export** on the Feeds page downloads the same file; **Import** adds the feeds from one.

## Notes

- **No login.** Courant is meant for your home network and VPN: anyone who can reach it can read and manage your feeds. Its forms only accept posts from its own pages, and its pages run no scripts at all (`script-src 'none'`).
- Pages are compressed (gzip) and never cached, so going back shows a page as it is now, with the articles you opened marked read; while read articles are hidden, the ones you opened from that list stay until you go to another or Refresh (see Settings). The stylesheet is cached for good: its address changes with every build. A page's first four images load at once, the others as they come into view.
- Articles open in your browser at the site itself. Courant sends sites no referrer.
- Build output and the database go to `build.nosync` and `data.nosync` folders, which iCloud Drive doesn't sync.

## Credits

The icons are Google's Material Icons `arrow_back`, `chevron_left`, `chevron_right`, `edit`, `expand_more`, `favorite`, `favorite_border`, `folder`, `grid_view`, `refresh`, `rss_feed`, `search`, `settings` and `view_list`, under the Apache License 2.0. Feeds are parsed by [gofeed] (MIT License); the database is [SQLite] through the pure-Go [SQLite driver] (BSD 3-Clause License).

## License

Copyright (C) 2026 Stouthart. All rights reserved.

_The source code in this repository is free for personal use. However, it is NOT published under a software license. This implies - as stated in the [GitHub Docs] - that standard copyright law applies, meaning the owner retains all rights to the source code and no one may reproduce, distribute, or create derivative works from this work._

[gofeed]: https://github.com/mmcdole/gofeed
[SQLite]: https://sqlite.org
[SQLite driver]: https://gitlab.com/cznic/sqlite
[GitHub Docs]: https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/customizing-your-repository/licensing-a-repository
