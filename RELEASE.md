<!-- 3.0 - Copyright (C) 2026 Stouthart. All rights reserved. -->

# Release notes

Highlights per version, newest first.

## 3.0 - November 2026

- **Sidebar:** on a wide screen, the folders in a sidebar, with their unread counts, under Favourites and All, and Settings at its foot, with how many in red while a feed is failing. The header keeps the page's name, with how many feeds All or a folder has, and Search and Refresh, in one row. Phones, tablets and narrower windows keep the chips and the gear, with the app's icon leading their header as the way to All.
- **Cards of one width:** beside the sidebar two or three cards, each the same width and lined up with the header; without it, one to three across, filling the width.
- **List:** the articles as rows with a small picture, title and source, to skim more at once, per device: View in Settings, or the toggle beside the magnifier wherever two cards fit across (⌃⌥V).
- **Keyboard shortcuts** listed in Settings.
- **Settings remembers where you were:** its back arrow beside the sidebar, Settings at the sidebar's foot, a phone's lit gear and ⌃⌥, again go back to the page it was opened from, also after a choice there.
- **Counts that say what they count:** "12 feeds" in the heading of All and a folder, "8 unread" on a feed's page, "156 found" on a search.
- **The way back in the heading:** above a feed, its folder leads back to it.
- **A larger icon** in the Dock and on a home screen: the symbol fills the tile, as the other apps' do, also at the Mac's 1024 px.
- **Easier to tap and to see:** chips and the search bar 40px tall, as the icons; focus rings whole around the chips and inside the sidebar's card; the blue buttons (Add, Save, Manage feeds) darken under the pointer, keeping their white text readable.
- **Solid title bar** in Safari on a Mac, also as an app in the Dock, where the articles used to show through it.
- **Settings and Feeds** as wide as the cards, their cards 16px apart and 16px inside, as everywhere.
- **Sturdier:** over HTTPS the browser keeps to HTTPS for Courant's name (HSTS); stopping lets the requests still running finish before the database closes; `-cert` and `-key` must come together; the OPML export and backups read the feeds in one go, in a fixed order, and backups are readable by their owner alone; a link to an article opened from another site no longer marks it read; a feed's link must name a host; an article a feed moves to a new link, under the same guid, takes the link with its text; Refresh pressed again while a check runs joins the one waiting rather than queue another, and a press while a pass is checking a feed checks that feed again afterwards (a Check now under way counts as that check); the HTML parser is updated for two security fixes.

## 2.0 - November 2026

- **Image cache:** the cards' images come through Courant. The first time one is shown, Courant fetches it from its site and keeps a copy for 30 days, which every device gets from then on. Your browser asks no other site for anything, not even for an image Courant can't fetch, which then doesn't show; an `http://` image comes over HTTPS like the page, and an image crosses the internet once, only when someone looks at it. The copies take up to 5 GB (`-images`; the oldest go first past it, and `-images 0` turns the cache off), and when the drive has less than 1 GB free, new images still show without being written to the cache.
- **Images** in Settings: **Courant**, the default, or **Sites**, per device, with how many images Courant keeps, their size and the most they may take.
- **Read articles: Hide is the default.** Every setting now has its default as the left button: Hide, Courant, System.
- **Opened articles stay until you switch:** with read articles hidden, the ones you opened from a list stay on it, read, for a heart, until you go to another list (folder, feed, All, Favourites or Search) or Refresh, rather than for 15 minutes.
- **Settings' buttons** are all one width, a third of the row, as Appearance's three, so a pair no longer stretches across the card.
- **Sturdier:** checking an article's link, as link checkers and browser prefetches do, no longer marks it read, and a prefetch of another list no longer lets go of the articles you just opened. The list those are kept for takes a fixed few bytes in its cookie, however long its name.

## 1.5 - November 2026

- **Hide read articles keeps what you just read:** an article you open stays on the page you opened it from, marked read, so going back you can still give it a heart. The last ten opened from a page stay there, until 15 minutes after the last one you opened; Refresh, or opening one from another folder, feed or All, lets them go sooner. The counts stay those of the unread ones, and with Show nothing changes.
- **Faster first screen:** a page's first four images, a wide screen's first row or a tablet's first screen, load at once, where every image used to wait its turn as you scroll, so they show sooner; the others still load as they come into view.
- **Manage feeds** on Settings is a blue button, as **Add** is on Feeds.

## 1.4 - November 2026

- **Search count:** the search's heading shows how many articles it found, where other pages show their unread count.
- **Refresh per folder:** Refresh checks the feeds of the folder you're in, and every folder's on All and Favourites, so it's done sooner.
- **Hover:** under the pointer, a card's image dims a little, besides its blue edge. On the Feeds page a folder gets the blue edge too, and keeps it while open, with its name and arrow.
- **Narrow screens:** the folder above a feed in the heading gives way as **Courant** does, down to its first letter, rather than pushing a long name past the edge; the **›** stay.
- **A failing feed shows on every page:** while a feed is failing, the gear that leads to Settings turns red, orange in dark mode, and its label says how many; Settings counts them and leads on to Feeds.
- **Sturdier:** the spread that keeps feeds from coming due together only ever adds time, so an RSS `<ttl>` is never cut short, and a feed's next check counts from the end of the last one.

