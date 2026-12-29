# WordPress for olamundo.pl

WordPress runs all the time on the server `one` in the home network:
**https://olamundo.\<lab domain\>** (write in `/wp-admin`). Nothing needs to be started.
Saving, previewing and publishing are buttons in the panel: **https://panel.\<lab domain\>**.
The lab domain is `PROXY_DOMAIN` in `wordpress/.env` on `one` (the owner gives out the exact
addresses; they are not in this public repo). In front of WordPress, the panel and the preview
stands the lab's HTTPS server (Caddy, with a real certificate), described in the owner's notes.
The addresses work only from devices the firewall lets through, in the home network.

The backup is a snapshot in Cloudflare R2 (restic), made by "Zapisz teraz" (save now) and by
"Wyślij na olamundo.pl" (publish). There is no automatic backup. If `one` dies, whatever was
written since the last save is lost.

The Mac is used as a fallback or for convenience (section "Working on the Mac"). Write in one
place only, never in two at once.

Run the `make` commands in the root of the repo. The computer needs Docker, `git` and `make`;
everything else runs in the tools container (`tools/`).

## The panel (buttons)

The panel is in Polish:

- **Zapisz teraz** (save now): backup to R2 (same as `make snapshot`).
- **Pokaż, jak będzie wyglądać** (show what it will look like): a copy of the site made from the
  current WordPress, with a preview at https://podglad.\<lab domain\> (same as `make crawl` +
  `make serve`).
- **Wyślij na olamundo.pl** (send to olamundo.pl): backup, copy of the site, preview on Pages and
  olamundo.pl in one go (`make snapshot`, `crawl`, `publish`, `release`), without stopping to
  look at the preview on Pages.

The panel does one thing at a time. Steps have time limits, e.g. backup 15 min, copy of the site
12 min: a step that hangs is stopped with a message. "Kopiuj logi" (copy logs) copies the whole
log of the last action (to send to the administrator). When WordPress is off, the panel shows no
buttons, only "Daj znać administratorowi" (tell the administrator).

The panel has no login: anyone who can reach it can publish to olamundo.pl. Access is limited by
the firewall in the home network (chosen devices only).

On `one` the panel is the systemd service `olamundo-panel`, built with `make panel-build` (the
program `olamundo-panel` in the root of the repo, not in git; after `git pull` build it again and
restart the service). Its installation on `one` is described in the owner's notes (outside this
repo). The Mac doesn't need the panel.

## A new computer (`one`, or the Mac as a fallback)

1. Docker (about 3 GB free on its disk: images and WordPress data) and a clone of this repo
   (`git clone https://github.com/blunext/mirrola.git`).
2. `wordpress/.env`, based on `.env.example`. The values (DB passwords, salts, restic password,
   R2 token) are in the owner's password manager; without the restic password the snapshots
   can't be read. Only four differ between computers:

   | | `one` | Mac |
   |---|---|---|
   | `PROXY_DOMAIN` (WordPress at `https://olamundo.<PROXY_DOMAIN>`) | lab domain | empty |
   | `WP_HOST` (without `PROXY_DOMAIN` the address is `http://<WP_HOST>:8000`) | `olamundo.home.arpa` | `localhost` (or empty) |
   | `WP_BIND` (where the ports listen) | `127.0.0.1` (from the network only through HTTPS) | `127.0.0.1` (or empty) |
   | `PUBLISHER` (signs the publishing commits) | `one` | `mac` |

   Set `WP_HOST` and `PROXY_DOMAIN` only in `.env`, not on the command line: the tools container
   reads `.env` itself, so a shell variable would disagree with it. With `PROXY_DOMAIN` the copy
   of the site (`make crawl`, `make check`, "Pokaż", "Wyślij") goes through the HTTPS server on
   this computer and doesn't work without it (then work on the Mac instead).
3. The deploy key for the site repo (only for publishing): **one key shared by the Mac and
   `one`**, in the password manager. Don't generate a new one. Put both files in
   `wordpress/deploy/`: `olamundo_deploy_key` and `olamundo_deploy_key.pub`.
   - **`one` (Linux): no `chmod`.** The tools container (uid 33) must be able to read the key
     and write to `.check/` (group 33); the preparation script from the owner's notes sets the
     permissions (run it after adding the files). `chmod 600` would cut the container off from
     the key and "Wyślij" would stop working.
   - **Mac:**
     ```bash
     cd wordpress && mkdir -p deploy && chmod 700 deploy
     # add both files, then:
     chmod 600 deploy/olamundo_deploy_key
     ```
4. `make start` (the first time it downloads about 570 MB from R2). The snapshot gets this
   computer's address (`wp search-replace`); `make start` stops if the old address would remain
   in the database.

## Working on the Mac (fallback or convenience)

Nobody ever writes in two places at once, so `one` stays on. The rule: **whoever finishes saves
to R2; the other side runs `make start` before working** (always the latest snapshot).

1. **`one` → Mac:** "Zapisz teraz" on `one` (if it works), then `make start` on the Mac
   (latest snapshot from R2 → http://localhost:8000).
2. Work and publish with `make` (sections below), and finish with `make stop`, answering "t"
   (yes: save to R2).
3. **Mac → `one`: right away**, on `one`: `cd ~/mirrola && make start` (latest snapshot, i.e. the
   changes from the Mac).

**Traps:** `make start` replaces WordPress with the latest snapshot. Between steps 2 and 3 `one`
shows the old version: writing there or "Wyślij" at that time means the old site on olamundo.pl
and a snapshot in R2 newer than the work from the Mac. And whatever was written on `one` without
"Zapisz teraz" is missed by `make start` on the Mac, and deleted by the later `make start` on
`one`.

## Commands (owner)

```bash
make start      # latest snapshot from R2 → WordPress at this computer's address; deletes
                # unsaved changes (on one only when rebuilding it, after work on the Mac
                # and after a change of MariaDB's major version)
make snapshot   # save to R2 (MSG="..." → tag)
make stop       # asks whether to save to R2 (t = yes, n = no), then stops WordPress (it
                # doesn't come back after a reboot; on one the authors lose it until make start)
```

## Changing MariaDB's major version

A new major version (e.g. 11 → 12) gets a new, empty volume in `docker-compose.yml`
(`db_data_<version>`), which only `make start` fills. The order on every computer:

1. "Zapisz teraz" or `make snapshot`, **before** `git pull` (if there are unsaved changes here).
2. `git pull`
3. `make start`

The old volume stays as the way back.

## Publishing

```bash
make crawl      # copy of the site from WordPress into the site repo (volume "site")
make serve      # preview at http://<WP_HOST>:8081 (Ctrl-C stops it)
make publish    # preview on Pages: https://development.olamundo-3xg.pages.dev
make release    # olamundo.pl
```

After every change of plugins, WordPress or PHP: `make check` (report in `.check/report.txt`).

## WP-CLI

```bash
cd wordpress && docker compose run --rm --entrypoint wp tools --path=/data/public_html <command>
```

The WordPress files are read-only here; the database is writable. Change addresses in the
database with `wp search-replace` (it understands serialized PHP data), never with `sed` on a dump.

In the git history: the first import from the old hosting (`sync-from-host.sh`, an older version
of this README; commit e01a86f and earlier) and the per-computer panel (Docker Desktop, Windows,
"Zacznij/Zakończ pracę"; before commit 7621275).
