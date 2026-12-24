<!-- 6.1 - Copyright (C) 2026 Stouthart. All rights reserved. -->

# Courant, a small self-hosted feed reader

A feed reader in one binary: it fetches your **RSS, Atom and JSON** feeds into a SQLite file and serves them as a web app you can install on a phone, tablet or Mac. Articles show as cards with their image, newest first, in your folders. It's built to run on a small always-on box such as a home router, for one person, on the home network and over a VPN. No JavaScript at all, one password to sign in with and no account, no tracking, and no cloud service in between: the only requests going out are to the feeds you follow, and the article images come through Courant, which fetches each one from its site once ([Image cache](#image-cache)), or, if you choose, straight from the sites.

<p align="center"><img src="docs/screenshot-mac.png" width="800" alt="Courant as a web app on a Mac, in light mode, at Courant › Android: the sidebar with Folders: All with 1,077 and the folders from Android to Tech with their counts and a chevron each, Android chosen in blue with 148; below them Saved, with Favorites and a saved search, Claude, passing under Settings, Courant 6.1, frosted at the sidebar's foot; then the heading Android, 7 feeds, with the refresh icon and, in one capsule, the search and list view icons; and article cards from Android Authority, XDA and SamMobile with their pictures, titles and summaries, three across."></p>

This is **version 6.1**. The [release notes](RELEASE.md) list what each version changed.

## What it does

