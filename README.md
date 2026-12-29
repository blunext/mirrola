# Mirrola

Mirrola turns a self-managed WordPress blog into a static site. It runs
[olamundo.pl](https://olamundo.pl): WordPress lives in Docker on a home server, the crawler
makes a static copy of it, and Cloudflare Pages serves that copy.

- `main.go`, `crawler/`: the crawler. Rewrites same-host links to root-relative paths, strips
  WordPress leftovers, follows sitemaps, saves a 404 page. An incomplete crawl never exits 0.
- `server/`: a small server to preview the static copy
- `sitecheck/`: compares two copies (removed pages, changed text, broken links)
- `panel/`: the authors' web panel (in Polish): save, preview, publish
- `wordpress/`: WordPress and MariaDB in Docker, restic backups to Cloudflare R2, the tools container

## The crawler on its own

Needs Go (version in `go.mod`).

```bash
go build -o mirrola .
./mirrola -url https://example.com -dir ./static -delay 1
go run ./server -dir ./static      # http://localhost:8080
```

To mirror a local copy of a site, add `-site-url https://example.com`, the public address.
`-strict` fails on dead links. All flags: `./mirrola -h`.

## The whole setup

Needs only Docker, git and make; it is tied to olamundo.pl (its R2 bucket and site repo).
`make start` → write → `make crawl` → `make serve` → `make publish` (preview) →
`make release` (live). Details: [wordpress/README.md](wordpress/README.md);
all commands: comments in the [Makefile](Makefile).

## Tests

`go test ./...`

## License

See [LICENSE](LICENSE).
