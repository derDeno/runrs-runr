# Migration der Linux-Jobs

## Phase 8 – Von Containern zu VM-Pools

Die aktiven Workflows dieses Repositorys verwenden GitHub-gehostete Runner. Für externe Projekte liegen hier keine bestätigten Laufdaten, Freigaben oder Abschalttermine vor. Die folgenden Pools und Labels sind Vorschläge. Der Controller legt sie durch diese Beispiele nicht an. Selbst verwaltete Macs behalten ihren bisherigen Ausführungsweg.

| Projekt und Job | Bisherige Labels zur Auswahl | Pool und neues Label | Pool-Revision und Template-Digest | Vergleich am selben Commit | Rückweg |
|---|---|---|---|---|---|
| General / node | `rr-general`, `rr-linux` | linux-medium / `rr-vm-linux-medium` | offen | [General](../examples/pilot-general-migration.yml) und VM / node, ausstehend | Node-Workflow mit bisherigem Label |
| General / setup | `rr-general`, `rr-linux-setup` | linux-setup / `rr-vm-linux-setup` | offen | General und VM / setup, ausstehend | Systempakete und Browser-Setup samt Label zurücksetzen |
| General / docker | `rr-general`, `rr-linux-docker` | linux-docker / `rr-vm-linux-docker` | offen | General und VM / docker, ausstehend | Workflow mit privatem Daemon und bisherigem Label |
| Flutter-Projekt / debug-apk | `rr-android`, ggf. `rr-linux-setup` | android / `rr-vm-android` | offen | [Android](../examples/pilot-android-migration.yml) und VM / android, ausstehend | freigegebenes SDK, Workflow und altes Label wiederherstellen |

### Einen Job vergleichen

1. Für jede tatsächlich genutzte Route im Zielprojekt den bisherigen Workflow-Commit, die Konfiguration, den Image-Digest und den Runner-Vertrag sichern. [Pool einrichten](vm-pools-web.md), die private Gruppe und eindeutige Labels prüfen. Die Pool-Revision und den 40-stelligen Template-Digest des verwendeten Gasts unter **Instanzen** ablesen. Ein erneuter Template-Bau oder eine geänderte Pool-Revision erfordert einen neuen Vergleich.
2. [VM-Pilot](../examples/pilot-vm-migration.yml) und den passenden bisherigen Vergleich nach `.github/workflows/` des freigegebenen Projekts übernehmen. Die Skripte und Lockfiles unter `examples/profile-migration/` mitnehmen. `rr-pilot` und die festen Labels an die tatsächliche Installation anpassen. Nur von geprüften Commits auslösen. Keine Veröffentlichungen oder Produktivzugriffe freischalten.
3. Am gleichen Commit erst das bisherige Label und danach genau eine VM-Variante starten. Im General-Beispiel denselben Wert für `workload` auswählen, da `all` weiterhin die gesamte Container-Matrix startet. Dort wählt `legacy=true` General, sonst die universellen Containerprofile. Beim Android-Beispiel wählt `candidate=false` Android. Beide Lauf-IDs, Job-IDs, Versuche, Architektur, Laufzeit, Ressourcenverbrauch, Cachezustand und Artefakte festhalten. Danach die realen Projektjobs einschließlich seltener Trigger vergleichen. Ein erfolgreicher Beispieljob allein genügt nicht.
4. Erst nach fachlicher Freigabe den Projektworkflow mit allen benötigten Setup-Schritten und dem neuen Label gemeinsam umstellen. Den alten Weg verfügbar halten. Bei einer Regression den geprüften Workflow-Stand samt Label wiederherstellen, ausstehende neue Aufträge prüfen und den betroffenen Pool über **Leerlaufen** zurückfahren. Bei gemeinsam genutzten Pools vorher alle Nutzer koordinieren. Laufende Jobs, Bereinigung und VM-Entsorgung kontrollieren. Auf dem alten Weg einen neuen Lauf prüfen.

### Reihenfolge und Voraussetzungen