## 1.3 - November 2026

- **Search:** a magnifier beside Refresh and Settings opens a search bar in place of the chips, with the words and a folder (**All folders** to start, or the folder you were in); Enter searches. The magnifier shows as chosen meanwhile; a second tap closes the search, back to the page you opened it on. It finds articles by every word of their title and summary, as the beginnings of words (`synth` finds Synthtopia), accents aside (`een` finds één), or as a phrase in quotes; read articles and folders left out of All too, newest first, as cards with their hearts and the pager. The words and the folder stay in the address, so Back and a bookmark keep them.
- **Keyboard:** ⌃⌥ and a key on a Mac: **J** / **K** previous and next folder, **N** / **P** older and newer page, **A** All, **F** Favourites, **S** Search (again: close it), **R** Refresh, **,** Settings. Still no JavaScript: they're the browser's access keys. The icons' tooltips show them.
- **Narrow screens:** in the heading, **Courant** gives way first, down to **C…**, so the page's own name stays whole as long as it can.
- **Sturdier:** a search looks for its first 20 words and keeps its first 200 characters, so a very long one can't slow Courant down; a request that takes more than a minute to send is dropped. A feed is never checked sooner than its server asks, and its RSS `<ttl>` keeps holding while the feed is unchanged. **Mark as read** shows for a folder whose unread articles are all older than a day too. A feed or folder name without spaces wraps on the Feeds page, and a search with a NUL character is refused rather than failing.

## 1.2 - November 2026

- **Unread for a day:** the counts take the unread articles of the last 24 hours: the chips, the heading, the totals in Settings and the Feeds page. An older one you haven't opened stays unread and looks as it did, but no longer counts, so with some 1,400 articles a day the counts show what's new rather than piling up for 30 days. Nothing is marked read but by you: a new feed's older articles no longer arrive read.
- **Hide read articles** lists the same unread articles the counts count, those of the last 24 hours.
- **Mark as read:** each folder on the Feeds page has **Mark as read**, without a number, as it marks the older unread articles too, which the count leaves out. It marks a folder only.

## 1.1 - November 2026

- **Favourites:** point at a card and tap its heart to keep the article; the heart fills in green. The heart before **All** lists your favourites, which stay past the 30 days until you take them out. On a touch screen a favourite shows its heart, as a sign. After a tap the page comes back at that card, just below the header.
- **Hide read articles:** a **Read articles** card in Settings, Show or Hide, kept per device. Hidden, they leave All, the folders and the feeds, and the pager counts only the unread ones; an article you open is gone when you come back, and an empty page says **No unread articles.** However many are read, a page finds the unread ones at once. Favourites keeps showing them all.
- **Mark read on the Feeds page:** each folder there has **Mark N read**, up to the newest article the page knew of, so later ones stay unread. The **Mark all read** button and its switch in Settings are gone, which leaves room in the header.
- **Settings with totals:** a **Feeds** card shows how many feeds you follow, the unread articles, including folders left out of All, and the failing feeds in red when there are any. From two columns up it leads to **Feeds**, whose heading is now simply **Courant › Feeds**.
- **One article per link:** a feed that lists an article twice, or under a new ID as BBC does, keeps one card, which takes the latest title and summary, and the better image. Articles are kept 30 days rather than 60.
- **Faster:** on the router an article page takes about 14 ms rather than 40. Each kind of page has its own query, each feed keeps its own counts, and pages are compressed at the fastest level. A small folder, a single feed or Favourites no longer go through every article.
- **Landing below the header:** a folder, a feed or the OPML card that the Feeds page comes back to lands just below the header, also under a notch, rather than behind it.
- **A clearer tab icon:** the dot in the browser tab is a deeper green, readable on light and dark tab bars alike.
- **Sturdier:** the number of an article, a feed or a folder is never given to another one, so a page left open elsewhere, or a check under way, can't change a newer one. A feed that gives one article's ID to another updates only the article with its link. A later page left empty, as its articles were read or pruned meanwhile, goes to the first page. A page whose share image is empty gets the next one it offers. Import refuses a file that isn't OPML, and says so when no file was chosen or it's over 4 MB. A client that refuses gzip gets the page as it is. The heart on a card shows the keyboard's focus, and tells a screen reader which article it's for and whether it's a favourite.

## 1.0 - November 2026

The first release.

- **Reading:** RSS, Atom and JSON feeds as cards with image, title, source, age and summary, one to four columns, newest first, served as a web app to install, without any JavaScript. Folders as chips with their unread counts, each with its own address, and one feed at a time. An opened article stays, greyed. **Refresh**, **Mark all read**, off until turned on in Settings, and **Appearance**, kept per device.
- **Feeds:** add a feed by its address or its site's; rename, move, check and remove feeds; rename folders, or leave a busy one out of All. Export and import OPML, with a dated backup after every change.
- **Fetching:** each feed at its own pace, from 15 minutes to 6 hours, asking only for what changed; the best image the feed or the article's page offers; nothing fetched from the home network.
- **Self-hosted:** one binary of about 15 MB and one SQLite file, built for a small always-on box such as a home router, over HTTPS with a certificate authority of your own, limited to the home network's names and addresses.
