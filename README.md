# Attic

A game library for games that live packed away. Attic reads archives, installers, disc images and folders where they
are, works out what each one is, and unpacks a game to this computer only while you play it.

[![Attic in 45 seconds](docs/demo.webp)](docs/demo.mp4)

<sub>Every game, cover and store page in this video is made up. Click it for the full size video.</sub>

## What it does

- Reads zip, 7z, rar, tar, iso, installers and plain folders without unpacking them, also on a network drive.
- Turns names such as `fern_and_furnace_2.0.1_(64bit)_(60118)` into a title, a version and a system.
- Unpacks a game when you play it, packs it away when you are done, and keeps the saves and other files you changed.
- Shows the games on this computer next to their copies on the drive, and tells you when the drive has a newer version.
- Finds covers and descriptions on Steam, and lets you search GOG, itch.io and the Epic Games Store by hand.
- Marks the games that have saves on this computer, shows their save folders, and backs them up. A backup can be put back,
  and the saves it replaces are backed up first.
- Finds games by name, genre or tag, with the tags that Steam's players voted for.
- Has duplicates, an 18+ list, your own tags and details, ignored folders, and keyboard shortcuts (press `?`).
- Never writes to a library folder.

## Run

Take the file for your system from the newest release.

- Windows: open `Attic.exe`. Windows warns about an unknown publisher the first time, because the file is not signed.
- Linux and Steam Deck: `chmod +x attic-linux && ./attic-linux`
- Mac: unpack `Attic-mac.zip`, move Attic to Applications and open it. The app is not signed by Apple, so the first time
  you have to allow it in System Settings, under Privacy & Security. It opens in your browser.
- On Windows Attic opens its own window. It quits about three minutes after you close it. `-stay` keeps it running,
  and `-quiet` starts it without a window.

Its data (library, covers, kept saves, log) is in `%AppData%\Attic`, `~/.config/Attic` or `~/Library/Application Support/Attic`.
`-data <folder>` changes that.

Backups of saves go to `Attic Saves` in your user folder, unless you choose another place in Settings. Each game has its
own folder there, with one zip file for each backup. Attic never deletes one.

Where games keep their saves comes from the [Ludusavi list](https://github.com/mtkennerly/ludusavi-manifest), which is made
from [PCGamingWiki](https://www.pcgamingwiki.com). Attic downloads the whole list once a week. For a game that is not in it, Attic
looks for a folder with the game's title in the usual places, and you can choose the folder by hand.

## Updates

Attic asks GitHub for a newer release when it starts and shows a button when there is one. The new version takes the
place of the program file. While this repository is private, Attic needs a key that can read it: Settings explains how
to make one. It is kept in `github.key` beside the library.

## Build

Every push to `main`, except to this file and `docs`, runs `.github/workflows/build.yml`: it tests, builds and starts
Attic on Windows, Linux and Mac, and publishes a release when all three work. The version is `1.` and the number of the run.

By hand, without a version and so without updates:

    go test ./...
    GOOS=windows go build -trimpath -ldflags "-s -w -H windowsgui" -o Attic.exe .
    GOOS=linux go build -trimpath -ldflags "-s -w" -o attic-linux .

Some tests need `7z` and `rar` and are skipped without them.

## Where things are

| File | Job |
|---|---|
| `names.go` | folder name to title, version and platform |
| `classify.go` | file list to kind (ready game, installer, disc image), platforms and what to start |
| `archive.go` | reading zip, 7z, rar and tar without unpacking |
| `library.go` | scanning, telling a folder of several games from one game in pieces, and the saved library |
| `shelf.go` | unpacking, packing away, keeping changed files |
| `local.go` | games installed on this computer, version comparison, and duplicates |
| `play.go`, `sys_*.go` | starting games and following installers |
| `saves.go` | finding saves, backing them up and putting them back |
| `steam.go` | titles, covers and descriptions, found automatically |
| `stores.go` | GOG, itch.io and Epic Games, where the user searches and picks. itch.io needs a key, kept in `itch.key` beside the library |
| `update.go` | finding a newer release and taking its place |
| `ui/` | the page |

A new kind of game (ROMs, Switch, PS5) needs file rules in `classify.go` and `library.go`, and a way to start it in `play.go`.

When Attic learns to read releases better, raise `rules` in `library.go`: known releases are then read once more.
Starting a newer `Attic.exe` closes an older one that is still running, unless it is unpacking or playing.

## Limits

- Games that are cut into many zip files with another archive inside can't be unpacked.
- Password-protected archives, zip files split into `.z01` parts, and tar files with hard links can't be opened.
- Packing a game away keeps the saves in its own folder. Saves elsewhere, such as in Documents or AppData, stay where they are.
- Backups of saves are made when you ask for them, not on their own. Saves in the Windows registry are kept only from the key of the current user.
- Versions are compared with the library, not with the internet. Many installed games carry no version, so it may have to be typed in once.
- Only Inno Setup installers are told where to install. Others ask, and suggest their own folder.
- An installed game is linked only if its installer registers an install folder with Windows or puts the game in the folder Attic watches. Otherwise pick its program by hand.

`deflate64/` is adapted from the Go standard library and `ui/fonts` holds Barlow; each folder has its own license file.