- **Node** zuerst ohne zusätzliche Rechte testen. Das Gastkonto bleibt unprivilegiert. Bei schreibgeschütztem System muss der Toolcache im beschreibbaren Runner-Verzeichnis liegen.
- **Setup** erst nach Node freigeben. Python 3, `tree` und die Systembibliotheken für Chromium im Template bereitstellen. Der Job installiert den Browser in sein eigenes Verzeichnis. Jobs mit weiterem Bedarf an sudo bleiben bis zur gesonderten Prüfung auf dem alten Weg.
- **Docker** erst nach Setup freigeben. Das Standardtemplate bietet keinen Daemon. Der Vergleich benötigt eine gesondert geprüfte, nur in dieser VM laufende Rootless-Engine am benutzereigenen Socket `/run/user/<UID>/docker.sock`, Docker CLI, Compose und Buildx. Erst dann `RUNRS_VM_ROOTLESS_DOCKER_APPROVED=true` setzen. Keinen Hostsocket einbinden und keine Gruppenrechte hinzufügen. Der Test baut ein Image. Services, Compose und Container-Jobs projektbezogen abnehmen.
- **Android** zuletzt auf AMD64 prüfen. Die [SDK- und Lizenzvorgaben](#android-vor-der-umstellung-prüfen) gelten auch im Gast. Zusätzlich `RUNRS_ANDROID_PACKAGE` auf die erwartete Paketkennung der Debug-Variante setzen. Beide Projekt-APKs auf Lesbarkeit, Paketkennung und Inhalt prüfen und beide SHA-256-Werte aufzeichnen. Die Digests müssen bei nicht reproduzierbaren Builds nicht identisch sein. CPU, RAM und Disk unter Last messen und gegen das Poolbudget prüfen.

### Nachweise vor der Entfernung prüfen

Eine Kopie der [Inventur](../examples/profile-migration/inventory.json) pro gemeinsam auszumusterndem Bestand pflegen. Die vier Beispielzeilen durch alle tatsächlich betroffenen Kombinationen aus Repository, Workflow, Job und Trigger ersetzen. Matrixvarianten im Jobnamen unterscheiden. Für jeden Eintrag in `evidence` auf Vergleichsbericht, verantwortliches Team, geprüfte Rechte, Ressourcenmessung und Freigabe verweisen. In `rollback_config` den gesicherten Konfigurationsstand inklusive Vertrag angeben. Keine Geheimnisse eintragen.

Die Zeitpunkte mit Zeitzone angeben, beispielsweise `2027-02-01T10:00:00Z`. Nach Ablauf der angekündigten Frist die Zahlen aus GitHub, **Runners**, **Assignments** und **Instanzen** abgleichen. Auch ausstehende Bereinigungen, unterbrochene Vorgänge und widersprüchliche Inventare prüfen. Bei fehlendem Zugriff Zähler unbekannt lassen. Für `history_readable` historische Veröffentlichungen und Snapshots einschließlich alter Varianten ohne Cache prüfen.

```sh
python3 examples/profile-migration/retirement.py pfad/zur/inventur.json
```

Der lokale Prüfer liest ausschließlich die Datei. Er kann die Vollständigkeit des Inventars, externe Laufdaten und Teamfreigaben nicht selbst bestätigen. Als lokale Vorsichtsmaßnahme akzeptiert er die Schlusszählung höchstens 15 Minuten lang. Bei neuen Aufträgen sofort erneut prüfen. Exitcode 1 bedeutet fehlende oder widersprüchliche Nachweise, 2 einen Lesefehler oder ungültiges JSON. Exitcode 0 erlaubt die separate Release-Prüfung. Das Werkzeug ändert keine Routen und entfernt keine Komponenten.

Bis zur [gesonderten inkompatiblen Veröffentlichung](#veröffentlichung-und-rückweg) bleiben alle bestehenden Labels, Images, Runner-Verträge und Wiederherstellungsmöglichkeiten erhalten.

## Bisheriger Containervergleich (Phase 5)

Die beiden Containerbeispiele liegen außerhalb von `.github/workflows` und starten nur manuell. In den aktiven Workflows dieses Repositorys gibt es keine direkten Verweise auf `rr-general` oder `rr-android`. Externe Projekte, Verantwortliche und produktive Warteschlangen sind noch offen. Beide bisherigen Profile bleiben verfügbar.

## Welches Label braucht der Job?

| Workflow und Job | Bisher | Kandidat | Zuständige Rolle | Rückweg im Beispiel |
|---|---|---|---|---|
| [General](../examples/pilot-general-migration.yml) / node – npm und Unit-Tests | rr-general | rr-linux | Projektteam | legacy aktivieren |
| General / setup – Systempakete, Python und Chromium | rr-general | rr-linux-setup | Team für Browser-Tests | legacy aktivieren |
| General / docker – Buildx und privater Docker-Daemon | rr-general | rr-linux-docker | Team für Container-Builds | legacy aktivieren |
| [Android](../examples/pilot-android-migration.yml) / debug-apk – Flutter-App | rr-android | rr-linux-setup auf AMD64, nach Abnahme | Android-Team und Lizenzverantwortliche | candidate deaktivieren |

Das kleinste passende Profil wählen. Reine Node-Jobs brauchen weder sudo noch Docker. Bei Docker-Diensten oder Compose das Docker-Profil wählen und die Dienste des Projekts zusätzlich testen. Nur vertrauenswürdige Projekte für sudo und Docker zulassen.

## Lokaler Vergleich

**Lokaler Teststand** — Alle drei Fälle bestanden auf General und dem jeweiligen Zielprofil unter Linux ARM64 und emuliertem AMD64. Der Folgetest mit frischem Container bestand auf beiden Architekturen. Auf macOS bestanden der Flutter-Widget-Test, der Bundle-Build und die Negativtests. Beide Workflow-Dateien bestanden actionlint. Eine Projekt-APK und echte GitHub-Läufe stehen aus.

Im Repository-Stamm mit Python 3, Docker, Buildx und Internetzugang ausführen. Für fremde Architekturen muss Emulation eingerichtet sein. Für General und Docker startet das Skript pro Job einen privilegierten Docker-in-Docker-Container. Nur auf einem dafür vorgesehenen lokalen Docker-System ausführen. Der Job bekommt ausschließlich den privaten Socket über ein temporäres Volume.

```sh
docker pull docker:29.10.2-dind
for arch in arm64 amd64; do
  docker buildx bake --load --set "*.platform=linux/$arch" \
    --set "linux-runner-base.tags=runrs-runr-linux:phase5-$arch" \
    --set "general.tags=runrs-runr-general:phase5-$arch" linux-runner-base general
  python3 examples/profile-migration/local.py --arch "$arch" --general
  python3 examples/profile-migration/local.py --arch "$arch"
  python3 examples/profile-migration/local.py --arch "$arch" --job setup --project node22
done
```

Das Standardprojekt verwendet Node.js 24.12.0 und Playwright 1.62.1. Die Variante `--project node22` erstellt eine zweite Projektkopie im temporären Jobverzeichnis mit Node.js 22.14.0 und Playwright 1.52.0. Beide führen den Chromium-Klicktest ohne zentralen Cache aus.

Mit `--job node`, `--job setup` oder `--job docker` einen einzelnen Fall wiederholen. Die Tests prüfen Rechte und Socket-Zugriff, installieren die im Lockfile festgelegten npm-Pakete, bedienen Chromium und prüfen das gebaute Image. Chromium verwendet ein eigenes Verzeichnis pro Job, da das vorinstallierte Browser-Verzeichnis in General schreibgeschützt ist. Nach dem Setup prüft ein frischer Linux-Container, dass das installierte Paket `tree` fehlt.

Der lokale Test verwendet die Ressourcenwerte aus [linux-profiles-agent.json](../examples/linux-profiles-agent.json). CPU und RAM gelten hier für Job und Daemon getrennt. Der Daemon läuft nativ, auch bei emuliertem AMD64-Job. Agent, Registrierung, gemeinsames Ressourcenlimit, Routing und [Cache-Messungen](cache-pilot.md) müssen separat auf Pilot-Hosts geprüft werden.

## Android vor der Umstellung prüfen

Mit Flutter 3.50.1, Python 3 und jq erzeugt `python3 examples/profile-migration/flutter-smoke.py` eine temporäre App, führt den Widget-Test aus und baut ein Flutter-Debug-Bundle. Der Test prüft auch, dass eine falsche Gradle-Prüfsumme und fehlende Lizenzfreigabe den APK-Build sperren. Er installiert kein SDK und akzeptiert keine Lizenzen.

Für die spätere Abnahme im tatsächlichen Flutter-Projekt gelten folgende Schritte.

1. [android.json](../examples/profile-migration/android.json) mit dem Projekt abgleichen. Das Beispiel verwendet JDK 21, API 36, Build Tools 36.0.0, NDK 28.2.13676358, CMake 3.22.1 und Gradle 9.5.0-all. Die Gradle-Konfiguration der App auf die tatsächlich verwendeten Versionen prüfen. In `android/gradle/wrapper/gradle-wrapper.properties` die passende `distributionUrl` und verifizierte `distributionSha256Sum` setzen. `pubspec.lock` einchecken. Bei Flavors den Build-Befehl und APK-Pfad anpassen.
2. Lizenzfreigabe und zulässige Bereitstellung des SDK dokumentieren. Erst danach die Repository-Variable `RUNRS_ANDROID_LICENSES_APPROVED=true` setzen. Für den Kandidaten ein genehmigtes Linux-x64-Archiv (tar.gz) per direkter HTTPS-URL in `RUNRS_ANDROID_SDK_URL` und dessen unabhängig geprüfte SHA-256 in `RUNRS_ANDROID_SDK_SHA256` hinterlegen. Keine Zugangsdaten in der URL. Das Archiv enthält direkt die SDK-Verzeichnisse einschließlich `licenses`, `platforms`, `platform-tools`, `build-tools`, `cmdline-tools/latest`, `ndk` und `cmake`. Fehlt eine Freigabe, bleibt Android unverändert.
3. Eine AMD64-Pilotgruppe und ausreichend Kapazität für Archive, entpackte Tools und Build vorsehen. Das Beispielprofil Setup bietet 3 GiB RAM und prüft auf 8 GiB freien Speicher, Android bisher 4 und 12 GiB. Verbrauch und Spitzenlast am Projekt messen.
4. Zuerst mit `candidate=false`, dann mit `candidate=true` denselben Commit testen. Beide Läufe müssen die Projekttests bestehen und eine lesbare Debug-APK mit erwarteter Paketkennung erzeugen. Das Skript protokolliert Paketinformationen und SHA-256. Projektspezifische Integrations- und Release-Tests separat abnehmen. Das lokale Flutter-Bundle allein genügt nicht.

## Pro Projekt protokollieren

Für einen späteren Pilotlauf die passende YAML-Datei nach `.github/workflows/` und [profile-migration](../examples/profile-migration/) nach `examples/profile-migration/` im Zielprojekt übernehmen. Gruppe `rr-pilot` anpassen. Für den General-Vergleich einmal mit und einmal ohne `legacy` starten. Danach die tatsächlichen Projektjobs mit ihren Setup-Schritten auf beiden Labels vergleichen.

| Repository, Commit | Workflow, Job, Trigger | Gruppe, altes → neues Label | Verantwortliche Person | Vergleichsläufe, R0, Freigabe | Rückweg, geprüfter Commit | Wartend / laufend, Zeitpunkt |
|---|---|---|---|---|---|---|
| offen | offen | offen | offen | ausstehend | offen | ungeprüft |

Je Job eine Zeile ausfüllen. Auch wiederverwendbare Workflows, dynamische Labels und Zeitpläne erfassen. Bei Fehlern den bisherigen Workflow samt Setup und Label wiederherstellen und einen neuen Lauf auf dem zurückgesetzten Stand starten. Vor einer späteren Abschaltung alle betroffenen Repositories und die Controller-Warteschlange prüfen. Erst bei null wartenden und null laufenden Jobs für das alte Profil und nach der Übergangsfrist aus Phase 6 die Entfernung separat planen.

## Phase 6 – Übergang und spätere Ausmusterung

**Stand im lokalen Branch** — Die [Wiki-Seite](wiki/Linux-runner-migration.md) liegt als Entwurf vor. Die [Einstiegskonfiguration](../examples/host-agent.json), der [Scheduler](../examples/pilot.json) und der [manuelle Testjob](../examples/pilot-workflow.yml) verwenden gemeinsam einen Slot auf `rr-linux`. Bestehende Installationen behalten ihre Auswahl. Es gibt keinen angekündigten Abschalttermin.

### Bestandsaufnahme

1. Pro Installation und Runner-Gruppe die zugelassenen Repositories erfassen. Im jeweiligen Checkout mit `git grep -nE 'rr-(general|android)|runs-on:|uses:|schedule:|workflow_dispatch:|workflow_call:' -- .github/workflows` beginnen. Auch Release-Branches, geteilte Workflows und externe Aufrufer prüfen. Matrixwerte, Eingaben, Variablen und abweichende Labels aus der Controller-Konfiguration auflösen.
2. Ergebnisse mit der Jobhistorie und den zuständigen Teams abgleichen. Auch monatliche Builds, manuell ausgelöste Releases, Wiederholungen und seltene Wartungsjobs in die Tabelle aufnehmen. Bei fehlendem regulärem Lauf den konkreten Job kontrolliert im Pilotprojekt nachstellen. Ohne belastbaren Nachweis bleibt das Profil verfügbar.
3. Pro Projekt alten und neuen Lauf, Ergebnisse, Laufzeit, externe Bytes, Freigabe und Rückweg dokumentieren. Für Android gelten zusätzlich die APK- und Lizenzprüfungen. Vor der Bekanntgabe einen Zeitraum festlegen, der die relevanten Ausführungszyklen abdeckt.

### Vorlage für die Ankündigung

> Ab [Beginn mit Zeitzone] können [Teams] die Jobs [Workflows] von [bisheriges Label und Image] auf [Ersatzlabel und Setup] umstellen. Das bisherige Profil bleibt mindestens bis [Ende mit Zeitzone] verfügbar. Bitte meldet Vergleichsläufe und offene Probleme bis [Termin] an [Kontakt]. Bei Fehlern stellt [Verantwortliche Person] [Workflow-Stand und Label] wieder her. Die Abschaltung erfolgt erst nach gesonderter Freigabe.

### Freigabe je altem Profil

| Nachweis | General | Android |
|---|---|---|
| Alle Projekte einschließlich seltener Jobs zugeordnet und abgenommen | offen | offen |
| Übergangsfrist angekündigt und abgelaufen | offen | offen |
| Wartende und laufende Jobs, Reservierungen und Cleanup geprüft | ungeprüft | ungeprüft |
| Rückweg mit gespeichertem Image-Digest und Konfiguration getestet | offen | offen |
| Entscheidung | beibehalten | beibehalten |

Nach Fristende GitHub und Controller unmittelbar vor der Änderung erneut abgleichen. In **Operations → Runners** auch wartende Jobs ohne geeigneten Host prüfen. Unter **Assignments** tatsächliche Jobzuordnung, offene Reservierungen und ausstehendes Cleanup kontrollieren. Zeitpunkt und Zähler im Projektprotokoll festhalten. Bei neuer Nutzung oder fehlenden Daten die Abschaltung verschieben.

### Veröffentlichung und Rückweg

Die spätere Entfernung als eigene inkompatible Änderung mit einem Commit wie `feat(runner)!: retire the General image` oder einem `BREAKING CHANGE:`-Footer veröffentlichen. Betroffene Komponenten, Ersatzlabels und letzten kompatiblen Stand in den Release-Hinweisen nennen. Alte `builds/v*`-Tags und deren JSON-Inhalt unverändert lassen. Historische Snapshots mit und ohne Cache sowie mit General und Android weiterhin einlesen können. Numerische Image-Tags, Revisions-Tags und benötigte Digests für den Rückweg aufbewahren. Vor Freigabe den alten Stand anhand der aufgezeichneten Digests prüfen.

Bei einer Regression Starts pausieren, laufende Jobs und Cleanup abwarten, vorherige Profilkonfiguration samt passenden Images wiederherstellen und den frischen Host-Bericht prüfen. Workflow und Label gemeinsam zurücksetzen. Erst danach Starts freigeben und einen neuen Testlauf auslösen.
