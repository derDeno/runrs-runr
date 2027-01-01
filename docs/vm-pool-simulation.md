# VM-Pools im Managed Controller testen

Der Managed Controller speichert Pool-Revisionen im Feld `Pools` der Konfiguration in `setup.db`. Jede Änderung hängt eine vollständige Revision an. Die erste Revision hat die Nummer 1. Eine unveränderte Konfiguration behält ihre Nummer. Bestehende Installationen ohne dieses Feld starten ohne VM-Abgleich.

## Konfiguration

Für den Provider `simulation` in Version 1 steht die geschützte Admin-API zur Verfügung. Reale Proxmox-Pools werden über die [Weboberfläche](vm-pools-web.md) eingerichtet.

1. `GET /api/admin/configuration?action=vm-pools` liefert `CSRF`, `Revision` und, soweit vorhanden, `Pools`. Jeder Poolname verweist auf eine Liste von Revisionen. Der letzte Eintrag ist der aktuelle Stand.
2. Bei aktivem Host-Scheduler zuerst das Scheduling pausieren und laufende Zuweisungen abschließen lassen.
3. `POST /api/admin/configuration` als Formular vom selben Ursprung senden. Das Feld `pool` enthält genau ein JSON-Objekt. Unbekannte Felder werden abgewiesen.
4. Nach dem Speichern die Konfiguration erneut abrufen. Bei einem Konflikt die Änderungen mit der aktuellen Revision vergleichen.

| Formularfeld | Wert |
|---|---|
| `csrf` | `CSRF` aus der aktuellen Sitzung |
| `revision` | `Revision` der gesamten Konfiguration |
| `action` | `vm-pool` |
| `name` | Zum Beispiel `linux-medium` |
| `pool_revision` | Anzahl vorhandener Revisionen dieses Pools, bei Neuanlage `0` |
| `pool` | Vollständige Konfiguration wie im folgenden Beispiel |

```json
{
  "Version": 1,
  "Kind": "simulation",
  "Connection": {"ID": "lab", "ClusterScope": "cluster-a"},
  "Node": "node1",
  "Storage": "local",
  "ResourcePool": "pilot",
  "TemplateRevision": "linux-v1",
  "Resources": {"CPUs": 2, "MemoryMiB": 4096, "DiskGiB": 30, "Network": "vmbr1"},
  "Label": "rr-vm-linux-medium",
  "MinReady": 0,
  "MaxInstances": 2,
  "MaxCreating": 1,
  "CloneSeconds": 600,
  "Enabled": false
}
```

Zum Aktivieren müssen `Installation` und `RunnerGroupID` als numerische IDs einer verbundenen Installation und ihrer Runner-Gruppe angegeben werden. Das Label darf mit keinem bestehenden Profil oder anderen aktiven Pool derselben Installation kollidieren. Verbindungen mit demselben `ClusterScope` teilen einen simulierten Bestand und dieselbe Platzierung. Für einen anderen Cluster eine neue Verbindungs-ID verwenden.

## Abgleich und Grenzen

Beim Start und alle fünf Sekunden prüft der Controller offene Klonaufträge aus `pilot.db` gegen die ursprüngliche Pool-Revision und den Provider-Bestand. Dies gilt auch nach einer Pause, einer Deaktivierung und einem Restore. Der Abgleich schreibt ausschließlich in die lokale Datenbank. Bei eindeutiger Zuordnung wechselt die Instanz zu `configuring`. Widersprüche führen zur Quarantäne. Bei unvollständiger Sicht bleibt die Instanz bis zur Klärung oder bis zum Ablauf der Frist gesperrt.

Der Simulator behält seine VMs bei einer Konfigurationsänderung im laufenden Prozess. Nach einem Prozessneustart ist sein Bestand leer. Die Tests stellen den externen Bestand getrennt vom Controller-Backup bereit. Die Pool-Konfiguration und das Operationsjournal überstehen den Neustart.

## Automatische Skalierung im Simulator

Ohne Budget bleibt der bisherige Beobachtungsmodus erhalten. Für einen Lasttest die folgenden Felder in die Pool-Konfiguration übernehmen, die Installation und Gruppe zuordnen und den Pool aktivieren.

```json
{
  "Priority": 10,
  "IdleSeconds": 120,
  "MinReady": 1,
  "MaxInstances": 4,
  "MaxCreating": 2,
  "Budget": {
    "Instances": 4,
    "Creating": 2,
    "CPUs": 8,
    "MemoryMiB": 16384,
    "DiskGiB": 120,
    "IPs": 4
  }
}
```

Der Controller liest alle fünf Sekunden die freigegebene GitHub-Warteschlange für Installation und Profil `vm-<Poolname>`. Ein eigenes Label mit Präfix `rr-` verwenden. Der Simulator verarbeitet ausschließlich den Kapazitätsbedarf. Er registriert keinen Runner und übernimmt keine GitHub-Jobs. Ein echter Job bleibt in der Warteschlange.

- Höhere Prioritäten (0 bis 100) kommen zuerst, bei Gleichstand entscheidet der Poolname. Bereits reservierte Plätze ohne laufenden Job decken wartenden Bedarf ab. Zum Rest kommt `MinReady`.
- Das Budget gilt für alle verwalteten Instanzen desselben `ClusterScope`. Bei mehreren Angaben gilt je Ressource die kleinste Grenze, auch bei deaktivierten Pools. Jede VM benötigt eine IP. Pro Pool und Cluster sind höchstens 64 gleichzeitige Starts konfigurierbar.
- Die Buchung erfolgt vor dem Klonauftrag. Unklare und quarantänisierte Instanzen behalten ihre Ressourcen und ihren Startplatz. Ein fehlender Bestand nach einem Prozessneustart gibt keine Ressourcen frei.
- Überzählige bereite VMs werden nach `IdleSeconds` (1 bis 2592000) entfernt. Der Zeitpunkt bleibt in `pilot.db` erhalten. Bei einem Revisionswechsel ersetzt der Regler ungenutzte VMs der alten Revision. Für kontrolliertes Leerlaufen `Enabled=false` und `Draining=true` bei weiterhin gesetztem Budget verwenden.
- Globale Pause, Wiederherstellungssperre und gesperrte Installation unterbinden Änderungen durch den Regler. Der beobachtende Abgleich läuft weiter.

Unter **Infrastruktur → Instanzen** stehen gemessene Zeiten und das Alter offener Aufgaben. Die Klondauer umfasst die Zeit bis zur Bestätigung im Abgleich. Der Debug-Logeintrag `VM simulation capacity` enthält den Bedarf, die fehlenden Plätze und das belegte Budget je Pool.

Tests mit `go test -race ./cmd/runrs-runr-controller ./internal/scheduler -run 'Scaling|ManagedPool|Clone'` ausführen.
