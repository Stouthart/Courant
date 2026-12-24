<!-- 6.1 - Copyright (C) 2026 Stouthart. All rights reserved. -->

# Release notes

Highlights per version, newest first.

## 6.1 - December 2026

- **Back to the page before:** beside the sidebar, a later page of a list has an arrow before its title, to the page before, as ‹ at its foot has; both land at that page's foot, where you went on, not at its top.
- **Back shows what you opened:** going back from an article opened in the same tab shows it as read in every browser, also on a search and while read articles are shown, where a browser that keeps pages for Back showed the list as it was.
- **A heavy feed is stopped:** parsing a feed stops at its next read once Courant's memory has grown 128 MB, or after 10 seconds, and the feed shows the reason, as a feed made to be heavy could take gigabytes with less than 100 KB, or hold up every other feed's check for minutes.
- **A full drive:** an article opens also when it can't be marked read, and while nothing can be written the feeds aren't checked, where every due one was asked again each minute and its answer lost. An image the drive couldn't take is tried again after a minute rather than a day, and a start writes nothing to a database that has all it needs.
- **Saved searches:** a saved search opened from Settings closes back to that Settings page, and its way back, and going from one to the other and again no longer makes the address longer each time, which was refused after about 40 turns; the bookmark with only words to leave out keeps the way back to the page the search was opened on.
- **Add feed** says a site didn't answer, or couldn't be looked up, while the internet or its name server is down, where it said the address doesn't exist.
- **Feeds and pictures as a browser finds them:** a site's feed link, for **Add feed**, and an article page's share image are read as a browser reads the page: with quotes or without, and never from a comment or a script. A site that leaves the quotes out has its feed found, one that keeps an old feed link in a comment no longer offers it, and a new article gets the picture its page shows.
- **The sidebar shows where you are:** its chosen row scrolls into view where it would be below the fold or under Settings, as far as needed and no further.
- **Keyboard:** ⌃⌥H goes home, to All, in place of ⌃⌥A, and ⌃⌥F to Favorites from every page. A key no longer shows a focus ring on the sidebar's Settings, Favorites or Courant on its way, and Settings lists the keys by where they go first, then what the page does. Going back with Shift+Tab brings what has the focus clear of the header and the search bar, where it could be behind them.
- **Small fixes:** the folder tabs are 16px apart, where they were 20; a long folder name stays on one line in the folder box, cut off before its chevron, where it ran out of the box; Feeds fits a 320px screen in Safari; a saved search in the Saved menu lights up under the pointer, as its row in the sidebar does; a feed's name in Feeds takes a tap just above it too; and to a screen reader the sidebar's Folders and Saved are no headings above the page's own, and the setup page's hints belong to their fields.
- **Signing in while others guess:** past 30 wrong passwords in 10 minutes from all addresses together, an address that signed in within the last 30 days still gets in, and the others share one try every 20 seconds, where every try was stopped for a while.
- **No wait after a restart:** `-delay` waits only after a boot, the machine up under 5 minutes, so the clock can sync; a restart later on, as after an update, checks the feeds at once.
- **Lighter images:** over HTTP/2, as browsers use it with HTTPS, an image, an icon or the logo goes out with a kept buffer too, rather than a new one of 32 KB each.
- **Icons asked again, not sent again:** the manifest and the icons it names, which a browser keeps a day, come back whole only where a build changed them; the others are answered unchanged.
- **Building:** Go 1.27.5 or newer, and the container image is built with tools pinned by their digest as well as their tag, so a tag moved to other contents can't change what goes in.
- **Wording:** Settings says what each choice does more plainly, ending in "Applies to this browser only.", and its keys start with what they do, as "Open Settings; press again to go back". The Saved tab tells a screen reader it's the chosen one, Settings' back arrow names its key, and a folder that's gone "isn't there anymore".

## 6.0 - December 2026

