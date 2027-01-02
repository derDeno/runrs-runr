# Native Runner in VM-Pools mit Proxmox VE

**Status** Entwurf zur Umsetzung auf Basis von `feat/universal-linux-runners`, Stand `bc83005`. Dieser Plan beschreibt den nächsten Architekturwechsel. Er setzt die [bisherige Einführung](universelle-runner-und-cache.md) und die [lokalen Prüfergebnisse](lokale-abnahme.md) voraus. Die dort offenen Abnahmen bleiben offen.

**Ziel** Ein Administrator verbindet im Controller einen oder mehrere Virtualisierungsanbieter, wählt ein geprüftes Template, legt Ressourcen und Grenzen eines Pools fest und ordnet ihm ein GitHub-Label zu. Für jeden Auftrag läuft ein nativer GitHub Actions Runner in einer eigenen Linux-VM. Eine VM hat höchstens einen gleichzeitig aktiven Runner. Im ersten Betriebsmodus wird sie nach höchstens einem Auftrag gelöscht. Ein physischer Proxmox-Node kann viele solcher VMs betreiben.

**Erste nutzbare Version** Ein Proxmox-Cluster, ein freigegebener Node, ein Ubuntu-24.04-Template für AMD64, vollständige Klone, DHCP, genau ein Pilot-Pool mit maximal einer VM und ohne Bereitschaftsreserve. Eine zweite Verbindung desselben Typs muss im Test unabhängig funktionieren. Ein leerer Pool benötigt keine vorab registrierten GitHub-Runner. Controller und Cache dürfen weiterhin als Container laufen.

**Später** Automatische Node-Auswahl, Linked Clones, Snapshot-Rücksetzung, weitere Plattformen und virtualisiertes macOS werden einzeln freigegeben. Bestehende Container-Runner und physische Macs bleiben bis zur jeweiligen Abnahme nutzbar. Es gibt keinen automatischen Umbau bestehender Hosts.

## 1. Zuständigkeiten und Grenzen

```mermaid
flowchart TB
    Admin[Administration] --> Controller
    GitHub[GitHub Actions] <--> Controller
    subgraph Controller
        Config[Provider und Pool-Konfiguration] --> Pools[Kapazitätsplanung]
        Scheduler[Scheduler und JIT] --> Pools
        Pools --> Reconcile[Soll-Ist-Abgleich]
        Reconcile --> Adapter[Provider-Schnittstelle]
        Scheduler --> Relay[Agent-Listener]
    end
    Adapter --> PVE[Proxmox VE]
    Adapter --> Sim[Simulator]
    Adapter -. später .-> Other[Weitere Provider]
    PVE --> VM
    subgraph VM[Temporäre Linux-VM]
        Agent[Bootstrap-Agent] --> Runner[Nativer JIT-Runner]
    end
    Agent <-->|ausgehende Verbindung mit mTLS| Relay
    Runner <--> GitHub
    Runner --> Cache[Zentraler Cache]
    Config -. private Verwaltungs-API .-> Cache
    Cache --> Sources[Öffentliche Paketquellen]
    Runner -. Direktbezug nach Richtlinie .-> Sources
```

| Begriff | Aufgabe und Lebensdauer |
|---|---|
| Provider-Typ | Implementierung einer Schnittstelle im Controller, etwa `proxmox` oder `simulation`. Der erste Ausbau verwendet fest einkompilierte Go-Pakete. |
| Provider-Verbindung | Konkreter API-Endpunkt mit eigener ID, Berechtigungen, Vertrauensanker und Kapazitätsgrenzen. Mehrere Verbindungen je Typ sind möglich. |
| Node | Physischer oder virtueller Rechner des Providers, auf dem VMs platziert werden. Keine Anmeldung als Runner-Host erforderlich. |
| Template-Revision | Freigegebenes, ausgeschaltetes Basisabbild mit festgelegtem Inhalt und Prüfnachweis. Änderungen erzeugen eine neue Revision. |
| Runner-Pool | Verknüpft genau eine Verbindung und eine Template-Revision mit Ressourcen, Routing, Vertrauensbereich, Cache und Skalierung. Ein Proxmox-Ressourcenpool ist davon unabhängig. |
| Instanz | Eine vom Controller erzeugte VM mit eigener Identität, Generation, unveränderlicher Pool-Revision und höchstens einer aktiven Reservierung. |
| Agent | Meldet sich aus dem Gast, prüft Voraussetzungen, startet den nativen Runner und meldet dessen Ende. Er erhält keinen Zugang zur Virtualisierungsverwaltung. |
| Runner | Kurzlebiger GitHub-Prozess für eine einzige JIT-Registrierung. Der Controller bleibt Eigentümer der Reservierung und kontrolliert die anschließende Entsorgung. |

### Architekturentscheidungen

1. **Ein Scheduler.** Die bestehende FIFO-Auswahl, globale Pause, Installationsfreigaben, Gruppenprüfung und tatsächliche Jobzuordnung gelten auch für VM-Pools. Kein zweiter Dienst darf dieselben GitHub-Jobs reservieren.
2. **Getrennte Lebenszyklen.** Bereitstellung schafft Kapazität. Erst eine betriebsbereite VM erhält eine konkrete Reservierung. Nach Übergabe einer JIT-Konfiguration ist die VM verbraucht, auch wenn GitHub keinen Job zuweist.
3. **Zuerst vollständige Klone.** Ein sauberes Offline-Template ist die Wiederherstellungsquelle. Der Controller kann eine verbrauchte VM auch bei ausgefallenem Agenten entsorgen. Ein erfolgreiches Cleanup-Skript im Gast genügt nie zur Wiederfreigabe.
4. **Eine Route pro Auftrag.** Im ersten Ausbau bleibt es bei genau einem Routing-Label und einer Gruppe je Installation. Fähigkeiten wie Docker, sudo und Architektur werden über den Pool ausgewählt. Keine implizite Ausweitung von Rechten bei Kapazitätsmangel.
5. **Keine weitere Pflichtkomponente.** Controller, nativer Agent und optionaler L2-Cache bilden das Ziel. Der offizielle Actions Runner bleibt ein eigener, versionsgeprüfter Bestandteil des Templates. Docker im Gast ist optional für Builds, Services und Container-Jobs.
6. **Ein aktiver Controller pro Verwaltungsbereich.** Führungswechsel und mehrere gleichzeitig schreibende Controller sind kein Bestandteil der ersten Version. Vor Wiederanlauf aus einem Backup muss der bisherige Controller nachweislich gestoppt sein.

## 2. Anschluss an den bestehenden Code

