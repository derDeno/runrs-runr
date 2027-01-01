# Universelle Runner und zentraler Cache

Der [Folgeplan für native Runner in VM-Pools](native-runner-und-vm-pools.md) beschreibt den geplanten Übergang mit Proxmox VE als erstem Provider. Die hier beschriebenen Container-Profile bleiben während der Migration verfügbar.

[Lokale Prüfung aller sechs Phasen](lokale-abnahme.md) mit Nachweisen, offenen Pilotaufgaben und Grenzen der Tests.

**Phase 6 lokal vorbereitet.** [Wiki-Entwurf](wiki/Linux-runner-migration.md), [Übergangsfrist und Freigabecheck](profilmigration.md#phase-6--übergang-und-spätere-ausmusterung) sowie das [Einstiegsbeispiel](../examples/pilot-workflow.yml) liegen im Branch. Es wurde keine Abschaltung angekündigt und kein Image entfernt.

**Phase 5 lokal vorbereitet.** Der [Profilvergleich mit Beispiel-Workflows und Rückweg](profilmigration.md) deckt General und die Vorprüfung für Android ab. Die Abnahme mit einer Projekt-APK und die Umstellung externer Repositories stehen aus. Beide bisherigen Profile bleiben aktiv.

**Phase 4 im lokalen Pilotbetrieb.** Die [universellen Linux-Profile](../README.md#universal-linux-profiles) teilen sich ein Image. Zusätzlich zu Playwright wurden npm, Ubuntu APT, PyPI und Node.js einzeln in Linux-Containern geprüft. [Konfiguration, Messwerte und offene Abnahmen](cache-pilot.md) dokumentieren den Stand. Die Freigabe auf zwei eigenständigen Hosts und die Veröffentlichung stehen aus.

### Pilotbetrieb für Phase 3

1. Einen privaten DNS-Namen für Downloads und einen Namen für die Verwaltung festlegen. Das Zertifikat muss beide Namen abdecken. `tls.crt` mit Zertifikatskette und `tls.key` im Verzeichnis `RUNRS_CACHE_TLS` für die Container-UID 65532 lesbar ablegen. Controller, Agent und Runner müssen der CA vertrauen. Den Verwaltungsport 9443 nur im privaten Controller-Netz betreiben. Den Downloadport 8443 auf eine private Adresse binden und per Firewall auf die Runner-Netze einschränken. Downloads erfordern keinen Token.
2. Die folgenden Beispielwerte anpassen. Einen zufälligen, dauerhaften Token mit mindestens 32 Zeichen im Secret-Store hinterlegen und beim Start als `RUNRS_CACHE_TOKEN` bereitstellen. Für den lokalen Build `docker buildx bake cache` ausführen und zusätzlich `RUNRS_CACHE_IMAGE=runrs-runr-cache:local` exportieren. Der Controller muss ebenfalls aus einem Stand mit Cache-Unterstützung stammen.

   ```sh
   export RUNRS_CACHE_BIND=10.10.0.5
   export RUNRS_CACHE_TLS=/srv/runrs/cache-tls
   export RUNRS_CACHE_ADMIN_NAME=cache-admin.example.net
   export RUNRS_CACHE_ADMIN=https://cache-admin.example.net:9443
   docker compose -f compose.controller.yaml --profile cache up -d --wait
   ```

3. Unter **Einstellungen → Zentraler Cache** als Download-Adresse z. B. `https://cache.example.net:8443` ohne Pfad speichern. Den globalen Standard zunächst ausschalten. Zwei Linux-Hosts auf **Bevorzugt** setzen, pausieren und leerlaufen lassen. Agent aktualisieren, aktuellen Bericht abwarten, Profil-Update anwenden und die gemeldete Adresse prüfen. Erst dann wieder freigeben. Ein nicht erreichbarer Cache beim Start führt zum Direktbezug. Während eines Jobs erfolgt keine automatische Umschaltung.
4. Zum Vorladen den exakten Pfad aus der Installationsausgabe der Projektversion übernehmen, etwa `builds/chromium/1169/chromium-linux.zip`. Browser, Headless Shell und FFmpeg sind eigene Archive. Der Adapter akzeptiert ausschließlich feste Linux-Versionen und Revisionen. Veränderliche Paketlisten und Aliasse bleiben gesperrt. Der Dienst benötigt ausgehendes HTTPS über IPv4. SHA-256 schützt die lokale Kopie. Für die Herkunft prüft der Dienst TLS und verfügbare Digest-Header.
5. Mit leeren lokalen Browserverzeichnissen auf beiden Hosts dieselbe Playwright-Version installieren. Die externen Bytes dürfen beim zweiten Lauf nicht steigen. Bei langsamer Quelle ggf. `PLAYWRIGHT_DOWNLOAD_CONNECTION_TIMEOUT` im Workflow erhöhen, da der Dienst erst nach vollständiger Prüfung antwortet. Betriebssystempakete separat installieren.
6. Das Speicherbudget gilt für veröffentlichte Inhalte. Platz für SQLite und temporäre Downloads zusätzlich einplanen, maximal Parallelität mal Dateilimit für gleichzeitige Downloads. Der Dienst ist für eine Instanz je Volume ausgelegt. Limits und Bestandsindex liegen in `cache-data`. Zähler der Übersicht und Aufgabenstatus beginnen nach einem Neustart neu.
7. Das Controller-Backup enthält Download-Adresse, Host-Ausnahmen und Pin-Wünsche. Token, TLS-Dateien und Compose-Einstellungen separat sichern. Nach Verlust des Cache-Volumes die Limits prüfen und die gespeicherten Pfade erneut mit **Nach der Prüfung anpinnen** vorladen. Das setzt voraus, dass die Quelle weiterhin verfügbar ist. Eine Bereinigung im Controller betrifft nur L2.

## Ziel und erster Nachweis

Ein Betreiber installiert einen Linux-Host und wählt die erlaubten Fähigkeiten. Projekte legen ihre Werkzeuge über bestehende Workflow-Schritte und Versionsdateien fest. Ein neues Projekt oder ein Versionswechsel braucht im Normalfall weder ein eigenes Image noch eine Änderung am Controller.

**Erster Meilenstein** Zwei Projekte mit unterschiedlichen Node- und Playwright-Versionen laufen auf demselben Linux-Image. Ein Python-Job installiert ein Systempaket, das im Folgejob wieder fehlt. Alle drei funktionieren bei deaktiviertem zentralem Cache. Danach beziehen zwei Hosts dasselbe Chromium-Archiv mit nur einem externen Download. Der Administrator sieht das Archiv im Controller, kann es löschen, erneut laden und vor automatischer Bereinigung schützen.

Die Umstellung betrifft zunächst Linux auf AMD64 und ARM64. Native macOS-Runner, Xcode und ihre Flutter-Vorlage bleiben betriebsfähig. Das Vorhandensein einer Datei im Cache installiert sie noch nicht. Fehlt im Projekt ein notwendiger Setup-Schritt, muss der Workflow ergänzt werden.

## Betriebsmodell

```mermaid
flowchart LR
    C[Controller] -->|Profile und Limits| A[Host-Agent]
    A -->|startet| R[Einmaliger Runner]
    R <-->|L1, lokale Paketdaten| L[(Host)]
    R -->|HTTPS für unterstützte Quellen| D[Cache-Download-API]
    C -->|private Verwaltungs-API| M[Cache-Verwaltung]
    subgraph Cache-Service
        D --> S[(Index und Dateien)]
        M --> S
        D --> F[Download und Prüfung]
        M --> F
        F --> S
    end
    F --> U[Freigegebene öffentliche Quellen]
    R -->|Andere Quellen nach Projektrichtlinie| P[Direktbezug]
```

- **Controller** hält Richtlinien und Zugangsdaten zur Verwaltung. Die Weboberfläche fragt den Cache über den Controller ab. Paketdaten fließen direkt zwischen Runner und Cache.
- **Agent** startet die Umgebung, konfiguriert erreichbare Download-Endpunkte und räumt pro Job auf. Agent-Schlüssel, Controller-Sitzungen und Verwaltungstoken gelangen nie in den Job.
- **L1 auf dem Host** behält die vorhandenen, getrennten Paket-Caches. Jedes Werkzeug benutzt seinen eigenen lokalen Cache, soweit unterstützt. Ein Browser-Archiv kann zunächst direkt aus dem zentralen Cache kommen. Keine gemeinsam beschreibbaren SDK-Verzeichnisse zwischen Jobs.
- **L2 im eigenen Go-Dienst** speichert öffentliche Originaldateien auf einem separaten Volume. Eine Instanz mit SQLite-Index genügt für den Pilotbetrieb. Der Dienst kann neben dem Controller oder auf einem anderen Server laufen. Ein Host ohne L2 bleibt unterstützt.

## 1. Ausführungsprofile von Werkzeugen trennen

Der Agent übersetzt alte `cache_kind`-Werte in [executor.go](../internal/host/executor.go) in die bisherigen Rechte und Caches. [docker_linux.go](../internal/host/docker_linux.go) prüft die sudo-Freigabe, [sandbox_linux.go](../internal/host/sandbox_linux.go) richtet Paket-Caches und Docker unabhängig voneinander ein. Der Linux-Katalog in [setup_bundle.go](../cmd/runrs-runr-controller/setup_bundle.go) trennt den Image-Schlüssel vom Profilnamen.

| Workflow-Label | Image | Systempakete über sudo | Privater Docker-Daemon | Übergang |
|---|---|---|---|---|
| `rr-linux` | Linux | Nein | Nein | Bisherige Rechte beibehalten, Standard für neue Hosts |
| `rr-linux-setup` | Linux | Ja | Nein | Neu, für vertrauenswürdige Workflows mit Systempaketen |
| `rr-linux-docker` | Linux | Ja | Ja | Neu, explizite Freigabe für vertrauenswürdige Docker-Jobs |
| `rr-general` | General | Ja, bei geeignetem Image | Ja | Unverändert weiterbetreiben |
| `rr-android` | Android | Nein | Nein | Unverändert auf AMD64 weiterbetreiben |
| `rr-macos` | Native Vorlage | Wie bisher | Wie bisher | Eigener späterer Migrationspfad |

Die drei Linux-Profile nutzen pro Architektur denselben Image-Digest. Der Controller führt einen gemeinsamen Profilkatalog mit Image-Schlüssel, Plattformen, Rechten, lokalen Cache-Typen und Ressourcen. Der Agent prüft die erlaubten Kombinationen selbst. Der zentrale Cache ist unabhängig davon zuschaltbar.

**Routing und Vertrauen.** [jobs.go](../internal/github/jobs.go) und [pilot.go](../internal/github/pilot.go) erwarten genau ein Routing-Label und verwenden eine Runner-Gruppe pro Installation. Diese Logik bleibt zunächst bestehen. GitHub bestimmt den tatsächlichen Job beim Abruf. Kein Vorladen von Zugangsdaten oder Ausführen von Projektcode anhand der geplanten Repository-ID. Ein Label allein beschränkt den Zugriff nicht. Für den Pilotbetrieb nur Installationen mit durchgehend vertrauenswürdigen, zugelassenen Repositories für sudo und Docker freischalten. Bei gemischtem Vertrauen zuerst getrennte Gruppen pro Profil samt Prüfung vor JIT und getrennte Hosts vorsehen. [GitHub-Sicherheitshinweise](https://docs.github.com/en/actions/reference/security/secure-use)

### Arbeitspakete für den Runner

| Reihenfolge | Umsetzung | Freigabekriterium |
|---|---|---|
| R0 | Heutige Rechte, Labels, Cache-Pfade, Profil-Hashes, Ressourcen und Cleanup als Regressionstests festhalten. Laufzeit und externe Bytes der Pilotjobs bei kaltem und warmem Cache messen. | Referenzwerte und reproduzierbare Jobs für Linux, General und Android liegen vor. |
| R1 | In [executor.go](../internal/host/executor.go), [agent_linux.go](../internal/host/agent_linux.go), Docker- und Sandbox-Code alte Konfiguration in explizite Fähigkeiten übersetzen. Neue Felder optional halten. Workspace, lokale Paketdaten, sudo, Docker und gemeinsame CPU/RAM-Limits einzeln behandeln. | Alte Konfigurationen, offene Aufträge nach Neustart und alte Cache-Schlüssel funktionieren. Cache an oder aus ändert keine Rechte. Zwei parallele Slots schreiben getrennt. |
| R2 | [Linux-Image](../images/linux/Dockerfile) um Archivwerkzeuge, sudo und die für Docker-Jobs benötigte CLI samt Plugins ergänzen. Doppelungen in [General](../images/linux/general.Dockerfile) entfernen. sudo-Freigabe nur zur Laufzeit im erlaubten Profil einrichten. Schreibbaren Toolcache je Job bereitstellen. | Als `runner` starten. Ohne Freigabe gelten weiterhin `no-new-privileges` und keine Zusatzrechte. Nur Docker-Jobs erhalten einen privaten Socket. Kein Host-Socket. General und [Android](../images/linux/android.Dockerfile) bestehen die bisherigen Tests. |
| R3 | [managed.go](../cmd/runrs-runr-controller/managed.go), [setup.go](../cmd/runrs-runr-controller/setup.go), [Image-Auflösung](../cmd/runrs-runr-controller/runner_images.go) und Installationsskripte auf den Katalog umstellen. Fehlende Profile beim Laden ergänzen, bestehende Host-Auswahl und Budgets respektieren. Image-Pulls deduplizieren. | Neuinstallation und Profil-Update funktionieren. Ein bestehender Host erhält ohne Auswahl weder ein neues Label noch mehr Rechte. |
| R4 | [HostForm.vue](../internal/webui/src/HostForm.vue) und [Configuration.vue](../internal/webui/src/Configuration.vue) aus demselben Katalog speisen. Fähigkeiten, Warnungen und tatsächlichen Host-Stand anzeigen. Dateibasierte Beispiele unter [examples](../examples) ergänzen. | Scheduler berücksichtigt weiter Slots und Ressourcen. Nur passende, aktuell gemeldete Profile starten. Neue Jobs laufen auf beiden Architekturen ohne L2. |

**Kompatibilität vor Aktivierung.** Der Linux-Agent lehnt unbekannte JSON-Felder ab. Neue Agent-Fähigkeiten über den optionalen [Inventar-Header](../internal/host/inventory.go) melden und im Update-Skript lokal prüfen. Bei fehlender Unterstützung altes Format für alte Profile liefern und für neue Profile zuerst das Agent-Update anbieten. Auch das Image muss seine neuen Fähigkeiten nachweisen. Alte Images bei fehlender Unterstützung ablehnen. Den Runner-Vertrag nur bei inkompatiblen Änderungen erhöhen und unabhängig von Komponenten- und GitHub-Runner-Version behandeln.

**L1 beibehalten.** Installation, Profil, Architektur, Cache-Version, Image und Slot bleiben zunächst Teil der Trennung. Bei Jobs mit unterschiedlichen Vertrauensgrenzen keine schreibbaren Daten wiederverwenden. Vorhandene Größen- und Alterslimits in [cache.go](../internal/host/cache.go) weiterverwenden. Hilfsimage, UID/GID, Cleanup von root-eigenen Dateien und Wiederanlauf auch ohne Docker-Daemon testen.

## 2. Den zentralen Cache als eigenen Dienst bauen

Der Cache kann nach R0 unabhängig von R1 bis R4 entwickelt werden. Beide Stränge treffen beim ersten gemeinsamen Download zusammen.

### C1. Speicher und Downloadpfad

Neue Pakete unter `cmd/runrs-runr-cache/` und `internal/cache/` vorsehen. Der Cache betreibt eine eigene Datenbank und einen Dateispeicher auf demselben persistenten Volume. Weder Controller-Datenbank noch Host-Verzeichnisse einbinden.

1. Über einen quellenspezifischen Pfad wie `GET /playwright/<pfad>` anfragen. Der Adapter erzeugt den Schlüssel aus Quelle, normalisiertem Pfad und relevanter Variante. Keine frei wählbare Ziel-URL. Version, Plattform, Architektur und Revision zusätzlich für die Suche erfassen, soweit eindeutig.
2. Einen gültigen Treffer direkt lesen. Bei einem fehlenden Objekt parallele Abrufe desselben Schlüssels zusammenfassen. Pro Quelle und insgesamt Zeit, Dateigröße, Speicher und gleichzeitige Downloads begrenzen.
3. Vom freigegebenen Ursprung in eine temporäre Datei laden. Länge und verfügbare vertrauenswürdige Prüfsummen oder Signaturen prüfen. SHA-256 für lokale Integritätskontrollen berechnen. Eine selbst berechnete Prüfsumme allein belegt keine Herkunft. Prüfstatus im Index speichern.
4. Nur vollständige Dateien atomar unter ihrem Inhalts-Hash veröffentlichen, dann den Verweis im Index speichern. Nach Abstürzen temporäre Dateien und verwaiste Einträge abgleichen. Abbrüche, Fehlerseiten und Teilantworten dürfen keinen vollständigen Treffer erzeugen.
5. Veränderliche Paketlisten und Versions-Aliase getrennt von unveränderlichen Archiven behandeln. Ablaufzeit, ETag und erneute Prüfung unterstützen. Keine privaten oder als `no-store` markierten Antworten speichern. [HTTP-Caching nach RFC 9111](https://www.rfc-editor.org/rfc/rfc9111.html)

**Zugriff.** Für den Pilotbetrieb einen privaten TLS-Download-Endpunkt nur aus zugelassenen Runner-Netzen erreichbar machen. Ausschließlich öffentliche Quellen und lesende Methoden zulassen. Einen getrennten Verwaltungs-Port nur für den Controller mit eigenem Dienstnachweis und TLS freigeben. Weder Cookies noch fremde Authentifizierungsheader an öffentliche Quellen weiterreichen. Zieladressen beim Verbindungsaufbau und bei jeder Weiterleitung gegen erlaubte Hosts und Adressbereiche prüfen. Interne Dienste, Loopback und Metadaten-Endpunkte sperren. [OWASP-Empfehlungen](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html)

### C2. Betrieb und Agent-Anbindung

- [compose.controller.yaml](../compose.controller.yaml) um den optionalen Dienst, ein eigenes Volume und einen Healthcheck ergänzen. Controller und Hosts müssen auch ohne Cache starten. Den extern erreichbaren TLS-Namen getrennt von der internen Verwaltungsadresse konfigurieren. Zertifikatsprüfung aus dem Runner-Container testen.
- Der Controller speichert globale Einstellungen und Ausnahmen je Host. Für den Pilotbetrieb über das Profil-Update an den Agenten verteilen. Anzeige von gewünschtem und gemeldetem Stand. Quellen und Limits des Dienstes lassen sich direkt verwalten.
- **Aus** belässt die normale Projektkonfiguration. **Bevorzugt** prüft vor Jobstart die Erreichbarkeit mit kurzem Timeout. Bei Ausfall keine Mirror-Vorgaben setzen und den Grund melden. Fällt der Dienst mitten im Job aus, kann der Schritt fehlschlagen. Einen automatischen Wechsel im laufenden Job erst nach Tests je Werkzeug anbieten. Bei ungültiger Signatur oder Prüfsumme den betroffenen Abruf abbrechen.
- Einstellungen als überschreibbare Standardwerte bereitstellen. Private Registries, explizite Projektquellen und Credentials ausnehmen. Wenn ein Werkzeug das vor dem Checkout nicht zuverlässig erlaubt, dessen Adapter nur per Workflow-Opt-in aktivieren. Job-Container und Docker-Builds separat prüfen, da sie eigene Umgebungen haben.

### C3. Controller und Bedienung

Die folgenden privaten Schnittstellen versionieren. Die Weboberfläche verwendet die vorhandenen Admin-Sitzungen, Same-Origin- und CSRF-Prüfungen des Controllers. Änderungen laufen über POST. Niemals einen allgemeinen Proxy vom Browser zur Verwaltungs-API öffnen.

| Ansicht oder Aktion | Vorgeschlagene Cache-API unter `/v1` | Verhalten |
|---|---|---|
| Übersicht | `GET /status`, `GET /sources` | Version, Gesundheit, belegte und freie Bytes, Treffer, Fehlversuche, externe Bytes, aktive Downloads pro Quelle |
| Bestand | `GET /objects`, `GET /objects/{id}` | Seitenweise nach Quelle, Paket, Version, Plattform und Pin filtern. Größe, Prüfergebnis, Herkunft, Abrufzahl und letzte Nutzung anzeigen. |
| Vorladen | `POST /prefetch`, `GET /tasks/{id}` | Quelle, Version und Plattform auf exakte Dateien auflösen. Fortschritt, Fehler und optionales Anpinnen nach erfolgreicher Prüfung anzeigen. |
| Pflegen | `POST /objects/{id}/{action}` | Prüfen, neu laden, anpinnen, lösen oder löschen. Beim Neuladen die intakte Kopie bis zum erfolgreichen Ersatz erhalten. |
| Bereinigen | `POST /purge/preview`, `POST /purge` | Einzelpaket, Quelle oder gesamten L2 auswählen. Vorschau mit Anzahl und tatsächlich freigebbaren Bytes bestätigen. Pins nur nach expliziter Freigabe aufheben. |

Automatisch nach Alter und Speicherbudget die am längsten ungenutzten Dateien zuerst entfernen. Aktive Downloads, laufende Leser, Pins und weitere Verweise auf denselben Inhalt schützen. Bei ausgeschöpftem Budget neue Speicherung begrenzen, vorhandene Treffer weiter bedienen und den Grund anzeigen. Schreibaktionen mit Benutzer, Zeitpunkt und Ergebnis protokollieren. L2-Löschung lässt bestehende L1-Kopien unberührt. Für eine spätere organisationsweite Sperre ist eine eigene Invalidierung nötig.

Die neue Cache-Seite in [routes.ts](../internal/webui/src/routes.ts) und [App.vue](../internal/webui/src/App.vue) einbinden. Englische und deutsche Texte, gemeinsame Dialoge, Bestätigungen, Toasts und Breadcrumbs verwenden. Ein Ausfall des Dienstes darf andere Controller-Seiten nicht blockieren.

### C4. Quellen einzeln freigeben

| Reihenfolge | Quelle | Nachweis vor Freigabe |
|---|---|---|
| 1 | Playwright über [PLAYWRIGHT_DOWNLOAD_HOST](https://playwright.dev/docs/browsers) | Zwei Browserrevisionen, korrekte Plattform, Vorladen, Cache-Treffer auf zweitem Host. Betriebssystempakete separat installieren. |
| 2 | Öffentliche [npm-Registry](https://docs.npmjs.com/cli/v11/using-npm/config/) | Metadaten, Tarball-URLs, Scopes, Lockfile-Integrität und `npm ci` testen. Keine privaten Scopes umleiten. |
| 3 | Ubuntu APT | AMD64- und ARM64-Quellen, aktuelle signierte Paketlisten, Paket-Hashes, Sicherheitsupdates und `apt-get install` prüfen. |
| 4 | Öffentliches [PyPI](https://pip.pypa.io/en/stable/cli/pip_install/) | Simple-Index und Datei-Links, verschiedene Wheels sowie Hash-Prüfung testen. Kein zusätzlicher öffentlicher Index neben privaten Paketen. |
| 5 | Node.js, Flutter, Android und Maven/Gradle | Pro Quelle Versionsauflösung, Integrität, Lizenzbedingungen und Plattform testen. Bei [setup-node](https://github.com/actions/setup-node) den passenden Mirror-Eingang der verwendeten Version prüfen. |

Optional danach OCI-Mirror, private Quellen mit eigener Autorisierung und getrenntem Speicher, native macOS-Integration und netzseitig erzwungene Betriebsarten. Kein pauschales Abfangen von HTTPS. Ein Cache mit vorhandenen Archiven garantiert keinen vollständig offline ausführbaren GitHub-Job.

## 3. Build und Veröffentlichung

Vor dem ersten Push mit ausgeliefertem Cache-Code die Zuordnung in CI zusammen mit der neuen Komponente ausliefern.

- [plan_build.py](../.github/scripts/plan_build.py) und [release_version.py](../.github/scripts/release_version.py) um `cache` als unabhängig versionierte Komponente erweitern. Historische Snapshots ohne Cache gezielt akzeptieren. Als Vorschlag für die erste Veröffentlichung `0.1.0` einmalig beim ersten Cache-Build vergeben. Alte Tags und `VERSION` unberührt lassen. Wiederholungen und die Übernahme nach `main` müssen dieselben Versionen verwenden.
- Cache-spezifische Pfade nur dem Cache zuordnen. Gemeinsame API-Typen den tatsächlichen Verbrauchern zuordnen. Änderungen am Host-Protokoll betreffen weiterhin Controller und Agent. Die bisherige Regel für alle Images außer dem Controller auf die drei Runner-Images eingrenzen. Sonst würde jede Linux-Basisänderung auch den Cache versionieren.
- [docker-bake.hcl](../docker-bake.hcl), [build-image.yml](../.github/workflows/build-image.yml), [publish.yml](../.github/workflows/publish.yml) und [publish_image.sh](../.github/scripts/publish_image.sh) um `runrs-runr-cache` für AMD64 und ARM64 erweitern. Numerische Tags, `dev`, `latest`, Revisions-Tags und Schutz stabiler Versionen übernehmen. Runner-Vertragslabel und Vertrags-Aliasse nur für Runner setzen.
- Kompatibilität der Verwaltungs-API separat melden. Bei unbekannter API-Version Änderungen sperren und den Grund anzeigen. Controller-Backup enthält Konfiguration und Pin-Wünsche. Cache-Dateien bleiben separat und wiederherstellbar durch erneuten Bezug, solange die Quelle verfügbar ist. Wiederaufbau aus leerem Volume testen.

## 4. Reihenfolge der Einführung und Rückweg

| Schritt | Umfang | Vor dem nächsten Schritt prüfen |
|---|---|---|
| 1 | R0 und R1 als erste zwei Änderungen, ohne neue Profile zu aktivieren | Rechte, Slots, Cache-Schlüssel, Cleanup und Wiederanlauf stimmen mit dem bisherigen System überein. |
| 2 | R2 bis R4 auf einem Pilot-Host. Controller aktualisieren, Host pausieren und leerlaufen lassen, Agent aktualisieren, Profile ergänzen, frischen Bericht prüfen, wieder freigeben. | Node/Playwright und Python aus dem ersten Meilenstein sowie ein Docker-Build laufen ohne zentralen Cache. Alte Labels laufen weiter. |
| 3 | C1 bis C3 samt CI und erstem Playwright-Adapter. Auf zwei Hosts mit leerem lokalem Browserbestand einschalten. | Ein externer Abruf je identischem Archiv, auch bei fünf gleichzeitigen Anfragen. Manipulierte oder unvollständige Dateien werden verworfen. |
| 4 | C4 einzeln je Quelle freigeben. In jedem Pilotprojekt Setup-Schritte ergänzen und mit altem sowie neuem Label prüfen. | Kalte und warme Laufzeit, externe Bytes, Trefferquote und Fehler gegen R0 vergleichen. Bei Regression betroffene Quelle abschalten und Ursache klären. |
| 5 | General-Jobs nach Bedarf auf Linux, Setup oder Docker verteilen. Android erst nach erfolgreichem Flutter-Build mit projektspezifischem JDK, SDK, NDK, Gradle und geklärten Lizenzen umstellen. | Für jedes betroffene Repository sind Workflow, Ersatzlabel, Verantwortliche und Rückweg dokumentiert. Keine wartenden oder laufenden Jobs für ein abzuschaltendes Profil. |
| 6 | README, Wiki, Beispielkonfigurationen und Migrationshinweise aktualisieren. Veraltete Images erst nach angekündigter Übergangsfrist und Prüfung auch selten laufender Workflows ausmustern. | Entfernung separat als inkompatible Änderung veröffentlichen. Historische Versionen und Tags lesbar halten. |

**Rückweg pro Störung**

- **Quelle oder Cache defekt** — Adapter für neue Jobs deaktivieren, geänderte Konfiguration ausrollen und im Host-Bericht prüfen. Betroffene Jobs mit Direktbezug erneut starten. Bei Integritätsverdacht erst Ursache und lokale Kopien prüfen.
- **Workflow inkompatibel** — Vorherigen Workflow samt Label wiederherstellen. Die bisherigen Profile und Image-Digests während des Pilotbetriebs verfügbar halten.
- **Host-Update defekt** — Starts pausieren, laufende Jobs abschließen lassen, vorherige Host-Konfiguration und passende Images wiederherstellen. Vor einem Agent-Downgrade neue Konfigurationsfelder entfernen. Erst nach gültigem Bericht wieder freigeben.
- **Controller-Update defekt** — Vorab gesicherten Stand und dazu passende Version mit pausierten Starts wiederherstellen. GitHub-Registrierungen, offene Aufträge und Agent-Berichte vor der Freigabe abgleichen.

## 5. Abnahme je Änderung

Für Codeänderungen je nach betroffenem Bereich die Prüfungen aus der [Entwicklungsanleitung](../README.md#build-the-web-ui-and-run-the-tests) ausführen.

```sh
python3 -m unittest discover -s .github/scripts
npm --prefix internal/webui ci
npm --prefix internal/webui test
npm --prefix internal/webui run build
go test ./...
```

Zusätzliche Integrationstests mit lokalem Testserver und isolierten Linux-Hosts einplanen.

- [ ] Alte und neue Controller-/Agent-Kombinationen, fehlendes Inventar, Profil-Update, Neustart während einer Reservierung und Rückkehr zur alten Konfiguration.
- [ ] Linux ohne sudo, Setup ohne Docker, eigener Docker-Daemon mit gemeinsamen Limits, zwei Slots, Abbruch und Wiederanlauf ohne fremde Dateien.
- [ ] Zwei Installationen, private Registry, abweichender tatsächlicher Job, gesperrte interne Downloadziele und verweigerte Verwaltung aus dem Runner.
- [ ] Kaltstart, Treffer, parallele Downloads, Netzwerkabbruch, voller Datenträger, Neustart während des Schreibens, veraltete Metadaten und beschädigter Inhalt.
- [ ] Vorladen, Pin, Löschen einer Version, Leeren einer Quelle und des Gesamtbestands während laufender Abrufe. Deutsche und englische Bestätigungen sowie Fehleranzeigen.
- [ ] Alte und neue Versions-Snapshots, reiner Cache-Push, Linux-Basisänderung ohne Cache-Bump, erneuter Build, Stable-Übernahme und unveränderte Versionen bei reinen Dokumentationsänderungen.
