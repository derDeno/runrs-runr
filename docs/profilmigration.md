# Phase 5 – General und Android lokal vergleichen

Die beiden Beispiele liegen außerhalb von `.github/workflows` und starten nur manuell. In den aktiven Workflows dieses Repositorys gibt es keine direkten Verweise auf `rr-general` oder `rr-android`. Externe Projekte, Verantwortliche und produktive Warteschlangen sind noch offen. Beide bisherigen Profile bleiben verfügbar.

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
