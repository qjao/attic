# Attic

A game library for games that live packed away. Attic reads archives, installers, disc images and
folders where they are, works out what each one is, and unpacks a game to a local drive only while you play it.

Attic never writes to a library folder. The folder for games on this computer is read too: what is installed there
shows up as playable, next to its copies in the library, with a version comparison. Any folder in either place can be ignored.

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

## Updates

Attic asks GitHub for a newer release when it starts and shows a button when there is one. The new version takes the
place of the program file. While this repository is private, Attic needs a key that can read it: Settings explains how
to make one. It is kept in `github.key` beside the library.

## Build

Every push to `main` runs `.github/workflows/build.yml`: it tests, builds and starts Attic on Windows, Linux and Mac, and
publishes a release when all three work. The version is `1.` and the number of the run.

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
- Saves that a game keeps outside its own folder, such as in Documents or AppData, are left where they are.
- Versions are compared with the library, not with the internet. Many installed games carry no version, so it may have to be typed in once.
- Only Inno Setup installers are told where to install. Others ask, and suggest their own folder.
- An installed game is linked only if its installer registers an install folder with Windows or puts the game in the folder Attic watches. Otherwise pick its program by hand.

`deflate64/` is adapted from the Go standard library and `ui/fonts` holds Barlow; each folder has its own license file.
