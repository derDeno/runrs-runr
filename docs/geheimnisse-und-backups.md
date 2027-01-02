# Provider-Schlüssel und verschlüsselte Backups

## Erstinstallation

Der Managed Controller benötigt für Proxmox einen externen Schlüssel. Die Sicherung benötigt einen eigenen Schlüssel, auch bei Installationen ohne VM-Pools. Der laufende Controller benötigt keinen Zugriff auf den Backup-Schlüssel.

Die Beispiele verwenden ein geschütztes Verzeichnis `/keys` außerhalb des Controller-Volumes `/state`. Die Verzeichnisse für Schlüssel und Sicherungen vorab mit eingeschränkten Zugriffsrechten anlegen. Die Befehle mit dem Betriebskonto ausführen, das auf die jeweiligen Dateien zugreifen darf.

```sh
statectl -data=/state keygen /keys/provider-v1.key
statectl -data=/state keygen /keys/backup-v1.key
export RUNRS_PROVIDER_KEY_FILE=/keys/provider-v1.key
export RUNRS_BACKUP_KEY_FILE=/keys/backup-v1.key
```

Jede Schlüsseldatei enthält 32 zufällige Bytes. Zulässig sind reguläre Dateien mit Modus `0600` oder `0400`. Symbolische Links als Schlüsseldatei werden abgewiesen. Bereits vorhandene Schlüssel werden nicht überschrieben. In Containern nur die jeweils benötigten Dateien schreibgeschützt einbinden und die Pfade innerhalb des Containers angeben. `RUNRS_PROVIDER_KEY_FILE` auch im Controller-Dienst setzen. Wiederherstellungskopien der Schlüssel getrennt vom Volume und den Archiven verwahren. Ohne den passenden Backup-Schlüssel ist das Archiv nicht lesbar.

Der Controller verschlüsselt Proxmox-Betriebs- und ACL-Token mit AES-256-GCM in `provider-secrets.enc`. Die Datenbanken im laufenden Betrieb, externe SSH-Schlüssel, die CLI-Konfiguration und weitere Dateien bleiben separat zu schützen. Insbesondere kann `setup.db` GitHub-App-Zugangsdaten enthalten. Das Datenvolume und temporäre Datenbankkopien entsprechend schützen.

## Bestehende Installation umstellen

Den Controller stoppen, laufende `hostctl`-Befehle beenden und eine geschützte Rückfallkopie des bisherigen Volumes samt `provider-secrets/` anlegen. Die Schlüssel wie oben einrichten. Nur bei vorhandenem Altverzeichnis ausführen.

```sh
statectl -data=/state migrate-secrets
```

Der Befehl prüft die Referenzen in `setup.db`, schreibt die verschlüsselte Datei, liest sie zur Kontrolle zurück und entfernt erst dann die alten Token-Dateien. Das Verzeichnis muss privat sein. Nicht zugeordnete Dateien, fehlende Tokens und abweichende Inhalte zuerst klären. Bei Unterbrechung mit noch vorhandenem Altverzeichnis den Befehl mit demselben Schlüssel wiederholen. Der Controller verwendet keine Klartextdateien als Ersatz. Alte Sicherungen und Dateisystem-Snapshots können weiterhin Klartext enthalten.

## Sichern und prüfen

Bei gestopptem Controller und beendetem `hostctl` ausführen. Für Backups mit Proxmox müssen beide Schlüssel verfügbar und verschieden sein.

```sh
statectl -data=/state backup /backups/controller-001.sio
statectl -data=/state verify /backups/controller-001.sio
```

Die Sicherung enthält die SQLite-Snapshots und genau die von der gesicherten Konfiguration referenzierten Provider-Tokens. Fehlende Tokens verhindern das Backup. Die komprimierten Daten werden beim Schreiben mit MinIO SIO im Format DARE 2.0 mit AES-256-GCM verschlüsselt. Vorhandene Archive werden nicht überschrieben. Schlüsseldateien, externe Konfiguration, Agentenverzeichnisse und VM-Abbilder separat verwalten.

`verify` benötigt nur den Backup-Schlüssel. Der Befehl prüft den vollständigen Datenstrom, die SQLite-Datenbanken und die Token-Zuordnung in einem temporären Verzeichnis unter `-data`. Bei Erfolg endet er mit Status 0. Für die Prüfung eines Archivs während des laufenden Betriebs ein separates geschütztes Arbeitsverzeichnis als `-data` verwenden. Ausreichend freien Platz für die entpackten Datenbanken vorhalten.

## Schlüssel wechseln

Vor dem Wechsel eine Sicherung erstellen und prüfen. Den Controller gestoppt lassen. `RUNRS_PROVIDER_KEY_FILE` zeigt während der Rotation auf den bisherigen Schlüssel.

```sh
statectl -data=/state keygen /keys/provider-v2.key
statectl -data=/state rotate-secrets /keys/provider-v2.key
export RUNRS_PROVIDER_KEY_FILE=/keys/provider-v2.key
statectl -data=/state backup /backups/controller-002.sio
statectl -data=/state verify /backups/controller-002.sio
```

Der Befehl ersetzt den verschlüsselten Speicher atomar. Den neuen Pfad für den Controller-Dienst übernehmen und den bisherigen Schlüssel bis zur bestätigten Umstellung geschützt aufbewahren. Die API-Tokens selbst bleiben unverändert. Bei einem Token-Wechsel die Zugangsdaten zusätzlich in Proxmox und der Webverwaltung aktualisieren.

Für neue Backup-Schlüssel mit `keygen` eine weitere Datei erzeugen und `RUNRS_BACKUP_KEY_FILE` vor dem nächsten Backup ändern. Bestehende Archive behalten ihren bisherigen Backup-Schlüssel. Die Zuordnung von Archiv und Schlüsselversion dokumentieren und den Schlüssel für die gesamte Aufbewahrungsfrist verfügbar halten.

## Wiederherstellen

Den alten Controller stoppen. Ein leeres Ziel, den Backup-Schlüssel des Archivs und für Proxmox den gewünschten Provider-Schlüssel des Ziels verwenden. Dieser darf neu sein.

```sh
export RUNRS_BACKUP_KEY_FILE=/keys/backup-v1.key
export RUNRS_PROVIDER_KEY_FILE=/keys/provider-v2.key
statectl -data=/restored-state restore /backups/controller-001.sio
```

Der Restore prüft das Archiv und verschlüsselt die Tokens mit dem Zielschlüssel. Neue Starts und Provider-Schreibzugriffe bleiben gesperrt. Den Controller mit dem Zielschlüssel starten und die [Wiederanlaufprüfung](vm-pools-web.md#freigabe-nach-backup-restore) abschließen. Seit der Sicherung widerrufene Tokens und geänderte Berechtigungen prüfen.

Nur für vertrauenswürdige historische Klartextarchive gibt es `statectl -data=/restored-state restore-legacy /backups/controller.tar.gz`. Bei Proxmox das separat gesicherte passende Verzeichnis `provider-secrets/` ins Ziel übernehmen und dort vor dem Start `migrate-secrets` ausführen. Der normale Restore akzeptiert ausschließlich verschlüsselte Archive.
