# plextui

A terminal client for the movies and shows on a Plex server: browse, filter,
and play them in mpv. It's [plexctl](https://github.com/ygelfand/plexctl)'s
TUI redone the way [amptui](https://github.com/tipii/amptui) works.

## Getting started

Needs [mpv](https://mpv.io/), and Go 1.26.8+ to build.

```bash
make install                 # to ~/.local/bin
plextui                      # press enter on "Sign in with Plex"
plextui --import-plexctl     # or take the server and token from ~/.plexctl.yaml
```

Signing in happens on plex.tv, in your browser; over SSH, open the link it
shows on any device. Then pick a server, your own or one shared with you.
plextui saves that server's token and all its addresses, and uses the best one
that answers: local, else remote, else Plex's relay. It moves between them by
itself when you leave home or come back. If none answers any more because the
server has moved, sign in again. You can also type a server and token in the
settings screen; then that address is the only one used.

To try it without a Plex server, run `go run ./internal/plextest/demo` and
start plextui in another terminal with the line it prints.

## Finding things

- `/` narrows the list as you type. Accents and word order don't matter.
- `f` opens the filters: watch state, genre, decade, rating, certificate and
  resolution. Counts show what each choice would leave. Choices within a group
  are "or"; groups combine as "and".
- `u` cycles all / unwatched / in progress. `F` clears every filter.
- `o` sorts. Pick the same field again to reverse it. Remembered per kind.
- `s` searches every library, episodes included.

Active filters are always shown in the heading, with "12 of 812".

## The local copy, and when it's trusted

Lists, filters, search and the home screen read one local copy per library.

- **Every launch** shows the copy at once and syncs it with the server.
- **While open**, it checks every minute for changed content, and syncs in
  full at least every 10 minutes, which picks up what was watched elsewhere.
- **Playing always asks the server first**, so the resume point is current.
  When playback stops, the item is read back from the server.
- **Marking something watched** shows only once the server has accepted it.
- **A failed or incomplete sync changes nothing.** The old copy stays.
- The bottom right corner always says how old the copy is, or `offline`.

Copies are kept per server and account, in `~/.cache/plextui`. `R` refetches
everything, including genres.

## Keys

`?` lists them all in the app.

| Key | Action |
| --- | --- |
| `enter` / `esc` | open or play / back |
| `tab`, `1`–`9` | home or library / go to a library |
| `v` | list or posters |
| `i` | cast, files, full plot |
| `w` | mark watched or unwatched |
| `P` | play the show's next episode |
| `t` | play the trailer |
| `space` `<` `>` | pause, back / forward 10s |
| `n` / `p` | next / previous episode |
| `S` | skip the intro or credits |
| `+` `-` `m` `x` | volume, mute, stop |
| `,` | settings |
| `ctrl+q` | quit |

In mpv's window its own keys apply, plus `n` or `>` for the next episode, `p`
or `<` for the previous one (so `space` pauses, not `p`), and `S` while there's
something to skip. Bindings in your `input.conf` win over these.

Intros and credits can be skipped where the server has found them, which needs
its owner to have Plex Pass. mpv says so when one starts. With `skip_intros =
"auto"` they're skipped without asking, except the end credits when no episode
follows. Go back into one to watch it after all.

## Configuration

`~/.config/plextui/config.toml`, editable from the settings screen.
`PLEXTUI_SERVER_URL` and `PLEXTUI_PLEX_TOKEN` override it.

| Key | Values |
| --- | --- |
| `server_url`, `plex_token` | required |
| `server_id`, `server_addresses`, `server_relays` | written by signing in; ignored if `server_url` isn't one of them |
| `home` | `home` (default) or `library` |
| `skip_intros` | `ask` (default), `auto` or `off`; credits too |
| `images`, `autoplay`, `report_playback` | `true` (default) or `false` |
| `audio_lang` | `original`, or codes in order, e.g. `fr,en` |
| `sub_lang` | codes in order, e.g. `fr,en` |
| `mpv_args` | extra mpv options, e.g. `--fs` |
| `sort_movie`, `sort_show` | e.g. `added:desc`; written by `o` |
| `view_movie`, `view_show` | `list` (default) or `grid`; written by `v` |

Plex doesn't say which language is the original. With `audio_lang = "original"`
plextui goes by a track marked as original (or titled "VO"), then by the
country the film or show is from, and otherwise leaves the file's default.
Subtitles in the language being spoken aren't shown, except forced ones.

Your own mpv config applies too. Posters use Kitty graphics where the terminal
has them, else [chafa](https://hpjansson.org/chafa/) if installed, else
half-blocks.

## Layout

```
cmd/plextui/        entrypoint
internal/plex/      Plex HTTP client and sign-in (hand-written, no SDK)
internal/library/   the local copy: sync, filters, sorting, search, home rows
internal/player/    mpv over its JSON IPC socket
internal/tui/       the interface
internal/config/    TOML and environment settings
internal/plextest/  a stand-in Plex server for tests and demos
```

## License

MIT
