# Lokalny WordPress olamundo.pl

Źródłem prawdy jest ostatni snapshot w Cloudflare R2 (restic). Każda sesja zaczyna się od niego
i kończy nowym snapshotem. Na komputerze potrzebny jest tylko Docker; wszystko inne działa
w kontenerze narzędzi (`tools/`). Polecenia uruchamia się w katalogu głównym repo.

## Nowy komputer

1. Docker (ok. 3 GB wolnego miejsca na jego dysku: obrazy i dane WordPressa) i klon tego repo (`git clone https://github.com/blunext/mirrola.git`).
2. `wordpress/.env` według `.env.example` (skopiuj go i uzupełnij). Wartości (hasła bazy,
   salty, hasło resticu, token R2) dostajesz od właściciela; bez hasła resticu snapshotów
   nie da się odczytać.
   `PUBLISHER` to nazwa tego komputera (podpis commitów publikacji).
3. Klucz wdrożeniowy do repo strony (tylko do publikacji):
   ```bash
   cd wordpress && mkdir -p deploy && chmod 700 deploy
   ssh-keygen -t ed25519 -N '' -C 'olamundo deploy (<komputer>)' -f deploy/olamundo_deploy_key
   cat deploy/olamundo_deploy_key.pub
   ```
   Klucz publiczny: https://github.com/blunext/olamundo/settings/keys → Add deploy key,
   tytuł = nazwa komputera, zaznaczone „Allow write access”.
4. `make start` (pierwszy raz pobiera ok. 570 MB z R2).

## Sesja

```bash
make start      # ostatni snapshot z R2 → WordPress na http://localhost:8000
                # (pisanie w /wp-admin)
make stop       # pyta, czy wypchnąć zmiany do R2, potem zatrzymuje WordPressa
```

Co nie zostało wypchnięte do R2 (`make snapshot` albo „t” w `make stop`), przepada przy
następnym `make start`.

## Publikacja

```bash
make crawl      # crawl lokalnego WordPressa do repo strony (wolumen "site")
make serve      # podgląd na http://localhost:8081 (Ctrl-C kończy)
make publish    # podgląd na Pages: https://development.olamundo-3xg.pages.dev
make release    # olamundo.pl
```

Po każdej zmianie wtyczek, WordPressa albo PHP: `make check` (raport w `.check/report.txt`).

## Panel (przyciski zamiast poleceń)

Strona w przeglądarce, http://127.0.0.1:8090, z przyciskami: Zacznij pracę, Zapisz teraz,
Pokaż, jak będzie wyglądać, Wyślij na olamundo.pl, Zakończ pracę. Każdy robi to samo co
polecenia `make` wyżej. „Wyślij” robi zapis, crawl, publish i release naraz, bez oglądania
podglądu na Pages. Program `panel/` buduje się w Dockerze, na komputerze, na którym ma działać
(w katalogu głównym repo). Plik ląduje w katalogu głównym repo (nie trafia do gita).

Mac (Apple Silicon; Intel: `GOARCH=amd64`):
```bash
docker run --rm -v "$PWD":/src -w /src -e GOOS=darwin -e GOARCH=arm64 golang:1.27 \
  go build -buildvcs=false -o olamundo-panel ./panel
./olamundo-panel          # albo bez budowania, z zainstalowanym Go: go run ./panel
```

Windows (PowerShell; program bez okna konsoli):
```powershell
docker run --rm -v "${PWD}:/src" -w /src -e GOOS=windows -e GOARCH=amd64 golang:1.27 `
  go build -buildvcs=false -ldflags "-H=windowsgui" -o olamundo-panel.exe ./panel
```

Potem obraz Go nie jest potrzebny: `docker rmi golang:1.27`. Po zmianie panelu w repo
(`git pull`) zbuduj go od nowa.

Na Windowsie:
- **Autostart:** Win+R → `shell:startup` → nowy skrót do `olamundo-panel.exe` z dopiskiem
  ` -open=false` w polu „Element docelowy”. Panel startuje przy logowaniu bez otwierania
  przeglądarki.
- **Skrót na pulpicie** do `olamundo-panel.exe`, bez dopisków, np. „Blog olamundo”. Kiedy
  panel już działa, skrót tylko otwiera jego stronę.
- **Docker Desktop:** w ustawieniach (General) wyłącz start przy logowaniu i otwieranie
  pulpitu Dockera przy starcie. Panel sam włącza Dockera przy „Zacznij pracę” i wyłącza go
  przy „Zakończ pracę” (tylko jeśli sam go włączył). Pierwsze uruchomienie Docker Desktop
  (warunki, logowanie) przejdź ręcznie.

Panel robi naraz tylko jedną rzecz. Kroki mają limity czasu, np. pobieranie z chmury
15 min, kopia strony 12 min: zawieszony krok zostaje przerwany z komunikatem.
„Kopiuj logi” kopiuje cały log ostatniej akcji (do wysłania właścicielowi).

## WP-CLI

```bash
cd wordpress && docker compose run --rm --entrypoint wp tools --path=/data/public_html <polecenie>
```

Pliki WordPressa są tu tylko do odczytu; baza jest zapisywalna. Adresy w bazie zmienia się
przez `wp search-replace` (rozumie zserializowane dane PHP), nigdy `sed` na dumpie.

Pierwszy import ze starego hostingu (`sync-from-host.sh`, ten README w starszej wersji) jest
w historii gita (commit e01a86f i wcześniejsze).
