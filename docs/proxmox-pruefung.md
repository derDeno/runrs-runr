# Proxmox VE vor dem Pilotlauf prüfen

Der Controller kann einen konkreten Klonkandidaten mit lesenden API-Aufrufen prüfen. Der Befehl startet keine Listener, öffnet keine Controller-Datenbank und verändert weder VMs noch Berechtigungen. Die Prüfung ist vom [simulierten Poolbetrieb](vm-pool-simulation.md) getrennt.

## Aufruf

Eine lokale Datei `proxmox-check.json` außerhalb des Repositories anlegen. Das folgende Beispiel verwendet einen fiktiven Endpunkt und eine lokale Linux-Bridge.

```json
{
  "Endpoint": "https://pve01.example.org:8006",
  "TokenID": "runrs@pve!pilot",
  "TokenFile": "secrets/pilot-token",
  "CAFile": "pve-root-ca.pem",
  "Target": {
    "Node": "pve01",
    "Storage": "local-lvm",
    "Bridge": "vmbr1",
    "VLAN": 100,
    "Pool": "rr-pilot",
    "TemplateID": 9000,
    "VMID": 9100,
    "Cores": 4,
    "MemoryMiB": 8192,
    "DiskGiB": 64
  }
}
```

- Nur einen genehmigten HTTPS-Ursprung ohne API-Pfad angeben. Der Client setzt `/api2/json` selbst. Er folgt keinen Weiterleitungen und nutzt keine Proxy-Umgebungsvariablen.
- `TokenFile` enthält ausschließlich das Token-Geheimnis eines dedizierten Dienstkontos. Den Zugriff auf diese Datei und die Konfiguration auf den Betreiber beschränken. Die Konfiguration bestimmt, an welchen Server das Token gesendet wird.
- `CAFile` enthält die vertrauenswürdigen Zertifikate im PEM-Format. Die Datei ersetzt den Systemvertrauensspeicher für diese Prüfung. Ohne `CAFile` gelten die Systemzertifikate. Relative Pfade beziehen sich auf das Verzeichnis der JSON-Datei.
- `VLAN` weglassen oder auf 0 setzen, wenn der Gast ungetaggt kommuniziert. `DiskGiB` ist die absolute Zielgröße.

```sh
runrs-runr-controller -proxmox-check /etc/runrs/proxmox-check.json
```

Im Quellverzeichnis funktioniert auch `go run ./cmd/runrs-runr-controller -proxmox-check /etc/runrs/proxmox-check.json`. Die Zeitgrenze beträgt zehn Sekunden pro Aufruf und 45 Sekunden für die gesamte Prüfung.

## Bericht

Der Befehl liefert JSON auf der Standardausgabe. Bei einem Fehler endet er mit Status 1 und einer kurzen Meldung auf der Fehlerausgabe. Lokale Fehler wie eine unlesbare Token-Datei können die Prüfung bereits vor der Berichterstellung beenden. Im Bericht stehen Infrastrukturkennungen. Den Bericht entsprechend vertraulich behandeln.