| Bestehender Bereich | Geplante Änderung |
|---|---|
| [GitHub-Beobachtung](../internal/github/jobs.go) und [Pilot](../internal/github/pilot.go) | Demand, Recheck, Gruppenprüfung, JIT, Suche nach verloren gegangener Registrierung und ActualJob weiterverwenden. Pool-Labels in dieselbe Routing-Tabelle aufnehmen. |
| [Scheduler](../internal/scheduler/scheduler.go) und [Reservierungen](../internal/scheduler/store.go) | Bedarf je Vertrauensbereich ermitteln. Nur frische, freie Instanzen mit passender Revision anbieten. VM-Start vor das heutige 45-Sekunden-Prepare-Fenster legen. |
| [Betriebssteuerung](../internal/control/store.go) | Priorität von globaler Pause, Installationsstatus, Provider- und Pool-Sperren festlegen. Aufräumen und Ist-Abgleich bleiben während einer Pause aktiv. |
| [Host-Protokoll](../internal/host/protocol.go), [Inventar](../internal/host/inventory.go) und [Registry](../internal/host/controller.go) | Optionalen Modus für kurzlebige Instanzen mit gebundener Generation ergänzen. Alte v2-Agenten bleiben im bisherigen Pfad. Keine neuen Pflichtfelder an alte Clients senden. |
| [Agent](../cmd/agent/main.go), [Linux](../internal/host/agent_linux.go), [gemeinsamer Ablauf](../internal/host/agent_unix.go) | Expliziter nativer Startmodus mit getrenntem Konfigurationsschema. Bestehenden Docker-Pfad während der Migration unverändert auswählbar halten. |
| [Native Ausführung](../internal/host/native_unix.go) und [macOS](../internal/host/agent_darwin.go) | Prozessüberwachung, Abbruch und Statusmeldungen auf Wiederverwendung prüfen. Linux-spezifische Benutzer- und Dienstverwaltung getrennt implementieren. |
| [Managed Setup](../cmd/runrs-runr-controller/managed.go) und [Setup-Bundle](../cmd/runrs-runr-controller/setup_bundle.go) | Provider und Pool-Revisionen neben `Hosts` und `Profiles` laden. Dynamische VMs nicht als dauerhafte Einträge in `managedConfig.Hosts` speichern. |
| [Administration](../internal/admin/server.go) und [Vue-Routen](../internal/webui/src/routes.ts) | Geschützte Seiten für Verbindungen, Templates, Pools und Instanzen. Bestehende Job- und Zuweisungsansichten verlinken. |
| [Backup und Restore](../internal/state/state.go) | Neue Tabellen innerhalb der gesicherten Datenbanken migrieren. Nach Restore schreibende Provider-Aktionen gesondert sperren. |
| [Build-Plan](../.github/scripts/plan_build.py) und [Release-Versionen](../.github/scripts/release_version.py) | Neue Pakete explizit den ausgelieferten Komponenten zuordnen. Controller und Agent unabhängig aktualisierbar halten. |

Vorgeschlagene neue Pakete sind `internal/provider` für Typen und Vertrag, `internal/provider/proxmox` für die erste Integration, `internal/provider/simulation` für deterministische Tests, `internal/pool` für Planung und Abgleich sowie `internal/bootstrap` für die einmalige Registrierung. Importzyklen vermeiden. Der Scheduler hängt von einer kleinen Kapazitätsschnittstelle ab. Die konkrete Verdrahtung erfolgt im Controller.

## 3. Datenmodell und persistente Regeln

### Konfiguration und Laufzeit

| Speicher | Inhalt |
|---|---|
| `setup.db` | Provider-Verbindungen, freigegebene Ressourcen, Template-Revisionen, Pools, unveränderliche Pool-Versionen und Routing-Zuordnungen. Provider-Secrets nur als Referenz oder verschlüsselt. |
| `pilot.db` | Instanzen, reservierte Ressourcen, Provider-Operationen, Fristen, letzte Beobachtung, Fehler und Bezug zur bestehenden Reservierung. |
| `hosts.db` | Kurzlebige Gastidentität, Schlüsselfingerabdruck, Generation, Ablauf und Sperrstatus. Alte Einladungen und physische Hosts getrennt halten. |
| `control.db` | Pause, Drain und Sperren für Provider und Pools sowie gesonderte Restore-Sperre. |
| `github.db` | Bestehende GitHub-Ereignisse und beobachtete Jobs bleiben maßgeblich für den tatsächlichen Job. |

- Pro Instanz mindestens `instance_id`, `provider_id`, `cluster_scope`, `external_id`, `node`, `pool_id`, `pool_revision`, `template_revision`, `generation`, `owner_id`, `state`, `desired_state`, `deadline`, `last_seen` und `consumed_at` speichern. `external_id` bleibt im gemeinsamen Modell eine Zeichenfolge.
- Pro externem Schreibvorgang eine eindeutige Operation mit Aktion, Generation, Anforderungs-ID, Hash der bereinigten Parameter, optionaler Provider-Task-ID, Startzeit, nächster Prüfung, Versuchszahl und Ergebnis speichern. Keine Secrets oder JIT-Daten persistieren.
- Eindeutige Indizes für aktive externe VM-IDs je Infrastruktur, genau eine offene Reservierung pro VM und höchstens eine aktive zustandsändernde Operation pro Instanz. Das heutige Mehrslot-Modell für alte Hosts bleibt unverändert.
- Pool-Änderungen erzeugen eine neue Revision. Aktive VMs behalten ihre ursprüngliche Konfiguration. Unbenutzte VMs alter Revisionen werden ausgesondert. Bei Sicherheitsentzug neue Starts sofort über alle Revisionen sperren.
- Reservierung, Belegung der VM und Ressourcenbuchung in derselben Laufzeitdatenbank transaktional absichern. Zwischen getrennten SQLite-Dateien mit revisionsgebundenen, wiederholbaren Schritten arbeiten. Keine Netzaufrufe innerhalb langer Schreibtransaktionen.
- Vor externen Änderungen die Absicht speichern, danach Task-ID und Beobachtung ergänzen. Nach Absturz zuerst den Ist-Zustand feststellen. Eine fehlende Antwort belegt keinen fehlgeschlagenen Schreibvorgang.
- Konfigurationsmigration additiv und wiederholbar halten. Bestehende Backups ohne Provider-Daten laden mit null aktiven Pools. Bei Restore alle früheren Gastanmeldungen sperren, Provider lesend abgleichen und Löschkandidaten zur manuellen Prüfung vorlegen.

## 4. Provider-Vertrag

Die Schnittstelle beschreibt Operationen und deren Beobachtung. Provider-spezifische Felder bleiben in einer typisierten, versionierten Konfiguration. Der Scheduler kennt weder VMIDs noch Proxmox-Tasks.

```go
// Entwurf. Eine Adapterinstanz gehört genau einer geprüften Verbindung.
type Provider interface {
    Probe(context.Context) (Capabilities, error)
    Inventory(context.Context, Filter) (Inventory, error)
    Validate(context.Context, Spec) (Plan, error)
    Create(context.Context, CreateRequest) (Operation, error)
    Configure(context.Context, ChangeRequest) (Operation, error)
    Start(context.Context, InstanceRequest) (Operation, error)
    Stop(context.Context, InstanceRequest) (Operation, error)
    Delete(context.Context, InstanceRequest) (Operation, error)
    Inspect(context.Context, InstanceRef) (Observation, error)
    Task(context.Context, OperationRef) (TaskStatus, error)
}
```

- `Capabilities` liefert unterstützte Architekturen, Klonverfahren, Netzoptionen, Größenänderungen und Identitätsverfahren. Der Controller schneidet diese Menge mit Administratorfreigaben und den Fähigkeiten des Templates und Ziel-Storage.
- `Inventory` liefert paginierbare oder begrenzte Bestände mit Zeitstempel und Vollständigkeit. Ein Timeout oder eine unvollständige Liste darf keine Löschung und keine Freigabe belegter Kapazität auslösen.
- `Validate` erzeugt ohne Schreibzugriff den konkreten Plan samt Ziel-Node, Speicherbedarf, Einschränkungen und fehlenden Berechtigungen. Vor Ausführung aktuelle Ressourcen erneut prüfen.
- `CreateRequest` enthält die persistente Operations-ID und die geplante Instanzidentität. `Operation` kann sofort abgeschlossen sein oder eine undurchsichtige Task-Referenz enthalten. Adapter ohne garantierte Wiederholbarkeit müssen unklare Ergebnisse explizit melden.
- Eigene optionale Verträge für `BootstrapIdentity`, `LinkedClone` und `SnapshotReset`. Ohne freigegebenes Verfahren zur Bindung der Gastidentität keine produktiven Starts. Ein Provider muss keine Snapshots unterstützen.
- Fehler in fehlende Berechtigung, ungültige Konfiguration, Kapazitätsmangel, Konflikt, vorübergehende Störung und unklaren Ausgang unterteilen. Nur sichere Lesezugriffe automatisch mit begrenztem exponentiellem Backoff und Zufallsanteil wiederholen.
- Neue Provider bestehen dieselbe Vertragstestsuite gegen Simulator und aufgezeichnete, bereinigte API-Antworten. Provider-spezifische UI-Felder werden aus freigegebenen Feldtypen gerendert. Kein frei ausführbarer Code und keine frei konfigurierbaren API-Pfade aus dem Browser.

