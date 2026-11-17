<!-- 1.2 - Copyright (C) 2026 Stouthart. All rights reserved. -->

# Release notes

Highlights per version, newest first.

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