- `OK` zeigt, ob die Vorprüfung für dieses Ziel bestanden wurde. `Version` nennt die gemeldete PVE-Version. Die Tests verwenden lokale TLS-Testserver. Eine Freigabe für eine konkrete PVE-Version steht noch aus.
- `Inventory` enthält sichtbare Nodes, QEMU-Gäste und Container sowie Angaben zum gewählten Storage, zur Bridge und zur Template-Disk. `Complete` bleibt bewusst falsch, weil [Proxmox die Sicht auf Gäste nach Berechtigungen filtert](https://github.com/proxmox/pve-manager/blob/master/PVE/API2/Cluster.pm). Ein fehlender Eintrag rechtfertigt keine Löschung oder Freigabe.
- `TargetIDAvailable` wird nur bei Bestätigung der angefragten ID durch `GET /cluster/nextid?vmid=…` wahr. Die ID ist damit [zum Prüfzeitpunkt frei](https://github.com/proxmox/pve-manager/blob/master/PVE/API2/Cluster.pm), aber nicht reserviert.
- `Permissions` zeigt pro Aktion das geprüfte Recht, mögliche Pfade und das Ergebnis. `Issues` nennt weitere Hindernisse. Bei einem abgebrochenen API-Aufruf kann der Bericht unvollständig sein.

## Rechte und Pilotgrenzen

Der Client fragt die [effektiven Rechte des Tokens](https://github.com/proxmox/pve-access-control/blob/master/src/PVE/API2/AccessControl.pm) pro Pfad ab. Ein Wert von 0 bei einem vorhandenen Recht bedeutet fehlende Vererbung. Das Recht gilt auf dem abgefragten Pfad.

| Bereich | Prüfung für den Pilotlauf |
|---|---|
| Node und Ressourcenpool | `Sys.Audit` am Node und `Pool.Audit` am Pool |
| Template | Nur `VM.Audit` und `VM.Clone` unter den VM-Rechten |
| Ziel-VM oder Zielpool | `VM.Allocate` für Klon und Löschung, `VM.Audit` zur Kontrolle, `VM.PowerMgmt` für Start und Stopp |
| Zielkonfiguration | `VM.Config.CPU`, `VM.Config.Memory`, `VM.Config.Disk`, `VM.Config.Network` und `VM.Config.Options` |
| Storage | `Datastore.AllocateSpace` und Sicht auf die VM-Disk, aktive Ablage für VM-Images, freier Platz für die Zielgröße |
| Netzwerk | `SDN.Use` auf der lokalen Bridge oder dem angegebenen VLAN |

Die Prüfung orientiert sich an der [QEMU-API](https://github.com/proxmox/qemu-server/blob/master/src/PVE/API2/Qemu.pm) und der [VLAN-Prüfung](https://github.com/proxmox/pve-guest-common/blob/master/src/PVE/GuestHelpers.pm). Sie ist auf einen Vollklon auf dem Quell-Node, ein ausgeschaltetes Template mit genau einem Laufwerk und eine lokale Bridge beschränkt. Zusätzliche Laufwerke, Trunks und abweichende Netzwerke werden beanstandet. Die tatsächliche Kopierfähigkeit des Storage, wirksame Gastrechte nach der Pool-Zuweisung und die Identitätsbindung müssen vor dem produktiven Einsatz gesondert geprüft werden.

Ein erfolgreicher Bericht aktiviert keinen Pool. Vor schreibenden Tests sind die API-Version, der freigegebene Zielbereich und die Rechte erneut zu prüfen.

## Vorschau und kontrollierter Vollklon

Der Pilot ist ein separater CLI-Ablauf. Für jeden schreibenden Schritt sind ein eigener Befehl und der Freigabewert der Vorschau nötig. Der Vollklon bleibt bis zum Startbefehl ausgeschaltet. Die Verbindung wird nicht als aktiver Managed Pool eingetragen.

Vor dem ersten realen Lauf einen Testbereich freigeben, die API der eingesetzten PVE-Version prüfen und das Template gegen Veränderungen während des Versuchs absichern. Eine fremde Kontroll-VM und das Template vor und nach dem Versuch vergleichen. Für jede Infrastruktur dasselbe dauerhafte Datenverzeichnis und denselben `ClusterScope` verwenden. Der Pilot benötigt exklusiven Zugriff auf dieses Verzeichnis. Ein paralleler Controller mit demselben Verzeichnis blockiert den Aufruf.

### 1. Pilot festlegen

Die obige JSON-Datei um das Feld `Pilot` auf derselben Ebene wie `Target` ergänzen. Die Werte sind Beispiele. `TestedVersion` bezeichnet die konkret geprüfte Version des Pilotclusters. Das Beispiel enthält keine Freigabe für eine reale PVE-Version.

```json
{
  "Pilot": {
    "ClusterScope": "lab-a",
    "Owner": "controller-lab",
    "InstanceID": "pilot-0001",
    "TestedVersion": "9.1.1",
    "FirstVMID": 9100,
    "LastVMID": 9109
  }
}
```

Die Ziel-ID muss innerhalb des Bereichs liegen, die Template-ID außerhalb. Eine neue Instanz bekommt eine eigene `InstanceID`. Für den Pilot sind ein Sockel, genau eine passende Netzwerkkarte, ein Laufwerk und deaktivierter Autostart vorgesehen. Die Vorschau lehnt zusätzliche QEMU-Argumente, Hookskripte, PCI- und USB-Durchreichung sowie VirtioFS ab.

### 2. Vorschau prüfen

```sh
runrs-runr-controller -proxmox-preview /etc/runrs/proxmox-check.json
```

Die Vorschau enthält Quelle, Ziel, Template-Digest, übernommene Hardware, Namen und Eigentumsmarkierung. `Template.DiskBytes` ist die tatsächliche Größe des Klons. `Target.DiskGiB` ist die spätere Zielgröße. Bei `ResizePending: true` steht die Vergrößerung noch aus. Der Wert `Approval` bindet die Freigabe an den angezeigten Plan einschließlich Endpunkt, Token-ID und CA-Bündel. Das Token-Geheimnis gehört nicht zum Plan.

### 3. Einmalig klonen

Erst nach Prüfung den Platzhalter durch den vollständigen Wert von `Approval` ersetzen.

```sh
runrs-runr-controller -data /var/lib/runrs/pilot \
  -proxmox-clone /etc/runrs/proxmox-check.json \
  -approve-plan '<Approval>'
```

Der Controller wiederholt die Live-Prüfung. Bei Abweichungen endet der Aufruf vor dem POST. Bei Übereinstimmung reserviert er das Ziel und speichert den Auftrag in `pilot.db`. Die [Proxmox-Klonoperation](https://github.com/proxmox/qemu-server/blob/master/src/PVE/API2/Qemu.pm) erhält eine feste Ziel-ID, `full=1`, Storage, Pool, Namen und Eigentumsmerkmal. Der Klon bleibt auf dem Quell-Node. Pro Auftrag wird höchstens ein POST gesendet. Eine globale Pause oder eine Restore-Sperre blockiert neue Klone. Die Restore-Sperre bleibt auch nach Wiederaufnahme des Schedulings bestehen. Die [Freigabe unter Infrastruktur → Wiederanlauf](vm-pools-web.md#token-und-wiederherstellung) erfordert eine Bestandsprüfung bei pausiertem Scheduling.

### 4. Auftrag weiterverfolgen

```sh
runrs-runr-controller -data /var/lib/runrs/pilot \
  -proxmox-status /etc/runrs/proxmox-check.json
```

Denselben Konfigurationsstand und dasselbe Datenverzeichnis verwenden. Der Controller speichert die UPID und den Task-Node. Er fragt den [Task-Status](https://github.com/proxmox/pve-manager/blob/master/PVE/API2/Tasks.pm) pro Aufruf bis zu sechsmal mit zwei Sekunden Abstand ab. Der Auftrag hat eine feste Frist von 15 Minuten. Ein Abbruch der CLI stoppt keinen bereits laufenden Proxmox-Task.

| Zustand | Bedeutung |
|---|---|
| `cloning` | Auftrag gespeichert. Bei laufendem Task mit dem Statusbefehl weiterprüfen. |
| `unknown` | Der Task oder die Ziel-VM ist derzeit nicht zuverlässig prüfbar. Lesenden Statusaufruf wiederholen. |
| `cloned` | Task mit `stopped` und `exitstatus=OK` abgeschlossen. Der Controller hat unter anderem Node, Pool, Markierung, Hardware, Storage und Gast-UUID geprüft. |
| `quarantined` | Keine automatische Fortsetzung. Task, VM, Eigentumsmerkmal und Datenträger im Testbereich manuell prüfen. |

Der Statusbefehl liefert für abgeschlossene Aufträge den gespeicherten Befund. Er überwacht keine späteren Änderungen. Eine verlorene UPID, eine widersprüchliche Zuordnung oder ein fehlgeschlagener Task hält die Ziel-ID gesperrt. Weder das Löschen des Journals noch das Wechseln des Datenverzeichnisses ist ein sicherer Wiederholungsweg. Vor dem Pilotlauf die Zuständigkeit für die manuelle Bereinigung festlegen.

### 5. Hardware und Disk konfigurieren

`Target.Cores` und `Target.MemoryMiB` vor der Vorschau festlegen. Fehlt ein Wert oder beträgt er `0`, übernimmt der Controller den entsprechenden Template-Wert. Ein Sockel, deaktivierter Autostart und die geprüfte Netzwerkkarte mit der freigegebenen Bridge und VLAN-Zuordnung bleiben erhalten. Die Befehle gelten ausschließlich für den zuvor verifizierten Klon. Bei älteren Journaleinträgen ohne gespeicherten Disk-Namen und Konfigurations-Digest sind weitere Änderungen gesperrt.

Jeden Befehl einzeln ausführen und das Ergebnis vor dem nächsten Schritt prüfen. Für alle Beispiele dieselben Shell-Variablen verwenden.

```sh
data=/var/lib/runrs/pilot
config=/etc/runrs/proxmox-check.json
approval='<Approval>'
runrs-runr-controller -data "$data" -proxmox-configure "$config" -approve-plan "$approval"
```

Der Controller übermittelt den aktuellen Digest mit der Hardwareänderung und liest danach die Konfiguration erneut. Bei Zustand `prepared` stimmt die Disk-Größe bereits. Nur bei `configured` den Resize-Befehl verwenden.

```sh
runrs-runr-controller -data "$data" -proxmox-resize "$config" -approve-plan "$approval"
```

Die Zielgröße ist absolut. Der Controller prüft freien Speicher für die Differenz und verkleinert keine Disk. Nach einem Antwortverlust prüft er die Größe erneut. Die Erweiterung betrifft die virtuelle Disk. Für geeignete ext4-Vorlagen lässt sich die [Erweiterung im Gast samt Größenprüfung](template-pruefung.md#dateisystem-und-netzwerk) aktivieren.

### 6. Start und Gastidentifikation

Nur eine VM im Zustand `prepared` lässt sich starten.

```sh
runrs-runr-controller -data "$data" -proxmox-start "$config" -approve-plan "$approval"
```

Für Phase 3 mit GitHub-JIT direkt zum [nativen Linux-Pilot](nativer-linux-pilot.md) wechseln. Die folgenden Schritte für den isolierten Identitätstest belegen bereits die einmalige Gastbindung.

Die Anzeige `running` bestätigt den QEMU-Betrieb. Der folgende separate Nachweis testet die Schlüsselbindung für Phase 3. Er erteilt keine Runner-Rechte und löst keine GitHub-Registrierung aus.

Vor dem Klonen den QEMU Guest Agent im Template aktivieren und im Linux-Gast als Dienst einrichten. Die Gastuhr synchronisieren. Der Bootstrap benötigt Zugriff auf `/sys/class/dmi/id/product_uuid` und ein eigenes privates Laufzeitverzeichnis. Im Gast ausschließlich die öffentliche CA des Bootstrap-Servers hinterlegen. Keine Proxmox-Zugangsdaten oder privaten Controller-Schlüssel ins Template kopieren.

In der JSON-Datei des Controllers auf oberster Ebene zusätzlich `Bootstrap` eintragen. Das folgende Beispiel zeigt den zusätzlichen Abschnitt. Die PEM-Pfade sind relativ zur JSON-Datei. Diese lokalen Listener-Einstellungen gehören nicht zur Planfreigabe. Die Adresse nur für das isolierte Gastnetz erreichbar machen.

```json
{
  "Bootstrap": {
    "Listen": "192.0.2.10:9443",
    "CertFile": "tls/bootstrap-chain.pem",
    "KeyFile": "secrets/bootstrap-key.pem"
  }
}
```

Im frisch gestarteten Klon vor jedem Job als root ausführen. Der DNS-Name muss zur Listener-Adresse führen und zum Serverzertifikat passen. Ohne `-guest-ca` gelten die Systemvertrauensanker.

```sh
runrs-runr-agent -guest-bootstrap -controller https://bootstrap.example.org:9443 \
  -guest-ca /etc/runrs-runr/bootstrap-ca.pem
```

Der Prozess erzeugt einen frischen Ed25519-Schlüssel im Speicher und veröffentlicht UUID und öffentlichen Schlüssel in `/run/runrs-runr/identity.json`. Er versucht bis zu vier Minuten lang, ausgehend eine Verbindung aufzubauen. Bei regulärem Prozessende entfernt er die Datei. Die SMBIOS-UUID dient als öffentliche Zuordnung zum protokollierten Klon.

Dem Pilot-Token nur für diesen Versuch auf `/vms/<VMID>` das zusätzliche Recht `VM.GuestAgent.FileRead` erteilen. Es erlaubt auch andere Dateien zu lesen. Der Controller akzeptiert kein `VM.GuestAgent.Unrestricted` und verwendet nur den festen Pfad über [QGA file-read](https://github.com/proxmox/qemu-server/blob/master/src/PVE/API2/Qemu/Agent.pm). Sobald die Datei bereitliegt, auf dem Controller ausführen.

```sh
runrs-runr-controller -data "$data" -proxmox-identify "$config" -approve-plan "$approval"
```

Danach das Dateileserecht auch bei Fehlern wieder entziehen. Der Befehl hat ein Zeitlimit von 45 Sekunden. Der Controller prüft die laufende VM und liest die Datei vor und nach dem [TLS-1.3-Schlüsselnachweis](https://www.rfc-editor.org/rfc/rfc8446#section-4.4.3). Bei Erfolg zeigt er Instanz, Generation, Plan-ID, UUID, SHA-256-Fingerabdruck und Gültigkeitszeiten an. Die Bindung in `hosts.db` gilt höchstens fünf Minuten. Auch nach Ablauf, Widerruf oder Verlust der Bestätigung ist keine erneute Anmeldung derselben Generation, UUID oder desselben Schlüssels zulässig. Für einen weiteren erfolgreichen Versuch einen frischen Klon verwenden.

### 7. Stopp

Vor einem Stopp- oder Löschauftrag sperrt der Controller die Gastbindung. Sie bleibt auch bei einem gescheiterten Shutdown gesperrt. Eine Backup-Wiederherstellung sperrt sämtliche wiederhergestellten Gastbindungen. Nach dem Test regulär herunterfahren.

```sh
runrs-runr-controller -data "$data" -proxmox-stop "$config" -approve-plan "$approval"
```

Der reguläre Shutdown verwendet 60 Sekunden Zeitlimit. Bei noch laufendem Task mit `-proxmox-status` weiterprüfen. Ein gescheiterter Shutdown mit bestätigter laufender VM lässt den Zustand `running` bestehen. Nur wenn das Risiko von Datenverlust akzeptiert ist, kann der Betreiber ausdrücklich `-proxmox-force-stop` anstelle von `-proxmox-stop` verwenden. Der Controller erzwingt keinen Stopp von selbst. Nach `stopped` ist kein erneuter Start vorgesehen.

### 8. Geprüfte Entsorgung

Der folgende Schritt löscht die VM und ihre zugehörige Disk unwiderruflich. Vorher das Ziel mit dem Journal abgleichen. Auch ein noch nie gestarteter Klon darf entsorgt werden.

```sh
runrs-runr-controller -data "$data" -proxmox-delete "$config" -approve-plan "$approval"
```

Der Controller prüft unter anderem Clusterzuordnung, Node, Pool, Markierung, UUID, Digest, Template-Ausschluss, Betriebszustand, Snapshots und die exakte Disk-Zuordnung. Er ruft ausschließlich die [QEMU-API](https://github.com/proxmox/qemu-server/blob/master/src/PVE/API2/Qemu.pm) für diese VM auf. Er umgeht keine Sperren, entfernt keine weiteren Zuordnungen per `purge` und bereinigt keine unreferenzierten Disks. Der DELETE-Aufruf unterstützt keine Digest-Bedingung. Änderungen durch andere Administratoren oder Automatisierungen während des Versuchs ausschließen.

Erst nach erfolgreichem Task, freier VMID, fehlendem Gast im Inventar und leerer Disk-Abfrage am geprüften Storage wechselt der Zustand zu `deleted`. Proxmox filtert [Storage-Inhalte](https://github.com/proxmox/pve-storage/blob/master/src/PVE/API2/Storage/Content.pm) anhand der [Rechte am Volume](https://github.com/proxmox/pve-storage/blob/master/src/PVE/Storage.pm). Der Pilot prüft deshalb `Datastore.Audit` am Storage und `VM.Config.Disk` an der Ziel-ID oder ein bereits vorhandenes `Datastore.Allocate` am Storage. Nach dem Löschen können über den Pool geerbte Rechte entfallen. Bei fehlender Sicht bleibt die VMID lokal gesperrt. Die Bereinigung dann separat im Labor prüfen.

### Offene Vorgänge

`State` zeigt den letzten bestätigten Zustand. Während eines offenen Vorgangs enthält `Operation` die Aktion, Frist und gegebenenfalls die Task-ID. Mit `-proxmox-status` wird nur lesend bei Proxmox nachgefragt. Neue Schreibbefehle bleiben bis zur Klärung blockiert. Ein nicht bestätigter Löschauftrag wird nie automatisch wiederholt. Bei globaler Scheduling-Pause bleiben Stopp und Entsorgung möglich. Die Restore-Sperre blockiert sämtliche schreibenden Provider-Aufrufe.