- **Saved searches:** the bookmark at the end of the search box keeps a search, the words and folder in the box. Its page lists everything it finds, read articles too, newest first, as the search does, under the search box with its words and folder; the filled bookmark there lets it go again, or, with other words or another folder in the box by then, searches those and keeps it. One limited to a folder has the folder's name at the end of its row. Nothing is counted for them on other pages, so there's no limit to how many you keep.
- **Saved:** a new card at the bottom of the sidebar holds Favorites and the saved searches, and the Folders card now holds All and the folders. Without the sidebar, the heart's tab makes way for a last tab, Saved, which opens a menu with the same rows; on Favorites and a saved search, the heading says which. ⌃⌥J and K follow the sidebar's order: All, the folders, Favorites, then the saved searches.
- **Search bar over the results:** without the sidebar too, the search bar heads the results, under the header and its line, on the page's own ground, as beside the sidebar. It was part of the header there, frosted with it, with the header's line below it. The tabs now stay above it, none of them chosen, as the sidebar lights no row, where a search had none and a saved search had them.
- **Frosted sidebar:** the sidebar scrolls as a whole, its folders passing under its name and Settings, which stay, frosted as the header is.
- **The envelope before the heart:** on a card the envelope now comes left of the heart, and in the swipe above it on a card and left of it in the list, so the heart is at the end, where a favorite's stays.
- **One folder box everywhere:** the folder box, in the search bar and on Feeds, has its own chevron and rounded corners in every browser, where Safari drew its own double arrow and corners; on a phone the search bar's is as wide as the folder it shows, so the words get the rest of the line. Where the browser allows it, its list is a small card of rows under it, level with the first card, as the Saved menu is with what's under the tabs, with the chosen folder in blue, instead of the browser's own, which on a phone was far too big.
- **Shared spacing:** the header's row, a card's title, a note in a card and the sign-in card take the shared gap by name rather than 16px written out. Nothing on screen moves.

## 5.3 - December 2026

- **Unread for:** a new choice in Settings, per browser: an article you haven't opened counts as unread for 1 day, the default and as before, for 7 days or for 30 days, every article Courant keeps. The counts, Settings' totals and, while read articles are hidden, the lists go by it. Each feed keeps its count for all three, so a page still counts nothing; the first start after the upgrade counts them once.
- **Email an article:** an envelope right of the heart opens a new email with the article's title as the subject and its link as the text. The two show together under the pointer, or with the keyboard's focus on either; on a card with a picture they show over its top right corner, in white, as the top of the picture darkens. On a touch screen the swipe brings it with the heart, both on gray: the heart green, the envelope blue; a favorite's heart beside the source stays a sign, and a tap there opens the article.
- **Favorites stay what you kept:** a feed that gives a favorite's ID to another article no longer turns the favorite into that one, with its link; a new title or summary for the favorite's own link still comes.
- **One ID for every item:** a feed whose items all carry the same ID, as the site's address, has each as an article of its own, where only one was kept, taking the others' text in turn.
- **Backups leave your files alone:** a file of another name in the backups folder, such as an export saved there as `courant-YYYY-MM-DD.opml`, is no longer deleted as the oldest backup.
- **Bounds on a feed:** feeds are parsed one at a time, and one that lists 10,000 articles or more isn't parsed at all, as empty ones by the hundred thousand took up to 0.9 GB of memory. Each feed keeps its newest 10,000 articles, besides its favorites and the undated ones it still offers, from its next new article on, so one that floods can't fill the drive.
- **Your devices over IPv6:** an address in the IPv6 network of the machine Courant runs on, one of your devices, is refused as your own, where it passed as the internet's.
- **Quicker images:** an image, an icon or the logo goes out with the server's own buffer, rather than a new one of up to 32 KB each, and four reads at once keep their database connections, rather than opening two again.
- **Wording:** a message that gives a reason after a colon ends with a period too, Settings' keys say **Cards or List**, and the open search's button says **Close Search**.

## 5.2 - December 2026

- **Courant's name on a phone:** All, Favorites and a folder show Courant in green, with their count where it fits too, as the folder's tab says where you are. Feeds, Settings and a search show Courant before their own name, as `Courant › Settings`, where all of it fits, else their own name alone. A feed's page is as it was.

## 5.1 - December 2026

