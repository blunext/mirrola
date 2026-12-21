# WordPress olamundo.pl

WordPress działa cały czas na serwerze `one` w sieci domowej:
**https://olamundo.\<domena labu\>** (pisanie w `/wp-admin`). Nic nie trzeba uruchamiać.
Zapis, podgląd i publikację robi się przyciskami w panelu: **https://panel.\<domena labu\>**.
Domena labu to `PROXY_DOMAIN` z `wordpress/.env` na `one` (dokładne adresy podaje
właściciel; nie ma ich w tym publicznym repo). Przed WordPressem, panelem i podglądem stoi
serwer HTTPS labu (Caddy, z prawdziwym certyfikatem), opisany w przepisie właściciela.
Adresy działają tylko z urządzeń wpuszczonych przez zaporę w sieci domowej.

Kopią zapasową jest snapshot w Cloudflare R2 (restic): powstaje przy „Zapisz teraz” i przy
„Wyślij na olamundo.pl”. Automatycznego zapisu nie ma. Jeśli `one` padnie, przepada to, co
napisano od ostatniego zapisu.

Mac to tylko awaryjna możliwość (sekcja „Praca awaryjna na Macu”). WordPress pracuje zawsze
w jednym miejscu, nigdy w dwóch naraz.

Polecenia `make` uruchamia się w katalogu głównym repo. Na komputerze potrzebne są Docker,
`git` i `make`; wszystko inne działa w kontenerze narzędzi (`tools/`).

## Panel (przyciski)

- **Zapisz teraz**: zapis do R2 (to samo co `make snapshot`).
- **Pokaż, jak będzie wyglądać**: kopia strony z obecnego WordPressa i jej podgląd pod
  https://podglad.\<domena labu\> (to samo co `make crawl` + `make serve`).
- **Wyślij na olamundo.pl**: zapis, kopia strony, podgląd na Pages i olamundo.pl naraz
  (`make snapshot`, `crawl`, `publish`, `release`), bez oglądania podglądu na Pages.

Panel robi naraz tylko jedną rzecz. Kroki mają limity czasu, np. zapis 15 min, kopia strony
12 min: zawieszony krok zostaje przerwany z komunikatem. „Kopiuj logi” kopiuje cały log
ostatniej akcji (do wysłania administratorowi). Kiedy WordPress jest wyłączony, panel nie
pokazuje przycisków, tylko „Daj znać administratorowi”.

Panel nie ma logowania: każdy, kto do niego dotrze, może wysłać stronę na olamundo.pl. Dostęp
ogranicza zapora w sieci domowej (tylko wybrane urządzenia).

Panel działa na `one` jako usługa systemd `olamundo-panel`, zbudowana przez
`make panel-build` (program `olamundo-panel` w katalogu głównym repo, poza gitem; po
`git pull` zbudować od nowa i zrestartować usługę). Instalację na `one` opisuje przepis
właściciela (poza tym repo). Na Macu panel nie jest potrzebny.

## Nowy komputer (`one` albo awaryjnie Mac)

1. Docker (ok. 3 GB wolnego miejsca na jego dysku: obrazy i dane WordPressa) i klon tego
   repo (`git clone https://github.com/blunext/mirrola.git`).
2. `wordpress/.env` według `.env.example`. Wartości (hasła bazy, salty, hasło resticu,
   token R2) są w menedżerze haseł właściciela; bez hasła resticu snapshotów nie da się
   odczytać. Między komputerami różnią się tylko cztery:

   | | `one` | Mac |
   |---|---|---|
   | `PROXY_DOMAIN` (WordPress pod `https://olamundo.<PROXY_DOMAIN>`) | domena labu | puste |
   | `WP_HOST` (bez `PROXY_DOMAIN` adres `http://<WP_HOST>:8000`) | `olamundo.home.arpa` | `localhost` (albo puste) |
   | `WP_BIND` (gdzie słuchają porty) | `127.0.0.1` (z sieci tylko przez HTTPS) | `127.0.0.1` (albo puste) |
   | `PUBLISHER` (podpis commitów publikacji) | `one` | `mac` |

   `WP_HOST` i `PROXY_DOMAIN` ustawia się tylko w `.env`, nie w wierszu poleceń: kontener
   narzędzi czyta `.env` sam, więc zmienna z powłoki rozjechałaby się z nim. Z
   `PROXY_DOMAIN` kopia strony (`make crawl`, `make check`, „Pokaż”, „Wyślij”) idzie przez
   serwer HTTPS na tym komputerze: bez niego nie zadziała (wtedy praca awaryjna na Macu).
