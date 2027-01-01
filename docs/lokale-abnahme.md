# Lokale Prüfung der sechs Phasen

Grundlage ist die [Reihenfolge der Einführung](universelle-runner-und-cache.md#4-reihenfolge-der-einführung-und-rückweg). Die Tests liefen auf macOS mit einem lokalen Linux-Docker-System auf ARM64. AMD64-Jobcontainer wurden emuliert. Alle Dienste, Projekte und Testdaten für die Versuche waren lokal. Öffentliche Paketquellen lieferten die Testartefakte.

| Phase | Lokal nachgewiesen | Vor dem produktiven Einsatz offen |
|---|---|---|
| 1 – Bestehendes Verhalten | Regressionstests für alte Profil-Hashes, getrennte Cache-Verzeichnisse, Slots, Neustart und reservierte Jobs. Getrennte Installationen und kaltes sowie warmes npm im General-Integrationstest. | Historische R0-Messungen der tatsächlichen Linux-, General- und Android-Projekte. |
| 2 – Linux-Profile | Auf beiden Architekturen liefen Node 24 mit Playwright 1.62.1 und Node 22 mit Playwright 1.52.0 auf demselben Linux-Image je Architektur. Chromium-Klicktest, Python und APT, frischer Folgejob, Buildx. Unter ARM64 zusätzlich Agent mit privatem Docker-Daemon und zwei parallelen Ressourcenbudgets. | Profil-Update im Betrieb mit echten älteren Agenten, Host-Berichten und GitHub-Zuordnung. |
| 3 – Zentraler Cache | Lokales TLS, zwei Browserrevisionen, fünf parallele Anfragen mit einem Abruf im Go-Test, Neustart, beschädigte und unvollständige Dateien, schreibgeschützter Index, deaktivierte Quelle bei laufender ETag-Prüfung. Vorschau für Paket, Quelle und Gesamtbestand mit Pins und aktiven Zugriffen. | Zwei eigenständige Hosts, reale Netztrennung und Ausfalltests bei vollgeschriebenem Volume und hartem Prozessabbruch. |
| 4 – Weitere Quellen | [30 Messläufe](cache-pilot.md#reproduzierbare-lokale-messung) über fünf Quellen, zwei Architekturen und drei Betriebsarten. Bei allen zehn warmen Läufen null externe Antwortbytes laut Cache. Für Flutter, Android, Maven und Gradle wurden kontrollierte Testdateien geprüft. | Freigaben pro Quelle und Projekt, Originalartefakte der zusätzlichen SDKs, Versions- und Lizenzprüfung sowie Vergleich mit R0. |
| 5 – Migration | General und die drei Linux-Profile bestanden die [Vergleichstests](profilmigration.md). Flutter-Widget-Test und Debug-Bundle bestanden. Falsche Gradle-Prüfsumme und fehlende Lizenzfreigabe blockieren den APK-Build. | Pro Projekt Verantwortliche, Rückweg und Vergleichsläufe erfassen. Android benötigt die freigegebene Toolchain und erfolgreiche Projekt-APKs. |
| 6 – Übergang | README, [Wiki-Entwurf](wiki/Linux-runner-migration.md), Beispiele, Workflow-Syntax, Release-Regeln und lokale historische Versions-Tags geprüft. | Wiki veröffentlichen, seltene Jobs und Warteschlangen prüfen, Übergangsfrist ankündigen und abwarten. General und Android bleiben aktiv. |

## Zusätzliche Prüfungen

Die [Entwicklungsanleitung](../README.md#build-the-web-ui-and-run-the-tests) beschreibt den UI-Build und die Linux-Integrationstests. Die üblichen Go-Tests überspringen Tests ohne die erforderlichen Docker-Variablen. Deshalb liefen zusätzlich sieben Tests in einem temporären Linux-System mit eigenem Docker-Daemon und eigenem cgroup-Namensraum. Der Testagent lief als UID und GID 10001. Der Arbeitsbereich lag auf ext4. Die Registry war ausschließlich in der Testumgebung erreichbar.

- `TestUniversalLinuxProfiles` und `TestDockerRunnerLifecycle` prüfen Rechte, Toolverzeichnis, Paketinstallation, Socket und das Aufräumen eines Runners mit absichtlich ungültiger JIT-Konfiguration.
- `TestManagedGeneralSharedBudget` und `TestManagedGeneralIndependentCapabilities` prüfen zwei getrennte Budgets, gemeinsame Limits pro Job und unabhängige Freigaben für sudo, Caches und Docker.
- `TestManagedGeneralAPT` und `TestManagedGeneralDockerLifecycle` prüfen APT, root-eigene Dateien, Compose mit PostgreSQL, lokale Registry, Buildx und npm. Im letzten Lauf benötigte npm kalt 159 ms und warm offline 114 ms. Das sind Einzelmessungen des Testprojekts.
- `TestManagedGeneralEngineExit` prüft den sofortigen Fehler bei einem während des Starts beendeten privaten Docker-Daemon.

Weitere lokale Prüfungen im Repository-Stamm erfolgen mit folgenden Befehlen.

```sh
go test -count=1 ./...
go test -race -count=1 ./internal/cache ./cmd/runrs-runr-controller
go vet ./...
python3 -m unittest discover -s .github/scripts
docker compose -f compose.controller.yaml config -q
docker compose -f compose.controller.yaml --profile cache config -q
docker compose -f compose.clients.yaml --profile '*' config -q
docker buildx bake --load cache
```

Der Race-Detector lief auf macOS. Die Go-Suite lief zusätzlich unter Linux ARM64. Die CI-Versuche verwenden temporäre Git-Repositories und lokale Testdaten. Es wurden keine externen Workflows gestartet und keine Profile oder Tags ausgemustert.