- **Container image:** a new volume's data folder is for Courant's user alone, as the files in it are. The image is built from exactly the tagged version, with nothing from the build machine but the program's sources, and before it's published it must stop cleanly and let the same password in from a new container on its volume.

## 5.0 - December 2026

- **Quicker pages:** a page takes 8 to 10% less time to make and half the memory, as the compressor and the page's buffer are kept for the next page.
- **Long addresses refused:** a request whose headers run past 16 KB is refused, where a page that repeats its address in its forms grew with it.
- **Undated articles stay read:** an article whose feed gives it no date, or one still to come, is dated by the check that found it. It now stays while its feed still offers it, where after 30 days it was deleted and came back as a new, unread article. Each feed's first check after the upgrade reads it whole, to see what it offers.
- **Add feed keeps your address:** a feed sent elsewhere for the moment, such as to a passing address with a token, is saved under the address you gave, as the checks do; one that moved for good under its new one, unless that's over 2,000 bytes.
- **One link, the newest text:** items of a feed that share one link, as episodes that all link to their show, are one article with the title and text of the first the feed lists, its newest in most feeds, where it took the oldest's; and they count once toward a check's 1,000 articles.
- **Feeds and folders:** a new folder typed in Add feed or on a feed's page goes again when the feed doesn't go there (one you follow already, or an address another feed has), and saving a feed removed in another tab goes to Feeds, not to an error. A card older than half a year shows its date with the year.
- **Bounds on a feed:** a feed is read up to 4 MB, as parsing a larger one could take the router's memory, and a check takes its first 1,000 articles; **Add feed** still finds the feed a larger web page names. An escaped `/static%2F…` address no longer passes the sign-in as a style sheet would (no page showed), and the logo form's way back stays on Courant.
- **Password managers:** the setup, the sign-in and Change password name the account Courant, in a hidden field, so a password manager keeps and fills the password under that name.
- **Cards and forms:** a bare address or another long word wraps in a card, where it pushed the text past its edge; placeholders are readable in Safari's light theme; List view's focus ring and the sidebar chevron's show whole; the search page's folder list takes half the bar on a phone, so its names fit; an error note is as large as the other notes; the heart takes a click 3px around it; on an iPhone or iPad the fields are 16px, so Safari no longer zooms in when one gets focus.

## 4.5 - December 2026

- **"In this browser":** Settings says where each choice is kept as it is: in this browser, as a cookie, so another browser on the same device keeps its own.
- **A smaller SVG logo:** an SVG logo goes compressed, as the pages do, and a download of it that's resumed gets the whole logo again rather than a broken one.

## 4.4 - December 2026

- **A quiet log, if you like:** with `-quiet`, Courant logs nothing once it's running: only the start (with the setup code on a first start) and why it stopped. The feed checks no longer fill a small system log, such as a router's.
- **Room above the buttons:** Change password, Add, a feed's Save and Remove sit 16px under the field above them, where they sat 12px close.

## 4.3 - December 2026

- **Feeds under their folders in the sidebar:** each folder with feeds in it has a chevron at its end that shows or hides them: its feeds, A to Z, with their unread counts, a size smaller and in gray, in green when chosen or under the pointer. The chevron is a checkbox of its own, so with no script only a click on it changes anything: the folder's name goes to the folder and opens or closes nothing. A page starts with the feeds hidden, except a feed's own page, which shows its folder's: the feed you're reading is in view, the chosen row, and its folder's row plain. Feeds in no folder have no row, as nothing is under All; a folder with no feeds has no chevron.
- **Images in green:** the size line of Settings' Images card is green while the copies are under their limit and the drive has room, and gray otherwise.
- **Notes go by themselves:** what an action says, such as "Feed added." or what went wrong, goes away after ten seconds, with no script. What stays: a result in its card (an import's, a changed password), errors on the sign-in and setup forms, and the lines that say how things are (a failing feed, a drive that's nearly full).
- **Same-origin referrers:** pages send `Referrer-Policy: same-origin`, so a form on a plain `http://` address, as the first start in Docker has, is no longer refused for coming from "null".
- **Wording:** "That folder isn't there any more; choose another."

## 4.2 - December 2026