## 5. Proxmox VE als erster Provider

### Verbindung und Rechte

Im Controller Name, HTTPS-Endpunkt, Token-ID, Secret-Referenz, CA, erlaubte Nodes, Storage, Netzwerke, Ressourcenpool, VMID-Bereich und Obergrenzen erfassen. Beim Speichern Verbindung und API-Version prüfen. Die erste unterstützte PVE-Version anhand des Pilotclusters bestimmen und die getesteten Versionen dokumentieren. Unbekannte Versionen bis zum erfolgreichen Kompatibilitätstest nur lesend verwenden.

Die Proxmox-Implementierung prüft für den Klon unter anderem `VM.Clone` auf der Quelle und `VM.Allocate` am Ziel oder Ressourcenpool. Hinzu kommen Speicher- und Netzrechte. Die konkrete Prüfung hängt von der Operation ab. [Proxmox QEMU-API](https://github.com/proxmox/qemu-server/blob/master/src/PVE/API2/Qemu.pm) und [Proxmox-Rechtekatalog](https://github.com/proxmox/pve-access-control/blob/master/README).

- Dediziertes Dienstkonto mit getrennt berechtigtem API-Token verwenden. Keine Cluster-Administratorrolle voraussetzen. Lese-, Klon-, Konfigurations-, Power- und Löschrechte für die tatsächlich genutzten Ressourcen einzeln dokumentieren und negativ testen.
- Templates nur zum Lesen und Klonen freigeben. Änderungen und Löschungen ausschließlich für verwaltete Gäste im dedizierten Zielbereich zulassen. Einen VMID-Bereich als zusätzliche betriebliche Grenze behandeln.
- TLS-Namen und Zertifikatskette prüfen. Den API-Client auf den genehmigten Endpunkt begrenzen, keine Redirects mit Zugangsdaten akzeptieren. Provider-Netz nur vom Controller erreichbar machen. Verbindungstest gibt strukturierte Diagnosen ohne Token aus.
- Mehrere Zugänge zum selben Cluster über einen gemeinsam verwalteten Infrastrukturbezug erkennen. Im ersten Ausbau doppelte aktive Verwaltung desselben Ressourcenbereichs verweigern. Bei einem Endpunktwechsel die Identität des Clusters erneut bestätigen.

### API-Ablauf

Die Pfade beziehen sich auf `/api2/json`. Vor dem ersten schreibenden Test Methoden, Parameter und Rechte gegen das API-Schema der eingesetzten PVE-Version prüfen. Die [QEMU-Befehlsreferenz](https://github.com/proxmox/pve-docs/blob/master/generated/qm.1-synopsis.adoc) beschreibt die Klonoptionen. Der [Task-Handler](https://github.com/proxmox/pve-manager/blob/master/PVE/API2/Tasks.pm) unterscheidet laufende und beendete Tasks und liefert das Ergebnis getrennt.

| Schritt | Operation | Prüfung |
|---|---|---|
| 1. Erkennen | `GET /version`, `GET /nodes`, `GET /cluster/resources` | Online-Status, VM-Bestand, Template-Kennzeichen und Platzierung erfassen. Fehlende Sichtbarkeit als ungeklärt markieren. |
| 2. Ressourcen | `GET /nodes/{node}/storage`, `GET /nodes/{node}/network` und VM-Konfiguration | Unterstützte Storage-Inhalte, Bridge, VLAN, freier Speicher, Template-Datenträger und Ziel-Node prüfen. |
| 3. Identität | Lokale VMID-Reservierung, optional `GET /cluster/nextid` als Vorschlag | ID im freigegebenen Bereich reservieren und clusterweit auf Konflikte prüfen. Ein Vorschlag reserviert keine VMID. |
| 4. Klon | `POST /nodes/{source}/qemu/{template}/clone` | Explizite Ziel-ID, eindeutiger Name, Eigentumsmerkmal, Zielpool, Vollklon und zulässiger Storage. Im Pilot bleibt das Ziel auf dem Quell-Node. |
| 5. Aufgabe | `GET /nodes/{taskNode}/tasks/{upid}/status` | UPID und ausführenden Node persistieren. Erst bei `stopped` mit `exitstatus=OK` und verifiziertem Zielzustand fortfahren. URL-Segmente korrekt kodieren. |
| 6. Konfigurieren | `GET` und `PUT /nodes/{node}/qemu/{vmid}/config`, bei Bedarf `PUT …/resize` | Template-Identität, CPU, RAM, Netz, Startverhalten und Disk-Zielgröße prüfen. Änderungen mit Konfigurations-Digest absichern, soweit verfügbar. Nur vergrößern und nach einem Timeout die aktuelle Größe neu lesen. |
| 7. Starten | `POST …/status/start`, `GET …/status/current` | VM läuft, Gast meldet sich, richtige Generation und Agentenversion bestätigt. Ein laufender QEMU-Prozess allein reicht nicht. |
| 8. Entsorgen | `POST …/status/shutdown`, bei Bedarf `POST …/status/stop`, danach `DELETE /nodes/{node}/qemu/{vmid}` | Eigentum vor jeder Änderung prüfen. Task abschließen, Verschwinden der VM und der zugeordneten temporären Datenträger bestätigen. Keine allgemeine Storage-Bereinigung. |

**Schutz vor Verwechslung.** Beim Klonen möglichst bereits in der Beschreibung Controller-ID, Instanz-ID und Generation setzen. Die Operation muss vor dem Aufruf lokal gespeichert sein. Vor Änderungen zusätzlich Zielpool, VMID, Template-Ausschluss und die nach Erstellung erfasste Gast-UUID vergleichen. Verlassen der erlaubten Nodes, abweichende UUID, fehlende Markierung, externe Migration oder Wiederverwendung einer VMID führen zum Abgleich und gegebenenfalls zur Quarantäne. Kein Löschen allein nach Namenspräfix, Alter oder Label. Ohne eindeutige Zuordnung nach verloren gegangener Klonantwort keine automatische Übernahme.

**Storage.** Im Pilot ein freigegebenes Template mit genau einem definierten Systemlaufwerk und ohne fremde Datenlaufwerke verwenden. Die Zielgröße ist absolut. Nach der Erweiterung muss der Gast die Größe des Dateisystems bestätigen. Linked Clones später nur auf nachweislich geeigneten Storage-Kombinationen zulassen. Abhängige Basistemplates vor Änderung und Löschung schützen.

## 6. Template, Agent und native Ausführung

### Template-Vertrag

1. Reproduzierbare Basis mit Ubuntu, systemd, Git, curl, Archivwerkzeugen, jq, CA-Zertifikaten, QEMU Guest Agent, passendem Actions Runner und `runrs-runr-agent` bereitstellen. Docker und sudo je Vertrauensklasse getrennt bauen und prüfen. Ein deaktiviertes UI-Feld entzieht keine bereits vorhandenen Gastrechte.
2. Manifest mit Betriebssystem, Architektur, Template-ID und Revision, Runner- und Agentenversionen, Prüfsummen, Fähigkeiten, Mindestressourcen, Disk-Gerät und Bootstrap-Verfahren erzeugen. Das Manifest zusammen mit der Freigabe im Controller speichern.
3. Vor dem Versiegeln Runner-Registrierungen, Arbeitsverzeichnisse, Cloud-Init-Zustand, Zugangsdaten, SSH-Hostschlüssel und Maschinenidentitäten gemäß dem verwendeten Basisabbild bereinigen. Im Klontest nachweisen, dass zwei Gäste unterschiedliche Schlüssel und Identitäten erzeugen. Keine persönlichen SSH-Schlüssel, GitHub-Tokens oder Controller-CA-Schlüssel im Template.
4. Über einen Testklon Bereitschaft, Netzwerk, DNS, Uhrzeit, Schreibrechte, Root-Dateisystem, Zertifikate und tatsächliche Fähigkeiten prüfen. Erst danach die Revision freigeben. Aktualisierungen erfolgen über neue Template-Revisionen und einen Pilot-Pool.

### Einmalige Gastanmeldung

Vorgeschlagenes erstes Verfahren für Proxmox ist die Bindung eines im Gast neu erzeugten öffentlichen Schlüssels über den QEMU Guest Agent. Die Machbarkeit ist eine frühe Pflichtprüfung. Proxmox unterscheidet unter anderem den Gast-Dateilesezugriff von uneingeschränkten Agentenbefehlen. [Berechtigungen des Guest Agent](https://github.com/proxmox/pve-access-control/blob/master/README).

1. Der Controller legt die erwartete Instanz und Generation an. Nur öffentliche Startparameter wie Controller-Adresse, Vertrauensanker und eine zufällige Korrelations-ID dürfen über das Provisioning verteilt werden.
2. Der Bootstrap-Dienst erzeugt vor dem Runner-Start ein frisches Schlüsselpaar. Er legt ausschließlich öffentlichen Schlüssel und Korrelations-ID in einer festen Datei unter `/run` ab. Der private Schlüssel verlässt die VM nie.
3. Der Controller liest über die verifizierte Provider-Verbindung für genau diesen Klon die feste Datei aus. Keine vom Browser oder Gast vorgegebenen Lesepfade. Dauerhafte Gast-Dateileserechte auf produktiven Maschinen ausschließen. Wenn die erforderlichen Rechte oder die sichere Zuordnung fehlen, bleibt der Pool gesperrt.
4. Der Gast verbindet sich ausgehend über TLS, weist den Besitz des privaten Schlüssels mit einer einmaligen Challenge nach und erhält eine kurzlebige, auf Instanz und Generation begrenzte Identität. Challenge atomar verbrauchen, Wiederholung, falsche Generation und abgelaufene Anmeldung ablehnen. Bestehende manuelle Host-Einladungen bleiben separat.
5. Die Identität erlaubt nur Heartbeat, Status und Empfang des eigenen Auftrags. Sie berechtigt weder zu neuen Registrierungen noch zur Verwaltung von VMs, Cache, Controller oder anderen Gästen. Vor Löschung sperren. Andere Provider implementieren einen gleichwertigen Identitätsnachweis oder bleiben für verwaltete Pools deaktiviert.

### Jobausführung

- Der Agent meldet Betriebssystem, Architektur, Versionen, verfügbaren Speicher, Runner-Pfad, sudo- und Docker-Status. Bei Abweichung vom Manifest keine JIT-Daten ausgeben. Die VM erhält genau einen Slot.
- Der Controller prüft Bedarf, Gruppe, Richtlinien und frische Bereitschaft unmittelbar vor JIT und erneut vor Übermittlung. Die bestehende Behandlung unklarer GitHub-Antworten beibehalten. GitHub entscheidet über die tatsächliche Zuweisung. Bei Abweichung den tatsächlichen Job protokollieren und den verbleibenden Bedarf neu berechnen.
- Vor der ersten möglichen Übergabe die Instanz dauerhaft als verbraucht markieren. JIT nur im Speicher über den geschützten Kanal transportieren. Keine Klartextwerte in Kommandozeilen, Cloud-Init, Prozessprotokollen, Backups oder Diagnoseexporten. Den sicheren Übergabepfad mit der gewählten Runner-Version im Pilot belegen.
- Runner als dedizierten Benutzer in einer eigenen systemd-Unit mit überwachten Kindprozessen starten. Bei Abbruch zuerst geordnet beenden, danach die Prozessgruppe stoppen. Bei fehlender Reaktion extern abschalten. Der Gast darf sich niemals selbst wieder als sauber freigeben.
- Runner-Diagnosen vor der Entsorgung gefiltert extern sichern. GitHub empfiehlt kurzlebige Runner für automatische Skalierung und beschreibt die Anforderungen an die Protokollaufbewahrung. [GitHub Actions – Self-hosted runners](https://docs.github.com/en/actions/reference/runners/self-hosted-runners).
- Mit sudo oder Docker-Zugang muss der gesamte Gast als vom Job kontrollierbar gelten. Keine dauerhaften privilegierten Schlüssel im Gast vorhalten. Ein Agentenbericht allein beweist weder das erfolgreiche Jobende noch die erfolgreiche Bereinigung.

## 7. Einstellungen im Controller

### Ablauf für Administratoren

1. **Infrastruktur → Provider** öffnen, Typ auswählen, Verbindung prüfen und freigegebene Ressourcen eingrenzen. Die Verbindung zunächst deaktiviert speichern.
2. **Templates** öffnen, vorhandene Vorlage auswählen, Manifest hinterlegen und Testklon ausdrücklich anfordern. Den Prüfbericht mit verwendeten Ressourcen und Bereinigungsergebnis anzeigen.
3. **Runner-Pools** öffnen, Verbindung, Template, GitHub-Installation, Gruppe und Label festlegen. Ressourcen, Vertrauensklasse, Cache, Skalierung und Fristen konfigurieren.
4. **Vorschau** zeigt effektive VM-Konfiguration, maximalen Bedarf, Rechte, nicht unterstützte Optionen und mögliche Konflikte. Erst nach Bestätigung aktivieren. Vor einem realen Klon klar anzeigen, dass Infrastruktur angelegt wird.
5. **Instanzen** zeigt Generation, Provider, Node, externe ID, Zustand, Alter, Aufgabe, letzte Meldung, Job und Grund für Wartezeit oder Quarantäne. Von **Jobs** und **Zuweisungen** direkt zur Instanz verlinken.

| Bereich | Felder und Validierung |
|---|---|
| Routing | Eindeutiges Label je Installation, freigegebene Runner-Gruppe, Repository-Auswahl, getrennte Vertrauensbereiche. Bestehende Labels bei Konflikt sperren. |
| Platzierung | Fester Node im Pilot, später Positivliste mit automatischer Auswahl. Nur zugängliche Templates, Netze und Storage anzeigen. |
| CPU | vCPU, CPU-Modell, optional Topologie. Pilot mit einem Sockel und positiver Kernzahl. Modell gegen Node-Fähigkeiten prüfen. |
| Speicher | RAM in MiB, Systemdisk in GiB, Storage und Mindestreserve. Kein Verkleinern. Dynamischer RAM erst nach separater Abnahme. |
| Netzwerk | Freigegebene Bridge, VLAN, DHCP und Firewall-Vorgabe. Pro Klon eindeutige MAC. Keine freie Eingabe zusätzlicher QEMU-Argumente. |
| Fähigkeiten | Architektur, sudo, Docker, optionale Geräte und Tools aus freigegebenem Template ableiten. Unvereinbare Wünsche sperren. Passthrough bleibt im Pilot deaktiviert. |
| Skalierung | `minReady`, `maxInstances`, `maxCreating`, Leerlauffrist, maximale Bereitschaftsdauer, maximale Lebensdauer. Providerweite Grenzen zusätzlich anwenden. |
| Zeitgrenzen | Getrennte Fristen für Klon, Boot, Registrierung, Pickup, Job, Abbruch und Entsorgung. Startwerte anhand der Pilotmessungen anpassen. |
| Betrieb | Aktivieren, pausieren, leerlaufen lassen, Testinstanz erstellen, erneut abgleichen, Quarantäne prüfen. Löschung nur nach erneuter Eigentumsprüfung und Bestätigung. |

Beispiel für die fachliche Pool-Konfiguration. Der Ausschnitt ist ein Entwurf für den Controller und keine heute gültige Agentendatei.

```yaml
name: linux-medium
provider: pve-lab
templateRevision: ubuntu-2404-amd64-r3
routing:
  installation: 1001
  group: rr-pilot
  label: rr-vm-linux-medium
placement:
  node: pve01
  storage: local-lvm
  bridge: vmbr1
  vlan: 100
resources:
  vcpu: 4
  memoryMiB: 8192
  diskGiB: 64
requires:
  sudo: false
  docker: false
lifecycle: full-clone
scaling:
  minReady: 0
  maxInstances: 1
  maxCreating: 1
  idleTimeout: 10m
timeouts:
  clone: 10m
  boot: 3m
  job: 60m
  cleanup: 5m
cache:
  playwright: preferred
enabled: false
```

Der Controller validiert jede Änderung serverseitig gegen die aktuelle Revision. Geheimnisse sind nach dem Speichern nur ersetzbar. Bestehende Admin-Sitzungen, Same-Origin- und CSRF-Prüfungen verwenden. Änderungen ausschließlich über POST. Gemeinsame Dialoge, Toasts, Breadcrumbs und Übersetzungen in Deutsch und Englisch beibehalten. Bei Provider-Ausfall bleiben andere Seiten und Provider nutzbar.

## 8. Skalierung, Abbruch und Wiederanlauf

### Zustandsmodell

```mermaid
stateDiagram-v2
    [*] --> Planned
    Planned --> Cloning
    Cloning --> Configuring
    Configuring --> Booting
    Booting --> Enrolling
    Enrolling --> Ready
    Ready --> Reserved
    Reserved --> Registering
    Registering --> Running
    Running --> Draining
    Registering --> Draining
    Reserved --> Draining
    Ready --> Draining
    Draining --> Deleting
    Deleting --> Deleted
    Deleted --> [*]
    Cloning --> Unknown
    Deleting --> Unknown
    Unknown --> Quarantined
    Quarantined --> Draining: Zuordnung erneut geprüft
```

Der reduzierte Ablauf zeigt den Erfolgsfall und typische Abweichungen. Jede externe Operation kann in `Unknown` enden. Bei eindeutiger Beobachtung den zugehörigen Zustand wiederherstellen. Ungeklärte Instanzen bleiben gesperrt. `Deleted` benötigt einen bestätigten Abschluss. Registrierung und tatsächliche GitHub-Zuweisung bleiben zusätzlich in den bestehenden Reservierungsphasen nachvollziehbar.

### Algorithmus je Pool

1. GitHub-Bedarf aus der bestehenden Warteschlange nach Installation, Route und Berechtigung ermitteln. Bereits durch Reservierungen abgedeckte Jobs einmal abziehen. Laufende Jobs zählen nicht als wartender Bedarf.
2. `fehlend = max(0, ungedeckteJobs + minReady − bereit − imAufbau)` berechnen. Nur passende Revisionen mit gültiger Identität beziehungsweise bestätigtem Aufbau als zukünftige Kapazität anrechnen.
3. Neue Klone auf das Minimum aus fehlender Kapazität, freien Instanzplätzen, verbleibenden parallelen Starts und zulässigem Ressourcenbudget begrenzen. Laufende, auslaufende, unklare und quarantänisierte VMs belegen weiterhin Plätze, bis die Freigabe bestätigt ist.
4. CPU, RAM, Disk und IP-Kapazität vor Start reservieren. Bereits im Provider-Istbestand enthaltene Ressourcen nicht doppelt abziehen. Bei konkurrierenden Pools dieselbe Kapazität nur einmal vergeben. Im Pilot keine automatische Überbuchung.
5. Überzählige unbenutzte VMs erst nach der Leerlauffrist entfernen. Alte Revisionen und abgelaufene Bereitschaft unabhängig vom Mindestbestand ersetzen. Bei Herabsetzen des Maximums laufende Jobs auslaufen lassen.
6. Bei globaler Pause, gesperrter Installation oder deaktiviertem Pool keine neuen Klone oder JIT-Aufträge erzeugen. Bereits gestartete Tasks beobachten, laufende Jobs überwachen und sichere Bereinigung fortsetzen. Wiederholte Fehler begrenzen und sichtbar melden.

**Rechenbeispiel.** Bei `minReady=1` und `maxInstances=5` sind zwei VMs beschäftigt, eine ist bereit und eine wird erstellt. Drei weitere Jobs sind ungedeckt. Rechnerisch fehlen zwei Instanzen. Das Maximum erlaubt genau einen zusätzlichen Klon. Bei fünf belegten Instanzen wartet der nächste Job. Kein automatischer Wechsel auf einen privilegierteren Pool.

### Fehlerfälle und Rückweg

| Ereignis | Erwartetes Verhalten |
|---|---|
| Auftrag entfällt während des Klonens | Task bis zum sicheren Ende beobachten. Unbenutzte VM nur bei gültiger Revision und Bedarf als Reserve behalten. |
| GitHub antwortet nach JIT-Antrag nicht | Bestehende Suche nach eindeutigem Runner-Namen verwenden. Keine zweite Registrierung auf Verdacht. Bei Unsicherheit abmelden und VM entsorgen. |
| Registrierter Runner bleibt ungenutzt | Routing entfernen, bisheriges Pickup-Sicherheitsfenster und tatsächliche Zuweisung prüfen, dann Registrierung entfernen und VM löschen. |
| Agent oder VM verschwindet | Neue Zuweisungen sperren. Provider- und GitHub-Zustand getrennt prüfen. Einen aktiven Job erst nach bestätigtem Abschluss oder explizitem Abbruch beenden. |
| Controller startet neu | Zuerst offene Operationen, Provider-Inventar, Gastgenerationen und GitHub-Registrierungen abgleichen. Danach den Kapazitätsregler freigeben. |
| Provider unerreichbar oder Berechtigungen entzogen | Für diese Verbindung keine Starts. Bestehende Kapazität weiter anrechnen. Mit begrenzten Wiederholungen prüfen und Fehler anzeigen. |
| Löschung fehlgeschlagen oder Eigentum unklar | Quarantäne, weiterhin Budget belegen, Diagnose und manuelle Prüfung anbieten. Kein automatisches Löschen fremder Ressourcen. |
| Controller-Backup eingespielt | Schreibsperre auch für automatisches Cleanup. Fremde, unbekannte und nach dem Backup entstandene Instanzen gesondert auflisten. Erst nach Freigabe weiterarbeiten. |

## 9. Cache und Fallback

Der [vorhandene Cache](cache-pilot.md) bleibt ein eigener Dienst. Der Controller verteilt die gewünschte Richtlinie. Downloads gehen direkt vom Gast zur freigegebenen Quelle. Bei vollständigen Klonen besteht kein Anspruch auf einen warmen Host-Cache. Schreibbare Paketverzeichnisse gehören der aktuellen VM und werden mit ihr verworfen.

| Modus | Verhalten |
|---|---|
| Aus | Keine Mirror-Vorgaben setzen. Explizite Projektkonfiguration beibehalten. |
| Bevorzugt | Im Gast vor Jobstart Zertifikat, Erreichbarkeit und Quellstatus prüfen. Bei vorübergehender Nichterreichbarkeit direkte öffentliche Quelle wählen, sofern erlaubt. Entscheidung mit Grund melden. |
| Erforderlich, später optional | Ohne bestätigte Quelle keinen Job starten. Klaren Wartegrund und begrenzte Wiederholungen vorsehen. |

- Den vorhandenen Playwright-Mechanismus auf den nativen Agenten übertragen. Eigene CA im Gast und im verwendeten Werkzeug prüfen. Für npm, APT, PyPI und Node.js bleibt der explizite Workflow-Einstieg erhalten, bis ein sicherer Adapter für die konkrete Projektkonfiguration nachgewiesen ist.
- Bei Ausfall mitten im Job keine pauschale Wiederholung beliebiger Build-Schritte. Für jeden Adapter einzeln definieren, ob ein unvollständiger öffentlicher Download verworfen und einmal direkt neu begonnen werden kann. Bei Integritätsfehlern, nicht vertrauenswürdigem Zertifikat oder verweigertem Zugriff abbrechen und Ursache melden.
- Keine Token, privaten Registries, Signierschlüssel oder internen Scopes über den öffentlichen Cache leiten. Job-Container und Docker-Builds separat prüfen. Flutter, Android und Maven/Gradle erst nach den bisherigen Projekt- und Lizenzprüfungen aktivieren.
- Je Quelle direkte, kalte und warme Läufe auf zwei unterschiedlichen Gastinstanzen messen. Externe Antwortbytes, Treffer, Fehlzugriffe, Ausfälle, Fallbacks und Gesamtjobzeit erfassen. VM-Startzeit und Toolinstallation getrennt ausweisen.

## 10. Umsetzung und Erweiterungen

Jede Phase endet mit einer eigenen Abnahme. Entwicklungs- und CI-Tests laufen standardmäßig ohne produktive Provider-Zugangsdaten. Ein realer Infrastrukturtest erfordert einen ausdrücklich freigegebenen Testbereich.

### Phase 1 – Vertrag, Persistenz und Simulation

- Provider-Registry, typisierte Konfiguration, Datenbankmigrationen, Operationsjournal und Zustandsübergänge einführen. Beim Start ohne Provider muss der Controller unverändert funktionieren.
- Simulator mit kontrollierbarer Uhr und Fehlern vor und nach externen Änderungen bauen. Zwei Verbindungen mit gleichen externen VMIDs auf unterschiedlichen Testclustern abbilden.
- **Abnahme** Neustart nach jedem Übergang erzeugt weder Doppelklone noch Doppelbelegung. Alte Konfiguration und Restore bleiben lesbar. Ohne aktivierten Pool gibt es keine Infrastrukturänderungen.

### Phase 2 – Proxmox VE

- API-Client, TLS, Inventar, Rechteprüfung, Konfigurationsvorschau und Task-Verfolgung implementieren. Dann Vollklon, Konfiguration, Start und Entsorgung in einem begrenzten Pilotbereich erproben.
- Gastschlüsselbindung schon hier als Machbarkeitsprüfung durchführen. Verlorene Task-Antworten, fremde VMs, falsche Ziel-ID, abgelaufene Tokens, fehlenden Speicher und unvollständige Sicht simulieren.
- **Abnahme** Eine Test-VM ohne GitHub-Anmeldung durchläuft den vollständigen Zyklus. Das Template und eine fremde Kontroll-VM bleiben unverändert. Kein verwalteter Datenträger bleibt unbeabsichtigt zurück.

### Phase 3 – Nativer Linux-Agent und JIT

- Template-Bau dokumentieren, expliziten Agentenmodus und einmalige Identität implementieren. Die bestehende Reservierung mit einem festen Pilot-Pool verbinden. Noch kein dynamisches Hochskalieren.
- Boot, einmalige Anmeldung, Start, Abbruch, Diagnoseweiterleitung und Verlust des Agenten testen. Den ungültigen JIT-Test lokal und anschließend einen echten Job in einem privaten Pilotprojekt durchführen.
- **Abnahme** Zwei aufeinanderfolgende Jobs erhalten verschiedene VM- und Gastidentitäten. Eine vom ersten Job erzeugte Systemdatei fehlt im zweiten Gast. Keine zweite JIT-Übergabe an dieselbe Instanz.

### Phase 4 – Bedienung und Pool-Konfiguration

- Provider hinzufügen, testen, ändern und sperren. Template prüfen und freigeben. Pool mit Hardwareparametern, Netzwerk, Limits und Routing anlegen. Konflikte und effektive Werte vor Aktivierung anzeigen.
- UI-Tests für Deutsch und Englisch, veraltete Bearbeitungsstände, Sitzungsablauf, CSRF, fehlende Rechte und Anbieterwechsel ergänzen. Unzulässige Kombinationen auch bei direkten Formularanfragen ablehnen.
- **Abnahme** Ein Administrator kann ohne manuelle JSON-Änderung den vollständigen Pilot-Pool anlegen, prüfen, starten, pausieren und leerlaufen lassen. Geheimnisse erscheinen weder im Browserzustand nach dem Speichern noch in Exporten.

### Phase 5 – Skalierung und Betriebssicherheit

- Kapazitätsregler, Prioritäten, parallele Starts, Leerlauffrist, Ressourcenbuchung, Quarantäne und Wiederanlauf ergänzen. Mehrere Pools und Verbindungen mit begrenzten gemeinsamen Ressourcen testen.
- Metriken für Wartezeit, Klon, Boot, JIT, Job, Bereinigung, ungeklärte Tasks und belegte Kapazität erfassen. Ereignisse mit Provider-, Pool-, Instanz- und Reservierungs-ID korrelieren. Alarmgrenzen anhand der Pilotmessungen festlegen.
- **Abnahme** Last über dem Maximum erzeugt wartende Jobs. Pool- und Providerlimits werden auch nach Neustart eingehalten. Bei Ausfall einer Verbindung arbeiten unabhängige Pools weiter.

### Phase 6 – Zentraler Cache

- Die [Messprogramme](../examples/cache-pilot/benchmark.py) um Gast- und Pool-Revision ergänzen. Quellenausfall vor dem Job und während eines Downloads, Zertifikatsfehler, falsche Prüfsumme und private Pakete testen.
- **Abnahme** Zwei frische Gäste können dieselben freigegebenen Archive wiederverwenden. Der beobachtete Fallback entspricht der einzelnen Quellrichtlinie. Das Abschalten des Caches ändert keine Gastrechte.

### Phase 7 – Bestehende Hosts und macOS

[Betrieb, Vertrauensbereiche und Bereinigung](selbst-verwaltete-hosts.md). Der gemeinsame Live-Test mit Mac, Linux-Host und Proxmox-Pool steht noch aus.

- Bestehende Hosts in der Oberfläche als selbst verwaltet kennzeichnen. Ein dauerhafter Agent bleibt zuständig. Für physische Macs einen Slot, getrennte CI-Konten, isolierte Arbeitsverzeichnisse, kontrollierten Schlüsselbund und dokumentierte Bereinigung beibehalten.
- Bei unsicherem Cleanup die Maschine sperren. Native Ausführung auf langlebigen Maschinen nur für passende Vertrauensbereiche zulassen. Bestehende Linux-Mehrslot-Hosts laufen während der Migration im alten Modus.
- **Abnahme** macOS- und Container-Aufträge funktionieren parallel zu neuen Pools. Provider-Ausfälle beeinträchtigen keine selbst verwalteten Hosts. Kein dauerhaft verwalteter Host gelangt in die automatische VM-Löschung.

### Phase 8 – Migration und spätere Entfernung

[VM-Vergleich und Abschaltprüfung](profilmigration.md#phase-8--von-containern-zu-vm-pools) sind vorbereitet. Projektläufe, Teamfreigaben und Frist stehen aus. Die Ausführungswege bleiben verfügbar.

- Pro Projekt die [Migrationstabelle](profilmigration.md) um Pool, Template-Revision, Vergleichslauf und Rückweg ergänzen. Zuerst eigene Labels wie `rr-vm-linux-medium` verwenden. Alte Labels, Images und Verträge während der Übergangsfrist erhalten.
- Zuerst unprivilegierte Jobs, anschließend Setup, Docker und zuletzt Android migrieren. Für Android echte Projekt-APK, SDK-Lizenzen, Ressourcenbedarf und Artefaktprüfung voraussetzen. Bei Regression Workflow und Label gemeinsam zurücksetzen, neuen Pool leerlaufen lassen.
- **Abnahme** Alle betroffenen Teams haben zugestimmt. Auch seltene Jobs wurden geprüft. Keine wartenden oder laufenden Jobs, offenen Reservierungen oder ungeklärten VMs. Erst nach angekündigter Frist die Entfernung in einer gesonderten inkompatiblen Veröffentlichung vornehmen. Historische Snapshots und Tags lesbar halten.

### Phase 9 – Weitere Provider und virtuelle Macs

[libvirt/KVM](libvirt-pilot.md) unterstützt die Webverwaltung und automatische Skalierung lokal und auf entfernten KVM-Hosts mit SSH-Helfer. Der separate CLI-Pilot bleibt für einen Slot verfügbar. Für [virtuelle Macs](virtuelle-macs.md) liegt ein separater Versuchsplan vor. Die gemeinsame Live-Abnahme mit Proxmox und die Freigabe auf Apple-Hardware stehen aus.

- Einen zweiten echten Adapter anhand der Infrastrukturpriorität auswählen, etwa libvirt oder vSphere. Die gemeinsame Testsuite ohne Änderungen am Scheduler ausführen. Abweichende Netz-, Storage-, Identitäts- und Taskmodelle im Adapter behandeln.
- Für macOS auf Apple-Hardware einen getrennten Versuch mit einer geeigneten VM-Lösung planen. Lizenzbedingungen, Gerätebindung, VM-Parallelität, Xcode, Simulatoren, Signierung und Wiederherstellung vor einer Entscheidung prüfen.
- **Abnahme** Zwei unterschiedliche echte Provider können zeitgleich Pools bedienen. Der Ausfall eines Adapters führt weder zum Löschen fremder Gäste noch zur unerlaubten Umleitung eines Jobs. Physisches macOS bleibt bis zur vollständigen Abnahme verfügbar.

### Phase 10 – Template-Verwaltung und automatische Prüfung

[Erweiterte Linux-Manifeste und Vorlagentests](template-pruefung.md) sind für Proxmox und libvirt umgesetzt. Ein explizit aktivierter Testpool prüft eine einzelne VM ohne JIT. Die Freigabe erfordert einen erfolgreichen Bericht und bestätigte Entsorgung. Der Gastcheck wird vor der regulären Reservierung wiederholt. Die Live-Abnahme steht aus.

### Phase 11 – Vertrauensklassen, Docker, sudo und Gastkonfiguration

Die [Vertrauensklassen](gast-vertrauen.md) für verwaltete Linux-VMs binden die Rechte im Gast an die Manifestrevision und die bestätigte Repository-Auswahl im Pool. Der Controller prüft die Klasse vor der Reservierung und bei jeder Statusmeldung. Verfügbarer RAM und Runner-Zeitzone sind konfigurierbar. Die Live-Abnahme der privilegierten Gastabbilder steht aus.

### Phase 12 – Provider-Inventar, automatische Ressourcenauswahl und Hardware

Das [Provider-Inventar](provider-inventar.md) liefert Vorschläge für Proxmox und lokales oder per SSH angebundenes libvirt/KVM. Jedes Ziel wird vor der Freigabe geprüft. Bei mehreren freigegebenen Zielen entscheidet der Controller für jeden neuen Klon gemäß Phase 17. Pools unterstützen Sockelzahl, Host-CPU, Speicherreserve und bei Proxmox die Firewall-Option der Netzwerkkarte.

Die Offline-Tests umfassen TLS- und SSH-Testserver, Rechtefilter, Speichermangel, geänderte CPU-Topologie und die Auswahl im Webdialog. Die Abnahme auf echten Hosts steht aus.

### Phase 13 – VM-Lebenszyklus, Zeitlimits und automatische Erneuerung

[Zeitlimits je Pool](vm-pools-web.md#vm-lebenszyklus-und-zeitlimits) gelten für automatische Proxmox- und KVM-Pools. Der Controller berechnet die Annahmefrist aus dem Operationsjournal. Abgelaufene Reserve-VMs werden auch bei unverändertem Mindestbestand ersetzt. Die Altersgrenzen schonen laufende Jobs. Ein separates Joblimit begrenzt die Laufzeit ab der ersten beobachteten GitHub-Zuweisung.

Offline geprüft sind der Austausch lokaler und entfernter KVM-Reserven, ein abgelaufener Proxmox-Start nach Antwortverlust, verspätete Gastregistrierung, Jobübernahme und kontrollierter Runner-Stopp. Die Live-Abnahme steht aus.

### Phase 14 – Erweiterte Gastprüfung, Dateisystem und Netzwerk

Die [optionalen Manifestprüfungen](template-pruefung.md#dateisystem-und-netzwerk) gelten für Testklone und vor jeder regulären Jobreservierung. Ein separater Startdienst erweitert geeignete ext4-Systemlaufwerke. Der Controller vergleicht die Messwerte mit dem Pool und die MAC mit Proxmox oder libvirt. Zusätzlich lassen sich ein Netzpräfix, DHCP und DNS sowie TLS zu GitHub verlangen.

Offline geprüft sind Gerätegrenzen, ausbleibende Erweiterungen, abweichende Netzadressen, doppelte MACs und Fehler der Verbindungsprüfung. Die Abnahme mit echten Klonen und Netzwerken steht aus.

### Phase 15 – Betriebsmetriken und Überwachung

Die [Überwachung in der Weboberfläche](vm-pools-web.md#überwachung-und-betriebsmetriken) wertet Zeitstempel aus dem VM-Journal, der Zuweisungshistorie und den tatsächlich zugewiesenen GitHub-Jobs aus. Sie zeigt Wartezeit, Klon, Boot, JIT, Job und Bereinigung je Pool und Anbieter. Warnschwellen, belegte Kapazität, offene Vorgänge und Fehler stehen dem Administrator ohne externe Überwachungsdienste zur Verfügung.

Offline geprüft sind die Zeitfenster und Perzentile, die historische Zuordnung nach Anbieterwechsel, fehlende und verspätete Daten, die Speicherung der Schwellen und die Aktualisierung der Ansicht. Die Abstimmung der Warnschwellen auf echte Last bleibt der Pilotphase vorbehalten.

### Phase 16 – Diagnoseweiterleitung, Aufbewahrung und Fehleranalyse

Die [Runner-Diagnose](vm-pools-web.md#runner-diagnose-und-aufbewahrung) fasst Fehler im nativen Linux-Gast in festen Kategorien zusammen. Der Controller verknüpft die Kategorien mit dem Verlauf der Zuweisung und speichert sie außerhalb der VM. Die Aufbewahrung ist für alle VM-Pools einstellbar. Die vorhandenen Prüfungen für Jobende und Entsorgung bleiben unabhängig vom Gastbericht.

Offline geprüft sind beide Gastprotokolle, der Umgang mit unzulässigen Dateien und eingebetteten Testgeheimnissen, Verbindungsabbrüche, die Zuordnung nach VM-Löschung und die Aufbewahrungsgrenzen. Die Prüfung mit echten Runner-Protokollen und den zugelassenen Gastabbildern steht aus.

### Phase 17 – Dynamische Ressourcenplatzierung und Lastverteilung

Die [dynamische Platzierung](vm-pools-web.md#dynamische-platzierung) verteilt neue VMs eines automatischen Pools auf bis zu acht ausdrücklich freigegebene Ziele. Der Controller berücksichtigt die Belegung laut Journal, die Clusterbudgets, freie VMIDs und den Speicherplatz. Die Buchung hält das gewählte Ziel bis zur Entsorgung fest. Pools mit gemeinsamen Clustern werden in Prioritätsreihenfolge abgearbeitet.

Offline geprüft sind zwei Proxmox-Speicher mit getrennten VMID-Bereichen, Antwortverlust, lokales und entferntes KVM im selben Pool, ein Ausfall vor dem Klonen, Wiederanlauf und Entsorgung. Die Abnahme auf realen Hosts steht aus.

### Phase 18 – Verschlüsselte Provider-Geheimnisse, Schlüsselrotation und Backups

Der Managed Controller verwaltet Betriebs- und ACL-Token in einer verschlüsselten Datei. [statectl](geheimnisse-und-backups.md) migriert bestehende Token-Dateien, tauscht den Provider-Schlüssel und sichert die Datenbanken samt referenzierten Tokens mit einem separaten Backup-Schlüssel. Die Wiederherstellung kann einen neuen Provider-Schlüssel verwenden. Starts und Provider-Schreibzugriffe bleiben nach der Wiederherstellung gesperrt.

Offline geprüft sind Schlüsselwechsel, fehlende oder falsche Schlüssel, beschädigte Archive, unvollständige Token-Bestände, Altarchive und die Wiederherstellung in ein leeres Ziel. Die Betreiber müssen Schlüsselablage, Zugriffsrechte und Wiederherstellungsverfahren für den jeweiligen Einsatz festlegen.

### Phase 19 – Laufende Pool-Änderungen und automatische Template-Wechsel

[Aktive automatische Pools aktualisieren](vm-pools-web.md#schrittweise-aktualisierung) erlaubt eine separate Vorschau und Bestätigung bei unverändertem Routing, Vertrauensbereich und Standort. Für eine geprüfte Folgeverbindung kann die Freigabe der gebundenen Vorlagenrevision den Wechsel automatisch auslösen. Der Controller verwendet für bestehende VMs die bisherige Konfiguration und für neue Klone die bestätigte Revision.

Offline geprüft sind schrittweiser Austausch, Absenkung des Limits, Weiterbetrieb zugewiesener Gäste, Wiederanlauf mit zwei Revisionen, belegte VMIDs und der Freigabedialog. Der Betrieb mit realen Jobs während des Wechsels steht aus.

### Phase 20 – Ressourcenauswertung, Platzierung und Node-Wartung

Die [Node-Ansicht](vm-pools-web.md#node-auslastung-und-wartung) zeigt aktuelle Hostlast, Buchungen und aktive Zuweisungen. Der Controller berücksichtigt CPU, verfügbaren RAM und geplante VMs bei der Zielwahl. Der persistente Wartungsmodus sperrt neue Arbeit auf allen Verbindungen zum selben Node und lässt zugewiesene Gäste auslaufen.

Offline geprüft sind Proxmox-Messwerte am TLS-Testserver, Linux-Messdaten, der SSH-Helfer, veraltete Werte, Lastgrenzen, die Umleitung auf ein zweites Ziel und der Wartungsdialog. Lastverhalten und Entleerung unter realen Jobs stehen aus.

## 11. Teststrategie und Freigabe

| Ebene | Wiederholbare Prüfung |
|---|---|
| Go und SQLite | `go test ./...`, `go vet ./...`, Race-Detector auf unterstützter Plattform. Migration alter Datenbanken, Quoten unter Konkurrenz, Crash zwischen Absicht und Antwort, Abbruch in jeder Phase. |
| Provider-Vertrag | Lokaler TLS-Testserver, ungültige CA, fehlende Rechte, Task mit Fehlerstatus, HTTP-Timeout nach erfolgreichem Klon, Kollision, verzögerte Sichtbarkeit, wiederverwendete VMID und verschwundener Node. |
| GitHub-Simulation | Doppelte und verspätete Ereignisse, unklare JIT-Antworten, tatsächlicher Job weicht ab, Abbruch vor und nach Pickup, Gruppenänderung kurz vor Übergabe. |
| Weboberfläche | `npm --prefix internal/webui test` und `npm --prefix internal/webui run build`. Formulare, Kapazitätsanzeige, Bestätigungen, Quarantäne, leere und veraltete Bestände, mobile Ansicht. |
| CI und Versionierung | `python3 -m unittest discover -s .github/scripts`. Provider und Pool ändern die Controller-Version, isolierte Agentenänderungen die Agentenversion, gemeinsame Verträge beide. Keine Änderung der Cache-Version durch reine VM-Arbeit. |
| Proxmox-Labor | Eigener Zielbereich mit Limits, freigegebenem Template und Kontroll-VM. Gegenprobe nach jedem Fehlerfall. Vorher und nachher Inventar, Datenträger, Registrierungen und Kosten der Belegung vergleichen. |
| Projektpilot | Einen manuellen Testworkflow unter `examples/` vorbereiten. Einen einzelnen Pool mit `maxInstances=1` starten, danach konkurrierende Jobs und mehrere Installationen prüfen. Keine Veröffentlichungen oder Produktivzugriffe im Testworkflow. |

### Entscheidungen vor dem ersten realen Pilotlauf

- [ ] PVE-Version, freigegebener Cluster, Node, Storage, Bridge, VLAN, Ressourcenpool, VMID-Bereich und harte Kapazitätsgrenzen dokumentiert.
- [ ] Verfügbares Secret-Backend oder externer Schlüssel für verschlüsselte Ablage, Rotation und Wiederherstellung festgelegt.
- [ ] Template-Verantwortliche, Agenten- und Runner-Versionen, Wartungsweg und Verfahren zur Gastidentifikation bestätigt.
- [ ] Pilotorganisation, private Repositories, Runner-Gruppe, Label, Netzwerkzugriffe und erlaubte Gastrechte freigegeben.
- [ ] Messwerte und Grenzwerte für Wartezeit, Klon, Boot, Job und Bereinigung vereinbart. Verantwortliche für verwaiste VMs und Wiederanlauf benannt.
- [ ] Wiederherstellung des Controllers mit gesperrten Schreibzugriffen und Rückkehr zum bisherigen Label getestet.

**Erstes umsetzbares Arbeitspaket** Den Provider-Vertrag und den Simulator zusammen mit einem SQLite-Test für verlorene Klonantworten implementieren. Der Test startet den Controller nach erfolgreicher VM-Erstellung vor Speicherung der Antwort neu. Erwartet werden genau eine erkannte VM, keine zweite Erzeugung und keine Löschung bei uneindeutiger Zuordnung. Dieses Paket benötigt weder produktive Zugangsdaten noch eine Änderung der aktiven Runner.