- **Cards** with image, title, source, age and the first lines of the summary: beside the sidebar two to six, as many as fit, each the same width; without it, on a phone, a tablet or a narrower window, one to three across, filling the width. A card without an image keeps its text level with its neighbors. An article you opened stays, with a gray title and its image in faded black and white; while read articles are hidden, on the list you opened it from, until you go to another list or Refresh. The counts are of the unread ones from the last day, week or 30 days, as **Unread for** in Settings has it: an older one you haven't opened stays as it is, but no longer counts.
- **List**: the articles as rows instead, each with a small picture, its title and its source, to skim more at once, three cards wide at most; per browser, in Settings, or with the toggle beside the magnifier wherever two cards fit across.
- **Folders** in a sidebar on a wide screen, under **All**, with the **Saved** card below them (Favorites and your saved searches) and **Settings** at its foot, and under each folder its feeds, A to Z with their unread counts, which a chevron at its end shows or hides (no script: only a click on it changes that, the folder's name just goes to the folder, and a page starts with the feeds hidden, except a feed's own page, which shows its folder's so the feed you're reading is in view and the one chosen); on a phone, a tablet or a narrower window as tabs along the top, a line under the chosen one, which is brought to the middle of the row, as far as the row's ends allow; the last tab, **Saved**, opens a menu with what the Saved card has. A to Z, each with its unread count, and an address of its own, such as `/tech`. The app's icon, with the green **Courant** at the top of the sidebar, or leading the header without it, leads back to all of them. The heading of All or a folder says how many feeds it has.
- **One feed** at a time: tap the source name on a card, or a feed's name on the Feeds page, for its articles alone, at an address such as `/music/synthtopia`. Its heading says how many of them are unread, after its folder, the way back to it, where two cards fit across.
- **Favorites**: point at a card and click its heart to keep the article; **Favorites**, first in the **Saved** card, lists your favorites, kept past the 30 days until you take them out; it's green, as the hearts are, while you're there and under the pointer. On a touch screen, swipe a card to the left and tap the heart that comes into view, to keep the article or take a favorite out; a favorite shows its filled heart without a swipe, as a sign, except on Favorites, where every card is one. Removing a feed removes its favorites with it, as its form says. With the heart comes an **envelope**, left of it: it opens a new email in your mail app, with the article's title as the subject and its link as the text. The two show together, under the pointer or with the keyboard's focus on either; on a card with a picture they show over its top right corner, in white, as the top of the picture darkens; a favorite's heart stays there. On a touch screen the swipe brings the envelope too, beside the heart in the list and above it on a card, both on gray: the heart green, the envelope blue. The Feeds page exports them as an RSS file and imports one; see [Backups](#backups).
- **Search**: the magnifier at the top finds articles by the words of their title and summary, all of them, as the beginnings of words (`synth` finds Synthtopia), accents aside, or as a phrase in quotes; up to 20 words count. A minus right before a word or a phrase leaves out the articles that have it (`synth -review`, `synth -"drum machine"`), and `OR` in capitals between two takes either, so `moog OR korg sequencer -review` finds one of the first two, with the third, without the last; a search of only words to leave out finds nothing. It searches every folder, or one you choose, read articles too, newest first, with how many it found in the heading; its bar heads the results, under the header, staying in place as they scroll, and on a phone the tabs stay above it, none of them chosen, as the sidebar lights no row; tapped in a folder, it starts on that folder, and tapped again, it closes the search, back to the page it was opened on. Its address keeps the words, such as `/search?q=synth`.
- **Saved searches**: the bookmark at the end of the search box, after its clear button, keeps the words and the folder in the box in the **Saved** card under Favorites, A to Z, with a magnifier before its words and, for one limited to a folder, the folder's name at the end of its row, and goes to its page; filled, in blue, it lets the search go again, as a heart does a favorite. Its page, at an address such as `/search/helmond-eindhoven`, lists what it finds as the search does: all of it, read articles too, newest first, with how many it found in the heading, after the folder it searches, where it has one. It has the search box too, with its words and folder (on a phone under the tabs, Saved chosen), its bookmark filled: that lets it go, back to the search of the same words; new words or another folder search anew, also with the filled bookmark, which then keeps the saved search, and its lit magnifier closes it, back to the page you opened it on, as the search's does (from a link of your own, to its folder or All). Nothing is counted for a saved search on other pages, so keeping many costs nothing. A search whose folder goes searches every folder from then on; where the same words search every folder already, that one stays.
- **‹** and **›** (Newer and Older) page through the articles, with where you are, such as `61–120 of 1,784`; beside the sidebar, on a later page the header's arrow before the title goes to the page before too. Both take you back to the bottom of that page, where you went on.
- **Refresh** checks the working feeds of the folder you're in at once (a feed's folder on its page, the folder a search is in; every folder on All) and shows the result; its icon turns, in blue, from the press until then. While a check runs, the next press waits its turn, and the presses after it, for its folder or all of them, wait with it rather than queuing more.
- **The header's buttons**: Search and the Cards or List toggle (from two cards across) are one capsule; Refresh and, without the sidebar, Settings' gear are circles of their own. The open search stays lit inside its capsule.
- **Feeds** manages the subscriptions: add a feed by its address or just its site's, rename it, move it to another folder, change its address, check it now, remove it; rename folders (one goes by itself when its last feed leaves it), mark one as read (its older unread articles too, up to the newest article the page knew of, so later ones stay unread), or leave a busy one out of **All** to read it on its own (its own page still has every article); see which feeds have gone **quiet** (see [How it fetches](#how-it-fetches)); export and import OPML, and your favorites as RSS. A new install, with no feed yet, says so on All and points to Feeds. Without the sidebar, the ✕ at the top closes Feeds, back to Settings, and a feed's page, back to Feeds.
- **Settings** shows your totals (feeds, quiet ones when any are, unread articles in the window Unread for sets, including folders left out of All, the read ones of that window, and failing feeds when any are; while a feed is failing, Settings at the sidebar's foot says how many in red, orange in dark mode, and a phone's gear turns red), and while any fail, **Check failing feeds** checks them all again at once, on a phone too (**Checking…** until it's done), as does the icon at the end of Settings' row at the sidebar's foot, in the same red, under the pointer or the keyboard, leads to **Feeds** on wider screens, and has **View** (Cards or List), **Read articles** (Hide, the default, so every page but Favorites and Search, saved searches too, lists only the unread ones it counts, and the ones you opened from it, so going back you can still give one a heart, until you go to another list (folder, feed, All, Favorites or Search) or Refresh; or Show), **Unread for** (1 day, the default, 7 days or 30 days: how long an article you haven't opened counts as unread after it was published, and is listed while read ones are hidden; 30 days is every article Courant keeps), **Open articles** (New tab, the default: an article opens in a tab of its own and the list stays where it was, its title gray at once, the rest of the list as it is until its next page; or Same tab), **Images** (from Courant, with how many it keeps and their size, or from the sites; see [Image cache](#image-cache)), **Appearance** (System, Light or Dark), each kept per browser, and, beside the sidebar, **Logo**: an image of your own (PNG, JPEG, WebP or SVG, up to 2 MB) at the sidebar's foot, above Settings, the same in every browser, which each browser shows or hides for itself; Remove takes it away for all. **Security** (see [Signing in](#signing-in)) says how many browsers are signed in, signs this browser out, or every one, and changes the password. It goes back to the page it was opened from, also after a choice: its back arrow beside the sidebar, Settings at the sidebar's foot, the ✕ in its corner without the sidebar, or ⌃⌥, again. Each row of choices is one track with the chosen one as a pill on it, which moves to the one you pick, where the browser can do that between two pages; no script is involved.
- **Keyboard**: ⌃⌥ and a key on a Mac (Alt on Windows, Alt+Shift in Firefox): **H** home (All), **F** Favorites, **J** and **K** the previous and next list, in the sidebar's order (All, the folders, Favorites, the saved searches), **P** and **N** the newer and older page, **V** Cards or List, **S** Search (again: close it), **R** Refresh and **,** Settings (again: back where you were). They're the browser's own access keys, so no JavaScript, and none leaves a focus ring on the way; Settings lists them in that order, and the icons' tooltips show theirs. Tab's first stop, **Skip to content**, goes past the header and the sidebar to the page's own content.
- **Sign-in**: one password closes Courant to everyone who hasn't signed in with it, set on a setup page the first time with a code from its log; no script is involved. See [Signing in](#signing-in).
- **Backups**: after every change to your feeds, a dated OPML copy next to the database, on the drive before it takes its name, as the logo is.

## Requirements

- **Go 1.27.5** or newer, to build it. It has five dependencies, [gofeed], the pure-Go [SQLite driver], and Go's own [x/net] to read a page's feed links and share image, and [x/crypto] and [x/term] for the password, so it cross-compiles without a C compiler.
- A machine to run it on: anything Go builds for, or one that runs Docker (see [Docker](#docker)). Developed on a Mac and built for a **GL.iNet Flint 2** router (OpenWrt, arm64).
- **HTTPS with a certificate your devices trust**, to install it as an app (see [Certificate](#certificate)). Without one it serves plain HTTP, which works in a browser tab.
- To redraw the icons: macOS, for `Icon/render.swift`.

## Building

```bash
git clone https://github.com/Stouthart/Courant.git
cd Courant
go test ./...                                  # the unit tests
go build -o build.nosync/courant .             # for this machine
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o build.nosync/courant-linux-arm64 .
```

The second build is a static binary of about 17 MB for an arm64 Linux box such as the Flint 2. The web pages, styles and icons are built into the binary, and so is the time zone database, in every build, because OpenWrt has none.

`swift Icon/render.swift` draws the icons in `web/static`: the app's icon at 192, 512 and 1024 px, and Apple's touch icon, from `Icon/tile.svg`, whose symbol fills the tile as the Dock and a home screen show it whole; Android's maskable icon from `Icon/icon.svg`, which it crops; and the tab's from `Icon/favicon.svg`.

## Running

```bash
./courant -db courant.db -import feeds.opml       # once: your subscriptions, such as another reader's export
./courant -db courant.db -cert home.crt -key home.key
```

| Option     | Default                         | What                                                                             |
| ---------- | ------------------------------- | -------------------------------------------------------------------------------- |
| `-addr`    | `:8843`                         | Address and port to listen on                                                    |
| `-db`      | `courant.db`                    | The SQLite database, a file by whatever name; created if it isn't there          |
| `-password` | `password` next to the database | The file with the sign-in password's hash; see [Signing in](#signing-in)         |
| `-secure-cookies` | off                     | Set Secure on every cookie when behind an HTTPS reverse proxy                     |
| `-cert`    |                                 | TLS certificate (PEM); without it, plain HTTP                                    |
| `-key`     |                                 | TLS private key (PEM), with `-cert`                                              |
| `-import`  |                                 | Add the feeds in an OPML file, then exit; feeds already there are left as they are |
| `-delay`   | `30s`                           | Wait before the first check after a boot (the machine up under 5 minutes), so the clock can sync; a restart later on doesn't wait |
| `-backups` | `backups` next to the database  | Folder for the OPML backups                                                      |
| `-images`  | `5GB`                           | Most the [image cache](#image-cache) may take, such as `500MB` or `20GB`; `0` for none, so the images come from the sites |
| `-quiet`   | off                             | Log nothing once it's running; the start (with the setup code) and why it stopped still show |

It stops cleanly on Ctrl+C or `SIGTERM`, finishing requests for up to 5 seconds before the database closes; a feed check that's under way is dropped, and that feed is checked again after the next start.

Next to the database Courant keeps its `images` and `backups` folders, the `password` file and, once you upload one, the logo: `logo-<hash>.png` (or `.jpg`, `.webp`, `.svg`). A new logo is saved whole before it replaces the old one, and an SVG logo is served so that a script in it never runs.

Times show as how long ago (`5m`, `3h`, `2d`); only something older than a week shows a date, and the backups and the export carry one in their names. Those dates use the machine's time zone, or `TZ` when it's set, such as `TZ=Europe/Amsterdam`. On OpenWrt, set `TZ` in the startup script, from the router's own time zone: `uci get system.@system[0].zonename`, with any spaces as `_`.

## Certificate

Installing a web app needs HTTPS, and with HTTPS the browser needs a certificate it trusts. The simplest is a public one for a name of your own domain that resolves at home only, such as `courant.home.example.com`: Let's Encrypt issues it with a DNS challenge, so the name needs no public address, and every device trusts it without installing anything. One certificate for `*.home.example.com` covers every app at home; give each app its own name rather than one name with several ports, since browsers keep cookies per name, not per port.

A renewed certificate needs no restart: Courant reads it again by itself, within a minute, for the connections that come after; one it can't read, or a file that's missing for a moment, leaves the one before in place, the log says so, and it's tried again every minute until it reads. Keep the key **outside the repository**: `.gitignore` refuses `*.key` and `*.pem` as a second line of defense.

Over HTTPS, Courant tells the browser to keep to HTTPS for its name for a year (HSTS): an `http://` address you type goes to `https://` by itself. It holds for every port of that name, so keep anything that answers over plain HTTP off it, and a certificate error there can't be clicked past. An IP address is never kept to HTTPS.

## Signing in

Courant is behind one password. A new Courant, or one upgraded from 3.x, is **closed to everyone** until you choose it: at every start without a password it prints a **setup code** in its log, and its setup page asks for the code with the password, so whoever reaches the port first can't take it over. The log's second line is the link, `Open https://…/setup?token=…`; or open `/setup` and type the code. A password has 12 characters at least. The code is new at every start, and the setup page is there only until a password is set; then everything else needs a sign-in.

- **The password** is kept as an argon2id hash in the file `password` next to the database, readable by its owner alone (`-password` names another; keep it outside the repository). Courant reads the file again when it changes, so a new password counts at once and ends every sign-in made with the old one. If the file becomes unreadable, invalid or missing while Courant is running, protected requests fail instead of reopening setup. Restore a readable, valid file to recover without a restart.
- **A browser that signs in** keeps a cookie for up to 90 days, or until it has gone 30 unused (HttpOnly, SameSite Lax, and Secure over HTTPS); the database keeps only a hash of it. **Settings › Security** says how many browsers are signed in, signs this browser out, or every one, and changes the password.
- **Wrong passwords are slowed down:** three tries from an address cost nothing, then each doubles the wait, up to 15 minutes, and past 30 wrong tries in 10 minutes from all addresses together, the addresses that haven't signed in lately share one try every 20 seconds, the first to come taking it, while one that signed in within the last 30 days, of the last 32 to sign in since Courant started, still gets in. At most two passwords are checked at once, as a check takes 32 MB. Behind a proxy every try comes from the proxy's address, so they share their waits.
- **Forgotten it?** `./courant passwd` sets a new one from the machine Courant runs on (add `-db` with the database's path, or `-password`, if the file isn't in the folder you're in), and in Docker `docker exec -it courant /courant passwd`. Or delete the `password` file and restart: Courant is in setup again, with a new code in its log.
- **What stays open:** the style sheets, the icons and the manifest, nothing else. Article images served by Courant and your logo are marked private, so a shared cache in front of Courant doesn't keep them for anyone else. The favorites' RSS file and the OPML export need a sign-in too, so another reader can't fetch them by their address.
- **No script is involved:** the sign-in and the setup are plain forms, under the same policy as every page (`script-src 'none'`).

Over plain HTTP the password crosses the network as it is typed: use HTTPS (see [Certificate](#certificate)), or keep to your home network and VPN. If an HTTPS reverse proxy connects to Courant over plain HTTP, use `-secure-cookies` and keep the backend port private. Set HSTS at the proxy.

## Docker

An image of Courant for `linux/amd64`, `linux/arm64` and `linux/arm/v7` (a PC or a NAS, a Raspberry Pi on a 64-bit or a 32-bit system) is at `ghcr.io/stouthart/courant`, tagged by version (`6.1`), by major version (`6`) and `latest`. It holds the program alone, runs as a user without rights (65532), and keeps all it writes in the volume `/data`:

```sh
docker run -d --name courant -p 8843:8843 -v courant:/data ghcr.io/stouthart/courant
```

Then read its log for the setup code, `docker logs courant`, and open `http://<the machine>:8843`: it asks for the code and the password you choose (see [Signing in](#signing-in)). It is meant for your home network or a VPN, so publish the port there only: `-p 127.0.0.1:8843:8843` keeps it to the machine itself, for a proxy in front.

- **The options** of [Running](#running) go after the image's name, as in `docker run … ghcr.io/stouthart/courant -images 500MB`. The port inside stays 8843: to change it, change the first number of `-p`.
- **The data** is the database with its backups, the image cache, the logo and the password's hash, all in `/data`, and all readable by user 65532 alone: Courant makes its database and the files beside it so, and tightens the ones an older version left open. That is best effort: on a drive without modes, or files that aren't its own to change, the log says so at the start and Courant goes on, with the folder's own mode as the only protection. A volume Docker makes has the right owner and is for that user alone; a folder of your own needs `chown 65532:65532` first.
- **HTTPS**, which installing the app needs, is a proxy in front or Courant's own: mount a folder with the certificate and the key, readable by user 65532, and name them, as in `-v /path/to/certs:/certs:ro … ghcr.io/stouthart/courant -cert /certs/home.crt -key /certs/home.key` (see [Certificate](#certificate)).
- **The time zone** is UTC unless you give one: `-e TZ=Europe/Amsterdam`.
- **Your feeds** from another reader, once, before the first start: `docker run --rm -v courant:/data -v "$PWD":/in:ro ghcr.io/stouthart/courant -import /in/feeds.opml`.
- **Updating** is pulling the newer image and starting the container from it; the volume keeps everything. `:6` follows the 6.x versions (`:5` stays at 5.x), a full version such as `:6.1` stays where it is. From 3.x the first start is in setup: read the log for the code.

With Docker Compose:

```yaml
services:
  courant:
    image: ghcr.io/stouthart/courant:6
    restart: unless-stopped
    ports:
      - "8843:8843"
    volumes:
      - courant:/data
    environment:
      TZ: Europe/Amsterdam
volumes:
  courant:
```

`docker build -t courant .` in this repository builds the same image from the source, with BuildKit (buildx), which Docker on OpenWrt lacks: there, pull the image. A workflow builds the published ones on every version tag, and starts the image once before it publishes: it must answer, be closed until set up, take the setup code from its log, sign out and sign back in with the password, say its version, run as that user, finish a successful feed check over HTTPS, keep its database and the password's hash in the volume, readable by that user alone, stop cleanly within seconds, and let the same password in from a new container on that volume.

## Installing it on your devices

Open Courant's address and install it:

| Device       | Install the app                      |
| ------------ | ------------------------------------ |
| Android      | Edge: ⋯ › Add to phone › **Install** |
| iPhone, iPad | Share › **Add to Home Screen**       |
| Mac          | Safari: File › **Add to Dock**       |

Each browser keeps its own choices: View, Read articles, Unread for, Open articles, Images, Appearance, and whether the logo shows. The feeds, folders, favorites and the logo itself are Courant's, for every browser.

On Android 17, a browser needs permission to reach the home network: allow **Nearby devices** (or **Local network**) in Settings › Apps › the browser › Permissions. Without it the browser can't open Courant at all.

## How it fetches

- Every minute it checks the feeds that are due: eight at a time, and one at a time per site.
- Each feed has its own interval, from **15 minutes to 6 hours**, starting at 1 hour: halved when a check finds news, half as long again when it doesn't, plus up to 10 % so feeds don't all come due together. A check you ask for, with **Refresh** or **Check now**, can shorten it but never stretches it.
- It asks only for what changed (`If-None-Match`, `If-Modified-Since`), of the address that gave it those, skips a body that's the same as last time from the same address, and waits as long as `Retry-After`, `Cache-Control: max-age` or an RSS `<ttl>` asks, up to 6 hours (a day while a feed fails).
- A failing feed is retried later each time, up to once a day, and shows its error on the **Feeds** page, where its folder counts the failing feeds in red and opens by itself. **Refresh** leaves failing feeds alone, so it doesn't wait for their timeouts. When Courant's own internet is down (three sites or more in a row without any answer), the feeds that failed meanwhile are checked again as soon as a site answers, rather than after their backoff.
- A feed that answers but gave no new article for **60 days**, twice the 30 days Courant keeps articles, is **quiet**: its row on the **Feeds** page says "No new article for 60 days" in gray, its folder counts the quiet feeds in gray beside the failing ones, and Settings' Feeds card counts them too. It's for you to decide whether to remove it: Courant never does. A failing feed isn't called quiet (it has its error instead), and the window is always twice what Courant keeps, whatever that is. Courant notes the time of each check that added an article, not an article's own date, so a feed that posts old articles late still counts as alive. A feed starts counting when it's added, or when you change its address by hand; renaming or moving it to another folder keeps its clock. The feeds from before this was kept (3.2 and older) start counting at the upgrade, so the first ones show 60 days after it.
- A feed that moved for good (`301`, `308`) gets its new address saved, in the backup of the feeds too. **Add feed** saves the same way: where the feed moved for good, unless that address is over 2,000 bytes, else the address you gave, never one it's sent to for the moment. A feed that comes from another address than before, moved for good or redirected for the moment, is read whole from there, so the links and images it gives relative to its own address lead to the right place.
- One link is one article per feed: a feed that lists an article twice, or under a new ID (as BBC does), keeps one card, which takes the feed's latest title and summary, and the better image. An article the feed moves to a new link, under the same ID, keeps its card and takes the link, unless it's a favorite: that stays the article you kept, and takes only a new title or summary for its own link. Items that all carry one ID, as a feed that gives each the site's address, go by their links, each an article of its own.
- An article counts as unread for a day after it was published, or a week or 30 days, as each browser's **Unread for** has it; an older one stays unread, but no longer counts. Articles older than 30 days are deleted, unless they're favorites, and a feed keeps its newest 10,000 at most, besides its favorites, as of the next article it brings, so one that floods can't fill the drive. An article without a date, or with one still to come, is dated by the check that found it, and stays while its feed still offers it: deleted, it would come back as new. After an upgrade from 4.5 or older, each feed's first check reads it whole, to see what it offers.
- Images: the article's own picture before the feed's thumbnail, which is used only when nothing else is offered; of the sizes on offer (`srcset`, Media RSS widths), the one closest to 768 px from above; a Blogger image at 800 px. A new article whose feed offers no image gets the share image of its page (`og:image`, else `twitter:image`, read as a browser reads the page: quoted or not, and never one in a comment or a script): that page is read once, when the article arrives, its first 512 kB, where its head names the image.
- It never fetches from your own network: an address of the machine Courant runs on (its internet address too, when that's the router), of your devices (over IPv6 too, in the network of the machine's own addresses) or `localhost` is refused, also after a redirect, as is a reserved one or one that carries a home address inside (NAT64, 6to4); and a redirect doesn't hand on the address before it.
- What a feed sends is kept within bounds, so a broken one can't make every page long: a title of 300 characters at most, a feed's or a folder's name 100 (typed or imported too), a summary 400; a link or an image's address over 2,000 bytes is left out. A feed is read up to 4 MB, as parsing one takes many times its size in memory, and parsed one at a time; one that lists 10,000 articles or more isn't parsed at all, as empty ones by the hundred thousand would take the router's memory; a check takes its first 1,000 articles; **Add feed** still finds the feed a larger web page names, by its `<link rel="alternate">`, read as a browser reads the page: quoted or not, and never one in a comment or a script. Items that share one link are one article, with the text of the first the feed lists (its newest, in most feeds), and count once toward the 1,000. **Add feed** answers within a minute: when the new feed's first check takes longer, its page says so, and its articles come a moment later.

## Image cache

A card's image comes through Courant: the first time a browser asks for one, Courant fetches it from its site, keeps a copy in an `images` folder next to the database, and sends that once it's whole. From then on, any of your devices gets the copy. Your browser then asks no other site for anything, an `http://` image comes over HTTPS like the page, and each image crosses the internet once, but only the images someone looks at.

- **Images** in Settings chooses, per browser: **Courant**, the default, or **Sites**, which loads them from the sites, as before. The card shows how many images Courant keeps, their size, and the most they may take, in green while they're under it and the drive has room.
- It keeps JPEG, PNG, GIF, WebP and AVIF, by their first bytes, whatever the site calls them, up to 16 MB, as the site serves them; asking for AVIF and WebP first, it often gets those. Not SVG: it's a document, which can hold scripts.
- An image Courant can't fetch shows as the card's gray, 16:9 as any image: the browser is never sent to the site. It's tried again after a minute when the failure may pass (no answer, as while the network starts after a restart; a busy or failing site; an image cut off), or as late as the site asks, up to a day; after a day when the site has no such image, or sends what isn't one. **Sites** shows whatever the sites send it.
- One image is fetched once: the same picture on several cards, or on two devices at once, waits for the first request. Eight are fetched at a time, at most. A browser that scrolls past doesn't stop it.
- A copy is kept for 30 days; one asked for after that, such as an old favorite's, is fetched again. Courant deletes them once an hour.
- The copies take at most `-images`, 5 GB unless you say otherwise: some 28,000 images at the 180 kB they average, so 30 days of most reading. Past it, the oldest go, down to nine tenths of it; one of them asked for again is fetched again. `-images 0` turns the cache off: no Images card, and every device loads the images from the sites; copies already made stay in the folder.
- When the drive has less than 1 GB free, Courant still shows new images without writing them to the cache, until there's room again. Settings says so, and the log once, either way.
- A card's image is at `/img/<article>/<key>`: the article's number, and the key that names its copy, made from the image's address. So the browser keeps it for good, and nothing but an article's own image can be fetched through it.

## Backups

At every start and after every change to your feeds or folders, Courant writes the feed list as OPML to its backups folder, as `courant-YYYYMMDD-HHMMSS.mmm.opml`, unless nothing changed since the last one. It keeps the newest 30, and leaves any other file in the folder alone, such as an export saved there. They hold your feeds and folders, not what you've read, your favorites, your saved searches, or which folders are left out of All: OPML has no place for them. **Export** on the Feeds page downloads the same file; **Import** adds the feeds from one.

Your favorites have their own file, which Courant writes only when you ask: **Favorites** on the Feeds page, below OPML. **Export** downloads them as `courant-favorites-YYYY-MM-DD.rss`, an RSS feed any reader opens, each article with its title, link, date, summary and image address, the feed it came from, and when you made it a favorite. **Import** only adds: a favorite stays as it is, an article Courant has becomes a favorite with the text it has, and one that is gone, as any older than 30 days, comes back from the file, as read. One whose feed isn't in Courant is skipped and counted, so after losing the database, import the OPML first and the favorites after it. Importing a file twice adds nothing, and a file that isn't RSS is refused whole.

Either import takes a file of 2 MB at most, as a logo's, where a real file has kilobytes, and a larger one is refused; and one file brings 1,000 feeds or 2,000 favorites at most, or nothing of it comes in, as every feed added is fetched from then on. So an export larger than that can't be put back through the form as one file: with over 1,000 feeds, `-import` on the command line takes the OPML file whatever its size; for over 2,000 favorites there is no such way yet. Both files name your feeds by their full addresses. An address that carries a key, as a private feed's can, is in them too, so mind where you share or upload one.

## Notes

- **One password.** Courant is for one person, and one password closes it (see [Signing in](#signing-in)); there are no accounts. It is still meant for your home network and VPN, and plain HTTP shows the password as it is typed (see [Certificate](#certificate)). Its forms refuse what a browser sends them from another site's page, its pages run no scripts at all (`script-src 'none'`), and another site can't embed its pages, images or files either.
- Pages are compressed (gzip) and not kept in the browser's cache. Going back from an article shows it as read; going back from one list to another can show the list as you left it. While read articles are hidden, the ones you opened from that list stay until you go to another or Refresh (see Settings). The stylesheet is cached for good: its address changes with every build. The manifest and the icons it names are kept a day, then asked again, and only the ones a build changed come back whole. A page's first six images load at once, the others as they come into view.
- Articles open in your browser at the site itself. Courant sends sites no referrer.
- Build output and the database go to `build.nosync` and `data.nosync` folders, which iCloud Drive doesn't sync.

## Credits

The icons are Google's Material Icons `arrow_back`, `chevron_left`, `chevron_right`, `close`, `edit`, `expand_more`, `bookmark`, `bookmark_border`, `favorite`, `favorite_border`, `folder`, `grid_view`, `mail_outline`, `refresh`, `rss_feed`, `search`, `settings` and `view_list`, under the Apache License 2.0. Feeds are parsed by [gofeed] (MIT License), and a page's feed links and share image read by [x/net]'s HTML tokenizer (BSD 3-Clause License); the database is [SQLite] through the pure-Go [SQLite driver] (BSD 3-Clause License); the password is hashed with argon2id by [x/crypto] and read without echo by [x/term] (BSD 3-Clause License).

## License

Copyright (C) 2026 Stouthart. All rights reserved.

_The source code in this repository is free for personal use. However, it is NOT published under a software license. This implies - as stated in the [GitHub Docs] - that standard copyright law applies, meaning the owner retains all rights to the source code and no one may reproduce, distribute, or create derivative works from this work._

[gofeed]: https://github.com/mmcdole/gofeed
[SQLite]: https://sqlite.org
[SQLite driver]: https://gitlab.com/cznic/sqlite
[x/net]: https://pkg.go.dev/golang.org/x/net/html
[x/crypto]: https://pkg.go.dev/golang.org/x/crypto
[x/term]: https://pkg.go.dev/golang.org/x/term
[GitHub Docs]: https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/customizing-your-repository/licensing-a-repository