- **Folders as tabs without the sidebar:** on a phone, a tablet or a narrower window the folders under the header are plain names now, the chosen one with a blue line under it (Favorites' heart and line green) and a gray line under the one you point at, so they no longer look like the header's buttons. The row starts right under the icons and ends on the header's line, so the header is 16px lower, and more folders fit across. With the sidebar, the folder names are regular rather than medium, as on the tabs.
- **Chosen folder in the middle in Safari too:** the chosen folder is brought to the middle of the row in Safari as well, where it stayed out of sight to the right, and the row scrolls freely from there. Still no script.

## 4.1 - December 2026

- **Every cookie Secure behind an HTTPS proxy:** `-secure-cookies` now sets Secure on the device's choices (Appearance, Read articles, Open articles, View, Images, the logo) and on the articles kept on show too, not only on the session cookie.
- **One voice in the messages:** the sign-in, setup and password messages and the log use contractions throughout ("That isn't the password.", "The two passwords aren't the same.", "Courant isn't set up yet.").

## 4.0 - December 2026

- **Sign-in:** Courant is behind a password of your own. A new Courant, or one upgraded from 3.x, is closed to everyone until you choose it, on a setup page that asks for the **setup code** Courant prints in its log each time it starts without a password, so whoever reaches the port first can't take it over. After that every page, form, image and export needs a sign-in; only the style sheets, the icons and the manifest are open. A browser stays signed in for up to 90 days, or until it has gone 30 unused. The password is an argon2id hash in a file next to the database, and a wrong one is slowed down: three free tries from an address, then a doubling wait up to 15 minutes. No script is involved: the sign-in and the setup are plain forms under the same policy as every page.
- **A capsule for the header's buttons:** Search and View (from two cards across) are one capsule; Refresh and the gear stay circles of their own. An open search keeps its blue ring inside the capsule.
- **Security in Settings:** how many browsers are signed in, Sign out and Sign out everywhere, and Change password (every other browser has to sign in again).
- **Forgotten the password:** `courant passwd` sets a new one from the machine Courant runs on, in Docker `docker exec -it courant /courant passwd`.
- **Behind an HTTPS proxy:** `-secure-cookies` sets Secure on the session cookie when a proxy speaks HTTPS to browsers and plain HTTP to Courant.
- **Sturdier:** a password file that is unreadable, invalid or gone while Courant runs closes it with an error instead of reopening setup. Only a restart without the file does that. Images and the logo are marked private for a shared cache in front. A new password or the setup lands on the Security card. The empty Search page has one search form, not two, with one autofocus: the same look, and valid HTML. Error pages of the sign-in are sent as HTML, uncached. The database and its write-ahead files are readable by their owner alone, as the password's file is, where they were open to every user of the machine: a new one is made so, and one from an older Courant is tightened at the start. That is best effort: where the drive or the file's owner doesn't allow it, the log says which file at the start and Courant goes on. A database named with a `?`, `#` or `%` is opened as named: SQLite read such a name as an address. `-db` always names a file: `:memory:` is a file of that name, not SQLite's database in memory, which an import filled and lost without a word, and an empty name is refused. A database that is a symbolic link is made private where it points, with its write-ahead files, which are made there and not beside the link. `courant passwd` takes `-db` and puts the file next to that database, as Courant does. Updated gofeed (1.7) and the SQLite driver (1.64); fifteen real feeds parse to the same articles as before.
- **Upgrading from 3.x:** the first start is closed until set up: read the log for the setup code. The favorites' RSS file and the OPML export now need a sign-in too. A folder named Login, Logout or Setup gets `-2` after its address, as the program's own addresses do.
- **Container image:** published as `4.0`, `4` and `latest`; `docker logs` shows the setup code. The workflow's test starts the image, finds it closed, sets it up with the code from its log, signs out and in again through the sign-in form, and only then reads a feed.

## 3.4 - December 2026

- **Favorites on a touch screen:** swipe a card to the left, in the Cards or the List view, and a heart comes into view beside it: tap it to keep the article, or to take a favorite out. The card settles closed or on the heart, and a swipe past either end stays in the card rather than turning the browser's page. A favorite shows its filled heart without a swipe, except on Favorites, where every card is one. No script is involved.
- **Alignment:** beside the sidebar the page starts as close below the header as it does without it, with the sidebar's **Folders** level with it, and in dark mode the app's icon sits 1px lower beside its name.

## 3.3 - December 2026

- **Quiet feeds:** a feed that answers but gave no new article for 60 days, twice the 30 days Courant keeps articles, is called quiet. Its row on the Feeds page says "No new article for 60 days" in gray, its folder counts the quiet feeds in gray, and Settings' Feeds card counts them too, so you can remove what's gone silent. A failing feed keeps its red error instead, and Courant never removes a feed itself. The window is always twice the time Courant keeps articles: change one and the other follows. A feed counts from the check that last added an article, not from the date the article gives itself, and from the day it's added; the feeds you have now count from the upgrade, so the first ones show 60 days after it.
- **Sturdier:** changing a feed's address by hand starts its quiet clock anew. A temporary redirect that becomes permanent has its new address saved and backed up even when the feed answers "not changed." An image's size choices keep the larger choice after one with no size named. Long names or addresses in Add feed's choices end in an ellipsis instead of widening the page.
- **Chosen folder in the middle:** without the sidebar, the chip of the folder you opened scrolls itself to the middle of its row, with its neighbors on both sides, as far as the row's ends allow, in a browser that supports it, as Edge does, rather than waiting past the end of the row. Elsewhere the row starts at the left, as before.
- **A first feed:** with no feed at all, All says "No feeds yet." and points to the Feeds page, where one is added or an OPML file imported, instead of "No unread articles." Once there is a feed, the empty list reads as before.
- **Container image:** Courant is published as an image for `linux/amd64`, `linux/arm64` and `linux/arm/v7` at `ghcr.io/stouthart/courant`, as `3.3`, `3` and `latest`, built from the Dockerfile in this repository by a workflow on each version tag. It is the program alone, run as a user without rights, with its data in the volume `/data`; before it is published the workflow starts it once and has it finish a successful feed check over HTTPS. See Docker in the README.

## 3.2 - November 2026

- **Favorites as a file:** the Feeds page has **Favorites** below OPML. **Export** downloads your favorites as an RSS file, which any reader opens: each article with the feed it came from and when you made it a favorite. **Import** puts them back without touching what's there: a favorite stays as it is, an article Courant has becomes one, and one older than 30 days comes back from the file, as read. A favorite whose feed isn't in Courant is skipped and counted, so import the OPML first.
- **Search operators:** a minus right before a word or a quoted phrase leaves out the articles that have it, and `OR` in capitals between two takes either: `moog OR korg sequencer -review`. Everything else works as before.
- **Open articles:** an article opens in a new tab, so the list stays where it was; Settings can have it open in the same tab, on this device.
- **Settings' choices:** each row of choices is one track, the chosen one a pill on it, which moves to a new choice in a moment, still without a script. Beside the sidebar, which has the version at its foot, Settings' last line has the copyright alone.
- **Imports kept small:** an OPML or a favorites file may be 2 MB (OPML's was 4), and bring 1,000 feeds or 2,000 favorites at most; a larger file is refused, and nothing of it comes in. What an import did shows in its own card, where the page comes back to, and each Export and Import has a name of its own for a screen reader. Both exports download as a plain file.
- **Sturdier:** the time zones are in every build, whatever its flags, so times can't fall back to UTC unnoticed; a feed's Remove says its favorites go with it; a logo too large says so however large it is; and an import's own failure is told apart from a file that isn't what it should be. A feed that comes from another address than before, moved for good or redirected for the moment, is read whole from there, so the links and images it gives relative to its own address lead to the right place; a feed that moved for good has its new address in the backup of the feeds too. **Refresh** leaves a failing feed alone also when that feed has just come due. An OPML import comes in whole or not at all, and makes no folder for feeds you already have.
- **Check failing feeds from the sidebar:** while a feed fails, Settings' row at the sidebar's foot has an icon at its end, in the red of the count beside it, under the pointer or the keyboard and always on a touch screen: it checks the failing feeds again at once and comes back to the page you were on.
- **A line under the header:** the header has a bottom line, a shade off the sidebar's color so it shows on the page: darker in light mode, lighter in dark mode.

## 3.1 - November 2026

- **Look and feel:** calmer and lighter. No lines frame the page: the sidebar and the header are set apart by their grounds, and the cards by theirs, without an edge of their own; the sidebar's folders keep theirs. In the List view and in a folder on the Feeds page, the page's ground shows between the rows rather than a line. Under the pointer a card's title turns blue, as a folder's name does, rather than its edge, and an open folder on the Feeds page has its name in blue. Folders in the sidebar, every card's title in Settings and Feeds and the folders' names on the Feeds page are as large as the rows, Folders in the quieter gray and starting where the folders' pictures do. The logo stands two gaps from the folders and from Settings. Fields are filled gray without an edge, as the buttons. The search's folder dropdown is as wide as a card and a card's gap from the words, so over three cards it stands over the last. Favorites, in the sidebar and as a chip, is green while you're there and under the pointer, as the hearts are, its heart an outline. What changes under the pointer changes a little quicker, and all alike. On a touch screen nothing flashes under a tap any more. Every setting says what it does in a line, worded alike, and the version below the Settings cards is as small as the sidebar's.
- **US English:** Favorites, and US spelling throughout; a date shows month first, as Nov 24. The Favorites page is at `/favorites`, and the old `/favourites` leads there, so a bookmark or a page still open keeps working, its hearts included. At its first start Courant renames the favorites in its database, keeping every one.
- **Wide screens:** beside the sidebar up to six cards across, where three were the most, with the header as wide. A page's first six images load at once, a full first row on the widest screens. The List view, Settings and Feeds stay three cards wide, centered: they read better narrower.
- **After an outage:** when Courant's own internet is down, the feeds that fail meanwhile are checked again as soon as a site answers again, rather than after their backoff. In Settings, while feeds fail, **Check failing feeds** checks them all again at once, on a phone too.
- **Images that fail** show as the card's gray, 16:9 as any image, rather than as a broken one, and are tried again after a minute when the failure may pass, as while the network starts after a restart, rather than a day later.
- **Read articles counted:** Settings' Feeds card says how many articles of the last 24 hours you've read, beside the unread ones.
- **Search beside the sidebar:** its bar heads the results, as wide as they are, and stays in place as they scroll, so the header keeps one row.
- **Safari's tab** shows Courant's icon, which Safari looks for at `/favicon.ico`.
- **A ✕ to close:** without the sidebar, Settings, Feeds and a feed's page close with a round ✕ at the top, back to where they were opened from; the gear is on the pages with articles. ⌃⌥, opens Settings from Feeds too, as from any page, and again goes back to Feeds, its folder still open.
- **Logo:** an image of your own at the foot of the sidebar, above Settings, the same on every device. Settings' Logo card, beside the sidebar, uploads a PNG, JPEG, WebP or SVG of up to 2 MB, or removes it, for every device, and shows or hides it on the device you're on. It's kept next to the database, a new one saved whole before it replaces the one before; a newer copy that's cut short, or whose parts don't add up, never takes the place of the logo before it, Remove leaves no copy that could come back, and an SVG can't run scripts.
- **Skip to content:** Tab's first stop, a blue pill over the header while it has the focus, goes past the header and the sidebar to the articles, or the page's own content.
- **Refresh shows it's working:** its icon turns, in blue, from the press until the result shows, without a script, as everything in Courant. Favorites, which lists what you kept, has no Refresh. Refresh comes first among the header's icons, before the magnifier.
- **Settings:** View comes before Read articles.
- **Fades for every device:** the short fades and the turning chevron show also on a device set to reduce motion.
- **A faster refresh:** eight feeds are checked at once, where it was four, so Refresh and the check every minute are done sooner; a site still gets one request at a time.
- **Sturdier:** a form other than an upload may send 64 KB at most, and one that isn't well-formed is refused rather than read in part; an OPML file with more after its end is refused whole, before a single feed goes in; and a Remove that fails says so as a Remove. A feed, or a page Courant reads, can't lead to the router's own internet address either, and a redirect doesn't hand on the address before it, nor to a reserved address or one that carries a home address inside. A renewed certificate is read without a restart. What a feed sends is kept within bounds: a title, a name, a link and an image's address each have a most, so a broken feed can't make every page megabytes long. Add feed answers within a minute also when the feed's first check is slow; a page read for its share image is read to its head only; the logo and the backups are on the drive before they take their names; and other sites can't embed Courant's pages or files.

## 3.0 - November 2026

- **Sidebar:** on a wide screen, the folders in a sidebar, with their unread counts, under Favorites and All, and Settings at its foot, with how many in red while a feed is failing. The header keeps the page's name, with how many feeds All or a folder has, and Search and Refresh, in one row. Phones, tablets and narrower windows keep the chips and the gear, with the app's icon leading their header as the way to All.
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
- **Opened articles stay until you switch:** with read articles hidden, the ones you opened from a list stay on it, read, for a heart, until you go to another list (folder, feed, All, Favorites or Search) or Refresh, rather than for 15 minutes.
- **Settings' buttons** are all one width, a third of the row, as Appearance's three, so a pair no longer stretches across the card.
- **Sturdier:** checking an article's link, as link checkers and browser prefetches do, no longer marks it read, and a prefetch of another list no longer lets go of the articles you just opened. The list those are kept for takes a fixed few bytes in its cookie, however long its name.

## 1.5 - November 2026

- **Hide read articles keeps what you just read:** an article you open stays on the page you opened it from, marked read, so going back you can still give it a heart. The last ten opened from a page stay there, until 15 minutes after the last one you opened; Refresh, or opening one from another folder, feed or All, lets them go sooner. The counts stay those of the unread ones, and with Show nothing changes.
- **Faster first screen:** a page's first four images, a wide screen's first row or a tablet's first screen, load at once, where every image used to wait its turn as you scroll, so they show sooner; the others still load as they come into view.
- **Manage feeds** on Settings is a blue button, as **Add** is on Feeds.

## 1.4 - November 2026

- **Search count:** the search's heading shows how many articles it found, where other pages show their unread count.
- **Refresh per folder:** Refresh checks the feeds of the folder you're in, and every folder's on All and Favorites, so it's done sooner.
- **Hover:** under the pointer, a card's image dims a little, besides its blue edge. On the Feeds page a folder gets the blue edge too, and keeps it while open, with its name and arrow.
- **Narrow screens:** the folder above a feed in the heading gives way as **Courant** does, down to its first letter, rather than pushing a long name past the edge; the **›** stay.
- **A failing feed shows on every page:** while a feed is failing, the gear that leads to Settings turns red, orange in dark mode, and its label says how many; Settings counts them and leads on to Feeds.
- **Sturdier:** the spread that keeps feeds from coming due together only ever adds time, so an RSS `<ttl>` is never cut short, and a feed's next check counts from the end of the last one.

## 1.3 - November 2026

- **Search:** a magnifier beside Refresh and Settings opens a search bar in place of the chips, with the words and a folder (**All folders** to start, or the folder you were in); Enter searches. The magnifier shows as chosen meanwhile; a second tap closes the search, back to the page you opened it on. It finds articles by every word of their title and summary, as the beginnings of words (`synth` finds Synthtopia), accents aside (`een` finds één), or as a phrase in quotes; read articles and folders left out of All too, newest first, as cards with their hearts and the pager. The words and the folder stay in the address, so Back and a bookmark keep them.
- **Keyboard:** ⌃⌥ and a key on a Mac: **J** / **K** previous and next folder, **N** / **P** older and newer page, **A** All, **F** Favorites, **S** Search (again: close it), **R** Refresh, **,** Settings. Still no JavaScript: they're the browser's access keys. The icons' tooltips show them.
- **Narrow screens:** in the heading, **Courant** gives way first, down to **C…**, so the page's own name stays whole as long as it can.
- **Sturdier:** a search looks for its first 20 words and keeps its first 200 characters, so a very long one can't slow Courant down; a request that takes more than a minute to send is dropped. A feed is never checked sooner than its server asks, and its RSS `<ttl>` keeps holding while the feed is unchanged. **Mark as read** shows for a folder whose unread articles are all older than a day too. A feed or folder name without spaces wraps on the Feeds page, and a search with a NUL character is refused rather than failing.

## 1.2 - November 2026

- **Unread for a day:** the counts take the unread articles of the last 24 hours: the chips, the heading, the totals in Settings and the Feeds page. An older one you haven't opened stays unread and looks as it did, but no longer counts, so with some 1,400 articles a day the counts show what's new rather than piling up for 30 days. Nothing is marked read but by you: a new feed's older articles no longer arrive read.
- **Hide read articles** lists the same unread articles the counts count, those of the last 24 hours.
- **Mark as read:** each folder on the Feeds page has **Mark as read**, without a number, as it marks the older unread articles too, which the count leaves out. It marks a folder only.

## 1.1 - November 2026

- **Favorites:** point at a card and click its heart to keep the article; the heart fills in green. The heart before **All** lists your favorites, which stay past the 30 days until you take them out. On a touch screen a favorite shows its heart, as a sign. After a tap the page comes back at that card, just below the header.
- **Hide read articles:** a **Read articles** card in Settings, Show or Hide, kept per device. Hidden, they leave All, the folders and the feeds, and the pager counts only the unread ones; an article you open is gone when you come back, and an empty page says **No unread articles.** However many are read, a page finds the unread ones at once. Favorites keeps showing them all.
- **Mark read on the Feeds page:** each folder there has **Mark N read**, up to the newest article the page knew of, so later ones stay unread. The **Mark all read** button and its switch in Settings are gone, which leaves room in the header.
- **Settings with totals:** a **Feeds** card shows how many feeds you follow, the unread articles, including folders left out of All, and the failing feeds in red when there are any. From two columns up it leads to **Feeds**, whose heading is now simply **Courant › Feeds**.
- **One article per link:** a feed that lists an article twice, or under a new ID as BBC does, keeps one card, which takes the latest title and summary, and the better image. Articles are kept 30 days rather than 60.
- **Faster:** on the router an article page takes about 14 ms rather than 40. Each kind of page has its own query, each feed keeps its own counts, and pages are compressed at the fastest level. A small folder, a single feed or Favorites no longer go through every article.
- **Landing below the header:** a folder, a feed or the OPML card that the Feeds page comes back to lands just below the header, also under a notch, rather than behind it.
- **A clearer tab icon:** the dot in the browser tab is a deeper green, readable on light and dark tab bars alike.
- **Sturdier:** the number of an article, a feed or a folder is never given to another one, so a page left open elsewhere, or a check under way, can't change a newer one. A feed that gives one article's ID to another updates only the article with its link. A later page left empty, as its articles were read or pruned meanwhile, goes to the first page. A page whose share image is empty gets the next one it offers. Import refuses a file that isn't OPML, and says so when no file was chosen or it's over 4 MB. A client that refuses gzip gets the page as it is. The heart on a card shows the keyboard's focus, and tells a screen reader which article it's for and whether it's a favorite.

## 1.0 - November 2026

The first release.

- **Reading:** RSS, Atom and JSON feeds as cards with image, title, source, age and summary, one to four columns, newest first, served as a web app to install, without any JavaScript. Folders as chips with their unread counts, each with its own address, and one feed at a time. An opened article stays, grayed. **Refresh**, **Mark all read**, off until turned on in Settings, and **Appearance**, kept per device.
- **Feeds:** add a feed by its address or its site's; rename, move, check and remove feeds; rename folders, or leave a busy one out of All. Export and import OPML, with a dated backup after every change.
- **Fetching:** each feed at its own pace, from 15 minutes to 6 hours, asking only for what changed; the best image the feed or the article's page offers; nothing fetched from the home network.
- **Self-hosted:** one binary of about 15 MB and one SQLite file, built for a small always-on box such as a home router, over HTTPS with a certificate authority of your own, limited to the home network's names and addresses.
