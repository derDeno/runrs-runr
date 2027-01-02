# Phase 4 – öffentliche Quellen einzeln erproben

Der [Cache-Dienst aus Phase 3](universelle-runner-und-cache.md#pilotbetrieb-für-phase-3) bleibt optional. Ohne Katalog ist ausschließlich der bisherige Playwright-Adapter verfügbar. Jeder weitere Adapter benötigt eine Freigabe am Dienst **und** eine explizite Auswahl im Workflow. Der Agent ändert keine npm-, pip- oder APT-Konfiguration. Der Schalter unter **Linux-Hosts** gilt weiter für Playwright.

## Eine Quelle freigeben

Zuerst TLS, Token, private Netze und die Verwaltungsadresse aus Phase 3 einrichten. Für den Pilotbetrieb die vom Runner erreichbare HTTPS-Adresse ohne abschließenden Schrägstrich angeben. Sie wird für Links in Metadaten verwendet. Der Dienst übernimmt dafür keinen Host-Header aus dem Request.

```sh
export RUNRS_CACHE_ORIGIN=https://cache.example.net:8443
export RUNRS_CACHE_CATALOG='{"npm":{"is-number":"","@types/estree":""}}'
docker compose -f compose.controller.yaml --profile cache up -d --wait runrs-runr-cache
```

Der [Beispielkatalog](../examples/cache-pilot/catalog.json) enthält alle vier lokal getesteten Quellen. Erst nach der jeweiligen Abnahme die nächste Quelle in die JSON-Konfiguration aufnehmen. Unter **Einstellungen → Zentraler Cache** die Quelle wählen. Limits, Treffer, externe Bytes, Aufgaben, Pins und Löschvorschauen beziehen sich auf die ausgewählte Quelle. Die bestehende Playwright-Datenbank bleibt im Wurzelverzeichnis des Volumes. Weitere Quellen erhalten jeweils einen eigenen Index und Dateiordner unter `sources/`. Die private API verwendet den Header `X-Runrs-Cache-Source`. Ohne Header gilt Playwright.

Die Standardgrenzen pro Quelle betragen 20 GiB Bestand, 512 MiB je Datei, drei aktive Downloads, 300 Sekunden und 30 Tage ohne Nutzung. Die Einzelbudgets addieren sich. Insgesamt sind höchstens acht parallele Downloads möglich. Reserve für temporäre Dateien und SQLite einplanen. Bei großen Werkzeugen zuerst das Dateilimit prüfen. Der Dienst benötigt ausgehendes HTTPS über IPv4.

**Rückweg.** Bei Fehlern zuerst im Workflow den direkten Bezug wiederherstellen und betroffene Jobs neu starten. Anschließend die einzelne Quelle unter **Quelle und Limits** deaktivieren. `GET /<quelle>/-/healthz` liefert dann HTTP 503. Eine deaktivierte Quelle ändert keine anderen Quellen. Ein explizit eingetragener Mirror bleibt im Workflow wirksam, bis die Vorgabe entfernt wird. Nach einem Integritätsfehler den Job abbrechen und vor einem erneuten Lauf die Ursache prüfen.

## Native Linux-Gäste

1. Den aktuellen Gastagenten ins Template übernehmen. Unter **Einstellungen → Zentraler Cache → Playwright** die für das Gastnetz erreichbare HTTPS-Adresse ohne Pfad angeben. Das Verwaltungstoken verbleibt beim Controller. Die Verwaltungsadresse gehört nicht ins Gastnetz.
2. Eine eigene CA im Systemvertrauensspeicher des Templates installieren. Unter Debian und Ubuntu muss sie nach der Aktualisierung auch in `/etc/ssl/certs/ca-certificates.crt` enthalten sein. Das Bootstrap-Zertifikat allein reicht dafür nicht aus. Der Gast prüft `/playwright/-/healthz` zuerst mit Go und anschließend mit dem im Runner enthaltenen Node.js 24 oder 20. Beide Prüfungen erfolgen ohne Anmeldedaten und ohne Weiterleitungen.
3. Die Richtlinie je Proxmox-Pool speichern. Die Einstellung gilt ab der nächsten Gastsitzung. Der Standard für bestehende Linux-Hosts wird nicht auf VMs übertragen.

| Modus | Verhalten vor der Reservierung und JIT-Registrierung |
|---|---|
| Aus | Keine Abfrage und keine Cache-Umgebungsvariablen. Dies ist der Standard. |
| Bevorzugt | Bei erfolgreicher Prüfung den Mirror setzen. Bei vorübergehender Nichterreichbarkeit oder HTTP 502, 503 oder 504 die öffentliche Direktquelle zulassen. |
| Erforderlich | Nur mit bestätigter Quelle starten. Bei vorübergehenden Ausfällen nach zwei und vier Sekunden erneut prüfen. Nach insgesamt drei Versuchen bleibt der Job in der Warteschlange. |

Bei Zertifikatsfehlern, verweigertem Zugriff, Weiterleitungen, unerwarteten Antworten oder fehlendem Node.js sperren beide aktiven Modi die Registrierung. Die betroffene Gastgeneration wird nicht erneut verwendet. Automatische Pools warten nach einer solchen Sperre eine Minute mit neuen Klonen, Starts und Gastsitzungen für denselben Modus. Offene Vorgänge und Bereinigung laufen weiter. Für manuelle Pools eine neue VM vorbereiten. Eine ältere Agentenversion kann die Prüfanfrage ablehnen. In diesem Fall das Template aktualisieren.

Nur nach erfolgreicher Prüfung erhält der Runner `PLAYWRIGHT_DOWNLOAD_HOST` mit dem Pfad `/playwright` und bei vorhandenem Systembundle `NODE_EXTRA_CA_CERTS`. Die Vorgaben sind übersteuerbare Download-Einstellungen. Sie erzwingen keine Netzwerkisolation. Die Gastrechte bleiben unverändert. Laufende Builds werden bei einem abgebrochenen Download oder einer falschen Prüfsumme nicht automatisch wiederholt. Unvollständige Archive werden nicht veröffentlicht. Für npm, APT, PyPI und Node.js bleiben die expliziten Workflow-Einstellungen erforderlich.

**Auswertung.** Unter **Infrastruktur → Instanzen** stehen das Ergebnis und der Zeitpunkt der letzten Prüfung pro VM. Der zentrale Cache zeigt pro Pool die Entscheidungen der letzten 24 Stunden. Gezählt wird die letzte Entscheidung je Gast, unabhängig von der Anzahl einzelner HTTP-Abrufe. Die Treffer und externen Bytes des Dienstes beziehen sich auf die gesamte ausgewählte Quelle.

### Messung in getrennten Gästen

Für Playwright jeweils einen frischen nativen Gast mit installiertem Python 3, Node.js und npm verwenden. Die Vorlage und die Pool-Revision aus der Instanzansicht zuordnen. Das folgende Beispiel läuft als Workflow-Schritt im Gast mit gesetztem `RUNNER_NAME`.

```sh
python3 examples/cache-pilot/benchmark.py --arch amd64 --native-mode cold \
  --guest-revision linux-v2 --pool-revision 8
```

Die Messart passend zur Vorbereitung wählen. Für `direct` die Richtlinie ausschalten. Für `cold` einen isolierten leeren Cache bereitstellen und für `warm` denselben Dienst mit einer anderen Gastinstanz verwenden. Für `fallback` die Quelle im Testbereich vor der Registrierung abschalten und **Bevorzugt** verwenden. Das Programm prüft, ob die erwartete Mirror-Variable gesetzt ist. Die Unterscheidung zwischen Direktbezug und Ausweichbetrieb sowie zwischen kaltem und warmem Bestand anhand der Controller-Entscheidung und der Zähler vor und nach jedem Lauf bestätigen. Währenddessen weitere Zugriffe auf die Testquelle ausschließen.

Die JSON-Ausgabe enthält Runnername, Gast- und Pool-Revision, Messart, Mirror-Nutzung, Dauer der Probe und Exitcode. VM-Startzeit, Toolinstallation und gesamte Joblaufzeit getrennt aus Instanzansicht und GitHub erfassen. Der Docker-Vergleich akzeptiert beide Revisionsangaben optional und kennzeichnet jeden Testclient separat. Die bisherigen Docker-Werte sind keine Messungen an Proxmox-Gästen.

## Bestand bereinigen

Unter **Cache bereinigen** gilt die gewählte Quelle als Standard. Für ein einzelnes Paket den exakten Paketnamen aus den Dateidetails übernehmen. Die Auswahl **Alle konfigurierten Quellen** umfasst die derzeit geladenen Quellen. Abgeschaltete Katalogeinträge außerhalb des geladenen Bestands bleiben auf dem Volume. Die Vorschau berücksichtigt gemeinsam genutzte Inhalte, laufende Leser und aktive Downloads. Pins bleiben ohne ausdrückliche Auswahl erhalten. Vor dem Löschen Umfang, Anzahl und freigebbare Bytes prüfen. Ändert sich die Auswahl der betroffenen Dateien, ist eine neue Vorschau erforderlich.

Der Dienst prüft alle beteiligten Quellen vor dem ersten Löschen. Jede Quelle hat ihre eigene SQLite-Transaktion. Bei einem Speicherfehler während einer globalen Bereinigung die Bestände und Pin-Wünsche erneut prüfen. Bereits abgeschlossene Transaktionen bleiben wirksam. Ältere Dienste ohne Unterstützung für die erweiterte Auswahl bieten nur die Bereinigung der aktuellen Quelle an.

## Unterstützte Abrufe

| Quelle | Freigabe und Prüfung |
|---|---|
| Playwright | Die Probe installiert die Chromium Headless Shell für Playwright 1.52.0 und 1.62.1 in getrennte leere Verzeichnisse. Beide nutzen dieselbe FFmpeg-Revision. Die drei unterschiedlichen Archive erzeugen beim kalten Lauf drei Fehlzugriffe und einen Treffer. Die [Profiltests](profilmigration.md) prüfen den Browserstart mit den Systembibliotheken separat. |
| npm | Exakte öffentliche Paketnamen einschließlich einzelner Scopes. Vollständige Paketmetadaten und Tarballs mit SHA-512-Integritätswert. Die Testinstallation erzeugt eine temporäre Sperrdatei, prüft die Werte gegen feste Referenzen und führt `npm ci` mit leerem lokalem Cache aus. |
| Ubuntu APT | `noble` oder `jammy` mit Updates, Security und Backports. AMD64 über `/apt/archive` und `/apt/security`, ARM64 über `/apt/ports`. `gpgv` prüft InRelease gegen den Ubuntu-Schlüsselbund. Zulässig sind über SHA-256 adressierte Packages-Listen und darin aufgeführte DEBs mit passendem Hash. Vor Paketdownloads immer `apt-get update` über dieselbe Quelle ausführen. Übersetzungen und zusätzliche Indexformate bleiben im Pilot aus. Getestet wurde Noble Main. |
| PyPI | Normalisierte öffentliche Projektnamen. Der JSON-Simple-Index unter `/pypi/simple/` verweist auf lokale Dateien mit SHA-256. Der Test installiert ein universelles und ein architekturspezifisches Wheel mit `--require-hashes`. |
| Node.js | Exakte Versionen ohne führendes v. `/node/dist/index.json` listet nur freigegebene Versionen. Das Linux-Tarball wird gegen SHASUMS256.txt und im Pilot zusätzlich gegen einen festen SHA-256-Wert geprüft. Beim [mirror-Eingang von setup-node v6](https://github.com/actions/setup-node/blob/v6/action.yml) endet die Adresse auf `/node`. [Die Action ergänzt /dist selbst](https://github.com/actions/setup-node/blob/v6/src/distributions/official_builds/official_builds.ts). Der lokale Test ruft die Dateien direkt ab. |

Die Beispiele verwenden nur öffentliche Pakete in einem eigenen Arbeitsordner. Keine globalen Registry-Umleitungen setzen. Interne Scopes, private Indizes, bestehende Projektquellen und Credentials ausnehmen. Für pip keinen zusätzlichen Index konfigurieren. Bei npm auch alle benötigten öffentlichen transitiven Abhängigkeiten prüfen und einzeln freigeben. Registry-Requests mit Autorisierungsheader oder Cookie werden abgelehnt. Die Adapter folgen keinen Weiterleitungen für die neuen Quellen.

Veränderliche Metadaten werden bis zu fünf Minuten gehalten. Kürzere Cache-Fristen und ETags werden berücksichtigt. InRelease wird bei jedem Abruf erneut geprüft. Bei HTTP 304 bleibt der geprüfte Inhalt erhalten. Fehler führen zu keinem automatischen Wechsel auf veraltete Daten.

## Noch nicht für den Betrieb freigegebene Werkzeuge

Für `flutter`, `android`, `maven` und `gradle` existiert ein eingeschränkter Downloadpfad. Der jeweilige Katalog enthält ausschließlich **exakte relative Dateipfade** mit vorab verifiziertem SHA-256 in Kleinbuchstaben. Die Basisadressen stehen in [catalog.go](../internal/cache/catalog.go). Der Workflow muss Version, Plattform und Datei explizit festlegen. Es gibt keine automatische SDK-Auflösung, Lizenzannahme oder allgemeine Weiterleitung privater Repositories. Die Gradle-Quelle akzeptiert nur direkt verfügbare Dateien. Die Tests verwenden kontrollierte Testdateien. Für die operative Freigabe bleiben die projektspezifische Lizenzprüfung, Originalartefakte und erfolgreiche Builds erforderlich.

## Reproduzierbare lokale Messung

```sh
docker buildx bake cache
python3 examples/cache-pilot/benchmark.py --arch arm64
python3 examples/cache-pilot/benchmark.py --arch amd64
```

Voraussetzungen sind Docker mit Unterstützung der gewählten Zielarchitektur, Python 3 und OpenSSL. Mit `--source npm` lässt sich ein einzelner Test auswählen. Das [Messprogramm](../examples/cache-pilot/benchmark.py) startet je Quelle eine temporäre Instanz mit eigenem TLS-Zertifikat. Die Verwaltungsdaten bleiben außerhalb der Testclients. Direktbezug, kalter Cache und warmer Cache verwenden jeweils einen frischen Linux-Container. Die Laufzeit umfasst Containerstart, Installation oder Entpacken und Prüfung. Die Images wurden vorab geladen.

| Quelle | Client | Direkt (s) | Kalt (s) | Warm (s) | Externe Bytes kalt | Treffer/Fehlzugriffe kalt | Treffer/Fehlzugriffe warm |
|---|---|---:|---:|---:|---:|---:|---:|
| playwright | arm64 | 41,533 | 39,461 | 7,830 | 226546490 | 1/3 | 4/0 |
| npm | arm64 | 0,872 | 0,707 | 0,562 | 41932 | 2/4 | 4/0 |
| apt | arm64 | 1,850 | 2,114 | 0,773 | 6464989 | 3/9 | 9/0 |
| pypi | arm64 | 1,441 | 1,341 | 0,881 | 515451 | 2/4 | 4/0 |
| node | arm64 | 9,163 | 8,805 | 1,113 | 53892375 | 0/3 | 2/0 |
| playwright | amd64 | 52,795 | 40,934 | 9,399 | 228969044 | 1/3 | 4/0 |
| npm | amd64 | 2,623 | 2,453 | 2,163 | 41893 | 2/4 | 4/0 |
| apt | amd64 | 4,181 | 4,483 | 3,538 | 6334807 | 3/9 | 9/0 |
| pypi | amd64 | 2,407 | 1,711 | 1,390 | 520259 | 2/4 | 4/0 |
| node | amd64 | 8,090 | 5,685 | 1,466 | 54455483 | 0/3 | 2/0 |

Alle zehn warmen Läufe kamen ohne externe Antwortkörper aus. Der Cache meldete null fehlgeschlagene Abrufe. Der AMD64-Client wiederholte beim kalten Playwright-Lauf einen Verbindungsaufbau nach einem TLS-Verbindungsabbruch. Die Zähler umfassen interne Indexzugriffe und zählen eine erfolgreiche erneute Prüfung mit HTTP 304 als Treffer. Auch dann können Netzwerkverbindungen und Header anfallen. `client_rx` in der JSON-Ausgabe misst separat den gesamten eingehenden Netzwerkverkehr des Clients. Bei Direktbezug sieht der Cache keinen Verkehr.

Die Werte sind Einzelmessungen auf einem ARM64-Docker-Host mit emulierten AMD64-Clients. Das ist eine lokale Vergleichsbasis. Für die Abnahme fehlen die historischen R0-Werte, zwei eigenständige Hosts und die projektspezifischen GitHub-Läufe.

## Pilotprojekt

Die [Workflow-Vorlage](../examples/pilot-cache-workflow.yml) zusammen mit [probe.sh](../examples/cache-pilot/probe.sh) in einem vertrauenswürdigen Pilotprojekt verwenden. Die Vorlage gehört dort nach `.github/workflows/`, das Skript behält seinen relativen Pfad. Die Gruppe `rr-pilot`, die beiden Labels `rr-general` und `rr-linux-setup` und die Repositoryvariable `RUNRS_CACHE_ORIGIN` prüfen. Der Workflow benötigt keinen Verwaltungstoken. Pro Quelle einmal direkt und anschließend mit Mirror ausführen. Für die Kaltmessung eine isolierte leere Instanz verwenden. Für die Warmmessung dieselbe Instanz beibehalten und einen zweiten Host mit leerem lokalem Bestand nutzen. Die Label-Matrix allein garantiert keine unterschiedlichen Hosts. Laufzeit, externe Bytes, Treffer und Fehler mit den jeweiligen R0-Jobs vergleichen.