3. Klucz wdrożeniowy do repo strony (tylko do publikacji): **jeden wspólny dla Maca i `one`**,
   w menedżerze haseł. Nie generuj nowego. Wklej oba pliki do `wordpress/deploy/`:
   `olamundo_deploy_key` i `olamundo_deploy_key.pub`.
   - **`one` (Linux): bez `chmod`.** Kontener narzędzi (uid 33) musi móc przeczytać klucz
     i pisać do `.check/` (grupa 33); prawa ustawia skrypt przygotowania z przepisu
     właściciela (uruchom go po wklejeniu). `chmod 600` odciąłby kontener od klucza i „Wyślij”
     przestałoby działać.
   - **Mac:**
     ```bash
     cd wordpress && mkdir -p deploy && chmod 700 deploy
     # wklej oba pliki, potem:
     chmod 600 deploy/olamundo_deploy_key
     ```
4. `make start` (pierwszy raz pobiera ok. 570 MB z R2). Snapshot dostaje adres tego komputera
   (`wp search-replace`); `make start` zatrzymuje się, jeśli w bazie zostałby stary adres.

## Praca na Macu (awaryjnie albo z wygody)

Nigdy nie pisze się w dwóch miejscach naraz, więc `one` zostaje włączona. Zasada: **kto
skończył, zapisuje do R2; druga strona przed pracą robi `make start`** (zawsze ostatni snapshot).

1. **`one` → Mac:** na `one` „Zapisz teraz” (jeśli działa), na Macu `make start`
   (ostatni snapshot z R2 → http://localhost:8000).
2. Praca i publikacja przez `make` (sekcje niżej), na koniec `make stop` z „t” (zapis do R2).
3. **Mac → `one`: od razu** na `one` `cd ~/mirrola && make start` (ostatni snapshot, czyli
   zmiany z Maca).

**Pułapki:** `make start` zastępuje WordPressa ostatnim snapshotem. Między punktami 2 i 3 `one`
pokazuje starą wersję: pisanie tam albo „Wyślij” w tym czasie = stara strona na olamundo.pl
i snapshot w R2 nowszy niż praca z Maca. A to, co ktoś napisał na `one` bez „Zapisz teraz”,
`make start` na Macu pominie, a późniejszy `make start` na `one` skasuje.

## Polecenia (właściciel)

```bash
make start      # ostatni snapshot z R2 → WordPress pod adresem tego komputera; kasuje
                # niezapisane zmiany (na one tylko przy odbudowie i po pracy na Macu)
make snapshot   # zapis do R2 (MSG="..." → znacznik)
make stop       # pyta, czy zapisać do R2, potem zatrzymuje WordPressa (nie wstaje sam
                # po restarcie; na one wyłącza go autorom, aż do make start)
```

## Publikacja

```bash
make crawl      # kopia strony z WordPressa do repo strony (wolumen "site")
make serve      # podgląd na http://<WP_HOST>:8081 (Ctrl-C kończy)
make publish    # podgląd na Pages: https://development.olamundo-3xg.pages.dev
make release    # olamundo.pl
```

Po każdej zmianie wtyczek, WordPressa albo PHP: `make check` (raport w `.check/report.txt`).

## WP-CLI

```bash
cd wordpress && docker compose run --rm --entrypoint wp tools --path=/data/public_html <polecenie>
```

Pliki WordPressa są tu tylko do odczytu; baza jest zapisywalna. Adresy w bazie zmienia się
przez `wp search-replace` (rozumie zserializowane dane PHP), nigdy `sed` na dumpie.

W historii gita: pierwszy import ze starego hostingu (`sync-from-host.sh`, ten README
w starszej wersji; commit e01a86f i wcześniejsze) i panel „na komputer” (Docker Desktop,
Windows, „Zacznij/Zakończ pracę”; przed commitem 1e13da1).
